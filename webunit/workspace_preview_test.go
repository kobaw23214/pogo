package webunit

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yosukeno/pogo/webservice"
)

// Exercise the real host, store, working-copy binding, and scheduler. Only
// the runtime's eventual build result is controlled by the test.
const syntheticPreviewSecret = "sample-preview-value-for-tests"

type previewFixtureRuntime struct {
	Services
	mu     sync.Mutex
	leases map[string]*webservice.PreviewRuntimeStatus
	builds chan previewFixtureBuild
}
type previewFixtureBuild struct {
	source string
	scope  webservice.Scope
	spec   webservice.Spec
	result chan bool
}

func (f *previewFixtureRuntime) Capabilities() webservice.CapabilityView {
	v := f.Services.Capabilities()
	v.Features = append(append([]string(nil), v.Features...), webservice.FeatureWorkspacePreview)
	return v
}
func (f *previewFixtureRuntime) ReserveWorkspacePreview(_ context.Context, owner, id string, expiry time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if seat := f.leases[id]; seat != nil {
		seat.ExpiresAt = expiry
		return nil
	}
	if len(f.leases) > 0 {
		return webservice.Fail("QUOTA_EXCEEDED", "one preview per fixture")
	}
	f.leases[id] = &webservice.PreviewRuntimeStatus{ExpiresAt: expiry}
	return nil
}
func (f *previewFixtureRuntime) WorkspacePreviewRuntime(owner, id string) (webservice.PreviewRuntimeStatus, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if p := f.leases[id]; p != nil {
		return *p, nil
	}
	return webservice.PreviewRuntimeStatus{}, notFound()
}
func (f *previewFixtureRuntime) StopWorkspacePreview(_ context.Context, owner, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.leases, id)
	return nil
}
func (f *previewFixtureRuntime) BuildWorkspacePreview(ctx context.Context, s webservice.Scope, id string, spec webservice.Spec, op string) (webservice.BuildRun, error) {
	f.mu.Lock()
	seat := f.leases[id]
	if seat != nil {
		seat.BuildID = op
	}
	f.mu.Unlock()
	if seat == nil {
		return webservice.BuildRun{}, notFound()
	}
	body, err := os.ReadFile(filepath.Join(s.Workspace, spec.ProjectRoot, "app.py"))
	if err != nil {
		return webservice.BuildRun{}, err
	}
	ch := previewFixtureBuild{source: string(body), scope: s, spec: spec, result: make(chan bool, 1)}
	select {
	case f.builds <- ch:
	case <-ctx.Done():
		return webservice.BuildRun{}, ctx.Err()
	}
	select {
	case <-ctx.Done():
		return webservice.BuildRun{}, ctx.Err()
	case ok := <-ch.result:
		if !ok {
			excerpt := "\x1b[31m/workspace/src/main.go:24:7: undefined: brokenName\x1b[0m\ncontext: " + syntheticPreviewSecret + "\nprivate path: /private/tmp/compiler-internal/work/cache\n"
			return webservice.BuildRun{ID: op, State: webservice.RunFailed, Excerpt: excerpt, Steps: []webservice.BuildRunStep{{State: webservice.RunFailed, ExitCode: 26}}}, webservice.Fail(webservice.CodeBuildFailed, "private source string from the compiler")
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.leases[id] != seat {
		return webservice.BuildRun{}, notFound()
	}
	seat.CurrentServiceID = "ws_" + op
	return webservice.BuildRun{ID: op, State: webservice.RunSucceeded}, nil
}
func newPreviewFixture(t *testing.T) (*fixture, *previewFixtureRuntime) {
	platform := &previewFixtureRuntime{leases: map[string]*webservice.PreviewRuntimeStatus{}, builds: make(chan previewFixtureBuild, 5)}
	f := newFixture(t, func(f *fixture) {
		f.wrap = func(m *webservice.Manager) Services { platform.Services = m; return platform }
	})
	return f, platform
}
func nextPreviewBuild(t *testing.T, p *previewFixtureRuntime) previewFixtureBuild {
	t.Helper()
	select {
	case b := <-p.builds:
		return b
	case <-time.After(8 * time.Second):
		t.Fatal("preview did not pick up the source")
		return previewFixtureBuild{}
	}
}
func awaitPreview(t *testing.T, condition func() bool) {
	t.Helper()
	until := time.Now().Add(8 * time.Second)
	for !condition() {
		if time.Now().After(until) {
			t.Fatal("preview did not reach the requested state")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestWorkspacePreviewUsesSharedCopyAndKeepsHealthyGeneration(t *testing.T) {
	f, rt := newPreviewFixture(t)
	u := f.imported(alice, plainProject(), false).Unit
	if _, err := f.host.SetSecret(ctx(), alice, u.ID, "API_TOKEN", syntheticPreviewSecret, "owner"); err != nil {
		t.Fatal("fixture could not set test value")
	}
	formalValue := "formal-only"
	if _, err := f.host.SetConfig(ctx(), alice, u.ID, ConfigPatch{Env: map[string]*string{"APP_MODE": &formalValue}, Later: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.host.SetEditors(ctx(), alice, u.ID, 0, []string{"bob-first"}, "alice"); err != nil {
		t.Fatal(err)
	}
	account := WithWorkspaceAccount(ctx(), bob, "bob-first")
	d := f.desk("edit")
	d.work.Owner = bob
	copy, err := f.host.OpenWorkspace(account, d.next(), u.ID, "")
	if err != nil || !copy.CanPreview {
		t.Fatal(copy, err)
	}
	first := d.next()
	v, err := f.host.OpenWorkspacePreview(account, first, u.ID, copy.ProjectRoot)
	if err != nil || v.PreviewID == "" || v.Ready || v.State != "queued" {
		t.Fatal(v, err)
	}
	other := d.next()
	other.Session = "another"
	repeated, err := f.host.OpenWorkspacePreview(account, other, u.ID, copy.ProjectRoot)
	if err != nil || repeated.PreviewID != v.PreviewID {
		t.Fatal(repeated, err)
	}
	id := v.PreviewID
	b := nextPreviewBuild(t, rt)
	if b.scope.Owner != bob || b.scope.Session != id || b.scope.Unit != "" || len(b.spec.Secrets) > 0 || !slices.Equal(b.spec.Env, []webservice.EnvVar{{Name: "APP_MODE", Value: "demo"}}) || b.source != plainProject()["app.py"] {
		t.Fatal(b.scope, b.spec, b.source)
	}
	// Several saves while the previous candidate is in flight.
	for n := 1; n <= 4; n++ {
		d.write(copy.ProjectRoot, map[string]string{"app.py": fmt.Sprintf("version %d", n)})
	}
	select {
	case <-rt.builds:
		t.Fatal("two candidates started in parallel")
	case <-time.After(2 * previewPoll):
	}
	b.result <- true
	b = nextPreviewBuild(t, rt)
	if b.source != "version 4" {
		t.Fatalf("built an obsolete queued edit: %s", b.source)
	}
	running, err := f.host.AuthorizeWorkspacePreview(ctx(), alice, id, false)
	if err != nil || !running.Ready || running.Generation != 1 {
		t.Fatal(running, err)
	}
	if _, err = f.host.AuthorizeWorkspacePreview(ctx(), "third", id, true); codeOf(err) != CodeNotFound {
		t.Fatal(err)
	}
	b.result <- false
	awaitPreview(t, func() bool {
		v, err = f.host.WorkspacePreview(account, d.work, u.ID, copy.ProjectRoot)
		return err == nil && v.State == "failed"
	})
	if !v.Ready || v.Generation != 1 || v.CurrentServiceID != running.CurrentServiceID || v.Error == nil || !strings.Contains(v.Error.Message, "exit 26") || strings.Contains(column(v), "private source") {
		t.Fatal(v)
	}
	excerpt, _ := v.Error.Details["excerpt"].(string)
	if !strings.Contains(excerpt, "main.go:24:7: undefined: brokenName") || !strings.Contains(excerpt, "••••••") || strings.Contains(excerpt, syntheticPreviewSecret) || strings.Contains(excerpt, "/") || strings.Contains(excerpt, "\x1b") {
		t.Fatal("public diagnostic lost source location or contained private information")
	}
	stored, err := f.host.previewByID(ctx(), id)
	if err != nil || strings.Contains(stored.failure, syntheticPreviewSecret) || strings.Contains(stored.failure, "compiler-internal") {
		t.Fatal("an unfiltered diagnostic reached durable storage")
	}
	permit, err := f.host.AuthorizeWorkspacePreview(ctx(), alice, id, false)
	if err != nil || !permit.Ready || permit.Error != nil && len(permit.Error.Details) != 0 {
		t.Fatal("authorization response included compiler output")
	}
	// A secret set after the build is protected when the saved diagnostic
	// is read again. A missing key omits it without hiding live state.
	if _, err = f.host.SetSecret(ctx(), alice, u.ID, "OTHER_VALUE", "brokenName", "owner"); err != nil {
		t.Fatal("fixture could not rotate test value")
	}
	v, err = f.host.WorkspacePreview(account, d.work, u.ID, copy.ProjectRoot)
	if err != nil || strings.Contains(column(v.Error), "brokenName") {
		t.Fatal("newly configured test value leaked")
	}
	if _, err = f.store.db.Exec("UPDATE secrets SET key_id='fixture-lost-key' WHERE unit=?", u.ID); err != nil {
		t.Fatal(err)
	}
	v, err = f.host.WorkspacePreview(account, d.work, u.ID, copy.ProjectRoot)
	if err != nil || !v.Ready || v.Error == nil || len(v.Error.Details) != 0 {
		t.Fatal("could not safely redact; diagnostic must be omitted")
	}
	if f.unit(u.ID).Current != 1 || f.numbers(u.ID) != "[1]" {
		t.Fatal("a preview changed the saved service")
	}
	if _, err = f.host.SetEditors(ctx(), alice, u.ID, 1, nil, "alice"); err != nil {
		t.Fatal(err)
	}
	for _, user := range []string{alice, bob} {
		if _, err = f.host.AuthorizeWorkspacePreview(account, user, id, true); codeOf(err) != CodeNotFound {
			t.Fatalf("served revoked copy to %s: %v", user, err)
		}
	}
	awaitPreview(t, func() bool { _, err := rt.WorkspacePreviewRuntime(bob, id); return codeOf(err) == CodeNotFound })
	if _, err := os.Stat(d.path(copy.ProjectRoot + "/app.py")); err != nil {
		t.Fatal("deleted editor files", err)
	}
}

func TestWorkspacePreviewLeaseRestartAndCleanup(t *testing.T) {
	f, rt := newPreviewFixture(t)
	unit := f.imported(alice, plainProject(), false).Unit
	d := f.desk("preview")
	copy, err := f.host.OpenWorkspace(ctx(), d.next(), unit.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	v, err := f.host.OpenWorkspacePreview(ctx(), d.next(), unit.ID, copy.ProjectRoot)
	if err != nil {
		t.Fatal(err)
	}
	id := v.PreviewID
	nextPreviewBuild(t, rt).result <- true
	awaitPreview(t, func() bool {
		v, err = f.host.WorkspacePreview(ctx(), d.work, unit.ID, copy.ProjectRoot)
		return err == nil && v.Generation == 1 && v.Ready
	})
	// Remove only the fake runtime, just as a process can come up with a
	// missing candidate after a crash. Its registered copy keeps its address.
	f.close()
	_ = rt.StopWorkspacePreview(ctx(), alice, id)
	f.open()
	nextPreviewBuild(t, rt).result <- true
	awaitPreview(t, func() bool {
		v, err = f.host.WorkspacePreview(ctx(), d.work, unit.ID, copy.ProjectRoot)
		return err == nil && v.Generation == 2 && v.PreviewID == id && v.Ready
	})
	if err = os.Rename(d.path(copy.ProjectRoot), d.path("moved")); err != nil {
		t.Fatal(err)
	}
	copy.ProjectRoot = "moved"
	awaitPreview(t, func() bool {
		v, err = f.host.WorkspacePreview(ctx(), d.work, unit.ID, copy.ProjectRoot)
		return err == nil && v.PreviewID == id && v.Ready
	})
	end := stamp(f.host.now().Add(time.Minute))
	if _, err = f.store.db.Exec("UPDATE workspace_previews SET expires=? WHERE id=?", end, id); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		v, err = f.host.AuthorizeWorkspacePreview(ctx(), alice, id, false)
		if err != nil || stamp(*v.ExpiresAt) != end {
			t.Fatal("background check renewed an idle preview", v, err)
		}
	}
	v, err = f.host.AuthorizeWorkspacePreview(ctx(), alice, id, true)
	if err != nil || stamp(*v.ExpiresAt) <= end {
		t.Fatal("view did not renew", v, err)
	}
	if _, err = f.store.db.Exec("UPDATE workspace_previews SET expires=? WHERE id=?", stamp(f.host.now())-1, id); err != nil {
		t.Fatal(err)
	}
	if _, err = f.host.AuthorizeWorkspacePreview(ctx(), alice, id, true); codeOf(err) != CodeNotFound {
		t.Fatal(err)
	}
	awaitPreview(t, func() bool { _, err := rt.WorkspacePreviewRuntime(alice, id); return codeOf(err) == CodeNotFound })
	stopOp := d.next()
	if _, err = f.host.StopWorkspacePreview(ctx(), stopOp, unit.ID, copy.ProjectRoot); err != nil {
		t.Fatal(err)
	}
	v, err = f.host.OpenWorkspacePreview(ctx(), d.next(), unit.ID, copy.ProjectRoot)
	if err != nil || v.PreviewID != id {
		t.Fatal("same copy lost stable address", v, err)
	}
	v, err = f.host.StopWorkspacePreview(ctx(), stopOp, unit.ID, copy.ProjectRoot)
	if err != nil || v.State == "inactive" {
		t.Fatal("replayed old stop stopped the reopened preview", v, err)
	}
	if err = os.RemoveAll(d.path(copy.ProjectRoot)); err != nil {
		t.Fatal(err)
	}
	if _, err = f.host.AuthorizeWorkspacePreview(ctx(), alice, id, true); codeOf(err) != CodeNotFound {
		t.Fatal(err)
	}
	awaitPreview(t, func() bool { _, err := f.host.previewByID(ctx(), id); return errors.Is(err, sql.ErrNoRows) })
	if _, err := rt.WorkspacePreviewRuntime(alice, id); codeOf(err) != CodeNotFound {
		t.Fatal(err)
	}
}

func TestWorkspacePreviewRequiresCapability(t *testing.T) {
	f := newFixture(t)
	u := f.imported(alice, plainProject(), false).Unit
	d := f.desk("older")
	copy, err := f.host.OpenWorkspace(ctx(), d.next(), u.ID, "")
	if err != nil || copy.CanPreview || strings.Contains(column(copy), "can_preview") {
		t.Fatal(copy, err)
	}
	if _, err = f.host.OpenWorkspacePreview(ctx(), d.next(), u.ID, copy.ProjectRoot); codeOf(err) != "FEATURE_UNAVAILABLE" {
		t.Fatal(err)
	}
}

func TestDeletingServiceStopsItsPreviewDuringBuild(t *testing.T) {
	f, rt := newPreviewFixture(t)
	u := f.imported(alice, plainProject(), false).Unit
	d := f.desk("will-delete")
	copy, err := f.host.OpenWorkspace(ctx(), d.next(), u.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	v, err := f.host.OpenWorkspacePreview(ctx(), d.next(), u.ID, copy.ProjectRoot)
	if err != nil {
		t.Fatal(err)
	}
	b := nextPreviewBuild(t, rt)
	if _, err = f.host.Delete(ctx(), alice, u.ID, "owner"); err != nil {
		t.Fatal(err)
	}
	if _, err = f.host.AuthorizeWorkspacePreview(ctx(), alice, v.PreviewID, true); codeOf(err) != CodeNotFound {
		t.Fatal(err)
	}
	b.result <- true
	awaitPreview(t, func() bool {
		_, err := rt.WorkspacePreviewRuntime(alice, v.PreviewID)
		return codeOf(err) == CodeNotFound
	})
}

func TestWorkspacePreviewManifestDiagnosticsAreBounded(t *testing.T) {
	f, _ := newPreviewFixture(t)
	u := f.imported(alice, plainProject(), false).Unit
	failure := manifestInvalid([]Problem{
		{File: ManifestFile, Message: "start must be an argument list"},
		{File: ManifestFile, Message: "private output /private/path/from-process"},
		{File: ManifestFile, Message: "health path is empty"},
	})
	bad := previewBuildResult{err: failure}
	got := f.host.previewExcerpt(ctx(), u.ID, previewFailureText(bad))
	if got != ManifestFile+": start must be an argument list\n"+ManifestFile+": health path is empty" {
		t.Fatal("expected public manifest problems without the internal path")
	}
	bad.run.Excerpt = strings.Repeat("a", 280) + "\n" + strings.Repeat("compile.go:9: bad expression\n", 8)
	got = f.host.previewExcerpt(ctx(), u.ID, previewFailureText(bad))
	if strings.Count(got, "\n") != 3 || strings.Contains(got, "start must") || strings.Contains(got, "aaaa") {
		t.Fatal("excerpt should prefer bounded build diagnostics")
	}
}
