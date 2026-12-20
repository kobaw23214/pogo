package web

import (
	"archive/tar"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/webservice"
)

const webServiceBuildPool = "10.213.0.0/16"

// webServiceBuildRunner is a runner that builds, by the contract in the
// webservice package: a build waits for its source, runs while hold is set,
// and then succeeds. Its one step prints a line more at every status request,
// the way a real step's output grows while the host looks on.
type webServiceBuildRunner struct {
	*webServiceHostRunner
	bmu       sync.Mutex
	builds    map[string]*webservice.Build
	requests  map[string]webservice.BuildRequest
	output    map[string]string
	hold      bool
	cancelled []string
}

func (r *webServiceBuildRunner) Capabilities(context.Context) (webservice.Capabilities, error) {
	return webservice.Capabilities{
		Profiles: []webservice.ProfileInfo{
			{Profile: "python-web", Version: "3.11", Run: true},
			{Profile: "go-web", Version: "1.26", Run: true, Build: true},
		},
		Features:    []string{webservice.FeatureBuild, webservice.FeatureArtifactLaunch},
		WebsitePool: webServiceBuildPool,
		BuildLimits: &webservice.BuildLimits{CPUs: 2, MemoryMiB: 2048, Seconds: 600, DiskMiB: 4096},
	}, nil
}

func (r *webServiceBuildRunner) CreateBuild(_ context.Context, request webservice.BuildRequest) (webservice.Build, error) {
	r.bmu.Lock()
	defer r.bmu.Unlock()
	if build := r.builds[request.BuildID]; build != nil {
		return *build, nil
	}
	build := &webservice.Build{BuildID: request.BuildID, State: webservice.BuildWaitingSource, Steps: []webservice.BuildStepState{}}
	for _, step := range request.Steps {
		build.Steps = append(build.Steps, webservice.BuildStepState{Name: strings.Join(step.Argv, " "), Toolchain: step.Toolchain, State: "queued"})
	}
	r.builds[request.BuildID], r.requests[request.BuildID] = build, request
	return *build, nil
}

func (r *webServiceBuildRunner) PutBuildSource(_ context.Context, id string, source io.Reader) (webservice.SourceReceipt, error) {
	manifest, receipt := sha256.New(), webservice.SourceReceipt{}
	reader := tar.NewReader(source)
	for {
		header, err := reader.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return receipt, err
		}
		body, err := io.ReadAll(reader)
		if err != nil {
			return receipt, err
		}
		if header.Typeflag == tar.TypeReg {
			sum := sha256.Sum256(body)
			fmt.Fprintf(manifest, "%s\x00%d\x00%s", header.Name, len(body), hex.EncodeToString(sum[:]))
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
		return receipt, webservice.Fail(webservice.CodeBuildNotFound, "no such build")
	}
	if receipt.Digest != r.requests[id].SourceDigest {
		return receipt, webservice.Fail("SOURCE_CHANGED", "the source is not what was announced")
	}
	build.State = webservice.BuildRunning
	build.Steps[0].State, build.Steps[0].StartedAt = "running", time.Now().UTC()
	return receipt, nil
}

func (r *webServiceBuildRunner) BuildStatus(_ context.Context, id string) (webservice.Build, error) {
	r.bmu.Lock()
	defer r.bmu.Unlock()
	build := r.builds[id]
	if build == nil {
		return webservice.Build{}, webservice.Fail(webservice.CodeBuildNotFound, "no such build")
	}
	if build.State == webservice.BuildRunning {
		r.output[id] += "compiling…\n"
		build.Steps[0].LogBytes = int64(len(r.output[id]))
		if !r.hold {
			now := time.Now().UTC()
			build.State = webservice.BuildSucceeded
			for i := range build.Steps {
				build.Steps[i].State, build.Steps[i].FinishedAt = "succeeded", now
			}
			sum := sha256.Sum256([]byte(r.requests[id].SourceDigest))
			build.Artifact = &webservice.ArtifactInfo{Digest: hex.EncodeToString(sum[:]), Bytes: 1024, Files: 1, Entry: "app"}
		}
	}
	return *build, nil
}

func (r *webServiceBuildRunner) BuildLogs(_ context.Context, id string, step int, cursor string, limit int) (webservice.LogPage, error) {
	r.bmu.Lock()
	defer r.bmu.Unlock()
	build := r.builds[id]
	if build == nil || step != 0 {
		return webservice.LogPage{}, webservice.Fail("INVALID_ARGUMENT", "the build has one step")
	}
	text := r.output[id]
	from, err := strconv.Atoi(cursor)
	if cursor == "" {
		from, err = 0, nil
	}
	if err != nil || from < 0 || from > len(text) {
		return webservice.LogPage{}, webservice.Fail("INVALID_LOG_CURSOR", "no such place in this output")
	}
	to := min(from+limit, len(text))
	return webservice.LogPage{FromCursor: strconv.Itoa(from), NextCursor: strconv.Itoa(to), Text: text[from:to], EOF: to == len(text) && build.State != webservice.BuildRunning}, nil
}

func (r *webServiceBuildRunner) BuildReports(context.Context, string) ([]webservice.ReportFile, error) {
	return nil, nil
}

func (r *webServiceBuildRunner) CancelBuild(_ context.Context, id string) (webservice.Build, error) {
	r.bmu.Lock()
	defer r.bmu.Unlock()
	build := r.builds[id]
	if build == nil {
		return webservice.Build{}, webservice.Fail(webservice.CodeBuildNotFound, "no such build")
	}
	r.cancelled = append(r.cancelled, id)
	if build.State == webservice.BuildRunning || build.State == webservice.BuildWaitingSource {
		build.State = webservice.BuildCancelled
	}
	return *build, nil
}

func (r *webServiceBuildRunner) DeleteArtifact(context.Context, string, string) error { return nil }

func (r *webServiceBuildRunner) holding(hold bool) {
	r.bmu.Lock()
	r.hold = hold
	r.bmu.Unlock()
}

type webServiceBuildGateway struct{ webServiceHostGateway }

func (webServiceBuildGateway) Capabilities(context.Context) (webservice.GatewayCapabilities, error) {
	return webservice.GatewayCapabilities{WebsitePool: webServiceBuildPool, DropsWebsitePeers: true}, nil
}

func webServiceBuildHarness(t *testing.T) (*muHarness, *webservice.Manager, *webServiceBuildRunner) {
	t.Helper()
	runner := &webServiceBuildRunner{webServiceHostRunner: &webServiceHostRunner{running: map[string]bool{}}, builds: map[string]*webservice.Build{}, requests: map[string]webservice.BuildRequest{}, output: map[string]string{}}
	managed, err := webservice.NewManager(webservice.Options{Root: filepath.Join(t.TempDir(), "private-services"), Installation: "builds-test", Runner: runner, Gateway: webServiceBuildGateway{}, PollInterval: 5 * time.Millisecond, HealthInterval: 20 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = managed.Close() })
	h := newMultiuserHarness(t, func(int) (llm.Response, error) {
		t.Error("the build routes contacted the model")
		return llm.Response{}, nil
	}, func(c *Config) { c.WebServices = managed })
	return h, managed, runner
}

func webServiceBuildSpec(name string) webservice.Spec {
	return webservice.Spec{
		Name: name, ProjectRoot: "svc", Profile: "go-web", Version: "1.26", StartArgv: []string{"{{ARTIFACT}}", "--port={{PORT}}"}, HealthPath: "/health",
		Build:    []webservice.BuildStep{{Toolchain: "go", Argv: []string{"go", "build", "-o", "app", "."}}},
		Artifact: &webservice.ArtifactSpec{Include: []string{"app"}, Entry: "app"},
	}
}

func webServiceBuildProject(t *testing.T, h *muHarness, sid, version string) webservice.Scope {
	t.Helper()
	session := h.session(sid)
	project := filepath.Join(session.cwd, "svc")
	if err := os.MkdirAll(project, 0700); err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{"go.mod": "module svc\n\ngo 1.26\n", "main.go": "package main\n\nconst version = \"" + version + "\"\n\nfunc main() {}\n", "run.sh": "#!/bin/sh\n"} {
		if err := os.WriteFile(filepath.Join(project, name), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chmod(filepath.Join(project, "run.sh"), 0700); err != nil {
		t.Fatal(err)
	}
	return webservice.Scope{Owner: sessionResultOwnerKey(session.owner), Session: sid, Workspace: session.cwd}
}

// webServiceBuildNotice is what a conversation is told when a build run of one
// of its websites changes.
type webServiceBuildNotice struct {
	ServiceID string              `json:"service_id"`
	Build     webservice.BuildRun `json:"build"`
}

// buildNotices reads a conversation's events until a notice satisfies done.
func buildNotices(t *testing.T, events <-chan Event, done func(webServiceBuildNotice) bool) []webServiceBuildNotice {
	t.Helper()
	notices := []webServiceBuildNotice{}
	deadline := time.After(5 * time.Second)
	for {
		select {
		case event, open := <-events:
			if !open {
				t.Fatal("the conversation's event stream ended")
			}
			if event.Type != EvWebServiceBuildChanged {
				continue
			}
			for _, private := range []string{`"owner"`, `"workspace"`, `"session"`, `"key"`, `"order"`} {
				if strings.Contains(string(event.WebService), private) {
					t.Fatalf("a build notice carries %s: %s", private, event.WebService)
				}
			}
			var notice webServiceBuildNotice
			if err := json.Unmarshal(event.WebService, &notice); err != nil || notice.ServiceID == "" || notice.Build.ID == "" || notice.Build.ServiceID != notice.ServiceID {
				t.Fatalf("a build notice: %s %v", event.WebService, err)
			}
			notices = append(notices, notice)
			if done(notice) {
				return notices
			}
		case <-deadline:
			t.Fatalf("the build notice never came; got %d: %+v", len(notices), notices)
		}
	}
}

func webServiceBuildJSON[T any](t *testing.T, data []byte) T {
	t.Helper()
	var value T
	if err := json.Unmarshal(data, &value); err != nil {
		t.Fatalf("%s: %v", data, err)
	}
	return value
}

// The owner of a conversation can follow the builds of its websites: the
// list, one build, a step's output by cursor, and cancelling. Every change of
// a build that a viewer would show is also pushed to the conversation.
func TestWebServiceBuildsHTTPAndPush(t *testing.T) {
	h, managed, runner := webServiceBuildHarness(t)
	ctx := context.Background()
	sid := h.createAs(aliceToken)
	scope := webServiceBuildProject(t, h, sid, "v1")
	_, events, stop := h.session(sid).hub.Subscribe(-1)
	defer stop()

	runner.holding(true)
	first, err := managed.Deploy(ctx, scope, webservice.DeployOrder{OperationID: "first", Spec: webServiceBuildSpec("svc")})
	if err != nil {
		t.Fatal(err)
	}
	base := "/api/sessions/" + sid + "/web-services/" + first.ServiceID + "/builds"
	building := buildNotices(t, events, func(n webServiceBuildNotice) bool { return n.Build.State == webservice.RunBuilding })
	if building[len(building)-1].Build.ID != first.ID || building[len(building)-1].ServiceID != first.ServiceID {
		t.Fatalf("the notice of the build that runs: %+v", building[len(building)-1])
	}

	// The list and the one build.
	list := webServiceBuildJSON[struct {
		Builds []webservice.BuildRun `json:"builds"`
	}](t, websiteSettingsHTTP(t, h, aliceToken, http.MethodGet, base, nil, http.StatusOK))
	if len(list.Builds) != 1 || list.Builds[0].ID != first.ID || list.Builds[0].State != webservice.RunBuilding {
		t.Fatalf("builds: %+v", list)
	}
	one := webServiceBuildJSON[webservice.BuildRun](t, websiteSettingsHTTP(t, h, aliceToken, http.MethodGet, base+"/"+first.ID, nil, http.StatusOK))
	if one.ID != first.ID || one.OperationID != "first" || len(one.Steps) != 3 || one.Steps[1].Kind != webservice.StepBuild || one.Steps[1].State != webservice.StepRunning {
		t.Fatalf("the build: %+v", one)
	}

	// The step's output, page by page while it grows.
	time.Sleep(40 * time.Millisecond)
	page := webServiceBuildJSON[webservice.LogPage](t, websiteSettingsHTTP(t, h, aliceToken, http.MethodGet, base+"/"+first.ID+"/logs?step=1&limit_bytes=13", nil, http.StatusOK))
	if page.Text != "compiling…\n" || page.NextCursor == "" || page.EOF {
		t.Fatalf("the first page of the output: %+v", page)
	}
	next := webServiceBuildJSON[webservice.LogPage](t, websiteSettingsHTTP(t, h, aliceToken, http.MethodGet, base+"/"+first.ID+"/logs?step=1&cursor="+page.NextCursor, nil, http.StatusOK))
	if !strings.HasPrefix(next.Text, "compiling…\n") || next.FromCursor != page.NextCursor {
		t.Fatalf("the next page of the output: %+v", next)
	}
	for _, bad := range []string{"/logs", "/logs?step=x", "/logs?step=0", "/logs?step=9", "/logs?step=1&limit_bytes=99999999", "/logs?step=1&cursor=nowhere"} {
		websiteSettingsHTTP(t, h, aliceToken, http.MethodGet, base+"/"+first.ID+bad, nil, http.StatusBadRequest)
	}
	// What it did not get, as a file for "补齐…"; nothing yet.
	if list := string(websiteSettingsHTTP(t, h, aliceToken, http.MethodGet, base+"/"+first.ID+"/missing", nil, http.StatusOK)); !strings.HasPrefix(list, "# pogo-web-deps missing list: what build "+first.ID+" did not get\n# platform: linux/") || !strings.Contains(list, ", 0 lines\n") {
		t.Fatalf("the list of misses: %s", list)
	}

	// Nobody else's, and not through another conversation or another service.
	another := h.createAs(aliceToken)
	for _, denied := range []struct{ token, route string }{
		{bobToken, base},
		{bobToken, base + "/" + first.ID},
		{bobToken, base + "/" + first.ID + "/logs?step=1"},
		{bobToken, base + "/" + first.ID + "/missing"},
		{aliceToken, "/api/sessions/" + another + "/web-services/" + first.ServiceID + "/builds"},
		{aliceToken, "/api/sessions/" + another + "/web-services/" + first.ServiceID + "/builds/" + first.ID},
		{aliceToken, "/api/sessions/" + sid + "/web-services/ws_00000000000000000000000000000000/builds"},
		{aliceToken, "/api/sessions/" + sid + "/web-services/ws_00000000000000000000000000000000/builds/" + first.ID},
		{aliceToken, base + "/bld_00000000000000000000000000000000"},
		{aliceToken, base + "/not-a-build"},
	} {
		websiteSettingsHTTP(t, h, denied.token, http.MethodGet, denied.route, nil, http.StatusNotFound)
	}
	websiteSettingsHTTP(t, h, bobToken, http.MethodPost, base+"/"+first.ID+"/cancel", nil, http.StatusNotFound)
	if run, _ := managed.BuildRun(scope, first.ID); run.Over() {
		t.Fatalf("someone else's cancel reached the build: %+v", run)
	}

	// The build ends: the notices say so, and they did not follow the output.
	runner.holding(false)
	rest := buildNotices(t, events, func(n webServiceBuildNotice) bool { return n.Build.Over() })
	done := rest[len(rest)-1].Build
	if done.State != webservice.RunSucceeded || done.Result == nil || done.Generation != 1 {
		t.Fatalf("the last notice: %+v %+v", done, done.Error)
	}
	if said := len(building) + len(rest); said > 12 {
		t.Fatalf("%d notices for one build of one step: the notices follow the step's output", said)
	}
	finished := webServiceBuildJSON[webservice.BuildRun](t, websiteSettingsHTTP(t, h, aliceToken, http.MethodGet, base+"/"+first.ID, nil, http.StatusOK))
	if finished.State != webservice.RunSucceeded || finished.Steps[1].LogBytes == 0 {
		t.Fatalf("the build once it is over: %+v", finished)
	}
	last := webServiceBuildJSON[webservice.LogPage](t, websiteSettingsHTTP(t, h, aliceToken, http.MethodGet, base+"/"+first.ID+"/logs?step=1&cursor="+next.NextCursor, nil, http.StatusOK))
	if !last.EOF {
		t.Fatalf("the end of the output: %+v", last)
	}

	// A second version, cancelled by its owner over HTTP.
	webServiceBuildProject(t, h, sid, "v2")
	runner.holding(true)
	second, err := managed.Deploy(ctx, scope, webservice.DeployOrder{OperationID: "second", ServiceID: first.ServiceID, Spec: webServiceBuildSpec("svc")})
	if err != nil {
		t.Fatal(err)
	}
	buildNotices(t, events, func(n webServiceBuildNotice) bool {
		return n.Build.ID == second.ID && n.Build.State == webservice.RunBuilding
	})
	cancelled := webServiceBuildJSON[webservice.BuildRun](t, websiteSettingsHTTP(t, h, aliceToken, http.MethodPost, base+"/"+second.ID+"/cancel", nil, http.StatusOK))
	if cancelled.ID != second.ID || cancelled.State != webservice.RunCancelled {
		t.Fatalf("the cancelled build: %+v", cancelled)
	}
	buildNotices(t, events, func(n webServiceBuildNotice) bool {
		return n.Build.ID == second.ID && n.Build.State == webservice.RunCancelled
	})
	again := webServiceBuildJSON[webservice.BuildRun](t, websiteSettingsHTTP(t, h, aliceToken, http.MethodPost, base+"/"+second.ID+"/cancel", nil, http.StatusOK))
	if again.State != webservice.RunCancelled {
		t.Fatalf("cancelling twice: %+v", again)
	}
	list = webServiceBuildJSON[struct {
		Builds []webservice.BuildRun `json:"builds"`
	}](t, websiteSettingsHTTP(t, h, aliceToken, http.MethodGet, base, nil, http.StatusOK))
	if len(list.Builds) != 2 || list.Builds[0].ID != second.ID || list.Builds[1].ID != first.ID {
		t.Fatalf("builds, newest first: %+v", list)
	}
	runner.bmu.Lock()
	told := len(runner.cancelled)
	runner.bmu.Unlock()
	if told != 1 {
		t.Fatalf("the runner was told to stop %d builds", told)
	}

	// A website that is kept as a standing service takes its builds with it:
	// its conversation neither reads them nor hears of them any more.
	if _, err = managed.AdoptService(ctx, scope, first.ServiceID, "wu_kept"); err != nil {
		t.Fatal(err)
	}
	websiteSettingsHTTP(t, h, aliceToken, http.MethodGet, base, nil, http.StatusNotFound)
	websiteSettingsHTTP(t, h, aliceToken, http.MethodGet, base+"/"+first.ID, nil, http.StatusNotFound)
	runner.holding(false)
	unit := webservice.Scope{Owner: scope.Owner, Unit: "wu_kept", Session: sid, Workspace: scope.Workspace}
	third, err := managed.Deploy(ctx, unit, webservice.DeployOrder{OperationID: "third", ServiceID: first.ServiceID, Spec: webServiceBuildSpec("svc")})
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		run, err := managed.BuildRun(unit, third.ID)
		if err == nil && run.Over() {
			if run.State != webservice.RunSucceeded {
				t.Fatalf("the standing service's build: %+v %+v", run, run.Error)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the standing service's build never ended: %+v %v", run, err)
		}
		time.Sleep(5 * time.Millisecond)
	}
	// Nor is a conversation told what belongs to another account, should a
	// run ever name its ID.
	stranger := webservice.Scope{Owner: "another-account", Session: sid, Workspace: scope.Workspace}
	foreign, err := managed.Deploy(ctx, stranger, webservice.DeployOrder{OperationID: "foreign", Spec: webServiceBuildSpec("theirs")})
	if err != nil {
		t.Fatal(err)
	}
	for deadline = time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		if run, err := managed.BuildRun(stranger, foreign.ID); err == nil && run.Over() {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the other account's build never ended")
		}
	}
	for {
		select {
		case event := <-events:
			if event.Type == EvWebServiceBuildChanged {
				t.Fatalf("the conversation heard of a build that is not its own: %s", event.WebService)
			}
			continue
		case <-time.After(50 * time.Millisecond):
		}
		break
	}
}

// The end of a build is always told, also where the clock was set back while
// it ran, and once it was told nothing more is.
func TestWebServiceBuildFeedAlwaysTellsTheEnd(t *testing.T) {
	feed := &webServiceBuildFeed{last: map[string]webServiceBuildMark{}}
	now := time.Date(2026, 11, 25, 12, 0, 0, 0, time.UTC)
	run := webservice.BuildRun{ID: "bld_00000000000000000000000000000001", ServiceID: "ws_1", State: webservice.RunBuilding, UpdatedAt: now, Steps: []webservice.BuildRunStep{{Kind: webservice.StepBuild, State: webservice.StepRunning}}}
	if !feed.pass(run) {
		t.Fatal("the first word of a build was kept back")
	}
	grown := run
	grown.UpdatedAt = now.Add(time.Second)
	grown.Steps = []webservice.BuildRunStep{{Kind: webservice.StepBuild, State: webservice.StepRunning, LogBytes: 4096}}
	if feed.pass(grown) {
		t.Fatal("more output alone was told")
	}
	late := run
	late.State, late.UpdatedAt = webservice.RunQueued, now.Add(-time.Second)
	if feed.pass(late) {
		t.Fatal("an earlier state was told after a later one")
	}
	over := run
	over.State, over.UpdatedAt = webservice.RunSucceeded, now.Add(-time.Hour)
	if !feed.pass(over) {
		t.Fatal("the end of the build was kept back because the clock was set back")
	}
	again := run
	again.UpdatedAt = now.Add(time.Hour)
	if feed.pass(over) || feed.pass(again) {
		t.Fatal("something was told after the end of the build")
	}
}
