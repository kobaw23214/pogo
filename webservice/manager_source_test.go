package webservice

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"
)

// sourceFixture is a platform whose runner also takes builds without steps,
// with a Python project in the workspace under "app" and the scope of a
// service unit.
func sourceFixture(t *testing.T, tweak ...func(*Options)) (*Manager, Scope, Scope, *buildingRunner, *pickyGateway) {
	t.Helper()
	m, s, runner, gateway := buildingFixture(t, tweak...)
	runner.set(func(r *capabilityRunner) { r.caps.Features = append(r.caps.Features, FeatureSourceArtifact) })
	if err := m.Preflight(context.Background()); err != nil {
		t.Fatal(err)
	}
	writeApp(t, s, "v1")
	return m, s, unitScope(s, "wu_app"), runner, gateway
}

func writeApp(t *testing.T, s Scope, version string) {
	t.Helper()
	writeWorkspaceFiles(t, s.Workspace, map[string]string{
		"app/app.py":           "print('" + version + "')\n",
		"app/static/index.css": "body{}",
		"app/.env":             "TOKEN=1",
	})
}

func appSpec(name string, argv ...string) Spec {
	return Spec{Name: name, ProjectRoot: "app", Profile: "python-web", StartArgv: append([]string{"python3", "app.py"}, argv...)}
}

// deployApp deploys the project and waits for the end of its run.
func deployApp(t *testing.T, m *Manager, unit Scope, operation, service string, spec Spec) BuildRun {
	t.Helper()
	run, err := m.Deploy(context.Background(), unit, DeployOrder{OperationID: operation, ServiceID: service, Spec: spec})
	if err != nil {
		t.Fatal(err)
	}
	return waitRun(t, m, unit, run.ID, runOver)
}

// A standing service without build steps has a result of every version too: a
// build without steps that keeps the source as it is. It is started from that
// result; what it is started with does not change.
func TestStandingServiceWithoutBuildStepsRunsAResult(t *testing.T) {
	m, s, unit, runner, _ := sourceFixture(t)
	ctx := context.Background()
	receipt, err := m.Execute(ctx, unit, Request{Action: "start", OperationID: "start", Spec: appSpec("app")})
	if err != nil {
		t.Fatal(err)
	}
	record, build, _ := receiptOf(t, receipt)
	if record.State != "preparing" || record.Phase != "build" || stepKinds(build) != "source:pending start:pending" || build.Purpose != PurposeArtifact || !build.Activate {
		t.Fatalf("receipt: %+v %+v", record, build)
	}
	done := waitRun(t, m, unit, build.ID, runOver)
	if done.State != RunSucceeded || stepKinds(done) != "source:succeeded start:succeeded" || done.Result == nil || done.Excerpt != "" {
		t.Fatalf("run: %+v %+v", done, done.Error)
	}
	current, _ := m.current(record.ServiceID)
	if current.State != "ready" || current.Artifact == nil || current.Artifact.Digest != done.Result.Digest || current.Artifact.Entry != "" || current.SourceDigest != done.Source.Digest {
		t.Fatalf("record: %+v", current)
	}
	// Its specification is what was asked for, with nothing added to it.
	if current.Spec.Artifact != nil || len(current.Spec.Build) != 0 || current.SpecDigest != specDigest(current.Spec) || strings.Join(current.Spec.StartArgv, " ") != "python3 app.py" {
		t.Fatalf("specification: %+v", current.Spec)
	}
	asked := runner.build(t, build.ID)
	want := BuildRequest{BuildID: build.ID, Owner: s.Owner, Scope: "unit:wu_app", ServiceID: record.ServiceID, Purpose: PurposeArtifact, Profile: "python-web", Version: current.Spec.Version, Steps: []BuildStep{}, Artifact: &ArtifactSpec{Include: []string{"."}}, SourceDigest: asked.request.SourceDigest, Limits: BuildLimits{CPUs: 2, MemoryMiB: 2048, Seconds: 600, DiskMiB: 4096}}
	if !reflect.DeepEqual(asked.request, want) {
		t.Fatalf("build request:\n got %+v\nwant %+v", asked.request, want)
	}
	// What is never sent from a project is not sent now.
	if !reflect.DeepEqual(asked.names, []string{"app.py", "static", "static/index.css"}) {
		t.Fatalf("source: %v", asked.names)
	}
	if launched := runner.launchedFrom(record.ServiceID); !reflect.DeepEqual(launched, []string{done.Result.Digest}) {
		t.Fatalf("started from: %v", launched)
	}
	results, err := m.Results(unit, record.ServiceID)
	if err != nil || len(results.Releases) != 1 || results.Releases[0].Artifact.Digest != done.Result.Digest {
		t.Fatalf("results: %+v %v", results, err)
	}
	// Changed source is another result; the service keeps running meanwhile.
	writeApp(t, s, "v2")
	runner.with(func(r *buildingRunner) { r.hold = true })
	next, err := m.Deploy(ctx, unit, DeployOrder{OperationID: "v2", ServiceID: record.ServiceID, Spec: appSpec("app")})
	if err != nil {
		t.Fatal(err)
	}
	waitRun(t, m, unit, next.ID, func(run BuildRun) bool { return run.State == RunBuilding })
	if r, _ := m.current(record.ServiceID); r.State != "ready" || r.Generation != 1 {
		t.Fatalf("the service while its next version is collected: %+v", r)
	}
	runner.with(func(r *buildingRunner) { r.hold = false })
	if second := waitRun(t, m, unit, next.ID, runOver); second.State != RunSucceeded || second.Generation != 2 || second.Result.Digest == done.Result.Digest {
		t.Fatalf("v2: %+v %+v", second, second.Error)
	}
	// A restart with a source directory takes that source, as it does for a
	// service with build steps.
	writeApp(t, s, "v3")
	if _, err = m.Execute(ctx, unit, Request{Action: "restart", OperationID: "v3", ServiceID: record.ServiceID}); err != nil {
		t.Fatal(err)
	}
	waitGeneration(t, m, record.ServiceID, 3)
	if launched := runner.launchedFrom(record.ServiceID); len(launched) != 3 || launched[2] == launched[1] || launched[2] == "" {
		t.Fatalf("started from: %v", launched)
	}
}

// Nothing changes for a conversation's website on such a platform, nor for a
// standing service on one that does not take builds without steps.
func TestOnlyStandingServicesOnSuchAPlatformHaveSourceResults(t *testing.T) {
	m, s, _, runner, _ := sourceFixture(t)
	ctx := context.Background()
	site := startReady(t, m, s, Request{Action: "start", OperationID: "site", Spec: appSpec("site")})
	if site.Artifact != nil || site.SourceDigest == "" || len(runner.lastLaunch(t).Archive) == 0 {
		t.Fatalf("a conversation's website: %+v", site)
	}
	if runs, err := m.BuildRuns(s, site.ServiceID); err != nil || len(runs) != 0 {
		t.Fatalf("a conversation's website was built: %+v %v", runs, err)
	}
	request := Request{Action: "start", OperationID: "artifact", Spec: appSpec("other")}
	request.Artifact = &ArtifactSpec{Include: []string{"app.py"}}
	_, err := m.Execute(ctx, s, request)
	requireCode(t, err, "BUILD_UNAVAILABLE")

	plain, ps, plainRunner, _ := buildingFixture(t)
	unit := unitScope(ps, "wu_app")
	b, err := plain.Execute(ctx, unit, Request{Action: "start", OperationID: "start", Spec: appSpec("app")})
	if err != nil {
		t.Fatal(err)
	}
	service := waitCurrent(t, plain, decodeRecord(t, b).ServiceID, func(r Record) bool { return r.State == "ready" })
	if service.Artifact != nil || strings.Contains(string(b), `"build"`) || len(plainRunner.lastLaunch(t).Archive) == 0 {
		t.Fatalf("a standing service on a platform without source results: %+v", service)
	}
	withArtifact := Request{Action: "start", OperationID: "artifact", Spec: appSpec("other")}
	withArtifact.Artifact = &ArtifactSpec{Include: []string{"app.py"}}
	_, err = plain.Execute(ctx, unit, withArtifact)
	requireCode(t, err, "BUILD_UNAVAILABLE")
	if len(plainRunner.created) != 0 {
		t.Fatal("a build without steps was ordered from a runner that takes none")
	}
}

// Like any other version, one without build steps that does not answer is
// given up, and the last one that did answer is started again from its result.
func TestVersionWithoutBuildStepsIsRolledBack(t *testing.T) {
	m, s, unit, runner, gateway := sourceFixture(t, func(o *Options) { o.StartTimeout = 300 * time.Millisecond })
	ctx := context.Background()
	first := deployApp(t, m, unit, "first", "", appSpec("app"))
	if first.State != RunSucceeded {
		t.Fatalf("first: %+v %+v", first, first.Error)
	}
	writeApp(t, s, "v2")
	gateway.sick("--crash", true)
	broken := deployApp(t, m, unit, "v2", first.ServiceID, appSpec("app", "--crash"))
	if broken.State != RunFailed || broken.Rollback == nil || broken.Rollback.State != "restored" || broken.Rollback.Artifact.Digest != first.Result.Digest || broken.Rollback.Generation != 3 || broken.Rollback.FailedGeneration != 2 {
		t.Fatalf("the version that does not answer: %+v %+v", broken, broken.Rollback)
	}
	back := waitGeneration(t, m, first.ServiceID, 3)
	if back.Artifact.Digest != first.Result.Digest || strings.Join(back.Spec.StartArgv, " ") != "python3 app.py" {
		t.Fatalf("the service after the rollback: %+v", back)
	}
	if launched := runner.launchedFrom(first.ServiceID); !reflect.DeepEqual(launched, []string{first.Result.Digest, broken.Result.Digest, first.Result.Digest}) {
		t.Fatalf("started from: %v", launched)
	}
	// The first version of a service has nothing to go back to.
	gateway.sick("--never", true)
	alone := deployApp(t, m, unitScope(s, "wu_alone"), "first", "", appSpec("alone", "--never"))
	if alone.State != RunFailed || alone.Rollback != nil {
		t.Fatalf("a first version that does not answer: %+v", alone)
	}
	if r, _ := m.current(alone.ServiceID); r.State != "failed" {
		t.Fatalf("its service: %+v", r)
	}
	// It can be tried again as it is, though it never answered: what is started
	// is the result and the specification of the service's record.
	gateway.sick("--never", false)
	bare := unitScope(s, "wu_alone")
	bare.Workspace = ""
	if _, err := m.Execute(ctx, bare, Request{Action: "restart", OperationID: "again", ServiceID: alone.ServiceID}); err != nil {
		t.Fatal(err)
	}
	if r := waitGeneration(t, m, alone.ServiceID, 2); r.Artifact.Digest != alone.Result.Digest || r.SourceDigest != alone.Source.Digest || strings.Join(r.Spec.StartArgv, " ") != "python3 app.py --never" {
		t.Fatalf("a first version that was tried again: %+v", r)
	}
}

// What a start from source would refuse, the build refuses: before anything is
// stopped, and with the runner's own words, there being no step to point at.
func TestSourceThatCannotBeKeptLeavesTheRunningVersionAlone(t *testing.T) {
	m, s, unit, runner, _ := sourceFixture(t)
	first := deployApp(t, m, unit, "first", "", appSpec("app"))
	writeApp(t, s, "v2")
	runner.with(func(r *buildingRunner) {
		r.outcome = func(BuildRequest) scriptedOutcome {
			return scriptedOutcome{state: BuildFailed, err: &Error{Code: "DEPENDENCY_UNSUPPORTED", Message: "dependency installation requires build steps"}}
		}
	})
	refused := deployApp(t, m, unit, "v2", first.ServiceID, appSpec("app"))
	if refused.State != RunFailed || refused.Error.Code != "DEPENDENCY_UNSUPPORTED" || refused.Error.Details["step"] != nil || refused.Excerpt != "" || stepKinds(refused) != "source:succeeded start:skipped" {
		t.Fatalf("run: %+v %+v", refused, refused.Error)
	}
	if r, _ := m.current(first.ServiceID); r.State != "ready" || r.Generation != 1 || r.Artifact.Digest != first.Result.Digest {
		t.Fatalf("the running version: %+v", r)
	}
}

// artifact says which of the source files a result keeps, and what
// {{ARTIFACT}} stands for; it needs no build environment for the profile.
func TestSourceResultCanKeepPartOfTheSource(t *testing.T) {
	m, s, unit, runner, _ := sourceFixture(t)
	writeWorkspaceFiles(t, s.Workspace, map[string]string{"app/bin/server": "#!/bin/sh\n", "app/docs/readme": "x"})
	spec := appSpec("app")
	spec.Artifact = &ArtifactSpec{Include: []string{"app.py", "bin/**"}, Entry: "bin/server"}
	spec.StartArgv = []string{"python3", "app.py", "{{ARTIFACT}}"}
	done := deployApp(t, m, unit, "first", "", spec)
	if done.State != RunSucceeded || done.Result.Entry != "bin/server" {
		t.Fatalf("run: %+v %+v", done, done.Error)
	}
	if asked := runner.build(t, done.ID).request; !reflect.DeepEqual(asked.Artifact, spec.Artifact) || len(asked.Steps) != 0 {
		t.Fatalf("build request: %+v", asked)
	}
	if r, _ := m.current(done.ServiceID); !reflect.DeepEqual(r.Spec.Artifact, spec.Artifact) || r.Artifact.Entry != "bin/server" {
		t.Fatalf("record: %+v", r)
	}
	// Patterns are checked as they are for a build.
	outside := appSpec("other")
	outside.Artifact = &ArtifactSpec{Include: []string{"../secrets"}}
	_, err := m.Deploy(context.Background(), unit, DeployOrder{OperationID: "outside", Spec: outside})
	requireCode(t, err, "INVALID_ARGUMENT")
	// Without an entry there is nothing for {{ARTIFACT}} to stand for.
	entryless := appSpec("entryless")
	entryless.StartArgv = []string{"python3", "{{ARTIFACT}}"}
	_, err = m.Deploy(context.Background(), unit, DeployOrder{OperationID: "entryless", Spec: entryless})
	requireCode(t, err, "INVALID_ARGUMENT")
}

// A source that is kept as it is may be as large as one a website is started
// from, and no larger: what could be started before still can, and what could
// not still cannot.
func TestSourceResultsAreBoundedLikeWebsites(t *testing.T) {
	m, s, unit, _, _ := sourceFixture(t)
	files := map[string]string{}
	for i := 0; i <= maxSnapshotFiles; i++ {
		files["many/f"+strconv.Itoa(i)] = "x"
	}
	writeWorkspaceFiles(t, s.Workspace, files)
	spec := appSpec("many")
	spec.ProjectRoot = "many"
	refused := deployApp(t, m, unit, "many", "", spec)
	if refused.State != RunFailed || refused.Error.Code != "SNAPSHOT_LIMIT_EXCEEDED" {
		t.Fatalf("too many files: %+v %+v", refused, refused.Error)
	}
	big, err := os.Create(filepath.Join(s.Workspace, "app", "big.bin"))
	if err == nil {
		if err = big.Truncate(maxSnapshotBytes + 1); err == nil {
			err = big.Close()
		}
	}
	if err != nil {
		t.Fatal(err)
	}
	if refused = deployApp(t, m, unit, "big", "", appSpec("big")); refused.State != RunFailed || refused.Error.Code != "SNAPSHOT_LIMIT_EXCEEDED" {
		t.Fatalf("too many bytes: %+v %+v", refused, refused.Error)
	}
	if err = os.Rename(filepath.Join(s.Workspace, "app", "big.bin"), filepath.Join(s.Workspace, "svc", "big.bin")); err != nil {
		t.Fatal(err)
	}
	// A service that builds has the larger bound of a build's source.
	if built := deployApp(t, m, unitScope(s, "wu_built"), "built", "", goSpec("built")); built.State != RunSucceeded {
		t.Fatalf("a built service of the same size: %+v %+v", built, built.Error)
	}
}

// Restarting a standing service as it is starts the result it runs once more.
// That reads no source, so it needs no source directory, whether the result
// was built or collected; nor does a change of the service's own settings.
func TestStandingServiceIsRestartedFromTheResultItRuns(t *testing.T) {
	for name, spec := range map[string]Spec{"collected": appSpec("app"), "built": goSpec("app")} {
		t.Run(name, func(t *testing.T) {
			m, s, unit, runner, _ := sourceFixture(t)
			ctx := context.Background()
			first := deployApp(t, m, unit, "first", "", spec)
			if first.State != RunSucceeded {
				t.Fatalf("first: %+v %+v", first, first.Error)
			}
			runner.bmu.Lock()
			built := len(runner.created)
			runner.bmu.Unlock()
			// The directory it was deployed from is gone.
			if err := os.RemoveAll(filepath.Join(s.Workspace, spec.ProjectRoot)); err != nil {
				t.Fatal(err)
			}
			bare := unit
			bare.Workspace = ""
			receipt, err := m.Execute(ctx, bare, Request{Action: "restart", OperationID: "again", ServiceID: first.ServiceID})
			if err != nil {
				t.Fatal(err)
			}
			_, run, _ := receiptOf(t, receipt)
			if stepKinds(run) != "start:pending" {
				t.Fatalf("steps of a restart: %s", stepKinds(run))
			}
			if done := waitRun(t, m, bare, run.ID, runOver); done.State != RunSucceeded || done.Generation != 2 || done.Result.Digest != first.Result.Digest {
				t.Fatalf("restart: %+v %+v", done, done.Error)
			}
			again := waitGeneration(t, m, first.ServiceID, 2)
			if again.Artifact.Digest != first.Result.Digest || again.SpecDigest != specDigest(again.Spec) || !reflect.DeepEqual(again.Spec.StartArgv, spec.StartArgv) {
				t.Fatalf("the service after a restart: %+v", again)
			}
			// The same order again is answered as before.
			if repeated, err := m.Execute(ctx, bare, Request{Action: "restart", OperationID: "again", ServiceID: first.ServiceID}); err != nil || decodeRecord(t, repeated).Generation != 2 {
				t.Fatalf("repeating the restart: %s %v", repeated, err)
			}
			// Settings that take a restart restart it the same way.
			update, err := m.SetServiceConfig(ctx, bare, first.ServiceID, ServiceConfig{MemoryMiB: 1024})
			if err != nil || update.Error != nil || !update.Restarted {
				t.Fatalf("settings: %+v %v", update, err)
			}
			if r := waitGeneration(t, m, first.ServiceID, 3); r.Runtime.MemoryMiB != 1024 || r.Artifact.Digest != first.Result.Digest {
				t.Fatalf("the service with its new settings: %+v", r)
			}
			// With a directory that is none, they are saved and nothing restarts.
			nowhere := unit
			nowhere.Workspace = "-"
			update, err = m.SetServiceConfig(ctx, nowhere, first.ServiceID, ServiceConfig{MemoryMiB: 768})
			if err != nil || update.Restarted || update.Error == nil || update.Error.Code != "WORKSPACE_UNAVAILABLE" || update.Config.MemoryMiB != 768 {
				t.Fatalf("settings without a directory: %+v %v", update, err)
			}
			if r, _ := m.current(first.ServiceID); r.Generation != 3 {
				t.Fatalf("settings without a directory restarted the service: %+v", r)
			}
			runner.bmu.Lock()
			now := len(runner.created)
			runner.bmu.Unlock()
			if now != built {
				t.Fatalf("restarting built something: %d builds, %d before", now, built)
			}
			// A restart with another specification does read source.
			replacement := spec
			replacement.Name = ""
			_, err = m.Execute(ctx, bare, Request{Action: "restart", OperationID: "replace", ServiceID: first.ServiceID, Replacement: &replacement})
			requireCode(t, err, "INVALID_PROJECT_ROOT")
			// Nor can a service be restarted from a result that is gone.
			m.mu.Lock()
			err = m.commitLocked(func(d *diskState) { delete(d.Artifacts[s.Owner], first.Result.Digest) })
			m.mu.Unlock()
			if err != nil {
				t.Fatal(err)
			}
			_, err = m.Execute(ctx, bare, Request{Action: "restart", OperationID: "gone", ServiceID: first.ServiceID})
			requireCode(t, err, CodeArtifactInvalid)
			if r, _ := m.current(first.ServiceID); r.State != "ready" || r.Generation != 3 {
				t.Fatalf("a refused restart touched the service: %+v", r)
			}
		})
	}
	t.Run("run from its source", func(t *testing.T) {
		m, s, _, _ := buildingFixture(t)
		unit := unitScope(s, "wu_app")
		b, err := m.Execute(context.Background(), unit, Request{Action: "start", OperationID: "start", Spec: appSpec("app")})
		if err != nil {
			t.Fatal(err)
		}
		id := waitCurrent(t, m, decodeRecord(t, b).ServiceID, func(r Record) bool { return r.State == "ready" }).ServiceID
		bare := unit
		bare.Workspace = ""
		_, err = m.Execute(context.Background(), bare, Request{Action: "restart", OperationID: "again", ServiceID: id})
		requireCode(t, err, "INVALID_PROJECT_ROOT")
	})
}

// A working copy of a service without build steps can be built by itself: the
// source is collected and checked, and no service changes.
func TestSourceOfAStandingServiceCanBeBuiltAlone(t *testing.T) {
	m, s, unit, runner, _ := sourceFixture(t)
	ctx := context.Background()
	runner.with(func(r *buildingRunner) { r.reuse = true })
	first := deployApp(t, m, unit, "first", "", appSpec("app"))
	writeApp(t, s, "v2")
	run, err := m.Build(ctx, unit, BuildOrder{OperationID: "try", ServiceID: first.ServiceID, Spec: appSpec("app")})
	if err != nil {
		t.Fatal(err)
	}
	done := waitRun(t, m, unit, run.ID, runOver)
	if done.State != RunSucceeded || done.Activate || stepKinds(done) != "source:succeeded" || done.Result.Digest == first.Result.Digest {
		t.Fatalf("build: %+v %+v", done, done.Error)
	}
	if r, _ := m.current(first.ServiceID); r.Generation != 1 {
		t.Fatalf("a build changed the service: %+v", r)
	}
	// The deploy that follows is answered with it.
	if deployed := deployApp(t, m, unit, "v2", first.ServiceID, appSpec("app")); deployed.State != RunSucceeded || !deployed.Reused || deployed.Result.Digest != done.Result.Digest {
		t.Fatalf("deploy: %+v %+v", deployed, deployed.Error)
	}
	// A conversation has nothing to build without steps.
	_, err = m.Build(ctx, s, BuildOrder{OperationID: "try", Spec: appSpec("site")})
	requireCode(t, err, "INVALID_ARGUMENT")
	// And what is not asked to test is not tested.
	_, err = m.Build(ctx, unit, BuildOrder{OperationID: "test", ServiceID: first.ServiceID, Spec: appSpec("app"), Purpose: PurposeTest})
	requireCode(t, err, "INVALID_ARGUMENT")
}

// A run that collects source is taken up again after a restart of the host,
// as any other.
func TestSourceRunOutlivesTheHost(t *testing.T) {
	m, s, unit, runner, _ := sourceFixture(t)
	ctx := context.Background()
	first := deployApp(t, m, unit, "first", "", appSpec("app"))
	writeApp(t, s, "v2")
	runner.with(func(r *buildingRunner) { r.hold = true })
	run, err := m.Deploy(ctx, unit, DeployOrder{OperationID: "v2", ServiceID: first.ServiceID, Spec: appSpec("app")})
	if err != nil {
		t.Fatal(err)
	}
	waitRun(t, m, unit, run.ID, func(run BuildRun) bool { return run.State == RunBuilding })
	options := m.options
	if err = m.Close(); err != nil {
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
	runner.with(func(r *buildingRunner) { r.hold = false })
	done := waitRun(t, next, unit, run.ID, runOver)
	if done.State != RunSucceeded || done.Generation != 2 {
		t.Fatalf("the run after a restart of the host: %+v %+v", done, done.Error)
	}
	if r := waitGeneration(t, next, first.ServiceID, 2); r.Artifact == nil || r.Artifact.Digest != done.Result.Digest {
		t.Fatalf("the service: %+v", r)
	}
	if asked := runner.build(t, run.ID); asked.uploads != 1 {
		t.Fatalf("the source was sent %d times", asked.uploads)
	}
}

// The first version of a service without build steps is being kept when an
// order for the next takes over, and that one cannot be kept: the service has
// nothing to run, and says why.
func TestFirstSourceThatIsReplacedByOneThatCannotBeKept(t *testing.T) {
	m, s, unit, runner, _ := sourceFixture(t)
	ctx := context.Background()
	runner.with(func(r *buildingRunner) { r.hold = true })
	first, err := m.Deploy(ctx, unit, DeployOrder{OperationID: "v1", Spec: appSpec("app")})
	if err != nil {
		t.Fatal(err)
	}
	waitRun(t, m, unit, first.ID, func(run BuildRun) bool { return run.State == RunBuilding })
	writeApp(t, s, "v2")
	second, err := m.Deploy(ctx, unit, DeployOrder{OperationID: "v2", ServiceID: first.ServiceID, Spec: appSpec("app")})
	if err != nil {
		t.Fatal(err)
	}
	waitRun(t, m, unit, second.ID, func(run BuildRun) bool { return run.State == RunBuilding })
	runner.with(func(r *buildingRunner) {
		r.outcome = func(BuildRequest) scriptedOutcome {
			return scriptedOutcome{state: BuildFailed, err: &Error{Code: "DEPENDENCY_UNSUPPORTED", Message: "requirements.txt names packages"}}
		}
		r.hold = false
	})
	if done := waitRun(t, m, unit, second.ID, runOver); done.State != RunFailed {
		t.Fatalf("run: %+v", done)
	}
	if record, _ := m.current(first.ServiceID); record.State != "failed" || record.LastError == nil || record.LastError.Code != "DEPENDENCY_UNSUPPORTED" {
		t.Fatalf("when the run was over: %s %+v", record.State, record.LastError)
	}
}

// A website that was kept runs on as it is; from its next start on, its
// versions have results.
func TestKeptWebsiteGetsAResultAtItsNextStart(t *testing.T) {
	m, s, _, runner, _ := sourceFixture(t)
	ctx := context.Background()
	site := startReady(t, m, s, Request{Action: "start", OperationID: "site", Spec: appSpec("site")})
	if _, err := m.AdoptService(ctx, s, site.ServiceID, "wu_kept"); err != nil {
		t.Fatal(err)
	}
	if r, _ := m.current(site.ServiceID); r.Artifact != nil || r.Generation != 1 {
		t.Fatalf("keeping a website started something: %+v", r)
	}
	unit := s
	unit.Unit = "wu_kept"
	writeApp(t, s, "v2")
	done := deployApp(t, m, unit, "v2", site.ServiceID, appSpec("site"))
	if done.State != RunSucceeded || done.Result == nil {
		t.Fatalf("its next version: %+v %+v", done, done.Error)
	}
	if launched := runner.launchedFrom(site.ServiceID); !reflect.DeepEqual(launched, []string{"", done.Result.Digest}) {
		t.Fatalf("started from: %v", launched)
	}
	if asked := runner.build(t, done.ID).request; asked.Scope != s.Session || asked.ServiceID != site.ServiceID {
		t.Fatalf("build request: %+v", asked)
	}
}

// A result that is started again is of the source it was made from, and the
// record says so: after a restart as it is, after going back, also when the
// service was not running, and after a rollback.
func TestResultThatIsStartedAgainKeepsItsSource(t *testing.T) {
	m, s, unit, _, gateway := sourceFixture(t, func(o *Options) { o.StartTimeout = 300 * time.Millisecond })
	ctx := context.Background()
	bare := unit
	bare.Workspace = ""
	first := deployApp(t, m, unit, "first", "", appSpec("app"))
	id := first.ServiceID
	writeApp(t, s, "v2")
	second := deployApp(t, m, unit, "v2", id, appSpec("app"))
	if second.State != RunSucceeded || second.Source.Digest == first.Source.Digest {
		t.Fatalf("v2: %+v %+v", second, second.Error)
	}
	expect := func(step string, generation int, run BuildRun) {
		t.Helper()
		if r := waitGeneration(t, m, id, generation); r.SourceDigest != run.Source.Digest || r.Artifact.Digest != run.Result.Digest {
			t.Fatalf("%s: source %s of result %s, want %s of %s", step, r.SourceDigest, r.Artifact.Digest, run.Source.Digest, run.Result.Digest)
		}
	}
	expect("the second version", 2, second)
	if _, err := m.Execute(ctx, bare, Request{Action: "restart", OperationID: "again", ServiceID: id}); err != nil {
		t.Fatal(err)
	}
	expect("restarted as it is", 3, second)
	back, err := m.ActivateResult(ctx, bare, ActivateOrder{OperationID: "back", ServiceID: id, Artifact: *first.Result})
	if err != nil {
		t.Fatal(err)
	}
	waitRun(t, m, unit, back.ID, runOver)
	expect("gone back", 4, first)
	if _, err = m.Execute(ctx, bare, Request{Action: "stop", OperationID: "stop", ServiceID: id}); err != nil {
		t.Fatal(err)
	}
	waitCurrent(t, m, id, func(r Record) bool { return r.State == "stopped" })
	if _, err = m.Execute(ctx, bare, Request{Action: "restart", OperationID: "from-stopped", ServiceID: id}); err != nil {
		t.Fatal(err)
	}
	expect("restarted after a stop", 5, first)
	writeApp(t, s, "v3")
	gateway.sick("--crash", true)
	if broken := deployApp(t, m, unit, "v3", id, appSpec("app", "--crash")); broken.Rollback == nil || broken.Rollback.State != "restored" {
		t.Fatalf("v3: %+v %+v", broken, broken.Error)
	}
	expect("rolled back", 7, first)
	results, err := m.Results(unit, id)
	if err != nil || results.Releases[0].SourceDigest != first.Source.Digest {
		t.Fatalf("releases: %+v %v", results.Releases, err)
	}
}
