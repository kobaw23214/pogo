package webservice

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

// detail reads one of an error's details as text. A stored record is copied
// through JSON by every later save, which turns an int into a float64, so the
// Go type of a number depends on when the record is read.
func detail(e *Error, key string) string {
	if e == nil || e.Details[key] == nil {
		return ""
	}
	return fmt.Sprint(e.Details[key])
}

func standingService(t *testing.T, m *Manager, s Scope, unit string) (Scope, Record) {
	t.Helper()
	scope := unitScope(s, unit)
	b, err := m.Execute(context.Background(), scope, startRequest("start-"+unit, "api"))
	if err != nil {
		t.Fatal(err)
	}
	r := waitCurrent(t, m, decodeRecord(t, b).ServiceID, func(r Record) bool { return r.State == "ready" })
	if r.Runtime.Restart != RestartOnFailure {
		t.Fatalf("a standing service did not ask for restarts: %+v", r.Runtime)
	}
	return scope, r
}

// A supervisor that is bringing the process back is not a failure: the service
// is shown as not answering, with the reason, and is left running.
func TestServiceThatRecoversItselfIsNotFailed(t *testing.T) {
	m, s, runner, gateway := contractFixture(t)
	_, r := standingService(t, m, s, "wu_1")
	gateway.mu.Lock()
	gateway.failProbe = true
	gateway.mu.Unlock()
	runner.set(func(c *capabilityRunner) {
		c.status[r.ServiceID] = RuntimeStatus{Exists: true, Running: true, Restarts: 2, ExitReason: ExitReasonExit}
	})
	down := waitCurrent(t, m, r.ServiceID, func(r Record) bool { return r.State == "degraded" })
	if down.LastError == nil || down.LastError.Code != "SERVICE_RESTARTING" || detail(down.LastError, "restarts") != "2" || !down.LastError.Retryable {
		t.Fatalf("a restarting service does not say so: %+v", down.LastError)
	}
	// Docker's own restart policy can leave the container between two runs.
	runner.set(func(c *capabilityRunner) {
		c.status[r.ServiceID] = RuntimeStatus{Exists: true, Running: false, Restarts: 3, ExitReason: ExitReasonSignal}
	})
	between := waitCurrent(t, m, r.ServiceID, func(r Record) bool {
		return !active(r.State) || detail(r.LastError, "exit_reason") == ExitReasonSignal
	})
	if between.State != "degraded" || between.LastError == nil || between.LastError.Code != "SERVICE_RESTARTING" {
		t.Fatalf("a container between two runs was treated as gone: %+v", between)
	}
	time.Sleep(80 * time.Millisecond) // several more health rounds
	if still, _ := m.current(r.ServiceID); still.State != "degraded" {
		t.Fatalf("a recovering service did not stay as it was: %+v", still)
	}
	runner.mu.Lock()
	_, alive := runner.instances[r.ServiceID]
	runner.mu.Unlock()
	if !alive {
		t.Fatal("the manager stopped a service that was recovering")
	}
	report, err := m.Runtime(unitScope(s, "wu_1"), r.ServiceID)
	if err != nil || report.Restarts != 3 || report.Running || report.Generation != r.Generation {
		t.Fatalf("runtime report: %+v %v", report, err)
	}
	if data, _ := json.Marshal(report); strings.Contains(string(data), "127.0.0.1") || strings.Contains(string(data), "private-net") {
		t.Fatalf("the report leaks the instance: %s", data)
	}
	_, err = m.Runtime(s, r.ServiceID)
	requireCode(t, err, "NOT_FOUND")
	gateway.mu.Lock()
	gateway.failProbe = false
	gateway.mu.Unlock()
	runner.set(func(c *capabilityRunner) {
		c.status[r.ServiceID] = RuntimeStatus{Exists: true, Running: true, Restarts: 3, Usage: &Usage{MemoryBytes: 180 << 20, MemoryLimitBytes: 512 << 20, Pids: 48, PidsLimit: 128}}
	})
	back := waitCurrent(t, m, r.ServiceID, func(r Record) bool { return r.State == "ready" })
	if back.LastError != nil || back.Generation != r.Generation {
		t.Fatalf("a recovered service still carries the reason: %+v", back)
	}
	if report, _ = m.Runtime(unitScope(s, "wu_1"), r.ServiceID); report.Usage == nil || report.Usage.Pids != 48 || !report.Running {
		t.Fatalf("usage is not reported: %+v", report)
	}
}

func TestServiceThatGaveUpSaysWhy(t *testing.T) {
	for _, tc := range []struct {
		name    string
		state   RuntimeStatus
		code    string
		says    []string
		details map[string]string
	}{
		{"kept exiting", RuntimeStatus{Exists: true, Running: true, GaveUp: true, Restarts: 5, ExitReason: ExitReasonExit}, "SERVICE_RESTART_GAVE_UP", []string{"5", "no longer"}, map[string]string{"restarts": "5", "exit_reason": ExitReasonExit}},
		{"out of memory, gave up", RuntimeStatus{Exists: true, Running: false, GaveUp: true, Restarts: 5, ExitReason: ExitReasonOOM}, "SERVICE_OUT_OF_MEMORY", []string{"512 MiB", "no longer"}, map[string]string{"restarts": "5", "memory_mib": "512"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, s, runner, _ := contractFixture(t)
			_, r := standingService(t, m, s, "wu_1")
			runner.set(func(c *capabilityRunner) { c.status[r.ServiceID] = tc.state })
			failed := waitCurrent(t, m, r.ServiceID, func(r Record) bool { return r.State == "failed" })
			if failed.LastError == nil || failed.LastError.Code != tc.code {
				t.Fatalf("reason: %+v", failed.LastError)
			}
			for _, phrase := range tc.says {
				if !strings.Contains(failed.LastError.Message, phrase) {
					t.Errorf("%q does not mention %q", failed.LastError.Message, phrase)
				}
			}
			for key, value := range tc.details {
				if detail(failed.LastError, key) != value {
					t.Errorf("details[%s] = %v, want %v", key, failed.LastError.Details[key], value)
				}
			}
			runner.mu.Lock()
			_, alive := runner.instances[r.ServiceID]
			runner.mu.Unlock()
			if alive {
				t.Fatal("a service that gave up was left running")
			}
		})
	}
}

// A conversation's website has no supervisor restarts: an exit is still a
// failure, said the way it always was, except that running out of memory is
// now told apart when the runner reports it.
func TestWebsiteExitKeepsItsMeaningAndNamesMemory(t *testing.T) {
	m, s, runner, _ := contractFixture(t)
	plain := startReady(t, m, s, startRequest("plain", "plain"))
	if plain.Runtime.Restart != RestartNone {
		t.Fatalf("a conversation's website asked for restarts: %+v", plain.Runtime)
	}
	runner.set(func(c *capabilityRunner) {
		c.status[plain.ServiceID] = RuntimeStatus{Exists: true, Running: false, ExitCode: 1}
	})
	failed := waitManager(t, m, s, plain.ServiceID, "failed")
	if failed.LastError == nil || failed.LastError.Code != "SERVICE_EXITED" || failed.LastError.Message != "website process exited" || failed.LastError.Details != nil {
		t.Fatalf("a plain exit changed: %+v", failed.LastError)
	}
	killed := startReady(t, m, s, startRequest("killed", "killed"))
	runner.set(func(c *capabilityRunner) {
		c.status[killed.ServiceID] = RuntimeStatus{Exists: true, Running: false, ExitCode: 137, ExitReason: ExitReasonOOM}
	})
	waitManager(t, m, s, killed.ServiceID, "failed")
	failed, _ = m.current(killed.ServiceID)
	if failed.LastError == nil || failed.LastError.Code != "SERVICE_OUT_OF_MEMORY" || !strings.Contains(failed.LastError.Message, "512 MiB") || detail(failed.LastError, "memory_mib") != "512" {
		t.Fatalf("out of memory is not told apart: %+v", failed.LastError)
	}
}

func TestStartupWaitsForARestartingServiceAndStopsWhenItGivesUp(t *testing.T) {
	m, s, runner, _ := contractFixture(t)
	policy := DefaultPolicy()
	if _, err := m.UpdateSettings(context.Background(), policy); err != nil {
		t.Fatal(err)
	}
	// The process exits once during startup and the supervisor brings it back.
	runner.set(func(c *capabilityRunner) {
		c.onStart = func(l Launch) {
			c.set(func(c *capabilityRunner) {
				c.status[l.Record.ServiceID] = RuntimeStatus{Exists: true, Running: false, ExitReason: ExitReasonExit}
			})
		}
	})
	scope := unitScope(s, "wu_slow")
	q := startRequest("slow", "api")
	q.StartTimeoutSeconds = 3
	b, err := m.Execute(context.Background(), scope, q)
	if err != nil {
		t.Fatal(err)
	}
	id := decodeRecord(t, b).ServiceID
	waitCurrent(t, m, id, func(r Record) bool { return r.State == "starting" })
	time.Sleep(300 * time.Millisecond) // well past the platform default
	if r, _ := m.current(id); r.State != "starting" {
		t.Fatalf("a restarting service was not waited for: %s %+v", r.State, r.LastError)
	}
	runner.set(func(c *capabilityRunner) { delete(c.status, id) })
	waitCurrent(t, m, id, func(r Record) bool { return r.State == "ready" })
	// One that gives up is failed at once, with the reason, not at the deadline.
	runner.set(func(c *capabilityRunner) {
		c.onStart = func(l Launch) {
			c.set(func(c *capabilityRunner) {
				c.status[l.Record.ServiceID] = RuntimeStatus{Exists: true, Running: true, GaveUp: true, Restarts: 5, ExitReason: ExitReasonOOM}
			})
		}
	})
	q = startRequest("broken", "api")
	q.StartTimeoutSeconds = 30
	began := time.Now()
	if b, err = m.Execute(context.Background(), unitScope(s, "wu_broken"), q); err != nil {
		t.Fatal(err)
	}
	failed := waitCurrent(t, m, decodeRecord(t, b).ServiceID, func(r Record) bool { return r.State == "failed" })
	if failed.LastError == nil || failed.LastError.Code != "SERVICE_OUT_OF_MEMORY" || time.Since(began) > 10*time.Second {
		t.Fatalf("giving up during startup: %+v after %s", failed.LastError, time.Since(began))
	}
	// One that was restarted and does not answer until the deadline says so,
	// instead of a bare health timeout.
	runner.set(func(c *capabilityRunner) {
		c.onStart = func(l Launch) {
			c.set(func(c *capabilityRunner) {
				c.status[l.Record.ServiceID] = RuntimeStatus{Exists: true, Running: true, Restarts: 1, ExitReason: ExitReasonExit}
			})
		}
	})
	gatewayOf(m).mu.Lock()
	gatewayOf(m).failProbe = true
	gatewayOf(m).mu.Unlock()
	q = startRequest("looping", "api")
	q.StartTimeoutSeconds = 1
	if b, err = m.Execute(context.Background(), unitScope(s, "wu_looping"), q); err != nil {
		t.Fatal(err)
	}
	failed = waitCurrent(t, m, decodeRecord(t, b).ServiceID, func(r Record) bool { return r.State == "failed" })
	if failed.LastError == nil || failed.LastError.Code != "SERVICE_EXITED" || detail(failed.LastError, "restarts") != "1" {
		t.Fatalf("a start that was restarted and did not answer until the deadline: %+v", failed.LastError)
	}
}

func gatewayOf(m *Manager) *memoryGateway {
	return m.options.Gateway.(*capabilityGateway).memoryGateway
}
