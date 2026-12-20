package webservice

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"
)

// deployed starts a built service and returns it with the run that built it.
func deployed(t *testing.T, m *Manager, scope Scope, name string) (Record, BuildRun) {
	t.Helper()
	run, err := m.Deploy(context.Background(), scope, DeployOrder{OperationID: "first-" + name, Spec: goSpec(name)})
	if err != nil {
		t.Fatal(err)
	}
	done := waitRun(t, m, scope, run.ID, runOver)
	if done.State != RunSucceeded {
		text, _ := json.MarshalIndent(done, "", "  ")
		t.Fatalf("the first version did not start: %s", text)
	}
	record, _ := m.current(done.ServiceID)
	return record, done
}

func operationOf(t *testing.T, m *Manager, scope Scope, id string) (Record, string, *Error) {
	t.Helper()
	status, err := m.Execute(context.Background(), scope, Request{Action: "status", ServiceID: id})
	if err != nil {
		t.Fatal(err)
	}
	var fields struct {
		Status string `json:"operation_status"`
		Error  *Error `json:"operation_error"`
	}
	if err = json.Unmarshal(status, &fields); err != nil {
		t.Fatal(err)
	}
	return decodeRecord(t, status), fields.Status, fields.Error
}

// A version that builds but does not answer is stopped, and the last version
// that did answer is started again from its kept result.
func TestVersionThatDoesNotStartIsRolledBack(t *testing.T) {
	m, s, runner, gateway := buildingFixture(t)
	ctx := context.Background()
	service, first := deployed(t, m, s, "svc")
	writeProject(t, s, "svc", "v2 exits at start")
	second := goSpec("svc")
	second.StartArgv = []string{"{{ARTIFACT}}", "--port={{PORT}}", "--crash"}
	gateway.sick("--crash", true)
	run, err := m.Deploy(ctx, s, DeployOrder{OperationID: "v2", ServiceID: service.ServiceID, Spec: second})
	if err != nil {
		t.Fatal(err)
	}
	if run.Generation != 2 || run.State != RunPreparing || !run.Activate {
		t.Fatalf("receipt: %+v", run)
	}
	done := waitRun(t, m, s, run.ID, runOver)
	if done.State != RunFailed || done.Error == nil || done.Error.Code != "HEALTH_CHECK_FAILED" || done.Rollback == nil {
		t.Fatalf("run: %+v %+v", done, done.Error)
	}
	back := done.Rollback
	if back.State != "restored" || back.FailedGeneration != 2 || back.Generation != 3 || back.Artifact == nil || back.Artifact.Digest != first.Result.Digest || back.Reason.Code != "HEALTH_CHECK_FAILED" || back.WaitedSeconds <= 0 || back.DownSeconds < back.WaitedSeconds || back.Error != nil {
		t.Fatalf("rollback: %+v", back)
	}
	if got := stepKinds(done); got != "source:succeeded build:succeeded build:succeeded start:failed" {
		t.Fatalf("steps: %s", got)
	}
	// The service runs what it ran before, under what it ran it with.
	now, status, opError := operationOf(t, m, s, service.ServiceID)
	current, _ := m.current(service.ServiceID)
	if now.State != "ready" || current.Generation != 3 || current.Artifact.Digest != first.Result.Digest || !reflect.DeepEqual(current.Spec.StartArgv, goSpec("svc").StartArgv) || current.LastError != nil {
		t.Fatalf("after the rollback: %+v", current)
	}
	if current.LeaseID != service.LeaseID || !current.LeaseExpiresAt.Equal(service.LeaseExpiresAt) || current.Spec.LeaseSeconds != service.Spec.LeaseSeconds {
		t.Fatalf("the rollback changed the lease: %+v", current)
	}
	if status != "failed" || opError == nil || opError.Code != "HEALTH_CHECK_FAILED" || !strings.Contains(opError.Message, "started again") || opError.Details["rolled_back"] != true {
		t.Fatalf("operation: %s %+v", status, opError)
	}
	if starts := runner.launchedFrom(service.ServiceID); !reflect.DeepEqual(starts, []string{first.Result.Digest, done.Result.Digest, first.Result.Digest}) {
		t.Fatalf("starts: %v", starts)
	}
	// Why it was given up stays with the generation that failed.
	m.mu.Lock()
	failed := m.disk.History[service.ServiceID][2]
	m.mu.Unlock()
	if failed.State != "failed" || failed.LastError == nil || failed.LastError.Code != "HEALTH_CHECK_FAILED" || failed.Artifact.Digest != done.Result.Digest {
		t.Fatalf("history of the failed generation: %+v", failed)
	}
	// The result that never answered is not kept; the one that runs is.
	results, _ := m.Results(s, service.ServiceID)
	if len(results.Releases) != 1 || results.Releases[0].Artifact.Digest != first.Result.Digest || results.Releases[0].Generation != 3 {
		t.Fatalf("releases: %+v", results.Releases)
	}
	deadline := time.Now().Add(3 * time.Second)
	for len(runner.holds(s.Owner)) != 1 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if held := runner.holds(s.Owner); !reflect.DeepEqual(held, []string{first.Result.Digest}) {
		t.Fatalf("results on the runner: %v", held)
	}
}

// The other ways a version can fail to start, and what there is to go back to.
func TestRollbackGoesOnlyToWhatWasRunning(t *testing.T) {
	ctx := context.Background()
	t.Run("a process that exits", func(t *testing.T) {
		m, s, runner, _ := buildingFixture(t)
		service, first := deployed(t, m, s, "svc")
		writeProject(t, s, "svc", "v2")
		runner.set(func(r *capabilityRunner) {
			r.onStart = func(l Launch) {
				if l.Record.Generation == 2 {
					go r.set(func(r *capabilityRunner) {
						r.status[l.Record.ServiceID] = RuntimeStatus{Exists: true, Running: false, ExitCode: 1, ExitReason: ExitReasonExit}
					})
				} else {
					delete(r.status, l.Record.ServiceID)
				}
			}
		})
		run, err := m.Deploy(ctx, s, DeployOrder{OperationID: "v2", ServiceID: service.ServiceID, Spec: goSpec("svc")})
		if err != nil {
			t.Fatal(err)
		}
		done := waitRun(t, m, s, run.ID, runOver)
		if done.State != RunFailed || done.Rollback == nil || done.Rollback.State != "restored" || done.Rollback.Reason.Code != "SERVICE_EXITED" {
			t.Fatalf("run: %+v %+v", done, done.Rollback)
		}
		if current, _ := m.current(service.ServiceID); current.State != "ready" || current.Artifact.Digest != first.Result.Digest {
			t.Fatalf("after the rollback: %+v", current)
		}
	})
	t.Run("the first version has nothing behind it", func(t *testing.T) {
		m, s, runner, gateway := buildingFixture(t)
		gateway.sick("--port={{PORT}}", true)
		run, err := m.Deploy(ctx, s, DeployOrder{OperationID: "only", Spec: goSpec("svc")})
		if err != nil {
			t.Fatal(err)
		}
		done := waitRun(t, m, s, run.ID, runOver)
		if done.State != RunFailed || done.Rollback != nil || done.Error.Code != "HEALTH_CHECK_FAILED" {
			t.Fatalf("run: %+v", done)
		}
		record, status, opError := operationOf(t, m, s, done.ServiceID)
		if record.State != "failed" || status != "failed" || opError.Details["rolled_back"] != nil {
			t.Fatalf("service: %+v %s %+v", record, status, opError)
		}
		if starts := runner.launchedFrom(done.ServiceID); len(starts) != 1 {
			t.Fatalf("starts: %v", starts)
		}
	})
	t.Run("the running version restarted is not replaced by an older one", func(t *testing.T) {
		m, s, runner, gateway := buildingFixture(t)
		service, first := deployed(t, m, s, "svc")
		writeProject(t, s, "svc", "v2")
		run, err := m.Deploy(ctx, s, DeployOrder{OperationID: "v2", ServiceID: service.ServiceID, Spec: goSpec("svc")})
		if err != nil {
			t.Fatal(err)
		}
		second := waitRun(t, m, s, run.ID, runOver)
		if second.State != RunSucceeded {
			t.Fatalf("v2: %+v", second)
		}
		// The same source again: the same result, which now does not answer
		// (its data, its settings, the machine). Version 1 is not what the
		// owner asked for, so it is not brought back behind their back.
		gateway.sick(second.Result.Digest, true)
		receipt, err := m.Execute(ctx, s, Request{Action: "restart", OperationID: "again", ServiceID: service.ServiceID})
		if err != nil {
			t.Fatal(err)
		}
		_, again, _ := receiptOf(t, receipt)
		done := waitRun(t, m, s, again.ID, runOver)
		if done.State != RunFailed || done.Rollback != nil {
			t.Fatalf("run: %+v %+v", done, done.Rollback)
		}
		current, _ := m.current(service.ServiceID)
		if current.State != "failed" || current.Generation != 3 || current.Artifact.Digest != second.Result.Digest {
			t.Fatalf("service: %+v", current)
		}
		starts := runner.launchedFrom(service.ServiceID)
		if !reflect.DeepEqual(starts, []string{first.Result.Digest, second.Result.Digest, second.Result.Digest}) {
			t.Fatalf("starts: %v", starts)
		}
	})
	t.Run("what was running does not start either", func(t *testing.T) {
		m, s, _, gateway := buildingFixture(t)
		service, first := deployed(t, m, s, "svc")
		writeProject(t, s, "svc", "v2")
		second := goSpec("svc")
		second.StartArgv = append(second.StartArgv, "--crash")
		gateway.sick("--crash", true)
		gateway.sick(first.Result.Digest, true)
		run, err := m.Deploy(ctx, s, DeployOrder{OperationID: "v2", ServiceID: service.ServiceID, Spec: second})
		if err != nil {
			t.Fatal(err)
		}
		done := waitRun(t, m, s, run.ID, runOver)
		if done.State != RunFailed || done.Rollback == nil || done.Rollback.State != "failed" || done.Rollback.Error == nil || done.Rollback.Generation != 3 {
			t.Fatalf("run: %+v %+v", done, done.Rollback)
		}
		record, status, opError := operationOf(t, m, s, service.ServiceID)
		if record.State != "failed" || record.Generation != 3 || status != "failed" || opError.Details["rolled_back"] != false || !strings.Contains(opError.Message, "could not be started again") {
			t.Fatalf("service: %+v %s %+v", record, status, opError)
		}
	})
}

// The same result under a start command that breaks it: what comes back is the
// result with the command that worked.
func TestSameResultWithNewSettingsRollsBackToTheOldSettings(t *testing.T) {
	m, s, runner, gateway := buildingFixture(t)
	ctx := context.Background()
	service, first := deployed(t, m, s, "svc")
	changed := goSpec("")
	changed.StartArgv = []string{"{{ARTIFACT}}", "--port={{PORT}}", "--bad-flag"}
	gateway.sick("--bad-flag", true)
	runner.with(func(r *buildingRunner) { r.reuse = true })
	receipt, err := m.Execute(ctx, s, Request{Action: "restart", OperationID: "settings", ServiceID: service.ServiceID, Replacement: &changed})
	if err != nil {
		t.Fatal(err)
	}
	_, build, _ := receiptOf(t, receipt)
	done := waitRun(t, m, s, build.ID, runOver)
	if done.State != RunFailed || done.Rollback == nil || done.Rollback.State != "restored" || !done.Reused || done.Result.Digest != first.Result.Digest {
		t.Fatalf("run: %+v %+v", done, done.Rollback)
	}
	current, _ := m.current(service.ServiceID)
	if current.State != "ready" || current.Generation != 3 || !reflect.DeepEqual(current.Spec.StartArgv, goSpec("svc").StartArgv) || current.Artifact.Digest != first.Result.Digest {
		t.Fatalf("after the rollback: %+v", current)
	}
	// The source was not sent again for a result the runner already had.
	if asked := runner.build(t, done.ID); asked.uploads != 0 {
		t.Fatalf("uploads for a reused result: %d", asked.uploads)
	}
	if held := runner.holds(s.Owner); len(held) != 1 {
		t.Fatalf("results on the runner: %v", held)
	}
}

// A build can be cancelled while it runs, and is cancelled by whatever takes
// its service over.
func TestBuildRunsCanBeCancelledAndSuperseded(t *testing.T) {
	ctx := context.Background()
	t.Run("cancelling the next version keeps the running one", func(t *testing.T) {
		m, s, runner, _ := buildingFixture(t)
		service, first := deployed(t, m, s, "svc")
		writeProject(t, s, "svc", "v2")
		runner.with(func(r *buildingRunner) { r.hold = true })
		run, err := m.Deploy(ctx, s, DeployOrder{OperationID: "v2", ServiceID: service.ServiceID, Spec: goSpec("svc")})
		if err != nil {
			t.Fatal(err)
		}
		waitRun(t, m, s, run.ID, func(run BuildRun) bool { return run.State == RunBuilding })
		cancelled, err := m.CancelBuildRun(ctx, s, run.ID)
		if err != nil || cancelled.State != RunCancelled || cancelled.Error.Code != "OPERATION_CANCELLED" {
			t.Fatalf("cancel: %+v %v", cancelled, err)
		}
		if got := stepKinds(cancelled); got != "source:succeeded build:cancelled build:cancelled start:cancelled" {
			t.Fatalf("steps: %s", got)
		}
		runner.bmu.Lock()
		told := reflect.DeepEqual(runner.cancels, []string{run.ID})
		runner.bmu.Unlock()
		if !told {
			t.Fatal("the runner was not told to stop the build")
		}
		record, status, opError := operationOf(t, m, s, service.ServiceID)
		if record.State != "ready" || record.Generation != 1 || status != "cancelled" || opError.Code != "OPERATION_CANCELLED" {
			t.Fatalf("service: %+v %s %+v", record, status, opError)
		}
		if starts := runner.launchedFrom(service.ServiceID); !reflect.DeepEqual(starts, []string{first.Result.Digest}) {
			t.Fatalf("starts: %v", starts)
		}
		// Cancelling again changes nothing.
		if again, err := m.CancelBuildRun(ctx, s, run.ID); err != nil || again.State != RunCancelled {
			t.Fatalf("second cancel: %+v %v", again, err)
		}
	})
	t.Run("cancelling a first start leaves the service stopped", func(t *testing.T) {
		m, s, runner, _ := buildingFixture(t)
		runner.with(func(r *buildingRunner) { r.hold = true })
		run, err := m.Deploy(ctx, s, DeployOrder{OperationID: "new", Spec: goSpec("svc")})
		if err != nil {
			t.Fatal(err)
		}
		waitRun(t, m, s, run.ID, func(run BuildRun) bool { return run.State == RunBuilding })
		if _, err = m.CancelBuildRun(ctx, s, run.ID); err != nil {
			t.Fatal(err)
		}
		record := waitManager(t, m, s, run.ServiceID, "stopped")
		_, status, _ := operationOf(t, m, s, run.ServiceID)
		if record.Generation != 1 || status != "cancelled" || len(runner.launchedFrom(run.ServiceID)) != 0 {
			t.Fatalf("service: %+v %s", record, status)
		}
	})
	t.Run("stopping the service ends its build", func(t *testing.T) {
		m, s, runner, _ := buildingFixture(t)
		service, _ := deployed(t, m, s, "svc")
		writeProject(t, s, "svc", "v2")
		runner.with(func(r *buildingRunner) { r.hold = true })
		run, err := m.Deploy(ctx, s, DeployOrder{OperationID: "v2", ServiceID: service.ServiceID, Spec: goSpec("svc")})
		if err != nil {
			t.Fatal(err)
		}
		waitRun(t, m, s, run.ID, func(run BuildRun) bool { return run.State == RunBuilding })
		if _, err = m.Execute(ctx, s, Request{Action: "stop", OperationID: "stop", ServiceID: service.ServiceID}); err != nil {
			t.Fatal(err)
		}
		done := waitRun(t, m, s, run.ID, runOver)
		if done.State != RunCancelled || !strings.Contains(done.Error.Message, "later request") {
			t.Fatalf("run: %+v %+v", done, done.Error)
		}
		record := waitManager(t, m, s, service.ServiceID, "stopped")
		runner.with(func(r *buildingRunner) { r.hold = false })
		time.Sleep(60 * time.Millisecond)
		if r, _ := m.current(service.ServiceID); r.State != "stopped" || r.Generation != record.Generation || len(runner.launchedFrom(service.ServiceID)) != 1 {
			t.Fatalf("a stopped service was started by its old build: %+v", r)
		}
	})
	t.Run("a newer order replaces an older one", func(t *testing.T) {
		m, s, runner, _ := buildingFixture(t)
		service, _ := deployed(t, m, s, "svc")
		writeProject(t, s, "svc", "v2")
		runner.with(func(r *buildingRunner) { r.hold = true })
		older, err := m.Deploy(ctx, s, DeployOrder{OperationID: "v2", ServiceID: service.ServiceID, Spec: goSpec("svc")})
		if err != nil {
			t.Fatal(err)
		}
		waitRun(t, m, s, older.ID, func(run BuildRun) bool { return run.State == RunBuilding })
		writeProject(t, s, "svc", "v3")
		newer, err := m.Deploy(ctx, s, DeployOrder{OperationID: "v3", ServiceID: service.ServiceID, Spec: goSpec("svc")})
		if err != nil {
			t.Fatal(err)
		}
		if done := waitRun(t, m, s, older.ID, runOver); done.State != RunCancelled {
			t.Fatalf("the older order: %+v", done)
		}
		runner.with(func(r *buildingRunner) { r.hold = false })
		if done := waitRun(t, m, s, newer.ID, runOver); done.State != RunSucceeded || done.Generation != 2 {
			t.Fatalf("the newer order: %+v %+v", done, done.Error)
		}
		runs, err := m.BuildRuns(s, service.ServiceID)
		if err != nil || len(runs) != 3 || runs[0].ID != newer.ID || runs[1].ID != older.ID {
			t.Fatalf("runs of the service: %v %v", len(runs), err)
		}
	})
	t.Run("a run that is replacing the generation cannot be cancelled", func(t *testing.T) {
		m, s, _, gateway := buildingFixture(t, func(o *Options) { o.StartTimeout = 400 * time.Millisecond })
		gateway.sick("--port={{PORT}}", true)
		run, err := m.Deploy(ctx, s, DeployOrder{OperationID: "slow", Spec: goSpec("svc")})
		if err != nil {
			t.Fatal(err)
		}
		waitRun(t, m, s, run.ID, func(run BuildRun) bool { return run.State == RunActivating })
		_, err = m.CancelBuildRun(ctx, s, run.ID)
		requireCode(t, err, CodeBuildNotCancelled)
		gateway.sick("--port={{PORT}}", false)
		if done := waitRun(t, m, s, run.ID, runOver); done.State != RunSucceeded {
			t.Fatalf("run: %+v", done)
		}
	})
}

// An order may take a service over while its first version is still being
// built. There is nothing that could go on running, so the service ends the way
// that order does, with its reason, and not as something that disappeared.
func TestOrderThatTakesOverAFirstBuild(t *testing.T) {
	ctx := context.Background()
	broken := func(r *buildingRunner) {
		r.outcome = outcomeByPurpose(scriptedOutcome{state: BuildFailed, exit: 1, logs: map[int]string{0: "./main.go:3: undefined: x\n"}}, scriptedOutcome{})
		r.hold = false
	}
	// takenOver leaves a service whose first version was replaced, while it was
	// built, by an order for the second.
	takenOver := func(t *testing.T) (*Manager, Scope, *buildingRunner, BuildRun) {
		t.Helper()
		m, s, runner, _ := buildingFixture(t)
		runner.with(func(r *buildingRunner) { r.hold = true })
		first, err := m.Deploy(ctx, s, DeployOrder{OperationID: "v1", Spec: goSpec("svc")})
		if err != nil {
			t.Fatal(err)
		}
		waitRun(t, m, s, first.ID, func(run BuildRun) bool { return run.State == RunBuilding })
		writeProject(t, s, "svc", "v2")
		second, err := m.Deploy(ctx, s, DeployOrder{OperationID: "v2", ServiceID: first.ServiceID, Spec: goSpec("svc")})
		if err != nil {
			t.Fatal(err)
		}
		if done := waitRun(t, m, s, first.ID, runOver); done.State != RunCancelled {
			t.Fatalf("the order that was replaced: %+v", done)
		}
		waitRun(t, m, s, second.ID, func(run BuildRun) bool { return run.State == RunBuilding })
		return m, s, runner, second
	}
	// settled is the service once several rounds of checks had a look at it.
	settled := func(t *testing.T, m *Manager, s Scope, id string) (Record, string, *Error) {
		t.Helper()
		time.Sleep(100 * time.Millisecond)
		return operationOf(t, m, s, id)
	}

	t.Run("and fails", func(t *testing.T) {
		m, s, runner, second := takenOver(t)
		runner.with(broken)
		done := waitRun(t, m, s, second.ID, runOver)
		record, status, opError := operationOf(t, m, s, second.ServiceID)
		if record.State != "failed" || record.LastError == nil || record.LastError.Code != CodeBuildFailed || status != "failed" || opError.Code != CodeBuildFailed {
			t.Fatalf("when the run was over: %+v, the service %s %+v, its operation %s %+v", done.Error, record.State, record.LastError, status, opError)
		}
		if record, _, _ = settled(t, m, s, second.ServiceID); record.State != "failed" || record.Generation != 1 || len(runner.launchedFrom(second.ServiceID)) != 0 {
			t.Fatalf("the service later: %+v", record)
		}
		// It can be started again.
		runner.with(func(r *buildingRunner) { r.outcome = nil })
		again, err := m.Deploy(ctx, s, DeployOrder{OperationID: "v3", ServiceID: second.ServiceID, Spec: goSpec("svc")})
		if err != nil {
			t.Fatal(err)
		}
		if done = waitRun(t, m, s, again.ID, runOver); done.State != RunSucceeded || done.Generation != 2 {
			t.Fatalf("after it failed: %+v %+v", done, done.Error)
		}
	})
	t.Run("and is cancelled", func(t *testing.T) {
		m, s, runner, second := takenOver(t)
		if cancelled, err := m.CancelBuildRun(ctx, s, second.ID); err != nil || cancelled.State != RunCancelled {
			t.Fatalf("cancel: %+v %v", cancelled, err)
		}
		waitManager(t, m, s, second.ServiceID, "stopped")
		if record, status, _ := settled(t, m, s, second.ServiceID); record.State != "stopped" || record.LastError != nil || status != "cancelled" || len(runner.launchedFrom(second.ServiceID)) != 0 {
			t.Fatalf("service: %+v %s", record, status)
		}
	})
	t.Run("and is cancelled while it waits for its turn", func(t *testing.T) {
		m, s, runner, second := takenOver(t)
		m.mu.Lock()
		turn := m.serviceLockLocked(second.ServiceID)
		m.mu.Unlock()
		turn.Lock()
		runner.with(func(r *buildingRunner) { r.hold = false })
		waiting := func(what string, is func(*hostRun) bool) {
			t.Helper()
			waitTold(t, what, func() bool {
				m.mu.Lock()
				defer m.mu.Unlock()
				return is(m.runs[second.ID])
			})
		}
		waiting("that the run waits for its turn", func(*hostRun) bool { return m.busy[second.ServiceID] == 1 })
		ended := make(chan error, 1)
		go func() {
			_, err := m.CancelBuildRun(ctx, s, second.ID)
			ended <- err
		}()
		waiting("that the run is cancelled", func(run *hostRun) bool { return run.Cancelled })
		turn.Unlock()
		if err := <-ended; err != nil {
			t.Fatal(err)
		}
		waitManager(t, m, s, second.ServiceID, "stopped")
		if record, status, _ := settled(t, m, s, second.ServiceID); record.State != "stopped" || status != "cancelled" || len(runner.launchedFrom(second.ServiceID)) != 0 {
			t.Fatalf("service: %+v %s", record, status)
		}
	})
	t.Run("and succeeds", func(t *testing.T) {
		m, s, runner, second := takenOver(t)
		runner.with(func(r *buildingRunner) { r.hold = false })
		done := waitRun(t, m, s, second.ID, runOver)
		if done.State != RunSucceeded || done.Generation != 2 {
			t.Fatalf("run: %+v %+v", done, done.Error)
		}
		if record, status, _ := settled(t, m, s, second.ServiceID); record.State != "ready" || record.Artifact.Digest != done.Result.Digest || status != "completed" || len(runner.launchedFrom(second.ServiceID)) != 1 {
			t.Fatalf("service: %+v %s", record, status)
		}
	})
	t.Run("and fails after the host was restarted", func(t *testing.T) {
		m, s, runner, second := takenOver(t)
		options := m.options
		if err := m.Close(); err != nil {
			t.Fatal(err)
		}
		next, err := NewManager(options)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = next.Close() })
		if err = next.Preflight(ctx); err != nil {
			t.Fatal(err)
		}
		runner.with(broken)
		if done := waitRun(t, next, s, second.ID, runOver); done.State != RunFailed {
			t.Fatalf("run: %+v", done)
		}
		if record, status, _ := settled(t, next, s, second.ServiceID); record.State != "failed" || record.LastError == nil || record.LastError.Code != CodeBuildFailed || status != "failed" {
			t.Fatalf("service: %+v %+v %s", record.State, record.LastError, status)
		}
	})
	// What may have been given to the runner is not touched: the next check says
	// what became of it.
	for phase, state := range map[string]string{"snapshot": "preparing", "starting": "reconciling"} {
		t.Run("and fails where the generation may have been started: "+phase, func(t *testing.T) {
			m, s, runner, _ := buildingFixture(t)
			service, first := deployed(t, m, s, "svc")
			writeProject(t, s, "svc", "v2")
			runner.with(func(r *buildingRunner) { r.hold = true })
			run, err := m.Deploy(ctx, s, DeployOrder{OperationID: "v2", ServiceID: service.ServiceID, Spec: goSpec("svc")})
			if err != nil {
				t.Fatal(err)
			}
			waitRun(t, m, s, run.ID, func(run BuildRun) bool { return run.State == RunBuilding })
			// Until the run is over no check looks at the service.
			m.mu.Lock()
			m.nextHealth[service.ServiceID] = m.now().Add(time.Hour)
			m.mu.Unlock()
			waitTold(t, "that no check is under way", func() bool {
				m.mu.Lock()
				defer m.mu.Unlock()
				return m.busy[service.ServiceID] == 0
			})
			m.mu.Lock()
			record := m.disk.Records[service.ServiceID]
			record.State, record.Phase, record.Instance = state, phase, Instance{}
			m.disk.Records[service.ServiceID] = record
			m.mu.Unlock()
			runner.with(broken)
			if done := waitRun(t, m, s, run.ID, runOver); done.State != RunFailed {
				t.Fatalf("run: %+v", done)
			}
			m.mu.Lock()
			delete(m.nextHealth, service.ServiceID)
			m.mu.Unlock()
			again := waitManager(t, m, s, service.ServiceID, "ready")
			if again.Generation != 1 || again.Artifact.Digest != first.Result.Digest || len(runner.launchedFrom(service.ServiceID)) != 1 {
				t.Fatalf("the version that ran: %+v", again)
			}
		})
	}
}

// A build's output is read by cursor through the host, step by step, while it
// runs and afterwards.
func TestBuildOutputIsReadByCursor(t *testing.T) {
	m, s, runner, _ := buildingFixture(t)
	ctx := context.Background()
	output := strings.Repeat("0123456789abcdef\n", 100)
	runner.with(func(r *buildingRunner) {
		r.outcome = func(BuildRequest) scriptedOutcome {
			return scriptedOutcome{logs: map[int]string{0: "go: downloading example.com/x v1.2.3\n", 1: output}}
		}
	})
	service, run := startBuilt(t, m, s, builtStart("v1", "svc"))
	text, cursor := "", ""
	for pages := 0; pages < 50; pages++ {
		page, err := m.BuildRunLogs(ctx, s, run.ID, 2, cursor, 300)
		if err != nil {
			t.Fatal(err)
		}
		if len(page.Text) > 300 {
			t.Fatalf("a page of %d bytes", len(page.Text))
		}
		text, cursor = text+page.Text, page.NextCursor
		if page.EOF {
			break
		}
	}
	if text != output {
		t.Fatalf("read %d of %d bytes", len(text), len(output))
	}
	first, err := m.BuildRunLogs(ctx, s, run.ID, 1, "", 0)
	if err != nil || first.Text != "go: downloading example.com/x v1.2.3\n" || !first.EOF {
		t.Fatalf("first build step: %+v %v", first, err)
	}
	if run.Steps[2].LogBytes != int64(len(output)) {
		t.Fatalf("log size in the step: %+v", run.Steps[2])
	}
	for _, step := range []int{0, 3} {
		_, err = m.BuildRunLogs(ctx, s, run.ID, step, "", 0)
		requireCode(t, err, "INVALID_ARGUMENT")
	}
	_, err = m.BuildRunLogs(ctx, s, run.ID, 9, "", 0)
	requireCode(t, err, "INVALID_ARGUMENT")
	_, err = m.BuildRunLogs(ctx, s, run.ID, 1, "", 1<<20)
	requireCode(t, err, "INVALID_ARGUMENT")
	// Another conversation, another account and another unit see none of it.
	for _, other := range []Scope{{Owner: s.Owner, Session: "session-b", Workspace: s.Workspace}, {Owner: "owner-b", Session: s.Session, Workspace: s.Workspace}, unitScope(s, "wu_x")} {
		if _, err = m.BuildRun(other, run.ID); err == nil {
			t.Fatalf("%+v read a run that is not its own", other)
		}
		requireCode(t, err, CodeBuildNotFound)
		_, err = m.BuildRunLogs(ctx, other, run.ID, 1, "", 0)
		requireCode(t, err, CodeBuildNotFound)
		_, err = m.CancelBuildRun(ctx, other, run.ID)
		requireCode(t, err, CodeBuildNotFound)
		if runs, err := m.BuildRuns(other, ""); err != nil || len(runs) != 0 {
			t.Fatalf("%+v lists runs: %v %v", other, runs, err)
		}
		if _, err = m.BuildRuns(other, service.ServiceID); err == nil {
			t.Fatalf("%+v listed another scope's service", other)
		}
	}
	// A website that is kept takes the runs of its builds with it.
	if _, err = m.AdoptService(ctx, s, service.ServiceID, "wu_kept"); err != nil {
		t.Fatal(err)
	}
	kept := s
	kept.Unit = "wu_kept"
	if got, err := m.BuildRun(kept, run.ID); err != nil || got.ID != run.ID {
		t.Fatalf("the unit cannot read its service's run: %v", err)
	}
	_, err = m.BuildRun(s, run.ID)
	requireCode(t, err, CodeBuildNotFound)
}
