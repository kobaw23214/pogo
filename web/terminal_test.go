package web

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/yosukeno/pogo/tools"
	"nhooyr.io/websocket"
	"nhooyr.io/websocket/wsjson"
)

// Run through the same PTY and output pump as a real attachment. The marker
// is assembled by printf so the terminal's input echo can't finish the test.
func bashTranscript(t *testing.T, cwd, commands string, scope *tools.CommandScope) string {
	t.Helper()
	if _, err := os.Stat("/bin/bash"); err != nil {
		t.Skip("bash unavailable")
	}
	t.Setenv("SHELL", "/bin/bash")
	if scope == nil {
		t.Setenv("HOME", cwd)
	}
	t.Setenv("LS_COLORS", "")
	t.Setenv("HISTFILE", "/dev/null")
	term, err := startTerminalWithScope(cwd, 120, 24, scope)
	if err != nil {
		t.Fatal(err)
	}
	defer term.Kill()
	if _, err := term.ptm.WriteString(commands + "\nprintf 'finished-%d\\n' 42\n"); err != nil {
		t.Fatal(err)
	}
	deadline := time.After(10 * time.Second)
	for {
		term.backlogMu.Lock()
		out, changed := string(term.backlog), term.changed
		term.backlogMu.Unlock()
		if strings.Contains(out, "finished-42") {
			return out
		}
		select {
		case <-changed:
		case <-term.done:
			t.Fatalf("unexpected exit: %q", out)
		case <-deadline:
			t.Fatalf("terminal timed out: %q", out)
		}
	}
}

func TestTerminalBashColors(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	home := t.TempDir()
	env := filepath.Join(home, "noninteractive")
	if err := os.WriteFile(env, []byte("echo unexpected-startup\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("BASH_ENV", env)
	out := bashTranscript(t, home, `case $- in *p*) exit 99;; esac
printf 'term=%s/%s\n' "$TERM" "$COLORTERM"`, nil)
	if strings.Contains(out, "unexpected-startup") {
		t.Fatalf("bootstrap changed interactive bash behavior: %q", out)
	}
	for _, want := range []string{"\x1b[1;32m", "\x1b[1;34m", "\x1b[0m", "term=xterm-256color/truecolor"} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in %q", want, out)
		}
	}
	if _, err := os.Lstat(filepath.Join(home, ".bashrc")); !os.IsNotExist(err) {
		t.Fatalf("terminal must leave HOME alone: %v", err)
	}
}

func TestTerminalPreservesBashConfigAndOptOut(t *testing.T) {
	home := t.TempDir()
	rc := "PS1='custom> '\nalias ls='echo my-list'\n"
	if err := os.WriteFile(filepath.Join(home, ".bashrc"), []byte(rc), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("NO_COLOR", "")
	out := bashTranscript(t, home, "ls example", nil)
	if !strings.Contains(out, "custom> ") || !strings.Contains(out, "my-list example") {
		t.Fatalf("custom bashrc lost: %q", out)
	}
	if cmd := terminalCommand("/bin/sh"); len(cmd.Args) != 1 {
		t.Fatalf("non-bash shell received bash arguments: %q", cmd.Args)
	}
	t.Setenv("NO_COLOR", "1")
	if cmd := terminalCommand("/bin/bash"); len(cmd.Args) != 1 {
		t.Fatalf("NO_COLOR should retain native shell startup: %q", cmd.Args)
	}
}

func TestTerminalScopedBashColorsOnlyOnTTY(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("requires Linux command scope")
	}
	if err := sessionScopeProbe(); err != nil {
		t.Skipf("command scope unavailable: %v", err)
	}
	if err := exec.Command("ls", "--color=auto", "-d", "/usr").Run(); err != nil {
		t.Skip("ls lacks --color=auto")
	}
	t.Setenv("NO_COLOR", "")
	cwd := t.TempDir()
	out := bashTranscript(t, cwd, `ls -d /usr
printf 'match me\n' | grep match
printf 'pipe<%s>\n' "$(ls -d /usr | cat)"
printf 'match me\n' | grep match > result
printf 'file<%s>\n' "$(cat result)"`, &tools.CommandScope{Cwd: cwd, Home: t.TempDir()})
	for _, want := range []string{"\x1b[1;34m/usr", "\x1b[01;31m", "pipe</usr>", "file<match me>"} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in %q", want, out)
		}
	}
}

// The terminal is the one endpoint that hands out a raw shell; the token gate
// has to cover the upgrade exactly like it covers every other /api route.
func TestTerminalRequiresTheToken(t *testing.T) {
	h := newHarness(t, scriptedTurns(textTurn("hi")))
	sid := h.createSession()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	url := "ws" + strings.TrimPrefix(h.srv.URL, "http") + "/api/sessions/" + sid + "/terminal"
	c, resp, err := websocket.Dial(ctx, url, nil)
	if err == nil {
		c.Close(websocket.StatusNormalClosure, "")
		t.Fatal("dial without a token succeeded, want a 401")
	}
	if resp == nil || resp.StatusCode != 401 {
		t.Fatalf("dial without a token: %+v, want a 401", resp)
	}
}

// A full round trip through a real shell: type a command, read its output.
// The shell is spawned on first attach and cwd'd into the session workspace.
func TestTerminalEchoesBackWhatIsTyped(t *testing.T) {
	h := newHarness(t, scriptedTurns(textTurn("hi")))
	sid := h.createSession()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	url := "ws" + strings.TrimPrefix(h.srv.URL, "http") +
		"/api/sessions/" + sid + "/terminal?token=" + h.token
	c, _, err := websocket.Dial(ctx, url, nil)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer c.Close(websocket.StatusNormalClosure, "")

	if err := wsjson.Write(ctx, c, termMessage{Type: "in", Data: "echo marker-$((40+2))\n"}); err != nil {
		t.Fatalf("write: %v", err)
	}

	deadline := time.After(20 * time.Second)
	var seen strings.Builder
	for !strings.Contains(seen.String(), "marker-42") {
		var m termMessage
		read := make(chan error, 1)
		go func() { read <- wsjson.Read(ctx, c, &m) }()
		select {
		case err := <-read:
			if err != nil {
				t.Fatalf("read: %v (saw so far: %q)", err, seen.String())
			}
		case <-deadline:
			t.Fatalf("never saw the command output; saw %q", seen.String())
		}
		if m.Type == "out" {
			seen.WriteString(m.Data)
		}
	}
}

// Detaching must not kill the shell: the backlog replay is what a reopening
// page repaints from, and it only exists if the pty kept running.
func TestTerminalSurvivesADetach(t *testing.T) {
	h := newHarness(t, scriptedTurns(textTurn("hi")))
	sid := h.createSession()

	url := "ws" + strings.TrimPrefix(h.srv.URL, "http") +
		"/api/sessions/" + sid + "/terminal?token=" + h.token

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	c1, _, err := websocket.Dial(ctx, url, nil)
	if err != nil {
		t.Fatalf("first dial: %v", err)
	}
	if err := wsjson.Write(ctx, c1, termMessage{Type: "in", Data: "echo keeps-$((20+3))\n"}); err != nil {
		t.Fatalf("write: %v", err)
	}
	time.Sleep(500 * time.Millisecond) // let the echo land in the backlog
	c1.Close(websocket.StatusNormalClosure, "")

	// Reattach: the replay should contain the earlier echo.
	c2, _, err := websocket.Dial(ctx, url, nil)
	if err != nil {
		t.Fatalf("second dial: %v", err)
	}
	defer c2.Close(websocket.StatusNormalClosure, "")

	deadline := time.After(20 * time.Second)
	var seen strings.Builder
	for !strings.Contains(seen.String(), "keeps-23") {
		var m termMessage
		read := make(chan error, 1)
		go func() { read <- wsjson.Read(ctx, c2, &m) }()
		select {
		case err := <-read:
			if err != nil {
				t.Fatalf("read: %v (saw so far: %q)", err, seen.String())
			}
		case <-deadline:
			t.Fatalf("reconnect never replayed the backlog; saw %q", seen.String())
		}
		if m.Type == "out" {
			seen.WriteString(m.Data)
		}
	}
}

// Evicting the session kills its shell: no orphaned processes outliving the
// thing that spawned them.
func TestTerminalDiesWithTheSession(t *testing.T) {
	h := newHarness(t, scriptedTurns(textTurn("hi")))
	sid := h.createSession()

	sess := h.session(sid)
	term, err := sess.Terminal()
	if err != nil {
		t.Fatalf("spawn: %v", err)
	}
	h.mgr.evictAll()

	select {
	case <-term.done:
	case <-time.After(5 * time.Second):
		t.Fatal("the shell is still running after its session was evicted")
	}
}
