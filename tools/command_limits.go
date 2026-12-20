package tools

import (
	"fmt"
	"strconv"
	"strings"
)

// Limits on what one command the model runs may take of the machine it
// shares with everyone else's (review finding 7). The deployment's container
// has a memory limit and a process limit for all of it together — the server,
// every conversation, every command — and nothing in between: one `npm run
// build` that grows without end, or a loop that forks, takes the container's
// whole share, and the first thing to go short is the server itself. The
// kernel's out-of-memory killer picks the largest process in the container;
// that may well be the server. A Go server that cannot start a thread stops.
//
// Each command the model runs in a sandbox now has two limits of its own:
//
//   - Tasks: the processes and threads it may have at once. A hard limit
//     (RLIMIT_NPROC), set inside the command's sandbox, where the kernel counts
//     only that sandbox's processes (measured 2026-12-04 in the deployment's
//     container: with 80 processes of the same user outside, a sandbox limited
//     to 64 started 62 more; a fork bomb limited to 256 stopped at 254 in
//     0.04 s, and the container could still start a process). A fork past the
//     limit fails; the command sees "Resource temporarily unavailable".
//   - MemoryMiB: the resident memory of all its processes together, sampled
//     every 100 ms the way the skill runtime samples its own (skillruntime,
//     local_runner_linux.go). Over it, every process of the command is
//     stopped, the command ends with status 137, and its output says why.
//     Sampled, not a cgroup quota: the container's own cgroup cannot be
//     subdivided from inside it, and what grows faster than 100 ms is caught
//     by the container's limit as before.
//
// Both are set by a small supervisor that is this program, started first in
// the sandbox (command_supervisor_linux.go). It is only ever inserted inside
// a sandbox, and only for the commands a model runs — the bash tool, a
// declared tool, a sentinel's source — never for a person's terminal.

// commandLimitsForModel is where the bash tool and declared tools get the
// limits for the commands they run; a test replaces it.
var commandLimitsForModel = ModelCommandLimits

// describeLimits is the limits as the startup line says them.
func describeLimits(l CommandLimits) string {
	var parts []string
	if l.MemoryMiB > 0 {
		parts = append(parts, fmt.Sprintf("%d MiB of memory", l.MemoryMiB))
	}
	if l.Tasks > 0 {
		parts = append(parts, fmt.Sprintf("%d processes and threads", l.Tasks))
	}
	return strings.Join(parts, " and ")
}

// CommandLimits are the limits on one command. Zero is no limit.
type CommandLimits struct {
	MemoryMiB int
	Tasks     int
}

// Active reports whether there is a limit to apply.
func (l CommandLimits) Active() bool { return l.MemoryMiB > 0 || l.Tasks > 0 }

const (
	// EnvCommandMemory and EnvCommandTasks set the limits, in MiB and in
	// processes and threads; 0 turns one off. Unset, each is computed from
	// the container's own limits (defaultCommandLimits).
	EnvCommandMemory = "POGO_COMMAND_MEMORY_MIB"
	EnvCommandTasks  = "POGO_COMMAND_TASKS"

	// commandSupervisorFlag, as a program's first argument, makes any
	// program that links this package the supervisor (init in
	// command_supervisor_linux.go).
	commandSupervisorFlag = "--pogo-command-supervisor"
	// commandSupervisorInside is where a scoped boundary, which mounts
	// nothing of the host's by default, binds the supervisor.
	commandSupervisorInside = "/run/pogo/command-supervisor"
	// commandStoppedStatus is the status of a command the supervisor
	// stopped: what a shell reports for a process killed by SIGKILL.
	commandStoppedStatus = 137
)

// defaultCommandLimits are the limits when no variable sets them: half the
// container's memory and a third of its processes, so that one command
// leaves the server and at least one other command their share. Zero or
// negative inputs mean the container has no limit of that kind; memory then
// falls back to half of what the machine has, and processes to 1024.
func defaultCommandLimits(memoryBytes, machineBytes, pidsMax int64) CommandLimits {
	var l CommandLimits
	switch {
	case memoryBytes > 0:
		l.MemoryMiB = int(memoryBytes / 2 >> 20)
	case machineBytes > 0:
		l.MemoryMiB = int(machineBytes / 2 >> 20)
	}
	if l.MemoryMiB > 0 && l.MemoryMiB < 256 {
		l.MemoryMiB = 256
	}
	l.Tasks = 1024
	if pidsMax > 0 {
		l.Tasks = max(int(pidsMax/3), 128)
	}
	return l
}

// commandLimitsFrom reads the two variables over the defaults. An unset or
// unreadable value keeps the default: a typo must not take a limit away.
func commandLimitsFrom(getenv func(string) string, defaults CommandLimits) CommandLimits {
	l := defaults
	if n, ok := limitValue(getenv(EnvCommandMemory)); ok {
		l.MemoryMiB = n
	}
	if n, ok := limitValue(getenv(EnvCommandTasks)); ok {
		l.Tasks = n
	}
	return l
}

func limitValue(s string) (int, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, false
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < 0 {
		return 0, false
	}
	return n, true
}

// supervisorArgv is what starts the supervisor at exe with l, before the
// command's own argv.
func supervisorArgv(exe string, l CommandLimits) []string {
	return []string{exe, commandSupervisorFlag,
		"-memory-mib", strconv.Itoa(l.MemoryMiB), "-tasks", strconv.Itoa(l.Tasks), "--"}
}

// commandStoppedLine is what the supervisor adds to a command's output when it
// stops it, in the voice of the sandbox's other notes: what happened, and what
// to do instead of running it again as it was.
func commandStoppedLine(usedMiB, limitMiB int) string {
	return fmt.Sprintf("\n[sandbox] This command was stopped: its processes together used %d MiB of memory, "+
		"more than the %d MiB one command may use (%s). Work in smaller pieces — fewer files at once, "+
		"fewer parallel jobs — or ask the user to raise the limit.", usedMiB, limitMiB, EnvCommandMemory)
}

// tasksNote is the note for a command that ran into its process limit.
func tasksNote(tasks int) string {
	return fmt.Sprintf("\n[sandbox] This command may have at most %d processes and threads at once (%s), "+
		"and it reached that: starting another failed. Run fewer things in parallel.", tasks, EnvCommandTasks)
}

// hitTaskLimit reports output that shows a process or a thread failing to
// start for want of room: what bash, Python, Node and Go print then.
func hitTaskLimit(output string) bool {
	low := strings.ToLower(output)
	if !strings.Contains(low, "resource temporarily unavailable") && !strings.Contains(low, "can't start new thread") {
		return false
	}
	for _, s := range []string{"fork", "pthread_create", "can't start new thread", "failed to create new os thread", "spawn", "clone"} {
		if strings.Contains(low, s) {
			return true
		}
	}
	return false
}
