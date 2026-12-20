package webservice

import (
	"bytes"
	"encoding/json"
	"io"
)

// supervisorConfig is config.json in a generation's control volume. The runner
// writes it, owned by root, before the container starts; the application can
// read it but not change it. An absent field always means the stricter choice.
type supervisorConfig struct {
	Argv []string `json:"argv"`
	// Env is added to the application's environment only. It must never become
	// the container's own: that one is also the environment of the supervisor
	// and of every administrator exec, which are root, and LD_PRELOAD there
	// would run the application's code as root.
	Env map[string]string `json:"env,omitempty"`
	// Secrets says that secrets.json, which only root can read, must be added
	// to the application's environment as well.
	Secrets bool   `json:"secrets,omitempty"`
	Network string `json:"network,omitempty"`
	Restart string `json:"restart,omitempty"`
	// Temp is a directory the supervisor creates, empty, as the application's
	// user when the container starts.
	Temp string `json:"temp,omitempty"`
}

// supervisorStatus is status.json in the control volume, written by the service
// supervisor whenever its state changes. It is the supervisor's own memory too:
// after the host or Docker restarts the container, it continues from it.
type supervisorStatus struct {
	State      string `json:"state"`
	Restarts   int    `json:"restarts"`
	ExitCode   int    `json:"exit_code"`
	ExitReason string `json:"exit_reason"`
	// Starts are when the last two runs of the application began, the latest
	// last, in seconds since 1970 by the clock Docker stamps its log with
	// (docker_runner_runs.go). A supervisor from before runs were told apart
	// writes none.
	Starts []float64 `json:"starts,omitempty"`
}

// Supervisor states. Waiting is between two attempts.
const (
	supervisorRunning = "running"
	supervisorWaiting = "waiting"
	supervisorGaveUp  = "gave-up"
	supervisorExpired = "expired"
	supervisorExited  = "exited"
	supervisorStopped = "stopped"
)

func parseSupervisorStatus(data []byte) (supervisorStatus, error) {
	var status supervisorStatus
	decoder := json.NewDecoder(bytes.NewReader(data))
	if err := decoder.Decode(&status); err != nil {
		return supervisorStatus{}, err
	}
	if _, err := decoder.Token(); err != io.EOF {
		return supervisorStatus{}, Fail("RUNNER_UNAVAILABLE", "supervisor status has trailing data")
	}
	switch status.State {
	case supervisorRunning, supervisorWaiting, supervisorGaveUp, supervisorExpired, supervisorExited, supervisorStopped:
	default:
		return supervisorStatus{}, Fail("RUNNER_UNAVAILABLE", "unknown supervisor state")
	}
	switch status.ExitReason {
	case "", ExitReasonExit, ExitReasonSignal, ExitReasonOOM:
	default:
		return supervisorStatus{}, Fail("RUNNER_UNAVAILABLE", "unknown exit reason")
	}
	if status.Restarts < 0 {
		return supervisorStatus{}, Fail("RUNNER_UNAVAILABLE", "invalid supervisor status")
	}
	// Times that cannot be when runs began only cost the telling apart of runs.
	for i, at := range status.Starts {
		if len(status.Starts) > 2 || !(at > 0 && at < 1e11) || i > 0 && at < status.Starts[i-1] {
			status.Starts = nil
			break
		}
	}
	return status, nil
}

// pythonServiceSupervisor runs a service that uses anything of the Web 服务
// contract. A website that uses none of it keeps pythonSupervisor, unchanged.
const pythonServiceSupervisor = pythonNetworkGuard + pythonServiceBody

// The service supervisor is PID 1 of its container and the only root process
// in it besides administrator execs. It enforces the lease, runs the
// application as UID 1000, and, with a restart policy, brings it back: after 1,
// 2, 4 and 8 seconds; a fifth end within ten minutes is the last, and it then
// waits to be stopped. It never exits by itself under a restart policy, because
// Docker would start it again.
//
// Each start of the application begins a run, and the supervisor notes when,
// before it starts anything, in status.json, which the application cannot
// write: the runner divides the container's log into runs by Docker's stamps,
// not by anything printed, which the application could imitate.
const pythonServiceBody = `
import json, os, signal, subprocess, sys, time
CONTROL = '/run/pogo-control/'
TICK, GRACE = 0.25, 10
WINDOW, LIMIT, BACKOFF = 600, 5, 1.0

def load(name):
    with open(CONTROL + name, 'rb') as f: # UTF-8 whatever the image's locale
        return json.load(f)
config = load('config.json')
restarting = config.get('restart') == 'on-failure'
guarded = config.get('network') != 'loopback'

stopping = False
def stop(signum=None, frame=None):
    global stopping
    stopping = True
signal.signal(signal.SIGTERM, stop)
signal.signal(signal.SIGINT, stop)

# The application and how its last run ended.
child, result, prepared, again = None, None, False, False
restarts, failures, gave_up, next_start = 0, [], False, 0.0
last_code, last_reason, reported = 0, '', ''
starts = [] # when the last two runs began
oom_count, oom_at, killed_at = None, None, None # count: the last one read

def say(text):
    try:
        os.write(2, ('pogo: ' + text + '\n').encode())
    except OSError:
        pass

def report(state):
    global reported
    reported = state
    data = {'state': state, 'restarts': restarts, 'failures': failures, 'exit_code': last_code, 'exit_reason': last_reason, 'starts': starts}
    try:
        fd = os.open(CONTROL + 'status.next', os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600)
        with os.fdopen(fd, 'w') as f:
            json.dump(data, f)
        os.replace(CONTROL + 'status.next', CONTROL + 'status.json')
    except OSError as error:
        say('the state of the service could not be recorded: ' + str(error.strerror))

def leased():
    try:
        return time.time() * 1000 < int(load('lease.json')['expires_at'])
    except (OSError, ValueError, KeyError, TypeError):
        return False

def identity():
    os.setgroups([])
    os.setgid(1000)
    os.setuid(1000)

def drop():
    identity()
    if guarded:
        _deny_outbound()

def as_application(action, *args):
    # The supervisor keeps real and saved root identity but has no KILL
    # capability. It signals its permanently UID 1000 application as that user.
    previous = os.geteuid()
    try:
        os.seteuid(1000)
        action(*args)
    except (ProcessLookupError, PermissionError):
        pass
    finally:
        os.seteuid(previous)

def reap():
    # PID 1 also inherits, and must collect, whatever its application orphans.
    global result
    while True:
        try:
            pid, value = os.waitpid(-1, os.WNOHANG)
        except ChildProcessError:
            return
        if pid == 0:
            return
        if child is not None and pid == child.pid:
            result = child.returncode = os.waitstatus_to_exitcode(value)

def leftovers():
    # Only PID 1 may take every UID 1000 process it can see for its own.
    found = []
    if os.getpid() != 1:
        return found
    for name in os.listdir('/proc'):
        if not name.isdecimal() or name == '1':
            continue
        try:
            owner = state = ''
            with open('/proc/' + name + '/status') as f:
                for line in f:
                    if line.startswith('State:'):
                        state = line.split()[1]
                    elif line.startswith('Uid:'):
                        owner = line.split()[1]
                        break
            if owner == '1000' and state not in ('Z', 'X'):
                found.append(int(name))
        except (OSError, IndexError):
            pass
    return found

def clear():
    # Whatever the application left running would keep its port from the next
    # run. It gets a moment to end by itself, then none.
    asked, deadline = False, time.monotonic() + 2
    while True:
        reap()
        pids = leftovers()
        if not pids or time.monotonic() > deadline + 5:
            return
        late = time.monotonic() > deadline
        if late or not asked:
            for pid in pids:
                as_application(os.kill, pid, signal.SIGKILL if late else signal.SIGTERM)
            asked = True
        time.sleep(0.05)

def terminate():
    global child, result
    as_application(os.killpg, child.pid, signal.SIGTERM)
    deadline = time.monotonic() + GRACE
    reap()
    while result is None and time.monotonic() < deadline:
        time.sleep(0.05)
        reap()
    while result is None:
        as_application(os.killpg, child.pid, signal.SIGKILL)
        time.sleep(0.05)
        reap()
    code, child, result = result, None, None
    return code

def memory_events():
    paths = []
    try:
        with open('/proc/self/cgroup') as f:
            for line in f:
                fields = line.rstrip('\n').split(':', 2)
                if len(fields) == 3 and fields[1] == '':
                    paths.append('/sys/fs/cgroup' + fields[2].rstrip('/') + '/memory.events')
    except OSError:
        pass
    return paths + ['/sys/fs/cgroup/memory.events', '/sys/fs/cgroup/memory/memory.oom_control']
MEMORY_EVENTS = memory_events()

def oom_kills():
    # None when it cannot be told: just after a kill at the limit there may not be
    # the memory even to open the file. That is not none.
    for path in MEMORY_EVENTS:
        try:
            with open(path) as f:
                for line in f:
                    fields = line.split()
                    if len(fields) == 2 and fields[0] == 'oom_kill':
                        return int(fields[1])
        except (OSError, ValueError):
            pass
    return None

def watch_memory():
    global oom_count, oom_at
    count = oom_kills()
    if count is None:
        return
    if oom_count is not None and count > oom_count:
        oom_at = time.monotonic()
    oom_count = count

def prepare(path):
    # An executable temporary directory on the data volume, since /tmp is not
    # executable. It is emptied when the container starts, like /tmp, and by the
    # application's own user, which could have deleted the same files itself.
    pid = os.fork()
    if pid == 0:
        try:
            import shutil # here only: the supervisor's memory is the service's
            identity()
            shutil.rmtree(path, ignore_errors=True)
            os.makedirs(path, 0o700, exist_ok=True)
        finally:
            os._exit(0)
    deadline = time.monotonic() + GRACE
    while os.waitpid(pid, os.WNOHANG)[0] == 0:
        if stopping or time.monotonic() > deadline:
            as_application(os.kill, pid, signal.SIGKILL)
            os.waitpid(pid, 0)
            return
        time.sleep(0.01)

def ended(code, reason):
    global child, result, last_code, last_reason, gave_up, next_start, again
    child, result, last_code, last_reason, again = None, None, code, reason, True
    if not restarting:
        report('exited')
        sys.exit(code)
    clear()
    now = time.time()
    failures[:] = [at for at in failures if 0 <= now - at < WINDOW] + [now]
    how = {'oom': 'was killed at its memory limit', 'signal': 'was ended by signal %d' % (code - 128)}.get(reason, 'exited with code %d' % code)
    if len(failures) >= LIMIT:
        gave_up = True
        report('gave-up')
        say('the application %s, %d times within %d minutes; not starting it again' % (how, LIMIT, WINDOW // 60))
    else:
        delay = BACKOFF * 2 ** (len(failures) - 1)
        next_start = time.monotonic() + delay
        report('waiting')
        say('the application %s; starting it again in %g s' % (how, delay))

def start():
    global child, result, prepared, again, restarts, oom_at
    # A run begins, even one that cannot start: what it prints, and what is said
    # of how it ended, is stamped later than this.
    starts[:] = starts[-1:] + [time.time()]
    if not prepared and config.get('temp'):
        prepare(config['temp'])
    prepared = True
    if again:
        restarts += 1
        again = False
    watch_memory()
    oom_at = None
    program = config['argv'][0]
    try:
        environment = dict(os.environb)
        for values in (config.get('env') or {}, load('secrets.json') if config.get('secrets') else {}):
            for name, value in values.items():
                environment[name.encode()] = value.encode()
    except (OSError, ValueError, AttributeError):
        say('cannot start %s: its secrets cannot be read' % program)
        return ended(126, 'exit')
    try:
        child = subprocess.Popen([arg.encode() for arg in config['argv']], cwd='/workspace', env=environment, preexec_fn=drop, start_new_session=True)
    except (OSError, ValueError, subprocess.SubprocessError) as error:
        # Not the error's own text: it may quote a value of the environment.
        say('cannot start %s: %s' % (program, getattr(error, 'strerror', None) or type(error).__name__))
        return ended(127 if isinstance(error, FileNotFoundError) else 126, 'exit')
    report('running')

if restarting:
    try:
        previous = load('status.json')
        restarts, failures = int(previous['restarts']), [float(at) for at in previous['failures']]
        last_code, last_reason = int(previous['exit_code']), str(previous['exit_reason'])
        starts[:] = [float(at) for at in previous.get('starts', [])][-2:]
        if previous['state'] == 'gave-up':
            gave_up = True
        elif previous['state'] == 'running':
            ended(128 + signal.SIGKILL, 'signal') # this supervisor's predecessor was killed
        elif previous['state'] == 'waiting':
            again = True
    except (OSError, ValueError, KeyError, TypeError):
        pass
elif not leased():
    sys.exit(124)

code = 0
while not stopping:
    reap()
    if child is not None:
        watch_memory()
        if result is not None:
            recent = oom_at is not None and time.monotonic() - oom_at < 5
            # That it was killed at its memory limit may be seen only a moment later.
            if not recent and result == -signal.SIGKILL:
                killed_at = killed_at or time.monotonic()
                if time.monotonic() - killed_at < 1:
                    time.sleep(TICK)
                    continue
            killed_at = None
            ended(result if result >= 0 else 128 - result, 'oom' if recent else 'signal' if result < 0 else 'exit')
    if not leased():
        code = 124 if child is None else terminate()
        if reported != 'expired' and not gave_up:
            report('expired')
        if not restarting:
            break
        clear()
    elif child is None and not gave_up and time.monotonic() >= next_start:
        start()
    time.sleep(TICK)
if stopping and not gave_up:
    report('stopped') # before waiting: Docker may lose patience meanwhile
if child is not None:
    code = terminate()
sys.exit(0 if restarting else code if code >= 0 else 1)
`
