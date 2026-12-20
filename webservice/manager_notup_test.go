package webservice

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"
)

// A generation of a standing service that has not answered once and has exited
// twice is not waited for any longer: its supervisor's further attempts are for
// a service that worked.
func TestAStartThatExitsTwiceIsOver(t *testing.T) {
	const wait = 30
	for _, tc := range []struct {
		name  string
		state RuntimeStatus
		code  string
		says  string
	}{
		{"and waits to be started again", RuntimeStatus{Exists: true, Restarts: 1, ExitReason: ExitReasonExit, ExitCode: 1}, "SERVICE_EXITED", "exited twice before"},
		{"and was started again", RuntimeStatus{Exists: true, Running: true, Restarts: 2, ExitReason: ExitReasonExit}, "SERVICE_EXITED", "exited twice before"},
		{"and once more", RuntimeStatus{Exists: true, Restarts: 2, ExitReason: ExitReasonSignal}, "SERVICE_EXITED", "exited 3 times before"},
		{"for want of memory", RuntimeStatus{Exists: true, Restarts: 1, ExitReason: ExitReasonOOM}, "SERVICE_OUT_OF_MEMORY", "512 MiB"},
		{"until it is given up", RuntimeStatus{Exists: true, GaveUp: true, Restarts: 4, ExitReason: ExitReasonExit}, "SERVICE_RESTART_GAVE_UP", "after 4 restarts"},
		{"and that nothing starts again", RuntimeStatus{Exists: true, GaveUp: true}, "SERVICE_RESTART_GAVE_UP", "no longer restarted"},
		{"and is not there any more", RuntimeStatus{}, "SERVICE_EXITED", "exited before HTTP readiness"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, s, runner, _ := contractFixture(t)
			runner.set(func(c *capabilityRunner) {
				c.onStart = func(l Launch) {
					c.set(func(c *capabilityRunner) { c.status[l.Record.ServiceID] = tc.state })
				}
			})
			q := startRequest("one", "api")
			q.StartTimeoutSeconds = wait
			began := time.Now()
			b, err := m.Execute(context.Background(), unitScope(s, "wu_api"), q)
			if err != nil {
				t.Fatal(err)
			}
			failed := waitCurrent(t, m, decodeRecord(t, b).ServiceID, func(r Record) bool { return r.State == "failed" })
			if e := failed.LastError; e == nil || e.Code != tc.code || !strings.Contains(e.Message, tc.says) || detail(e, "exit_reason") != tc.state.ExitReason {
				t.Fatalf("reason: %+v", e)
			}
			if time.Since(began) > wait*time.Second/2 {
				t.Fatalf("it was waited for: %s", time.Since(began))
			}
			runner.mu.Lock()
			_, alive := runner.instances[failed.ServiceID]
			runner.mu.Unlock()
			if alive {
				t.Fatal("what does not start was left to its supervisor")
			}
		})
	}
}

// Exiting once is not twice, whether it is being brought back or runs again,
// and only a generation that its supervisor brings back counts at all.
func TestAStartThatExitsOnceIsWaitedFor(t *testing.T) {
	for _, tc := range []struct {
		name  string
		state RuntimeStatus
	}{
		{"between its two runs", RuntimeStatus{Exists: true, ExitReason: ExitReasonExit}},
		{"in its second run", RuntimeStatus{Exists: true, Running: true, Restarts: 1, ExitReason: ExitReasonExit}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, s, runner, gateway := contractFixture(t)
			gateway.mu.Lock()
			gateway.failProbe = true
			gateway.mu.Unlock()
			runner.set(func(c *capabilityRunner) {
				c.onStart = func(l Launch) {
					c.set(func(c *capabilityRunner) { c.status[l.Record.ServiceID] = tc.state })
				}
			})
			q := startRequest("one", "api")
			q.StartTimeoutSeconds = 30
			b, err := m.Execute(context.Background(), unitScope(s, "wu_api"), q)
			if err != nil {
				t.Fatal(err)
			}
			id := decodeRecord(t, b).ServiceID
			waitCurrent(t, m, id, func(r Record) bool { return r.State == "starting" })
			time.Sleep(200 * time.Millisecond) // many observations
			if r, _ := m.current(id); r.State != "starting" {
				t.Fatalf("not waited for: %s %+v", r.State, r.LastError)
			}
			gateway.mu.Lock()
			gateway.failProbe = false
			gateway.mu.Unlock()
			runner.set(func(c *capabilityRunner) { delete(c.status, id) })
			waitCurrent(t, m, id, func(r Record) bool { return r.State == "ready" })
		})
	}
	t.Run("but not for ever", func(t *testing.T) {
		m, s, runner, gateway := contractFixture(t)
		gateway.mu.Lock()
		gateway.failProbe = true
		gateway.mu.Unlock()
		runner.set(func(c *capabilityRunner) {
			c.onStart = func(l Launch) {
				c.set(func(c *capabilityRunner) {
					c.status[l.Record.ServiceID] = RuntimeStatus{Exists: true, Running: true, Restarts: 1, ExitReason: ExitReasonExit}
				})
			}
		})
		q := startRequest("one", "api")
		q.StartTimeoutSeconds = 1
		b, err := m.Execute(context.Background(), unitScope(s, "wu_api"), q)
		if err != nil {
			t.Fatal(err)
		}
		failed := waitCurrent(t, m, decodeRecord(t, b).ServiceID, func(r Record) bool { return r.State == "failed" })
		if e := failed.LastError; e == nil || e.Code != "SERVICE_EXITED" || e.Message != "website process exited once before it answered its first health check" || detail(e, "restarts") != "1" {
			t.Fatalf("reason: %+v", e)
		}
	})
	t.Run("a website", func(t *testing.T) {
		// Nothing brings it back, so nothing is counted: it answers or it exits.
		m, s, runner, _ := contractFixture(t)
		runner.set(func(c *capabilityRunner) {
			c.onStart = func(l Launch) {
				c.set(func(c *capabilityRunner) {
					c.status[l.Record.ServiceID] = RuntimeStatus{Exists: true, Running: true, Restarts: 3}
				})
			}
		})
		if r := startReady(t, m, s, startRequest("site", "site")); r.Runtime.Restart != RestartNone {
			t.Fatalf("%+v", r.Runtime)
		}
		// One that exits is over with the first exit, said as it always was.
		for name, state := range map[string]RuntimeStatus{"exits": {Exists: true, ExitCode: 1}, "is-gone": {}} {
			runner.set(func(c *capabilityRunner) {
				c.onStart = func(l Launch) {
					c.set(func(c *capabilityRunner) { c.status[l.Record.ServiceID] = state })
				}
			})
			q := startRequest(name, name)
			q.StartTimeoutSeconds = 30
			b, err := m.Execute(context.Background(), s, q)
			if err != nil {
				t.Fatal(err)
			}
			failed := waitCurrent(t, m, decodeRecord(t, b).ServiceID, func(r Record) bool { return r.State == "failed" })
			if e := failed.LastError; e == nil || e.Code != "SERVICE_EXITED" || e.Message != "website process exited before HTTP readiness" {
				t.Fatalf("%s: %+v", name, e)
			}
		}
	})
}

// Going back does not wait for the supervisor of the version that does not
// start.
func TestGoingBackDoesNotWaitForFiveExits(t *testing.T) {
	ctx := context.Background()
	m, s, runner, _ := buildingFixture(t)
	unit := unitScope(s, "wu_app")
	spec := goSpec("svc")
	spec.StartTimeoutSeconds = 60
	run, err := m.Deploy(ctx, unit, DeployOrder{OperationID: "one", Spec: spec})
	if err != nil {
		t.Fatal(err)
	}
	first := waitRun(t, m, unit, run.ID, runOver)
	if first.State != RunSucceeded {
		t.Fatalf("%+v %+v", first, first.Error)
	}
	// Whatever is started from here on exits as often as broken says.
	broken := map[int]RuntimeStatus{2: {Exists: true, Restarts: 1, ExitReason: ExitReasonExit, ExitCode: 1}}
	runner.set(func(r *capabilityRunner) {
		r.onStart = func(l Launch) {
			r.set(func(r *capabilityRunner) {
				delete(r.status, l.Record.ServiceID)
				if state, fails := broken[l.Record.Generation]; fails {
					r.status[l.Record.ServiceID] = state
				}
			})
		}
	})
	writeProject(t, s, "svc", "v2")
	began := time.Now()
	run, err = m.Deploy(ctx, unit, DeployOrder{OperationID: "two", ServiceID: first.ServiceID, Spec: spec})
	if err != nil {
		t.Fatal(err)
	}
	done := waitRun(t, m, unit, run.ID, runOver)
	if done.State != RunFailed || done.Rollback == nil || done.Rollback.State != "restored" || done.Rollback.FailedGeneration != 2 || done.Rollback.Generation != 3 {
		t.Fatalf("%+v %+v", done, done.Rollback)
	}
	if why := done.Rollback.Reason; why.Code != "SERVICE_EXITED" || !strings.Contains(why.Message, "exited twice before it answered") || detail(why, "exit_reason") != ExitReasonExit {
		t.Fatalf("%+v", why)
	}
	if time.Since(began) > 30*time.Second {
		t.Fatalf("it was waited for: %s", time.Since(began))
	}
	if r, _ := m.current(first.ServiceID); r.State != "ready" || r.Artifact.Digest != first.Result.Digest {
		t.Fatalf("what runs: %+v", r)
	}
}

// A version that ran is not taken for one that does not start: where it is
// started again as it is, and where there is nothing to go back to, it has the
// five attempts of its supervisor.
func TestWhatRanKeepsItsFiveAttempts(t *testing.T) {
	ctx := context.Background()
	twice := RuntimeStatus{Exists: true, Restarts: 1, ExitReason: ExitReasonExit, ExitCode: 1}
	// waits fails the test unless generation is waited for although it exited
	// twice, and is over once its supervisor gave it up.
	waits := func(t *testing.T, m *Manager, runner *capabilityRunner, id string, generation int) {
		t.Helper()
		waitCurrent(t, m, id, func(r Record) bool { return r.Generation == generation && r.State == "starting" })
		time.Sleep(150 * time.Millisecond) // many observations
		if r, _ := m.current(id); r.Generation != generation || r.State != "starting" {
			t.Fatalf("not waited for: %d %s %+v", r.Generation, r.State, r.LastError)
		}
		runner.set(func(r *capabilityRunner) {
			r.status[id] = RuntimeStatus{Exists: true, GaveUp: true, Restarts: 4, ExitReason: ExitReasonExit}
		})
		failed := waitCurrent(t, m, id, func(r Record) bool { return r.State == "failed" })
		if failed.Generation != generation || failed.LastError == nil || failed.LastError.Code != "SERVICE_RESTART_GAVE_UP" {
			t.Fatalf("%d %+v", failed.Generation, failed.LastError)
		}
	}
	// exits has every generation from here on exit twice, but for those that are
	// named.
	exits := func(runner *capabilityRunner, unless ...int) {
		runner.set(func(r *capabilityRunner) {
			r.onStart = func(l Launch) {
				r.set(func(r *capabilityRunner) {
					delete(r.status, l.Record.ServiceID)
					if !slices.Contains(unless, l.Record.Generation) {
						r.status[l.Record.ServiceID] = twice
					}
				})
			}
		})
	}
	spec := goSpec("svc")
	spec.StartTimeoutSeconds = 60
	built := func(t *testing.T) (*Manager, Scope, Scope, *buildingRunner, BuildRun) {
		t.Helper()
		m, s, runner, _ := buildingFixture(t)
		unit := unitScope(s, "wu_app")
		run, err := m.Deploy(ctx, unit, DeployOrder{OperationID: "one", Spec: spec})
		if err != nil {
			t.Fatal(err)
		}
		first := waitRun(t, m, unit, run.ID, runOver)
		if first.State != RunSucceeded {
			t.Fatalf("%+v %+v", first, first.Error)
		}
		return m, s, unit, runner, first
	}
	t.Run("restarted as it is", func(t *testing.T) {
		m, _, unit, runner, first := built(t)
		exits(runner.capabilityRunner)
		receipt, err := m.Execute(ctx, Scope{Owner: unit.Owner, Unit: unit.Unit}, Request{Action: "restart", OperationID: "again", ServiceID: first.ServiceID})
		if err != nil {
			t.Fatal(err)
		}
		waits(t, m, runner.capabilityRunner, first.ServiceID, 2)
		_, again, _ := receiptOf(t, receipt)
		if done := waitRun(t, m, unit, again.ID, runOver); done.State != RunFailed || done.Rollback != nil {
			t.Fatalf("%+v", done)
		}
	})
	t.Run("restarted for its settings", func(t *testing.T) {
		m, _, unit, runner, first := built(t)
		exits(runner.capabilityRunner)
		if update, err := m.SetServiceConfig(ctx, Scope{Owner: unit.Owner, Unit: unit.Unit}, first.ServiceID, ServiceConfig{MemoryMiB: 700}); err != nil || !update.Restarted {
			t.Fatalf("%+v %v", update, err)
		}
		waits(t, m, runner.capabilityRunner, first.ServiceID, 2)
	})
	t.Run("the same version put into use again", func(t *testing.T) {
		m, _, unit, runner, first := built(t)
		exits(runner.capabilityRunner)
		if _, err := m.ActivateResult(ctx, unit, ActivateOrder{OperationID: "again", ServiceID: first.ServiceID, Artifact: *first.Result}); err != nil {
			t.Fatal(err)
		}
		waits(t, m, runner.capabilityRunner, first.ServiceID, 2)
	})
	t.Run("gone back to", func(t *testing.T) {
		m, s, unit, runner, first := built(t)
		exits(runner.capabilityRunner)
		writeProject(t, s, "svc", "v2")
		run, err := m.Deploy(ctx, unit, DeployOrder{OperationID: "two", ServiceID: first.ServiceID, Spec: spec})
		if err != nil {
			t.Fatal(err)
		}
		waits(t, m, runner.capabilityRunner, first.ServiceID, 3)
		if done := waitRun(t, m, unit, run.ID, runOver); done.Rollback == nil || done.Rollback.State != "failed" || done.Rollback.Reason.Code != "SERVICE_EXITED" {
			t.Fatalf("%+v %+v", done, done.Rollback)
		}
	})
	t.Run("with nothing to go back to", func(t *testing.T) {
		// Its source is started as it is, on a platform that keeps none of it.
		m, s, runner, _ := contractFixture(t)
		unit, r := standingService(t, m, s, "wu_api")
		exits(runner)
		replacement := r.Spec
		replacement.StartArgv = []string{"python3", "app.py", "--other"}
		replacement.StartTimeoutSeconds = 60
		if _, err := m.Execute(ctx, unit, Request{Action: "restart", OperationID: "two", ServiceID: r.ServiceID, Replacement: &replacement}); err != nil {
			t.Fatal(err)
		}
		waits(t, m, runner, r.ServiceID, 2)
		// Nor is it new because its last start failed.
		if _, err := m.Execute(ctx, unit, Request{Action: "restart", OperationID: "three", ServiceID: r.ServiceID}); err != nil {
			t.Fatal(err)
		}
		waits(t, m, runner, r.ServiceID, 3)
	})
	t.Run("found when the host was restarted", func(t *testing.T) {
		m, s, runner, gateway := contractFixture(t)
		unit, r := standingService(t, m, s, "wu_api")
		if _, err := m.Execute(ctx, unit, Request{Action: "restart", OperationID: "again", ServiceID: r.ServiceID}); err != nil {
			t.Fatal(err)
		}
		waitGeneration(t, m, r.ServiceID, 2)
		options := m.options
		if err := m.Close(); err != nil {
			t.Fatal(err)
		}
		m.mu.Lock()
		record := m.disk.Records[r.ServiceID]
		record.State, record.Phase, record.LastHealth = "starting", "http", nil
		err := m.commitLocked(func(d *diskState) { d.Records[r.ServiceID] = record })
		m.mu.Unlock()
		if err != nil {
			t.Fatal(err)
		}
		gateway.mu.Lock()
		gateway.failProbe = true
		gateway.mu.Unlock()
		runner.set(func(c *capabilityRunner) { c.status[r.ServiceID] = twice })
		next, err := NewManager(options)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = next.Close() })
		if err = next.Preflight(ctx); err != nil {
			t.Fatal(err)
		}
		waitCurrent(t, next, r.ServiceID, func(r Record) bool { return r.State == "degraded" })
		time.Sleep(80 * time.Millisecond)
		if still, _ := next.current(r.ServiceID); still.State != "degraded" || still.LastError == nil || still.LastError.Code != "SERVICE_RESTARTING" {
			t.Fatalf("%s %+v", still.State, still.LastError)
		}
	})
	// One that never ran is new as often as it is tried.
	t.Run("what never ran", func(t *testing.T) {
		m, s, runner, _ := buildingFixture(t)
		unit := unitScope(s, "wu_app")
		exits(runner.capabilityRunner)
		service := ""
		for i, version := range []string{"v1", "v2"} {
			writeProject(t, s, "svc", version)
			run, err := m.Deploy(ctx, unit, DeployOrder{OperationID: version, ServiceID: service, Spec: spec})
			if err != nil {
				t.Fatal(err)
			}
			done := waitRun(t, m, unit, run.ID, runOver)
			if service = done.ServiceID; done.State != RunFailed || done.Rollback != nil || done.Error.Code != "SERVICE_EXITED" || done.Generation != i+1 {
				t.Fatalf("%+v %+v", done, done.Error)
			}
		}
		// Once it ran it is not any more.
		exits(runner.capabilityRunner, 3)
		writeProject(t, s, "svc", "v3")
		run, err := m.Deploy(ctx, unit, DeployOrder{OperationID: "v3", ServiceID: service, Spec: spec})
		if err != nil {
			t.Fatal(err)
		}
		if done := waitRun(t, m, unit, run.ID, runOver); done.State != RunSucceeded {
			t.Fatalf("%+v %+v", done, done.Error)
		}
		if _, err = m.Execute(ctx, Scope{Owner: unit.Owner, Unit: unit.Unit}, Request{Action: "restart", OperationID: "again", ServiceID: service}); err != nil {
			t.Fatal(err)
		}
		waits(t, m, runner.capabilityRunner, service, 4)
	})
}

// The host was restarted while the generation started: what is found then is
// held to the same. One that had answered is left to its supervisor.
func TestAfterAHostRestartAStartThatExitedTwiceIsOver(t *testing.T) {
	for _, answered := range []bool{false, true} {
		name := "had not answered"
		if answered {
			name = "had answered"
		}
		t.Run(name, func(t *testing.T) {
			m, s, runner, gateway := contractFixture(t)
			_, r := standingService(t, m, s, "wu_api")
			options := m.options
			if err := m.Close(); err != nil {
				t.Fatal(err)
			}
			if !answered {
				m.mu.Lock()
				record := m.disk.Records[r.ServiceID]
				record.State, record.Phase, record.LastHealth = "starting", "http", nil
				err := m.commitLocked(func(d *diskState) { d.Records[r.ServiceID] = record })
				m.mu.Unlock()
				if err != nil {
					t.Fatal(err)
				}
			}
			gateway.mu.Lock()
			gateway.failProbe = true
			gateway.mu.Unlock()
			runner.set(func(c *capabilityRunner) {
				c.status[r.ServiceID] = RuntimeStatus{Exists: true, Running: true, Restarts: 1, ExitReason: ExitReasonExit}
			})
			next, err := NewManager(options)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = next.Close() })
			if err = next.Preflight(context.Background()); err != nil {
				t.Fatal(err)
			}
			// Once: it may still come up.
			waitCurrent(t, next, r.ServiceID, func(r Record) bool { return r.State == "degraded" })
			time.Sleep(80 * time.Millisecond)
			if still, _ := next.current(r.ServiceID); still.State != "degraded" {
				t.Fatalf("%s %+v", still.State, still.LastError)
			}
			// Twice.
			runner.set(func(c *capabilityRunner) {
				c.status[r.ServiceID] = RuntimeStatus{Exists: true, Restarts: 1, ExitReason: ExitReasonExit}
			})
			if answered {
				time.Sleep(80 * time.Millisecond)
				if still, _ := next.current(r.ServiceID); still.State != "degraded" || still.LastError == nil || still.LastError.Code != "SERVICE_RESTARTING" {
					t.Fatalf("%s %+v", still.State, still.LastError)
				}
				return
			}
			failed := waitCurrent(t, next, r.ServiceID, func(r Record) bool { return r.State == "failed" })
			if e := failed.LastError; e == nil || e.Code != "SERVICE_EXITED" || !strings.Contains(e.Message, "exited twice before it answered") {
				t.Fatalf("%+v", e)
			}
		})
	}
}
