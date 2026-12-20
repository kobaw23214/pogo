package webservice

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"
)

// What an Agent is told of a build: how far it is, what failed and why, the
// tests that did not pass, and what came of it. Commands, images, keys and
// sizes of output are a page's to show; so is the full text of everything.
func TestBuildBriefSaysWhatAnAgentNeeds(t *testing.T) {
	at := time.Date(2026, 11, 26, 9, 0, 0, 0, time.UTC)
	failures := []TestFailure{}
	for i := 0; i < 13; i++ {
		failures = append(failures, TestFailure{Step: 1, Suite: "svc/orders", Name: "TestTotal", Kind: "failure", Message: strings.Repeat("m", 500), Detail: strings.Repeat("d", 900)})
	}
	run := BuildRun{
		ID: "bld_00000000000000000000000000000001", ServiceID: "ws_1", Name: "api", OperationID: "op", Purpose: PurposeArtifact, Activate: true, State: RunFailed,
		Steps: []BuildRunStep{
			{Kind: StepSource, Name: StepSource, State: StepSucceeded, StartedAt: at, FinishedAt: at.Add(400 * time.Millisecond)},
			{Kind: StepBuild, Name: "go build -o app .", Toolchain: "go", Argv: []string{"go", "build", "-o", "app", "."}, State: StepSucceeded, StartedAt: at.Add(time.Second), FinishedAt: at.Add(20 * time.Second), LogBytes: 4096},
			{Kind: StepTest, Name: "go vet ./...", Toolchain: "go", Argv: []string{"go", "vet", "./..."}, State: StepSucceeded, StartedAt: at.Add(20 * time.Second), FinishedAt: at.Add(21 * time.Second)},
			{Kind: StepTest, Name: "go test -json ./...", Toolchain: "go", State: StepFailed, ExitCode: 1, StartedAt: at.Add(21 * time.Second), FinishedAt: at.Add(40 * time.Second), LogBytes: 99},
			{Kind: StepStart, Name: StepStart, State: StepSkipped},
		},
		Source: &SourceReceipt{Files: 3, Bytes: 200, Digest: strings.Repeat("a", 64)}, Toolchains: map[string]string{"go": "sha256:feed"},
		Artifact: &ArtifactInfo{Digest: strings.Repeat("b", 64), Bytes: 4096, Files: 2, Entry: "app"}, Result: &ArtifactRef{BuildID: "bld_00000000000000000000000000000001", Digest: strings.Repeat("b", 64), Entry: "app"},
		Tests:      &TestSummary{Passed: 7, Failed: 15, Skipped: 1, Seconds: 2.5, Failures: failures, FailuresOmitted: 2, Reports: 1, Unreadable: []string{"odd.xml"}, Truncated: true},
		Generation: 4, Error: &Error{Code: CodeTestsFailed, Message: "15 of 22 tests did not pass", Details: map[string]any{"failed": 15}}, Excerpt: "FAIL svc/orders",
		Rollback:  &BuildRollback{State: "restored", Reason: &Error{Code: "HEALTH_FAILED", Message: "no answer", Details: map[string]any{"upstream": "10.213.0.3:8080"}}, FailedGeneration: 4, Generation: 5, Artifact: &ArtifactRef{Digest: strings.Repeat("c", 64)}, WaitedSeconds: 60, DownSeconds: 64.3},
		CreatedAt: at, UpdatedAt: at.Add(41 * time.Second), FinishedAt: at.Add(41200 * time.Millisecond),
	}
	brief := run.Brief(at.Add(time.Hour))
	data, err := json.Marshal(brief)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err = json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	tests := got["tests"].(map[string]any)
	listed := tests["failures"].([]any)
	if len(listed) != 10 || tests["failures_omitted"] != float64(5) {
		t.Fatalf("failures: %d listed, %v omitted", len(listed), tests["failures_omitted"])
	}
	first := listed[0].(map[string]any)
	if first["step"] != float64(3) || first["suite"] != "svc/orders" || first["name"] != "TestTotal" || first["kind"] != "failure" || len(first["message"].(string)) > 310 || len(first["detail"].(string)) > 610 {
		t.Fatalf("the first failure: %v", first)
	}
	delete(tests, "failures")
	want := map[string]any{
		"build_id": run.ID, "purpose": "artifact", "activate": true, "state": "failed", "seconds": 41.2,
		"steps": []any{
			map[string]any{"step": 0.0, "kind": "source", "name": "source", "state": "succeeded", "seconds": 0.4},
			map[string]any{"step": 1.0, "kind": "build", "name": "go build -o app .", "state": "succeeded", "seconds": 19.0},
			map[string]any{"step": 2.0, "kind": "test", "name": "go vet ./...", "state": "succeeded", "seconds": 1.0},
			map[string]any{"step": 3.0, "kind": "test", "name": "go test -json ./...", "state": "failed", "seconds": 19.0, "exit_code": 1.0},
			map[string]any{"step": 4.0, "kind": "start", "name": "start", "state": "skipped"},
		},
		"error":   map[string]any{"code": "TESTS_FAILED", "message": "15 of 22 tests did not pass", "retryable": false, "details": map[string]any{"failed": 15.0}},
		"excerpt": "FAIL svc/orders",
		"tests":   map[string]any{"passed": 7.0, "failed": 15.0, "skipped": 1.0, "seconds": 2.5, "failures_omitted": 5.0, "unreadable": []any{"odd.xml"}, "truncated": true},
		"result":  map[string]any{"digest": strings.Repeat("b", 64), "bytes": 4096.0, "files": 2.0, "entry": "app"},
		"rollback": map[string]any{"state": "restored", "failed_generation": 4.0, "generation": 5.0, "waited_seconds": 60.0, "down_seconds": 64.3,
			"reason": map[string]any{"code": "HEALTH_FAILED", "message": "no answer"}},
	}
	if !reflect.DeepEqual(got, want) {
		pretty, _ := json.MarshalIndent(got, "", "  ")
		t.Fatalf("brief:\n%s", pretty)
	}
	if len(data) > 16<<10 {
		t.Fatalf("a brief of %d bytes", len(data))
	}

	// One that is under way counts up to now; what it does not have is absent.
	under := BuildRun{ID: run.ID, Purpose: PurposeTest, State: RunTesting, CreatedAt: at, Reused: true, Steps: []BuildRunStep{{Kind: StepSource, Name: StepSource, State: StepSucceeded, StartedAt: at, FinishedAt: at}, {Kind: StepTest, Name: "mvn test", State: StepRunning, StartedAt: at.Add(time.Second)}}}
	data, _ = json.Marshal(under.Brief(at.Add(9 * time.Second)))
	if want := `{"build_id":"` + run.ID + `","purpose":"test","state":"testing","reused":true,"seconds":9,"steps":[{"step":0,"kind":"source","name":"source","state":"succeeded"},{"step":1,"kind":"test","name":"mvn test","state":"running","seconds":8}]}`; string(data) != want {
		t.Fatalf("a build under way:\n got %s\nwant %s", data, want)
	}
	if data, _ = json.Marshal(BuildRun{ID: run.ID, Purpose: PurposeArtifact, State: RunPreparing, CreatedAt: at}.Brief(at)); !strings.Contains(string(data), `"steps":[]`) {
		t.Fatalf("a build without steps: %s", data)
	}

	// In a list, less of each.
	data, _ = json.Marshal(run.Summary(at.Add(time.Hour)))
	if want := `{"build_id":"` + run.ID + `","purpose":"artifact","activate":true,"state":"failed","created_at":"2026-11-26T09:00:00Z","seconds":41.2,"error":{"code":"TESTS_FAILED","message":"15 of 22 tests did not pass"},"tests":{"passed":7,"failed":15,"skipped":1},"result":{"digest":"` + strings.Repeat("b", 64) + `"}}`; string(data) != want {
		t.Fatalf("summary:\n got %s\nwant %s", data, want)
	}
}

// Waiting for a build ends with it, with the wait, or with the caller, and
// cancels nothing.
func TestWaitBuildRun(t *testing.T) {
	m, s, runner, _ := buildingFixture(t)
	ctx := context.Background()
	runner.with(func(r *buildingRunner) { r.hold = true })
	run := buildOf(t, m, s, "build", "a")
	began := time.Now()
	waited, err := m.WaitBuildRun(ctx, s, run.ID, 60*time.Millisecond)
	if took := time.Since(began); err != nil || waited.State != RunBuilding || took < 50*time.Millisecond || took > 2*time.Second {
		t.Fatalf("a wait that ended first: %+v %v after %s", waited.State, err, took)
	}
	if now, err := m.WaitBuildRun(ctx, s, run.ID, 0); err != nil || now.State != RunBuilding {
		t.Fatalf("no wait at all: %+v %v", now, err)
	}
	gone, cancel := context.WithCancel(ctx)
	cancel()
	if _, err = m.WaitBuildRun(gone, s, run.ID, time.Minute); !errors.Is(err, context.Canceled) {
		t.Fatalf("a caller that went away: %v", err)
	}
	if now, _ := m.BuildRun(s, run.ID); now.State != RunBuilding {
		t.Fatalf("waiting touched the build: %+v", now)
	}
	_, err = m.WaitBuildRun(ctx, Scope{Owner: "owner-b", Session: "session-b"}, run.ID, time.Minute)
	requireCode(t, err, CodeBuildNotFound)
	go func() {
		time.Sleep(50 * time.Millisecond)
		runner.with(func(r *buildingRunner) { r.hold = false })
	}()
	// Long before the wait itself would be over.
	soon, stop := context.WithTimeout(ctx, 20*time.Second)
	defer stop()
	if over, err := m.WaitBuildRun(soon, s, run.ID, time.Hour); err != nil || over.State != RunSucceeded {
		t.Fatalf("the end of the build: %+v %v", over, err)
	}
	if over, err := m.WaitBuildRun(soon, s, run.ID, time.Hour); err != nil || over.State != RunSucceeded {
		t.Fatalf("a build that was over: %+v %v", over, err)
	}
	if DefaultBuildWait != 2*time.Minute || MaxBuildWait != 10*time.Minute {
		t.Fatalf("waits: %s %s", DefaultBuildWait, MaxBuildWait)
	}
}

// How many builds the runner runs at a time is shown where an administrator
// sets what one may use. It is the deployment's to change.
func TestBuildConcurrencyIsShown(t *testing.T) {
	m, _, runner, _ := buildingFixture(t)
	if state := m.Settings(); state.BuildConcurrency != 0 {
		t.Fatalf("a runner that does not say: %d", state.BuildConcurrency)
	}
	runner.set(func(r *capabilityRunner) { r.caps.BuildConcurrency = 2 })
	if err := m.Preflight(context.Background()); err != nil {
		t.Fatal(err)
	}
	if state := m.Settings(); state.BuildConcurrency != 2 || m.Capabilities().BuildConcurrency != 2 {
		t.Fatalf("shown: %d, capabilities: %d", state.BuildConcurrency, m.Capabilities().BuildConcurrency)
	}
	data, _ := json.Marshal(m.Settings())
	if !strings.Contains(string(data), `"build_concurrency":2`) {
		t.Fatalf("settings: %s", data)
	}
	plain, _, _, _ := managerFixture(t)
	if data, _ = json.Marshal(plain.Settings()); strings.Contains(string(data), "build_concurrency") {
		t.Fatalf("settings of a platform that does not build: %s", data)
	}
}
