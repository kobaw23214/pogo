package webservice

import (
	"archive/tar"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// buildingRunner is a runner that builds, by the contract in types.go. A build
// waits for its source, runs once it has it, and ends by itself after a few
// status requests unless a test holds it. What it ends as is decided by
// outcome; by default every build succeeds with a result whose digest follows
// from the source and the steps.
type buildingRunner struct {
	*capabilityRunner
	bmu       sync.Mutex
	builds    map[string]*scriptedBuild
	created   []string
	artifacts map[string]map[string]bool
	built     map[string]bool // scriptedReuseKey of every build that succeeded
	deleted   []string
	hold      bool
	reuse     bool
	outcome   func(BuildRequest) scriptedOutcome
	// Failures a test asks for.
	createErr, statusErr, deleteErr error
	// beforeUpload runs once, between a build's creation and its source.
	beforeUpload func()
	// beforeStart runs before a start reaches the runtime; a start whose
	// caller has gone away by then starts nothing.
	beforeStart func(Launch)
	cancels     []string
	violations  []string
	// What a cancel comes to, where it is not simply "cancelled": cancelLate is
	// a build that had just ended and kept its result, cancelSlow one that the
	// runner is still stopping when it answers, cancelErr a runner that cannot
	// be reached.
	cancelLate, cancelSlow bool
	cancelErr              error
	// cancelGate, when set, is what every cancel waits for before it answers.
	cancelGate    chan struct{}
	cancelWaiting int
	// createLost makes the build and loses the answer.
	createLost bool
	// When a result was stored (now, unless a test says), how many a page of
	// the list holds, what the list answers with instead, and how often it was
	// asked for. beforePage runs before each page is read.
	stored     map[string]time.Time
	pageSize   int
	listErr    error
	listLoops  bool
	listed     int
	beforePage func(cursor string)
}

// ListArtifacts lists the results in the order of owner and digest. The cursor
// is the last one of the page before.
func (r *buildingRunner) ListArtifacts(_ context.Context, owner, cursor string, limit int) ([]StoredArtifact, string, error) {
	r.bmu.Lock()
	hook := r.beforePage
	r.bmu.Unlock()
	if hook != nil {
		hook(cursor)
	}
	offered := r.offers(FeatureArtifactList)
	r.bmu.Lock()
	defer r.bmu.Unlock()
	r.listed++
	if !offered {
		r.violation("asked for the results of a runner that does not list them")
	}
	if limit < 1 || limit > 1000 {
		r.violation("asked for a page of %d results", limit)
	}
	if r.listErr != nil {
		return nil, "", r.listErr
	}
	all := []StoredArtifact{}
	for holder, digests := range r.artifacts {
		for digest := range digests {
			if owner == "" || owner == holder {
				at, dated := r.stored[holder+" "+digest]
				if !dated {
					at = time.Now().UTC()
				}
				all = append(all, StoredArtifact{Owner: holder, Digest: digest, Bytes: 4096, Files: 2, CreatedAt: at})
			}
		}
	}
	slices.SortFunc(all, func(a, b StoredArtifact) int { return strings.Compare(a.Owner+" "+a.Digest, b.Owner+" "+b.Digest) })
	page := []StoredArtifact{}
	size := limit
	if r.pageSize > 0 {
		size = min(size, r.pageSize)
	}
	for _, artifact := range all {
		if at := artifact.Owner + " " + artifact.Digest; at > cursor {
			if len(page) == size {
				return page, page[size-1].Owner + " " + page[size-1].Digest, nil
			}
			page = append(page, artifact)
		}
	}
	if r.listLoops {
		return page, "again", nil
	}
	return page, "", nil
}

type scriptedOutcome struct {
	state   string
	failAt  int // the step that fails
	exit    int
	err     *Error
	logs    map[int]string
	reports []ReportFile
	digest  string
	address string // of the steps, on their network with the dependency proxy
}

type scriptedBuild struct {
	request BuildRequest
	build   Build
	source  map[string]streamEntry
	names   []string
	uploads int
	polls   int
	logs    map[int]string
	reports []ReportFile
}

func (r *buildingRunner) violation(format string, args ...any) {
	r.violations = append(r.violations, fmt.Sprintf(format, args...))
}

// scriptedDigest stands for the digest of what a build keeps: the same for the
// same source and steps, whoever builds them.
func scriptedDigest(request BuildRequest) string {
	steps, _ := json.Marshal([]any{request.Steps, request.Artifact, request.Profile, request.Version})
	sum := sha256.Sum256(append([]byte(request.SourceDigest), steps...))
	return hex.EncodeToString(sum[:])
}

// scriptedReuseKey is what a real runner reuses a result by: the same service, the
// same source, the same steps. Not across services, whose caches differ.
func scriptedReuseKey(request BuildRequest) string {
	return request.Owner + "\x00" + request.Scope + "\x00" + request.ServiceID + "\x00" + scriptedDigest(request)
}

func (r *buildingRunner) CreateBuild(_ context.Context, request BuildRequest) (Build, error) {
	r.bmu.Lock()
	defer r.bmu.Unlock()
	if r.createErr != nil {
		return Build{}, r.createErr
	}
	if existing := r.builds[request.BuildID]; existing != nil {
		return existing.build, nil
	}
	// A build without steps keeps its source; only a runner that says so takes one.
	stepless := len(request.Steps) == 0 && request.Purpose == PurposeArtifact && r.offers(FeatureSourceArtifact)
	if !runIDForm.MatchString(request.BuildID) || request.Owner == "" || request.Scope == "" || len(request.Steps) == 0 && !stepless || request.Steps == nil || len(request.SourceDigest) != 64 || request.Limits.Seconds <= 0 {
		r.violation("malformed build request: %+v", request)
		return Build{}, Fail("INVALID_REQUEST", "malformed build request")
	}
	if (request.Purpose == PurposeArtifact) != (request.Artifact != nil) {
		r.violation("purpose %s with artifact %v", request.Purpose, request.Artifact)
	}
	now := time.Now().UTC()
	build := &scriptedBuild{request: request, build: Build{BuildID: request.BuildID, State: BuildWaitingSource, CreatedAt: now, UpdatedAt: now, Steps: []BuildStepState{}}, logs: map[int]string{}}
	for i, step := range request.Steps {
		build.build.Steps = append(build.build.Steps, BuildStepState{Name: "step-" + strconv.Itoa(i+1), Toolchain: step.Toolchain, State: "pending"})
	}
	if digest := scriptedDigest(request); r.reuse && request.Purpose == PurposeArtifact && r.built[scriptedReuseKey(request)] && r.artifacts[request.Owner][digest] {
		build.build.State, build.build.Reused = BuildSucceeded, true
		build.build.Artifact = &ArtifactInfo{Digest: digest, Bytes: 4096, Files: 2, Entry: scriptedEntry(request)}
		for i := range build.build.Steps {
			build.build.Steps[i].State = "succeeded"
		}
	}
	r.builds[request.BuildID], r.created = build, append(r.created, request.BuildID)
	if r.createLost {
		return Build{}, Fail("RUNNER_UNAVAILABLE", "runner connection failed")
	}
	return build.build, nil
}

func scriptedEntry(request BuildRequest) string {
	if request.Artifact == nil {
		return ""
	}
	return strings.ReplaceAll(request.Artifact.Entry, "*", "1.0")
}

func (r *buildingRunner) PutBuildSource(_ context.Context, id string, source io.Reader) (SourceReceipt, error) {
	r.bmu.Lock()
	hook := r.beforeUpload
	r.beforeUpload = nil
	r.bmu.Unlock()
	if hook != nil {
		hook()
	}
	entries, names := map[string]streamEntry{}, []string{}
	manifest := sha256.New()
	receipt := SourceReceipt{}
	reader := tar.NewReader(source)
	for {
		header, err := reader.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return SourceReceipt{}, Fail("INVALID_REQUEST", "the source stream ended early")
		}
		body, err := io.ReadAll(reader)
		if err != nil {
			return SourceReceipt{}, Fail("INVALID_REQUEST", "the source stream ended early")
		}
		name := strings.TrimSuffix(header.Name, "/")
		entries[name] = streamEntry{header.Typeflag, header.Mode, header.Uid, header.Gid, header.ModTime, string(body)}
		names = append(names, name)
		if header.Typeflag == tar.TypeReg {
			sum := sha256.Sum256(body)
			fmt.Fprintf(manifest, "%s\x00%d\x00%s", name, len(body), hex.EncodeToString(sum[:]))
			// The digest says which files can be executed, as the stream does.
			if header.Mode&0111 != 0 {
				manifest.Write([]byte("\x00x"))
			}
			manifest.Write([]byte("\n"))
			receipt.Files++
			receipt.Bytes += int64(len(body))
		}
	}
	receipt.Digest = hex.EncodeToString(manifest.Sum(nil))
	r.bmu.Lock()
	defer r.bmu.Unlock()
	build := r.builds[id]
	if build == nil {
		return SourceReceipt{}, Fail(CodeBuildNotFound, "no such build")
	}
	build.uploads++
	if build.build.State != BuildWaitingSource {
		r.violation("source sent to a build that is %s", build.build.State)
	}
	if receipt.Digest != build.request.SourceDigest {
		return SourceReceipt{}, Fail("SOURCE_CHANGED", "the source does not match the digest that was announced")
	}
	build.source, build.names = entries, names
	build.build.State = BuildRunning
	if len(build.build.Steps) > 0 {
		build.build.Steps[0].State, build.build.Steps[0].StartedAt = "running", time.Now().UTC()
	}
	return receipt, nil
}

// finish ends a build the way outcome says. Called with bmu held.
func (r *buildingRunner) finish(build *scriptedBuild) {
	result := scriptedOutcome{state: BuildSucceeded}
	if r.outcome != nil {
		result = r.outcome(build.request)
		if result.state == "" {
			result.state = BuildSucceeded
		}
	}
	now := time.Now().UTC()
	build.build.State, build.build.UpdatedAt, build.build.Error = result.state, now, result.err
	build.build.Toolchains = map[string]string{}
	for i := range build.build.Steps {
		step := &build.build.Steps[i]
		build.build.Toolchains[step.Toolchain] = "sha256:" + strings.Repeat("ab", 32)
		switch {
		case result.state == BuildSucceeded || i < result.failAt:
			step.State, step.StartedAt, step.FinishedAt = "succeeded", now.Add(-2*time.Second), now.Add(-time.Second)
		case i == result.failAt:
			step.State, step.ExitCode, step.StartedAt, step.FinishedAt = "failed", result.exit, now.Add(-time.Second), now
		}
		step.LogBytes = int64(len(result.logs[i]))
	}
	build.build.Step = result.failAt
	build.build.StepAddress = result.address
	build.logs, build.reports = result.logs, result.reports
	if result.state == BuildSucceeded && build.request.Purpose == PurposeArtifact {
		digest := result.digest
		if digest == "" {
			digest = scriptedDigest(build.request)
		}
		build.build.Artifact = &ArtifactInfo{Digest: digest, Bytes: 4096, Files: 2, Entry: scriptedEntry(build.request)}
		if r.artifacts[build.request.Owner] == nil {
			r.artifacts[build.request.Owner] = map[string]bool{}
		}
		r.artifacts[build.request.Owner][digest] = true
		r.built[scriptedReuseKey(build.request)] = true
	}
}

func (r *buildingRunner) BuildStatus(_ context.Context, id string) (Build, error) {
	r.bmu.Lock()
	defer r.bmu.Unlock()
	if r.statusErr != nil {
		return Build{}, r.statusErr
	}
	build := r.builds[id]
	if build == nil {
		return Build{}, Fail(CodeBuildNotFound, "no such build")
	}
	if build.build.State == BuildRunning && !r.hold {
		if build.polls++; build.polls >= 2 {
			r.finish(build)
		}
	}
	return build.build, nil
}

func (r *buildingRunner) BuildLogs(_ context.Context, id string, step int, cursor string, limit int) (LogPage, error) {
	r.bmu.Lock()
	defer r.bmu.Unlock()
	build := r.builds[id]
	if build == nil || step < 0 || step >= len(build.build.Steps) {
		return LogPage{}, Fail(CodeBuildNotFound, "no such build step")
	}
	text := build.logs[step]
	from, _ := strconv.Atoi(cursor)
	from = min(max(from, 0), len(text))
	to := min(from+limit, len(text))
	over := build.build.State != BuildRunning && build.build.State != BuildQueued && build.build.State != BuildWaitingSource
	return LogPage{FromCursor: strconv.Itoa(from), NextCursor: strconv.Itoa(to), Text: text[from:to], EOF: to == len(text) && over}, nil
}

func (r *buildingRunner) BuildReports(_ context.Context, id string) ([]ReportFile, error) {
	r.bmu.Lock()
	defer r.bmu.Unlock()
	build := r.builds[id]
	if build == nil {
		return nil, Fail(CodeBuildNotFound, "no such build")
	}
	return build.reports, nil
}

func (r *buildingRunner) CancelBuild(ctx context.Context, id string) (Build, error) {
	r.bmu.Lock()
	gate := r.cancelGate
	if gate != nil {
		r.cancelWaiting++
	}
	r.bmu.Unlock()
	if gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
			return Build{}, ctx.Err()
		}
	}
	r.bmu.Lock()
	defer r.bmu.Unlock()
	r.cancels = append(r.cancels, id)
	if r.cancelErr != nil {
		return Build{}, r.cancelErr
	}
	build := r.builds[id]
	if build == nil {
		return Build{}, Fail(CodeBuildNotFound, "no such build")
	}
	if state := build.build.State; state == BuildWaitingSource || state == BuildQueued || state == BuildRunning {
		switch {
		case r.cancelLate && state == BuildRunning:
			r.finish(build)
		case r.cancelSlow && state == BuildRunning:
		default:
			build.build.State = BuildCancelled
		}
	}
	return build.build, nil
}

func (r *buildingRunner) DeleteArtifact(_ context.Context, owner, digest string) error {
	r.bmu.Lock()
	defer r.bmu.Unlock()
	if r.deleteErr != nil {
		return r.deleteErr
	}
	if !resultDigestForm.MatchString(digest) || owner == "" {
		r.violation("asked to delete a result named %q of %q", digest, owner)
		return Fail("INVALID_ARGUMENT", "a build result is named by its owner and SHA-256")
	}
	for _, build := range r.builds {
		if state := build.build.State; build.request.Owner == owner && (state == BuildWaitingSource || state == BuildQueued || state == BuildRunning) {
			r.violation("result %s of %s deleted while its owner has a build under way", digest, owner)
		}
	}
	delete(r.artifacts[owner], digest)
	r.deleted = append(r.deleted, owner+" "+digest)
	return nil
}

// Start refuses a result the runner does not hold, as a real one does.
func (r *buildingRunner) Start(ctx context.Context, launch Launch) (Instance, error) {
	r.bmu.Lock()
	hook := r.beforeStart
	r.bmu.Unlock()
	if hook != nil {
		hook(launch)
	}
	if err := ctx.Err(); err != nil {
		return Instance{}, err
	}
	if ref := launch.Record.Artifact; ref != nil {
		r.bmu.Lock()
		held := r.artifacts[launch.Record.Owner][ref.Digest]
		if len(launch.Archive) != 0 {
			r.violation("a start from a build result carried a source archive")
		}
		r.bmu.Unlock()
		if !held {
			return Instance{}, Fail(CodeArtifactInvalid, "the runner does not hold this build result")
		}
	}
	return r.capabilityRunner.Start(ctx, launch)
}

func (r *buildingRunner) offers(feature string) bool {
	r.cmu.Lock()
	defer r.cmu.Unlock()
	return r.caps.Has(feature)
}

func (r *buildingRunner) with(change func(*buildingRunner)) {
	r.bmu.Lock()
	defer r.bmu.Unlock()
	change(r)
}

func (r *buildingRunner) build(t *testing.T, id string) scriptedBuild {
	t.Helper()
	r.bmu.Lock()
	defer r.bmu.Unlock()
	build := r.builds[id]
	if build == nil {
		t.Fatalf("the runner was never asked for build %s; it has %v", id, r.created)
	}
	return *build
}

func (r *buildingRunner) holds(owner string) []string {
	r.bmu.Lock()
	defer r.bmu.Unlock()
	digests := []string{}
	for digest := range r.artifacts[owner] {
		digests = append(digests, digest)
	}
	return digests
}

// launchedFrom lists the result each start of a service used, "" for a start
// from source.
func (r *buildingRunner) launchedFrom(id string) []string {
	r.cmu.Lock()
	defer r.cmu.Unlock()
	digests := []string{}
	for _, launch := range r.launches {
		if launch.Record.ServiceID != id {
			continue
		}
		if launch.Record.Artifact == nil {
			digests = append(digests, "")
		} else {
			digests = append(digests, launch.Record.Artifact.Digest)
		}
	}
	return digests
}

// pickyGateway fails the health check of the generations a test names: by the
// result they run, or by a word in their start command.
type pickyGateway struct {
	*capabilityGateway
	pmu       sync.Mutex
	unhealthy map[string]bool
}

func (g *pickyGateway) sick(what string, sick bool) {
	g.pmu.Lock()
	defer g.pmu.Unlock()
	g.unhealthy[what] = sick
}

func (g *pickyGateway) Probe(ctx context.Context, r Record) (Health, error) {
	g.pmu.Lock()
	sick := r.Artifact != nil && g.unhealthy[r.Artifact.Digest]
	for _, arg := range r.Spec.StartArgv {
		sick = sick || g.unhealthy[arg]
	}
	g.pmu.Unlock()
	if sick {
		return Health{}, errors.New("not HTTP ready")
	}
	return g.capabilityGateway.Probe(ctx, r)
}

func buildingCapabilities() Capabilities {
	caps := contractCapabilities()
	caps.Features = append(caps.Features, FeatureBuild, FeatureArtifactLaunch)
	caps.BuildLimits = &BuildLimits{CPUs: 2, MemoryMiB: 2048, Seconds: 600, DiskMiB: 4096}
	for i := range caps.Profiles {
		if caps.Profiles[i].Profile == "go-web" {
			caps.Profiles[i].Run, caps.Profiles[i].Build, caps.Profiles[i].Reason = true, true, ""
		}
	}
	return caps
}

// buildingFixture is a manager on a platform that builds: the contract fixture
// with the build and artifact-launch features, and a Go project in the
// workspace under "svc".
func buildingFixture(t *testing.T, tweak ...func(*Options)) (*Manager, Scope, *buildingRunner, *pickyGateway) {
	t.Helper()
	var runner *buildingRunner
	var gateway *pickyGateway
	all := append([]func(*Options){func(o *Options) {
		inner := o.Runner.(*capabilityRunner)
		inner.caps = buildingCapabilities()
		runner = &buildingRunner{capabilityRunner: inner, builds: map[string]*scriptedBuild{}, artifacts: map[string]map[string]bool{}, built: map[string]bool{}}
		gateway = &pickyGateway{capabilityGateway: o.Gateway.(*capabilityGateway), unhealthy: map[string]bool{}}
		o.Runner, o.Gateway = runner, gateway
		o.ArtifactInterval = 10 * time.Millisecond
	}}, tweak...)
	m, scope, _, _ := contractFixture(t, all...)
	writeProject(t, scope, "svc", "v1")
	t.Cleanup(func() {
		runner.bmu.Lock()
		defer runner.bmu.Unlock()
		for _, violation := range runner.violations {
			t.Errorf("the host broke the runner's contract: %s", violation)
		}
	})
	return m, scope, runner, gateway
}

// writeProject puts a small Go project into the workspace; version changes its
// source and so its digest.
func writeProject(t *testing.T, scope Scope, project, version string) {
	t.Helper()
	root := filepath.Join(scope.Workspace, project)
	writeWorkspaceFiles(t, scope.Workspace, map[string]string{
		project + "/go.mod":             "module svc\n\ngo 1.26\n",
		project + "/main.go":            "package main\n\nconst version = \"" + version + "\"\n\nfunc main() {}\n",
		project + "/static/index.html":  "<h1>" + version + "</h1>",
		project + "/scripts/prepare.sh": "#!/bin/sh\n",
	})
	if err := os.Chmod(filepath.Join(root, "scripts", "prepare.sh"), 0755); err != nil {
		t.Fatal(err)
	}
}

func goSpec(name string) Spec {
	return Spec{
		Name: name, ProjectRoot: "svc", Profile: "go-web", Version: "1.26", StartArgv: []string{"{{ARTIFACT}}", "--port={{PORT}}"}, HealthPath: "/health",
		Build:    []BuildStep{{Toolchain: "go", Argv: []string{"go", "mod", "download"}}, {Toolchain: "go", Argv: []string{"go", "build", "-trimpath", "-o", "app", "."}}},
		Test:     []BuildStep{{Toolchain: "go", Argv: []string{"go", "test", "-json", "./..."}, Report: "go-test.json"}},
		Artifact: &ArtifactSpec{Include: []string{"app", "static/**"}, Entry: "app"},
	}
}

func builtStart(operation, name string) Request {
	return Request{Action: "start", OperationID: operation, Spec: goSpec(name)}
}

func waitRun(t *testing.T, m *Manager, scope Scope, id string, done func(BuildRun) bool) BuildRun {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	var run BuildRun
	var err error
	for time.Now().Before(deadline) {
		if run, err = m.BuildRun(scope, id); err == nil && done(run) {
			return run
		}
		time.Sleep(3 * time.Millisecond)
	}
	text, _ := json.MarshalIndent(run, "", "  ")
	t.Fatalf("the build run never got there (%v): %s", err, text)
	return run
}

func runOver(run BuildRun) bool { return run.Over() }

// receiptOf decodes a start or restart receipt: the record and its build.
func receiptOf(t *testing.T, data json.RawMessage) (Record, BuildRun, map[string]any) {
	t.Helper()
	var fields map[string]any
	var view struct {
		Build *BuildRun `json:"build"`
	}
	if err := json.Unmarshal(data, &fields); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &view); err != nil {
		t.Fatal(err)
	}
	if view.Build == nil {
		t.Fatalf("the receipt has no build: %s", data)
	}
	return decodeRecord(t, data), *view.Build, fields
}

func stepKinds(run BuildRun) string {
	parts := []string{}
	for _, step := range run.Steps {
		parts = append(parts, step.Kind+":"+step.State)
	}
	return strings.Join(parts, " ")
}

// startBuilt starts a built service and waits until its run is over.
func startBuilt(t *testing.T, m *Manager, scope Scope, request Request) (Record, BuildRun) {
	t.Helper()
	receipt, err := m.Execute(context.Background(), scope, request)
	if err != nil {
		t.Fatal(err)
	}
	record, build, _ := receiptOf(t, receipt)
	run := waitRun(t, m, scope, build.ID, runOver)
	if run.State != RunSucceeded {
		text, _ := json.MarshalIndent(run, "", "  ")
		t.Fatalf("the build run did not succeed: %s", text)
	}
	current, _ := m.current(record.ServiceID)
	return current, run
}

func TestBuildFieldsNeedAPlatformThatBuilds(t *testing.T) {
	ctx := context.Background()
	// A platform that speaks the contract but has no build feature.
	plain, s, _, _ := contractFixture(t)
	_, err := plain.Execute(ctx, s, builtStart("no-build", "svc"))
	requireCode(t, err, "PROFILE_UNAVAILABLE") // go-web is not installed there at all
	java := javaRequest("java-build", "svc")
	java.Build = []BuildStep{{Toolchain: "java", Argv: []string{"mvn", "-B", "package"}}}
	java.Artifact = &ArtifactSpec{Include: []string{"target/*.jar"}}
	_, err = plain.Execute(ctx, s, java)
	requireCode(t, err, "BUILD_UNAVAILABLE")

	m, s, runner, _ := buildingFixture(t)
	// The profile has to have a build environment: java-web 21 runs but does
	// not build in this fixture.
	java21 := javaRequest("java21", "svc")
	java21.Version = "21"
	java21.Build, java21.Artifact = java.Build, java.Artifact
	_, err = m.Execute(ctx, s, java21)
	requireCode(t, err, "BUILD_UNAVAILABLE")
	if !strings.Contains(asError(err).Message, "java-web 21") {
		t.Fatalf("the refusal does not name the profile: %v", err)
	}
	// A runner that builds but cannot start a result.
	runner.set(func(r *capabilityRunner) {
		r.caps.Features = []string{FeatureLoopbackNetwork, FeatureSecretsFile, FeatureRestartLoop, FeatureUsage, FeatureBuild}
	})
	if err = m.Preflight(ctx); err != nil {
		t.Fatal(err)
	}
	_, err = m.Execute(ctx, s, builtStart("no-launch", "svc"))
	requireCode(t, err, "BUILD_UNAVAILABLE")
	tests := builtStart("only-tests", "svc")
	tests.Build, tests.Artifact, tests.StartArgv, tests.Profile, tests.Version = nil, nil, []string{"python3", "app.py"}, "python-web", ""
	_, err = m.Execute(ctx, s, tests)
	requireCode(t, err, "BUILD_UNAVAILABLE") // python-web has no build environment either
	runner.set(func(r *capabilityRunner) { r.caps = buildingCapabilities() })
	if err = m.Preflight(ctx); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name   string
		change func(*Spec)
		says   string
	}{
		{"build without a result", func(s *Spec) { s.Artifact = nil; s.StartArgv = []string{"./app"} }, "artifact.include"},
		{"a result without a build", func(s *Spec) { s.Build = nil }, "without build steps"},
		{"no toolchain", func(s *Spec) { s.Build[0].Toolchain = "" }, "build step 1 needs a toolchain"},
		{"toolchain with a path", func(s *Spec) { s.Build[1].Toolchain = "../go" }, "build step 2 needs a toolchain"},
		{"no command", func(s *Spec) { s.Build[0].Argv = nil }, "build step 1 needs argv"},
		{"empty token", func(s *Spec) { s.Build[0].Argv = []string{"go", ""} }, "build step 1: invalid argv"},
		{"template in a build step", func(s *Spec) { s.Build[0].Argv = []string{"go", "build", "-o", "{{ARTIFACT}}"} }, "start_argv only"},
		{"workdir outside", func(s *Spec) { s.Build[0].Workdir = "../other" }, "workdir"},
		{"absolute workdir", func(s *Spec) { s.Test[0].Workdir = "/etc" }, "test step 1: workdir"},
		{"report on a build step", func(s *Spec) { s.Build[0].Report = "out.xml" }, "only test steps"},
		{"report outside", func(s *Spec) { s.Test[0].Report = "../../x.xml" }, "report"},
		{"too many steps", func(s *Spec) {
			for len(s.Build) <= manifestStepCount {
				s.Build = append(s.Build, s.Build[0])
			}
		}, "16 steps"},
		{"nothing included", func(s *Spec) { s.Artifact.Include = nil }, "artifact.include"},
		{"include outside", func(s *Spec) { s.Artifact.Include = []string{"../secrets/*"} }, "inside the project"},
		{"absolute entry", func(s *Spec) { s.Artifact.Entry = "/bin/sh" }, "inside the project"},
		{"entry used but not given", func(s *Spec) { s.Artifact.Entry = "" }, "artifact.entry"},
	} {
		request := builtStart("bad-"+digest(tc.name)[:10], "svc")
		request.Build, request.Test = append([]BuildStep(nil), request.Build...), append([]BuildStep(nil), request.Test...)
		artifact := *request.Artifact
		request.Artifact = &artifact
		tc.change(&request.Spec)
		_, err := m.Execute(ctx, s, request)
		if err == nil {
			t.Errorf("%s: accepted", tc.name)
			continue
		}
		if e := asError(err); e.Code != "INVALID_ARGUMENT" || !strings.Contains(e.Message, tc.says) {
			t.Errorf("%s: %s %q, want INVALID_ARGUMENT mentioning %q", tc.name, e.Code, e.Message, tc.says)
		}
	}
	if rows, _, raw := listed(t, m, s); len(rows) != 0 {
		t.Fatalf("a refused start left a service behind: %s", raw)
	}
	runner.bmu.Lock()
	defer runner.bmu.Unlock()
	if len(runner.created) != 0 {
		t.Fatalf("a refused start reached the runner: %v", runner.created)
	}
}

// A first start of a service with build steps: the source goes to the runner
// as a stream, the build runs there in the background, and the service is
// started from the build's result, not from the source.
func TestStartBuildsThenRunsTheResult(t *testing.T) {
	m, s, runner, _ := buildingFixture(t)
	ctx := context.Background()
	runner.with(func(r *buildingRunner) { r.hold = true })
	receipt, err := m.Execute(ctx, s, builtStart("first", "svc"))
	if err != nil {
		t.Fatal(err)
	}
	record, build, fields := receiptOf(t, receipt)
	if record.State != "preparing" || record.Phase != "build" || fields["accepted"] != true || build.State != RunPreparing || !build.Activate || build.Purpose != PurposeArtifact || build.ServiceID != record.ServiceID {
		t.Fatalf("receipt: %s", receipt)
	}
	if got := stepKinds(build); got != "source:pending build:pending build:pending start:pending" {
		t.Fatalf("planned steps: %s", got)
	}
	// While it builds, the receipt of the status action says so.
	running := waitRun(t, m, s, build.ID, func(run BuildRun) bool { return run.State == RunBuilding })
	if got := stepKinds(running); got != "source:succeeded build:running build:pending start:pending" {
		t.Fatalf("steps while building: %s", got)
	}
	status, err := m.Execute(ctx, s, Request{Action: "status", ServiceID: record.ServiceID})
	if err != nil {
		t.Fatal(err)
	}
	waiting, shown, statusFields := receiptOf(t, status)
	if waiting.State != "preparing" || shown.State != RunBuilding || statusFields["operation_status"] != "accepted" || waiting.Instance != (Instance{}) {
		t.Fatalf("status while building: %s", status)
	}
	time.Sleep(60 * time.Millisecond) // several health rounds: there is nothing to check yet
	if r, _ := m.current(record.ServiceID); r.State != "preparing" || r.LastError != nil {
		t.Fatalf("a service that waits for its build was checked: %+v", r)
	}
	if starts := runner.launchedFrom(record.ServiceID); len(starts) != 0 {
		t.Fatalf("started before the build ended: %v", starts)
	}
	// What the runner was asked to do.
	asked := runner.build(t, build.ID)
	spec := goSpec("svc")
	want := BuildRequest{BuildID: build.ID, Owner: s.Owner, Scope: s.Session, ServiceID: record.ServiceID, Purpose: PurposeArtifact, Profile: "go-web", Version: "1.26", Steps: spec.Build, Artifact: spec.Artifact, SourceDigest: asked.request.SourceDigest, Limits: BuildLimits{CPUs: 2, MemoryMiB: 2048, Seconds: 600, DiskMiB: 4096}}
	if !reflect.DeepEqual(asked.request, want) {
		t.Fatalf("build request:\n got %+v\nwant %+v", asked.request, want)
	}
	if project, err := projectDigest(ctx, s.Workspace, "svc", m.walkLimits()); err != nil || project.Digest != asked.request.SourceDigest {
		t.Fatalf("the announced digest %s is not the project's %+v (%v)", asked.request.SourceDigest, project, err)
	}
	if asked.uploads != 1 || !reflect.DeepEqual(asked.names, []string{"go.mod", "main.go", "scripts", "scripts/prepare.sh", "static", "static/index.html"}) {
		t.Fatalf("source stream: %d uploads of %v", asked.uploads, asked.names)
	}
	if script := asked.source["scripts/prepare.sh"]; script.mode != 0755 || script.uid != buildSourceOwner || time.Since(script.modified) > time.Hour || script.modified.Unix() == 0 {
		t.Fatalf("the stream lost a mode, an owner or a time: %+v", script)
	}
	if running.Source == nil || running.Source.Files != 4 || running.Source.Digest != asked.request.SourceDigest {
		t.Fatalf("source receipt: %+v", running.Source)
	}

	runner.with(func(r *buildingRunner) { r.hold = false })
	done := waitRun(t, m, s, build.ID, runOver)
	if done.State != RunSucceeded || done.Error != nil || done.Artifact == nil || done.Result == nil || done.Generation != 1 || done.Reused {
		t.Fatalf("finished run: %+v", done)
	}
	if got := stepKinds(done); got != "source:succeeded build:succeeded build:succeeded start:succeeded" {
		t.Fatalf("steps at the end: %s", got)
	}
	for _, step := range done.Steps {
		if step.StartedAt.IsZero() || step.FinishedAt.Before(step.StartedAt) {
			t.Fatalf("step %s has no times: %+v", step.Kind, step)
		}
	}
	if done.Steps[1].Name != "step-1" || !reflect.DeepEqual(done.Steps[2].Argv, spec.Build[1].Argv) || done.Toolchains["go"] == "" {
		t.Fatalf("build steps: %+v %v", done.Steps, done.Toolchains)
	}
	ready := waitManager(t, m, s, record.ServiceID, "ready")
	current, _ := m.current(record.ServiceID)
	if ready.Generation != 1 || current.Artifact == nil || *current.Artifact != *done.Result || current.Artifact.Entry != "app" || current.SourceDigest != asked.request.SourceDigest || current.Phase != "" {
		t.Fatalf("the service does not run the result: %+v", current)
	}
	launch := runner.lastLaunch(t)
	if launch.Record.Artifact == nil || *launch.Record.Artifact != *done.Result || len(launch.Archive) != 0 || launch.Record.Runtime.Network != NetworkLoopback {
		t.Fatalf("launch: %+v", launch.Record)
	}
	status, _ = m.Execute(ctx, s, Request{Action: "status", ServiceID: record.ServiceID})
	_, shown, statusFields = receiptOf(t, status)
	if statusFields["operation_status"] != "completed" || shown.State != RunSucceeded {
		t.Fatalf("status at the end: %s", status)
	}
	results, err := m.Results(s, record.ServiceID)
	if err != nil || results.Current == nil || len(results.Releases) != 1 || results.Releases[0].Artifact != *done.Result || results.Releases[0].Generation != 1 {
		t.Fatalf("releases: %+v (%v)", results, err)
	}
	// The same order again is the same run, not a second build.
	again, err := m.Execute(ctx, s, builtStart("first", "svc"))
	if err != nil {
		t.Fatal(err)
	}
	if _, repeated, _ := receiptOf(t, again); repeated.ID != build.ID {
		t.Fatalf("a repeated order started another run: %s", again)
	}
	runner.bmu.Lock()
	defer runner.bmu.Unlock()
	if len(runner.created) != 1 {
		t.Fatalf("builds on the runner: %v", runner.created)
	}
}

// A build that fails changes nothing about the version that runs.
func TestFailedBuildLeavesTheRunningVersionAlone(t *testing.T) {
	m, s, runner, _ := buildingFixture(t)
	ctx := context.Background()
	service, first := startBuilt(t, m, s, builtStart("v1", "svc"))
	log := strings.Repeat("downloading modules\n", 400) + "./main.go:7:2: undefined: handler\n./main.go:9:1: missing return\n"
	for _, tc := range []struct {
		name    string
		outcome scriptedOutcome
		state   string
		code    string
		limit   any
	}{
		{"compile error", scriptedOutcome{state: BuildFailed, failAt: 1, exit: 2, logs: map[int]string{1: log}}, RunFailed, CodeBuildFailed, nil},
		{"out of time", scriptedOutcome{state: BuildTimedOut, failAt: 1, err: &Error{Code: CodeBuildTimeout, Message: "the build ran longer than 600 seconds"}, logs: map[int]string{1: log}}, RunTimedOut, CodeBuildTimeout, nil},
		{"out of memory", scriptedOutcome{state: BuildFailed, failAt: 0, exit: 137, err: &Error{Code: CodeBuildLimitExceeded, Message: "the build used more than its 2048 MiB of memory", Details: map[string]any{"limit": "memory"}}, logs: map[int]string{0: "Killed\n"}}, RunFailed, CodeBuildLimitExceeded, "memory"},
	} {
		writeProject(t, s, "svc", "broken by "+tc.name)
		runner.with(func(r *buildingRunner) { r.outcome = func(BuildRequest) scriptedOutcome { return tc.outcome } })
		operation := "deploy-" + digest(tc.name)[:8]
		receipt, err := m.Execute(ctx, s, Request{Action: "restart", OperationID: operation, ServiceID: service.ServiceID})
		if err != nil {
			t.Fatal(err)
		}
		record, build, _ := receiptOf(t, receipt)
		if record.State != "ready" || record.Generation != 1 || build.Generation != 2 {
			t.Fatalf("%s: the restart of a built service touched the running generation: %s", tc.name, receipt)
		}
		failed := waitRun(t, m, s, build.ID, runOver)
		if failed.State != tc.state || failed.Error == nil || failed.Error.Code != tc.code || failed.Error.Details["limit"] != tc.limit || failed.Artifact != nil || failed.Rollback != nil {
			t.Fatalf("%s: run: %+v %+v", tc.name, failed, failed.Error)
		}
		if step, ok := failed.Error.Details["step"].(float64); !ok || failed.Steps[int(step)].Kind != StepBuild || failed.Steps[int(step)].State != StepFailed {
			t.Fatalf("%s: the failure does not point at its step: %+v in %s", tc.name, failed.Error.Details, stepKinds(failed))
		}
		if tc.name == "compile error" {
			if !strings.Contains(failed.Error.Message, "exited with code 2") || !strings.HasSuffix(failed.Excerpt, "./main.go:7:2: undefined: handler\n./main.go:9:1: missing return") || len(failed.Excerpt) > excerptBytes || strings.Count(failed.Excerpt, "\n") >= excerptLines {
				t.Fatalf("message %q, excerpt (%d bytes): %q", failed.Error.Message, len(failed.Excerpt), failed.Excerpt)
			}
			if got := stepKinds(failed); got != "source:succeeded build:succeeded build:failed start:skipped" {
				t.Fatalf("steps: %s", got)
			}
		}
		status, _ := m.Execute(ctx, s, Request{Action: "status", ServiceID: service.ServiceID})
		now, _, fields := receiptOf(t, status)
		opError, _ := fields["operation_error"].(map[string]any)
		if now.State != "ready" || now.Generation != 1 || fields["operation_status"] != "failed" || opError["code"] != tc.code {
			t.Fatalf("%s: status: %s", tc.name, status)
		}
	}
	// It was never stopped and never started again, and it is still checked.
	if starts := runner.launchedFrom(service.ServiceID); len(starts) != 1 || starts[0] != first.Result.Digest {
		t.Fatalf("starts: %v", starts)
	}
	checked := service.LastHealth.CheckedAt
	waitCurrent(t, m, service.ServiceID, func(r Record) bool { return r.LastHealth != nil && r.LastHealth.CheckedAt.After(checked) })
	if results, _ := m.Results(s, service.ServiceID); len(results.Releases) != 1 || results.Releases[0].Artifact.Digest != first.Result.Digest {
		t.Fatalf("releases: %+v", results)
	}
}

// A new version is built while the old one serves, and swapped in afterwards.
func TestNewVersionIsSwappedInAfterItsBuild(t *testing.T) {
	m, s, runner, _ := buildingFixture(t)
	ctx := context.Background()
	service, first := startBuilt(t, m, s, builtStart("v1", "svc"))
	writeProject(t, s, "svc", "v2")
	runner.with(func(r *buildingRunner) { r.hold = true })
	replacement := goSpec("")
	replacement.Env = []EnvVar{{Name: "APP_MODE", Value: "next"}}
	receipt, err := m.Execute(ctx, s, Request{Action: "restart", OperationID: "v2", ServiceID: service.ServiceID, Replacement: &replacement})
	if err != nil {
		t.Fatal(err)
	}
	_, build, _ := receiptOf(t, receipt)
	waitRun(t, m, s, build.ID, func(run BuildRun) bool { return run.State == RunBuilding })
	time.Sleep(50 * time.Millisecond)
	during, _ := m.current(service.ServiceID)
	if during.State != "ready" || during.Generation != 1 || during.Artifact.Digest != first.Result.Digest || len(during.Spec.Env) != 0 {
		t.Fatalf("the running version changed while the next one was built: %+v", during)
	}
	runner.with(func(r *buildingRunner) { r.hold = false })
	done := waitRun(t, m, s, build.ID, runOver)
	if done.State != RunSucceeded || done.Generation != 2 || done.Result.Digest == first.Result.Digest {
		t.Fatalf("run: %+v", done)
	}
	after := waitGeneration(t, m, service.ServiceID, 2)
	if after.Artifact.Digest != done.Result.Digest || len(after.Spec.Env) != 1 || after.LeaseID != service.LeaseID || !after.LeaseExpiresAt.Equal(service.LeaseExpiresAt) || after.Spec.Name != "svc" {
		t.Fatalf("the new generation: %+v", after)
	}
	if starts := runner.launchedFrom(service.ServiceID); !reflect.DeepEqual(starts, []string{first.Result.Digest, done.Result.Digest}) {
		t.Fatalf("starts: %v", starts)
	}
	results, _ := m.Results(s, service.ServiceID)
	if len(results.Releases) != 2 || results.Releases[0].Artifact.Digest != done.Result.Digest || results.Releases[1].Artifact.Digest != first.Result.Digest || results.Releases[1].Generation != 1 {
		t.Fatalf("releases: %+v", results.Releases)
	}
	m.mu.Lock()
	old := m.disk.History[service.ServiceID][1]
	m.mu.Unlock()
	if old.State != "stopped" || old.Artifact.Digest != first.Result.Digest {
		t.Fatalf("history: %+v", old)
	}
	// Both results stay on the runner: the one that runs and the one before it.
	time.Sleep(60 * time.Millisecond)
	if held := runner.holds(s.Owner); len(held) != 2 {
		t.Fatalf("results on the runner: %v", held)
	}
}

func TestLastLinesKeepsWholeLinesWithinALimit(t *testing.T) {
	for _, tc := range []struct {
		text         string
		lines, limit int
		want         string
	}{
		{"", 3, 100, ""},
		{"one", 3, 100, "one"},
		{"a\nb\nc\n", 2, 100, "b\nc"},
		{"a\nb\nc", 5, 100, "a\nb\nc"},
		{"a\n\nc\n\n", 2, 100, "\nc"},
		{"first line\nsecond\nthird", 3, 12, "second\nthird"},
		{"first line\nsecond\nthird", 3, 5, "third"},
		{"no newline at all but long", 3, 4, "long"},
		{"前面\n界界界", 3, 7, "界界"},
		{"x\r\ny\r\n", 1, 100, "y"},
	} {
		if got := closingLines(tc.text, tc.lines, tc.limit); got != tc.want {
			t.Errorf("closingLines(%q, %d, %d) = %q, want %q", tc.text, tc.lines, tc.limit, got, tc.want)
		}
	}
}
