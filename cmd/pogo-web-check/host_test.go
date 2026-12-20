//go:build !acceptbaseline

package main

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yosukeno/pogo/webservice"
)

// buildRunner is a runner that can build: it takes a source, says the build
// failed, and has one line to show for it.
type buildRunner struct {
	webservice.Runner
	mu     sync.Mutex
	asked  webservice.BuildRequest
	source int
}

func (*buildRunner) Preflight(context.Context) error { return nil }

func (*buildRunner) Stop(context.Context, webservice.Record) error { return nil }

func (*buildRunner) Capabilities(context.Context) (webservice.Capabilities, error) {
	return webservice.Capabilities{WebsitePool: "10.214.0.0/16", Features: []string{webservice.FeatureLoopbackNetwork, webservice.FeatureBuild, webservice.FeatureArtifactLaunch},
		Profiles: []webservice.ProfileInfo{{Profile: "go-web", Version: "1.26", Run: true, Build: true}}}, nil
}

func (b *buildRunner) CreateBuild(_ context.Context, request webservice.BuildRequest) (webservice.Build, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.asked = request
	return b.build(webservice.BuildWaitingSource), nil
}

func (b *buildRunner) build(state string) webservice.Build {
	build := webservice.Build{BuildID: b.asked.BuildID, State: state}
	for _, step := range b.asked.Steps {
		build.Steps = append(build.Steps, webservice.BuildStepState{Name: strings.Join(step.Argv, " "), Toolchain: step.Toolchain, State: "queued"})
	}
	if state == webservice.BuildFailed {
		build.Steps[0].State, build.Steps[0].ExitCode = "failed", 1
		build.Error = &webservice.Error{Code: "BUILD_FAILED", Message: "step 1 exited with status 1"}
	}
	return build
}

func (b *buildRunner) PutBuildSource(_ context.Context, _ string, source io.Reader) (webservice.SourceReceipt, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	data, err := io.ReadAll(source)
	b.source = len(data)
	return webservice.SourceReceipt{Files: 1, Bytes: 13, Digest: b.asked.SourceDigest}, err
}

func (b *buildRunner) BuildStatus(context.Context, string) (webservice.Build, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.build(webservice.BuildFailed), nil
}

func (*buildRunner) BuildLogs(_ context.Context, _ string, _ int, cursor string, _ int) (webservice.LogPage, error) {
	if cursor != "" {
		return webservice.LogPage{FromCursor: cursor, NextCursor: cursor, EOF: true}, nil
	}
	return webservice.LogPage{NextCursor: "end", Text: "./main.go:7:2: undefined\n"}, nil
}

func (*buildRunner) BuildReports(context.Context, string) ([]webservice.ReportFile, error) {
	return nil, nil
}

func (b *buildRunner) CancelBuild(context.Context, string) (webservice.Build, error) {
	return b.build(webservice.BuildFailed), nil
}

func (*buildRunner) DeleteArtifact(context.Context, string, string) error { return nil }

func newBuildingHost(t *testing.T) (*qaHost, *buildRunner) {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	runner := &buildRunner{}
	manager, err := webservice.NewManager(webservice.Options{Root: filepath.Join(root, "private"), Installation: "check", Runner: runner, Gateway: poolGateway{}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = manager.Close() })
	if err := manager.Preflight(context.Background()); err != nil {
		t.Fatal(err)
	}
	return &qaHost{manager: manager, gateway: poolGateway{}, workspace: filepath.Join(root, "workspaces"), qaToken: strings.Repeat("q", 32)}, runner
}

func (plainGateway) Preflight(context.Context) error { return nil }

func TestTheManagersBuildsAreReached(t *testing.T) {
	h, runner := newBuildingHost(t)
	identity := map[string]string{"X-QA-Owner": "alice", "X-QA-Session": "s1"}
	scope, err := h.scope(nil)
	if err != nil {
		t.Fatal(err)
	}
	project := filepath.Join(filepath.Dir(filepath.Dir(scope.Workspace)), "alice", "s1", "app")
	if err := os.MkdirAll(project, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(project, "main.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	spec := `{"name":"app","project_root":"app","profile":"go-web","version":"1.26","start_argv":["{{ARTIFACT}}"],"health_path":"/health",
		"build":[{"toolchain":"go","argv":["go","build","-o","app","."]}],"artifact":{"include":["app"],"entry":"app"}}`
	w := ask(h, "POST", "/qa/host/deploy", `{"operation_id":"op-deploy-1","spec":`+spec+`}`, identity)
	var run webservice.BuildRun
	if err := json.Unmarshal(w.Body.Bytes(), &run); err != nil || w.Code != 200 || run.ID == "" || run.ServiceID == "" {
		t.Fatalf("deploy = %d %s", w.Code, w.Body)
	}
	deadline := time.Now().Add(20 * time.Second)
	for !run.Over() && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
		w = ask(h, "POST", "/qa/host/run", `{"build_id":"`+run.ID+`"}`, identity)
		if err := json.Unmarshal(w.Body.Bytes(), &run); err != nil || w.Code != 200 {
			t.Fatalf("run = %d %s", w.Code, w.Body)
		}
	}
	if run.State != webservice.RunFailed || run.Error == nil || run.Error.Code != "BUILD_FAILED" {
		t.Fatalf("run ended %s %+v", run.State, run.Error)
	}
	if runner.source == 0 || runner.asked.Owner != "alice" || runner.asked.Scope != "s1" || runner.asked.Steps[0].Argv[0] != "go" {
		t.Fatalf("the runner was asked %+v and got %d bytes", runner.asked, runner.source)
	}
	if w = ask(h, "POST", "/qa/host/run-logs", `{"build_id":"`+run.ID+`","step":1}`, identity); w.Code != 200 || !strings.Contains(w.Body.String(), "main.go:7:2") {
		t.Fatalf("logs = %d %s", w.Code, w.Body)
	}
	if w = ask(h, "POST", "/qa/host/runs", `{"service_id":"`+run.ServiceID+`"}`, identity); w.Code != 200 || !strings.Contains(w.Body.String(), run.ID) {
		t.Fatalf("runs = %d %s", w.Code, w.Body)
	}
	// Another identity sees nothing of it.
	for _, other := range []map[string]string{{"X-QA-Owner": "bob", "X-QA-Session": "s1"}, {"X-QA-Owner": "alice", "X-QA-Session": "s2"}} {
		for path, body := range map[string]string{"run": `{"build_id":"` + run.ID + `"}`, "run-logs": `{"build_id":"` + run.ID + `","step":1}`, "cancel": `{"build_id":"` + run.ID + `"}`, "runs": `{"service_id":"` + run.ServiceID + `"}`, "results": `{"service_id":"` + run.ServiceID + `"}`} {
			if w = ask(h, "POST", "/qa/host/"+path, body, other); w.Code != 400 || !strings.Contains(w.Body.String(), "NOT_FOUND") {
				t.Errorf("%s for %v = %d %s", path, other, w.Code, w.Body)
			}
		}
	}
	if w = ask(h, "POST", "/qa/host/results", `{"service_id":"`+run.ServiceID+`"}`, identity); w.Code != 200 || !strings.Contains(w.Body.String(), `"releases":[]`) {
		t.Fatalf("results = %d %s", w.Code, w.Body)
	}
}

func TestHostRequestsAreStrict(t *testing.T) {
	h, _ := newBuildingHost(t)
	for path, body := range map[string]string{"deploy": `{"operation":"x"}`, "run": `[]`, "execute": `{"action":"list","nothing":1}`, "build": `{`} {
		if w := ask(h, "POST", "/qa/host/"+path, body, nil); w.Code != 400 || strings.Contains(w.Body.String(), `"code"`) {
			t.Errorf("%s %s = %d %s", path, body, w.Code, w.Body)
		}
	}
	if w := ask(h, "POST", "/qa/host/unknown", "{}", nil); w.Code != 404 {
		t.Errorf("unknown = %d", w.Code)
	}
	if w := ask(h, "POST", "/qa/host/execute", `{"action":"list"}`, nil); w.Code != 200 || !strings.Contains(w.Body.String(), `"services":[]`) {
		t.Errorf("list = %d %s", w.Code, w.Body)
	}
	if w := ask(h, "POST", "/qa/host/run", `{"build_id":"bld_00000000000000000000000000000000"}`, nil); w.Code != 400 || !strings.Contains(w.Body.String(), "BUILD_NOT_FOUND") {
		t.Errorf("a build that is not there = %d %s", w.Code, w.Body)
	}
	if w := ask(h, "POST", "/qa/host/run", `{}`, map[string]string{"Authorization": "Bearer wrong"}); w.Code != 401 {
		t.Errorf("without the token = %d", w.Code)
	}
}
