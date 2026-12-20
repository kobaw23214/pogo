package tools

import (
	"strings"
	"testing"
)

// The defaults come from the container's own limits: half its memory, a
// third of its processes, with floors; and from what the machine has where
// the container sets none.
func TestCommandLimitDefaults(t *testing.T) {
	const gib = int64(1) << 30
	for _, c := range []struct {
		name                     string
		memory, machine, pids    int64
		wantMemoryMiB, wantTasks int
	}{
		{"the deployment's container", 4 * gib, 16 * gib, 768, 2048, 256},
		{"a container with no memory limit", 0, 16 * gib, 768, 8192, 256},
		{"a small container", 256 << 20, 16 * gib, 300, 256, 128},
		{"no limits anywhere", 0, 0, 0, 0, 1024},
		{"a large container", 64 * gib, 256 * gib, 6000, 32768, 2000},
	} {
		got := defaultCommandLimits(c.memory, c.machine, c.pids)
		if got.MemoryMiB != c.wantMemoryMiB || got.Tasks != c.wantTasks {
			t.Errorf("%s: %+v, want %d MiB and %d tasks", c.name, got, c.wantMemoryMiB, c.wantTasks)
		}
	}
}

// The two variables override the defaults; 0 turns a limit off, and a value
// that cannot be read keeps the default rather than taking the limit away.
func TestCommandLimitVariables(t *testing.T) {
	defaults := CommandLimits{MemoryMiB: 2048, Tasks: 256}
	env := func(vars map[string]string) func(string) string { return func(k string) string { return vars[k] } }
	for _, c := range []struct {
		vars map[string]string
		want CommandLimits
	}{
		{nil, defaults},
		{map[string]string{EnvCommandMemory: "512", EnvCommandTasks: "64"}, CommandLimits{512, 64}},
		{map[string]string{EnvCommandMemory: "0"}, CommandLimits{0, 256}},
		{map[string]string{EnvCommandMemory: "0", EnvCommandTasks: "0"}, CommandLimits{}},
		{map[string]string{EnvCommandMemory: "lots", EnvCommandTasks: "-3"}, defaults},
		{map[string]string{EnvCommandTasks: " 100 "}, CommandLimits{2048, 100}},
	} {
		if got := commandLimitsFrom(env(c.vars), defaults); got != c.want {
			t.Errorf("%v: %+v, want %+v", c.vars, got, c.want)
		}
	}
	if (CommandLimits{}).Active() || !(CommandLimits{Tasks: 1}).Active() || !(CommandLimits{MemoryMiB: 1}).Active() {
		t.Error("Active is wrong")
	}
}

// What starts the supervisor: the program, the flag that makes it the
// supervisor, the limits, and the command after "--".
func TestSupervisorArgv(t *testing.T) {
	got := strings.Join(append(supervisorArgv("/usr/local/bin/pogo", CommandLimits{MemoryMiB: 2048, Tasks: 256}), "bash", "-c", "make"), " ")
	if got != "/usr/local/bin/pogo --pogo-command-supervisor -memory-mib 2048 -tasks 256 -- bash -c make" {
		t.Errorf("argv: %s", got)
	}
	if d := describeLimits(CommandLimits{MemoryMiB: 2048, Tasks: 256}); d != "2048 MiB of memory and 256 processes and threads" {
		t.Errorf("described as %q", d)
	}
	if d := describeLimits(CommandLimits{Tasks: 256}); d != "256 processes and threads" {
		t.Errorf("described as %q", d)
	}
}

// A process or thread that could not start for want of room, as the usual
// tools print it, and what only looks like it.
func TestHitTaskLimit(t *testing.T) {
	for _, s := range []string{
		"bash: fork: retry: Resource temporarily unavailable",
		"bash: fork: Resource temporarily unavailable",
		"runtime: failed to create new OS thread (have 12 already; errno=11)\nruntime: may need to increase max user processes (ulimit -u)\nfatal error: newosproc\nresource temporarily unavailable",
		"RuntimeError: can't start new thread",
		"Error: spawn EAGAIN: resource temporarily unavailable",
		"pthread_create failed: Resource temporarily unavailable",
	} {
		if !hitTaskLimit(s) {
			t.Errorf("not read as the task limit: %q", s)
		}
	}
	for _, s := range []string{
		"read: Resource temporarily unavailable",
		"curl: (6) Could not resolve host",
		"fork() is a system call",
		"",
	} {
		if hitTaskLimit(s) {
			t.Errorf("read as the task limit: %q", s)
		}
	}
	if note := tasksNote(256); !strings.Contains(note, "256") || !strings.Contains(note, EnvCommandTasks) {
		t.Errorf("note: %q", note)
	}
	if line := commandStoppedLine(2100, 2048); !strings.Contains(line, "2100 MiB") || !strings.Contains(line, "2048 MiB") || !strings.Contains(line, EnvCommandMemory) {
		t.Errorf("line: %q", line)
	}
}
