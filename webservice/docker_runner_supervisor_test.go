package webservice

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// supervised runs the service supervisor itself under the local Python, in a
// control directory of its own. Identity changes and the network filter are
// recorded instead of made, and its clock constants are shortened; everything
// else is the script as it ships. It is never PID 1 here, so it neither sees
// nor signals any process but the application it started.
type supervised struct {
	t       *testing.T
	dir     string
	command *exec.Cmd
	output  bytes.Buffer
	done    chan struct{}
	backoff string // before the first start again, 0.02 s if not given
}

type supervisorOptions struct {
	argv    []string
	config  map[string]any
	secrets map[string]string
	lease   time.Duration
	status  string // a status left by an earlier supervisor
	window  string
}

func newSupervised(t *testing.T, o supervisorOptions) *supervised {
	t.Helper()
	s := &supervised{t: t, dir: t.TempDir(), done: make(chan struct{})}
	for _, dir := range []string{"control", "workspace", "data"} {
		if err := os.Mkdir(filepath.Join(s.dir, dir), 0755); err != nil {
			t.Fatal(err)
		}
	}
	config := map[string]any{"argv": o.argv}
	for k, v := range o.config {
		config[k] = v
	}
	s.write("control/config.json", mustJSON(t, config))
	if o.secrets != nil {
		s.write("control/secrets.json", mustJSON(t, o.secrets))
	}
	if o.status != "" {
		s.write("control/status.json", o.status)
	}
	if o.lease == 0 {
		o.lease = time.Minute
	}
	s.setLease(o.lease)
	if o.window == "" {
		o.window = "600"
	}
	s.start(o.window)
	return s
}

func (s *supervised) write(name, content string) {
	s.t.Helper()
	if err := os.WriteFile(filepath.Join(s.dir, name), []byte(content), 0600); err != nil {
		s.t.Fatal(err)
	}
}

func (s *supervised) setLease(d time.Duration) {
	s.t.Helper()
	s.write("control/lease.next", mustJSON(s.t, map[string]int64{"expires_at": time.Now().Add(d).UnixMilli()}))
	if err := os.Rename(filepath.Join(s.dir, "control/lease.next"), filepath.Join(s.dir, "control/lease.json")); err != nil {
		s.t.Fatal(err)
	}
}

func (s *supervised) start(window string) {
	s.t.Helper()
	body, backoff := pythonServiceBody, s.backoff
	if backoff == "" {
		backoff = "0.02"
	}
	for old, replacement := range map[string]string{
		"CONTROL = '/run/pogo-control/'": "CONTROL = " + strconv.Quote(s.dir+"/control/"),
		"cwd='/workspace'":               "cwd=" + strconv.Quote(s.dir+"/workspace"),
		"TICK, GRACE = 0.25, 10":         "TICK, GRACE = 0.01, 1",
		"WINDOW, LIMIT, BACKOFF = 600, 5, 1.0": "WINDOW, LIMIT, BACKOFF = " + window +
			", 5, " + backoff,
		"MEMORY_EVENTS = memory_events()": "MEMORY_EVENTS = [" + strconv.Quote(s.dir+"/memory.events") + "]",
	} {
		if strings.Count(body, old) != 1 {
			s.t.Fatalf("the supervisor no longer contains %q exactly once", old)
		}
		body = strings.Replace(body, old, replacement, 1)
	}
	// Recorded by the forked child, so through a file.
	prologue := `
import os
def _record(text):
    fd = os.open(` + strconv.Quote(s.dir+"/identity") + `, os.O_WRONLY | os.O_CREAT | os.O_APPEND, 0o600)
    os.write(fd, (text + '\n').encode())
    os.close(fd)
os.setgroups = lambda groups: _record('setgroups ' + str(groups))
os.setgid = lambda gid: _record('setgid ' + str(gid))
os.setuid = lambda uid: _record('setuid ' + str(uid))
os.seteuid = lambda uid: None
def _deny_outbound():
    _record('deny_outbound')
`
	s.command = exec.Command(pythonForNetworkTest(s.t), "-I", "-c", pythonNetworkGuard+prologue+body)
	s.command.Env = []string{"PATH=" + os.Getenv("PATH"), "HOST=0.0.0.0", "PORT=8080", "HOME=/tmp", "POGO_DATA_DIR=/data"}
	s.command.Stdout, s.command.Stderr = &s.output, &s.output
	if err := s.command.Start(); err != nil {
		s.t.Fatal(err)
	}
	done := make(chan struct{})
	s.done = done
	command := s.command
	go func() { _ = command.Wait(); close(done) }()
	s.t.Cleanup(func() {
		_ = command.Process.Kill()
		<-done
	})
}

func (s *supervised) exited(limit time.Duration) int {
	s.t.Helper()
	select {
	case <-s.done:
		return s.command.ProcessState.ExitCode()
	case <-time.After(limit):
		s.t.Fatalf("supervisor still running; status %+v output:\n%s", s.status(), s.read("workspace/out"))
		return -1
	}
}

func (s *supervised) stop() int {
	s.t.Helper()
	if err := s.command.Process.Signal(syscall.SIGTERM); err != nil {
		s.t.Fatal(err)
	}
	return s.exited(5 * time.Second)
}

func (s *supervised) read(name string) string {
	data, err := os.ReadFile(filepath.Join(s.dir, name))
	if err != nil {
		return ""
	}
	return string(data)
}

func (s *supervised) status() supervisorStatus {
	status, err := parseSupervisorStatus([]byte(s.read("control/status.json")))
	if err != nil {
		return supervisorStatus{}
	}
	return status
}

func (s *supervised) wait(what string, ready func() bool) {
	s.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if ready() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	s.t.Fatalf("%s did not happen; status %+v", what, s.status())
}

// application is a command line for a small Python program. The program's
// output goes to workspace/out, so a test reads it without racing the pipes.
func application(t *testing.T, code string) []string {
	t.Helper()
	return []string{pythonForNetworkTest(t), "-I", "-c", "import os, sys, time, signal\ndef out(*a):\n    with open('out', 'a') as f: print(*a, file=f, flush=True)\n" + code}
}

func TestServiceSupervisorGivesTheApplicationItsEnvironmentAndIdentity(t *testing.T) {
	s := newSupervised(t, supervisorOptions{
		argv:    application(t, "import json\nout(json.dumps(dict(os.environ)))\ntime.sleep(60)"),
		config:  map[string]any{"env": map[string]string{"APP_MODE": "demo", "SERVER_PORT": "8080", "GREETING": "你好"}, "secrets": true},
		secrets: map[string]string{"API_TOKEN": "s3cret-值", "APP_MODE": "from the secret"},
	})
	s.wait("the application's start", func() bool { return strings.HasSuffix(s.read("workspace/out"), "\n") })
	var env map[string]string
	if err := json.Unmarshal([]byte(s.read("workspace/out")), &env); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{"HOST": "0.0.0.0", "PORT": "8080", "HOME": "/tmp", "POGO_DATA_DIR": "/data", "SERVER_PORT": "8080", "GREETING": "你好", "API_TOKEN": "s3cret-值", "APP_MODE": "from the secret"} {
		if env[name] != want {
			t.Errorf("%s = %q, want %q", name, env[name], want)
		}
	}
	// The order matters: groups, then group, then user, and only then, without
	// a layout that asks for loopback, the outbound filter.
	if got := s.read("identity"); got != "setgroups []\nsetgid 1000\nsetuid 1000\ndeny_outbound\n" {
		t.Errorf("identity steps:\n%s", got)
	}
	if status := s.status(); status.State != "running" || status.Restarts != 0 {
		t.Errorf("status %+v", status)
	}
	if code := s.stop(); code != 0 && code != 1 {
		t.Errorf("stopped with %d", code)
	}
	if status := s.status(); status.State != "stopped" {
		t.Errorf("status after stop %+v", status)
	}
}

func TestServiceSupervisorInstallsNoFilterInTheLoopbackLayout(t *testing.T) {
	for network, want := range map[string]bool{"": true, "loopback": false, "anything else": true} {
		s := newSupervised(t, supervisorOptions{argv: application(t, "out('up')\ntime.sleep(60)"), config: map[string]any{"network": network}})
		s.wait("the application's start", func() bool { return s.read("workspace/out") != "" })
		if got := strings.Contains(s.read("identity"), "deny_outbound"); got != want {
			t.Errorf("network %q: filter installed = %t, want %t", network, got, want)
		}
		s.stop()
	}
}

// Without a restart policy the supervisor ends with its application, as the
// one for websites always has, and leaves the reason behind.
func TestServiceSupervisorWithoutRestartEndsWithTheApplication(t *testing.T) {
	for _, tc := range []struct {
		name, code   string
		exit         int
		reason       string
		recordedExit int
	}{
		{"clean", "sys.exit(0)", 0, "exit", 0},
		{"failure", "sys.exit(3)", 3, "exit", 3},
		{"killed", "os.kill(os.getpid(), signal.SIGKILL)", 137, "signal", 137},
		{"terminated itself", "os.kill(os.getpid(), signal.SIGTERM)", 143, "signal", 143},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newSupervised(t, supervisorOptions{argv: application(t, tc.code)})
			if code := s.exited(5 * time.Second); code != tc.exit {
				t.Errorf("supervisor exit %d, want %d", code, tc.exit)
			}
			if status := s.status(); status.State != "exited" || status.ExitReason != tc.reason || status.ExitCode != tc.recordedExit || status.Restarts != 0 {
				t.Errorf("status %+v", status)
			}
		})
	}
	t.Run("cannot start", func(t *testing.T) {
		s := newSupervised(t, supervisorOptions{argv: []string{"./absent"}})
		if code := s.exited(5 * time.Second); code != 127 {
			t.Errorf("exit %d", code)
		}
		if out := s.output.String(); !strings.Contains(out, "pogo: cannot start ./absent: No such file") || strings.Contains(out, "Traceback") {
			t.Errorf("output: %s", out)
		}
	})
	t.Run("not executable", func(t *testing.T) {
		s := newSupervised(t, supervisorOptions{argv: []string{"/etc/hosts"}})
		if code := s.exited(5 * time.Second); code != 126 || !strings.Contains(s.output.String(), "Permission denied") {
			t.Errorf("exit %d: %s", code, s.output.String())
		}
	})
	t.Run("expired before it began", func(t *testing.T) {
		s := newSupervised(t, supervisorOptions{argv: application(t, "out('ran')"), lease: -time.Second})
		if code := s.exited(5 * time.Second); code != 124 || s.read("workspace/out") != "" {
			t.Errorf("exit %d, application ran: %q", code, s.read("workspace/out"))
		}
	})
	t.Run("expires while running", func(t *testing.T) {
		s := newSupervised(t, supervisorOptions{argv: application(t, "out('ran')\ntime.sleep(60)"), lease: 1500 * time.Millisecond})
		s.exited(5 * time.Second)
		if s.read("workspace/out") != "ran\n" || s.status().State != "expired" {
			t.Errorf("status %+v", s.status())
		}
	})
}

func TestServiceSupervisorRestartsWithGrowingDelaysThenGivesUp(t *testing.T) {
	s := newSupervised(t, supervisorOptions{argv: application(t, "out(time.monotonic())\nsys.exit(7)"), config: map[string]any{"restart": "on-failure"}})
	s.wait("giving up", func() bool { return s.status().State == "gave-up" })
	starts := strings.Fields(s.read("workspace/out"))
	if len(starts) != 5 {
		t.Fatalf("started %d times, want 5: %v", len(starts), starts)
	}
	for i := 1; i < len(starts); i++ {
		a, _ := strconv.ParseFloat(starts[i-1], 64)
		b, _ := strconv.ParseFloat(starts[i], 64)
		// 1, 2, 4 and 8 units of 20 ms, on top of the run itself.
		if least := 0.02 * float64(int(1)<<(i-1)); b-a < least {
			t.Errorf("start %d came %.3f s after the one before, want at least %.3f s", i+1, b-a, least)
		}
	}
	status := s.status()
	if status.Restarts != 4 || status.ExitCode != 7 || status.ExitReason != "exit" {
		t.Errorf("status %+v", status)
	}
	out := s.read("control/status.json")
	time.Sleep(300 * time.Millisecond) // it stays up, and does not try again
	if got := strings.Fields(s.read("workspace/out")); len(got) != 5 || s.read("control/status.json") != out {
		t.Error("tried again after giving up")
	}
	select {
	case <-s.done:
		t.Fatal("a supervisor that gave up must not exit: Docker would start it again")
	default:
	}
	if code := s.stop(); code != 0 {
		t.Errorf("stopped with %d", code)
	}
	if text := s.output.String(); !strings.Contains(text, "exited with code 7") || !strings.Contains(text, "5 times within") {
		t.Errorf("the service's own log does not say so:\n%s", text)
	}
	if s.status().State != "gave-up" {
		t.Errorf("stopping forgot that it had given up: %+v", s.status())
	}
}

func TestServiceSupervisorForgetsFailuresOlderThanTheWindow(t *testing.T) {
	// Each run lives longer than a fifth of the window: the failures never
	// amount to five within it.
	s := newSupervised(t, supervisorOptions{argv: application(t, "out('run')\ntime.sleep(0.12)\nsys.exit(1)"), config: map[string]any{"restart": "on-failure"}, window: "0.3"})
	s.wait("eight runs", func() bool { return len(strings.Fields(s.read("workspace/out"))) >= 8 })
	if status := s.status(); status.State == "gave-up" || status.Restarts < 6 {
		t.Errorf("status %+v", status)
	}
	s.stop()
}

func TestServiceSupervisorBringsAnApplicationBackAndReportsWhy(t *testing.T) {
	s := newSupervised(t, supervisorOptions{argv: application(t, "out(os.getpid())\ntime.sleep(60)"), config: map[string]any{"restart": "on-failure"}})
	s.wait("the first start", func() bool { return strings.HasSuffix(s.read("workspace/out"), "\n") })
	pid, _ := strconv.Atoi(strings.TrimSpace(s.read("workspace/out")))
	if err := syscall.Kill(pid, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	s.wait("the second start", func() bool { return len(strings.Fields(s.read("workspace/out"))) == 2 })
	s.wait("the report", func() bool { status := s.status(); return status.State == "running" && status.Restarts == 1 })
	if status := s.status(); status.ExitReason != "signal" || status.ExitCode != 137 {
		t.Errorf("status %+v", status)
	}
	if code := s.stop(); code != 0 {
		t.Errorf("stopped with %d", code)
	}
}

// The kernel counts the kills at the memory limit. Just after one there may not be
// the memory to read that count: it is not taken for none, and a program that was
// killed is looked at a moment longer before it is taken for one that was ended.
func TestServiceSupervisorTellsAKillAtTheMemoryLimitAlsoLate(t *testing.T) {
	for name, tc := range map[string]struct {
		before, after string // the count when it starts, and as it is found later
		readable      bool   // when it starts
		late          time.Duration
		reason        string
	}{
		"seen at once":                 {"oom_kill 0", "oom_kill 1", true, 0, "oom"},
		"seen a moment later":          {"oom_kill 0", "oom_kill 1", true, 400 * time.Millisecond, "oom"},
		"none":                         {"oom_kill 0", "oom_kill 0", true, 0, "signal"},
		"none, said late":              {"oom_kill 2", "oom_kill 2", true, 400 * time.Millisecond, "signal"},
		"too late":                     {"oom_kill 0", "oom_kill 1", true, 3 * time.Second, "signal"},
		"not known when it started":    {"oom_kill 3", "oom_kill 3", false, 0, "signal"},
		"none known at all":            {"", "", true, 0, "signal"},
		"counted by the other version": {"memory 0\noom 1\noom_kill 0", "memory 0\noom 1\noom_kill 1", true, 0, "oom"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			events := filepath.Join(dir, "memory.events")
			put := func(text string, mode os.FileMode) {
				t.Helper()
				if text == "" {
					_ = os.Remove(events)
					return
				}
				if err := os.WriteFile(events+".new", []byte(strings.ReplaceAll(text, `\n`, "\n")+"\n"), mode); err != nil {
					t.Fatal(err)
				}
				if err := os.Rename(events+".new", events); err != nil {
					t.Fatal(err)
				}
			}
			mode := os.FileMode(0644)
			if !tc.readable {
				mode = 0
			}
			s := &supervised{t: t, dir: dir, done: make(chan struct{})}
			for _, sub := range []string{"control", "workspace", "data"} {
				if err := os.Mkdir(filepath.Join(dir, sub), 0755); err != nil {
					t.Fatal(err)
				}
			}
			put(tc.before, mode)
			s.write("control/config.json", mustJSON(t, map[string]any{"argv": application(t, "out(os.getpid())\ntime.sleep(60)"), "restart": "on-failure"}))
			s.setLease(time.Minute)
			s.start("600")
			s.wait("the start", func() bool { return strings.HasSuffix(s.read("workspace/out"), "\n") })
			if !tc.readable {
				put(tc.before, 0644)
			}
			pid, _ := strconv.Atoi(strings.TrimSpace(s.read("workspace/out")))
			// What the kernel says comes after the kill, and cannot be read meanwhile.
			put(tc.before, 0)
			if err := syscall.Kill(pid, syscall.SIGKILL); err != nil {
				t.Fatal(err)
			}
			time.Sleep(tc.late)
			put(tc.after, 0644)
			s.wait("the report", func() bool { status := s.status(); return status.Restarts == 1 && status.ExitReason != "" })
			if status := s.status(); status.ExitReason != tc.reason || status.ExitCode != 137 {
				t.Errorf("status %+v", status)
			}
			s.stop()
		})
	}
}

// A kill at the memory limit that is counted only after the program's end was
// told is of that program, not of the one that is started next.
func TestServiceSupervisorTakesALateCountForTheOneBefore(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	events := filepath.Join(dir, "memory.events")
	put := func(text string, mode os.FileMode) {
		t.Helper()
		if err := os.WriteFile(events+".new", []byte(text+"\n"), mode); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(events+".new", events); err != nil {
			t.Fatal(err)
		}
	}
	// Long enough to find it when the next one is not started yet.
	s := &supervised{t: t, dir: dir, done: make(chan struct{}), backoff: "1"}
	for _, sub := range []string{"control", "workspace", "data"} {
		if err := os.Mkdir(filepath.Join(dir, sub), 0755); err != nil {
			t.Fatal(err)
		}
	}
	put("oom_kill 0", 0644)
	s.write("control/config.json", mustJSON(t, map[string]any{"argv": application(t, "out(os.getpid())\ntime.sleep(60)"), "restart": "on-failure"}))
	s.setLease(time.Minute)
	s.start("600")
	pids := func() []string { return strings.Fields(s.read("workspace/out")) }
	kill := func(pid string) {
		t.Helper()
		n, _ := strconv.Atoi(pid)
		if err := syscall.Kill(n, syscall.SIGKILL); err != nil {
			t.Fatal(err)
		}
	}
	s.wait("the start", func() bool { return len(pids()) == 1 })
	put("oom_kill 0", 0)
	kill(pids()[0])
	s.wait("its end", func() bool { return s.status().State == "waiting" })
	put("oom_kill 1", 0644) // before the next one is started
	s.wait("the next start", func() bool { return len(pids()) == 2 })
	kill(pids()[1])
	s.wait("its end", func() bool { status := s.status(); return status.Restarts == 1 && status.State == "waiting" })
	if status := s.status(); status.ExitReason != "signal" || status.ExitCode != 137 {
		t.Errorf("status %+v", status)
	}
	s.stop()
}

// Docker starts the container again after the host or Docker itself restarts.
// The supervisor continues from what it left in the control volume.
func TestServiceSupervisorContinuesAfterItsContainerIsStartedAgain(t *testing.T) {
	recent := strconv.FormatFloat(float64(time.Now().UnixMilli())/1000, 'f', 3, 64)
	for _, tc := range []struct {
		name, status string
		runs         bool
		restarts     int
		failures     int
		reason       string
	}{
		{"stopped with the host", `{"state":"stopped","restarts":2,"failures":[` + recent + `],"exit_code":3,"exit_reason":"exit"}`, true, 2, 1, "exit"},
		{"supervisor was killed", `{"state":"running","restarts":0,"failures":[],"exit_code":0,"exit_reason":""}`, true, 1, 1, "signal"},
		{"was waiting to start again", `{"state":"waiting","restarts":1,"failures":[` + recent + `],"exit_code":3,"exit_reason":"exit"}`, true, 2, 1, "exit"},
		{"had given up", `{"state":"gave-up","restarts":4,"failures":[` + recent + `],"exit_code":3,"exit_reason":"oom"}`, false, 4, 1, "oom"},
		{"fifth loss of the supervisor", `{"state":"running","restarts":4,"failures":[` + strings.Repeat(recent+",", 3) + recent + `],"exit_code":0,"exit_reason":""}`, false, 4, 5, "signal"},
		{"unreadable", `{"state":`, true, 0, 0, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newSupervised(t, supervisorOptions{argv: application(t, "out('run')\ntime.sleep(60)"), config: map[string]any{"restart": "on-failure"}, status: tc.status})
			if tc.runs {
				s.wait("the start", func() bool { return s.read("workspace/out") == "run\n" && s.status().State == "running" })
			} else {
				s.wait("the state", func() bool { return s.status().State == "gave-up" })
				time.Sleep(200 * time.Millisecond)
				if s.read("workspace/out") != "" {
					t.Fatal("started a service that had given up")
				}
			}
			var raw struct{ Failures []float64 }
			_ = json.Unmarshal([]byte(s.read("control/status.json")), &raw)
			if status := s.status(); status.Restarts != tc.restarts || status.ExitReason != tc.reason || len(raw.Failures) != tc.failures {
				t.Errorf("status %+v failures %v", status, raw.Failures)
			}
			s.stop()
		})
	}
}

// With a restart policy an expired lease ends the application but not the
// supervisor: Docker would only start it again. A renewed lease resumes.
func TestServiceSupervisorParksOnAnExpiredLeaseAndResumes(t *testing.T) {
	s := newSupervised(t, supervisorOptions{argv: application(t, "out('run')\ntime.sleep(60)"), config: map[string]any{"restart": "on-failure"}, lease: 1500 * time.Millisecond})
	s.wait("expiry", func() bool { return s.status().State == "expired" })
	time.Sleep(100 * time.Millisecond)
	if got := s.read("workspace/out"); got != "run\n" {
		t.Fatalf("runs: %q", got)
	}
	s.setLease(time.Minute)
	s.wait("resuming", func() bool { return s.read("workspace/out") == "run\nrun\n" })
	if status := s.status(); status.Restarts != 0 {
		t.Errorf("an expired lease is not a failure: %+v", status)
	}
	if err := os.Remove(filepath.Join(s.dir, "control/lease.json")); err != nil {
		t.Fatal(err)
	}
	s.wait("a missing lease", func() bool { return s.status().State == "expired" })
	s.stop()
}

// Started again by Docker with its lease over, it says so at once; what it had
// left behind would read as if the service ran.
func TestServiceSupervisorReportsALeaseThatWasOverWhenItBegan(t *testing.T) {
	for _, left := range []string{"stopped", "running", "waiting", "expired"} {
		s := newSupervised(t, supervisorOptions{argv: application(t, "out('ran')"), config: map[string]any{"restart": "on-failure"}, lease: -time.Second,
			status: `{"state":"` + left + `","restarts":1,"failures":[],"exit_code":3,"exit_reason":"exit"}`})
		s.wait("the report after "+left, func() bool { return s.status().State == "expired" })
		time.Sleep(50 * time.Millisecond)
		if s.read("workspace/out") != "" {
			t.Errorf("%s: ran without a lease", left)
		}
		s.stop()
	}
}

// An application that ignores SIGTERM is killed, whichever way it must end.
func TestServiceSupervisorKillsAnApplicationThatWillNotStop(t *testing.T) {
	s := newSupervised(t, supervisorOptions{argv: application(t, "signal.signal(signal.SIGTERM, signal.SIG_IGN)\nout(os.getpid())\ntime.sleep(60)"), config: map[string]any{"restart": "on-failure"}})
	s.wait("the start", func() bool { return strings.HasSuffix(s.read("workspace/out"), "\n") })
	pid, _ := strconv.Atoi(strings.TrimSpace(s.read("workspace/out")))
	if code := s.stop(); code != 0 {
		t.Errorf("stopped with %d", code)
	}
	if err := syscall.Kill(pid, 0); err == nil {
		t.Error("the application outlived its supervisor")
	}
}

// Docker may lose patience while the application ends. That it was asked to stop
// is recorded first, so that it does not count as a failure later.
func TestServiceSupervisorRecordsAStopBeforeItWaitsForIt(t *testing.T) {
	s := newSupervised(t, supervisorOptions{argv: application(t, "signal.signal(signal.SIGTERM, signal.SIG_IGN)\nout(os.getpid())\ntime.sleep(60)"), config: map[string]any{"restart": "on-failure"}})
	s.wait("the start", func() bool { return strings.HasSuffix(s.read("workspace/out"), "\n") })
	pid, _ := strconv.Atoi(strings.TrimSpace(s.read("workspace/out")))
	if err := s.command.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	s.wait("the record", func() bool { return s.status().State == "stopped" })
	if err := syscall.Kill(pid, 0); err != nil {
		t.Error("fixture: the application had ended already")
	}
	s.exited(5 * time.Second)
}

// Without its secrets a service is not started at all.
func TestServiceSupervisorDoesNotStartWithoutItsSecrets(t *testing.T) {
	s := newSupervised(t, supervisorOptions{argv: application(t, "out('ran')"), config: map[string]any{"secrets": true}})
	if code := s.exited(5 * time.Second); code != 126 || s.read("workspace/out") != "" || !strings.Contains(s.output.String(), "secrets cannot be read") {
		t.Errorf("exit %d, application ran: %q, output %s", code, s.read("workspace/out"), s.output.String())
	}
}

func TestServiceSupervisorPreparesItsTemporaryDirectory(t *testing.T) {
	dir := t.TempDir()
	temp := filepath.Join(dir, ".tmp")
	if err := os.MkdirAll(filepath.Join(temp, "left", "behind"), 0755); err != nil {
		t.Fatal(err)
	}
	s := newSupervised(t, supervisorOptions{argv: application(t, "out(os.listdir("+strconv.Quote(temp)+"))\nopen("+strconv.Quote(temp+"/mine")+", 'w').close()\nsys.exit(1)"), config: map[string]any{"temp": temp, "restart": "on-failure"}})
	s.wait("giving up", func() bool { return s.status().State == "gave-up" })
	// Emptied when the container starts, as /tmp is, and not between restarts.
	if got := strings.SplitN(s.read("workspace/out"), "\n", 3); got[0] != "[]" || got[1] != "['mine']" {
		t.Errorf("temporary directory: %v", got)
	}
	s.stop()
}

func TestSupervisorStatusIsParsedDefensively(t *testing.T) {
	status, err := parseSupervisorStatus([]byte(`{"state":"gave-up","restarts":4,"failures":[1.5,2],"exit_code":137,"exit_reason":"oom","later":{"field":true}}`))
	if err != nil || status.State != "gave-up" || status.Restarts != 4 || status.ExitCode != 137 || status.ExitReason != "oom" {
		t.Fatalf("%+v %v", status, err)
	}
	for _, text := range []string{``, `null`, `[]`, `{"state":"gave-up"`, `{"state":"gave-up","restarts":-1}`, `{"state":"gave-up","restarts":"4"}`, `{"state":"unheard-of"}`, `{"state":"running","exit_reason":"because"}`, `{"state":"running"} {}`} {
		if status, err := parseSupervisorStatus([]byte(text)); err == nil {
			t.Errorf("%s accepted as %+v", text, status)
		}
	}
}
