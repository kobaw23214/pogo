//go:build linux

package tools

import (
	"encoding/json"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
)

// limitedBash runs command through the bash tool with limits in place of the
// deployment's, and returns its output and details.
func limitedBash(t *testing.T, limits CommandLimits, scope *CommandScope, command string) (string, BashDetails, error) {
	t.Helper()
	saved := commandLimitsForModel
	commandLimitsForModel = func() CommandLimits { return limits }
	t.Cleanup(func() { commandLimitsForModel = saved })
	args, err := json.Marshal(map[string]any{"command": command, "timeout": 60})
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if scope != nil {
		scoped := *scope
		scoped.Cwd = dir
		scope = &scoped
	}
	res, err := (&Bash{Cwd: dir, Scope: scope}).Execute(t.Context(), args)
	details, _ := res.Details.(BashDetails)
	if err != nil {
		return err.Error(), details, err
	}
	return res.Text, details, nil
}

const (
	// grows past 64 MiB and then waits: stopped by a 64 MiB limit long before it ends.
	growsPast64 = `python3 -c 'import time; b = bytearray(300 << 20); time.sleep(20)'; echo finished`
	// 100 forks, each child waiting: refused past a limit of 32.
	forksMany = `python3 -c '
import os, time
n = refused = 0
for i in range(100):
    try:
        pid = os.fork()
    except BlockingIOError:
        refused += 1
        continue
    if pid == 0:
        time.sleep(3)
        os._exit(0)
    n += 1
print("forked", n, "refused", refused)
'`
)

func forked(out string) (n, refused int) {
	for _, line := range strings.Split(out, "\n") {
		if f := strings.Fields(line); len(f) == 4 && f[0] == "forked" && f[2] == "refused" {
			n, _ = strconv.Atoi(f[1])
			refused, _ = strconv.Atoi(f[3])
		}
	}
	return n, refused
}

// A command whose processes grow past the memory limit is stopped, all of it,
// with status 137 and a line saying why; one that stays under runs as it
// would have, its output and its status its own.
func TestACommandOverItsMemoryLimitIsStopped(t *testing.T) {
	requireSandbox(t)
	if !InitSandbox().Proc {
		t.Skip("this sandbox shares the container's /proc, so memory is not sampled")
	}
	out, details, err := limitedBash(t, CommandLimits{MemoryMiB: 64}, nil, growsPast64)
	if err == nil || details.ExitCode != commandStoppedStatus || !strings.Contains(out, "This command was stopped") || strings.Contains(out, "finished") {
		t.Fatalf("over the limit: err %v, status %d, output:\n%s", err, details.ExitCode, out)
	}
	out, details, err = limitedBash(t, CommandLimits{MemoryMiB: 1024}, nil, `python3 -c 'b = bytearray(100 << 20); print("allocated")'; exit 3`)
	if details.ExitCode != 3 || !strings.Contains(out, "allocated") || strings.Contains(out, "stopped") || err == nil {
		t.Fatalf("under the limit: err %v, status %d, output:\n%s", err, details.ExitCode, out)
	}
	// What a signal ends is reported as a shell reports it.
	if _, details, _ := limitedBash(t, CommandLimits{MemoryMiB: 1024}, nil, `kill -TERM $$`); details.ExitCode != 143 {
		t.Errorf("a command its own SIGTERM ended: status %d, want 143", details.ExitCode)
	}
}

// A command may not have more processes and threads than its limit: a fork
// past it fails, inside the command, and the command goes on to report it.
// The limit is the sandbox's own: this test binary's processes do not count.
func TestACommandMayNotStartMoreThanItsTasks(t *testing.T) {
	requireSandbox(t)
	out, _, err := limitedBash(t, CommandLimits{Tasks: 32}, nil, forksMany)
	n, refused := forked(out)
	if err != nil || n == 0 || n >= 32 || refused == 0 || n+refused != 100 {
		t.Fatalf("with 32: forked %d, refused %d, err %v, output:\n%s", n, refused, err, out)
	}
	out, _, err = limitedBash(t, CommandLimits{}, nil, forksMany)
	if n, refused := forked(out); err != nil || n != 100 || refused != 0 {
		t.Fatalf("with no limit: forked %d, refused %d, err %v, output:\n%s", n, refused, err, out)
	}
	// Core dumps are off under the supervisor, whatever this process allows:
	// raised here to as much as it may, so that a command that only inherited
	// its limit would show it.
	var core syscall.Rlimit
	if err := syscall.Getrlimit(syscall.RLIMIT_CORE, &core); err != nil {
		t.Fatal(err)
	}
	if core.Max == 0 {
		t.Skip("core dumps cannot be allowed here, so turning them off cannot be told")
	}
	raised := core
	raised.Cur = core.Max
	if err := syscall.Setrlimit(syscall.RLIMIT_CORE, &raised); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = syscall.Setrlimit(syscall.RLIMIT_CORE, &core) })
	if out, _, _ := limitedBash(t, CommandLimits{}, nil, `ulimit -c`); strings.TrimSpace(out) == "0" {
		t.Fatalf("with core dumps allowed here, an unlimited command reports %q", out)
	}
	if out, _, _ := limitedBash(t, CommandLimits{Tasks: 32}, nil, `ulimit -c; ulimit -u`); strings.Fields(out)[0] != "0" || strings.Fields(out)[1] != "32" {
		t.Errorf("limits seen by the command: %q", out)
	}
}

// The scoped boundary of a multi-account deployment carries the supervisor
// too, bound in like the egress bridge.
func TestTheScopedBoundaryHoldsTheLimits(t *testing.T) {
	requireCommandScopeIntegration(t)
	out, details, err := limitedBash(t, CommandLimits{MemoryMiB: 64}, &CommandScope{}, growsPast64)
	if err == nil || details.ExitCode != commandStoppedStatus || !strings.Contains(out, "This command was stopped") {
		t.Fatalf("over the memory limit: err %v, status %d, output:\n%s", err, details.ExitCode, out)
	}
	out, _, err = limitedBash(t, CommandLimits{Tasks: 32}, &CommandScope{}, forksMany)
	if n, refused := forked(out); err != nil || n == 0 || n >= 32 || refused == 0 {
		t.Fatalf("over the task limit: forked %d, refused %d, err %v, output:\n%s", n, refused, err, out)
	}
}

// Only the commands a model runs get the supervisor: with no limits, and on
// the path a person's terminal takes, the sandbox's command is what it was.
func TestOnlyAModelsCommandsGetTheSupervisor(t *testing.T) {
	requireSandbox(t)
	argv := func(wrap func(*exec.Cmd) error) []string {
		t.Helper()
		cmd := exec.Command("bash", "-c", "true")
		cmd.Dir = t.TempDir()
		if err := wrap(cmd); err != nil {
			t.Fatal(err)
		}
		return cmd.Args
	}
	limited := argv(func(cmd *exec.Cmd) error { return wrapCommandLimited(cmd, "", CommandLimits{Tasks: 32}) })
	at := slices.Index(limited, commandSupervisorFlag)
	if at < 1 || limited[at-1] != commandSupervisorExe() || limited[len(limited)-3] != "bash" {
		t.Errorf("a model's command: %q", limited)
	}
	for name, wrap := range map[string]func(*exec.Cmd) error{
		"no limits":           func(cmd *exec.Cmd) error { return wrapCommandLimited(cmd, "", CommandLimits{}) },
		"a person's terminal": wrapCommand,
	} {
		if args := argv(wrap); slices.Contains(args, commandSupervisorFlag) {
			t.Errorf("%s: the supervisor is in %q", name, args)
		}
	}
}

// A command that ran into its process limit and failed is told what the limit
// is, so that it runs fewer things at once rather than the same again.
func TestATaskLimitIsExplained(t *testing.T) {
	requireSandbox(t)
	out, _, err := limitedBash(t, CommandLimits{Tasks: 16}, nil, `for i in $(seq 1 30); do sleep 1 & done; wait; exit 1`)
	if err == nil || !strings.Contains(out, "at most 16 processes and threads") {
		t.Fatalf("err %v, output:\n%s", err, out)
	}
	out, _, _ = limitedBash(t, CommandLimits{}, nil, `echo 'bash: fork: retry: Resource temporarily unavailable'; exit 1`)
	if strings.Contains(out, "processes and threads") {
		t.Errorf("explained with no limit set:\n%s", out)
	}
}

// statusTool is a declared tool that prints the limits its command runs with.
const statusTool = `{"tools":[{"name":"limits","description":"Print the limits.",
  "inputSchema":{"type":"object","properties":{}},
  "x-pogo-exec":{"argv":["bash","-c","echo tasks=$(ulimit -u) core=$(ulimit -c)"]}}]}`

// A declared tool's command is a model's command too, and runs under the same
// limits, in the plain sandbox and in a scoped boundary.
func TestADeclaredToolRunsUnderTheLimits(t *testing.T) {
	requireSandbox(t)
	saved := commandLimitsForModel
	commandLimitsForModel = func() CommandLimits { return CommandLimits{Tasks: 48} }
	t.Cleanup(func() { commandLimitsForModel = saved })
	loaded, _, diags := LoadSynthTools([]SynthSource{writeManifest(t, "limits", statusTool)})
	if len(diags) != 0 {
		t.Fatal(diags)
	}
	scopes := map[string]*CommandScope{"the plain sandbox": nil}
	if os.Getenv("SCOPE_REQUIRE_SANDBOX") == "1" {
		scopes["a scoped boundary"] = &CommandScope{SpillToHost: true}
	}
	for name, scope := range scopes {
		cwd := t.TempDir()
		if scope != nil {
			scope.Cwd = cwd
		}
		tool, ok := New(Options{Cwd: cwd, Synth: loaded, Scope: scope}).Get("limits")
		if !ok {
			t.Fatal("the declared tool is not registered")
		}
		res, err := tool.Execute(t.Context(), json.RawMessage(`{}`))
		if err != nil || !strings.Contains(res.Text, "tasks=48") || !strings.Contains(res.Text, "core=0") {
			t.Errorf("%s: err %v, output %q", name, err, res.Text)
		}
	}
}
