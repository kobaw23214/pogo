package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"golang.org/x/net/dns/dnsmessage"

	api "github.com/yosukeno/pogo/webegress"
)

// The test's own program is the command when it is told to. What it looks at
// to say whether it may run where it is, is then what the test wrote
// (namespaceFiles), wherever the test runs: as root in a container that
// forwards, it would not run otherwise.
func TestMain(m *testing.M) {
	if os.Getenv("POGO_WEB_EGRESS_TEST_MAIN") == "1" {
		dir := os.Getenv("POGO_WEB_EGRESS_TEST_PROC")
		forwardingFile, statusFile, lookAtNamespace = filepath.Join(dir, "ip_forward"), filepath.Join(dir, "status"), true
		main()
		os.Exit(0)
	}
	dir, err := os.MkdirTemp("", "eproc")
	if err != nil {
		panic(err)
	}
	if err := namespaceFiles(dir, "0\n", 0); err != nil {
		panic(err)
	}
	testProc = dir
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

// testProc has what the commands of the tests look at, as it should be.
var testProc string

// namespaceFiles writes what a command looks at: whether its network
// namespace forwards, and its capabilities.
func namespaceFiles(dir, forwarding string, capabilities uint64) error {
	status := fmt.Sprintf("Name:\tpogo-web-egress\nCapInh:\t0000000000000000\nCapPrm:\t%016x\nCapEff:\t%016x\n", capabilities, capabilities)
	if err := os.WriteFile(filepath.Join(dir, "status"), []byte(status), 0o600); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "ip_forward"), []byte(forwarding), 0o600)
}

func shortDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "e") // a socket's path must be short
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return dir
}

func command(args ...string) *exec.Cmd {
	cmd := exec.Command(os.Args[0], args...)
	cmd.Env = append(os.Environ(), "POGO_WEB_EGRESS_TEST_MAIN=1", "POGO_WEB_EGRESS_TEST_PROC="+testProc)
	return cmd
}

// output is what a command wrote, while it runs.
type output struct {
	mu   sync.Mutex
	text strings.Builder
}

func (o *output) Write(p []byte) (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.text.Write(p)
}

func (o *output) String() string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.text.String()
}

type gateway struct {
	t                         *testing.T
	dir, socket, token, state string
	cmd                       *exec.Cmd
	out                       *output
	ended                     chan error
}

func (g *gateway) args(more ...string) []string {
	return append([]string{
		"-admin-listen", "unix:" + g.socket, "-admin-token-file", g.token, "-state-dir", g.state,
		"-website-pool", "10.213.0.0/16", "-forbid", "172.18.0.0/16,192.168.1.20/32,", "-dns", "127.0.0.1:9",
		"-proxy-listen", "127.0.0.1:0", "-dns-listen", "127.0.0.1:0",
	}, more...)
}

func (g *gateway) start() {
	g.t.Helper()
	g.out = &output{}
	g.cmd = command(g.args()...)
	g.cmd.Stderr, g.cmd.Stdout = g.out, g.out
	if err := g.cmd.Start(); err != nil {
		g.t.Fatal(err)
	}
	g.ended = make(chan error, 1)
	go func() { g.ended <- g.cmd.Wait() }()
	g.t.Cleanup(func() { _ = g.cmd.Process.Kill() })
	deadline := time.Now().Add(20 * time.Second)
	for g.check() != nil {
		select {
		case err := <-g.ended:
			g.t.Fatalf("it ended: %v %s", err, g.out.String())
		default:
		}
		if time.Now().After(deadline) {
			g.t.Fatalf("it does not answer: %s", g.out.String())
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func (g *gateway) check() error {
	return command("-healthcheck", "-admin-listen", "unix:"+g.socket, "-admin-token-file", g.token).Run()
}

func (g *gateway) stop() {
	g.t.Helper()
	if err := g.cmd.Process.Signal(syscall.SIGTERM); err != nil {
		g.t.Fatal(err)
	}
	select {
	case err := <-g.ended:
		if err != nil {
			g.t.Errorf("%v %s", err, g.out.String())
		}
	case <-time.After(20 * time.Second):
		g.t.Fatal("it does not end")
	}
}

func (g *gateway) call(method, path string, body any, out any) int {
	g.t.Helper()
	token, err := os.ReadFile(g.token)
	if err != nil {
		g.t.Fatal(err)
	}
	client := &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", g.socket)
	}}}
	var reader io.Reader
	if body != nil {
		data, _ := json.Marshal(body)
		reader = strings.NewReader(string(data))
	}
	req, _ := http.NewRequest(method, "http://egress"+path, reader)
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(string(token)))
	res, err := client.Do(req)
	if err != nil {
		g.t.Fatal(err)
	}
	defer res.Body.Close()
	if out != nil {
		if err := json.NewDecoder(res.Body).Decode(out); err != nil {
			g.t.Fatal(err)
		}
	}
	return res.StatusCode
}

func newGateway(t *testing.T) *gateway {
	dir := shortDir(t)
	return &gateway{t: t, dir: dir, socket: filepath.Join(dir, "s"), token: filepath.Join(dir, "token"), state: filepath.Join(dir, "state")}
}

func TestTheCommand(t *testing.T) {
	g := newGateway(t)
	g.start()
	for path, mode := range map[string]os.FileMode{g.token: 0o640, g.socket: 0o660, g.state: 0o700} {
		if info, err := os.Stat(path); err != nil || info.Mode().Perm() != mode {
			t.Errorf("%s: %v %v", filepath.Base(path), info.Mode(), err)
		}
	}
	service := api.Service{Address: "10.213.0.2", Network: "10.213.0.0/29", ServiceID: "svc_one", Generation: 1, Owner: "0f", Policy: "list api.example.com:443"}
	if code := g.call("PUT", api.PathServices+"/10.213.0.2", service, nil); code != http.StatusOK {
		t.Fatal(code)
	}
	var health api.Health
	if code := g.call("GET", api.PathHealth, nil, &health); code != http.StatusOK || health.Services != 1 || health.Version == "" || health.StartedAt.IsZero() {
		t.Errorf("%d %+v", code, health)
	}
	var page api.LogPage
	if code := g.call("GET", api.PathLog+"?service=svc_one", nil, &page); code != http.StatusOK || page.Entries == nil {
		t.Errorf("%d %+v", code, page)
	}
	// Its DNS answers, and not to whom it does not know.
	match := regexp.MustCompile(`DNS on ([0-9.:]+) \(UDP\)`).FindStringSubmatch(g.out.String())
	if match == nil {
		t.Fatalf("%q", g.out.String())
	}
	if rcode := askDNS(t, match[1]); rcode != dnsmessage.RCodeRefused {
		t.Errorf("%v", rcode)
	}
	// Another one cannot have the same state.
	other := newGateway(t)
	other.state = g.state
	if text, err := command(other.args()...).CombinedOutput(); err == nil || !strings.Contains(string(text), "another gateway has it") {
		t.Errorf("%v %s", err, text)
	}
	g.stop()
	if g.check() == nil {
		t.Error("it is healthy after its end")
	}
	// It begins again where it was.
	g.start()
	var list []api.Service
	if g.call("GET", api.PathServices, nil, &list); len(list) != 1 || list[0] != service {
		t.Errorf("%+v", list)
	}
	g.stop()
}

func askDNS(t *testing.T, address string) dnsmessage.RCode {
	t.Helper()
	b := dnsmessage.NewBuilder(nil, dnsmessage.Header{ID: 7, RecursionDesired: true})
	b.StartQuestions()
	b.Question(dnsmessage.Question{Name: dnsmessage.MustNewName("api.example.com."), Type: dnsmessage.TypeA, Class: dnsmessage.ClassINET})
	msg, _ := b.Finish()
	c, err := net.Dial("udp", address)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(10 * time.Second))
	c.Write(msg)
	buf := make([]byte, 512)
	n, err := c.Read(buf)
	if err != nil {
		t.Fatal(err)
	}
	var m dnsmessage.Message
	if err := m.Unpack(buf[:n]); err != nil || m.ID != 7 {
		t.Fatalf("%v %+v", err, m)
	}
	return m.RCode
}

// A token that others may read, or more than its owner change, is not used;
// one only its owner may read is.
func TestTheTokenFile(t *testing.T) {
	g := newGateway(t)
	os.WriteFile(g.token, []byte(strings.Repeat("ab", 32)+"\n"), 0o644)
	os.Chmod(g.token, 0o644)
	if text, err := command(g.args()...).CombinedOutput(); err == nil || !strings.Contains(string(text), "make it 0640 or 0600") {
		t.Errorf("%v %s", err, text)
	}
	os.Chmod(g.token, 0o600)
	g.start()
	if info, _ := os.Stat(g.token); info.Mode().Perm() != 0o600 {
		t.Errorf("%v", info.Mode())
	}
	g.stop()
}

func TestOptionsThatCannotBe(t *testing.T) {
	g := newGateway(t)
	short := filepath.Join(g.dir, "short")
	os.WriteFile(short, []byte("short"), 0o600)
	plain := filepath.Join(g.dir, "plain")
	os.WriteFile(plain, []byte("plain"), 0o600)
	for _, args := range [][]string{
		g.args("extra"), g.args("-unknown"),
		g.args("-website-pool", ""), g.args("-website-pool", "8.8.0.0/16"), g.args("-website-pool", "10.213.0.1/16"), g.args("-website-pool", "10.213.0.0/30"),
		g.args("-forbid", "10.0.0.1/8"), g.args("-forbid", "everything"), g.args("-forbid", "192.168.1.20"),
		g.args("-dns", "nonsense"), g.args("-dns", "127.0.0.1:0"),
		g.args("-max-connections", "0"), g.args("-max-per-service", "-1"), g.args("-dial-timeout", "0s"), g.args("-log-days", "0"), g.args("-log-mib", "0"),
		g.args("-admin-token-file", short), g.args("-admin-token-file", filepath.Join(g.dir, "none", "token")),
		g.args("-state-dir", "relative"), g.args("-admin-listen", "127.0.0.1:0"), g.args("-admin-listen", "unix:relative"), g.args("-admin-listen", "unix:"+plain),
		g.args("-proxy-listen", "nonsense"), g.args("-dns-listen", "nonsense"),
	} {
		cmd := command(args...)
		timer := time.AfterFunc(20*time.Second, func() { _ = cmd.Process.Kill() })
		text, err := cmd.CombinedOutput()
		if !timer.Stop() || err == nil || strings.Contains(string(text), "panic") || !strings.HasPrefix(string(text), "pogo-web-egress: ") && !strings.Contains(string(text), "flag provided but not defined") {
			t.Errorf("%v: %v %s", args[len(args)-2:], err, text)
		}
	}
	if text, err := command("-help").CombinedOutput(); err != nil || !strings.Contains(string(text), "-website-pool") {
		t.Errorf("%v %s", err, text)
	}
	if text, err := command("-version").CombinedOutput(); err != nil || !strings.HasPrefix(string(text), "v") {
		t.Errorf("%v %s", err, text)
	}
	// Without the DNS server of its own, it asks the one of resolv.conf.
	g = newGateway(t)
	args := g.args()
	for i := range args {
		if args[i] == "-dns" {
			args[i+1] = ""
		}
	}
	if _, err := os.Stat("/etc/resolv.conf"); err == nil {
		cmd := command(args...)
		out := &output{}
		cmd.Stderr = out
		cmd.Start()
		defer cmd.Process.Kill()
		deadline := time.Now().Add(20 * time.Second)
		for !strings.Contains(out.String(), "passed on to") && time.Now().Before(deadline) {
			time.Sleep(20 * time.Millisecond)
		}
		if !strings.Contains(out.String(), ":53; management on") {
			t.Errorf("%q", out.String())
		}
	}
}

func TestSetupRefusesWhatCannotBe(t *testing.T) {
	for _, args := range [][]string{
		{"setup"}, {"setup", "-website-pool", "8.8.0.0/16"}, {"setup", "-website-pool", "10.213.0.0/16", "extra"},
		{"setup", "-website-pool", "10.213.0.0/16", "-out-gateway", "nonsense"}, {"setup", "-website-pool", "10.213.0.0/16", "-out-gateway", "10.213.0.1"},
		{"setup", "-unknown"},
	} {
		text, err := command(args...).CombinedOutput()
		if err == nil || strings.Contains(string(text), "panic") {
			t.Errorf("%v: %v %s", args, err, text)
		}
	}
	if runtime.GOOS == "darwin" {
		// There is no iptables here: it says so, and which step.
		text, err := command("setup", "-website-pool", "10.213.0.0/16").CombinedOutput()
		if err == nil || !strings.Contains(string(text), "pogo-web-egress: setup: iptables -t nat -S PREROUTING") {
			t.Errorf("%v %s", err, text)
		}
	}
}

// Neither serve nor its health check runs in a network namespace that
// forwards, or with a capability; nor does setup, where it forwards (a review
// found nothing checked, 2026-12-11).
func TestNotWhereItForwards(t *testing.T) {
	g := newGateway(t)
	for _, c := range []struct {
		forwarding   string
		capabilities uint64
		says         string
	}{
		{"1\n", 0, "net.ipv4.ip_forward=0"},
		{"0\n", 1 << 12, "capabilities"},
		{"", 0, "forwards packets"},
	} {
		dir := t.TempDir()
		if err := namespaceFiles(dir, c.forwarding, c.capabilities); err != nil {
			t.Fatal(err)
		}
		for _, args := range [][]string{
			{"-admin-listen", "unix:" + g.socket, "-admin-token-file", g.token, "-state-dir", g.state, "-website-pool", "10.213.0.0/16", "-dns", "127.0.0.1:9", "-proxy-listen", "127.0.0.1:0", "-dns-listen", "127.0.0.1:0"},
			{"-healthcheck", "-admin-listen", "unix:" + g.socket, "-admin-token-file", g.token},
			{"setup", "-website-pool", "10.213.0.0/16"},
		} {
			if args[0] != "setup" || c.capabilities == 0 {
				cmd := command(args...)
				cmd.Env = append(cmd.Env, "POGO_WEB_EGRESS_TEST_PROC="+dir)
				text, err := cmd.CombinedOutput()
				if err == nil || !strings.Contains(string(text), c.says) {
					t.Errorf("%q %d %v: %v %s", c.forwarding, c.capabilities, args[:1], err, text)
				}
			}
		}
	}
	if _, err := os.Stat(g.socket); err == nil {
		t.Error("it served")
	}
}
