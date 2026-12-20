package webservice

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// givenUp deploys a second version of a running service, holds its build on the
// runner and cancels the run, so that the host gives the build up. It returns
// the service, the result it runs and the run that was cancelled.
func givenUp(t *testing.T, m *Manager, s Scope, runner *buildingRunner, how func(*buildingRunner)) (Record, BuildRun, BuildRun) {
	t.Helper()
	ctx := context.Background()
	service, first := deployed(t, m, s, "svc")
	writeProject(t, s, "svc", "v2")
	runner.with(func(r *buildingRunner) { r.hold = true; how(r) })
	run, err := m.Deploy(ctx, s, DeployOrder{OperationID: "v2", ServiceID: service.ServiceID, Spec: goSpec("svc")})
	if err != nil {
		t.Fatal(err)
	}
	waitRun(t, m, s, run.ID, func(run BuildRun) bool { return run.State == RunBuilding })
	cancelled, err := m.CancelBuildRun(ctx, s, run.ID)
	if err != nil || cancelled.State != RunCancelled {
		t.Fatalf("cancel: %+v %v", cancelled, err)
	}
	return service, first, cancelled
}

func waitDeleted(t *testing.T, runner *buildingRunner, owner, digest string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		runner.bmu.Lock()
		gone := slices.Contains(runner.deleted, owner+" "+digest)
		runner.bmu.Unlock()
		if gone {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("result %s was never deleted from the runner; it holds %v", digest, runner.holds(owner))
}

func waitAbandoned(t *testing.T, m *Manager, want int) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	got := -1
	for time.Now().Before(deadline) {
		m.mu.Lock()
		got = len(m.disk.Abandoned)
		m.mu.Unlock()
		if got == want {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("builds the host still has to ask about: %d, want %d", got, want)
}

// A cancel can come too late: the build had just ended, and the runner answers
// that it succeeded and kept its result. The host takes note of the result, so
// that it goes by the rule for results nothing refers to instead of staying on
// the runner for good.
func TestResultOfABuildCancelledTooLateIsNotLeftBehind(t *testing.T) {
	m, s, runner, _ := buildingFixture(t)
	service, first, cancelled := givenUp(t, m, s, runner, func(r *buildingRunner) { r.cancelLate = true })
	late := runner.build(t, cancelled.ID).build
	if late.State != BuildSucceeded || late.Artifact == nil || late.Artifact.Digest == first.Result.Digest {
		t.Fatalf("the test's runner did not keep a result of the cancelled build: %+v", late)
	}
	if cancelled.Result != nil || cancelled.Artifact != nil {
		t.Fatalf("a cancelled run claims a result: %+v", cancelled)
	}
	waitDeleted(t, runner, s.Owner, late.Artifact.Digest)
	waitHeld(t, runner, s.Owner, first.Result.Digest)
	waitClaims(t, m, 2) // the service's one release and its result
	if r, _ := m.current(service.ServiceID); r.State != "ready" || r.Generation != 1 || r.Artifact.Digest != first.Result.Digest {
		t.Fatalf("the service after the cancelled build: %+v", r)
	}
}

// The runner keeps one copy of the same content per account. A result that
// came too late and is the very content a service runs is therefore noted, not
// deleted: deleting it would take the running version's result away.
func TestLateResultThatAServiceRunsIsKept(t *testing.T) {
	m, s, runner, _ := buildingFixture(t)
	var running string
	_, first, cancelled := givenUp(t, m, s, runner, func(r *buildingRunner) {
		r.cancelLate = true
		for digest := range r.artifacts["owner-a"] {
			running = digest
		}
		r.outcome = func(BuildRequest) scriptedOutcome { return scriptedOutcome{digest: running} }
	})
	if late := runner.build(t, cancelled.ID).build; late.Artifact == nil || late.Artifact.Digest != first.Result.Digest {
		t.Fatalf("the cancelled build's result: %+v, want the one that runs", late.Artifact)
	}
	time.Sleep(80 * time.Millisecond) // several rounds of the collector
	waitHeld(t, runner, s.Owner, first.Result.Digest)
	runner.bmu.Lock()
	deleted := slices.Clone(runner.deleted)
	runner.bmu.Unlock()
	if len(deleted) != 0 {
		t.Fatalf("deleted from the runner: %v", deleted)
	}
}

// A runner that is still stopping a build when it answers the cancel has not
// said how the build ends. The host asks again until it does, and meanwhile
// deletes nothing of that account: its build is still under way.
func TestBuildThatIsStillStoppingIsAskedAboutAgain(t *testing.T) {
	m, s, runner, _ := buildingFixture(t)
	_, first, cancelled := givenUp(t, m, s, runner, func(r *buildingRunner) { r.cancelSlow = true })
	waitAbandoned(t, m, 1)
	// Something of this account that nothing refers to: it has to wait.
	stray := scriptedDigest(BuildRequest{SourceDigest: "stray"})
	runner.with(func(r *buildingRunner) { r.artifacts[s.Owner][stray] = true })
	m.mu.Lock()
	err := m.commitLocked(func(d *diskState) {
		d.Artifacts[s.Owner][stray] = knownArtifact{BuildID: "bld_" + stray[:32], At: m.now()}
	})
	m.nextCollect = time.Time{}
	m.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(80 * time.Millisecond)
	if held := runner.holds(s.Owner); len(held) != 2 {
		t.Fatalf("results on the runner while a build of the account is being stopped: %v", held)
	}
	runner.bmu.Lock()
	asked := len(runner.cancels)
	runner.bmu.Unlock()
	if asked < 2 {
		t.Fatalf("the runner was asked about the build %d times", asked)
	}
	// The build ends after all, with a result: the stop came too late.
	runner.with(func(r *buildingRunner) { r.cancelSlow = false; r.finish(r.builds[cancelled.ID]) })
	late := runner.build(t, cancelled.ID).build.Artifact
	waitAbandoned(t, m, 0)
	waitDeleted(t, runner, s.Owner, late.Digest)
	waitDeleted(t, runner, s.Owner, stray)
	waitHeld(t, runner, s.Owner, first.Result.Digest)
}

// The host remembers across a restart which builds it has not heard the end
// of, also when the runner could not be reached at all.
func TestUnansweredCancelIsRepeatedAfterAHostRestart(t *testing.T) {
	m, s, runner, _ := buildingFixture(t)
	_, first, cancelled := givenUp(t, m, s, runner, func(r *buildingRunner) {
		r.cancelErr = &Error{Code: "RUNNER_UNAVAILABLE", Message: "no answer", Retryable: true}
	})
	waitAbandoned(t, m, 1)
	options := m.options
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	side, _ := readServices(t, m.Root())
	if entry, kept := side.Abandoned[cancelled.ID]; !kept || entry.Owner != s.Owner || entry.At.IsZero() {
		t.Fatalf("services.json does not say which build is unsettled: %+v", side.Abandoned)
	}
	// An older host rewrites registry.json from the fields it knows.
	if registry, err := os.ReadFile(filepath.Join(m.Root(), hostRegistryFile)); err != nil || strings.Contains(string(registry), "abandoned") || strings.Contains(string(registry), cancelled.ID) {
		t.Fatalf("registry.json holds the unsettled build: %v", err)
	}
	// Meanwhile the build ran to its end on the runner.
	runner.with(func(r *buildingRunner) { r.cancelErr = nil; r.finish(r.builds[cancelled.ID]) })
	late := runner.build(t, cancelled.ID).build.Artifact
	next, err := NewManager(options)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = next.Close() })
	if err = next.Preflight(context.Background()); err != nil {
		t.Fatal(err)
	}
	waitAbandoned(t, next, 0)
	waitDeleted(t, runner, s.Owner, late.Digest)
	waitHeld(t, runner, s.Owner, first.Result.Digest)
}

// A build the runner no longer knows, and one it never answers about, are not
// asked about for ever.
func TestUnsettledBuildsAreGivenUpInTheEnd(t *testing.T) {
	t.Run("the runner has forgotten the build", func(t *testing.T) {
		m, s, runner, _ := buildingFixture(t)
		_, _, cancelled := givenUp(t, m, s, runner, func(r *buildingRunner) { r.cancelSlow = true })
		waitAbandoned(t, m, 1)
		runner.with(func(r *buildingRunner) { delete(r.builds, cancelled.ID) })
		waitAbandoned(t, m, 0)
	})
	t.Run("a day has passed", func(t *testing.T) {
		var later atomic.Int64
		m, s, runner, _ := buildingFixture(t, func(o *Options) {
			o.Now = func() time.Time { return time.Now().Add(time.Duration(later.Load())) }
		})
		givenUp(t, m, s, runner, func(r *buildingRunner) { r.cancelSlow = true })
		waitAbandoned(t, m, 1)
		later.Store(int64(25 * time.Hour))
		waitAbandoned(t, m, 0)
	})
}

// A build whose creation the runner never confirmed may have been created all
// the same, and would hold one of the runner's places until it gives up
// waiting for a source. It is cancelled like any other build that is given up;
// one that the runner refused does not exist and is left alone.
func TestBuildWhoseCreationWasNotConfirmedIsCancelled(t *testing.T) {
	m, s, runner, _ := buildingFixture(t)
	ctx := context.Background()
	runner.with(func(r *buildingRunner) { r.createLost = true })
	run, err := m.Build(ctx, s, BuildOrder{OperationID: "lost", Spec: goSpec("a")})
	if err != nil {
		t.Fatal(err)
	}
	done := waitRun(t, m, s, run.ID, runOver)
	if done.State != RunFailed || done.Error.Code != "RUNNER_UNAVAILABLE" {
		t.Fatalf("the run: %+v %+v", done, done.Error)
	}
	if left := runner.build(t, run.ID).build; left.State != BuildCancelled {
		t.Fatalf("the build the runner made is left as %s", left.State)
	}
	waitAbandoned(t, m, 0)
	// A runner that cannot be told yet is told later.
	runner.with(func(r *buildingRunner) {
		r.cancelErr = &Error{Code: "RUNNER_UNAVAILABLE", Message: "no answer", Retryable: true}
	})
	if run, err = m.Build(ctx, s, BuildOrder{OperationID: "lost-too", Spec: goSpec("b")}); err != nil {
		t.Fatal(err)
	}
	waitRun(t, m, s, run.ID, runOver)
	waitAbandoned(t, m, 1)
	runner.with(func(r *buildingRunner) { r.cancelErr = nil })
	waitAbandoned(t, m, 0)
	if left := runner.build(t, run.ID).build; left.State != BuildCancelled {
		t.Fatalf("the build the runner made is left as %s", left.State)
	}
	// What was refused was never made.
	runner.bmu.Lock()
	told := len(runner.cancels)
	runner.createLost, runner.createErr = false, Fail("PROFILE_UNAVAILABLE", "its build image is gone")
	runner.bmu.Unlock()
	if run, err = m.Build(ctx, s, BuildOrder{OperationID: "refused", Spec: goSpec("c")}); err != nil {
		t.Fatal(err)
	}
	if done = waitRun(t, m, s, run.ID, runOver); done.Error.Code != "PROFILE_UNAVAILABLE" {
		t.Fatalf("the refused build: %+v %+v", done, done.Error)
	}
	waitAbandoned(t, m, 0)
	runner.bmu.Lock()
	defer runner.bmu.Unlock()
	if len(runner.cancels) != told {
		t.Fatalf("a build that was refused was cancelled: %d cancels, %d before", len(runner.cancels), told)
	}
}

// Closing the host does not wait for a runner that does not answer a cancel.
// The build is written down, and the next host asks again.
func TestClosingTheHostDoesNotWaitForACancel(t *testing.T) {
	m, s, runner, _ := buildingFixture(t)
	ctx := context.Background()
	service, first := deployed(t, m, s, "svc")
	writeProject(t, s, "svc", "v2")
	gate := make(chan struct{})
	runner.with(func(r *buildingRunner) { r.hold, r.cancelGate = true, gate })
	run, err := m.Deploy(ctx, s, DeployOrder{OperationID: "v2", ServiceID: service.ServiceID, Spec: goSpec("svc")})
	if err != nil {
		t.Fatal(err)
	}
	waitRun(t, m, s, run.ID, func(run BuildRun) bool { return run.State == RunBuilding })
	cancelled := make(chan struct{})
	go func() {
		defer close(cancelled)
		_, _ = m.CancelBuildRun(ctx, s, run.ID)
	}()
	deadline := time.Now().Add(3 * time.Second)
	for {
		runner.bmu.Lock()
		waiting := runner.cancelWaiting
		runner.bmu.Unlock()
		if waiting > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the runner was never told to cancel")
		}
		time.Sleep(2 * time.Millisecond)
	}
	options := m.options
	began := time.Now()
	if err = m.Close(); err != nil {
		t.Fatal(err)
	}
	if took := time.Since(began); took > 3*time.Second {
		t.Fatalf("closing the host took %s", took)
	}
	<-cancelled
	close(gate)
	runner.with(func(r *buildingRunner) { r.cancelGate, r.hold = nil, false })
	next, err := NewManager(options)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = next.Close() })
	if err = next.Preflight(ctx); err != nil {
		t.Fatal(err)
	}
	done := waitRun(t, next, s, run.ID, runOver)
	if done.State != RunCancelled {
		t.Fatalf("the cancelled run after the host was closed: %+v %+v", done, done.Error)
	}
	waitAbandoned(t, next, 0)
	waitHeld(t, runner, s.Owner, first.Result.Digest)
	if r, _ := next.current(service.ServiceID); r.Generation != 1 || r.Artifact.Digest != first.Result.Digest {
		t.Fatalf("the service after the cancelled build: %+v", r)
	}
}

// A host gives a build up when its runner cannot be asked for too long. If it
// is closed while it tells the runner so, the run has not ended: the next host
// follows the build again, and then the build is not one that was given up.
func TestBuildThatIsFollowedAgainIsNotGivenUp(t *testing.T) {
	m, s, runner, _ := buildingFixture(t, func(o *Options) { o.BuildPatience = 50 * time.Millisecond })
	ctx := context.Background()
	service, first := deployed(t, m, s, "svc")
	writeProject(t, s, "svc", "v2")
	gate := make(chan struct{})
	defer close(gate)
	runner.with(func(r *buildingRunner) { r.hold = true })
	run, err := m.Deploy(ctx, s, DeployOrder{OperationID: "v2", ServiceID: service.ServiceID, Spec: goSpec("svc")})
	if err != nil {
		t.Fatal(err)
	}
	waitRun(t, m, s, run.ID, func(run BuildRun) bool { return run.State == RunBuilding })
	runner.with(func(r *buildingRunner) {
		r.statusErr, r.cancelGate = &Error{Code: "RUNNER_UNAVAILABLE", Message: "no answer", Retryable: true}, gate
	})
	deadline := time.Now().Add(3 * time.Second)
	for {
		runner.bmu.Lock()
		waiting := runner.cancelWaiting
		runner.bmu.Unlock()
		if waiting > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the host never gave the build up")
		}
		time.Sleep(2 * time.Millisecond)
	}
	options := m.options
	if err = m.Close(); err != nil {
		t.Fatal(err)
	}
	if side, _ := readServices(t, m.Root()); side.Abandoned[run.ID].Owner != s.Owner {
		t.Fatalf("the build that was being given up is not written down: %+v", side.Abandoned)
	}
	runner.with(func(r *buildingRunner) { r.statusErr, r.cancelGate = nil, nil })
	next, err := NewManager(options)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = next.Close() })
	if err = next.Preflight(ctx); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond) // several rounds of asking about builds that were given up
	runner.bmu.Lock()
	state := runner.builds[run.ID].build.State
	runner.bmu.Unlock()
	if loaded, err := next.BuildRun(s, run.ID); err != nil || loaded.State != RunBuilding || state != BuildRunning {
		t.Fatalf("the build the next host follows: %s on the runner, run %+v %v", state, loaded, err)
	}
	waitAbandoned(t, next, 0)
	runner.with(func(r *buildingRunner) { r.hold = false })
	done := waitRun(t, next, s, run.ID, runOver)
	if done.State != RunSucceeded || done.Result.Digest == first.Result.Digest {
		t.Fatalf("the run that was taken up again: %+v %+v", done, done.Error)
	}
	if r := waitGeneration(t, next, service.ServiceID, 2); r.Artifact.Digest != done.Result.Digest {
		t.Fatalf("the service: %+v", r)
	}
}
