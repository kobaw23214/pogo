package webservice

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// rpcBuilder answers what it was told to, and remembers what it was asked.
type rpcBuilder struct {
	rpcTestRunner
	mu     sync.Mutex
	asked  []string
	source []byte
	refuse error // of a source, after its first bytes
	block  chan struct{}
}

func (b *rpcBuilder) ask(what ...any) {
	data, _ := json.Marshal(what)
	b.mu.Lock()
	defer b.mu.Unlock()
	b.asked = append(b.asked, string(data))
}

var rpcBuild = Build{BuildID: "bld_1", State: BuildFailed, Step: 1, Steps: []BuildStepState{{Name: "go build", Toolchain: "go", State: BuildFailed, ExitCode: 2, LogBytes: 5}},
	Error: &Error{Code: CodeBuildLimitExceeded, Message: "memory", Details: map[string]any{"limit": "memory"}}, Toolchains: map[string]string{"go": "sha256:1"}}

func (b *rpcBuilder) CreateBuild(_ context.Context, req BuildRequest) (Build, error) {
	b.ask("create", req)
	return rpcBuild, b.err
}
func (b *rpcBuilder) PutBuildSource(_ context.Context, id string, source io.Reader) (SourceReceipt, error) {
	b.ask("source", id)
	if b.block != nil {
		<-b.block
	}
	if b.refuse != nil {
		_, _ = io.ReadFull(source, make([]byte, 10))
		return SourceReceipt{}, b.refuse
	}
	data, err := io.ReadAll(source)
	b.mu.Lock()
	b.source = data
	b.mu.Unlock()
	return SourceReceipt{Files: 3, Bytes: int64(len(data)), Digest: "d"}, errors.Join(err, b.err)
}
func (b *rpcBuilder) BuildStatus(_ context.Context, id string) (Build, error) {
	b.ask("status", id)
	return rpcBuild, b.err
}
func (b *rpcBuilder) BuildLogs(_ context.Context, id string, step int, cursor string, limit int) (LogPage, error) {
	b.ask("logs", id, step, cursor, limit)
	return LogPage{Text: "日志\n", NextCursor: "n", EOF: true}, b.err
}
func (b *rpcBuilder) BuildReports(_ context.Context, id string) ([]ReportFile, error) {
	b.ask("reports", id)
	// As much as there can be: JSON writes six bytes for each of these letters.
	reports := []ReportFile{{Step: 1, Name: "a.xml", Data: bytes.Repeat([]byte{0xff}, maxReportBytes)}}
	for len(reports) < maxReportFiles {
		reports = append(reports, ReportFile{Step: 1, Name: strings.Repeat("<", maxReportName)})
	}
	return reports, b.err
}
func (b *rpcBuilder) CancelBuild(_ context.Context, id string) (Build, error) {
	b.ask("cancel", id)
	return rpcBuild, b.err
}
func (b *rpcBuilder) ListArtifacts(_ context.Context, owner, cursor string, limit int) ([]StoredArtifact, string, error) {
	b.ask("list", owner, cursor, limit)
	page := []StoredArtifact{}
	for i := range limit { // as many as there can be, of owners as long as they may be
		page = append(page, StoredArtifact{Owner: strings.Repeat("<", 1024), Digest: digestID(fmt.Sprint(i)), Bytes: 1 << 40, Files: 7, CreatedAt: entryTime})
	}
	return page, "more", b.err
}
func (b *rpcBuilder) DeleteArtifact(_ context.Context, owner, digest string) error {
	b.ask("delete", owner, digest)
	return b.err
}

func buildRPC(t *testing.T, runner Runner) (*RunnerRPCClient, *httptest.Server, string) {
	t.Helper()
	token := strings.Repeat("f", 32)
	server := httptest.NewServer(NewRunnerRPCHandler(runner, token))
	t.Cleanup(server.Close)
	client, err := NewRunnerRPCClient(server.URL, token)
	if err != nil {
		t.Fatal(err)
	}
	return client, server, token
}

func TestRunnerRPCCarriesBuilds(t *testing.T) {
	backend := &rpcBuilder{}
	client, _, _ := buildRPC(t, backend)
	ctx := context.Background()
	req := buildRequestOf(nil)
	for name, call := range map[string]func() (Build, error){
		"create": func() (Build, error) { return client.CreateBuild(ctx, req) },
		"status": func() (Build, error) { return client.BuildStatus(ctx, "bld_1") },
		"cancel": func() (Build, error) { return client.CancelBuild(ctx, "bld_1") },
	} {
		build, err := call()
		if err != nil || mustJSON(t, build) != mustJSON(t, rpcBuild) {
			t.Errorf("%s: %s %v", name, mustJSON(t, build), err)
		}
	}
	page, err := client.BuildLogs(ctx, "bld_1", 2, "cursor", 123)
	if err != nil || page.Text != "日志\n" || page.NextCursor != "n" || !page.EOF {
		t.Errorf("%+v %v", page, err)
	}
	reports, err := client.BuildReports(ctx, "bld_1")
	if err != nil || len(reports) != maxReportFiles || len(reports[0].Data) != maxReportBytes || reports[0].Step != 1 || len(reports[1].Name) != maxReportName {
		t.Errorf("%d reports, %v", len(reports), err)
	}
	if err := client.DeleteArtifact(ctx, "owner", "digest"); err != nil {
		t.Error(err)
	}
	for _, limit := range []int{0, 2, maxArtifactPage} {
		page, next, err := client.ListArtifacts(ctx, "", "from here", limit)
		if err != nil || page == nil || len(page) != limit || next != "more" || limit > 0 && page[0] != (StoredArtifact{Owner: strings.Repeat("<", 1024), Digest: digestID("0"), Bytes: 1 << 40, Files: 7, CreatedAt: entryTime}) {
			t.Errorf("%d of %d, %q %v", len(page), limit, next, err)
		}
	}
	// Streamed: a reader that cannot be asked for its length.
	source := bytes.Repeat([]byte("0123456789abcdef"), 3<<20/16)
	receipt, err := client.PutBuildSource(ctx, "bld_1", io.MultiReader(bytes.NewReader(source)))
	if err != nil || receipt != (SourceReceipt{Files: 3, Bytes: int64(len(source)), Digest: "d"}) || !bytes.Equal(backend.source, source) {
		t.Errorf("%+v %v", receipt, err)
	}
	want := []string{`["create",` + mustJSON(t, req) + `]`, `["status","bld_1"]`, `["cancel","bld_1"]`, `["logs","bld_1",2,"cursor",123]`, `["reports","bld_1"]`, `["delete","owner","digest"]`, `["source","bld_1"]`, `["list","","from here",0]`, `["list","","from here",2]`, `["list","","from here",1000]`}
	slices.Sort(want)
	got := slices.Sorted(slices.Values(backend.asked))
	if !slices.Equal(got, want) {
		t.Errorf("asked %v", got)
	}
	// The path is an argument like any other.
	if _, err := client.PutBuildSource(ctx, "../a?b#c", strings.NewReader("x")); err != nil || backend.asked[len(backend.asked)-1] != `["source","../a?b#c"]` {
		t.Errorf("%v %v", backend.asked[len(backend.asked)-1], err)
	}
}

// The bodies that the contract names, as another client would write them.
func TestRunnerRPCBuildBodies(t *testing.T) {
	backend := &rpcBuilder{}
	_, server, token := buildRPC(t, backend)
	post := func(action, body string) (int, string) {
		t.Helper()
		req, _ := http.NewRequest("POST", server.URL+"/v1/runner/"+action, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		data, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(data)
	}
	for action, body := range map[string]string{
		"build-create":    `{"build":` + mustJSON(t, buildRequestOf(nil)) + `}`,
		"build-status":    `{"build_id":"bld_1"}`,
		"build-logs":      `{"build_id":"bld_1","step":0,"cursor":"","limit":65536}`,
		"build-reports":   `{"build_id":"bld_1"}`,
		"build-cancel":    `{"build_id":"bld_1"}`,
		"artifact-delete": `{"owner":"o","digest":"d"}`,
		"artifact-list":   `{"owner":"o","cursor":"c","limit":1}`,
	} {
		if status, text := post(action, body); status != 200 || !strings.HasPrefix(text, `{"result":`) {
			t.Errorf("%s: %d %.200s", action, status, text)
		}
		if status, _ := post(action, `{"unknown":1}`); status != 400 {
			t.Errorf("%s: unknown field: %d", action, status)
		}
	}
	if _, text := post("artifact-list", `{}`); text != `{"result":{"artifacts":[],"next":"more"}}`+"\n" {
		t.Errorf("%s", text)
	}
	if status, text := post("build-create", `{}`); status != 409 || !strings.Contains(text, "INVALID_REQUEST") {
		t.Errorf("no build: %d %s", status, text)
	}
	if status, _ := post("build-source/bld_1", `x`); status != 404 {
		t.Errorf("a source that is posted: %d", status)
	}
	backend.err = Fail(CodeBuildNotFound, "none")
	if status, text := post("build-status", `{"build_id":"x"}`); status != 409 || !strings.Contains(text, "BUILD_NOT_FOUND") {
		t.Errorf("%d %s", status, text)
	}
	backend.err = errors.New("docker socket path")
	if status, text := post("build-status", `{"build_id":"x"}`); status != 409 || !strings.Contains(text, "RUNNER_UNAVAILABLE") || strings.Contains(text, "socket") {
		t.Errorf("%d %s", status, text)
	}
}

func TestRunnerRPCBuildSourceIsGuarded(t *testing.T) {
	backend := &rpcBuilder{}
	client, server, token := buildRPC(t, backend)
	put := func(auth, kind string) int {
		t.Helper()
		req, _ := http.NewRequest("PUT", server.URL+"/v1/runner/build-source/bld_1", strings.NewReader("tar"))
		req.Header.Set("Authorization", auth)
		req.Header.Set("Content-Type", kind)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res.StatusCode
	}
	if put("", "application/x-tar") != 401 || put("Bearer wrong", "application/x-tar") != 401 || put("Bearer "+token, "application/json") != 400 || len(backend.asked) != 0 {
		t.Errorf("%v", backend.asked)
	}
	if put("Bearer "+token, "application/x-tar") != 200 {
		t.Error("refused")
	}
	// A refusal arrives although the sender has much more to send.
	backend.refuse = Fail("INVALID_PROJECT_ROOT", "link")
	_, err := client.PutBuildSource(context.Background(), "bld_1", io.LimitReader(endless{}, 64<<20))
	requireCode(t, err, "INVALID_PROJECT_ROOT")
	// Not more at once than there is room for; the others still get through.
	backend.refuse, backend.block = nil, make(chan struct{})
	before := len(backend.asked)
	var wait sync.WaitGroup
	for range 4 {
		wait.Add(1)
		go func() {
			defer wait.Done()
			if _, err := client.PutBuildSource(context.Background(), "bld_1", strings.NewReader("tar")); err != nil {
				t.Error(err)
			}
		}()
	}
	soon(t, "all there", func() bool { backend.mu.Lock(); defer backend.mu.Unlock(); return len(backend.asked) == before+4 })
	_, err = client.PutBuildSource(context.Background(), "bld_1", strings.NewReader("tar"))
	requireCode(t, err, "RUNNER_CAPACITY")
	if _, err := client.BuildStatus(context.Background(), "bld_1"); err != nil {
		t.Error(err)
	}
	close(backend.block)
	wait.Wait()
	// What is wrong with the source itself is the caller's to know.
	changed := Fail("SOURCE_CHANGED", "project file changed while reading")
	backend.block = nil
	if _, err = client.PutBuildSource(context.Background(), "bld_1", io.MultiReader(strings.NewReader("tar"), failingReader{changed})); !errors.Is(err, changed) {
		t.Errorf("%v", err)
	}
	// A source that does not go on does not hold the caller.
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	reading, writing := io.Pipe()
	defer writing.Close()
	_, err = client.PutBuildSource(ctx, "bld_1", reading)
	requireCode(t, err, "RUNNER_UNAVAILABLE")
}

type failingReader struct{ err error }

func (r failingReader) Read([]byte) (int, error) { return 0, r.err }

type endless struct{}

func (endless) Read(p []byte) (int, error) { return len(p), nil }

// A runner that does not build answers like one that has never heard of it.
func TestRunnerRPCWithoutBuilds(t *testing.T) {
	client, _, _ := buildRPC(t, &rpcTestRunner{})
	ctx := context.Background()
	for name, call := range map[string]func() error{
		"create":  func() error { _, err := client.CreateBuild(ctx, BuildRequest{}); return err },
		"source":  func() error { _, err := client.PutBuildSource(ctx, "x", strings.NewReader("y")); return err },
		"status":  func() error { _, err := client.BuildStatus(ctx, "x"); return err },
		"logs":    func() error { _, err := client.BuildLogs(ctx, "x", 0, "", 0); return err },
		"reports": func() error { _, err := client.BuildReports(ctx, "x"); return err },
		"cancel":  func() error { _, err := client.CancelBuild(ctx, "x"); return err },
		"delete":  func() error { return client.DeleteArtifact(ctx, "x", "y") },
		"list":    func() error { _, _, err := client.ListArtifacts(ctx, "x", "", 0); return err },
	} {
		var typed *Error
		if err := call(); !errors.As(err, &typed) || typed.Code != "NOT_FOUND" {
			t.Errorf("%s: %v", name, err)
		}
	}
	// Nor does one that builds have to list what it has.
	backend := &rpcBuilder{}
	client, _, _ = buildRPC(t, struct {
		Runner
		Builder
	}{backend, backend})
	if _, err := client.BuildStatus(ctx, "x"); err != nil {
		t.Error(err)
	}
	_, _, err := client.ListArtifacts(ctx, "x", "", 0)
	requireCode(t, err, "NOT_FOUND")
}

// What was sent before builds is sent as it was.
func TestRunnerRPCLeavesOlderRequestsAsTheyWere(t *testing.T) {
	var body string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, _ := io.ReadAll(r.Body)
		body = string(data)
		_, _ = io.WriteString(w, `{"result":{}}`)
	}))
	defer server.Close()
	client, _ := NewRunnerRPCClient(server.URL, strings.Repeat("g", 32))
	rec := runnerRecord()
	_, _ = client.Logs(context.Background(), rec, "c", 5)
	if want := `{"record":` + mustJSON(t, rec) + `,"cursor":"c","limit":5}`; body != want {
		t.Errorf("%s\n%s", body, want)
	}
	_, _ = client.Start(context.Background(), Launch{Record: rec, Archive: []byte("a")})
	if want := `{"record":` + mustJSON(t, Record{}) + `,"launch":` + mustJSON(t, Launch{Record: rec, Archive: []byte("a")}) + `}`; body != want {
		t.Errorf("%s\n%s", body, want)
	}
}

// The whole way, through the wire.
func TestRunnerRPCBuildsForReal(t *testing.T) {
	r, _ := newFakeBuilds(t, nil)
	client, _, _ := buildRPC(t, r)
	ctx := context.Background()
	req := buildRequestOf(nil)
	build, err := client.CreateBuild(ctx, req)
	if err != nil || build.State != BuildWaitingSource {
		t.Fatalf("%s %v", mustJSON(t, build), err)
	}
	_, err = client.PutBuildSource(ctx, req.BuildID, bytes.NewReader(entriesTar(t, append(slices.Clone(builtSource), tarFile("../x", "y"))...)))
	requireCode(t, err, "INVALID_PROJECT_ROOT")
	receipt, err := client.PutBuildSource(ctx, req.BuildID, bytes.NewReader(entriesTar(t, builtSource...)))
	if err != nil || receipt.Files != 2 {
		t.Fatalf("%+v %v", receipt, err)
	}
	soon(t, "over", func() bool {
		build, err = client.BuildStatus(ctx, req.BuildID)
		return err != nil || buildOver(build.State)
	})
	if err != nil || build.State != BuildSucceeded || build.Artifact == nil {
		t.Fatalf("%s %v", mustJSON(t, build), err)
	}
	page, err := client.BuildLogs(ctx, req.BuildID, 0, "", 0)
	if err != nil || !strings.HasPrefix(page.Text, "go build -o app .\npogo: kept 3 files") {
		t.Fatalf("%+v %v", page, err)
	}
	rec := artifactRecord(build, nil)
	if _, err := client.Start(ctx, Launch{Record: rec}); err != nil {
		t.Fatal(err)
	}
	if err := client.DeleteArtifact(ctx, "owner-one", build.Artifact.Digest); err != nil {
		t.Fatal(err)
	}
	rec.Generation = 2
	_, err = client.Start(ctx, Launch{Record: rec})
	requireCode(t, err, "ARTIFACT_INVALID")
}
