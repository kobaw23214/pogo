package webservice

import (
	"context"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"
)

// buildOf orders a build of the project in a slot and waits until the runner
// is at it.
func buildOf(t *testing.T, m *Manager, scope Scope, operation, slot string) BuildRun {
	t.Helper()
	run, err := m.Build(context.Background(), scope, BuildOrder{OperationID: operation, Spec: goSpec(slot)})
	if err != nil {
		t.Fatalf("build %s: %v", operation, err)
	}
	return waitRun(t, m, scope, run.ID, func(run BuildRun) bool { return run.State == RunBuilding })
}

func requireBuildQuota(t *testing.T, err error, current, limit int) {
	t.Helper()
	requireCode(t, err, "QUOTA_EXCEEDED")
	if e := asError(err); e.Details["scope"] != "builds" || e.Details["current"] != current || e.Details["limit"] != limit || !e.Retryable {
		t.Fatalf("build quota: %+v", e)
	}
}

// An account may have only so many builds under way at a time, four unless an
// administrator says otherwise: the runner holds a fixed number in all, and
// one account must not be able to take every place.
func TestAccountBuildsAreLimited(t *testing.T) {
	m, s, runner, _ := buildingFixture(t)
	ctx := context.Background()
	// Room for websites, so that it is the builds that are counted.
	policy := DefaultPolicy()
	policy.MaxPerSession, policy.MaxPerUser = 8, 8
	if _, err := m.UpdateSettings(ctx, policy); err != nil {
		t.Fatal(err)
	}
	service, first := deployed(t, m, s, "svc")
	plain := startReady(t, m, s, startRequest("plain", "plain"))
	runner.with(func(r *buildingRunner) { r.hold = true })
	runs := map[string]BuildRun{}
	for _, slot := range []string{"a", "b", "c", "d"} {
		runs[slot] = buildOf(t, m, s, "build-"+slot, slot)
	}

	// A fifth is refused, whichever way it is asked for, and leaves nothing.
	_, err := m.Build(ctx, s, BuildOrder{OperationID: "build-e", Spec: goSpec("e")})
	requireBuildQuota(t, err, 4, 4)
	_, err = m.Build(ctx, s, BuildOrder{OperationID: "test-e", Spec: goSpec("e"), Purpose: PurposeTest})
	requireBuildQuota(t, err, 4, 4)
	_, err = m.Deploy(ctx, s, DeployOrder{OperationID: "new", Spec: goSpec("fresh")})
	requireBuildQuota(t, err, 4, 4)
	_, err = m.Execute(ctx, s, builtStart("new-start", "fresh"))
	requireBuildQuota(t, err, 4, 4)
	writeProject(t, s, "svc", "v2")
	_, err = m.Deploy(ctx, s, DeployOrder{OperationID: "v2", ServiceID: service.ServiceID, Spec: goSpec("svc")})
	requireBuildQuota(t, err, 4, 4)
	_, err = m.Execute(ctx, s, Request{Action: "restart", OperationID: "again", ServiceID: service.ServiceID})
	requireBuildQuota(t, err, 4, 4)
	records, _, _ := listed(t, m, s)
	if len(records) != 2 {
		t.Fatalf("a refused order left a service behind: %d services", len(records))
	}
	if r, _ := m.current(service.ServiceID); r.State != "ready" || r.Generation != 1 || r.ControlID != service.ControlID {
		t.Fatalf("a refused order touched the running service: %+v", r)
	}
	if _, status, _ := operationOf(t, m, s, service.ServiceID); status != "completed" {
		t.Fatalf("a refused order left an operation behind: %s", status)
	}
	if all, _ := m.BuildRuns(s, ""); len(all) != 4 {
		t.Fatalf("a refused order left a run behind: %d runs", len(all))
	}

	// What builds nothing has no place to take: a service that runs its source
	// as it is, and a result that is kept already.
	if _, err = m.Execute(ctx, s, Request{Action: "restart", OperationID: "plain-again", ServiceID: plain.ServiceID}); err != nil {
		t.Fatalf("a restart that builds nothing was counted as a build: %v", err)
	}
	waitGeneration(t, m, plain.ServiceID, 2)
	source := Spec{ProjectRoot: "app", Profile: "python-web", StartArgv: []string{"python3", "app.py"}}
	unbuilt, err := m.Deploy(ctx, s, DeployOrder{OperationID: "plain-deploy", ServiceID: plain.ServiceID, Spec: source})
	if err != nil {
		t.Fatalf("a deploy that builds nothing was counted as a build: %v", err)
	}
	if done := waitRun(t, m, s, unbuilt.ID, runOver); done.State != RunSucceeded {
		t.Fatalf("the deploy that builds nothing: %+v %+v", done, done.Error)
	}
	back, err := m.ActivateResult(ctx, s, ActivateOrder{OperationID: "same-again", ServiceID: service.ServiceID, Artifact: *first.Result})
	if err != nil {
		t.Fatalf("starting a kept result was counted as a build: %v", err)
	}
	if done := waitRun(t, m, s, back.ID, runOver); done.State != RunSucceeded {
		t.Fatalf("starting a kept result: %+v %+v", done, done.Error)
	}
	service, _ = m.current(service.ServiceID)
	// Another account has its own count.
	other := Scope{Owner: "owner-b", Session: "session-b", Workspace: s.Workspace}
	buildOf(t, m, other, "build-a", "a")

	// An order that replaces one of the four takes its place.
	writeProject(t, s, "svc", "v3")
	again := buildOf(t, m, s, "build-a-again", "a")
	if replaced := waitRun(t, m, s, runs["a"].ID, runOver); replaced.State != RunCancelled {
		t.Fatalf("the build that was replaced: %+v", replaced)
	}
	_, err = m.Build(ctx, s, BuildOrder{OperationID: "build-e-2", Spec: goSpec("e")})
	requireBuildQuota(t, err, 4, 4)

	// Cancelling one makes room at once.
	if _, err = m.CancelBuildRun(ctx, s, again.ID); err != nil {
		t.Fatal(err)
	}
	buildOf(t, m, s, "build-e-3", "e")

	// The administrator's number is what counts from the moment it is saved.
	policy.MaxBuildsPerUser = 5
	update, err := m.UpdateSettings(ctx, policy)
	if err != nil || !slices.Contains(update.Effects.Immediate, "max_builds_per_user") || len(update.Restarted) != 0 {
		t.Fatalf("raising the limit: %+v %v", update, err)
	}
	if limits := m.Settings().Limits; limits.MaxBuildsPerUser != 5 {
		t.Fatalf("limits: %+v", limits)
	}
	buildOf(t, m, s, "build-f", "f")
	_, err = m.Build(ctx, s, BuildOrder{OperationID: "build-g", Spec: goSpec("g")})
	requireBuildQuota(t, err, 5, 5)
	policy.MaxBuildsPerUser = 1
	if _, err = m.UpdateSettings(ctx, policy); err != nil {
		t.Fatal(err)
	}
	// Lowering it stops nothing that is under way.
	time.Sleep(30 * time.Millisecond)
	for _, slot := range []string{"b", "c", "d"} {
		if run, _ := m.BuildRun(s, runs[slot].ID); run.Over() {
			t.Fatalf("a lower limit ended build %s: %+v", slot, run)
		}
	}
	// An order that was accepted is answered as before, whatever the count.
	if repeated, err := m.Build(ctx, s, BuildOrder{OperationID: "build-b", Spec: goSpec("b")}); err != nil || repeated.ID != runs["b"].ID {
		t.Fatalf("repeating an accepted order: %+v %v", repeated, err)
	}
}

// A run whose build is done and whose result is being put into use needs the
// runner for nothing more, so it takes no place among the account's builds.
func TestRunThatIsOnlyStartingIsNoBuild(t *testing.T) {
	gate, entered := make(chan struct{}), make(chan struct{}, 4)
	m, s, runner, _ := buildingFixture(t, func(o *Options) { o.StartTimeout = 5 * time.Second })
	ctx := context.Background()
	policy := DefaultPolicy()
	policy.MaxBuildsPerUser = 1
	if _, err := m.UpdateSettings(ctx, policy); err != nil {
		t.Fatal(err)
	}
	runner.with(func(r *buildingRunner) {
		r.beforeStart = func(Launch) { entered <- struct{}{}; <-gate }
	})
	t.Cleanup(func() { close(gate) })
	starting, err := m.Deploy(ctx, s, DeployOrder{OperationID: "first", Spec: goSpec("svc")})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("the first version was never started")
	}
	if run, _ := m.BuildRun(s, starting.ID); run.State != RunActivating {
		t.Fatalf("the run while its result is started: %+v", run)
	}
	runner.with(func(r *buildingRunner) { r.hold = true })
	buildOf(t, m, s, "build-a", "a")
	_, err = m.Build(ctx, s, BuildOrder{OperationID: "build-b", Spec: goSpec("b")})
	requireBuildQuota(t, err, 1, 1)
}

// A build that was cancelled, or whose service a later request took over, is
// on its way out. It has no place among the account's builds even while the
// runner is still being told to stop it.
func TestBuildOnItsWayOutHasNoPlace(t *testing.T) {
	m, s, runner, _ := buildingFixture(t)
	ctx := context.Background()
	policy := DefaultPolicy()
	policy.MaxPerSession, policy.MaxPerUser, policy.MaxBuildsPerUser = 8, 8, 1
	if _, err := m.UpdateSettings(ctx, policy); err != nil {
		t.Fatal(err)
	}
	service, _ := deployed(t, m, s, "svc")
	// From here on the runner does not answer a cancel until the gate opens.
	gate := make(chan struct{})
	runner.with(func(r *buildingRunner) { r.hold, r.cancelGate = true, gate })
	var waiting sync.WaitGroup
	t.Cleanup(waiting.Wait)
	t.Cleanup(func() { close(gate) })
	cancelling := func(id string) {
		t.Helper()
		waiting.Add(1)
		go func() {
			defer waiting.Done()
			_, _ = m.CancelBuildRun(ctx, s, id)
		}()
		deadline := time.Now().Add(3 * time.Second)
		for {
			m.mu.Lock()
			asked := m.runs[id].Cancelled
			m.mu.Unlock()
			if asked {
				return
			}
			if time.Now().After(deadline) {
				t.Fatal("the cancel never reached the run")
			}
			time.Sleep(2 * time.Millisecond)
		}
	}
	stillThere := func(id string) {
		t.Helper()
		if run, _ := m.BuildRun(s, id); run.Over() {
			t.Fatalf("the test's runner let build %s end: %+v", id, run)
		}
	}

	// Cancelled by its owner: the next order is not kept waiting for the runner.
	first := buildOf(t, m, s, "build-a", "a")
	_, err := m.Build(ctx, s, BuildOrder{OperationID: "build-b-early", Spec: goSpec("b")})
	requireBuildQuota(t, err, 1, 1)
	cancelling(first.ID)
	stillThere(first.ID)
	second := buildOf(t, m, s, "build-b", "b")

	// Replaced: the service is stopped while its next version is being built.
	cancelling(second.ID)
	writeProject(t, s, "svc", "v2")
	pending, err := m.Deploy(ctx, s, DeployOrder{OperationID: "v2", ServiceID: service.ServiceID, Spec: goSpec("svc")})
	if err != nil {
		t.Fatal(err)
	}
	waitRun(t, m, s, pending.ID, func(run BuildRun) bool { return run.State == RunBuilding })
	_, err = m.Build(ctx, s, BuildOrder{OperationID: "build-c-early", Spec: goSpec("c")})
	requireBuildQuota(t, err, 1, 1)
	if _, err = m.Execute(ctx, s, Request{Action: "stop", OperationID: "stop", ServiceID: service.ServiceID}); err != nil {
		t.Fatal(err)
	}
	stillThere(pending.ID)
	buildOf(t, m, s, "build-c", "c")
	stillThere(first.ID)
	stillThere(second.ID)
}

// What one build may use is the administrator's to set: CPU, memory, time and
// disk. What is not set is what the runner reports as its own. The runner's
// own numbers are what it uses when it is asked for nothing; they are no
// ceiling, so a number set here above them is what the build gets.
func TestBuildLimitsAreTheAdministrators(t *testing.T) {
	m, s, runner, _ := buildingFixture(t)
	ctx := context.Background()
	policy := DefaultPolicy()
	builds := 0
	// limits orders a build and returns what the runner was asked to hold it to.
	limits := func() BuildLimits {
		t.Helper()
		builds++
		slot := "b" + strconv.Itoa(builds)
		run, err := m.Build(ctx, s, BuildOrder{OperationID: slot, Spec: goSpec(slot)})
		if err != nil {
			t.Fatal(err)
		}
		if done := waitRun(t, m, s, run.ID, runOver); done.State != RunSucceeded {
			t.Fatalf("build: %+v %+v", done, done.Error)
		}
		return runner.build(t, run.ID).request.Limits
	}
	reports := func(own *BuildLimits) {
		t.Helper()
		runner.set(func(r *capabilityRunner) { r.caps.BuildLimits = own })
		if err := m.Preflight(ctx); err != nil {
			t.Fatal(err)
		}
	}
	effective := func() BuildLimits {
		t.Helper()
		state := m.Settings()
		if state.BuildLimits == nil {
			t.Fatal("the settings of a platform that builds do not say what a build may use")
		}
		return *state.BuildLimits
	}
	own := BuildLimits{CPUs: 2, MemoryMiB: 2048, Seconds: 600, DiskMiB: 4096}
	if got := limits(); got != own || effective() != own {
		t.Fatalf("with nothing set: asked %+v, shown %+v", got, effective())
	}
	own = BuildLimits{CPUs: 4, MemoryMiB: 8192, Seconds: 1200, DiskMiB: 8192}
	reports(&own)
	if got := limits(); got != own || effective() != own {
		t.Fatalf("with nothing set and a runner configured otherwise: asked %+v, shown %+v", got, effective())
	}

	policy.BuildCPUs, policy.BuildSeconds = 1, 300
	update, err := m.UpdateSettings(ctx, policy)
	if err != nil || !slices.Contains(update.Effects.Immediate, "build_cpus") || !slices.Contains(update.Effects.Immediate, "build_seconds") || slices.Contains(update.Effects.Immediate, "build_disk_mib") || len(update.Effects.RestartRequired) != 0 {
		t.Fatalf("saving two build limits: %+v %v", update, err)
	}
	want := BuildLimits{CPUs: 1, MemoryMiB: 8192, Seconds: 300, DiskMiB: 8192}
	if got := limits(); got != want || effective() != want {
		t.Fatalf("with two set: asked %+v, shown %+v", got, effective())
	}

	policy.BuildCPUs, policy.BuildMemoryMiB, policy.BuildSeconds, policy.BuildDiskMiB = 8, 16384, 3600, 20480
	if _, err = m.UpdateSettings(ctx, policy); err != nil {
		t.Fatal(err)
	}
	want = BuildLimits{CPUs: 8, MemoryMiB: 16384, Seconds: 3600, DiskMiB: 20480}
	if got := limits(); got != want || effective() != want {
		t.Fatalf("with all four set above the runner's own: asked %+v, shown %+v", got, effective())
	}

	// A runner that reports no limits of its own, and one whose report is not
	// what any runner accepts: a build is still asked for with usable numbers.
	if _, err = m.UpdateSettings(ctx, DefaultPolicy()); err != nil {
		t.Fatal(err)
	}
	reports(nil)
	want = BuildLimits{CPUs: 2, MemoryMiB: 2048, Seconds: 600, DiskMiB: 4096}
	if got := limits(); got != want || effective() != want {
		t.Fatalf("with a runner that reports none: asked %+v, shown %+v", got, effective())
	}
	reports(&BuildLimits{CPUs: 128, MemoryMiB: 32, Seconds: 0, DiskMiB: 2 << 20})
	want = BuildLimits{CPUs: 64, MemoryMiB: 64, Seconds: 600, DiskMiB: 1 << 20}
	if got := limits(); got != want || effective() != want {
		t.Fatalf("with a runner whose report is out of range: asked %+v, shown %+v", got, effective())
	}

	// A platform that does not build shows no build limits.
	plain, _, _, _ := managerFixture(t)
	if state := plain.Settings(); state.BuildLimits != nil {
		t.Fatalf("a platform that does not build shows build limits: %+v", state.BuildLimits)
	}
}
