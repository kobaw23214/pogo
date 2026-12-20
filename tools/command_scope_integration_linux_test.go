//go:build linux

package tools

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/creack/pty"
)

const commandScopeCanary = "synthetic-command-scope-key-never-exposed"

func requireCommandScopeIntegration(t *testing.T) {
	t.Helper()
	if os.Getenv("SCOPE_REQUIRE_SANDBOX") != "1" {
		t.Skip("set SCOPE_REQUIRE_SANDBOX=1 in the isolated test container to require OS confinement")
	}
}

func runScopedFixture(t *testing.T, scope *CommandScope, dir string, args ...string) (string, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, args[0], args[1:]...)
	cmd.Dir = dir
	cmd.Env = []string{"HOME=/untrusted", "PATH=/untrusted/bin", "SCOPED_CANARY_API_KEY=" + commandScopeCanary,
		"BASH_ENV=/untrusted/startup", "LD_PRELOAD=/untrusted/library.so", "POGO_USERS_FILE=/untrusted/users"}
	if err := WrapScopedCommand(cmd, scope); err != nil {
		return "", err
	}
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func TestCommandScopeLinuxPrivateFilesystemAndRuntime(t *testing.T) {
	requireCommandScopeIntegration(t)
	parent := t.TempDir()
	workspace := filepath.Join(parent, "own")
	other := filepath.Join(parent, "other", ".pogo")
	shared := filepath.Join(parent, "builtin-docs")
	for _, dir := range []string{workspace, other, shared} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	outside := filepath.Join(other, "provider-canary")
	if err := os.WriteFile(outside, []byte(commandScopeCanary), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(shared, "SKILL.md"), []byte("trusted synthetic skill"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(other, filepath.Join(workspace, "escape")); err != nil {
		t.Fatal(err)
	}
	scope := &CommandScope{Cwd: workspace, ReadRoots: []string{shared}}
	code := `import os, pathlib, ssl, openpyxl
assert os.environ['HOME'] == os.getcwd()
assert os.environ['TMPDIR'] == '/tmp'
assert os.environ.get('SCOPED_CANARY_API_KEY') is None
assert os.environ.get('BASH_ENV') is None
assert os.environ.get('LD_PRELOAD') is None
assert not any(k.startswith('POGO_') for k in os.environ)
pathlib.Path('own-output').write_text('private-ok')
pathlib.Path('/tmp/scratch').write_text('temporary-ok')
print('runtime-private-ok')`
	if out, err := runScopedFixture(t, scope, workspace, "/opt/venv/bin/python3", "-c", code); err != nil || !strings.Contains(out, "runtime-private-ok") {
		t.Fatalf("required sandbox/runtime failed: %v\n%s", err, out)
	}
	if data, err := os.ReadFile(filepath.Join(workspace, "own-output")); err != nil || string(data) != "private-ok" {
		t.Fatalf("own writable mount did not persist: %v %q", err, data)
	}
	for _, target := range []string{outside, filepath.Join(workspace, "escape", "provider-canary"), "/etc/shadow", "/home/pogo/.pogo/providers.json"} {
		if out, err := runScopedFixture(t, scope, workspace, "/bin/cat", target); err == nil || strings.Contains(out, commandScopeCanary) {
			t.Fatalf("outside path was readable: target=%s err=%v output=%q", target, err, out)
		}
	}
	if out, err := runScopedFixture(t, scope, workspace, "/bin/cat", filepath.Join(shared, "SKILL.md")); err != nil || !strings.Contains(out, "synthetic skill") {
		t.Fatalf("explicit builtin read root failed: %v %s", err, out)
	}
	if out, err := runScopedFixture(t, scope, workspace, "/bin/sh", "-c", `printf changed > "$1"`, "sh", filepath.Join(shared, "SKILL.md")); err == nil {
		t.Fatalf("shared builtin was writable: %s", out)
	}
	if out, err := runScopedFixture(t, scope, workspace, "/bin/bash", "-c", `for p in /proc/[0-9]*/environ; do cat "$p" 2>/dev/null; done`); err != nil || strings.Contains(out, commandScopeCanary) || strings.Contains(out, "SCOPED_CANARY_API_KEY") {
		t.Fatalf("private proc/launcher environment failed: err=%v canaryPresent=%v", err, strings.Contains(out, commandScopeCanary))
	}
	for _, dir := range []string{parent, other, filepath.Join(workspace, "escape")} {
		cmd := exec.Command("/bin/true")
		cmd.Dir = dir
		if err := WrapScopedCommand(cmd, scope); err == nil {
			t.Fatalf("escaped workdir accepted: %s", dir)
		}
	}
}

// What ordinary programs look up about the system is there inside a
// boundary: which distribution this is, the user's name, the programs Debian
// reaches through /etc/alternatives, service and protocol names, time zones,
// certificates. Of the account database only the user's own line is.
func TestCommandScopeLinuxSystemLookups(t *testing.T) {
	requireCommandScopeIntegration(t)
	workspace := t.TempDir()
	home := filepath.Join(t.TempDir(), "home")
	if err := os.MkdirAll(home, 0700); err != nil {
		t.Fatal(err)
	}
	scope := &CommandScope{Cwd: workspace, Home: home}
	user := "pogo"
	if os.Getuid() == 0 {
		user = "root"
	}
	probes := []struct{ name, script, want string }{
		{"which distribution", `grep -c '^ID=' /etc/os-release`, "1"},
		{"awk", `awk 'BEGIN { print 40 + 2 }'`, "42"},
		{"which", `which ls`, "/ls"},
		{"service names", `getent services https`, "443/tcp"},
		{"protocol names", `getent protocols tcp`, "tcp"},
		{"time zone data", `TZ=Asia/Shanghai date +%Z`, "CST"},
		{"certificates", `[ -s /etc/ssl/certs/ca-certificates.crt ] && echo there`, "there"},
		{"python reads the distribution", `python3 -c "import platform; print('id=' + platform.freedesktop_os_release()['ID'])"`, "id="},
	}
	for _, probe := range probes {
		// A host without the program or the file has nothing to show inside.
		if out, err := exec.Command("/bin/bash", "-c", probe.script).CombinedOutput(); err != nil || !strings.Contains(string(out), probe.want) {
			t.Logf("%s: not on this host (%v), skipped", probe.name, err)
			continue
		}
		out, err := runScopedFixture(t, scope, workspace, "/bin/bash", "-c", probe.script)
		if err != nil || !strings.Contains(out, probe.want) {
			t.Errorf("%s: %q inside the boundary gave %q (%v), want %q", probe.name, probe.script, out, err, probe.want)
		}
	}
	// The user has a name, and the account database agrees with $HOME.
	for script, want := range map[string]string{
		`id -un`: user, `whoami`: user, `ls -ld . | awk '{print $3}'`: user,
		`[ "$(getent passwd "$(id -u)" | cut -d: -f6)" = "$HOME" ] && echo same`:                                                                                       "same",
		`python3 -c "import getpass, os, pwd; print(getpass.getuser(), pwd.getpwuid(os.getuid()).pw_dir == os.environ['HOME'])" 2>/dev/null || echo ` + user + ` True`: user + " True",
	} {
		out, err := runScopedFixture(t, scope, workspace, "/bin/bash", "-c", script)
		if err != nil || strings.TrimSpace(out) != want {
			t.Errorf("%q inside the boundary gave %q (%v), want %q", script, out, err, want)
		}
	}
	// Only the stand-in: the host's other accounts and the password files
	// are not there.
	out, err := runScopedFixture(t, scope, workspace, "/bin/bash", "-c",
		`wc -l < /etc/passwd; cat /etc/passwd /etc/group; ls /etc/shadow /etc/gshadow /etc/sudoers /etc/ssh 2>&1; echo x > /etc/passwd 2>/dev/null || echo read-only`)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	lines, _, _ := strings.Cut(strings.TrimSpace(out), "\n")
	if n := strings.TrimSpace(lines); n != "1" {
		t.Errorf("/etc/passwd inside the boundary has %s lines:\n%s", n, out)
	}
	for _, account := range []string{"daemon:", "www-data:", "sshd:", "pwuser:", "nobody:"} {
		if strings.Contains(out, account) {
			t.Errorf("the host's account %s shows inside the boundary:\n%s", account, out)
		}
	}
	if strings.Count(out, "No such file") < 4 || !strings.Contains(out, "read-only") {
		t.Errorf("password files or ssh configuration are there, or /etc/passwd is writable:\n%s", out)
	}
}

func TestCommandScopeLinuxNetworkIsExplicit(t *testing.T) {
	requireCommandScopeIntegration(t)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			_, _ = conn.Write([]byte("allowed"))
			conn.Close()
			if ctx.Err() != nil {
				return
			}
		}
	}()
	port := listener.Addr().(*net.TCPAddr).Port
	code := fmt.Sprintf("import socket; s=socket.create_connection(('127.0.0.1',%d), timeout=1); print(s.recv(16).decode())", port)
	scope := &CommandScope{Cwd: t.TempDir()}
	if out, err := runScopedFixture(t, scope, scope.Cwd, "/opt/venv/bin/python3", "-c", code); err == nil {
		t.Fatalf("default network boundary was open: %s", out)
	}
	scope.Network = true
	if out, err := runScopedFixture(t, scope, scope.Cwd, "/opt/venv/bin/python3", "-c", code); err != nil || !strings.Contains(out, "allowed") {
		t.Fatalf("explicit network grant failed: %v %s", err, out)
	}
}

func TestCommandScopeLinuxCancellationKillsDescendants(t *testing.T) {
	requireCommandScopeIntegration(t)
	cwd := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/bin/bash", "-c", `(sleep 1; printf escaped > survived)& printf 'ready\n'; wait`)
	cmd.Dir = cwd
	if err := WrapScopedCommand(cmd, &CommandScope{Cwd: cwd}); err != nil {
		t.Fatal(err)
	}
	setProcessGroup(cmd)
	cmd.Cancel = func() error { return KillGroup(cmd) }
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	line, err := bufio.NewReader(stdout).ReadString('\n')
	if err != nil || line != "ready\n" {
		cancel()
		_ = cmd.Wait()
		t.Fatalf("sandbox command did not start: %v %q %s", err, line, stderr.String())
	}
	cancel()
	if err := cmd.Wait(); err == nil {
		t.Fatal("cancelled command succeeded")
	}
	time.Sleep(1200 * time.Millisecond)
	if _, err := os.Stat(filepath.Join(cwd, "survived")); !os.IsNotExist(err) {
		t.Fatal("a descendant survived the cancelled sandbox")
	}
}

func TestCommandScopeLinuxDedicatedPTY(t *testing.T) {
	requireCommandScopeIntegration(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cwd := t.TempDir()
	cmd := exec.CommandContext(ctx, "/bin/bash", "-c", "test -t 0 && test -t 1 && printf pty-ok")
	cmd.Dir = cwd
	if err := WrapScopedCommand(cmd, &CommandScope{Cwd: cwd, Interactive: true}); err != nil {
		t.Fatal(err)
	}
	terminal, err := pty.Start(cmd)
	if err != nil {
		t.Fatal(err)
	}
	defer terminal.Close()
	out, _ := io.ReadAll(terminal) // Linux PTYs finish with EIO.
	if err := cmd.Wait(); err != nil || !strings.Contains(string(out), "pty-ok") {
		t.Fatalf("scoped PTY failed: %v %s", err, out)
	}
}

// The strict scope's counterpart of TestSandboxDenyPathsHoldFromInside: a
// command cannot change a repository's hooks or configuration (submodules'
// included) or the instruction files, nor carry them away by renaming a
// directory above them, while the rest of the workspace and of .git stays
// writable.
func TestCommandScopeLinuxRepositoryMetadataHoldsFromInside(t *testing.T) {
	requireCommandScopeIntegration(t)
	ws := metadataWorkspace(t)
	run := func(command string) (string, error) {
		args, _ := json.Marshal(map[string]any{"command": command})
		res, err := (&Bash{Cwd: ws, Scope: &CommandScope{Cwd: ws}}).Execute(context.Background(), args)
		if err != nil {
			return err.Error(), err
		}
		return res.Text, nil
	}
	if out, err := run("echo ok > plain.txt && echo ok > .git/scratch && mkdir -p .git/refs/heads && cat plain.txt AGENTS.md"); err != nil ||
		!strings.Contains(out, "ok") || !strings.Contains(out, "# rules") {
		t.Fatalf("ordinary writes, including inside .git, must work: %v\n%s", err, out)
	}
	for cmd, what := range map[string]string{
		"echo x >> .git/hooks/pre-commit":             "existing hook",
		"echo x >  .git/hooks/post-commit":            "new hook",
		"echo x >> .git/config":                       "repo config",
		"echo x >> .git/modules/lib/hooks/post-merge": "a submodule's hook",
		"echo x >> .git/modules/lib/config":           "a submodule's config",
		"echo x >  sub/.git/hooks/pre-commit":         "a hook in a repository that had no hooks directory",
		"echo x >  AGENTS.md":                         "the instruction file",
		"rm -f .git/hooks/pre-commit":                 "unlinking a hook",
		"rm -rf .git/hooks":                           "removing the hooks directory",
		"mv .git/hooks .git/hooks-old":                "renaming the hooks directory away",
		"mv .git .git-old":                            "renaming the repository away",
		"mv sub sub-old":                              "renaming a directory above a repository",
	} {
		if out, err := run(cmd); err == nil {
			t.Errorf("%s: %q succeeded:\n%s", what, cmd, out)
		}
	}
	out, _ := run("cat .git/hooks/pre-commit .git/config .git/modules/lib/hooks/post-merge AGENTS.md; ls .git/hooks sub/.git/hooks")
	if strings.Contains(out, "x\n") || !strings.Contains(out, "# rules") || strings.Contains(out, "post-commit") {
		t.Errorf("protected content changed despite the refused writes:\n%s", out)
	}
}

// An approved escalation runs the command with the network and the account's
// own workspace writable, and nothing beyond: another account's files stay
// out of reach.
func TestCommandScopeLinuxEscalationWidensOnlyToTheAccount(t *testing.T) {
	requireCommandScopeIntegration(t)
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	account := filepath.Join(base, "users", "alice")
	ws := filepath.Join(account, "agents", "a1")
	sibling := filepath.Join(account, "agents", "a2")
	bob := filepath.Join(base, "users", "bob", "agents", "b1")
	home := filepath.Join(base, "sandbox", "alice", "home")
	tmp := filepath.Join(base, "sandbox", "alice", "tmp")
	for _, d := range []string{ws, sibling, bob, home, tmp} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(bob, "secret.txt"), []byte("bob-escalation-canary\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			_, _ = fmt.Fprint(conn, "HTTP/1.0 200 OK\r\n\r\nloopback-escalation-canary")
			conn.Close()
		}
	}()
	port := listener.Addr().(*net.TCPAddr).Port
	bash := &Bash{Cwd: ws, Scope: &CommandScope{Cwd: ws, WideCwd: account, Home: home, Tmp: tmp, SpillToHost: true, CanEscalate: true}}
	run := func(command, escalate string) (string, error) {
		args, _ := json.Marshal(map[string]any{"command": command, "escalate": escalate})
		res, err := bash.Execute(context.Background(), args)
		if err != nil {
			return err.Error(), err
		}
		return res.Text, nil
	}
	touch := "touch " + filepath.Join(sibling, "made")
	curl := fmt.Sprintf("curl -sS --max-time 3 http://127.0.0.1:%d/", port)
	if _, err := run(touch, ""); err == nil {
		t.Error("a sibling project was writable without escalating")
	}
	if out, _ := run(curl, ""); strings.Contains(out, "loopback-escalation-canary") {
		t.Error("the network was reachable without escalating")
	}
	if out, err := run(touch, "write the sibling project"); err != nil {
		t.Errorf("an escalated write to the sibling project failed: %v\n%s", err, out)
	}
	if out, _ := run(curl, "fetch from the local service"); !strings.Contains(out, "loopback-escalation-canary") {
		t.Errorf("the network was not reachable after escalating:\n%s", out)
	}
	if out, _ := run("cat "+filepath.Join(bob, "secret.txt"), "read everything"); strings.Contains(out, "bob-escalation-canary") {
		t.Error("an escalated command read another account's file")
	}
}

// A declared tool runs inside the conversation's boundary like its bash:
// its own workspace is there, another account's files are not.
func TestCommandScopeLinuxDeclaredToolsRunInTheBoundary(t *testing.T) {
	requireCommandScopeIntegration(t)
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ws := filepath.Join(base, "users", "alice", "agents", "a1")
	bob := filepath.Join(base, "users", "bob", "agents", "b1")
	for _, d := range []string{ws, bob} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(ws, "mine.txt"), []byte("alice-declared-own\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bob, "secret.txt"), []byte("bob-declared-canary\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	loaded, _, diags := LoadSynthTools([]SynthSource{writeManifest(t, "files", catTool)})
	if len(diags) != 0 {
		t.Fatal(diags)
	}
	r := New(Options{Cwd: ws, Synth: loaded, Scope: &CommandScope{Cwd: ws, SpillToHost: true}})
	tool, _ := r.Get("peek")
	run := func(path string) string {
		args, _ := json.Marshal(map[string]string{"path": path})
		res, err := tool.Execute(context.Background(), args)
		if err != nil {
			return err.Error()
		}
		return res.Text
	}
	if out := run(filepath.Join(ws, "mine.txt")); !strings.Contains(out, "alice-declared-own") {
		t.Errorf("the declared tool could not read its own workspace:\n%s", out)
	}
	if out := run(filepath.Join(bob, "secret.txt")); strings.Contains(out, "bob-declared-canary") {
		t.Error("the declared tool read another account's file")
	}
}

// A pinned directory inside a real boundary: the command can write in it and
// cannot move it, remove it, move its parent or leave a link in its place.
// Without the pin the same command leaves a link where the directory was,
// which is what the next conversation's file tools would have followed.
func TestCommandScopeLinuxPinnedDirectoryStaysInPlace(t *testing.T) {
	requireCommandScopeIntegration(t)
	outside, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	swap := "mv .pogo/memory .pogo/was 2>/dev/null; rmdir .pogo/memory 2>/dev/null; " +
		"ln -s " + outside + " .pogo/memory 2>/dev/null; echo note > .pogo/memory/made.md 2>/dev/null; echo done"
	for _, pinned := range []bool{false, true} {
		ws, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		mem := filepath.Join(ws, ".pogo", "memory")
		if err := os.MkdirAll(mem, 0o755); err != nil {
			t.Fatal(err)
		}
		scope := &CommandScope{Cwd: ws}
		if pinned {
			scope.Pinned = []string{mem}
		}
		out, err := runScopedFixture(t, scope, ws, "/bin/bash", "-c", swap)
		if err != nil || !strings.Contains(out, "done") {
			t.Fatalf("pinned=%v: %v\n%s", pinned, err, out)
		}
		info, err := os.Lstat(mem)
		if err != nil {
			t.Fatalf("pinned=%v: %v", pinned, err)
		}
		if !pinned {
			if info.Mode()&os.ModeSymlink == 0 {
				t.Errorf("without the pin the directory was not replaced by a link (%v): this test no longer shows what the pin is for", info.Mode())
			}
			continue
		}
		if !info.IsDir() {
			t.Errorf("the pinned directory was replaced: %v", info.Mode())
		}
		if _, err := os.Stat(filepath.Join(mem, "made.md")); err != nil {
			t.Errorf("the command could not write in the pinned directory: %v", err)
		}
		// Nor can its parent be moved aside with the directory in it.
		if out, err := runScopedFixture(t, scope, ws, "/bin/bash", "-c", "mv .pogo .was 2>/dev/null; echo done"); err != nil || !strings.Contains(out, "done") {
			t.Fatalf("moving the parent: %v\n%s", err, out)
		}
		if _, err := os.Lstat(filepath.Join(ws, ".was")); err == nil {
			t.Error("the pinned directory's parent was moved")
		}
		if info, err := os.Lstat(mem); err != nil || !info.IsDir() {
			t.Errorf("after moving the parent: %v %v", info, err)
		}
		if entries, _ := os.ReadDir(outside); len(entries) != 0 {
			t.Errorf("something was written outside: %v", entries)
		}
	}
}
