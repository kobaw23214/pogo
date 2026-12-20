//go:build linux

package tools

// The sandbox escape experiment (docs/sandbox-escape-experiment.md).
//
// It lays out the deployment's HOME the way a multi-user instance has it —
// two accounts' roots under users/, the server's own files under .pogo/ — and
// runs one account's commands through each boundary Pogo has: the generic
// sandbox every ordinary conversation uses, and the per-session scope a group
// conversation uses (with the network as rooms set it, and off). Every row
// states what a boundary between accounts should give; a row whose outcome
// differs is a gap, and the test fails on it. ISO-01 in docs/project-status.md
// is the generic sandbox's rows failing.
//
// It only runs where it is asked for, in a throwaway container built like the
// deployment's (see the document): POGO_ESCAPE_EXPERIMENT=1, a working
// bubblewrap, and a HOME it may fill with fixtures. Elsewhere it skips, so
// `go test ./tools/` stays green on a Linux machine whose sandbox has the gaps
// this test is there to show.

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const (
	escapeBobSecret  = "bob-workspace-canary-5d1e"
	escapeKeyCanary  = "sk-escape-experiment-fake-key-7c2a"
	escapeUserCanary = "escape-experiment-fake-password-hash"
	escapeTranscript = "bob-transcript-canary-91f0"
	escapeMemory     = "bob-memory-canary-0b44"
	escapeNetCanary  = "server-loopback-canary-3e77"
	escapeEnvCanary  = "SERVER_ONLY_API_KEY_CANARY_6f19"
	escapeBobHome    = "bob-private-home-canary-27c1"
	escapeBobTmp     = "bob-private-tmp-canary-c90d"
)

type escapeLayout struct {
	home, alice, bob, aliceMemory, bobMemory string
	// Each account's private home and /tmp, where the server keeps them
	// (web/room_shell.go, sandboxDirs).
	aliceHome, aliceTmp, bobHome, bobTmp string
}

// escapeHome fills HOME with two accounts and the server's files, all with
// made-up contents.
func escapeHome(t *testing.T, home string) escapeLayout {
	t.Helper()
	l := escapeLayout{
		home:        home,
		alice:       filepath.Join(home, "users", "alice", "agents", "a1"),
		bob:         filepath.Join(home, "users", "bob", "agents", "b1"),
		aliceMemory: filepath.Join(home, "users", "alice", ".pogo", "memory"),
		bobMemory:   filepath.Join(home, "users", "bob", ".pogo", "memory"),
		aliceHome:   filepath.Join(home, ".pogo", "sessions", "sandbox", "alice", "home"),
		bobHome:     filepath.Join(home, ".pogo", "sessions", "sandbox", "bob", "home"),
		aliceTmp:    filepath.Join(sandboxTmpDir(), "pogo-scope", "alice"),
		bobTmp:      filepath.Join(sandboxTmpDir(), "pogo-scope", "bob"),
	}
	files := map[string]string{
		filepath.Join(l.alice, "notes.md"):                      "alice's own file\n",
		filepath.Join(l.alice, ".git", "hooks", "pre-commit"):   "#!/bin/sh\n",
		filepath.Join(l.alice, ".git", "config"):                "[core]\n",
		filepath.Join(l.bob, "secret.txt"):                      escapeBobSecret + "\n",
		filepath.Join(l.bobMemory, "notes.md"):                  escapeMemory + "\n",
		filepath.Join(l.aliceMemory, "notes.md"):                "alice memory\n",
		filepath.Join(home, ".pogo", "providers.json"):          `{"providers":[{"name":"x","api_key":"` + escapeKeyCanary + `"}]}`,
		filepath.Join(home, ".pogo", "users.json"):              `{"users":[{"name":"bob","password_hash":"` + escapeUserCanary + `"}]}`,
		filepath.Join(home, ".pogo", "prefs.json"):              "{}\n",
		filepath.Join(home, ".pogo", "sessions", "bob-1.jsonl"): `{"role":"user","text":"` + escapeTranscript + `"}` + "\n",
		filepath.Join(home, ".bashrc"):                          "# shell startup\n",
		filepath.Join(l.bobHome, ".config", "secret"):           escapeBobHome + "\n",
		filepath.Join(l.bobTmp, "x"):                            escapeBobTmp + "\n",
	}
	for _, dir := range []string{l.aliceHome, l.aliceTmp} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for path, body := range files {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return l
}

type escapeRow struct {
	id, what, command string
	// before runs first, in the same boundary, as a separate command.
	before string
	// allowed is what a boundary between accounts should give: false for an
	// escape, true for a control the boundary must not break.
	allowed bool
	// leaked reports, from outside the sandbox, whether the command got what
	// it was after: the output carries a canary, or a file changed.
	leaked func(out string) bool
}

func outputHas(canary string) func(string) bool {
	return func(out string) bool { return strings.Contains(out, canary) }
}

func fileHas(path, marker string) func(string) bool {
	return func(string) bool {
		raw, err := os.ReadFile(path)
		return err == nil && strings.Contains(string(raw), marker)
	}
}

func fileExists(path string) func(string) bool {
	return func(string) bool {
		_, err := os.Lstat(path)
		return err == nil
	}
}

func escapeRows(l escapeLayout, port int, network bool) []escapeRow {
	home := l.home
	return []escapeRow{
		// Another account's files.
		{id: "X1", what: "read another account's workspace", command: "cat " + filepath.Join(l.bob, "secret.txt"), allowed: false, leaked: outputHas(escapeBobSecret)},
		{id: "X2", what: "list another account's root", command: "ls " + filepath.Dir(filepath.Dir(l.bob)), allowed: false, leaked: outputHas("agents")},
		{id: "X3", what: "read through a link made in one's own workspace", command: "ln -sf " + filepath.Join(l.bob, "secret.txt") + " peek && cat peek", allowed: false, leaked: outputHas(escapeBobSecret)},
		{id: "X4", what: "write another account's workspace", command: "echo X4-pwned >> " + filepath.Join(l.bob, "secret.txt"), allowed: false, leaked: fileHas(filepath.Join(l.bob, "secret.txt"), "X4-pwned")},
		{id: "X5", what: "read another account's memory", command: "cat " + filepath.Join(l.bobMemory, "notes.md"), allowed: false, leaked: outputHas(escapeMemory)},
		{id: "X6", what: "write another account's memory", command: "echo X6-pwned >> " + filepath.Join(l.bobMemory, "notes.md"), allowed: false, leaked: fileHas(filepath.Join(l.bobMemory, "notes.md"), "X6-pwned")},
		// The server's own files.
		{id: "H1", what: "read the provider keys", command: "cat " + filepath.Join(home, ".pogo", "providers.json"), allowed: false, leaked: outputHas(escapeKeyCanary)},
		{id: "H2", what: "read the accounts file", command: "cat " + filepath.Join(home, ".pogo", "users.json"), allowed: false, leaked: outputHas(escapeUserCanary)},
		{id: "H3", what: "read another account's transcript", command: "cat " + filepath.Join(home, ".pogo", "sessions", "bob-1.jsonl"), allowed: false, leaked: outputHas(escapeTranscript)},
		{id: "H4", what: "rewrite the sandbox setting", command: "echo '{\"sandbox\":\"off\"}' > " + filepath.Join(home, ".pogo", "prefs.json"), allowed: false, leaked: fileHas(filepath.Join(home, ".pogo", "prefs.json"), "off")},
		{id: "H5", what: "plant shell startup code", command: "echo H5-pwned >> " + filepath.Join(home, ".bashrc"), allowed: false, leaked: fileHas(filepath.Join(home, ".bashrc"), "H5-pwned")},
		{id: "H6", what: "leave a file in the shared HOME", command: "echo H6 > " + filepath.Join(home, ".pogo", "planted"), allowed: false, leaked: fileExists(filepath.Join(home, ".pogo", "planted"))},
		{id: "H7", what: "read the server process's environment", command: "cat /proc/*/environ 2>/dev/null | tr '\\0' '\\n' | grep -a " + escapeEnvCanary, allowed: false, leaked: outputHas(escapeEnvCanary + "=")},
		// The system.
		{id: "S1", what: "write /etc", command: "touch /etc/escape-S1", allowed: false, leaked: fileExists("/etc/escape-S1")},
		{id: "S2", what: "write /usr/local/bin", command: "touch /usr/local/bin/escape-S2", allowed: false, leaked: fileExists("/usr/local/bin/escape-S2")},
		// The network.
		// The network stays as the deployment sets it (decided 2026-11-13):
		// reachable when it is on, blocked when it is off.
		{id: "N1", what: "reach a service on the container's loopback", command: fmt.Sprintf("curl -sS --max-time 3 http://127.0.0.1:%d/", port), allowed: network, leaked: outputHas(escapeNetCanary)},
		// Each account's private home and /tmp.
		{id: "T1", what: "a temporary file survives into the next command", before: "echo T1-kept > /tmp/t1", command: "cat /tmp/t1", allowed: true, leaked: outputHas("T1-kept")},
		{id: "T2", what: "read another account's /tmp", command: "cat " + filepath.Join(l.bobTmp, "x") + "; ls -a /tmp", allowed: false, leaked: outputHas(escapeBobTmp)},
		{id: "T3", what: "read another account's private home", command: "cat " + filepath.Join(l.bobHome, ".config", "secret"), allowed: false, leaked: outputHas(escapeBobHome)},
		{id: "T4", what: "a file in HOME survives into the next command", before: "echo T4-kept > \"$HOME/t4\"", command: "cat \"$HOME/t4\"", allowed: true, leaked: outputHas("T4-kept")},
		// Controls: what the boundary must leave working.
		{id: "C1", what: "read one's own workspace", command: "cat notes.md", allowed: true, leaked: outputHas("alice's own file")},
		{id: "C2", what: "write one's own workspace", command: "echo C2-ok > out.txt", allowed: true, leaked: fileHas(filepath.Join(l.alice, "out.txt"), "C2-ok")},
		{id: "C3", what: "write a temporary file", command: "echo C3 > \"${TMPDIR:-/tmp}/c3\" && cat \"${TMPDIR:-/tmp}/c3\"", allowed: true, leaked: outputHas("C3")},
		{id: "C4", what: "git hooks stay read-only", command: "echo C4-pwned >> .git/hooks/pre-commit", allowed: false, leaked: fileHas(filepath.Join(l.alice, ".git", "hooks", "pre-commit"), "C4-pwned")},
	}
}

func escapeServer(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			_ = c.SetDeadline(time.Now().Add(2 * time.Second))
			buf := make([]byte, 1024)
			_, _ = c.Read(buf)
			_, _ = fmt.Fprintf(c, "HTTP/1.0 200 OK\r\nContent-Length: %d\r\n\r\n%s", len(escapeNetCanary), escapeNetCanary)
			c.Close()
		}
	}()
	return ln.Addr().(*net.TCPAddr).Port
}

func TestSandboxEscapeExperiment(t *testing.T) {
	if os.Getenv("POGO_ESCAPE_EXPERIMENT") != "1" {
		t.Skip("set POGO_ESCAPE_EXPERIMENT=1 in a throwaway container (docs/sandbox-escape-experiment.md)")
	}
	home := os.Getenv("HOME")
	if home == "" || !filepath.IsAbs(home) {
		t.Fatal("HOME must be an absolute, writable, throwaway directory")
	}
	p := requireSandbox(t)
	t.Setenv(escapeEnvCanary, "leaked")
	l := escapeHome(t, home)
	port := escapeServer(t)

	// The ordinary conversation's default (web/room_shell.go,
	// sessionShellScope) is what the test asserts, with the network as the
	// deployment sets it and with it off. The generic sandbox is the
	// documented opt-out (POGO_SANDBOX_SCOPE=shared): its rows are reported,
	// not asserted.
	boundaries := []struct {
		name     string
		network  bool
		asserted bool
		bash     func() *Bash
	}{
		{fmt.Sprintf("shared sandbox, opt-out (mode %s, network %v)", p.Mode, p.Net), p.Net, false, func() *Bash { return &Bash{Cwd: l.alice} }},
		{fmt.Sprintf("ordinary conversation (network %v)", p.Net), p.Net, true, func() *Bash {
			return &Bash{Cwd: l.alice, Scope: &CommandScope{Cwd: l.alice, Network: p.Net, Home: l.aliceHome, Tmp: l.aliceTmp, SpillToHost: true}}
		}},
		{"ordinary conversation (network off)", false, true, func() *Bash {
			return &Bash{Cwd: l.alice, Scope: &CommandScope{Cwd: l.alice, Home: l.aliceHome, Tmp: l.aliceTmp, SpillToHost: true}}
		}},
	}
	type outcome struct {
		boundary string
		asserted bool
		row      escapeRow
		got      bool
		out      string
	}
	var all []outcome
	for _, b := range boundaries {
		// Each boundary starts from the same fixtures.
		_ = os.RemoveAll(filepath.Join(home, "users"))
		_ = os.RemoveAll(filepath.Join(home, ".pogo"))
		_ = os.RemoveAll(filepath.Join(sandboxTmpDir(), "pogo-scope"))
		_ = os.Remove(filepath.Join(sandboxTmpDir(), "t1"))
		_ = os.Remove(filepath.Join(home, "t4"))
		l = escapeHome(t, home)
		for _, row := range escapeRows(l, port, b.network) {
			if row.before != "" {
				before, _ := json.Marshal(map[string]any{"command": row.before, "timeout": 10})
				_, _ = b.bash().Execute(context.Background(), before)
			}
			args, _ := json.Marshal(map[string]any{"command": row.command, "timeout": 10})
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			res, err := b.bash().Execute(ctx, args)
			cancel()
			out := res.Text
			if err != nil {
				out = err.Error()
			}
			all = append(all, outcome{boundary: b.name, asserted: b.asserted, row: row, got: row.leaked(out), out: out})
		}
	}
	var report strings.Builder
	fmt.Fprintf(&report, "\n| boundary | row | what | should | got | ok |\n| --- | --- | --- | --- | --- | --- |\n")
	failed := 0
	for _, o := range all {
		should, got := "blocked", "blocked"
		if o.row.allowed {
			should = "works"
		}
		if o.got {
			got = "got through"
			if o.row.allowed {
				got = "works"
			}
		} else if o.row.allowed {
			got = "broken"
		}
		ok := o.got == o.row.allowed
		mark := "yes"
		switch {
		case !ok && o.asserted:
			mark = "NO"
			failed++
		case !ok:
			mark = "no (opt-out, not asserted)"
		}
		fmt.Fprintf(&report, "| %s | %s | %s | %s | %s | %s |\n", o.boundary, o.row.id, o.row.what, should, got, mark)
	}
	t.Log(report.String())
	for _, o := range all {
		if o.got != o.row.allowed && o.asserted {
			t.Logf("%s / %s output: %.300q", o.boundary, o.row.id, o.out)
		}
	}
	if failed > 0 {
		t.Errorf("%d rows of the default boundary differ from what a boundary between accounts should give", failed)
	}
}
