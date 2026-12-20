//go:build linux

package tools

import (
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

// The Linux side of TestReadOnlyTableDifferential (command_readonly_diff_test.go):
// meant for a throwaway container built like the deployment
// (scripts/test-linux.sh). Every place the container lets a process write is
// watched, and execs are followed with ptrace through every fork.
type roDiffPtrace struct{}

func newRODiffRunner(*testing.T, roDiffFixture) (roDiffRunner, error) { return roDiffPtrace{}, nil }

// roots: the container's root is read-only; the workspace, its HOME and its
// TMPDIR are under /tmp with the rest of the test's files.
func (roDiffPtrace) roots(roDiffFixture) []string {
	return []string{"/tmp", os.Getenv("HOME"), "/dev/shm", "/var/tmp"}
}

func (roDiffPtrace) run(fx roDiffFixture, command string, timeout time.Duration) ([]roDiffExec, bool, error) {
	execs, timedOut, err := roDiffTraceRun(fx.ws, fx.env(), command, timeout)
	if err != nil {
		return nil, false, fmt.Errorf("tracing failed: %w", err)
	}
	return execs, timedOut, nil
}

func (roDiffPtrace) finish() (map[string][]string, error) { return map[string][]string{}, nil }

const (
	roDiffPtraceExitKill = 0x100000 // PTRACE_O_EXITKILL
	roDiffTraceOptions   = syscall.PTRACE_O_TRACEFORK | syscall.PTRACE_O_TRACEVFORK | syscall.PTRACE_O_TRACECLONE |
		syscall.PTRACE_O_TRACEEXEC | roDiffPtraceExitKill
)

// roDiffTraceRun runs bash -c command and returns every program started
// under it, at any depth. The shell itself is not reported.
func roDiffTraceRun(dir string, env []string, command string, timeout time.Duration) (execs []roDiffExec, timedOut bool, err error) {
	// ptrace belongs to the thread that started the tracee.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	null, err := os.OpenFile(os.DevNull, os.O_RDWR, 0)
	if err != nil {
		return nil, false, err
	}
	defer null.Close()
	cmd := exec.Command("/bin/bash", "-c", command)
	cmd.Dir, cmd.Env = dir, env
	cmd.Stdin, cmd.Stdout, cmd.Stderr = null, null, null
	cmd.SysProcAttr = &syscall.SysProcAttr{Ptrace: true, Setpgid: true}
	if err := cmd.Start(); err != nil {
		return nil, false, err
	}
	pid := cmd.Process.Pid
	defer func() { _ = cmd.Process.Release() }()
	var ws syscall.WaitStatus
	if _, err := syscall.Wait4(pid, &ws, 0, nil); err != nil {
		return nil, false, err
	}
	if !ws.Stopped() {
		return nil, false, fmt.Errorf("the shell did not stop for tracing (status %#x)", uint32(ws))
	}
	if err := syscall.PtraceSetOptions(pid, roDiffTraceOptions); err != nil {
		_ = syscall.Kill(pid, syscall.SIGKILL)
		return nil, false, fmt.Errorf("PTRACE_SETOPTIONS: %w", err)
	}
	var expired atomic.Bool
	timer := time.AfterFunc(timeout, func() {
		expired.Store(true)
		_ = syscall.Kill(-pid, syscall.SIGKILL)
		_ = syscall.Kill(pid, syscall.SIGKILL)
	})
	defer timer.Stop()
	if err := syscall.PtraceCont(pid, 0); err != nil {
		return nil, false, err
	}
	live := map[int]bool{pid: true}
	started := map[int]bool{pid: true}
	for len(live) > 0 {
		wpid, werr := syscall.Wait4(-1, &ws, syscall.WALL|syscall.WNOTHREAD, nil)
		if werr == syscall.EINTR {
			continue
		}
		if werr != nil {
			break // ECHILD: nothing left
		}
		switch {
		case ws.Exited() || ws.Signaled():
			delete(live, wpid)
		case ws.Stopped():
			live[wpid] = true
			deliver := 0
			switch sig := ws.StopSignal(); {
			case sig == syscall.SIGTRAP:
				if ws.TrapCause() == syscall.PTRACE_EVENT_EXEC {
					exe, _ := os.Readlink(fmt.Sprintf("/proc/%d/exe", wpid))
					raw, _ := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", wpid))
					execs = append(execs, roDiffExec{exe: exe, argv: strings.Split(strings.TrimRight(string(raw), "\x00"), "\x00")})
				}
			case sig == syscall.SIGSTOP && !started[wpid]:
				// A new process's first stop, made by the tracing itself.
			default:
				deliver = int(sig)
			}
			started[wpid] = true
			if expired.Load() {
				_ = syscall.Kill(wpid, syscall.SIGKILL)
			}
			_ = syscall.PtraceCont(wpid, deliver)
		}
	}
	return execs, expired.Load(), nil
}
