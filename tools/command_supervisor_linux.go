//go:build linux

package tools

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// The supervisor (command_limits.go): any program that links this package —
// the server, a subagent's process, a test binary — is the supervisor when its
// first argument is commandSupervisorFlag. It is started first inside a
// command's sandbox, runs the command as its child, and exits as the command
// did, or with commandStoppedStatus when it stopped it.
func init() {
	if len(os.Args) < 2 || os.Args[1] != commandSupervisorFlag {
		return
	}
	os.Exit(runCommandSupervisor(os.Args[2:]))
}

func runCommandSupervisor(args []string) int {
	flags := flag.NewFlagSet("pogo-command-supervisor", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	memory := flags.Int("memory-mib", 0, "")
	tasks := flags.Int("tasks", 0, "")
	if err := flags.Parse(args); err != nil || flags.NArg() == 0 || *memory < 0 || *tasks < 0 {
		fmt.Fprintln(os.Stderr, "pogo: the command supervisor was started without a command")
		return 126
	}
	argv := flags.Args()
	// Limits are set only in a user namespace of the sandbox's own. There the
	// kernel counts processes per namespace; in the container's it would count
	// every process of this user, the server's included.
	if nestedUserNamespace() {
		// On the command, not on this program: a command that fills its
		// process limit must not leave the supervisor unable to start the
		// thread it needs to stop it. bash sets them on itself and becomes the
		// command (exec), so they hold for it and for whatever it starts.
		prefix := "ulimit -c 0"
		if *tasks > 0 {
			prefix += " && ulimit -u " + strconv.Itoa(*tasks)
		}
		argv = append([]string{"bash", "-c", prefix + ` && exec "$@"`, "pogo-command"}, argv...)
	}
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	// Notified, not ignored: an ignored signal stays ignored in the child.
	signals := make(chan os.Signal, 4)
	signal.Notify(signals, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGINT, syscall.SIGQUIT)
	if err := cmd.Start(); err != nil {
		fmt.Fprintf(os.Stderr, "%s: %v\n", argv[0], err)
		return 127
	}
	go func() {
		for s := range signals {
			// An interrupt reaches the command's own process group already;
			// what is sent to this process is passed on.
			if s == syscall.SIGTERM || s == syscall.SIGHUP {
				_ = cmd.Process.Signal(s)
			}
		}
	}()
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	var tick <-chan time.Time
	if *memory > 0 && seesOnlyItsSandbox() {
		ticker := time.NewTicker(100 * time.Millisecond)
		defer ticker.Stop()
		tick = ticker.C
	}
	limit := uint64(*memory) << 20
	for {
		select {
		case err := <-done:
			return childStatus(err)
		case <-tick:
			used, err := sandboxResident()
			if err != nil || used <= limit {
				continue
			}
			fmt.Fprintln(os.Stderr, commandStoppedLine(int(used>>20), *memory))
			// Every process of the sandbox but its PID 1 and this one: the
			// command, whatever it started, whatever left its process group.
			// The kernel confines kill(-1) to the caller's PID namespace.
			_ = syscall.Kill(-1, syscall.SIGKILL)
			<-done
			return commandStoppedStatus
		}
	}
}

// childStatus is the status a shell would report for the child: its exit
// code, or 128 and the signal that ended it.
func childStatus(err error) int {
	if err == nil {
		return 0
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		if status, ok := exit.Sys().(syscall.WaitStatus); ok && status.Signaled() {
			return 128 + int(status.Signal())
		}
		return exit.ExitCode()
	}
	return 1
}

// nestedUserNamespace reports a user namespace other than the initial one:
// its uid map is not the identity over the whole range.
func nestedUserNamespace() bool {
	raw, err := os.ReadFile("/proc/self/uid_map")
	if err != nil {
		return false
	}
	f := strings.Fields(string(raw))
	return !(len(f) == 3 && f[0] == "0" && f[1] == "0" && f[2] == "4294967295")
}

// seesOnlyItsSandbox reports that this process is the first child of its
// sandbox's PID 1 (bubblewrap) and that /proc is that PID namespace's own, so
// that what it reads there and what kill(-1) reaches is the sandbox and
// nothing else. A sandbox that shares the container's /proc is not sampled:
// its processes cannot be told from everyone else's there.
func seesOnlyItsSandbox() bool {
	if os.Getppid() != 1 {
		return false
	}
	self, err := os.Readlink("/proc/self")
	if err != nil || self != strconv.Itoa(os.Getpid()) {
		return false
	}
	comm, err := os.ReadFile("/proc/1/comm")
	return err == nil && strings.TrimSpace(string(comm)) == "bwrap"
}

// sandboxResident is the resident memory of every process in the sandbox
// but its PID 1 and the supervisor, in bytes: the command and all it started.
func sandboxResident() (uint64, error) {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return 0, err
	}
	self, page := os.Getpid(), uint64(os.Getpagesize())
	var total uint64
	for _, entry := range entries {
		pid, err := strconv.Atoi(entry.Name())
		if err != nil || pid <= 1 || pid == self {
			continue
		}
		raw, err := os.ReadFile("/proc/" + entry.Name() + "/stat")
		if err != nil {
			continue // gone between the listing and the read
		}
		end := bytes.LastIndexByte(raw, ')')
		if end < 0 {
			continue
		}
		fields := strings.Fields(string(raw[end+1:]))
		if len(fields) < 22 {
			continue
		}
		rss, err := strconv.ParseUint(fields[21], 10, 64)
		if err != nil {
			continue
		}
		total += rss * page
	}
	return total, nil
}

var modelLimits struct {
	once   sync.Once
	limits CommandLimits
}

// ModelCommandLimits are the limits on each command a model runs: the
// variables over defaults from the container's own limits, read once.
func ModelCommandLimits() CommandLimits {
	modelLimits.once.Do(func() {
		modelLimits.limits = commandLimitsFrom(os.Getenv, defaultCommandLimits(
			cgroupLimit("/sys/fs/cgroup/memory.max"), machineMemory(), cgroupLimit("/sys/fs/cgroup/pids.max")))
	})
	return modelLimits.limits
}

// cgroupLimit reads a cgroup v2 limit: a number, or 0 for "max" or anything
// that cannot be read.
func cgroupLimit(path string) int64 {
	raw, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	n, err := strconv.ParseInt(strings.TrimSpace(string(raw)), 10, 64)
	if err != nil || n <= 0 {
		return 0
	}
	return n
}

// machineMemory is MemTotal from /proc/meminfo in bytes, 0 when unreadable.
func machineMemory() int64 {
	raw, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return 0
	}
	for _, line := range strings.Split(string(raw), "\n") {
		if f := strings.Fields(line); len(f) >= 2 && f[0] == "MemTotal:" {
			kb, err := strconv.ParseInt(f[1], 10, 64)
			if err == nil {
				return kb << 10
			}
		}
	}
	return 0
}

var supervisorExe struct {
	once sync.Once
	path string
}

// commandSupervisorExe is this program's own file, which a sandbox starts
// as the supervisor; "" when it cannot be named, and then commands run
// without one, as they did before limits existed.
func commandSupervisorExe() string {
	supervisorExe.once.Do(func() {
		exe, err := os.Executable()
		if err == nil {
			exe, err = filepath.EvalSymlinks(exe)
		}
		if err == nil {
			if info, statErr := os.Stat(exe); statErr == nil && info.Mode().IsRegular() {
				supervisorExe.path = exe
			}
		}
	})
	return supervisorExe.path
}
