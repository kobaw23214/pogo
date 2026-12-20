package webservice

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
)

// nextVersion changes the project's source and deploys it.
func nextVersion(t *testing.T, m *Manager, scope Scope, id, version string) BuildRun {
	t.Helper()
	writeProject(t, scope, "svc", version)
	run, err := m.Deploy(context.Background(), scope, DeployOrder{OperationID: "deploy-" + version, ServiceID: id, Spec: goSpec("svc")})
	if err != nil {
		t.Fatal(err)
	}
	done := waitRun(t, m, scope, run.ID, runOver)
	if done.State != RunSucceeded {
		text, _ := json.MarshalIndent(done, "", "  ")
		t.Fatalf("version %s did not start: %s", version, text)
	}
	return done
}

func waitHeld(t *testing.T, runner *buildingRunner, owner string, want ...string) {
	t.Helper()
	sort.Strings(want)
	deadline := time.Now().Add(3 * time.Second)
	var held []string
	for time.Now().Before(deadline) {
		held = runner.holds(owner)
		sort.Strings(held)
		if reflect.DeepEqual(held, want) || len(held) == 0 && len(want) == 0 {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("results on the runner:\n got %v\nwant %v", held, want)
}

// waitTold waits for what a listener is told. A change can be read a moment
// before its listeners have been called, so a test that has seen the change has
// not yet seen what was said about it.
func waitTold(t *testing.T, what string, told func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !told() {
		if time.Now().After(deadline) {
			t.Fatalf("never told: %s", what)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// The rule for build results: the one that runs and the one before it are
// kept, what a caller holds is kept, and everything else is deleted from the
// runner, but never while its owner has a build under way.
func TestBuildResultsAreKeptByRule(t *testing.T) {
	m, s, runner, _ := buildingFixture(t)
	ctx := context.Background()
	service, first := deployed(t, m, s, "svc")
	second := nextVersion(t, m, s, service.ServiceID, "v2")
	waitHeld(t, runner, s.Owner, first.Result.Digest, second.Result.Digest)
	// The version store still offers version 1, so it holds its result.
	kept, err := m.HoldResults(ctx, s, service.ServiceID, []string{first.Result.Digest, strings.Repeat("0", 64)})
	if err != nil || !reflect.DeepEqual(kept, []string{first.Result.Digest}) {
		t.Fatalf("held: %v %v", kept, err)
	}
	third := nextVersion(t, m, s, service.ServiceID, "v3")
	fourth := nextVersion(t, m, s, service.ServiceID, "v4")
	// Version 2 is neither running, nor the one before, nor held.
	waitHeld(t, runner, s.Owner, first.Result.Digest, third.Result.Digest, fourth.Result.Digest)
	runner.bmu.Lock()
	deleted := append([]string(nil), runner.deleted...)
	runner.bmu.Unlock()
	if !reflect.DeepEqual(deleted, []string{s.Owner + " " + second.Result.Digest}) {
		t.Fatalf("deleted: %v", deleted)
	}
	results, _ := m.Results(s, service.ServiceID)
	if results.Current.Digest != fourth.Result.Digest || len(results.Releases) != 2 || results.Releases[1].Artifact.Digest != third.Result.Digest || !reflect.DeepEqual(results.Held, []string{first.Result.Digest}) {
		t.Fatalf("results: %+v", results)
	}
	// Nothing is deleted while the owner has a build under way: the runner
	// might be about to answer it with one of those results.
	runner.with(func(r *buildingRunner) { r.hold = true })
	writeProject(t, s, "svc", "v5")
	fifth, err := m.Deploy(ctx, s, DeployOrder{OperationID: "deploy-v5", ServiceID: service.ServiceID, Spec: goSpec("svc")})
	if err != nil {
		t.Fatal(err)
	}
	waitRun(t, m, s, fifth.ID, func(run BuildRun) bool { return run.State == RunBuilding })
	if _, err = m.HoldResults(ctx, s, service.ServiceID, nil); err != nil {
		t.Fatal(err)
	}
	time.Sleep(80 * time.Millisecond) // many collection rounds
	if held := runner.holds(s.Owner); len(held) != 3 {
		t.Fatalf("a result was deleted during a build: %v", held)
	}
	// A deletion the runner does not confirm is tried again.
	runner.with(func(r *buildingRunner) { r.hold, r.deleteErr = false, errors.New("runner busy") })
	done := waitRun(t, m, s, fifth.ID, runOver)
	time.Sleep(60 * time.Millisecond)
	if held := runner.holds(s.Owner); len(held) != 4 {
		t.Fatalf("results while deletion fails: %v", held)
	}
	runner.with(func(r *buildingRunner) { r.deleteErr = nil })
	waitHeld(t, runner, s.Owner, fourth.Result.Digest, done.Result.Digest)
	// A service's results go with the service.
	if err = m.DeleteService(ctx, s, service.ServiceID); err != nil {
		t.Fatal(err)
	}
	waitHeld(t, runner, s.Owner)
	if runs, err := m.BuildRuns(s, ""); err != nil || len(runs) != 0 {
		t.Fatalf("runs after the service was deleted: %v %v", runs, err)
	}
	if entries, _ := os.ReadDir(filepath.Join(m.Root(), hostBuildsDir)); len(entries) != 0 {
		t.Fatalf("run files of a deleted service: %v", entries)
	}
	waitClaims(t, m, 0)
}

// Going back to an earlier version starts its kept result without building.
func TestActivateResultStartsAKeptResult(t *testing.T) {
	m, s, runner, gateway := buildingFixture(t)
	ctx := context.Background()
	service, first := deployed(t, m, s, "svc")
	second := nextVersion(t, m, s, service.ServiceID, "v2")
	created := func() int {
		runner.bmu.Lock()
		defer runner.bmu.Unlock()
		return len(runner.created)
	}
	builds := created()
	// The result before the running one: its specification is known.
	back, err := m.ActivateResult(ctx, s, ActivateOrder{OperationID: "back", ServiceID: service.ServiceID, Artifact: *first.Result})
	if err != nil {
		t.Fatal(err)
	}
	if got := stepKinds(back); got != "start:pending" || back.Generation != 3 || back.Result.Digest != first.Result.Digest {
		t.Fatalf("receipt: %s %+v", got, back)
	}
	done := waitRun(t, m, s, back.ID, runOver)
	current, _ := m.current(service.ServiceID)
	if done.State != RunSucceeded || current.Generation != 3 || current.State != "ready" || current.Artifact.Digest != first.Result.Digest || created() != builds {
		t.Fatalf("after going back: %+v %+v, %d builds", done, current, created()-builds)
	}
	results, _ := m.Results(s, service.ServiceID)
	if results.Releases[0].Artifact.Digest != first.Result.Digest || results.Releases[1].Artifact.Digest != second.Result.Digest {
		t.Fatalf("releases: %+v", results.Releases)
	}
	// Forward again with a specification of the caller's own.
	spec := goSpec("svc")
	spec.Env = []EnvVar{{Name: "APP_MODE", Value: "forward"}}
	forward, err := m.ActivateResult(ctx, s, ActivateOrder{OperationID: "forward", ServiceID: service.ServiceID, Artifact: *second.Result, Spec: &spec})
	if err != nil {
		t.Fatal(err)
	}
	if done = waitRun(t, m, s, forward.ID, runOver); done.State != RunSucceeded {
		t.Fatalf("forward: %+v %+v", done, done.Error)
	}
	if current, _ = m.current(service.ServiceID); current.Artifact.Digest != second.Result.Digest || len(current.Spec.Env) != 1 || current.Generation != 4 {
		t.Fatalf("after going forward: %+v", current)
	}
	// A kept result that does not answer: back to what was running.
	gateway.sick(first.Result.Digest, true)
	broken, err := m.ActivateResult(ctx, s, ActivateOrder{OperationID: "broken", ServiceID: service.ServiceID, Artifact: *first.Result})
	if err != nil {
		t.Fatal(err)
	}
	done = waitRun(t, m, s, broken.ID, runOver)
	if done.State != RunFailed || done.Rollback == nil || done.Rollback.State != "restored" || done.Rollback.Artifact.Digest != second.Result.Digest {
		t.Fatalf("run: %+v %+v", done, done.Rollback)
	}
	if current, _ = m.current(service.ServiceID); current.State != "ready" || current.Artifact.Digest != second.Result.Digest || len(current.Spec.Env) != 1 {
		t.Fatalf("after the rollback: %+v", current)
	}
	// What the host does not keep cannot be activated.
	gone := ArtifactRef{BuildID: "bld_" + strings.Repeat("0", 32), Digest: strings.Repeat("9", 64), Entry: "app"}
	_, err = m.ActivateResult(ctx, s, ActivateOrder{OperationID: "gone", ServiceID: service.ServiceID, Artifact: gone, Spec: &spec})
	requireCode(t, err, CodeArtifactInvalid)
	other := unitScope(s, "wu_other")
	_, err = m.ActivateResult(ctx, other, ActivateOrder{OperationID: "theirs", ServiceID: service.ServiceID, Artifact: *second.Result})
	requireCode(t, err, "NOT_FOUND")
	_, err = m.ActivateResult(ctx, s, ActivateOrder{OperationID: "nothing", ServiceID: service.ServiceID})
	requireCode(t, err, "INVALID_ARGUMENT")
	// The same order again is the same run.
	again, err := m.ActivateResult(ctx, s, ActivateOrder{OperationID: "back", ServiceID: service.ServiceID, Artifact: *first.Result})
	if err != nil || again.ID != back.ID {
		t.Fatalf("a repeated order: %+v %v", again, err)
	}
	_, err = m.ActivateResult(ctx, s, ActivateOrder{OperationID: "back", ServiceID: service.ServiceID, Artifact: *second.Result})
	requireCode(t, err, "IDEMPOTENCY_CONFLICT")
}

// A build outlives the host process: the next manager follows it by its ID and
// then puts its result into use.
func TestBuildRunIsTakenUpAgainAfterAHostRestart(t *testing.T) {
	m, s, runner, _ := buildingFixture(t)
	ctx := context.Background()
	service, first := deployed(t, m, s, "svc")
	writeProject(t, s, "svc", "v2")
	runner.with(func(r *buildingRunner) { r.hold = true })
	run, err := m.Deploy(ctx, s, DeployOrder{OperationID: "v2", ServiceID: service.ServiceID, Spec: goSpec("svc")})
	if err != nil {
		t.Fatal(err)
	}
	waitRun(t, m, s, run.ID, func(run BuildRun) bool { return run.State == RunBuilding })
	// A new service that is still waiting for its first build, too.
	fresh, err := m.Deploy(ctx, s, DeployOrder{OperationID: "new", Spec: goSpec("second")})
	if err != nil {
		t.Fatal(err)
	}
	waitRun(t, m, s, fresh.ID, func(run BuildRun) bool { return run.State == RunBuilding })
	options := m.options
	if err = m.Close(); err != nil {
		t.Fatal(err)
	}
	runner.bmu.Lock()
	cancelled := len(runner.cancels)
	runner.bmu.Unlock()
	if cancelled != 0 {
		t.Fatal("closing the host cancelled its builds on the runner")
	}
	next, err := NewManager(options)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = next.Close() })
	if err = next.Preflight(ctx); err != nil {
		t.Fatal(err)
	}
	loaded, err := next.BuildRun(s, run.ID)
	if err != nil || loaded.State != RunBuilding || loaded.OperationID != "v2" {
		t.Fatalf("the run after a restart: %+v %v", loaded, err)
	}
	time.Sleep(60 * time.Millisecond)
	if r, _ := next.current(fresh.ServiceID); !active(r.State) || r.LastError != nil {
		t.Fatalf("a service waiting for its first build was given up at the restart: %+v", r)
	}
	runner.with(func(r *buildingRunner) { r.hold = false })
	done := waitRun(t, next, s, run.ID, runOver)
	if done.State != RunSucceeded || done.Generation != 2 {
		t.Fatalf("the resumed run: %+v %+v", done, done.Error)
	}
	current := waitGeneration(t, next, service.ServiceID, 2)
	if current.Artifact.Digest != done.Result.Digest || current.Artifact.Digest == first.Result.Digest {
		t.Fatalf("the service after the resumed run: %+v", current)
	}
	if asked := runner.build(t, run.ID); asked.uploads != 1 {
		t.Fatalf("the source was sent %d times", asked.uploads)
	}
	started := waitRun(t, next, s, fresh.ID, runOver)
	if started.State != RunSucceeded {
		t.Fatalf("the new service's run: %+v %+v", started, started.Error)
	}
	if r := waitManager(t, next, s, fresh.ServiceID, "ready"); r.Generation != 1 {
		t.Fatalf("the new service: %+v", r)
	}
	_, status, _ := operationOf(t, next, s, service.ServiceID)
	if status != "completed" {
		t.Fatalf("operation after the resumed run: %s", status)
	}
}

// A restart of the host in the middle of a swap: the next manager finishes it.
func TestSwapIsFinishedAfterAHostRestart(t *testing.T) {
	m, s, runner, gateway := buildingFixture(t, func(o *Options) { o.StartTimeout = 300 * time.Millisecond })
	ctx := context.Background()
	service, first := deployed(t, m, s, "svc")
	writeProject(t, s, "svc", "v2")
	second := goSpec("svc")
	second.StartArgv = append(second.StartArgv, "--slow")
	gateway.sick("--slow", true)
	run, err := m.Deploy(ctx, s, DeployOrder{OperationID: "v2", ServiceID: service.ServiceID, Spec: second})
	if err != nil {
		t.Fatal(err)
	}
	// Stop the host while generation 2 is running but has not answered yet.
	waitCurrent(t, m, service.ServiceID, func(r Record) bool { return r.Generation == 2 && r.State == "starting" && r.Phase == "http" })
	options := m.options
	if err = m.Close(); err != nil {
		t.Fatal(err)
	}
	t.Run("it answers now", func(t *testing.T) {
		gateway.sick("--slow", false)
		next, err := NewManager(options)
		if err != nil {
			t.Fatal(err)
		}
		defer next.Close()
		if err = next.Preflight(ctx); err != nil {
			t.Fatal(err)
		}
		done := waitRun(t, next, s, run.ID, runOver)
		if done.State != RunSucceeded {
			t.Fatalf("run: %+v %+v", done, done.Error)
		}
		current, _ := next.current(service.ServiceID)
		_, status, _ := operationOf(t, next, s, service.ServiceID)
		if current.State != "ready" || current.Generation != 2 || status != "completed" {
			t.Fatalf("service: %+v %s", current, status)
		}
		if results, _ := next.Results(s, service.ServiceID); len(results.Releases) != 2 || results.Releases[0].Generation != 2 {
			t.Fatalf("releases: %+v", results.Releases)
		}
	})
	_ = first
	_ = runner
}

// What the host keeps about results is in services.json, where a host from
// before the contract neither reads nor rewrites it; registry.json stays in
// the format that host writes, and a deployment that builds nothing has no
// builds directory.
func TestBuildStateStaysOutOfTheRegistry(t *testing.T) {
	legacy, ls, _, _ := managerFixture(t)
	startReady(t, legacy, ls, startRequest("site", "site"))
	if _, err := os.Stat(filepath.Join(legacy.Root(), hostBuildsDir)); !os.IsNotExist(err) {
		t.Fatalf("a deployment without builds has a builds directory: %v", err)
	}
	if _, kept := readServices(t, legacy.Root()); kept {
		t.Fatal("a deployment without the contract has a services.json")
	}

	m, s, runner, _ := buildingFixture(t)
	ctx := context.Background()
	site := startReady(t, m, s, startRequest("site", "site"))
	service, first := deployed(t, m, s, "svc")
	second := nextVersion(t, m, s, service.ServiceID, "v2")
	if _, err := m.HoldResults(ctx, s, service.ServiceID, []string{first.Result.Digest}); err != nil {
		t.Fatal(err)
	}
	registry, err := os.ReadFile(filepath.Join(m.Root(), hostRegistryFile))
	if err != nil {
		t.Fatal(err)
	}
	for _, word := range []string{`"releases"`, `"held"`, `"artifacts"`, `"build"`, first.Result.Digest, service.ServiceID + `":{`} {
		if strings.Contains(string(registry), word) {
			t.Fatalf("registry.json holds %s", word)
		}
	}
	side, kept := readServices(t, m.Root())
	if !kept || len(side.Releases[service.ServiceID]) != 2 || !reflect.DeepEqual(side.Held[service.ServiceID], []string{first.Result.Digest}) || len(side.Artifacts[s.Owner]) != 2 {
		t.Fatalf("services.json: %+v", side)
	}
	if side.Records[service.ServiceID].Artifact == nil || len(side.Records[service.ServiceID].Spec.Build) != 2 {
		t.Fatalf("the built service's record: %+v", side.Records[service.ServiceID])
	}
	options := m.options
	if err = m.Close(); err != nil {
		t.Fatal(err)
	}
	// An older host runs for a while: it rewrites the registry from what it
	// knows, restarts nothing it cannot see, and leaves the other files alone.
	r79Rewrite(t, m.Root(), func(d *r79Disk) {
		// On a platform with the loopback layout even a plain website's record
		// carries a contract field, so the older host sees neither.
		for _, id := range []string{service.ServiceID, site.ServiceID} {
			if _, sees := d.Records[id]; sees {
				t.Fatalf("the older host was shown contract service %s", id)
			}
		}
	})
	next, err := NewManager(options)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = next.Close() })
	if err = next.Preflight(ctx); err != nil {
		t.Fatal(err)
	}
	results, err := next.Results(s, service.ServiceID)
	if err != nil || results.Current.Digest != second.Result.Digest || len(results.Releases) != 2 || !reflect.DeepEqual(results.Held, []string{first.Result.Digest}) {
		t.Fatalf("results after the older host: %+v %v", results, err)
	}
	if runs, err := next.BuildRuns(s, service.ServiceID); err != nil || len(runs) != 2 || runs[0].ID != second.ID {
		t.Fatalf("runs after the older host: %v %v", len(runs), err)
	}
	// And the service can still go back.
	back, err := next.ActivateResult(ctx, s, ActivateOrder{OperationID: "back", ServiceID: service.ServiceID, Artifact: *first.Result})
	if err != nil {
		t.Fatal(err)
	}
	if done := waitRun(t, next, s, back.ID, runOver); done.State != RunSucceeded {
		t.Fatalf("going back after the older host: %+v %+v", done, done.Error)
	}
	// A service the older host deleted takes its claim on results with it.
	if err = next.Close(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(next.Root(), hostServicesFile))
	if err != nil {
		t.Fatal(err)
	}
	var raw sideState
	if err = json.Unmarshal(data, &raw); err != nil {
		t.Fatal(err)
	}
	delete(raw.Records, service.ServiceID)
	delete(raw.History, service.ServiceID)
	if data, err = json.Marshal(raw); err == nil {
		err = os.WriteFile(filepath.Join(next.Root(), hostServicesFile), data, 0600)
	}
	if err != nil {
		t.Fatal(err)
	}
	last, err := NewManager(options)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = last.Close() })
	if err = last.Preflight(ctx); err != nil {
		t.Fatal(err)
	}
	waitHeld(t, runner, s.Owner)
	waitClaims(t, last, 0)
}

// waitClaims waits until services.json records so many releases, holds and
// results in all. The runner confirms a deletion a moment before the host has
// written it down.
func waitClaims(t *testing.T, m *Manager, want int) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	var side sideState
	for time.Now().Before(deadline) {
		side, _ = readServices(t, m.Root())
		results := 0
		for _, digests := range side.Artifacts {
			results += len(digests)
		}
		if len(side.Releases)+len(side.Held)+results == want {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("what services.json still claims: releases %v, held %v, results %v", side.Releases, side.Held, side.Artifacts)
}

// Listeners hear of every step of a run, with the scope to route it by.
func TestBuildRunChangesAreAnnounced(t *testing.T) {
	m, s, _, _ := buildingFixture(t)
	var mu sync.Mutex
	states := []string{}
	var last BuildRunEvent
	cancel := m.SubscribeBuildRuns(func(event BuildRunEvent) {
		mu.Lock()
		defer mu.Unlock()
		if len(states) == 0 || states[len(states)-1] != event.Run.State {
			states = append(states, event.Run.State)
		}
		last = event
	})
	_, run := deployed(t, m, s, "svc")
	waitTold(t, "the end of the build", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return last.Run.Over()
	})
	mu.Lock()
	seen, final := strings.Join(states, " "), last
	mu.Unlock()
	if seen != "preparing building activating succeeded" && seen != "preparing queued building activating succeeded" {
		t.Fatalf("states announced: %s", seen)
	}
	if final.Owner != s.Owner || final.Session != s.Session || final.Unit != "" || final.Run.ID != run.ID || !final.Run.Over() {
		t.Fatalf("last event: %+v", final)
	}
	data, _ := json.Marshal(final.Run)
	for _, private := range []string{s.Workspace, s.Owner, s.Session, `"key"`, `"workspace"`} {
		if strings.Contains(string(data), private) {
			t.Fatalf("a run as it leaves the host names %s: %s", private, data)
		}
	}
	cancel()
	mu.Lock()
	before := len(states)
	mu.Unlock()
	nextVersion(t, m, s, run.ServiceID, "v2")
	mu.Lock()
	defer mu.Unlock()
	if len(states) != before || last.Run.ID != run.ID {
		t.Fatal("a removed listener was still told")
	}
}

// A host that stops while a build's source is on its way does not cancel the
// build; the next host cannot know what the runner made of half a stream, so
// it gives that build up and has the source built under a new name.
func TestSourceInterruptedByAHostRestartIsSentAgain(t *testing.T) {
	m, s, runner, _ := buildingFixture(t)
	ctx := context.Background()
	reached, release := make(chan struct{}), make(chan struct{})
	runner.with(func(r *buildingRunner) {
		r.beforeUpload = func() { close(reached); <-release }
	})
	run, err := m.Deploy(ctx, s, DeployOrder{OperationID: "new", Spec: goSpec("svc")})
	if err != nil {
		t.Fatal(err)
	}
	<-reached
	options := m.options
	closed := make(chan error, 1)
	go func() { closed <- m.Close() }()
	time.Sleep(20 * time.Millisecond) // the host is closing while the runner still reads
	close(release)
	if err = <-closed; err != nil {
		t.Fatal(err)
	}
	runner.bmu.Lock()
	cancelled, created := len(runner.cancels), len(runner.created)
	runner.bmu.Unlock()
	if cancelled != 0 || created != 1 {
		t.Fatalf("at the stop: %d builds, %d cancelled", created, cancelled)
	}
	next, err := NewManager(options)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = next.Close() })
	if err = next.Preflight(ctx); err != nil {
		t.Fatal(err)
	}
	done := waitRun(t, next, s, run.ID, runOver)
	if done.State != RunSucceeded || done.Result == nil || done.Result.BuildID == run.ID {
		t.Fatalf("the resumed run: %+v %+v", done, done.Error)
	}
	runner.bmu.Lock()
	cancels, builds := append([]string(nil), runner.cancels...), len(runner.created)
	second := runner.builds[done.Result.BuildID]
	runner.bmu.Unlock()
	if !reflect.DeepEqual(cancels, []string{run.ID}) || builds != 2 || second == nil || second.uploads != 1 {
		t.Fatalf("after the restart: %d builds, cancelled %v, second %+v", builds, cancels, second)
	}
	if r := waitManager(t, next, s, run.ServiceID, "ready"); r.Generation != 1 {
		t.Fatalf("service: %+v", r)
	}
	// Its output is read from the build that ran.
	if _, err = next.BuildRunLogs(ctx, s, run.ID, 1, "", 0); err != nil {
		t.Fatalf("output of the resumed run: %v", err)
	}
}

// The host stops right after it made the new generation and before anything of
// it runs. The next host starts that generation; it does not make another, and
// it does not take the run for one that a later request replaced.
func TestSwapThatHadNotStartedIsCarriedOnAfterAHostRestart(t *testing.T) {
	m, s, runner, _ := buildingFixture(t)
	ctx := context.Background()
	service, first := deployed(t, m, s, "svc")
	writeProject(t, s, "svc", "v2")
	reached, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	runner.with(func(r *buildingRunner) {
		r.beforeStart = func(l Launch) {
			if l.Record.Generation == 2 {
				once.Do(func() { close(reached); <-release })
			}
		}
	})
	run, err := m.Deploy(ctx, s, DeployOrder{OperationID: "v2", ServiceID: service.ServiceID, Spec: goSpec("svc")})
	if err != nil {
		t.Fatal(err)
	}
	<-reached
	options := m.options
	closed := make(chan error, 1)
	go func() { closed <- m.Close() }()
	time.Sleep(20 * time.Millisecond)
	close(release)
	if err = <-closed; err != nil {
		t.Fatal(err)
	}
	if starts := runner.launchedFrom(service.ServiceID); len(starts) != 1 {
		t.Fatalf("starts before the restart: %v", starts)
	}
	next, err := NewManager(options)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = next.Close() })
	if err = next.Preflight(ctx); err != nil {
		t.Fatal(err)
	}
	done := waitRun(t, next, s, run.ID, runOver)
	if done.State != RunSucceeded || done.Generation != 2 {
		t.Fatalf("the resumed run: %+v %+v", done, done.Error)
	}
	current, _ := next.current(service.ServiceID)
	_, status, _ := operationOf(t, next, s, service.ServiceID)
	if current.State != "ready" || current.Generation != 2 || current.Artifact.Digest != done.Result.Digest || status != "completed" {
		t.Fatalf("service: %+v %s", current, status)
	}
	if starts := runner.launchedFrom(service.ServiceID); !reflect.DeepEqual(starts, []string{first.Result.Digest, done.Result.Digest}) {
		t.Fatalf("starts: %v", starts)
	}
	next.mu.Lock()
	history := len(next.disk.History[service.ServiceID])
	next.mu.Unlock()
	if history != 1 {
		t.Fatalf("generations in the history: %d", history)
	}
}

// A run is announced with the scope of its service as it is now. A website
// that is kept while its next version is being built is its unit's from then
// on, and so is what is said about that build: its conversation, which no
// longer lists the service, is not told about it any more.
func TestBuildRunEventsFollowTheService(t *testing.T) {
	m, s, runner, _ := buildingFixture(t)
	ctx := context.Background()
	service, _ := deployed(t, m, s, "svc")
	var mu sync.Mutex
	events := []BuildRunEvent{}
	defer m.SubscribeBuildRuns(func(event BuildRunEvent) {
		mu.Lock()
		defer mu.Unlock()
		events = append(events, event)
	})()
	writeProject(t, s, "svc", "v2")
	runner.with(func(r *buildingRunner) { r.hold = true })
	run, err := m.Deploy(ctx, s, DeployOrder{OperationID: "v2", ServiceID: service.ServiceID, Spec: goSpec("svc")})
	if err != nil {
		t.Fatal(err)
	}
	waitRun(t, m, s, run.ID, func(run BuildRun) bool { return run.State == RunBuilding })
	waitTold(t, "that the build has begun", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(events) > 0 && events[len(events)-1].Run.State == RunBuilding
	})
	if _, err = m.AdoptService(ctx, s, service.ServiceID, "wu_kept"); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	before := len(events)
	for _, event := range events {
		if event.Owner != s.Owner || event.Session != s.Session || event.Unit != "" {
			t.Fatalf("an event before the website was kept: %+v", event)
		}
	}
	mu.Unlock()
	if before == 0 {
		t.Fatal("nothing was announced while the website was its conversation's")
	}
	// The conversation has lost the run with the service; the unit has both.
	if _, err = m.BuildRun(s, run.ID); err == nil {
		t.Fatal("the conversation still reads the build of a website that was kept")
	}
	unit := s
	unit.Unit = "wu_kept"
	runner.with(func(r *buildingRunner) { r.hold = false })
	done := waitRun(t, m, unit, run.ID, runOver)
	if done.State != RunSucceeded || done.Generation != 2 {
		t.Fatalf("the build that was under way when the website was kept: %+v %+v", done, done.Error)
	}
	if kept := waitGeneration(t, m, service.ServiceID, 2); kept.Unit != "wu_kept" || kept.Artifact == nil || kept.Artifact.Digest != done.Result.Digest {
		t.Fatalf("the kept service after its build: %+v", kept)
	}
	waitTold(t, "the end of the build", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return events[len(events)-1].Run.Over()
	})
	mu.Lock()
	defer mu.Unlock()
	for _, event := range events[before:] {
		if event.Owner != s.Owner || event.Unit != "wu_kept" || event.Session != s.Session || event.Run.ID != run.ID {
			t.Fatalf("an event after the website was kept: %+v", event)
		}
	}
}
