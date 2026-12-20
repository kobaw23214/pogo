package webservice

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

func restartingRecord() Record {
	rec := javaRecord()
	rec.Runtime = RuntimeConfig{InternalPort: 8080, CPUs: 1, MemoryMiB: 512, Network: NetworkLoopback, Restart: RestartOnFailure}
	return rec
}

func (f *fakeDocker) setStatus(name, status string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if status == "" {
		delete(f.containers[name].Files["/run/pogo-control"], "status.json")
		return
	}
	f.containers[name].Files["/run/pogo-control"]["status.json"] = []byte(status)
}

func (f *fakeDocker) setState(name string, running bool, state map[string]any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.containers[name].Running = running
	f.containers[name].State = state
}

func TestRestartPolicyIsDockersAndTheSupervisors(t *testing.T) {
	for _, restart := range []string{RestartNone, RestartOnFailure} {
		r, f := newServiceRunner(t)
		rec := restartingRecord()
		rec.Runtime.Restart = restart
		rec = startLoopback(t, r, rec)
		f.mu.Lock()
		policy := f.lastCreate["HostConfig"].(map[string]any)["RestartPolicy"]
		f.mu.Unlock()
		config := controlJSON(t, r, f, rec, "config.json")
		if restart == RestartNone {
			if policy != nil || config["restart"] != nil {
				t.Fatalf("a service without a policy would be brought back: %v %v", policy, config)
			}
			continue
		}
		// Back after a restart of the host or of Docker, but not after a stop.
		if fmt.Sprint(policy) != "map[Name:unless-stopped]" || config["restart"] != "on-failure" {
			t.Fatalf("policy %v config %v", policy, config)
		}
		if err := r.Stop(context.Background(), rec); err != nil {
			t.Fatal(err)
		}
		f.mu.Lock()
		if len(f.containers) != 0 {
			t.Fatal("stopped service left its container for Docker to start again")
		}
		f.mu.Unlock()
	}
}

func TestInspectReportsHowTheServiceIsKeptUp(t *testing.T) {
	status := func(state string, restarts, code int, reason string) string {
		return fmt.Sprintf(`{"state":%q,"restarts":%d,"failures":[],"exit_code":%d,"exit_reason":%q}`, state, restarts, code, reason)
	}
	for _, tc := range []struct {
		name     string
		status   string
		running  bool           // the container
		state    map[string]any // the container's, beyond that
		want     string         // running/gave up, restarts, exit code and reason
		hasUsage bool
	}{
		{"just started", "", true, nil, "running 0 0 ", true},
		{"up", status("running", 0, 0, ""), true, nil, "running 0 0 ", true},
		{"up again", status("running", 2, 3, "exit"), true, nil, "running 2 3 exit", true},
		{"up again after an OOM kill", status("running", 1, 137, "oom"), true, nil, "running 1 137 oom", true},
		{"between two attempts", status("waiting", 2, 139, "signal"), true, nil, "down 2 139 signal", false},
		{"given up", status("gave-up", 4, 1, "exit"), true, nil, "gave-up 4 1 exit", false},
		{"lease over", status("expired", 0, 0, ""), true, nil, "down 0 0 ", false},
		{"Docker is bringing it back", status("running", 1, 3, "exit"), true, map[string]any{"Restarting": true, "Status": "restarting"}, "down 1 3 exit", false},
		{"its container was just started again", status("stopped", 1, 3, "exit"), true, nil, "running 1 3 exit", true},
		{"ended by itself", status("exited", 0, 3, "exit"), false, map[string]any{"ExitCode": 3}, "down 0 3 exit", false},
		{"killed at the memory limit", status("exited", 0, 137, "oom"), false, map[string]any{"ExitCode": 137}, "down 0 137 oom", false},
		{"supervisor killed at the memory limit", status("running", 0, 0, ""), false, map[string]any{"ExitCode": 137, "OOMKilled": true}, "down 0 137 oom", false},
		{"supervisor killed", status("running", 0, 0, ""), false, map[string]any{"ExitCode": 137}, "down 0 137 signal", false},
		{"supervisor failed", "", false, map[string]any{"ExitCode": 1}, "down 0 1 exit", false},
		{"lease was over before it began", "", false, map[string]any{"ExitCode": 124}, "down 0 124 exit", false},
		{"stopped by hand", status("stopped", 1, 3, "exit"), false, map[string]any{"ExitCode": 0}, "down 1 3 exit", false},
		{"never started", "", false, map[string]any{"Status": "created"}, "down 0 0 ", false},
		{"unreadable", `{"state":"running"`, true, nil, "running 0 0 ", true},
		{"not a status", `{"state":"superb","restarts":7}`, true, nil, "running 0 0 ", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, f := newServiceRunner(t)
			rec := startLoopback(t, r, restartingRecord())
			name, _, _, _, _ := r.names(rec)
			f.setStatus(name, tc.status)
			f.setState(name, tc.running, tc.state)
			f.setStats(name, fakeStats(time.Now(), 1e9, 100, 20, 512, 7, 384))
			got, err := r.Inspect(context.Background(), rec)
			if err != nil {
				t.Fatal(err)
			}
			state := "down"
			if got.GaveUp {
				state = "gave-up"
			}
			if got.Running {
				state = "running"
			}
			if text := fmt.Sprintf("%s %d %d %s", state, got.Restarts, got.ExitCode, got.ExitReason); text != tc.want || !got.Exists {
				t.Errorf("%s, want %s", text, tc.want)
			}
			if (got.Usage != nil) != tc.hasUsage {
				t.Errorf("usage %+v", got.Usage)
			}
		})
	}
}

// Only the report suffers when it cannot be read; whether a service runs is
// Docker's word.
func TestInspectDoesNotFailForItsExtras(t *testing.T) {
	r, f := newServiceRunner(t)
	rec := startLoopback(t, r, restartingRecord())
	f.mu.Lock()
	f.archiveReadErr = 500
	f.mu.Unlock()
	status, err := r.Inspect(context.Background(), rec)
	if err != nil || !status.Running || status.Restarts != 0 || status.Usage != nil {
		t.Fatalf("%+v %v", status, err)
	}
}

// A website whose record uses nothing new is reported as it always was, even if
// its registry entry put it under the service supervisor.
func TestInspectOfAWebsiteReportsNothingNew(t *testing.T) {
	entry := `{"profile":"python-web","version":"3.11","run_image":"` + runnerTestImage + `","supervisor_python":"/usr/bin/python3","run_commands":["python3","python"],"default_env":{"TZ":"Asia/Shanghai"}}`
	r, f := newServiceRunner(t, entry)
	rec := runnerRecord()
	rec.Runtime = DefaultPolicy().Runtime()
	rec = startStorageFixture(t, r, rec)
	name, _, _, _, _ := r.names(rec)
	if config := controlJSON(t, r, f, rec, "config.json"); fmt.Sprint(config["env"]) != "map[TZ:Asia/Shanghai]" {
		t.Fatal(config)
	}
	f.setStatus(name, `{"state":"exited","restarts":0,"failures":[],"exit_code":3,"exit_reason":"exit"}`)
	f.setStats(name, fakeStats(time.Now(), 1e9, 100, 20, 512, 7, 128))
	recorder := recordDocker(r)
	status, err := r.Inspect(context.Background(), rec)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := mustJSON(t, status), `{"running":true,"exists":true,"exit_code":0,"instance":`+mustJSON(t, rec.Instance)+`}`; got != want {
		t.Fatalf("%s\n%s", got, want)
	}
	for _, line := range recorder.take() {
		if strings.Contains(line, "/stats") || strings.Contains(line, "/archive") {
			t.Errorf("asked for more than a website needs: %s", line)
		}
	}
}

func TestStartNoticesASupervisorThatCannotRun(t *testing.T) {
	r, f := newServiceRunner(t)
	f.mu.Lock()
	f.startState = map[string]any{"Restarting": true, "Status": "restarting", "ExitCode": 1}
	f.mu.Unlock()
	_, err := r.Start(context.Background(), Launch{Record: restartingRecord(), Archive: jarArchive(t)})
	requireCode(t, err, "START_FAILED")
}

// fakeStats is Docker's one-shot reading; memory is in MiB.
func fakeStats(read time.Time, cpu uint64, memory, cache, limit, pids, pidsLimit uint64) string {
	b, _ := json.Marshal(map[string]any{
		"read":         read.UTC().Format(time.RFC3339Nano),
		"cpu_stats":    map[string]any{"cpu_usage": map[string]any{"total_usage": cpu}},
		"memory_stats": map[string]any{"usage": memory << 20, "limit": limit << 20, "stats": map[string]any{"inactive_file": cache << 20, "anon": 1}},
		"pids_stats":   map[string]any{"current": pids, "limit": pidsLimit},
	})
	return string(b)
}

func (f *fakeDocker) setStats(name, stats string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.containers[name].Stats = stats
}

func TestUsageIsMeasuredBetweenReadings(t *testing.T) {
	r, f := newServiceRunner(t)
	rec := startLoopback(t, r, restartingRecord())
	name, _, _, _, _ := r.names(rec)
	began := time.Now().Add(-10 * time.Second).UTC()
	f.setState(name, true, map[string]any{"StartedAt": began.Format(time.RFC3339Nano)})
	read := func(at time.Duration, cpu time.Duration) *Usage {
		t.Helper()
		f.setStats(name, fakeStats(began.Add(at), uint64(cpu), 180, 30, 512, 41, 384))
		status, err := r.Inspect(context.Background(), rec)
		if err != nil || status.Usage == nil {
			t.Fatal(status, err)
		}
		return status.Usage
	}
	// The first reading has only the time since the start to go by: 100 % is
	// one processor, fully used.
	usage := read(10*time.Second, 5*time.Second)
	if usage.CPUPercent != 50 || usage.MemoryBytes != 150<<20 || usage.MemoryLimitBytes != 512<<20 || usage.Pids != 41 || usage.PidsLimit != 384 || !usage.CheckedAt.Equal(began.Add(10*time.Second)) {
		t.Fatalf("%+v", usage)
	}
	if usage = read(14*time.Second, 11*time.Second); usage.CPUPercent != 150 {
		t.Fatalf("between readings: %+v", usage)
	}
	// Readings close together leave the older one to be compared with.
	if usage = read(14200*time.Millisecond, 11100*time.Millisecond); usage.CPUPercent != 50 {
		t.Fatalf("soon after: %+v", usage)
	}
	if usage = read(16*time.Second, 12*time.Second); usage.CPUPercent != 50 {
		t.Fatalf("after that: %+v", usage)
	}
	// Docker started the container again: its counters begin at zero.
	f.setState(name, true, map[string]any{"StartedAt": began.Add(20 * time.Second).Format(time.RFC3339Nano)})
	if usage = read(22*time.Second, time.Second); usage.CPUPercent != 50 {
		t.Fatalf("after a restart of the container: %+v", usage)
	}
	if usage = read(22*time.Second, time.Second); usage.CPUPercent < 0 || usage.CPUPercent > 100 {
		t.Fatalf("the same reading twice: %+v", usage)
	}
	// No reading, no usage: never zeros that look like one.
	for _, stats := range []string{``, `{`, `{"read":"0001-01-01T00:00:00Z"}`} {
		f.setStats(name, stats)
		status, err := r.Inspect(context.Background(), rec)
		if err != nil || status.Usage != nil || !status.Running {
			t.Fatalf("%q: %+v %v", stats, status, err)
		}
	}
	f.setStats(name, fakeStats(began.Add(30*time.Second), uint64(time.Second), 10, 50, 0, 3, ^uint64(0)))
	status, err := r.Inspect(context.Background(), rec)
	if err != nil || status.Usage.MemoryBytes != 0 || status.Usage.MemoryLimitBytes != 512<<20 || status.Usage.PidsLimit != 384 {
		t.Fatalf("odd reading: %+v %v", status.Usage, err)
	}
	if err := r.Stop(context.Background(), rec); err != nil {
		t.Fatal(err)
	}
	r.usageMu.Lock()
	defer r.usageMu.Unlock()
	if len(r.cpuSamples) != 0 {
		t.Fatal("the last reading of a stopped service is kept")
	}
}

func TestRunnerOffersRestartsAndUsage(t *testing.T) {
	r, _ := newServiceRunner(t)
	capabilities, err := r.Capabilities(context.Background())
	if err != nil || !capabilities.Has(FeatureRestartLoop) || !capabilities.Has(FeatureUsage) || !capabilities.Has(FeatureBuild) || !capabilities.Has(FeatureArtifactLaunch) || !capabilities.Has(FeatureSourceArtifact) || !capabilities.Has(FeatureArtifactList) || !capabilities.Has(FeatureArtifactContent) || !capabilities.Has(FeatureDataBackup) || capabilities.BuildConcurrency != 2 {
		t.Fatal(capabilities.Features, err)
	}
}

// Between two attempts of Docker's there is nothing to run a storage check in.
// That must not keep the owner from starting anything else.
func TestStorageCheckSkipsAContainerDockerIsStartingAgain(t *testing.T) {
	r, f := newServiceRunner(t)
	rec := startLoopback(t, r, restartingRecord())
	name, _, _, _, _ := r.names(rec)
	f.setState(name, true, map[string]any{"Restarting": true})
	restore := failStorageRuntimeExec(r, rec)
	defer restore()
	if err := r.ReconcileStorage(context.Background()); err != nil {
		t.Fatal(err)
	}
	other := restartingRecord()
	other.ServiceID = "service-other"
	startLoopback(t, r, other)
}

// A container that was stopped behind the runner's back, or that Docker could
// not bring back, stays down. A service that has stayed down for a while is not
// being restarted any more, whatever its policy says. Moments of it are normal
// while Docker itself comes up.
func TestAServiceThatStaysDownIsNotBeingRestarted(t *testing.T) {
	for _, restart := range []string{RestartOnFailure, RestartNone} {
		r, f := newServiceRunner(t)
		rec := restartingRecord()
		rec.Runtime.Restart = restart
		rec = startLoopback(t, r, rec)
		name, _, _, _, _ := r.names(rec)
		gaveUp := func(running bool, state map[string]any) bool {
			t.Helper()
			f.setState(name, running, state)
			status, err := r.Inspect(context.Background(), rec)
			if err != nil {
				t.Fatal(err)
			}
			return status.GaveUp
		}
		later := func() {
			r.usageMu.Lock()
			for id := range r.downSince {
				r.downSince[id] = r.downSince[id].Add(-abandonedAfter)
			}
			r.usageMu.Unlock()
		}
		exited := map[string]any{"Status": "exited", "ExitCode": 0}
		if gaveUp(false, exited) || gaveUp(false, exited) {
			t.Fatal("given up as soon as it was seen down")
		}
		if gaveUp(true, nil) {
			t.Fatal("given up while it runs")
		}
		if gaveUp(false, exited) {
			t.Fatal("time from before it ran again was counted")
		}
		later()
		if got := gaveUp(false, exited); got != (restart == RestartOnFailure) {
			t.Fatalf("restart %q: given up = %t", restart, got)
		}
		if gaveUp(true, map[string]any{"Restarting": true}) {
			t.Fatal("given up while Docker is bringing it back")
		}
		gaveUp(false, map[string]any{"Status": "created"})
		later()
		if gaveUp(false, map[string]any{"Status": "created"}) {
			t.Fatal("a container that was never started was given up")
		}
		if err := r.Stop(context.Background(), rec); err != nil {
			t.Fatal(err)
		}
		if len(r.downSince) != 0 {
			t.Fatal("remembers a service that is gone")
		}
	}
}
