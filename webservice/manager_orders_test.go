package webservice

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func passingReport(tests int) []ReportFile {
	var lines strings.Builder
	for i := 0; i < tests; i++ {
		name := "TestCase" + string(rune('A'+i))
		lines.WriteString(`{"Action":"run","Package":"svc","Test":"` + name + `"}` + "\n")
		lines.WriteString(`{"Action":"pass","Package":"svc","Test":"` + name + `","Elapsed":0.01}` + "\n")
	}
	lines.WriteString(`{"Action":"pass","Package":"svc","Elapsed":0.2}` + "\n")
	return []ReportFile{{Step: 0, Name: "go-test.json", Data: []byte(lines.String())}}
}

func failingReport() []ReportFile {
	return []ReportFile{{Step: 0, Name: "go-test.json", Data: []byte(`{"Action":"run","Package":"svc","Test":"TestOrder"}
{"Action":"output","Package":"svc","Test":"TestOrder","Output":"    order_test.go:12: got [b a], want [a b]\n"}
{"Action":"fail","Package":"svc","Test":"TestOrder","Elapsed":0.01}
{"Action":"run","Package":"svc","Test":"TestHealth"}
{"Action":"pass","Package":"svc","Test":"TestHealth","Elapsed":0}
{"Action":"fail","Package":"svc","Elapsed":0.3}
`)}}
}

// outcomeByPurpose lets a test say how builds and test runs end.
func outcomeByPurpose(build, test scriptedOutcome) func(BuildRequest) scriptedOutcome {
	return func(request BuildRequest) scriptedOutcome {
		if request.Purpose == PurposeTest {
			return test
		}
		return build
	}
}

// Build runs a project's steps without touching any service: this is what an
// Agent's build and test of a working copy come to.
func TestBuildOrdersChangeNoService(t *testing.T) {
	m, s, runner, _ := buildingFixture(t)
	ctx := context.Background()
	runner.with(func(r *buildingRunner) {
		r.outcome = outcomeByPurpose(scriptedOutcome{}, scriptedOutcome{reports: passingReport(3)})
	})
	built, err := m.Build(ctx, s, BuildOrder{OperationID: "build-1", Spec: goSpec("svc")})
	if err != nil {
		t.Fatal(err)
	}
	if built.Activate || built.ServiceID != "" || built.Name != "svc" || built.OperationID != "build-1" || stepKinds(built) != "source:pending build:pending build:pending" {
		t.Fatalf("receipt: %+v", built)
	}
	done := waitRun(t, m, s, built.ID, runOver)
	if done.State != RunSucceeded || done.Result == nil || done.Artifact.Bytes == 0 || done.Tests != nil || done.Generation != 0 {
		t.Fatalf("build: %+v %+v", done, done.Error)
	}
	if rows, _, raw := listed(t, m, s); len(rows) != 0 {
		t.Fatalf("a build created a service: %s", raw)
	}
	// The same order is the same run; another order under its name is refused.
	if again, err := m.Build(ctx, s, BuildOrder{OperationID: "build-1", Spec: goSpec("svc")}); err != nil || again.ID != built.ID {
		t.Fatalf("a repeated order: %+v %v", again, err)
	}
	_, err = m.Build(ctx, s, BuildOrder{OperationID: "build-1", Spec: goSpec("svc"), Test: true})
	requireCode(t, err, "IDEMPOTENCY_CONFLICT")
	// Nor is its name free for a request that does change a service.
	_, err = m.Execute(ctx, s, startRequest("build-1", "site"))
	requireCode(t, err, "IDEMPOTENCY_CONFLICT")
	_, err = m.Deploy(ctx, s, DeployOrder{OperationID: "build-1", Spec: goSpec("svc")})
	requireCode(t, err, "IDEMPOTENCY_CONFLICT")
	// Tests alone: the reports are read here, on the host.
	tested, err := m.Build(ctx, s, BuildOrder{OperationID: "test-1", Spec: goSpec("svc"), Purpose: PurposeTest})
	if err != nil {
		t.Fatal(err)
	}
	if stepKinds(tested) != "source:pending test:pending" {
		t.Fatalf("test receipt: %s", stepKinds(tested))
	}
	done = waitRun(t, m, s, tested.ID, runOver)
	if done.State != RunSucceeded || done.Tests == nil || done.Tests.Passed != 3 || done.Tests.Failed != 0 || done.Tests.Reports != 1 || done.Result != nil {
		t.Fatalf("test run: %+v %+v", done, done.Tests)
	}
	asked := runner.build(t, tested.ID)
	if asked.request.Purpose != PurposeTest || asked.request.Artifact != nil || !reflect.DeepEqual(asked.request.Steps, goSpec("svc").Test) || asked.request.ServiceID != "" {
		t.Fatalf("test build request: %+v", asked.request)
	}
	// Tests that do not pass fail the run and say which.
	runner.with(func(r *buildingRunner) {
		r.outcome = outcomeByPurpose(scriptedOutcome{}, scriptedOutcome{state: BuildFailed, exit: 1, logs: map[int]string{0: "FAIL\tsvc\t0.3s\n"}, reports: failingReport()})
	})
	both, err := m.Build(ctx, s, BuildOrder{OperationID: "both", Spec: goSpec("svc"), Test: true})
	if err != nil {
		t.Fatal(err)
	}
	done = waitRun(t, m, s, both.ID, runOver)
	if done.State != RunFailed || done.Error.Code != CodeTestsFailed || done.Error.Message != "1 of 2 tests did not pass" || done.Tests == nil || done.Tests.Failed != 1 || done.Tests.Passed != 1 {
		t.Fatalf("failed tests: %+v %+v %+v", done, done.Error, done.Tests)
	}
	if failure := done.Tests.Failures[0]; failure.Name != "TestOrder" || failure.Message != "order_test.go:12: got [b a], want [a b]" {
		t.Fatalf("failure: %+v", failure)
	}
	if got := stepKinds(done); got != "source:succeeded build:succeeded build:succeeded test:failed" || done.Excerpt != "FAIL\tsvc\t0.3s" || done.Result == nil {
		t.Fatalf("steps %s, excerpt %q", got, done.Excerpt)
	}
	page, err := m.BuildRunLogs(ctx, s, both.ID, 3, "", 0)
	if err != nil || page.Text != "FAIL\tsvc\t0.3s\n" {
		t.Fatalf("the test step's output: %+v %v", page, err)
	}
	// Reports that claim failures count even when the tool exited cleanly.
	runner.with(func(r *buildingRunner) {
		r.outcome = outcomeByPurpose(scriptedOutcome{}, scriptedOutcome{reports: failingReport()})
	})
	lenient, err := m.Build(ctx, s, BuildOrder{OperationID: "lenient", Spec: goSpec("svc"), Purpose: PurposeTest})
	if err != nil {
		t.Fatal(err)
	}
	if done = waitRun(t, m, s, lenient.ID, runOver); done.State != RunFailed || done.Error.Code != CodeTestsFailed {
		t.Fatalf("a clean exit with failed cases: %+v %+v", done, done.Error)
	}
	// What cannot be asked for.
	for name, order := range map[string]BuildOrder{
		"no operation":   {Spec: goSpec("svc")},
		"odd purpose":    {OperationID: "x1", Spec: goSpec("svc"), Purpose: "deploy"},
		"test and tests": {OperationID: "x2", Spec: goSpec("svc"), Purpose: PurposeTest, Test: true},
	} {
		if _, err = m.Build(ctx, s, order); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	plain := Spec{Name: "py", ProjectRoot: "app", Profile: "python-web", StartArgv: []string{"python3", "app.py"}}
	_, err = m.Build(ctx, s, BuildOrder{OperationID: "x3", Spec: plain})
	requireCode(t, err, "INVALID_ARGUMENT")
	noTests := goSpec("svc")
	noTests.Test = nil
	_, err = m.Build(ctx, s, BuildOrder{OperationID: "x4", Spec: noTests, Test: true})
	requireCode(t, err, "INVALID_ARGUMENT")
	_, err = m.Build(ctx, s, BuildOrder{OperationID: "x5", Spec: goSpec("svc"), ServiceID: "ws_" + strings.Repeat("0", 32)})
	requireCode(t, err, "NOT_FOUND")
	// The runs of the scope that belong to no service, newest first.
	runs, err := m.BuildRuns(s, "")
	if err != nil || len(runs) != 4 || runs[0].ID != lenient.ID || runs[3].ID != built.ID {
		t.Fatalf("runs: %d %v", len(runs), err)
	}
	// They go with their conversation.
	if err = m.DeleteSession(ctx, s.Owner, s.Session); err != nil {
		t.Fatal(err)
	}
	if entries, _ := os.ReadDir(filepath.Join(m.Root(), hostBuildsDir)); len(entries) != 0 {
		t.Fatalf("run files of a deleted conversation: %v", entries)
	}
	waitHeld(t, runner, s.Owner)
}

// A build of a service's working copy that is put into use nowhere keeps its
// result for the deploy of the same source that usually follows, until a newer
// build of the service replaces it. A build for no service keeps nothing.
func TestLoneBuildResultIsKeptForTheDeployThatFollows(t *testing.T) {
	m, s, runner, _ := buildingFixture(t)
	ctx := context.Background()
	runner.with(func(r *buildingRunner) { r.reuse = true })
	// For no service: the runner would never reuse it, so it is not kept.
	checked, err := m.Build(ctx, s, BuildOrder{OperationID: "check", Spec: goSpec("svc")})
	if err != nil {
		t.Fatal(err)
	}
	if done := waitRun(t, m, s, checked.ID, runOver); done.State != RunSucceeded || done.Result == nil {
		t.Fatalf("build: %+v %+v", done, done.Error)
	}
	waitHeld(t, runner, s.Owner)
	service, first := deployed(t, m, s, "svc")
	if first.Reused {
		t.Fatal("a new service was answered with another build's result")
	}
	// The working copy of the service: built, kept, and found by the deploy.
	writeProject(t, s, "svc", "draft 1")
	draft1, err := m.Build(ctx, s, BuildOrder{OperationID: "draft-1", ServiceID: service.ServiceID, Spec: goSpec("svc")})
	if err != nil {
		t.Fatal(err)
	}
	one := waitRun(t, m, s, draft1.ID, runOver)
	time.Sleep(60 * time.Millisecond) // collection rounds
	waitHeld(t, runner, s.Owner, first.Result.Digest, one.Result.Digest)
	if asked := runner.build(t, draft1.ID); asked.request.ServiceID != service.ServiceID || asked.request.Scope != s.Session {
		t.Fatalf("the build does not use the service's cache: %+v", asked.request)
	}
	run, err := m.Deploy(ctx, s, DeployOrder{OperationID: "ship", ServiceID: service.ServiceID, Spec: goSpec("svc")})
	if err != nil {
		t.Fatal(err)
	}
	shipped := waitRun(t, m, s, run.ID, runOver)
	if shipped.State != RunSucceeded || !shipped.Reused || shipped.Result.Digest != one.Result.Digest {
		t.Fatalf("the deploy did not find the build's result: %+v %+v", shipped, shipped.Error)
	}
	if asked := runner.build(t, shipped.ID); asked.uploads != 0 {
		t.Fatal("the source was sent again for a result the runner had")
	}
	// A newer build of the working copy replaces an older one's result.
	writeProject(t, s, "svc", "draft 2")
	draft2, err := m.Build(ctx, s, BuildOrder{OperationID: "draft-2", ServiceID: service.ServiceID, Spec: goSpec("svc")})
	if err != nil {
		t.Fatal(err)
	}
	two := waitRun(t, m, s, draft2.ID, runOver)
	writeProject(t, s, "svc", "draft 3")
	draft3, err := m.Build(ctx, s, BuildOrder{OperationID: "draft-3", ServiceID: service.ServiceID, Spec: goSpec("svc")})
	if err != nil {
		t.Fatal(err)
	}
	three := waitRun(t, m, s, draft3.ID, runOver)
	if two.Result.Digest == three.Result.Digest {
		t.Fatal("two drafts with one digest")
	}
	waitHeld(t, runner, s.Owner, first.Result.Digest, one.Result.Digest, three.Result.Digest)
	if current, _ := m.current(service.ServiceID); current.State != "ready" || current.Generation != 2 || current.Artifact.Digest != one.Result.Digest {
		t.Fatalf("building a working copy changed the service: %+v", current)
	}
	// A newer build cancels an older one of the same service that still runs.
	runner.with(func(r *buildingRunner) { r.hold = true })
	writeProject(t, s, "svc", "draft 4")
	slow, err := m.Build(ctx, s, BuildOrder{OperationID: "draft-4", ServiceID: service.ServiceID, Spec: goSpec("svc")})
	if err != nil {
		t.Fatal(err)
	}
	waitRun(t, m, s, slow.ID, func(run BuildRun) bool { return run.State == RunBuilding })
	writeProject(t, s, "svc", "draft 5")
	quick, err := m.Build(ctx, s, BuildOrder{OperationID: "draft-5", ServiceID: service.ServiceID, Spec: goSpec("svc")})
	if err != nil {
		t.Fatal(err)
	}
	if done := waitRun(t, m, s, slow.ID, runOver); done.State != RunCancelled {
		t.Fatalf("the older build: %+v", done)
	}
	runner.with(func(r *buildingRunner) { r.hold = false })
	if done := waitRun(t, m, s, quick.ID, runOver); done.State != RunSucceeded {
		t.Fatalf("the newer build: %+v %+v", done, done.Error)
	}
}

// Deploy can make the tests a condition: a version whose tests do not pass is
// not put into use, and nothing is stopped for it.
func TestDeployCanRequireTheTests(t *testing.T) {
	m, s, runner, _ := buildingFixture(t)
	ctx := context.Background()
	service, first := deployed(t, m, s, "svc")
	writeProject(t, s, "svc", "v2")
	runner.with(func(r *buildingRunner) {
		r.outcome = outcomeByPurpose(scriptedOutcome{}, scriptedOutcome{state: BuildFailed, exit: 1, reports: failingReport()})
	})
	run, err := m.Deploy(ctx, s, DeployOrder{OperationID: "v2", ServiceID: service.ServiceID, Spec: goSpec("svc"), Test: true})
	if err != nil {
		t.Fatal(err)
	}
	if got := stepKinds(run); got != "source:pending build:pending build:pending test:pending start:pending" {
		t.Fatalf("planned steps: %s", got)
	}
	done := waitRun(t, m, s, run.ID, runOver)
	if done.State != RunFailed || done.Error.Code != CodeTestsFailed || done.Tests.Failed != 1 || stepKinds(done) != "source:succeeded build:succeeded build:succeeded test:failed start:skipped" {
		t.Fatalf("run: %+v %+v %s", done, done.Error, stepKinds(done))
	}
	record, status, opError := operationOf(t, m, s, service.ServiceID)
	if record.State != "ready" || record.Generation != 1 || status != "failed" || opError.Code != CodeTestsFailed {
		t.Fatalf("service: %+v %s %+v", record, status, opError)
	}
	if starts := runner.launchedFrom(service.ServiceID); len(starts) != 1 {
		t.Fatalf("starts: %v", starts)
	}
	// With passing tests it goes in. The test part is a build of its own on the
	// runner, with the same source.
	runner.with(func(r *buildingRunner) {
		r.outcome = outcomeByPurpose(scriptedOutcome{}, scriptedOutcome{reports: passingReport(2)})
	})
	run, err = m.Deploy(ctx, s, DeployOrder{OperationID: "v2-again", ServiceID: service.ServiceID, Spec: goSpec("svc"), Test: true})
	if err != nil {
		t.Fatal(err)
	}
	done = waitRun(t, m, s, run.ID, runOver)
	if done.State != RunSucceeded || done.Tests == nil || done.Tests.Passed != 2 || done.Generation != 2 || done.Result.Digest == first.Result.Digest {
		t.Fatalf("run: %+v %+v", done, done.Error)
	}
	runner.bmu.Lock()
	purposes := []string{}
	for _, id := range runner.created[len(runner.created)-2:] {
		purposes = append(purposes, runner.builds[id].request.Purpose)
		if runner.builds[id].request.SourceDigest != done.Source.Digest {
			t.Errorf("build %s was given another source", id)
		}
	}
	runner.bmu.Unlock()
	if !reflect.DeepEqual(purposes, []string{PurposeArtifact, PurposeTest}) {
		t.Fatalf("runner builds: %v", purposes)
	}
	_, err = m.Deploy(ctx, s, DeployOrder{OperationID: "no-tests", ServiceID: service.ServiceID, Spec: func() Spec { spec := goSpec("svc"); spec.Test = nil; return spec }(), Test: true})
	requireCode(t, err, "INVALID_ARGUMENT")
	// The tests are run on the source that was built. A project edited in
	// between is not tested as if it were what was built.
	writeProject(t, s, "svc", "v3")
	runner.with(func(r *buildingRunner) {
		r.outcome = func(request BuildRequest) scriptedOutcome {
			if request.Purpose == PurposeArtifact {
				// Called with the runner's lock held: the edit lands as the
				// test part's source is about to be read.
				r.beforeUpload = func() { writeProject(t, s, "svc", "v3 edited after its build") }
			}
			return scriptedOutcome{reports: passingReport(1)}
		}
	})
	run, err = m.Deploy(ctx, s, DeployOrder{OperationID: "v3", ServiceID: service.ServiceID, Spec: goSpec("svc"), Test: true})
	if err != nil {
		t.Fatal(err)
	}
	done = waitRun(t, m, s, run.ID, runOver)
	if done.State != RunFailed || done.Error.Code != "SOURCE_CHANGED" || !strings.Contains(done.Error.Message, "between its build and its tests") {
		t.Fatalf("run: %+v %+v", done, done.Error)
	}
	if current, _ := m.current(service.ServiceID); current.Generation != 2 || current.State != "ready" {
		t.Fatalf("service: %+v", current)
	}
}

// A project edited between the announcement of its digest and the stream is
// read again once; one that keeps changing fails the run.
func TestSourceThatChangesWhileItIsSentIsReadAgain(t *testing.T) {
	m, s, runner, _ := buildingFixture(t)
	ctx := context.Background()
	runner.with(func(r *buildingRunner) { r.beforeUpload = func() { writeProject(t, s, "svc", "edited while sending") } })
	run, err := m.Deploy(ctx, s, DeployOrder{OperationID: "edit", Spec: goSpec("svc")})
	if err != nil {
		t.Fatal(err)
	}
	done := waitRun(t, m, s, run.ID, runOver)
	if done.State != RunSucceeded {
		t.Fatalf("run: %+v %+v", done, done.Error)
	}
	edited, err := projectDigest(ctx, s.Workspace, "svc", m.walkLimits())
	if err != nil || done.Source.Digest != edited.Digest {
		t.Fatalf("the build was not given the edited source: %s, project %+v (%v)", done.Source.Digest, edited, err)
	}
	runner.bmu.Lock()
	created, cancels := len(runner.created), len(runner.cancels)
	producer := runner.builds[done.Result.BuildID]
	runner.bmu.Unlock()
	if created != 2 || cancels != 1 || producer == nil || producer.request.SourceDigest != edited.Digest {
		t.Fatalf("%d builds, %d cancelled, result from %+v", created, cancels, done.Result)
	}
	if current, _ := m.current(done.ServiceID); current.Artifact.BuildID != done.Result.BuildID {
		t.Fatalf("the record names another build: %+v", current.Artifact)
	}
	// It keeps changing.
	edits := 0
	var again func()
	again = func() {
		edits++
		writeProject(t, s, "svc", "edit "+string(rune('0'+edits)))
		runner.with(func(r *buildingRunner) { r.beforeUpload = again })
	}
	runner.with(func(r *buildingRunner) { r.beforeUpload = again })
	run, err = m.Deploy(ctx, s, DeployOrder{OperationID: "restless", ServiceID: done.ServiceID, Spec: goSpec("svc")})
	if err != nil {
		t.Fatal(err)
	}
	failed := waitRun(t, m, s, run.ID, runOver)
	if failed.State != RunFailed || failed.Error.Code != "SOURCE_CHANGED" || edits != 2 {
		t.Fatalf("run: %+v %+v after %d edits", failed, failed.Error, edits)
	}
	if current, _ := m.current(done.ServiceID); current.State != "ready" || current.Generation != 1 {
		t.Fatalf("service: %+v", current)
	}
}

// What can go wrong between the host and the runner ends a run with a reason;
// a lost answer or two does not.
func TestRunnerTroubleEndsARunWithAReason(t *testing.T) {
	ctx := context.Background()
	t.Run("the build is refused", func(t *testing.T) {
		m, s, runner, _ := buildingFixture(t)
		runner.with(func(r *buildingRunner) {
			r.createErr = &Error{Code: "PROFILE_UNAVAILABLE", Message: "toolchain rust is not installed on the runner"}
		})
		run, err := m.Deploy(ctx, s, DeployOrder{OperationID: "new", Spec: goSpec("svc")})
		if err != nil {
			t.Fatal(err)
		}
		done := waitRun(t, m, s, run.ID, runOver)
		if done.State != RunFailed || done.Error.Code != "PROFILE_UNAVAILABLE" || !strings.Contains(done.Error.Message, "rust") {
			t.Fatalf("run: %+v %+v", done, done.Error)
		}
		record := waitManager(t, m, s, run.ServiceID, "failed")
		_, status, opError := operationOf(t, m, s, run.ServiceID)
		if record.LastError.Code != "PROFILE_UNAVAILABLE" || status != "failed" || opError.Code != "PROFILE_UNAVAILABLE" {
			t.Fatalf("service: %+v %s %+v", record, status, opError)
		}
	})
	t.Run("the runner forgot the build", func(t *testing.T) {
		m, s, runner, _ := buildingFixture(t)
		runner.with(func(r *buildingRunner) { r.hold = true })
		run, err := m.Build(ctx, s, BuildOrder{OperationID: "lost", Spec: goSpec("svc")})
		if err != nil {
			t.Fatal(err)
		}
		waitRun(t, m, s, run.ID, func(run BuildRun) bool { return run.State == RunBuilding })
		runner.with(func(r *buildingRunner) { delete(r.builds, run.ID) })
		done := waitRun(t, m, s, run.ID, runOver)
		if done.State != RunFailed || done.Error.Code != CodeBuildNotFound || !done.Error.Retryable {
			t.Fatalf("run: %+v %+v", done, done.Error)
		}
	})
	t.Run("the runner cannot be reached", func(t *testing.T) {
		m, s, runner, _ := buildingFixture(t, func(o *Options) { o.BuildPatience = 150 * time.Millisecond })
		runner.with(func(r *buildingRunner) { r.hold = true })
		run, err := m.Build(ctx, s, BuildOrder{OperationID: "flaky", Spec: goSpec("svc")})
		if err != nil {
			t.Fatal(err)
		}
		waitRun(t, m, s, run.ID, func(run BuildRun) bool { return run.State == RunBuilding })
		// A short outage is waited out.
		runner.with(func(r *buildingRunner) { r.statusErr = errors.New("connection refused") })
		time.Sleep(40 * time.Millisecond)
		if now, _ := m.BuildRun(s, run.ID); now.State != RunBuilding {
			t.Fatalf("a lost answer ended the run: %+v", now)
		}
		runner.with(func(r *buildingRunner) { r.statusErr, r.hold = nil, false })
		if done := waitRun(t, m, s, run.ID, runOver); done.State != RunSucceeded {
			t.Fatalf("run after a short outage: %+v %+v", done, done.Error)
		}
		// A long one is not.
		runner.with(func(r *buildingRunner) { r.hold = true })
		writeProject(t, s, "svc", "v2")
		run, err = m.Build(ctx, s, BuildOrder{OperationID: "gone", Spec: goSpec("svc")})
		if err != nil {
			t.Fatal(err)
		}
		waitRun(t, m, s, run.ID, func(run BuildRun) bool { return run.State == RunBuilding })
		runner.with(func(r *buildingRunner) { r.statusErr = errors.New("connection refused") })
		done := waitRun(t, m, s, run.ID, runOver)
		if done.State != RunFailed || done.Error.Code != "RUNNER_UNAVAILABLE" {
			t.Fatalf("run after a long outage: %+v %+v", done, done.Error)
		}
		runner.with(func(r *buildingRunner) { r.statusErr = nil })
	})
	t.Run("the source is too large", func(t *testing.T) {
		m, s, runner, _ := buildingFixture(t, func(o *Options) { o.BuildSourceFiles = 3 })
		run, err := m.Deploy(ctx, s, DeployOrder{OperationID: "big", Spec: goSpec("svc")})
		if err != nil {
			t.Fatal(err)
		}
		done := waitRun(t, m, s, run.ID, runOver)
		if done.State != RunFailed || done.Error.Code != "SNAPSHOT_LIMIT_EXCEEDED" || !strings.Contains(done.Error.Message, "3 files") || stepKinds(done) != "source:failed build:skipped build:skipped start:skipped" {
			t.Fatalf("run: %+v %+v %s", done, done.Error, stepKinds(done))
		}
		runner.bmu.Lock()
		defer runner.bmu.Unlock()
		if len(runner.created) != 0 {
			t.Fatalf("a source over the limit reached the runner: %v", runner.created)
		}
	})
}

// A specification without build steps is deployed by a run too: its source is
// started as it is. There is no result of it, so it ends the line of releases.
func TestDeployWithoutBuildStepsStartsTheSource(t *testing.T) {
	m, s, runner, gateway := buildingFixture(t)
	ctx := context.Background()
	plain := Spec{Name: "site", ProjectRoot: "app", Profile: "python-web", StartArgv: []string{"python3", "app.py"}}
	run, err := m.Deploy(ctx, s, DeployOrder{OperationID: "site", Spec: plain})
	if err != nil {
		t.Fatal(err)
	}
	if got := stepKinds(run); got != "start:pending" {
		t.Fatalf("planned steps: %s", got)
	}
	done := waitRun(t, m, s, run.ID, runOver)
	record, _ := m.current(done.ServiceID)
	if done.State != RunSucceeded || done.Result != nil || record.State != "ready" || record.Artifact != nil || record.SourceDigest == "" || len(runner.lastLaunch(t).Archive) == 0 {
		t.Fatalf("run %+v, record %+v", done, record)
	}
	runner.bmu.Lock()
	created := len(runner.created)
	runner.bmu.Unlock()
	if created != 0 {
		t.Fatal("a service without build steps was built")
	}
	// A new version of it that does not start has nothing to go back to.
	broken := plain
	broken.StartArgv = []string{"python3", "app.py", "--crash"}
	gateway.sick("--crash", true)
	run, err = m.Deploy(ctx, s, DeployOrder{OperationID: "site-2", ServiceID: done.ServiceID, Spec: broken})
	if err != nil {
		t.Fatal(err)
	}
	failed := waitRun(t, m, s, run.ID, runOver)
	if failed.State != RunFailed || failed.Rollback != nil {
		t.Fatalf("run: %+v", failed)
	}
	if record, _ = m.current(done.ServiceID); record.State != "failed" || record.Generation != 2 {
		t.Fatalf("service: %+v", record)
	}
	// A built service that is given a specification without build steps goes
	// back to its result when the source does not start...
	service, first := deployed(t, m, s, "svc")
	source := goSpec("")
	source.Build, source.Artifact, source.Test = nil, nil, nil
	source.StartArgv = []string{"./prebuilt", "--crash"}
	receipt, err := m.Execute(ctx, s, Request{Action: "restart", OperationID: "as-source", ServiceID: service.ServiceID, Replacement: &source})
	if err != nil {
		t.Fatal(err)
	}
	restored := waitCurrent(t, m, service.ServiceID, func(r Record) bool { return r.Generation == 3 && r.State == "ready" })
	// The restored generation answers a moment before the operation's result
	// says that the service went back.
	var status string
	var opError *Error
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); time.Sleep(3 * time.Millisecond) {
		if _, status, opError = operationOf(t, m, s, service.ServiceID); opError != nil && opError.Details["rolled_back"] != nil {
			break
		}
	}
	// No build run carries this restart out: the receipt has none.
	var plainReceipt map[string]any
	if err = json.Unmarshal(receipt, &plainReceipt); err != nil || plainReceipt["build"] != nil {
		t.Fatalf("receipt of a restart without build steps: %s", receipt)
	}
	if restored.Artifact.Digest != first.Result.Digest || status != "failed" || opError.Details["rolled_back"] != true {
		t.Fatalf("service: %+v %s %+v", restored, status, opError)
	}
	// ...and once one does start, there is no result of the running version to
	// go back to any more.
	source.StartArgv = []string{"./prebuilt"}
	if _, err = m.Execute(ctx, s, Request{Action: "restart", OperationID: "as-source-2", ServiceID: service.ServiceID, Replacement: &source}); err != nil {
		t.Fatal(err)
	}
	waitCurrent(t, m, service.ServiceID, func(r Record) bool { return r.Generation == 4 && r.State == "ready" && r.Artifact == nil })
	// The record is ready a moment before the releases are brought up to date.
	var results ServiceResults
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); time.Sleep(3 * time.Millisecond) {
		if results, _ = m.Results(s, service.ServiceID); len(results.Releases) == 0 {
			break
		}
	}
	if results.Current != nil || len(results.Releases) != 0 {
		t.Fatalf("releases after a version without a result: %+v", results)
	}
	waitHeld(t, runner, s.Owner)
}

// A standing service is deployed like any other, runs under its supervisor,
// and takes a place in the platform total only when it is started.
func TestStandingServiceIsBuiltAndCounted(t *testing.T) {
	m, s, runner, _ := buildingFixture(t)
	ctx := context.Background()
	policy := DefaultPolicy()
	policy.MaxTotal = 1
	if _, err := m.UpdateSettings(ctx, policy); err != nil {
		t.Fatal(err)
	}
	unit := unitScope(s, "wu_api")
	run, err := m.Deploy(ctx, unit, DeployOrder{OperationID: "create", Spec: goSpec("api")})
	if err != nil {
		t.Fatal(err)
	}
	done := waitRun(t, m, unit, run.ID, runOver)
	record, _ := m.current(done.ServiceID)
	if done.State != RunSucceeded || record.Unit != "wu_api" || record.Session != "unit:wu_api" || record.Runtime.Restart != RestartOnFailure || record.Artifact == nil {
		t.Fatalf("standing service: %+v %+v", done, record)
	}
	if asked := runner.build(t, run.ID); asked.request.Scope != "unit:wu_api" || asked.request.ServiceID != record.ServiceID || asked.request.Owner != s.Owner {
		t.Fatalf("build request: %+v", asked.request)
	}
	// The conversation that made it sees neither the service nor its builds.
	_, err = m.BuildRun(s, run.ID)
	requireCode(t, err, CodeBuildNotFound)
	// At the total, another service is not even built.
	_, err = m.Deploy(ctx, unitScope(s, "wu_other"), DeployOrder{OperationID: "create", Spec: goSpec("api")})
	requireCode(t, err, "QUOTA_EXCEEDED")
	if asError(err).Details["scope"] != "total" {
		t.Fatalf("quota: %+v", asError(err))
	}
	// A new version of the running one needs no second place.
	writeProject(t, s, "svc", "v2")
	run, err = m.Deploy(ctx, unit, DeployOrder{OperationID: "v2", ServiceID: record.ServiceID, Spec: goSpec("api")})
	if err != nil {
		t.Fatal(err)
	}
	if done = waitRun(t, m, unit, run.ID, runOver); done.State != RunSucceeded || done.Generation != 2 {
		t.Fatalf("v2: %+v %+v", done, done.Error)
	}
	// What reads no source needs no source directory from the unit: going back
	// to a kept result, renewing, stopping, and restarting what runs (see
	// TestStandingServiceIsRestartedFromTheResultItRuns). A start does, and so
	// does a restart with another specification.
	bare := unit
	bare.Workspace = ""
	first, _ := m.Results(bare, record.ServiceID)
	back, err := m.ActivateResult(ctx, bare, ActivateOrder{OperationID: "back", ServiceID: record.ServiceID, Artifact: first.Releases[1].Artifact})
	if err != nil {
		t.Fatalf("going back without a source directory: %v", err)
	}
	if done = waitRun(t, m, bare, back.ID, runOver); done.State != RunSucceeded || done.Generation != 3 {
		t.Fatalf("going back: %+v %+v", done, done.Error)
	}
	if _, err = m.Execute(ctx, bare, Request{Action: "renew", OperationID: "renew", ServiceID: record.ServiceID, Spec: Spec{LeaseSeconds: 3600}}); err != nil {
		t.Fatalf("renewing without a source directory: %v", err)
	}
	replacement := goSpec("")
	for _, request := range []Request{
		{Action: "restart", OperationID: "replace-bare", ServiceID: record.ServiceID, Replacement: &replacement},
		{Action: "start", OperationID: "start-bare", Spec: goSpec("other")},
	} {
		_, err = m.Execute(ctx, bare, request)
		requireCode(t, err, "INVALID_PROJECT_ROOT")
	}
	conversation := s
	conversation.Workspace = ""
	_, err = m.Execute(ctx, conversation, Request{Action: "stop", OperationID: "stop-bare", ServiceID: record.ServiceID})
	requireCode(t, err, "INVALID_PROJECT_ROOT") // a conversation always has its workspace
	// Stopped, its place goes to someone else, and its next version waits.
	if _, err = m.Execute(ctx, bare, Request{Action: "stop", OperationID: "stop", ServiceID: record.ServiceID}); err != nil {
		t.Fatal(err)
	}
	waitCurrent(t, m, record.ServiceID, func(r Record) bool { return r.State == "stopped" })
	startReady(t, m, s, startRequest("site", "site"))
	_, err = m.Deploy(ctx, unit, DeployOrder{OperationID: "v3", ServiceID: record.ServiceID, Spec: goSpec("api")})
	requireCode(t, err, "QUOTA_EXCEEDED")
	if r, _ := m.current(record.ServiceID); r.State != "stopped" || r.Generation != 3 {
		t.Fatalf("a refused deploy changed the service: %+v", r)
	}
}

// The older single-command build field is not a build step: on a platform that
// builds it is refused with the way to say it, not passed on to fail later.
func TestBuildArgvIsRefusedWhereBuildStepsExist(t *testing.T) {
	m, s, _, _ := buildingFixture(t)
	request := builtStart("old-form", "svc")
	request.Build, request.Artifact, request.Test = nil, nil, nil
	request.StartArgv, request.BuildArgv = []string{"./app"}, []string{"go", "build", "-o", "app", "."}
	_, err := m.Execute(context.Background(), s, request)
	requireCode(t, err, "INVALID_ARGUMENT")
	if !strings.Contains(asError(err).Message, "build_argv") || !strings.Contains(asError(err).Message, "build steps") {
		t.Fatalf("refusal: %v", err)
	}
}

// Settings and built services. A change of the platform defaults restarts a
// conversation's website; one that runs a build result is restarted from that
// same result, without a build. A service's own settings go through a build
// run, which finds the result already built. And a service that is waiting for
// its first build is not restarted for new defaults: it gets them when it starts.
func TestSettingsRestartABuiltServiceFromItsResult(t *testing.T) {
	m, s, runner, _ := buildingFixture(t)
	ctx := context.Background()
	runner.with(func(r *buildingRunner) { r.reuse = true })
	service, first := deployed(t, m, s, "svc")
	created := func() int {
		runner.bmu.Lock()
		defer runner.bmu.Unlock()
		return len(runner.created)
	}
	builds := created()
	policy := DefaultPolicy()
	policy.MemoryMiB = 768
	saved, err := m.UpdateSettings(ctx, policy)
	if err != nil || len(saved.Restarted) != 1 || saved.Restarted[0].ServiceID != service.ServiceID {
		t.Fatalf("settings: %+v %v", saved, err)
	}
	restarted := waitCurrent(t, m, service.ServiceID, func(r Record) bool { return r.Generation == 2 && r.State == "ready" })
	if restarted.Runtime.MemoryMiB != 768 || restarted.Artifact == nil || restarted.Artifact.Digest != first.Result.Digest || restarted.SourceDigest != service.SourceDigest || created() != builds {
		t.Fatalf("restart for new defaults: %+v, %d new builds", restarted, created()-builds)
	}
	if launch := runner.lastLaunch(t); launch.Record.Artifact == nil || len(launch.Archive) != 0 {
		t.Fatalf("the restart was not from the result: %+v", launch.Record)
	}
	// Its own settings: a build run, answered with the result that exists.
	update, err := m.SetServiceConfig(ctx, s, service.ServiceID, ServiceConfig{MemoryMiB: 1024})
	if err != nil || !update.Restarted {
		t.Fatalf("service settings: %+v %v", update, err)
	}
	configured := waitCurrent(t, m, service.ServiceID, func(r Record) bool { return r.Generation == 3 && r.State == "ready" })
	runs, _ := m.BuildRuns(s, service.ServiceID)
	if len(runs) != 2 {
		t.Fatalf("runs of the service: %+v", runs)
	}
	// The record is ready a moment before its run is closed.
	run := waitRun(t, m, s, runs[0].ID, runOver)
	if configured.Runtime.MemoryMiB != 1024 || configured.Artifact.Digest != first.Result.Digest || !run.Reused || run.State != RunSucceeded {
		t.Fatalf("restart for its own settings: %+v, run %+v", configured, run)
	}
	if asked := runner.build(t, runs[0].ID); asked.uploads != 0 {
		t.Fatal("the source was sent for a result the runner had")
	}
	// A service that waits for its first build gets new defaults when it starts.
	runner.with(func(r *buildingRunner) { r.hold, r.reuse = true, false })
	writeProject(t, s, "svc", "another")
	waiting, err := m.Deploy(ctx, s, DeployOrder{OperationID: "second", Spec: goSpec("second")})
	if err != nil {
		t.Fatal(err)
	}
	waitRun(t, m, s, waiting.ID, func(run BuildRun) bool { return run.State == RunBuilding })
	policy.MemoryMiB = 640
	saved, err = m.UpdateSettings(ctx, policy)
	if err != nil {
		t.Fatal(err)
	}
	for _, restart := range saved.Restarted {
		if restart.ServiceID == waiting.ServiceID {
			t.Fatalf("a service that has not started was restarted: %+v", saved.Restarted)
		}
	}
	runner.with(func(r *buildingRunner) { r.hold = false })
	if done := waitRun(t, m, s, waiting.ID, runOver); done.State != RunSucceeded {
		t.Fatalf("the waiting service's run: %+v %+v", done, done.Error)
	}
	if started, _ := m.current(waiting.ServiceID); started.State != "ready" || started.Runtime.MemoryMiB != 640 || started.Generation != 1 {
		t.Fatalf("the service that waited: %+v", started)
	}
}

// "go test -json" prints its report instead of writing a file, so when the
// runner collected no file for such a step its output is what is read.
func TestGoTestOutputIsTheReportWhenNoFileWasWritten(t *testing.T) {
	m, s, runner, _ := buildingFixture(t)
	ctx := context.Background()
	printed := "pogo: running go test\n" + string(failingReport()[0].Data) + "exit status 1\n"
	runner.with(func(r *buildingRunner) {
		r.outcome = outcomeByPurpose(scriptedOutcome{}, scriptedOutcome{state: BuildFailed, exit: 1, logs: map[int]string{0: printed}})
	})
	run, err := m.Build(ctx, s, BuildOrder{OperationID: "printed", Spec: goSpec("svc"), Purpose: PurposeTest})
	if err != nil {
		t.Fatal(err)
	}
	done := waitRun(t, m, s, run.ID, runOver)
	if done.State != RunFailed || done.Error.Code != CodeTestsFailed || done.Tests == nil || done.Tests.Passed != 1 || done.Tests.Failed != 1 || done.Tests.Reports != 1 || done.Tests.Truncated {
		t.Fatalf("run: %+v %+v %+v", done, done.Error, done.Tests)
	}
	if failure := done.Tests.Failures[0]; failure.Name != "TestOrder" || failure.Step != 0 {
		t.Fatalf("failure: %+v", failure)
	}
	// A step that wrote its report is read from the file, not twice.
	runner.with(func(r *buildingRunner) {
		r.outcome = outcomeByPurpose(scriptedOutcome{}, scriptedOutcome{logs: map[int]string{0: printed}, reports: passingReport(2)})
	})
	run, err = m.Build(ctx, s, BuildOrder{OperationID: "written", Spec: goSpec("svc"), Purpose: PurposeTest})
	if err != nil {
		t.Fatal(err)
	}
	if done = waitRun(t, m, s, run.ID, runOver); done.State != RunSucceeded || done.Tests.Passed != 2 || done.Tests.Failed != 0 || done.Tests.Reports != 1 {
		t.Fatalf("run with a report file: %+v %+v", done, done.Tests)
	}
	// Another tool's output is not mistaken for a report.
	maven := goSpec("svc")
	maven.Test = []BuildStep{{Toolchain: "java", Argv: []string{"mvn", "-B", "test"}, Report: "target/surefire-reports/*.xml"}}
	runner.with(func(r *buildingRunner) {
		r.outcome = outcomeByPurpose(scriptedOutcome{}, scriptedOutcome{logs: map[int]string{0: printed}})
	})
	run, err = m.Build(ctx, s, BuildOrder{OperationID: "maven", Spec: maven, Purpose: PurposeTest})
	if err != nil {
		t.Fatal(err)
	}
	if done = waitRun(t, m, s, run.ID, runOver); done.State != RunSucceeded || done.Tests == nil || done.Tests.Reports != 0 || done.Tests.Passed+done.Tests.Failed != 0 {
		t.Fatalf("run without any report: %+v %+v", done, done.Tests)
	}
}

// A failure that belongs to no step (the result could not be collected) points
// at none, and shows the end of the last step's output, where the runner says
// what it left out.
func TestBuildFailureOutsideAnyStep(t *testing.T) {
	m, s, runner, _ := buildingFixture(t)
	runner.with(func(r *buildingRunner) {
		r.outcome = func(request BuildRequest) scriptedOutcome {
			return scriptedOutcome{state: BuildFailed, failAt: len(request.Steps), err: &Error{Code: CodeArtifactInvalid, Message: "entry app matches no file of the result"},
				logs: map[int]string{1: "go: building\npogo: 2 entries were left out of the result: a.sock, b.link\n"}}
		}
	})
	run, err := m.Deploy(context.Background(), s, DeployOrder{OperationID: "new", Spec: goSpec("svc")})
	if err != nil {
		t.Fatal(err)
	}
	done := waitRun(t, m, s, run.ID, runOver)
	if done.State != RunFailed || done.Error.Code != CodeArtifactInvalid || done.Error.Details["step"] != nil || !strings.HasSuffix(done.Excerpt, "a.sock, b.link") {
		t.Fatalf("run: %+v %+v excerpt %q", done, done.Error, done.Excerpt)
	}
	if got := stepKinds(done); got != "source:succeeded build:succeeded build:succeeded start:skipped" {
		t.Fatalf("steps: %s", got)
	}
	// The runner names a step by its place in the build; the run by its own.
	writeProject(t, s, "svc", "v2")
	runner.with(func(r *buildingRunner) {
		r.outcome = func(BuildRequest) scriptedOutcome {
			return scriptedOutcome{state: BuildTimedOut, failAt: 9, err: &Error{Code: CodeBuildTimeout, Message: "the build ran longer than 600 seconds", Details: map[string]any{"step": float64(1), "limit": "time"}}}
		}
	})
	run, err = m.Build(context.Background(), s, BuildOrder{OperationID: "slow", Spec: goSpec("svc")})
	if err != nil {
		t.Fatal(err)
	}
	done = waitRun(t, m, s, run.ID, runOver)
	if done.State != RunTimedOut || done.Error.Details["step"] != float64(2) || done.Error.Details["limit"] != "time" {
		t.Fatalf("run: %+v %+v", done, done.Error)
	}
}

// A version that differs from the one before it only in an execute bit is
// another source. The runner, which answers the same source of a service with
// the result it already has, builds this one.
func TestExecuteBitAloneIsANewSourceToBuild(t *testing.T) {
	m, s, runner, _ := buildingFixture(t)
	ctx := context.Background()
	runner.with(func(r *buildingRunner) { r.reuse = true })
	service, first := deployed(t, m, s, "svc")
	deploy := func(operation string) BuildRun {
		t.Helper()
		run, err := m.Deploy(ctx, s, DeployOrder{OperationID: operation, ServiceID: service.ServiceID, Spec: goSpec("svc")})
		if err != nil {
			t.Fatal(err)
		}
		done := waitRun(t, m, s, run.ID, runOver)
		if done.State != RunSucceeded {
			t.Fatalf("%s: %+v %+v", operation, done, done.Error)
		}
		return done
	}
	// The same source again: nothing is built.
	same := deploy("same")
	if !same.Reused || same.Source.Digest != first.Source.Digest || same.Result.Digest != first.Result.Digest {
		t.Fatalf("the same source: %+v", same)
	}
	script := filepath.Join(s.Workspace, "svc", "main.go")
	if err := os.Chmod(script, 0755); err != nil {
		t.Fatal(err)
	}
	marked := deploy("executable")
	if marked.Reused || marked.Source.Digest == first.Source.Digest || marked.Source.Files != first.Source.Files || marked.Source.Bytes != first.Source.Bytes {
		t.Fatalf("the source with one more execute bit: %+v, first %+v", marked.Source, first.Source)
	}
	if entry := runner.build(t, marked.ID).source["main.go"]; entry.mode != 0755 {
		t.Fatalf("the file as the runner was given it: %+v", entry)
	}
	if err := os.Chmod(script, 0644); err != nil {
		t.Fatal(err)
	}
	if back := deploy("back"); back.Source.Digest != first.Source.Digest {
		t.Fatalf("the source with the bit taken away again: %+v", back.Source)
	}
}
