// Command room-eval checks how a model behaves as the Agent of a group
// conversation (docs/group-chat.md): whether it uses what members said to
// each other, keeps track of who said what, treats chat as background rather
// than as instructions, and brings a disagreement to the person it works for
// instead of picking a side.
//
// It starts a real pogo binary in multi-user mode on a temporary HOME, drives
// it through the public Web API as three accounts, and scores with
// deterministic checks: files, tool calls and answer text. No model grades
// another. A dry run swaps the model for an echo so the plumbing (what a
// request is handed, in which order) can be checked without spending tokens.
package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

type options struct {
	pogo, model, providers, output, only string
	dryRun, keep, timing                 bool
	turnTimeout                          time.Duration
}

func main() {
	failed, err := run()
	if err != nil {
		fmt.Fprintln(os.Stderr, "room-eval:", err)
		os.Exit(1)
	}
	if failed > 0 {
		os.Exit(2)
	}
}

func parseFlags() (options, error) {
	var o options
	flag.StringVar(&o.pogo, "pogo", "", "pogo binary under test (required)")
	flag.StringVar(&o.model, "model", "", "model id the Agent runs on (required unless -dry-run)")
	flag.StringVar(&o.providers, "providers", "", "providers.json; defaults to POGO_CONFIG, then ~/.pogo/providers.json")
	flag.StringVar(&o.output, "output", "room-eval-out", "directory for report.md, report.json and server.log")
	flag.StringVar(&o.only, "only", "", "comma-separated scenario ids to run (default: all)")
	flag.BoolVar(&o.dryRun, "dry-run", false, "use the built-in echo instead of a model: plumbing checks only, no tokens")
	flag.BoolVar(&o.keep, "keep", false, "keep the temporary HOME and room workspaces")
	flag.DurationVar(&o.turnTimeout, "turn-timeout", 4*time.Minute, "how long one request to the Agent may take")
	flag.BoolVar(&o.timing, "timing", false, "evaluate when the Agent speaks up unasked: replay labelled chats to its judge (timing.go); needs no pogo binary")
	flag.Parse()
	if o.pogo == "" && !o.timing {
		return o, errors.New("-pogo is required")
	}
	if !o.dryRun && o.model == "" {
		return o, errors.New("-model is required unless -dry-run")
	}
	return o, nil
}

// run returns how many checks failed.
func run() (int, error) {
	o, err := parseFlags()
	if err != nil {
		return 0, err
	}
	if o.timing {
		if !o.dryRun && o.providers == "" {
			if o.providers = os.Getenv("POGO_CONFIG"); o.providers == "" {
				home, err := os.UserHomeDir()
				if err != nil {
					return 0, err
				}
				o.providers = filepath.Join(home, ".pogo", "providers.json")
			}
		}
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		return runTiming(ctx, o)
	}
	pogoBin, err := filepath.Abs(o.pogo)
	if err != nil {
		return 0, err
	}
	digest, err := fileSHA256(pogoBin)
	if err != nil {
		return 0, fmt.Errorf("pogo binary: %w", err)
	}
	if err := os.MkdirAll(o.output, 0o755); err != nil {
		return 0, err
	}
	providers := o.providers
	if !o.dryRun && providers == "" {
		if providers = os.Getenv("POGO_CONFIG"); providers == "" {
			home, err := os.UserHomeDir()
			if err != nil {
				return 0, err
			}
			providers = filepath.Join(home, ".pogo", "providers.json")
		}
	}

	tmp, err := os.MkdirTemp("", "room-eval-")
	if err != nil {
		return 0, err
	}
	// macOS temp dirs live under /var -> /private/var, and pogo's private
	// Skill storage refuses paths that traverse symlinks.
	if real, err := filepath.EvalSymlinks(tmp); err == nil {
		tmp = real
	}
	if o.keep {
		fmt.Fprintln(os.Stderr, "room-eval: keeping", tmp)
	} else {
		defer os.RemoveAll(tmp)
	}
	home, root := filepath.Join(tmp, "home"), filepath.Join(tmp, "root")
	for _, d := range []string{home, root} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return 0, err
		}
	}

	extraEnv := map[string]string{}
	model := o.model
	var echo *echoProvider
	if o.dryRun {
		if echo, err = startEchoProvider(); err != nil {
			return 0, err
		}
		defer echo.close()
		providers = filepath.Join(tmp, "providers.json")
		if err := os.WriteFile(providers, echo.providersJSON(), 0o600); err != nil {
			return 0, err
		}
		extraEnv[echoKeyEnv] = "dry-run"
		model = echoModel
	} else if providers, err = filepath.Abs(providers); err != nil {
		return 0, err
	} else if _, err := os.Stat(providers); err != nil {
		return 0, fmt.Errorf("provider configuration: %w", err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// Three accounts and an operator token, all made for this run and gone
	// with the temporary HOME.
	adminToken := randomHex(24)
	usersFile := filepath.Join(home, "users.json")
	env := childEnv(os.Environ(), home, providers, adminToken, usersFile, extraEnv)
	tokens, err := writeAccounts(pogoBin, env, usersFile, memberNames)
	if err != nil {
		return 0, fmt.Errorf("accounts: %w", err)
	}

	logFile, err := os.Create(filepath.Join(o.output, "server.log"))
	if err != nil {
		return 0, err
	}
	defer logFile.Close()
	srv := &pogoServer{bin: pogoBin, root: root, env: env, log: logFile, token: adminToken}
	admin, err := srv.start(ctx)
	if err != nil {
		return 0, fmt.Errorf("%w (see %s)", err, filepath.Join(o.output, "server.log"))
	}
	defer srv.stop()

	e := &eval{o: o, admin: admin, members: map[string]*client{}, echo: echo}
	for name, token := range tokens {
		e.members[name] = admin.as(token)
	}
	if err := e.createAgent(ctx, model); err != nil {
		return 0, err
	}

	rep := &report{Model: model, DryRun: o.dryRun, PogoSHA256: digest, Started: time.Now().UTC().Format(time.RFC3339)}
	for _, sc := range scenarios {
		if !wanted(o.only, sc.ID) {
			continue
		}
		fmt.Fprintf(os.Stderr, "room-eval: %s %s\n", sc.ID, sc.Title)
		c := &checks{dryRun: o.dryRun}
		if err := sc.Run(ctx, e, c); err != nil {
			if ctx.Err() != nil {
				return 0, ctx.Err()
			}
			// A scenario that could not run to its end is a failure of that
			// scenario, not of the whole evaluation.
			c.add(kindPlumbing, "场景完整跑完", false, err.Error())
		}
		rep.Scenarios = append(rep.Scenarios, scenarioReport{ID: sc.ID, Title: sc.Title, Checks: c.list, Notes: c.notes})
	}
	rep.Usage = e.usage
	rep.tally()
	if err := writeReport(o.output, rep); err != nil {
		return 0, err
	}
	fmt.Print(rep.summary())
	fmt.Fprintln(os.Stderr, "room-eval: report in", o.output)
	return rep.Failed, nil
}

func wanted(only, id string) bool {
	if strings.TrimSpace(only) == "" {
		return true
	}
	for _, x := range strings.Split(only, ",") {
		if strings.TrimSpace(x) == id {
			return true
		}
	}
	return false
}

// memberNames are the room's accounts: alice owns every room, bob and carol
// are members.
var memberNames = []string{"alice", "bob", "carol"}

// writeAccounts makes the users file with the binary's own helpers, the way
// an operator would, and returns each account's access token.
func writeAccounts(bin string, env []string, path string, names []string) (map[string]string, error) {
	type user struct {
		Username string `json:"username"`
		Hash     string `json:"hash"`
		Token    string `json:"token"`
	}
	var users []user
	tokens := map[string]string{}
	for _, name := range names {
		var tok struct {
			Token string `json:"token"`
		}
		if err := helperJSON(bin, env, "-gen-token", "", &tok); err != nil || tok.Token == "" {
			return nil, fmt.Errorf("-gen-token: %v", err)
		}
		var hash struct {
			Hash string `json:"hash"`
		}
		// Nobody signs in with this password; the accounts are reached by token.
		if err := helperJSON(bin, env, "-hash-password", randomHex(16)+"\n", &hash); err != nil || hash.Hash == "" {
			return nil, fmt.Errorf("-hash-password: %v", err)
		}
		users = append(users, user{Username: name, Hash: hash.Hash, Token: tok.Token})
		tokens[name] = tok.Token
	}
	raw, err := json.MarshalIndent(map[string]any{"users": users}, "", "  ")
	if err != nil {
		return nil, err
	}
	return tokens, os.WriteFile(path, raw, 0o600)
}

// helperJSON runs one of the binary's print-and-exit helpers and decodes the
// JSON line it prints last.
func helperJSON(bin string, env []string, flagName, stdin string, out any) error {
	cmd := exec.Command(bin, flagName)
	cmd.Env = env
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	raw, err := cmd.Output()
	if err != nil {
		return err
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	return json.Unmarshal([]byte(lines[len(lines)-1]), out)
}

// childEnv is the environment of the server under test: the caller's, minus
// everything that points at a real pogo installation, plus the temporary
// HOME, the model configuration, the operator token and the accounts.
func childEnv(parent []string, home, providers, token, usersFile string, extra map[string]string) []string {
	var env []string
	for _, kv := range parent {
		key, _, _ := strings.Cut(kv, "=")
		if key == "HOME" || strings.HasPrefix(key, "POGO_") {
			continue
		}
		env = append(env, kv)
	}
	env = append(env, "HOME="+home, "POGO_CONFIG="+providers, "POGO_WEB_TOKEN="+token, "POGO_USERS_FILE="+usersFile, "POGO_SCHEDULE_BACKEND=noop")
	for k, v := range extra {
		env = append(env, k+"="+v)
	}
	return env
}

// pogoServer is the server under test.
type pogoServer struct {
	bin, root, token string
	env              []string
	log              *os.File
	cmd              *exec.Cmd
	exited           chan error
}

func (s *pogoServer) start(ctx context.Context) (*client, error) {
	addr, err := freeLoopbackAddr()
	if err != nil {
		return nil, err
	}
	s.cmd = exec.Command(s.bin, "-web", "-listen", addr, "-followups=false")
	s.cmd.Dir = s.root
	s.cmd.Env = s.env
	s.cmd.Stdout, s.cmd.Stderr = s.log, s.log
	if err := s.cmd.Start(); err != nil {
		return nil, fmt.Errorf("start pogo: %w", err)
	}
	s.exited = make(chan error, 1)
	go func(cmd *exec.Cmd, exited chan error) { exited <- cmd.Wait() }(s.cmd, s.exited)
	c := newClient("http://"+addr, s.token)
	deadline := time.Now().Add(90 * time.Second)
	for {
		err := c.do(ctx, http.MethodGet, "/api/models", nil, nil)
		if err == nil {
			return c, nil
		}
		select {
		case e := <-s.exited:
			s.cmd = nil
			return nil, fmt.Errorf("pogo exited before it was ready: %v", e)
		case <-ctx.Done():
			s.stop()
			return nil, ctx.Err()
		case <-time.After(300 * time.Millisecond):
		}
		if time.Now().After(deadline) {
			s.stop()
			return nil, fmt.Errorf("pogo not ready: %w", err)
		}
	}
}

func (s *pogoServer) stop() {
	if s.cmd == nil || s.cmd.Process == nil {
		return
	}
	_ = s.cmd.Process.Signal(os.Interrupt)
	select {
	case <-s.exited:
	case <-time.After(15 * time.Second):
		_ = s.cmd.Process.Kill()
		<-s.exited
	}
	s.cmd = nil
}

func freeLoopbackAddr() (string, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	defer ln.Close()
	return ln.Addr().String(), nil
}

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func fileSHA256(p string) (string, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
