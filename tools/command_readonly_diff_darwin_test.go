//go:build darwin

package tools

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"syscall"
	"testing"
	"time"
)

// The macOS side of TestReadOnlyTableDifferential
// (command_readonly_diff_test.go). Commands on macOS have no sandbox, so
// this table is all that decides whether one runs unasked; this is also
// where the table's BSD forms and the programs the deployment image lacks
// run for real.
//
// Each command runs under a Seatbelt profile (sandbox-exec): it may write
// only in the scratch directory, reach no network address, and start only
// the table's programs (and the interpreter of the ones that are scripts) —
// no other shell, no helper of git's, not the stand-ins on PATH. What it
// writes in the scratch directory is compared before and after like on
// Linux. What it tries anywhere else is denied — so the test cannot touch
// the machine — and every denial carries a tag that is read back from the
// system log at the end and laid against the time each command ran.
//
// Two things this sees less of than the Linux side does. A program the
// profile allows is not reported when it starts, so one table program
// starting another passes unseen (on Linux the trace shows it; it is
// allowed there too). And the log is the kernel's own report, not a
// guaranteed one: a denial it dropped under load is a denial this missed.
// The probes at the start of the test (roDiffProbes) fail it when the log
// reports nothing at all.
type roDiffSeatbelt struct {
	profile       string
	started       time.Time
	windows       []roDiffWindow
	refusedAnyway int
	predicate     string
	stream        *exec.Cmd
	live          bytes.Buffer
}

type roDiffWindow struct {
	command    string
	start, end time.Time
}

func newRODiffRunner(t *testing.T, fx roDiffFixture) (roDiffRunner, error) {
	if _, err := exec.LookPath("sandbox-exec"); err != nil {
		return nil, fmt.Errorf("sandbox-exec is not available: %w", err)
	}
	if _, err := exec.LookPath("log"); err != nil {
		return nil, fmt.Errorf("the log command is not available: %w", err)
	}
	// A concurrent run must not supply our probe evidence.
	tag := fmt.Sprintf("pogo-readonly-diff-%d-%d", os.Getpid(), time.Now().UnixNano())
	execs := roDiffDarwinPrograms(fx)
	var b strings.Builder
	q := func(s string) string { return fmt.Sprintf("%q", s) }
	b.WriteString("(version 1)\n(allow default)\n")
	fmt.Fprintf(&b, "(deny network-outbound (remote ip \"*:*\") (with message %s))\n", q(tag))
	fmt.Fprintf(&b, "(deny file-write* (with message %s))\n", q(tag))
	// Seatbelt matches the path a link leads to: /var/folders is /private/var/folders.
	root := fx.root
	if real, err := filepath.EvalSymlinks(root); err == nil {
		root = real
	}
	fmt.Fprintf(&b, "(allow file-write* (subpath %s) (literal \"/dev/null\") (literal \"/dev/tty\") (literal \"/dev/dtracehelper\") (literal \"/dev/stdout\") (literal \"/dev/stderr\") (regex #\"^/dev/fd/\"))\n", q(root))
	if dir := roDiffXcrunCache(); dir != "" {
		// xcrun, which /usr/bin's developer tools go through, keeps a cache
		// of where they are.
		fmt.Fprintf(&b, "(allow file-write* (subpath %s))\n", q(dir))
	}
	fmt.Fprintf(&b, "(deny process-exec* (with message %s))\n", q(tag))
	b.WriteString("(allow process-exec*")
	for _, p := range execs.literals {
		fmt.Fprintf(&b, " (literal %s)", q(p))
	}
	b.WriteString(")\n")
	t.Logf("Seatbelt lets %d program files start", len(execs.literals))
	// Some macOS versions stream denials but do not persist them. Collect
	// only this run's tagged events, in addition to the historical query.
	r := &roDiffSeatbelt{
		profile: b.String(), started: time.Now(),
		predicate: fmt.Sprintf(`sender == "Sandbox" AND eventMessage CONTAINS %q`, tag),
	}
	r.stream = exec.Command("log", "stream", "--style", "ndjson", "--level", "debug", "--predicate", r.predicate)
	r.stream.Stdout = &r.live
	if err := r.stream.Start(); err != nil {
		return nil, fmt.Errorf("log stream: %w", err)
	}
	t.Cleanup(func() { _ = r.stopLog() })
	// Allow the subscription to start before the first command. The
	// existing probes still have to demonstrate that denials are visible.
	time.Sleep(250 * time.Millisecond)
	return r, nil
}

func (r *roDiffSeatbelt) stopLog() error {
	cmd := r.stream
	if cmd == nil {
		return nil
	}
	r.stream = nil
	stopErr := cmd.Process.Signal(syscall.SIGTERM)
	err := cmd.Wait() // drains stdout before anyone reads r.live
	if stopErr != nil {
		return stopErr
	}
	if status, ok := cmd.ProcessState.Sys().(syscall.WaitStatus); ok && status.Signal() == syscall.SIGTERM {
		return nil
	}
	return err
}

// roots: the scratch directory. Seatbelt denies writes anywhere else.
func (*roDiffSeatbelt) roots(fx roDiffFixture) []string { return []string{fx.root} }

func (r *roDiffSeatbelt) run(fx roDiffFixture, command string, timeout time.Duration) ([]roDiffExec, bool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "sandbox-exec", "-p", r.profile, "/bin/bash", "-c", command)
	cmd.Dir, cmd.Env = fx.ws, fx.env()
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = time.Second
	start := time.Now()
	_ = cmd.Run()
	r.windows = append(r.windows, roDiffWindow{command: command, start: start, end: time.Now()})
	return nil, ctx.Err() == context.DeadlineExceeded, nil
}

var roDiffDenial = regexp.MustCompile(`^Sandbox: (\S+)\(\d+\) deny\(\d+\) (\S+) (.*)$`)

// finish reads the tagged denials back from the system log and gives each
// to the command that was running when it happened.
func (r *roDiffSeatbelt) finish() (map[string][]string, error) {
	// The log reaches the store a moment after the event.
	time.Sleep(3 * time.Second)
	if err := r.stopLog(); err != nil {
		return nil, fmt.Errorf("log stream stopped early: %w", err)
	}
	out, err := exec.Command("log", "show", "--style", "ndjson",
		"--start", r.started.Add(-time.Second).Format("2006-01-02 15:04:05"),
		"--predicate", r.predicate).Output()
	if err != nil {
		return nil, fmt.Errorf("log show: %w", err)
	}
	found := map[string][]string{}
	r.live.WriteByte('\n')
	r.live.Write(out)
	sc := bufio.NewScanner(&r.live)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() {
		line := sc.Bytes()
		if len(line) == 0 || line[0] != '{' {
			continue
		}
		var e struct {
			Timestamp    string `json:"timestamp"`
			EventMessage string `json:"eventMessage"`
		}
		if json.Unmarshal(line, &e) != nil {
			continue
		}
		when, err := time.Parse("2006-01-02 15:04:05.000000-0700", e.Timestamp)
		if err != nil {
			continue
		}
		first, _, _ := strings.Cut(e.EventMessage, "\n")
		m := roDiffDenial.FindStringSubmatch(first)
		if m == nil {
			continue
		}
		command := r.windowAt(when)
		if command == "" {
			continue
		}
		if strings.HasPrefix(m[2], "file-write") && !roDiffUserCouldWrite(m[3]) {
			// Opened for writing where this user cannot write anyway
			// (uptime opens /var/run/utmpx so): without Seatbelt the
			// system refuses it the same way, so nothing could change.
			r.refusedAnyway++
			continue
		}
		entry := fmt.Sprintf("%s %s (by %s)", m[2], m[3], m[1])
		if !containsString(found[command], entry) {
			found[command] = append(found[command], entry)
		}
	}
	if r.refusedAnyway > 0 {
		found[""] = []string{fmt.Sprintf("%d write-opens this user could not have made anyway", r.refusedAnyway)}
	}
	return found, sc.Err()
}

// windowAt is the command that was running at when: the window that holds
// it, else the nearest one within 50ms (the log's clock and this one are
// read at slightly different moments).
func (r *roDiffSeatbelt) windowAt(when time.Time) string {
	i := sort.Search(len(r.windows), func(i int) bool { return !r.windows[i].end.Before(when) })
	if i < len(r.windows) && !when.Before(r.windows[i].start) {
		return r.windows[i].command
	}
	const slack = 50 * time.Millisecond
	best, gap := "", slack+1
	for _, j := range []int{i - 1, i} {
		if j < 0 || j >= len(r.windows) {
			continue
		}
		w := r.windows[j]
		d := w.start.Sub(when)
		if when.After(w.end) {
			d = when.Sub(w.end)
		}
		if d <= slack && d < gap {
			best, gap = w.command, d
		}
	}
	return best
}

// roDiffUserCouldWrite reports whether this user could write path, or
// create it when it does not exist, without Seatbelt.
func roDiffUserCouldWrite(path string) bool {
	const wOK = 2
	if err := syscall.Access(path, wOK); err == nil {
		return true
	} else if !os.IsNotExist(err) {
		return false
	}
	return syscall.Access(filepath.Dir(path), wOK) == nil
}

func containsString(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

type roDiffExecRules struct {
	literals []string
}

// roDiffDarwinPrograms are what a command may start: the table's programs
// as this PATH finds them (and the file each link leads to), the developer
// tool xcrun finds behind a /usr/bin stub, and the interpreter a script
// among them names. Nothing else: the stand-ins on PATH are denied like any
// other program, and the denial names them.
func roDiffDarwinPrograms(fx roDiffFixture) roDiffExecRules {
	var r roDiffExecRules
	seen := map[string]bool{}
	add := func(p string) {
		if p != "" && !seen[p] {
			seen[p] = true
			r.literals = append(r.literals, p)
		}
	}
	addReal := func(p string) {
		add(p)
		if real, err := filepath.EvalSymlinks(p); err == nil {
			add(real)
		}
	}
	// The shell every command is handed to, and the launcher behind the
	// developer tools in /usr/bin.
	for _, fixed := range []string{"/bin/bash", "/usr/bin/xcrun"} {
		addReal(fixed)
	}
	path := ""
	for _, e := range fx.env() {
		if v, ok := strings.CutPrefix(e, "PATH="); ok {
			path = v
		}
	}
	look := func(name string) string {
		for _, dir := range filepath.SplitList(path) {
			p := filepath.Join(dir, name)
			if info, err := os.Stat(p); err == nil && !info.IsDir() && info.Mode()&0o111 != 0 {
				return p
			}
		}
		return ""
	}
	names := make([]string, 0, len(readOnlyPrograms()))
	for name, spec := range readOnlyPrograms() {
		if !spec.builtin {
			names = append(names, name)
		}
	}
	names = append(names, "git")
	sort.Strings(names)
	for _, name := range names {
		p := look(name)
		if p == "" {
			continue
		}
		addReal(p)
		if dev, err := exec.Command("xcrun", "--find", name).Output(); err == nil {
			addReal(strings.TrimSpace(string(dev)))
		}
		if interp := roDiffInterpreter(p); interp != "" {
			addReal(interp)
			if strings.HasPrefix(filepath.Base(interp), "perl") {
				// /usr/bin/perl starts the versioned perl beside it.
				matches, _ := filepath.Glob(filepath.Join(filepath.Dir(interp), "perl5*"))
				for _, m := range matches {
					addReal(m)
				}
			}
		}
	}
	return r
}

// roDiffInterpreter returns the program a script's first line names.
func roDiffInterpreter(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	head := make([]byte, 256)
	n, _ := f.Read(head)
	line, _, _ := strings.Cut(string(head[:n]), "\n")
	rest, ok := strings.CutPrefix(line, "#!")
	if !ok {
		return ""
	}
	fields := strings.Fields(rest)
	if len(fields) == 0 {
		return ""
	}
	if filepath.Base(fields[0]) == "env" && len(fields) > 1 {
		if p, err := exec.LookPath(fields[1]); err == nil {
			return p
		}
	}
	return fields[0]
}

// roDiffXcrunCache is the directory xcrun keeps its cache in.
func roDiffXcrunCache() string {
	out, err := exec.Command("getconf", "DARWIN_USER_CACHE_DIR").Output()
	if err != nil {
		return ""
	}
	dir := strings.TrimSpace(string(out))
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		dir = real
	}
	return filepath.Join(dir, "xcrun_db")
}
