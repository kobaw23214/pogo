package webunit

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yosukeno/pogo/webservice"
)

const (
	alice = "owner-alice"
	bob   = "owner-bob"
)

// fakePlatform is a runner and a gateway that both support Web services and
// run nothing. What a program would do is scripted by the test.
type fakePlatform struct {
	mu        sync.Mutex
	running   map[string]webservice.Record
	launches  []webservice.Launch
	legacy    bool // answer capabilities like an older build
	failStart bool
	failStop  bool
	failOpen  bool
	gaveUp    bool // what runs exited again and again, and is not started again
	unhealthy func(webservice.Record) bool
	profiles  []webservice.ProfileInfo
	deleted   []string
	opened    int

	building    bool // a runner that builds
	unbuildable bool // or one that only starts what was built
	collecting  bool // and keeps the source of what has no steps
	holdBuild   bool // builds wait for this to be taken back
	builds      map[string]*fakeBuild
	results     map[string]bool // what the runner holds, by digest

	backing  bool                    // a runner that copies data
	holdData bool                    // copies wait for this to be taken back
	data     map[string]string       // what a service's data holds
	copies   map[string][]fakeBackup // of it
}

type fakeBackup struct {
	webservice.DataBackup
	content string
}

// tarred is a service's data as a tar.
func tarred(content string) []byte {
	var out bytes.Buffer
	w := tar.NewWriter(&out)
	_ = w.WriteHeader(&tar.Header{Name: "data.txt", Typeflag: tar.TypeReg, Mode: 0o644, Size: int64(len(content))})
	_, _ = io.WriteString(w, content)
	_ = w.Close()
	return out.Bytes()
}

func (r fakeRunner) copied(rec webservice.Record, id, content string) webservice.DataBackup {
	now := time.Now()
	b := fakeBackup{DataBackup: webservice.DataBackup{ID: id, Generation: rec.Generation, Files: 1, Bytes: int64(len(content)), CreatedAt: now}, content: content}
	r.copies[rec.ServiceID] = append(r.copies[rec.ServiceID], b)
	return b.DataBackup
}

func (r fakeRunner) backup(rec webservice.Record, id string) (fakeBackup, error) {
	for _, b := range r.copies[rec.ServiceID] {
		if b.ID == id {
			return b, nil
		}
	}
	return fakeBackup{}, webservice.Fail(webservice.CodeBackupNotFound, "scripted")
}

func (r fakeRunner) BackupData(ctx context.Context, rec webservice.Record, id string) (webservice.DataBackup, error) {
	for {
		r.mu.Lock()
		if !r.holdData {
			break
		}
		r.mu.Unlock()
		select {
		case <-ctx.Done():
			return webservice.DataBackup{}, ctx.Err()
		case <-time.After(5 * time.Millisecond):
		}
	}
	defer r.mu.Unlock()
	if b, err := r.backup(rec, id); err == nil {
		return b.DataBackup, nil
	}
	return r.copied(rec, id, r.data[rec.ServiceID]), nil
}

func (r fakeRunner) ReceiveDataBackup(_ context.Context, rec webservice.Record, id string, content io.Reader) (webservice.DataBackup, error) {
	in := tar.NewReader(content)
	text := ""
	for {
		h, err := in.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil || h.Typeflag != tar.TypeReg {
			return webservice.DataBackup{}, &webservice.Error{Code: webservice.CodeBackupInvalid, Message: "scripted", Details: map[string]any{"path": "data.txt"}}
		}
		data, err := io.ReadAll(in)
		if err != nil {
			return webservice.DataBackup{}, err
		}
		text = string(data)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.copied(rec, id, text), nil
}

func (r fakeRunner) DataBackups(_ context.Context, rec webservice.Record) ([]webservice.DataBackup, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := []webservice.DataBackup{}
	for _, b := range r.copies[rec.ServiceID] {
		out = append(out, b.DataBackup)
	}
	return out, nil
}

func (r fakeRunner) ReadDataBackup(_ context.Context, rec webservice.Record, id string) (io.ReadCloser, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	b, err := r.backup(rec, id)
	return io.NopCloser(bytes.NewReader(tarred(b.content))), err
}

func (r fakeRunner) RestoreData(_ context.Context, rec webservice.Record, id string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, on := r.running[rec.ServiceID]; on {
		return webservice.Fail("STOP_UNCONFIRMED", "scripted")
	}
	b, err := r.backup(rec, id)
	if err == nil {
		r.data[rec.ServiceID] = b.content
	}
	return err
}

func (r fakeRunner) DeleteDataBackup(_ context.Context, rec webservice.Record, id string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.copies[rec.ServiceID] = slices.DeleteFunc(r.copies[rec.ServiceID], func(b fakeBackup) bool { return b.ID == id })
	return nil
}

// fakeBuild is a build on the fake runner. It fails when a file of its source
// says that it does not compile, and tests of it when one says that it fails
// its test.
type fakeBuild struct {
	request webservice.BuildRequest
	state   string
	reused  bool
	source  map[string]string
	exec    map[string]bool
}

// result is what is named by the same digest whenever the same source is built.
func (b *fakeBuild) result() string {
	sum := sha256.Sum256([]byte(b.request.SourceDigest))
	return hex.EncodeToString(sum[:])
}

// says reports that a file of the source says so.
func (b *fakeBuild) says(what string) bool {
	for _, content := range b.source {
		if strings.Contains(content, what) {
			return true
		}
	}
	return false
}

func (b *fakeBuild) status() webservice.Build {
	out := webservice.Build{BuildID: b.request.BuildID, State: b.state, Reused: b.reused, Steps: []webservice.BuildStepState{}, Toolchains: map[string]string{}}
	for _, step := range b.request.Steps {
		out.Toolchains[step.Toolchain] = "sha256:image-of-" + step.Toolchain
	}
	for i := range b.request.Steps {
		step := webservice.BuildStepState{Name: fmt.Sprintf("step-%d", i+1), Toolchain: b.request.Steps[i].Toolchain, State: "running"}
		switch b.state {
		case webservice.BuildSucceeded:
			step.State = "succeeded"
		case webservice.BuildFailed:
			step.State, step.ExitCode = "failed", 1
		case webservice.BuildWaitingSource:
			step.State = "queued"
		}
		out.Steps = append(out.Steps, step)
	}
	switch b.state {
	case webservice.BuildSucceeded:
		if b.request.Purpose == webservice.PurposeArtifact {
			out.Artifact = &webservice.ArtifactInfo{Digest: b.result(), Bytes: 10, Files: len(b.source)}
			if b.request.Artifact != nil {
				out.Artifact.Entry = b.request.Artifact.Entry
			}
		}
	case webservice.BuildFailed:
		out.Error = &webservice.Error{Code: webservice.CodeBuildFailed, Message: "a step exited with 1", Details: map[string]any{"step": 0}}
	}
	return out
}

func (r fakeRunner) CreateBuild(_ context.Context, q webservice.BuildRequest) (webservice.Build, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if b := r.builds[q.BuildID]; b != nil {
		return b.status(), nil
	}
	b := &fakeBuild{request: q, state: webservice.BuildWaitingSource}
	if q.Purpose == webservice.PurposeArtifact && r.results[b.result()] {
		b.state, b.reused = webservice.BuildSucceeded, true
	}
	r.builds[q.BuildID] = b
	return b.status(), nil
}
func (r fakeRunner) PutBuildSource(_ context.Context, id string, source io.Reader) (webservice.SourceReceipt, error) {
	files, exec, size := map[string]string{}, map[string]bool{}, int64(0)
	in := tar.NewReader(source)
	for {
		h, err := in.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return webservice.SourceReceipt{}, err
		}
		if h.Typeflag == tar.TypeReg {
			data, err := io.ReadAll(in)
			if err != nil {
				return webservice.SourceReceipt{}, err
			}
			files[h.Name], exec[h.Name] = string(data), h.Mode&0o111 != 0
			size += int64(len(data))
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	b := r.builds[id]
	b.source, b.exec, b.state = files, exec, webservice.BuildRunning
	return webservice.SourceReceipt{Files: len(files), Bytes: size, Digest: b.request.SourceDigest}, nil
}
func (r fakeRunner) BuildStatus(_ context.Context, id string) (webservice.Build, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	b := r.builds[id]
	if b.state == webservice.BuildRunning && !r.holdBuild {
		b.state = webservice.BuildSucceeded
		if b.says("does not compile") || b.request.Purpose == webservice.PurposeTest && b.says("fails its test") {
			b.state = webservice.BuildFailed
		}
		if b.state == webservice.BuildSucceeded && b.request.Purpose == webservice.PurposeArtifact {
			r.results[b.result()] = true
		}
	}
	return b.status(), nil
}
func (r fakeRunner) BuildLogs(context.Context, string, int, string, int) (webservice.LogPage, error) {
	return webservice.LogPage{Text: "main.go:1: undefined\n", EOF: true}, nil
}
func (r fakeRunner) BuildReports(_ context.Context, id string) ([]webservice.ReportFile, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	b := r.builds[id]
	if b.says("does not compile") {
		return nil, nil
	}
	third := "<testcase classname=\"demo.AppTest\" name=\"answers\"/>"
	if b.says("fails its test") {
		third = "<testcase classname=\"demo.AppTest\" name=\"answers\"><failure message=\"expected 200, got 500\">at AppTest.java:12</failure></testcase>"
	}
	report := "<testsuite name=\"demo.AppTest\" tests=\"3\"><testcase classname=\"demo.AppTest\" name=\"starts\"/><testcase classname=\"demo.AppTest\" name=\"later\"><skipped/></testcase>" + third + "</testsuite>"
	return []webservice.ReportFile{{Name: "TEST-demo.xml", Data: []byte(report)}}, nil
}
func (r fakeRunner) CancelBuild(_ context.Context, id string) (webservice.Build, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	b := r.builds[id]
	if b.state == webservice.BuildRunning || b.state == webservice.BuildWaitingSource {
		b.state = webservice.BuildCancelled
	}
	return b.status(), nil
}
func (r fakeRunner) DeleteArtifact(_ context.Context, _, digest string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.results, digest)
	return nil
}

func newFakePlatform() *fakePlatform {
	return &fakePlatform{running: map[string]webservice.Record{}, builds: map[string]*fakeBuild{}, results: map[string]bool{}, data: map[string]string{}, copies: map[string][]fakeBackup{}, profiles: []webservice.ProfileInfo{
		{Profile: "python-web", Version: "3.11", Run: true, RunCommands: []string{"python3"}},
		{Profile: "node-web", Version: "24", Run: true, RunCommands: []string{"node"}},
		{Profile: "go-web", Version: "1.26", Run: true, RunCommands: []string{"{{ARTIFACT}}"}},
		{Profile: "java-web", Version: "17", Run: true, RunCommands: []string{"java"}, PortEnv: []string{"SERVER_PORT"}, DefaultPids: 384},
	}}
}

type fakeRunner struct{ *fakePlatform }
type fakeGateway struct{ *fakePlatform }

func (r fakeRunner) Preflight(context.Context) error { return nil }
func (r fakeRunner) Capabilities(context.Context) (webservice.Capabilities, error) {
	if r.legacy {
		return webservice.Capabilities{}, webservice.Fail("NOT_FOUND", "unknown action")
	}
	out := webservice.Capabilities{Profiles: slices.Clone(r.profiles), Features: []string{webservice.FeatureLoopbackNetwork, webservice.FeatureSecretsFile, webservice.FeatureRestartLoop, webservice.FeatureUsage}, WebsitePool: "10.213.0.0/16"}
	if r.backing {
		out.Features = append(out.Features, webservice.FeatureDataBackup)
	}
	if r.building {
		out.Features = append(out.Features, webservice.FeatureArtifactLaunch)
		if r.unbuildable {
			return out, nil
		}
		out.Features = append(out.Features, webservice.FeatureBuild)
		out.BuildLimits = &webservice.BuildLimits{CPUs: 1, MemoryMiB: 512, Seconds: 60, DiskMiB: 64}
		for i := range out.Profiles {
			out.Profiles[i].Build = out.Profiles[i].Build || out.Profiles[i].Profile == "go-web"
		}
		if r.collecting {
			out.Features = append(out.Features, webservice.FeatureSourceArtifact)
		}
	}
	return out, nil
}
func (r fakeRunner) Profiles(context.Context) ([]string, error) { return []string{"python-web"}, nil }
func (r fakeRunner) Start(_ context.Context, l webservice.Launch) (webservice.Instance, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.failStart {
		return webservice.Instance{}, webservice.Fail("START_FAILED", "scripted")
	}
	l.Archive = bytes.Clone(l.Archive)
	r.launches = append(r.launches, l)
	rec := l.Record
	rec.Instance = webservice.Instance{ID: rec.ServiceID, NetworkID: "net", Upstream: "10.213.0.3:8080"}
	r.running[rec.ServiceID] = rec
	return rec.Instance, nil
}
func (r fakeRunner) Inspect(_ context.Context, rec webservice.Record) (webservice.RuntimeStatus, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	current, on := r.running[rec.ServiceID]
	if on && r.gaveUp {
		return webservice.RuntimeStatus{Exists: true, GaveUp: true, Restarts: 5, Instance: current.Instance}, nil
	}
	return webservice.RuntimeStatus{Exists: on, Running: on, Instance: current.Instance, Usage: &webservice.Usage{MemoryBytes: 5 << 20, Pids: 7}}, nil
}
func (r fakeRunner) Stop(_ context.Context, rec webservice.Record) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.failStop {
		return errors.New("scripted")
	}
	delete(r.running, rec.ServiceID)
	return nil
}
func (r fakeRunner) Renew(context.Context, webservice.Record) error { return nil }
func (r fakeRunner) Logs(_ context.Context, rec webservice.Record, _ string, _ int) (webservice.LogPage, error) {
	return webservice.LogPage{Generation: rec.Generation, Text: "output of generation " + string(rune('0'+rec.Generation)), EOF: true}, nil
}
func (r fakeRunner) DeleteData(_ context.Context, rec webservice.Record) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.deleted = append(r.deleted, rec.ServiceID)
	delete(r.data, rec.ServiceID)
	delete(r.copies, rec.ServiceID)
	return nil
}

func (g fakeGateway) Preflight(context.Context) error { return nil }
func (g fakeGateway) Capabilities(context.Context) (webservice.GatewayCapabilities, error) {
	if g.legacy {
		return webservice.GatewayCapabilities{}, webservice.Fail("INVALID_REQUEST", "unknown control action")
	}
	return webservice.GatewayCapabilities{WebsitePool: "10.213.0.0/16", DropsWebsitePeers: true}, nil
}
func (g fakeGateway) Apply(context.Context, webservice.Record) error  { return nil }
func (g fakeGateway) Revoke(context.Context, webservice.Record) error { return nil }
func (g fakeGateway) Probe(_ context.Context, rec webservice.Record) (webservice.Health, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.unhealthy != nil && g.unhealthy(rec) {
		return webservice.Health{}, errors.New("scripted")
	}
	return webservice.Health{Generation: rec.Generation, CheckedAt: time.Now(), UpstreamStatus: 200, GatewayStatus: 200, Result: "passed"}, nil
}
func (g fakeGateway) Open(_ context.Context, rec webservice.Record) (webservice.Grant, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.failOpen {
		return webservice.Grant{}, webservice.Fail("GATEWAY_UNAVAILABLE", "scripted")
	}
	g.opened++
	return webservice.Grant{ServiceID: rec.ServiceID, Generation: rec.Generation, GrantID: "grant-" + rec.LeaseID, PreviewURL: "https://" + strings.ReplaceAll(rec.LeaseID, "_", "-") + ".preview.test/", ExpiresAt: time.Now().Add(time.Hour), LeaseExpiresAt: rec.LeaseExpiresAt}, nil
}
func (g fakeGateway) CloseGrant(context.Context, webservice.Record, string) error { return nil }
func (g fakeGateway) LifecycleURLs() bool                                         { return true }

// fixture is a store and a host on a real manager over the fake platform.
type fixture struct {
	t        *testing.T
	dir      string
	platform *fakePlatform
	manager  *webservice.Manager
	store    *Store
	host     *Host
	limits   Limits
	closed   bool
	wrap     func(*webservice.Manager) Services // what the host has of the manager
	readable *readable                          // the results, where they can be read
}

// realDir is a temporary directory without a link in its path, which the
// manager requires of a workspace.
func realDir(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

func newFixture(t *testing.T, change ...func(*fixture)) *fixture {
	t.Helper()
	f := &fixture{t: t, dir: realDir(t), platform: newFakePlatform()}
	for _, c := range change {
		c(f)
	}
	f.open()
	t.Cleanup(f.close)
	return f
}

func (f *fixture) options() Options {
	return Options{Dir: filepath.Join(f.dir, "units"), KeyFile: filepath.Join(f.dir, "private", "unit-secrets.key"), Limits: f.limits, LockWait: 100 * time.Millisecond}
}

func (f *fixture) open() {
	f.t.Helper()
	var err error
	if f.store, err = Open(f.options()); err != nil {
		f.t.Fatal(err)
	}
	f.manager, err = webservice.NewManager(webservice.Options{Root: filepath.Join(f.dir, "private"), Installation: "unit-test", Runner: fakeRunner{f.platform}, Gateway: fakeGateway{f.platform}, Secrets: f.store, PollInterval: 5 * time.Millisecond, HealthInterval: 15 * time.Millisecond, StartTimeout: 150 * time.Millisecond, ArtifactInterval: 20 * time.Millisecond})
	if err != nil {
		f.t.Fatal(err)
	}
	if err = f.manager.Preflight(context.Background()); err != nil {
		f.t.Fatal(err)
	}
	if f.wrap == nil {
		f.host = Serve(f.manager, f.store)
	} else {
		f.host = newHost(f.store, f.wrap(f.manager))
		hosts.Store(f.manager, f.host)
	}
	f.closed = false
}

func (f *fixture) close() {
	if f.closed {
		return
	}
	f.closed = true
	_ = f.manager.Close()
	_ = f.host.Close()
}

// reopen is a restart of the host process.
func (f *fixture) reopen() {
	f.t.Helper()
	f.close()
	f.open()
}

func ctx() context.Context { return context.Background() }

// zipped is a package with these files; a name ending in "!" is executable.
func zipped(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var out bytes.Buffer
	w := zip.NewWriter(&out)
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		path, exec := strings.CutSuffix(name, "!")
		h := &zip.FileHeader{Name: path, Method: zip.Deflate, Modified: time.Date(2026, 11, 1, 12, 30, 0, 0, time.UTC)}
		h.SetMode(0o644)
		if exec {
			h.SetMode(0o755)
		}
		entry, err := w.CreateHeader(h)
		if err == nil {
			_, err = io.WriteString(entry, files[name])
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

// unzipped is what a package holds: content by path, and which are executable.
func unzipped(t *testing.T, data []byte) (map[string]string, map[string]bool) {
	t.Helper()
	r, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	files, exec := map[string]string{}, map[string]bool{}
	for _, f := range r.File {
		in, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		content, err := io.ReadAll(in)
		if err != nil {
			t.Fatal(err)
		}
		_ = in.Close()
		files[f.Name] = string(content)
		exec[f.Name] = f.Mode()&0o111 != 0
	}
	return files, exec
}

const plainManifest = `{
  "schema": 1,
  "name": "demo",
  "profile": "python-web",
  "version": "3.11",
  "start": ["python3", "app.py"],
  "health": "/health",
  "env": [{"name": "APP_MODE", "value": "demo"}, {"name": "API_TOKEN", "secret": true}]
}
`

func plainProject() map[string]string {
	return map[string]string{
		ManifestFile:  plainManifest,
		"app.py":      "print('hello')\n",
		"lib/util.py": "VALUE = 1\n",
		"run.sh!":     "#!/bin/sh\nexec python3 app.py\n",
		"资料/说明.txt":   "中文的文件名\n",
	}
}

// merged is a project with some files changed; an empty value takes one out.
func merged(project map[string]string, changes map[string]string) map[string]string {
	out := map[string]string{}
	for name, content := range project {
		out[name] = content
	}
	for name, content := range changes {
		if content == "" {
			delete(out, name)
		} else {
			out[name] = content
		}
	}
	return out
}

func (f *fixture) check(owner string, data []byte) *Import {
	f.t.Helper()
	imp, err := f.host.Check(ctx(), owner, Upload{Agent: "agent-1", Content: bytes.NewReader(data)})
	if err != nil {
		f.t.Fatalf("check: %v", err)
	}
	return imp
}

func (f *fixture) imported(owner string, files map[string]string, start bool) Confirmed {
	f.t.Helper()
	imp := f.check(owner, zipped(f.t, files))
	out, err := f.host.Confirm(ctx(), owner, Confirmation{Token: imp.Token, Mode: imp.Mode, Name: "演示", By: "alice"}, start)
	if err != nil {
		f.t.Fatalf("confirm: %v", err)
	}
	return out
}

func (f *fixture) export(owner, id string, version int) []byte {
	f.t.Helper()
	p, err := f.host.Export(ctx(), owner, id, KindSource, version, "alice")
	if err != nil {
		f.t.Fatalf("export: %v", err)
	}
	var out bytes.Buffer
	if err = p.WriteTo(ctx(), &out); err != nil {
		f.t.Fatalf("export: %v", err)
	}
	return out.Bytes()
}

// wait polls a unit until it is as wanted.
func (f *fixture) wait(id string, what string, done func(View) bool) View {
	f.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	var v View
	var err error
	for time.Now().Before(deadline) {
		if v, err = f.host.View(ctx(), alice, id); err == nil && done(v) {
			return v
		}
		time.Sleep(5 * time.Millisecond)
	}
	data, _ := json.Marshal(v)
	f.t.Fatalf("waiting for %s: %s %v", what, data, err)
	return View{}
}

// set changes what the platform does.
func (f *fixture) set(change func(*fakePlatform)) {
	f.platform.mu.Lock()
	defer f.platform.mu.Unlock()
	change(f.platform)
}

func (f *fixture) ready(id string) View {
	f.t.Helper()
	return f.wait(id, "ready", func(v View) bool { return v.State == "ready" && v.Activation == nil })
}

// edited makes a unit's next version in the panel.
func (f *fixture) edited(id string, base int, files map[string]string) {
	f.t.Helper()
	edit := Edit{Base: base, By: "alice"}
	for _, name := range slices.Sorted(maps.Keys(files)) {
		if files[name] == "" {
			edit.Delete = append(edit.Delete, name)
		} else {
			edit.Put = append(edit.Put, EditedFile{Path: name, Content: []byte(files[name])})
		}
	}
	if _, err := f.host.Edit(ctx(), alice, id, edit); err != nil {
		f.t.Fatal(err)
	}
}

// numbers are the versions of a unit, newest first.
func (f *fixture) numbers(id string) string {
	f.t.Helper()
	_, versions, err := f.host.Versions(ctx(), alice, id)
	if err != nil {
		f.t.Fatal(err)
	}
	out := []int{}
	for _, v := range versions {
		out = append(out, v.Number)
	}
	return fmt.Sprint(out)
}

// keepsOf is what is kept of each version of a unit, newest first: "6:files 5:record".
func (f *fixture) keepsOf(id string) string {
	f.t.Helper()
	_, history, err := f.host.History(ctx(), alice, id)
	if err != nil {
		f.t.Fatal(err)
	}
	out := []string{}
	for _, e := range history {
		out = append(out, fmt.Sprintf("%d:%s", e.Number, e.Keeps))
	}
	return strings.Join(out, " ")
}

func code(err error) string {
	var e *webservice.Error
	if errors.As(err, &e) {
		return e.Code
	}
	return ""
}

func wantCode(t *testing.T, err error, want string) {
	t.Helper()
	if code(err) != want {
		t.Fatalf("want %s, got %v", want, err)
	}
}

// problems lists the reasons of a refused package.
func problemsOf(err error) []Problem {
	var e *webservice.Error
	if errors.As(err, &e) {
		problems, _ := e.Details["problems"].([]Problem)
		return problems
	}
	return nil
}

// launched is the source a generation was started from, by path.
func (f *fixture) launched(n int) map[string]string {
	f.t.Helper()
	f.platform.mu.Lock()
	defer f.platform.mu.Unlock()
	if n >= len(f.platform.launches) {
		f.t.Fatalf("there were %d launches", len(f.platform.launches))
	}
	return untar(f.t, f.platform.launches[n].Archive)
}

func (f *fixture) launchCount() int {
	f.platform.mu.Lock()
	defer f.platform.mu.Unlock()
	return len(f.platform.launches)
}

func (f *fixture) lastLaunch() webservice.Launch {
	f.t.Helper()
	f.platform.mu.Lock()
	defer f.platform.mu.Unlock()
	if len(f.platform.launches) == 0 {
		f.t.Fatal("nothing was launched")
	}
	return f.platform.launches[len(f.platform.launches)-1]
}

// everything reads every file under a directory, for searching.
func everything(t *testing.T, dir string) []byte {
	t.Helper()
	var all []byte
	err := filepath.WalkDir(dir, func(name string, d os.DirEntry, err error) error {
		if errors.Is(err, os.ErrNotExist) {
			return nil // a directory that was being removed
		}
		if err != nil || d.IsDir() {
			return err
		}
		data, err := os.ReadFile(name)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		all = append(append(all, data...), '\n')
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return all
}
