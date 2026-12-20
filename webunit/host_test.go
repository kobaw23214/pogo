package webunit

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yosukeno/pogo/webservice"
)

func app(text string) []EditedFile {
	return []EditedFile{{Path: "app.py", Content: []byte(text)}}
}

// workDirs lists the directories versions are laid out in.
func (f *fixture) workDirs() []string {
	dirs, err := filepath.Glob(filepath.Join(f.store.workRoot(), "*", "*"))
	if err != nil {
		f.t.Fatal(err)
	}
	return dirs
}

func (f *fixture) noWork() {
	f.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for len(f.workDirs()) > 0 {
		if time.Now().After(deadline) {
			f.t.Fatalf("directories are left: %v", f.workDirs())
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// A unit is looked at again in a moment while an order is not over, though its
// service is where the order leaves it: the end of the order changes nothing of
// the record, and would not have the unit looked at before the next review. A
// restore that started its service again ends like that.
func TestWhatIsLookedAtAgain(t *testing.T) {
	for _, c := range []struct {
		state, phase, operation string
		again                   bool
	}{
		{"ready", "", "accepted", true},
		{"failed", "", "running", true},
		{"stopped", "", "accepted", true},
		{"ready", "", "succeeded", false},
		{"stopped", "", "", false},
		{"starting", "", "accepted", false},
		{"stopping", webservice.PhaseRestoring, "accepted", false},
		{"stopped", webservice.PhaseRestoring, "accepted", false},
	} {
		st := &status{Record: webservice.Record{State: c.state, Phase: c.phase}, OperationStatus: c.operation}
		if st.finishing() != c.again {
			t.Errorf("%+v", c)
		}
	}
}

func TestAServiceIsStartedStoppedAndRestarted(t *testing.T) {
	f := newFixture(t)
	id := f.imported(alice, plainProject(), false).Unit.ID
	v, err := f.host.View(ctx(), alice, id)
	if err != nil || v.State != "stopped" || v.ServiceID != "" || v.CurrentVersion != 1 || v.Running {
		t.Fatalf("%+v %v", v, err)
	}
	for _, f := range []func() (Unit, error){func() (Unit, error) { return f.host.Stop(ctx(), alice, id, "") }} {
		if _, err := f(); err != nil {
			t.Fatalf("stopping what never ran: %v", err)
		}
	}
	_, err = f.host.Open(ctx(), alice, id)
	wantCode(t, err, "SERVICE_NOT_READY")
	if page, err := f.host.Logs(ctx(), alice, id, "current", "", 0); err != nil || page.Text != "" || !page.EOF {
		t.Fatalf("%+v %v", page, err)
	}
	if _, err = f.host.Start(ctx(), alice, id, "alice"); err != nil {
		t.Fatal(err)
	}
	v = f.ready(id)
	if v.ServiceID == "" || !v.Running || v.Generation != 1 || v.ExpiresAt != nil || v.StartedAt == nil || v.Health == nil || v.LastError != nil {
		t.Fatalf("%+v", v)
	}
	launch := f.lastLaunch()
	r := launch.Record
	if r.Owner != alice || r.Session != "unit:"+id || r.Unit != id || r.Spec.Name != "demo" || r.Spec.Profile != "python-web" || r.Spec.Version != "3.11" || r.Spec.HealthPath != "/health" || r.Spec.ProjectRoot != "." || r.DisplayName != "演示" || r.Runtime.Restart != webservice.RestartOnFailure {
		t.Fatalf("%+v", r)
	}
	if fmt.Sprint(r.Spec.Env) != "[{APP_MODE demo}]" || fmt.Sprint(r.Spec.Secrets) != "[API_TOKEN]" {
		t.Fatalf("%v %v", r.Spec.Env, r.Spec.Secrets)
	}
	source := f.launched(0)
	for name, content := range plainProject() {
		if name = strings.TrimSuffix(name, "!"); source[name] != content {
			t.Errorf("%s runs as %q", name, source[name])
		}
	}
	f.noWork()
	// Starting what runs does nothing.
	if _, err = f.host.Start(ctx(), alice, id, "alice"); err != nil {
		t.Fatal(err)
	}
	if f.launchCount() != 1 {
		t.Fatal("it was started twice")
	}
	address := func() string {
		t.Helper()
		raw, err := f.host.Open(ctx(), alice, id)
		if err != nil {
			t.Fatal(err)
		}
		var grant webservice.Grant
		if err = json.Unmarshal(raw, &grant); err != nil || grant.PreviewURL == "" {
			t.Fatalf("%s %v", raw, err)
		}
		return grant.PreviewURL
	}
	first := address()
	if address() != first {
		t.Fatal("asking twice gives two addresses")
	}
	if _, err = f.host.Restart(ctx(), alice, id, "alice"); err != nil {
		t.Fatal(err)
	}
	v = f.wait(id, "a second generation", func(v View) bool { return v.Generation == 2 && v.State == "ready" })
	if address() != first {
		t.Fatal("a restart changed the address")
	}
	if page, err := f.host.Logs(ctx(), alice, id, "", "", 0); err != nil || page.Generation != 2 {
		t.Fatalf("%+v %v", page, err)
	}
	if page, err := f.host.Logs(ctx(), alice, id, "previous", "", 0); err != nil || page.Generation != 1 {
		t.Fatalf("%+v %v", page, err)
	}
	if page, err := f.host.Logs(ctx(), alice, id, "1", "", 0); err != nil || page.Generation != 1 {
		t.Fatalf("%+v %v", page, err)
	}
	for _, start := range []string{"next", "0", "-1", "9"} {
		_, err = f.host.Logs(ctx(), alice, id, start, "", 0)
		wantCode(t, err, CodeInvalidArgument)
	}
	usage, err := f.host.Usage(ctx(), alice, id)
	if err != nil || usage.Source.Versions != 1 || usage.Source.Bytes == 0 || usage.Resources.MemoryMiB != 512 || usage.Resources.CPUs != 1 || usage.State != "ready" {
		t.Fatalf("%+v %v", usage, err)
	}
	if _, err = f.host.Stop(ctx(), alice, id, "alice"); err != nil {
		t.Fatal(err)
	}
	f.wait(id, "stopped", func(v View) bool { return v.State == "stopped" && !v.Running })
	// Started again, it is the same service at the same address.
	service := v.ServiceID
	if _, err = f.host.Start(ctx(), alice, id, "alice"); err != nil {
		t.Fatal(err)
	}
	v = f.wait(id, "a third generation", func(v View) bool { return v.Generation == 3 && v.State == "ready" })
	if v.ServiceID != service || address() != first {
		t.Fatal("starting a stopped service again changed what it is")
	}
	// Stopping and starting at once works as well.
	if _, err = f.host.Stop(ctx(), alice, id, "alice"); err != nil {
		t.Fatal(err)
	}
	if _, err = f.host.Start(ctx(), alice, id, "alice"); err != nil {
		t.Fatal(err)
	}
	f.wait(id, "a fourth generation", func(v View) bool { return v.Generation == 4 && v.State == "ready" })
	f.noWork()
	if quota := f.manager.Settings().Usage; quota.Services[alice] != 1 {
		t.Fatalf("%+v", quota)
	}
}

// An address that could not be given is asked for again, not remembered.
func TestOpeningAfterAFailure(t *testing.T) {
	f := newFixture(t)
	id := f.imported(alice, plainProject(), true).Unit.ID
	f.ready(id)
	f.set(func(p *fakePlatform) { p.failOpen = true })
	_, err := f.host.Open(ctx(), alice, id)
	wantCode(t, err, "GATEWAY_UNAVAILABLE")
	f.set(func(p *fakePlatform) { p.failOpen = false })
	for range 3 {
		raw, err := f.host.Open(ctx(), alice, id)
		if err != nil || !strings.Contains(string(raw), "preview.test") {
			t.Fatalf("%s %v", raw, err)
		}
	}
	if _, err = f.host.Stop(ctx(), alice, id, ""); err != nil {
		t.Fatal(err)
	}
	f.wait(id, "stopped", func(v View) bool { return v.State == "stopped" })
	_, err = f.host.Open(ctx(), alice, id)
	wantCode(t, err, "SERVICE_NOT_READY")
}

// What the manager refuses is passed on as it is, and changes nothing.
func TestRefusalsAreThePlatformsOwn(t *testing.T) {
	old := newFixture(t, func(f *fixture) { f.platform.legacy = true })
	id := old.imported(alice, plainProject(), false).Unit.ID
	_, err := old.host.Start(ctx(), alice, id, "alice")
	wantCode(t, err, "FEATURE_UNAVAILABLE")
	if v, err := old.host.View(ctx(), alice, id); err != nil || v.State != "stopped" || v.ServiceID != "" || v.LastError == nil || v.LastError.Code != "FEATURE_UNAVAILABLE" {
		t.Fatalf("%+v %v", v, err)
	}
	old.noWork()
	if p := old.host.Platform(); p.Ready || p.Reason == "" {
		t.Fatalf("%+v", p)
	}
	f := newFixture(t)
	if p := f.host.Platform(); !p.Ready || len(p.Profiles) != 4 || p.Profiles[0].Build {
		t.Fatalf("%+v", p)
	}
	built := f.imported(alice, map[string]string{ManifestFile: `{"schema":1,"name":"built","profile":"go-web","version":"1.26","build":[{"toolchain":"go","argv":["go","build","-o","app","."]}],"artifact":{"include":["app"],"entry":"app"},"start":["{{ARTIFACT}}"]}`, "main.go": "package main\n"}, true)
	if built.StartError == nil || built.StartError.Code != "BUILD_UNAVAILABLE" || built.Version != 1 {
		t.Fatalf("%+v", built)
	}
	v, err := f.host.View(ctx(), alice, built.Unit.ID)
	if err != nil || v.State != "stopped" || !v.Builds || v.LastError == nil || v.LastError.Code != "BUILD_UNAVAILABLE" {
		t.Fatalf("%+v %v", v, err)
	}
	_, err = f.host.Activate(ctx(), alice, built.Unit.ID, 1, "alice")
	wantCode(t, err, "BUILD_UNAVAILABLE")
	// It is stored like any other.
	f.export(alice, built.Unit.ID, 1)
	if _, err = f.host.Edit(ctx(), alice, built.Unit.ID, Edit{Base: 1, Put: []EditedFile{{Path: "main.go", Content: []byte("package main // two\n")}}}); err != nil {
		t.Fatal(err)
	}
	if why := f.host.Runnable(Manifest{Profile: "rust-web"}); why == nil || why.Code != CodeProfileUnavailable {
		t.Fatalf("%v", why)
	}
	// A manifest the manager itself refuses.
	bad := f.imported(alice, merged(plainProject(), map[string]string{ManifestFile: strings.Replace(plainManifest, `"APP_MODE"`, `"LD_PRELOAD"`, 1)}), true)
	if bad.StartError != nil {
		t.Fatalf("a variable of the platform's keeps it from starting: %v", bad.StartError)
	}
	f.ready(bad.Unit.ID)
	if env := f.lastLaunch().Record.Spec.Env; len(env) != 0 {
		t.Fatalf("it was started with %v", env)
	}
}

func TestAVersionIsPutIntoUseAndGoneBackTo(t *testing.T) {
	f := newFixture(t)
	id := f.imported(alice, plainProject(), true).Unit.ID
	f.ready(id)
	for i := 1; i <= 2; i++ {
		if _, err := f.host.Edit(ctx(), alice, id, Edit{Base: i, Put: app(fmt.Sprintf("print('version %d')\n", i+1))}); err != nil {
			t.Fatal(err)
		}
	}
	if v := f.ready(id); v.CurrentVersion != 1 || v.LatestVersion != 3 || v.Generation != 1 {
		t.Fatalf("storing versions changed what runs: %+v", v)
	}
	// 2 is needed whole no more: only its record is kept (records.go).
	_, err := f.host.Activate(ctx(), alice, id, 2, "alice")
	wantCode(t, err, CodeVersionRecordOnly)
	for i, number := range []int{3, 1, 3} {
		if _, err := f.host.Activate(ctx(), alice, id, number, "alice"); err != nil {
			t.Fatal(err)
		}
		v := f.wait(id, "version", func(v View) bool { return v.State == "ready" && v.CurrentVersion == number && v.Activation == nil })
		if v.Generation != i+2 {
			t.Fatalf("version %d runs as generation %d", number, v.Generation)
		}
		want := fmt.Sprintf("print('version %d')\n", number)
		if number == 1 {
			want = "print('hello')\n"
		}
		if got := untar(t, f.lastLaunch().Archive)["app.py"]; got != want {
			t.Fatalf("version %d runs %q", number, got)
		}
	}
	f.noWork()
	_, versions, err := f.host.Versions(ctx(), alice, id)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range versions {
		if v.Outcome == nil || v.Outcome.State != "ready" || v.ReadyAt.IsZero() {
			t.Fatalf("%+v", v)
		}
	}
	for _, number := range []int{0, -1, 9} {
		_, err := f.host.Activate(ctx(), alice, id, number, "alice")
		wantCode(t, err, CodeNotFound)
	}
	// Each is a run of the manager's, whether or not anything was built.
	runs, err := f.manager.BuildRuns(f.host.scope(f.unit(id)), f.unit(id).Service)
	if err != nil || len(runs) != 4 {
		t.Fatalf("%d runs, %v", len(runs), err)
	}
	for i, run := range runs {
		if run.State != webservice.RunSucceeded || run.Generation != 4-i || len(run.Steps) != 1 || run.Steps[0].Kind != webservice.StepStart || run.Result != nil {
			t.Fatalf("%+v", run)
		}
	}
}

// A version that does not answer leaves the service down, as the manager leaves
// it: the version before is still the one in use, and is started by whoever
// starts the service.
func TestAVersionThatDoesNotStart(t *testing.T) {
	f := newFixture(t)
	id := f.imported(alice, plainProject(), true).Unit.ID
	f.ready(id)
	f.set(func(p *fakePlatform) {
		p.unhealthy = func(r webservice.Record) bool { return r.Generation == 2 }
	})
	if _, err := f.host.Edit(ctx(), alice, id, Edit{Base: 1, Put: app("exit()\n")}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.host.Activate(ctx(), alice, id, 2, "alice"); err != nil {
		t.Fatal(err)
	}
	v := f.wait(id, "a failure", func(v View) bool { return v.State == "failed" && v.Activation == nil })
	if v.CurrentVersion != 1 || v.LastError == nil || v.LastError.Code != "HEALTH_CHECK_FAILED" || v.Running {
		t.Fatalf("%+v", v)
	}
	_, failed, err := f.host.VersionDetail(ctx(), alice, id, 2)
	if err != nil || failed.Outcome == nil || failed.Outcome.State != "failed" || failed.Outcome.Error == nil || failed.Outcome.Error.Code != "HEALTH_CHECK_FAILED" || failed.Outcome.WaitedSeconds <= 0 || !failed.ReadyAt.IsZero() {
		t.Fatalf("%+v %v", failed.Outcome, err)
	}
	f.noWork()
	time.Sleep(100 * time.Millisecond)
	if n := f.launchCount(); n != 2 {
		t.Fatalf("%d launches: something was started again", n)
	}
	if _, err = f.host.Start(ctx(), alice, id, "alice"); err != nil {
		t.Fatal(err)
	}
	if v = f.ready(id); v.CurrentVersion != 1 || v.Generation != 3 || v.LastError != nil || untar(t, f.lastLaunch().Archive)["app.py"] != "print('hello')\n" {
		t.Fatalf("%+v", v)
	}
	// The same with the runner refusing to start it.
	f.set(func(p *fakePlatform) { p.failStart = true })
	if _, err = f.host.Activate(ctx(), alice, id, 2, "alice"); err != nil {
		t.Fatal(err)
	}
	v = f.wait(id, "another failure", func(v View) bool { return v.State == "failed" && v.Activation == nil })
	if v.CurrentVersion != 1 || v.LastError == nil || v.LastError.Code != "START_FAILED" {
		t.Fatalf("%+v", v)
	}
	// The version that failed can be tried again.
	f.set(func(p *fakePlatform) { p.failStart, p.unhealthy = false, nil })
	if _, err = f.host.Activate(ctx(), alice, id, 2, "alice"); err != nil {
		t.Fatal(err)
	}
	if v = f.ready(id); v.CurrentVersion != 2 || v.LastError != nil {
		t.Fatalf("%+v", v)
	}
	if _, failed, err = f.host.VersionDetail(ctx(), alice, id, 2); err != nil || failed.Outcome.State != "ready" || failed.Outcome.Error != nil {
		t.Fatalf("%+v %v", failed.Outcome, err)
	}
}

// Where nothing answered yet, the version that was tried last is the one to try
// again.
func TestAVersionBeforeWhichNothingWorked(t *testing.T) {
	f := newFixture(t)
	f.platform.unhealthy = func(r webservice.Record) bool { return r.Generation <= 2 }
	id := f.imported(alice, plainProject(), true).Unit.ID
	v := f.wait(id, "failed", func(v View) bool { return v.State == "failed" && v.Activation == nil })
	if v.CurrentVersion != 1 || v.LastError == nil {
		t.Fatalf("%+v", v)
	}
	if _, err := f.host.Edit(ctx(), alice, id, Edit{Base: 1, Put: app("print('two')\n")}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.host.Activate(ctx(), alice, id, 2, "alice"); err != nil {
		t.Fatal(err)
	}
	v = f.wait(id, "failed again", func(v View) bool { return v.State == "failed" && v.Generation == 2 && v.Activation == nil })
	if v.CurrentVersion != 2 || f.launchCount() != 2 {
		t.Fatalf("%+v after %d launches", v, f.launchCount())
	}
	if _, err := f.host.Activate(ctx(), alice, id, 2, "alice"); err != nil {
		t.Fatal(err)
	}
	if v = f.ready(id); v.CurrentVersion != 2 {
		t.Fatalf("%+v", v)
	}
}

// A process that ends in the middle of putting a version into use leaves the
// next one to finish it.
func TestAnActivationSurvivesARestartOfTheHost(t *testing.T) {
	f := newFixture(t)
	id := f.imported(alice, plainProject(), true).Unit.ID
	f.ready(id)
	if _, err := f.host.Edit(ctx(), alice, id, Edit{Base: 1, Put: app("print('two')\n")}); err != nil {
		t.Fatal(err)
	}
	f.platform.mu.Lock()
	f.platform.unhealthy = func(r webservice.Record) bool { return r.Generation == 2 }
	f.platform.mu.Unlock()
	if _, err := f.host.Activate(ctx(), alice, id, 2, "alice"); err != nil {
		t.Fatal(err)
	}
	f.wait(id, "the new generation", func(v View) bool { return v.Generation == 2 && v.State == "starting" })
	f.close()
	f.set(func(p *fakePlatform) { p.unhealthy = nil })
	f.open()
	if v := f.ready(id); v.CurrentVersion != 2 || v.Generation != 2 {
		t.Fatalf("%+v", v)
	}
	f.noWork()
	// And one that failed while nobody looked has failed.
	if _, err := f.host.Edit(ctx(), alice, id, Edit{Base: 2, Put: app("print('three')\n")}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.host.Activate(ctx(), alice, id, 3, "alice"); err != nil {
		t.Fatal(err)
	}
	f.ready(id)
	f.close()
	store, err := Open(f.options())
	if err != nil {
		t.Fatal(err)
	}
	if _, err = store.update(ctx(), id, func(u *Unit) error {
		u.Current = 2
		u.Activation = &Activation{Version: 3, Operation: "lost", Starting: 3, At: time.Now().UTC()}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err = store.Close(); err != nil {
		t.Fatal(err)
	}
	f.set(func(p *fakePlatform) { p.running = map[string]webservice.Record{} }) // the container is gone
	f.open()
	v := f.wait(id, "the failure", func(v View) bool { return !v.Running && v.Activation == nil })
	if v.CurrentVersion != 2 || v.LastError == nil || v.Generation != 3 {
		t.Fatalf("%+v", v)
	}
	if _, failed, err := f.host.VersionDetail(ctx(), alice, id, 3); err != nil || failed.Outcome.State != "failed" {
		t.Fatalf("%+v %v", failed.Outcome, err)
	}
	if _, err = f.host.Start(ctx(), alice, id, "alice"); err != nil {
		t.Fatal(err)
	}
	if v = f.ready(id); v.CurrentVersion != 2 || v.Generation != 4 {
		t.Fatalf("%+v", v)
	}
	// An order that never reached the manager is given up in the end, whether
	// or not the service runs.
	for _, running := range []bool{true, false} {
		if !running {
			if _, err = f.host.Stop(ctx(), alice, id, "alice"); err != nil {
				t.Fatal(err)
			}
			f.wait(id, "stopped", func(v View) bool { return v.State == "stopped" })
		}
		if _, err = f.store.update(ctx(), id, func(u *Unit) error {
			u.Activation = &Activation{Version: 3, Operation: "never-sent", Starting: 5, At: time.Now().UTC()}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		f.host.review()
		time.Sleep(50 * time.Millisecond)
		if u := f.unit(id); u.Activation == nil {
			t.Fatal("it was given up at once")
		}
		if _, err = f.store.update(ctx(), id, func(u *Unit) error {
			u.Activation.At = time.Now().Add(-time.Hour).UTC()
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		f.host.review()
		if v = f.wait(id, "the end of it", func(v View) bool { return v.Activation == nil }); v.CurrentVersion != 2 || v.Running != running || f.unit(id).Failure == nil {
			t.Fatalf("%+v", v)
		}
	}
}

// What is changed while a version is being put into use is changed for that
// version.
func TestSettingsChangedDuringAnActivation(t *testing.T) {
	f := newFixture(t)
	id := f.imported(alice, plainProject(), true).Unit.ID
	f.ready(id)
	f.set(func(p *fakePlatform) {
		p.unhealthy = func(r webservice.Record) bool { return r.Generation == 2 }
	})
	if _, err := f.host.Edit(ctx(), alice, id, Edit{Base: 1, Put: app("print('two')\n")}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.host.Activate(ctx(), alice, id, 2, "alice"); err != nil {
		t.Fatal(err)
	}
	f.wait(id, "the new generation", func(v View) bool { return v.Generation == 2 && v.State == "starting" })
	update, err := f.host.SetConfig(ctx(), alice, id, ConfigPatch{Env: map[string]*string{"APP_MODE": ptr("other")}})
	if err != nil || !update.Restarted || update.Error != nil {
		t.Fatalf("%+v %v", update, err)
	}
	v := f.ready(id)
	if v.Generation != 3 || v.CurrentVersion != 2 || untar(t, f.lastLaunch().Archive)["app.py"] != "print('two')\n" || f.lastLaunch().Record.Spec.Env[0].Value != "other" {
		t.Fatalf("%+v", v)
	}
}

// Stopping while a version is being put into use stops that.
func TestStoppingEndsAnActivation(t *testing.T) {
	f := newFixture(t)
	id := f.imported(alice, plainProject(), true).Unit.ID
	f.ready(id)
	f.platform.mu.Lock()
	f.platform.unhealthy = func(r webservice.Record) bool { return r.Generation > 1 }
	f.platform.mu.Unlock()
	if _, err := f.host.Edit(ctx(), alice, id, Edit{Base: 1, Put: app("print('two')\n")}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.host.Activate(ctx(), alice, id, 2, "alice"); err != nil {
		t.Fatal(err)
	}
	f.wait(id, "the new generation", func(v View) bool { return v.Generation == 2 && v.State == "starting" })
	if _, err := f.host.Stop(ctx(), alice, id, "alice"); err != nil {
		t.Fatal(err)
	}
	f.wait(id, "stopped", func(v View) bool { return v.State == "stopped" })
	time.Sleep(300 * time.Millisecond) // longer than it would have had to answer
	v, err := f.host.View(ctx(), alice, id)
	if err != nil || v.State != "stopped" || v.Activation != nil || v.CurrentVersion != 2 || f.launchCount() != 2 {
		t.Fatalf("%+v %v after %d launches", v, err, f.launchCount())
	}
}

// An old generation that cannot be stopped leaves the service as it was.
func TestASwapThatCannotStopTheOldOne(t *testing.T) {
	f := newFixture(t)
	id := f.imported(alice, plainProject(), true).Unit.ID
	f.ready(id)
	if _, err := f.host.Edit(ctx(), alice, id, Edit{Base: 1, Put: app("print('two')\n")}); err != nil {
		t.Fatal(err)
	}
	f.platform.mu.Lock()
	f.platform.failStop = true
	f.platform.mu.Unlock()
	if _, err := f.host.Activate(ctx(), alice, id, 2, "alice"); err != nil {
		t.Fatal(err)
	}
	f.wait(id, "a refusal", func(v View) bool { return v.State == "stopping" && v.LastError != nil })
	f.platform.mu.Lock()
	f.platform.failStop = false
	f.platform.mu.Unlock()
	f.wait(id, "stopped", func(v View) bool { return v.State == "stopped" })
	f.host.review()
	v := f.wait(id, "the end of it", func(v View) bool { return v.Activation == nil })
	if v.CurrentVersion != 1 || f.launchCount() != 1 || v.LastError == nil {
		t.Fatalf("%+v after %d launches", v, f.launchCount())
	}
}

func TestSettingsRestartOneServiceOnly(t *testing.T) {
	f := newFixture(t)
	one := f.imported(alice, plainProject(), true).Unit.ID
	two := f.imported(alice, plainProject(), true).Unit.ID
	f.ready(one)
	f.ready(two)
	view, err := f.host.Config(ctx(), alice, one)
	if err != nil || view.Version != 1 || view.Health != "/health" || view.RestartRequired || len(view.Env) != 1 || view.Env[0].Name != "APP_MODE" || view.Env[0].Own || *view.Env[0].Manifest != "demo" {
		t.Fatalf("%+v %v", view, err)
	}
	if view.Resources.Effective != (Resources{CPUs: 1, MemoryMiB: 512, Pids: 128, StartTimeoutSeconds: 1}) && view.Resources.Effective.MemoryMiB != 512 || view.Resources.Limits.MemoryMiB != 2048 {
		t.Fatalf("%+v", view.Resources)
	}
	update, err := f.host.SetConfig(ctx(), alice, one, ConfigPatch{Resources: map[string]*float64{"memory_mib": ptr(320.0)}, By: "alice"})
	if err != nil || !update.Restarted || update.Error != nil || update.Resources.Own.MemoryMiB != 320 {
		t.Fatalf("%+v %v", update, err)
	}
	f.wait(one, "the restart", func(v View) bool { return v.Generation == 2 && v.State == "ready" })
	if got := f.lastLaunch().Record.Runtime.MemoryMiB; got != 320 {
		t.Fatalf("restarted with %d MiB", got)
	}
	if v := f.ready(two); v.Generation != 1 {
		t.Fatal("another service was restarted")
	}
	// Everything at once is one restart.
	update, err = f.host.SetConfig(ctx(), alice, one, ConfigPatch{Name: ptr("新名字"), Env: map[string]*string{"APP_MODE": ptr("prod"), "EXTRA": ptr("1")}, Resources: map[string]*float64{"cpus": ptr(1.5), "pids": ptr(200.0), "start_timeout_seconds": ptr(90.0)}})
	if err != nil || !update.Restarted || update.Name != "新名字" {
		t.Fatalf("%+v %v", update, err)
	}
	f.wait(one, "the restart", func(v View) bool { return v.Generation == 3 && v.State == "ready" })
	r := f.lastLaunch().Record
	if f.launchCount() != 4 || r.Runtime.CPUs != 1.5 || r.Runtime.MemoryMiB != 320 || r.Runtime.PidsLimit != 200 || fmt.Sprint(r.Spec.Env) != "[{APP_MODE prod} {EXTRA 1}]" || r.DisplayName != "新名字" {
		t.Fatalf("%d launches, %+v %+v %q", f.launchCount(), r.Runtime, r.Spec.Env, r.DisplayName)
	}
	// Nothing that makes a difference, no restart.
	for _, patch := range []ConfigPatch{{}, {Env: map[string]*string{"APP_MODE": ptr("prod")}}, {Resources: map[string]*float64{"memory_mib": ptr(320.0)}}, {Env: map[string]*string{"NEVER_SET": nil}}, {Name: ptr("又一个名字")}} {
		if update, err = f.host.SetConfig(ctx(), alice, one, patch); err != nil || update.Restarted {
			t.Fatalf("%+v %+v %v", patch, update, err)
		}
	}
	// Taking a value away gives the manifest's and the default's back.
	update, err = f.host.SetConfig(ctx(), alice, one, ConfigPatch{Env: map[string]*string{"APP_MODE": nil, "EXTRA": nil}, Resources: map[string]*float64{"cpus": nil, "memory_mib": nil, "pids": nil}, Later: true})
	if err != nil || update.Restarted || !update.RestartRequired {
		t.Fatalf("%+v %v", update, err)
	}
	if _, err = f.host.Restart(ctx(), alice, one, "alice"); err != nil {
		t.Fatal(err)
	}
	f.wait(one, "the restart", func(v View) bool { return v.Generation == 4 && v.State == "ready" })
	r = f.lastLaunch().Record
	if r.Runtime.CPUs != 1 || r.Runtime.MemoryMiB != 512 || fmt.Sprint(r.Spec.Env) != "[{APP_MODE demo}]" {
		t.Fatalf("%+v %+v", r.Runtime, r.Spec.Env)
	}
	for name, patch := range map[string]ConfigPatch{
		"too much memory":    {Resources: map[string]*float64{"memory_mib": ptr(float64(1 << 20))}},
		"too little":         {Resources: map[string]*float64{"cpus": ptr(0.01)}},
		"not a whole number": {Resources: map[string]*float64{"pids": ptr(20.5)}},
		"too long a wait":    {Resources: map[string]*float64{"start_timeout_seconds": ptr(301.0)}},
		"negative":           {Resources: map[string]*float64{"memory_mib": ptr(-1.0)}},
	} {
		_, err = f.host.SetConfig(ctx(), alice, one, patch)
		wantCode(t, err, CodeInvalidSettings)
		var e *webservice.Error
		if errors.As(err, &e); e.Details["field"] == nil || e.Details["limit"] == nil {
			t.Errorf("%s: %v", name, e.Details)
		}
	}
	for name, patch := range map[string]ConfigPatch{
		"an unknown resource": {Resources: map[string]*float64{"disk": ptr(1.0)}},
		"the platform's own":  {Env: map[string]*string{"PORT": ptr("1")}},
		"the loader's":        {Env: map[string]*string{"LD_PRELOAD": ptr("x")}},
		"a secret":            {Env: map[string]*string{"API_TOKEN": ptr("x")}},
		"a bad name":          {Env: map[string]*string{"1X": ptr("x")}},
		"a NUL":               {Env: map[string]*string{"X": ptr("a\x00b")}},
		"too long":            {Env: map[string]*string{"X": ptr(strings.Repeat("x", 9000))}},
		"a name of two lines": {Name: ptr("a\nb")},
	} {
		if _, err = f.host.SetConfig(ctx(), alice, one, patch); code(err) != CodeInvalidArgument {
			t.Errorf("%s: %v", name, err)
		}
	}
	if f.launchCount() != 5 {
		t.Fatalf("%d launches", f.launchCount())
	}
}

// Settings of a service that was never started apply at its first start; what
// the manifest asks for and may have applies as well.
func TestSettingsBeforeTheFirstStart(t *testing.T) {
	f := newFixture(t)
	manifest := strings.Replace(plainManifest, `"health"`, `"start_timeout_seconds": 400, "resources": {"cpus": 9, "memory_mib": 640, "pids": 64}, "health"`, 1)
	id := f.imported(alice, merged(plainProject(), map[string]string{ManifestFile: manifest}), false).Unit.ID
	view, err := f.host.Config(ctx(), alice, id)
	if err != nil {
		t.Fatal(err)
	}
	ignored := map[string]bool{}
	for _, i := range view.Resources.Ignored {
		ignored[i.Field] = i.Message != ""
	}
	if !ignored["cpus"] || !ignored["start_timeout_seconds"] || len(ignored) != 2 {
		t.Fatalf("%+v", view.Resources.Ignored)
	}
	if e := view.Resources.Effective; e.CPUs != 1 || e.MemoryMiB != 640 || e.Pids != 64 || e.StartTimeoutSeconds != 300 {
		t.Fatalf("%+v", e)
	}
	if _, err = f.host.SetConfig(ctx(), alice, id, ConfigPatch{Resources: map[string]*float64{"cpus": ptr(2.0)}, Env: map[string]*string{"APP_MODE": ptr("early")}}); err != nil {
		t.Fatal(err)
	}
	if _, err = f.host.Start(ctx(), alice, id, "alice"); err != nil {
		t.Fatal(err)
	}
	if v := f.ready(id); v.Generation != 1 || f.launchCount() != 1 {
		t.Fatalf("%d launches for a first start: %+v", f.launchCount(), v)
	}
	r := f.lastLaunch().Record
	if r.Runtime.CPUs != 2 || r.Runtime.MemoryMiB != 640 || r.Runtime.PidsLimit != 64 || r.Spec.StartTimeoutSeconds != 300 || r.Spec.Env[0].Value != "early" {
		t.Fatalf("%+v %+v", r.Runtime, r.Spec)
	}
	f.noWork()
	if v, err := f.host.Config(ctx(), alice, id); err != nil || v.RestartRequired || v.Resources.Running != (Resources{CPUs: 2, MemoryMiB: 640, Pids: 64}) {
		t.Fatalf("%+v %v", v.Resources, err)
	}
	// A changed secret is not what the program has.
	if update, err := f.host.SetSecret(ctx(), alice, id, "API_TOKEN", tokenValue, ""); err != nil || !update.RestartRequired {
		t.Fatalf("%+v %v", update, err)
	}
	if v, err := f.host.Config(ctx(), alice, id); err != nil || !v.RestartRequired {
		t.Fatalf("%+v %v", v.RestartRequired, err)
	}
}

func TestDeletingAService(t *testing.T) {
	f := newFixture(t)
	id := f.imported(alice, plainProject(), true).Unit.ID
	service := f.ready(id).ServiceID
	done, err := f.host.Delete(ctx(), alice, id, "alice")
	if err != nil || !done {
		t.Fatal(done, err)
	}
	_, err = f.host.View(ctx(), alice, id)
	wantCode(t, err, CodeNotFound)
	f.platform.mu.Lock()
	gone := len(f.platform.running) == 0 && fmt.Sprint(f.platform.deleted) == "["+service+"]"
	f.platform.mu.Unlock()
	if !gone {
		t.Fatal("the container or its data is left")
	}
	// One whose container cannot be stopped is deleted once it can, also by
	// the next process.
	id = f.imported(alice, plainProject(), true).Unit.ID
	f.ready(id)
	f.platform.mu.Lock()
	f.platform.failStop = true
	f.platform.mu.Unlock()
	if done, err = f.host.Delete(ctx(), alice, id, "alice"); err != nil || done {
		t.Fatal(done, err)
	}
	if v, err := f.host.View(ctx(), alice, id); err != nil || v.State != "deleting" {
		t.Fatalf("%+v %v", v, err)
	}
	for name, try := range map[string]func() error{
		"start":  func() error { _, err := f.host.Start(ctx(), alice, id, ""); return err },
		"edit":   func() error { _, err := f.host.Edit(ctx(), alice, id, Edit{Base: 1, Put: app("x")}); return err },
		"secret": func() error { _, err := f.host.SetSecret(ctx(), alice, id, "A", "v", ""); return err },
	} {
		if code(try()) != CodeUnitDeleting {
			t.Errorf("%s: %v", name, try())
		}
	}
	if quota, err := f.host.Quota(ctx(), alice); err != nil || quota.Current != 0 {
		t.Fatalf("%+v %v", quota, err)
	}
	f.reopen()
	f.platform.mu.Lock()
	f.platform.failStop = false
	f.platform.mu.Unlock()
	deadline := time.Now().Add(5 * time.Second)
	for {
		f.host.review()
		if _, err = f.host.View(ctx(), alice, id); code(err) == CodeNotFound {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("still there: %v", err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	f.noWork()
}

// An account's services go with it.
func TestDeletingAnAccount(t *testing.T) {
	f := newFixture(t)
	id := f.imported(alice, plainProject(), true).Unit.ID
	f.ready(id)
	theirs := f.imported(bob, plainProject(), false).Unit.ID
	if err := f.manager.DeleteOwner(ctx(), alice); err != nil {
		t.Fatal(err)
	}
	// Until the host is told, the unit is there without a service.
	f.wait(id, "no service", func(v View) bool { return v.ServiceID == "" && v.State == "stopped" })
	_, err := f.host.Start(ctx(), alice, id, "alice")
	if err == nil {
		t.Fatal("a deleted account started a service")
	}
	if err = f.host.DeleteOwner(ctx(), alice, "admin"); err != nil {
		t.Fatal(err)
	}
	if units, err := f.host.Units(ctx(), alice, nil); err != nil || len(units) != 0 {
		t.Fatalf("%v %v", units, err)
	}
	if _, err = f.host.View(ctx(), bob, theirs); err != nil {
		t.Fatal(err)
	}
}

// ---- keeping ----

// conversation starts a website the way an Agent does, and returns its scope.
func (f *fixture) conversation(name string, files map[string]string, spec webservice.Spec) (webservice.Scope, webservice.Record) {
	f.t.Helper()
	workspace := filepath.Join(f.dir, "workspace")
	for path, content := range files {
		path, exec := strings.CutSuffix(path, "!")
		mode := os.FileMode(0o600)
		if exec {
			mode = 0o700
		}
		full := filepath.Join(workspace, name, filepath.FromSlash(path))
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			f.t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), mode); err != nil {
			f.t.Fatal(err)
		}
	}
	scope := webservice.Scope{Owner: alice, Session: "conversation-1", Workspace: workspace}
	spec.Name, spec.ProjectRoot = name, name
	raw, err := f.manager.Execute(ctx(), scope, webservice.Request{Action: "start", OperationID: "start-" + name, Spec: spec})
	if err != nil {
		f.t.Fatal(err)
	}
	var r webservice.Record
	if err = json.Unmarshal(raw, &r); err != nil {
		f.t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		if raw, err = f.manager.Execute(ctx(), scope, webservice.Request{Action: "status", ServiceID: r.ServiceID}); err != nil {
			f.t.Fatal(err)
		}
		r = webservice.Record{}
		if err = json.Unmarshal(raw, &r); err != nil {
			f.t.Fatal(err)
		}
		if r.State == "ready" {
			return scope, r
		}
		if time.Now().After(deadline) {
			f.t.Fatalf("%s", raw)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestKeepingAWebsite(t *testing.T) {
	f := newFixture(t)
	scope, r := f.conversation("site", map[string]string{
		"app.py": "print('site')\n", "run.sh!": "#!/bin/sh\n", "static/a.css": "x", "target/out.txt": "built", ".env": "API_TOKEN=" + tokenValue, ".env.example": "A=1\n", "mcp.json": "{}", "node_modules/x.js": "x", "__pycache__/a.pyc": "x",
	}, webservice.Spec{DisplayName: "会话里的", Profile: "python-web", StartArgv: []string{"python3", "app.py"}, HealthPath: "/ok", Env: []webservice.EnvVar{{Name: "MODE", Value: "demo"}}})
	if _, err := f.manager.SetServiceConfig(ctx(), scope, r.ServiceID, webservice.ServiceConfig{MemoryMiB: 700}); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for r.Generation != 2 || r.State != "ready" {
		raw, err := f.manager.Execute(ctx(), scope, webservice.Request{Action: "status", ServiceID: r.ServiceID})
		if err != nil || time.Now().After(deadline) {
			t.Fatalf("%s %v", raw, err)
		}
		r = webservice.Record{}
		_ = json.Unmarshal(raw, &r)
		time.Sleep(5 * time.Millisecond)
	}
	before := f.launchCount()
	kept, err := f.host.Keep(ctx(), KeepOrder{Scope: scope, ServiceID: r.ServiceID, Agent: "agent-1", By: "alice"})
	if err != nil {
		t.Fatal(err)
	}
	id := kept.Unit.ID
	if len(kept.Warnings) != 0 {
		// The source it runs is the source that was stored: the digest the
		// host computes is the manager's.
		t.Fatalf("%+v", kept.Warnings)
	}
	if fmt.Sprint(kept.Skipped) != "[{.env private 1} {__pycache__ cache 0} {node_modules dependencies 0} {target build 1}]" {
		t.Fatalf("%+v", kept.Skipped)
	}
	v := f.ready(id)
	if v.ServiceID != r.ServiceID || v.Generation != 2 || v.Name != "会话里的" || v.Origin != OriginKeep || v.Agent != "agent-1" || v.CurrentVersion != 1 || f.launchCount() != before {
		t.Fatalf("%+v", v)
	}
	if u := f.unit(id); u.Session != scope.Session || u.Slot != "site" || u.Config.Resources.MemoryMiB != 700 {
		t.Fatalf("%+v", u)
	}
	// The conversation has it no more, and goes without it.
	_, err = f.manager.Execute(ctx(), scope, webservice.Request{Action: "status", ServiceID: r.ServiceID})
	wantCode(t, err, "NOT_FOUND")
	_, err = f.host.Keep(ctx(), KeepOrder{Scope: scope, ServiceID: r.ServiceID, By: "alice"})
	wantCode(t, err, "NOT_FOUND")
	if err = f.manager.DeleteSession(ctx(), alice, scope.Session); err != nil {
		t.Fatal(err)
	}
	if err = os.RemoveAll(scope.Workspace); err != nil {
		t.Fatal(err)
	}
	if v = f.ready(id); v.ServiceID != r.ServiceID {
		t.Fatalf("%+v", v)
	}
	_, versions, err := f.host.Versions(ctx(), alice, id)
	if err != nil || len(versions) != 1 || versions[0].Outcome == nil || versions[0].Outcome.State != "ready" || versions[0].Source != SourceKeep {
		t.Fatalf("%+v %v", versions, err)
	}
	if m := versions[0].Manifest; m.Profile != "python-web" || m.Version != "3.11" || m.Health != "/ok" || strings.Join(m.Start, " ") != "python3 app.py" || m.Env[0].Value != "demo" || m.Name != "site" {
		t.Fatalf("%+v", m)
	}
	// Without the conversation and its directory it is restarted all the same.
	if _, err = f.host.Restart(ctx(), alice, id, "alice"); err != nil {
		t.Fatal(err)
	}
	f.wait(id, "a restart", func(v View) bool { return v.Generation == 3 && v.State == "ready" })
	launch := f.lastLaunch()
	if launch.Record.ServiceID != r.ServiceID || launch.Record.Session != scope.Session || launch.Record.Unit != id || launch.Record.Spec.Name != "site" || launch.Record.LeaseID != r.LeaseID || launch.Record.Runtime.MemoryMiB != 700 {
		t.Fatalf("%+v", launch.Record)
	}
	source := untar(t, launch.Archive)
	if source["app.py"] != "print('site')\n" || source["static/a.css"] != "x" || source["target/out.txt"] != "" || source[ManifestFile] == "" {
		t.Fatalf("%v", source)
	}
	if bytesHold := holds(everything(t, f.store.dir), tokenValue); bytesHold {
		t.Fatal("the conversation's .env was stored")
	}
	// Out and back like any other.
	if imp := f.check(alice, f.export(alice, id, 0)); !imp.Unchanged || imp.Mode != ModeUpdate {
		t.Fatalf("%+v", imp)
	}
	f.reopen()
	if v = f.ready(id); v.ServiceID != r.ServiceID || v.Generation != 3 {
		t.Fatalf("%+v", v)
	}
}

func TestKeepingSaysWhatIsDifferent(t *testing.T) {
	f := newFixture(t)
	spec := webservice.Spec{Profile: "python-web", StartArgv: []string{"python3", "app.py"}}
	codes := func(kept Kept) string {
		codes := []string{}
		for _, w := range kept.Warnings {
			codes = append(codes, w.Code)
		}
		return strings.Join(codes, " ")
	}
	scope, r := f.conversation("changed", map[string]string{"app.py": "print(1)\n"}, spec)
	if err := os.WriteFile(filepath.Join(scope.Workspace, "changed", "app.py"), []byte("print(2)\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/etc/passwd", filepath.Join(scope.Workspace, "changed", "link")); err != nil {
		t.Fatal(err)
	}
	kept, err := f.host.Keep(ctx(), KeepOrder{Scope: scope, ServiceID: r.ServiceID, Name: "改过的", By: "alice"})
	if err != nil || codes(kept) != "LINK SOURCE_CHANGED_SINCE_START" || kept.Unit.Name != "改过的" {
		t.Fatalf("%+v %v", kept, err)
	}
	_, versions, err := f.host.Versions(ctx(), alice, kept.Unit.ID)
	if err != nil || versions[0].Outcome != nil {
		t.Fatalf("a version that does not run is said to: %+v %v", versions, err)
	}
	// A manifest of the project's own that says something else.
	scope, r = f.conversation("other", map[string]string{"app.py": "print(1)\n", ManifestFile: plainManifest}, spec)
	kept, err = f.host.Keep(ctx(), KeepOrder{Scope: scope, ServiceID: r.ServiceID, By: "alice"})
	if err != nil || codes(kept) != "MANIFEST_REPLACED" {
		t.Fatalf("%+v %v", kept, err)
	}
	// One that says the same stays, with whatever else it says.
	own := `{"schema":1,"name":"mine","profile":"python-web","start":["python3","app.py"],"health":"/","resources":{"memory_mib":256}}`
	scope, r = f.conversation("same", map[string]string{"app.py": "print(1)\n", ManifestFile: own}, spec)
	kept, err = f.host.Keep(ctx(), KeepOrder{Scope: scope, ServiceID: r.ServiceID, By: "alice"})
	if err != nil || codes(kept) != "" {
		t.Fatalf("%+v %v", kept, err)
	}
	if file, err := f.host.File(ctx(), alice, kept.Unit.ID, 1, ManifestFile); err != nil || file.Content != own {
		t.Fatalf("%+v %v", file, err)
	}
	// A directory that is gone: kept as it runs, and a package brings source.
	scope, r = f.conversation("gone", map[string]string{"app.py": "print(1)\n"}, spec)
	if err = os.RemoveAll(filepath.Join(scope.Workspace, "gone")); err != nil {
		t.Fatal(err)
	}
	kept, err = f.host.Keep(ctx(), KeepOrder{Scope: scope, ServiceID: r.ServiceID, By: "alice"})
	if err != nil || codes(kept) != CodeNoSource {
		t.Fatalf("%+v %v", kept, err)
	}
	id := kept.Unit.ID
	v := f.ready(id)
	if v.CurrentVersion != 0 || v.LatestVersion != 0 || v.Profile != "python-web" {
		t.Fatalf("%+v", v)
	}
	_, err = f.host.Restart(ctx(), alice, id, "alice")
	wantCode(t, err, CodeNoSource)
	_, err = f.host.Export(ctx(), alice, id, KindSource, 0, "")
	wantCode(t, err, CodeNoSource)
	_, err = f.host.Edit(ctx(), alice, id, Edit{Put: app("x")})
	wantCode(t, err, CodeNoSource)
	if v = f.ready(id); v.Generation != 1 {
		t.Fatalf("what runs was touched: %+v", v)
	}
	_, versions, err = f.host.Versions(ctx(), alice, id)
	if err != nil || len(versions) != 0 {
		t.Fatalf("%v %v", versions, err)
	}
	// A directory replaced by a link leads nowhere: not the project's, and not
	// the one it is in.
	scope, r = f.conversation("linked", map[string]string{"app.py": "print(1)\n"}, spec)
	outside := filepath.Join(f.dir, "outside")
	if err = errors.Join(os.RemoveAll(filepath.Join(scope.Workspace, "linked")), os.MkdirAll(outside, 0o700), os.WriteFile(filepath.Join(outside, "other-accounts.txt"), []byte("x"), 0o600), os.Symlink(outside, filepath.Join(scope.Workspace, "linked"))); err != nil {
		t.Fatal(err)
	}
	kept, err = f.host.Keep(ctx(), KeepOrder{Scope: scope, ServiceID: r.ServiceID, By: "alice"})
	if err != nil || codes(kept) != CodeNoSource {
		t.Fatalf("%+v %v", kept, err)
	}
	scope, r = f.conversation("moved", map[string]string{"app.py": "print(1)\n"}, spec)
	theirs := filepath.Join(f.dir, "another-workspace")
	if err = errors.Join(os.MkdirAll(filepath.Join(theirs, "moved"), 0o700), os.WriteFile(filepath.Join(theirs, "moved", "app.py"), []byte("another account's"), 0o600), os.Rename(scope.Workspace, scope.Workspace+"-aside"), os.Symlink(theirs, scope.Workspace)); err != nil {
		t.Fatal(err)
	}
	kept, err = f.host.Keep(ctx(), KeepOrder{Scope: scope, ServiceID: r.ServiceID, By: "alice"})
	if err != nil || codes(kept) != CodeNoSource {
		t.Fatalf("%+v %v", kept, err)
	}
	if bytes.Contains(everything(t, f.store.dir), []byte("another account's")) {
		t.Fatal("a file of another workspace was stored")
	}
}

// A website that was stopped when it was kept is a standing service all the
// same: once it is started it does not expire with its conversation's lease.
func TestKeepingAStoppedWebsite(t *testing.T) {
	f := newFixture(t)
	scope, r := f.conversation("site", map[string]string{"app.py": "print(1)\n"}, webservice.Spec{Profile: "python-web", StartArgv: []string{"python3", "app.py"}, LeaseSeconds: 3600})
	if _, err := f.manager.Execute(ctx(), scope, webservice.Request{Action: "stop", OperationID: "stop", ServiceID: r.ServiceID}); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for state := ""; state != "stopped"; {
		raw, err := f.manager.Execute(ctx(), scope, webservice.Request{Action: "status", ServiceID: r.ServiceID})
		if err != nil || time.Now().After(deadline) {
			t.Fatalf("%s %v", raw, err)
		}
		var now webservice.Record
		_ = json.Unmarshal(raw, &now)
		state = now.State
		time.Sleep(5 * time.Millisecond)
	}
	kept, err := f.host.Keep(ctx(), KeepOrder{Scope: scope, ServiceID: r.ServiceID, By: "alice"})
	if err != nil {
		t.Fatal(err)
	}
	if v, err := f.host.View(ctx(), alice, kept.Unit.ID); err != nil || v.State != "stopped" || v.ServiceID != r.ServiceID {
		t.Fatalf("%+v %v", v, err)
	}
	if _, err = f.host.Start(ctx(), alice, kept.Unit.ID, "alice"); err != nil {
		t.Fatal(err)
	}
	v := f.wait(kept.Unit.ID, "a lease that does not end", func(v View) bool { return v.State == "ready" && v.ExpiresAt == nil })
	if v.ServiceID != r.ServiceID || f.lastLaunch().Record.LeaseID != r.LeaseID {
		t.Fatalf("%+v", v)
	}
}

// Where an administrator bounds how long a standing service runs, one whose
// time is over is started anew, also where what was built of it is kept.
func TestAServiceWhoseTimeIsOverIsStartedAgain(t *testing.T) {
	for name, project := range map[string]map[string]string{"plain": plainProject(), "built": builtProject()} {
		f := newFixture(t, buildsHere)
		policy := f.manager.Settings().Settings
		policy.MaxServiceLeaseSeconds = 2
		if _, err := f.manager.UpdateSettings(ctx(), policy); err != nil {
			t.Fatal(err)
		}
		id := f.imported(alice, project, true).Unit.ID
		first, lease := f.ready(id), f.lastLaunch().Record.LeaseID
		if first.ExpiresAt == nil {
			t.Fatalf("%s: %+v", name, first)
		}
		f.wait(id, "the end of it", func(v View) bool { return v.State == "expired" })
		if _, err := f.host.Start(ctx(), alice, id, "alice"); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		v := f.wait(id, "a second life", func(v View) bool { return v.State == "ready" && v.Generation == 2 })
		if v.ServiceID != first.ServiceID || f.lastLaunch().Record.LeaseID != lease {
			t.Fatalf("%s: %+v, on lease %s, not %s", name, v, f.lastLaunch().Record.LeaseID, lease)
		}
		f.close()
	}
}

// A website that cannot be kept stays the conversation's, and nothing of the
// attempt is left.
func TestKeepingThatIsRefusedLeavesNothing(t *testing.T) {
	f := newFixture(t)
	spec := webservice.Spec{Profile: "python-web", StartArgv: []string{"python3", "app.py"}}
	scope, r := f.conversation("site", map[string]string{"app.py": "print(1)\n"}, spec)
	policy := f.manager.Settings().Settings
	policy.MaxServicesPerUser = 1
	if _, err := f.manager.UpdateSettings(ctx(), policy); err != nil {
		t.Fatal(err)
	}
	taken := f.imported(alice, plainProject(), false).Unit.ID
	_, err := f.host.Keep(ctx(), KeepOrder{Scope: scope, ServiceID: r.ServiceID, By: "alice"})
	wantCode(t, err, CodeQuotaExceeded)
	foreign := scope
	foreign.Owner = bob
	_, err = f.host.Keep(ctx(), KeepOrder{Scope: foreign, ServiceID: r.ServiceID, By: "bob"})
	wantCode(t, err, "NOT_FOUND")
	_, err = f.host.Keep(ctx(), KeepOrder{Scope: scope, ServiceID: "ws_nothing", By: "alice"})
	wantCode(t, err, "NOT_FOUND")
	if units, err := f.host.Units(ctx(), alice, nil); err != nil || len(units) != 1 || units[0].ID != taken {
		t.Fatalf("%v %v", units, err)
	}
	if _, err = f.manager.Execute(ctx(), scope, webservice.Request{Action: "status", ServiceID: r.ServiceID}); err != nil {
		t.Fatal(err)
	}
	if done, err := f.host.Delete(ctx(), alice, taken, ""); err != nil || !done {
		t.Fatal(done, err)
	}
	if _, err = f.host.Keep(ctx(), KeepOrder{Scope: scope, ServiceID: r.ServiceID, By: "alice"}); err != nil {
		t.Fatal(err)
	}
}

// A process that ends while a website is being kept leaves one or the other.
func TestKeepingIsFinishedByTheNextProcess(t *testing.T) {
	f := newFixture(t)
	spec := webservice.Spec{Profile: "python-web", StartArgv: []string{"python3", "app.py"}}
	scope, r := f.conversation("site", map[string]string{"app.py": "print(1)\n"}, spec)
	kept, err := f.host.Keep(ctx(), KeepOrder{Scope: scope, ServiceID: r.ServiceID, By: "alice"})
	if err != nil {
		t.Fatal(err)
	}
	half := newUnit(alice, "", "没留成", OriginKeep, "alice")
	half.Session, half.Service, half.State = scope.Session, "ws_never_adopted", UnitKeeping
	if _, err = f.store.create(ctx(), half, nil, nil, 100); err != nil {
		t.Fatal(err)
	}
	if _, err = f.store.update(ctx(), kept.Unit.ID, func(u *Unit) error { u.State = UnitKeeping; return nil }); err != nil {
		t.Fatal(err)
	}
	lost := f.imported(alice, plainProject(), true).Unit.ID
	f.ready(lost)
	service := f.unit(lost).Service
	if _, err = f.store.update(ctx(), lost, func(u *Unit) error { u.Service = ""; return nil }); err != nil {
		t.Fatal(err)
	}
	f.reopen()
	if u := f.unit(kept.Unit.ID); u.State != UnitActive || u.Service != r.ServiceID {
		t.Fatalf("%+v", u)
	}
	if _, err = f.store.byID(ctx(), half.ID); code(err) != CodeNotFound {
		t.Fatalf("what was never kept is there: %v", err)
	}
	if u := f.unit(lost); u.Service != service {
		t.Fatalf("a started service was forgotten: %+v", u)
	}
	if v := f.ready(lost); v.Generation != 1 || f.launchCount() != 2 {
		t.Fatalf("%+v after %d launches", v, f.launchCount())
	}
}

// ---- versions ----

func TestEditingAndComparingVersions(t *testing.T) {
	f := newFixture(t)
	id := f.imported(alice, plainProject(), false).Unit.ID
	v, err := f.host.Edit(ctx(), alice, id, Edit{Base: 1, Note: " 说明 ", By: "alice", Put: []EditedFile{{Path: "app.py", Content: []byte("print('hello')\nprint('more')\n")}, {Path: "bin/tool", Content: []byte("#!/bin/sh\n")}, {Path: "data.bin", Content: []byte{0, 1, 2}}, {Path: "run.sh", Content: []byte("#!/bin/sh\nexec python3 app.py\n"), Exec: ptr(false)}}, Delete: []string{"lib/util.py"}})
	if err != nil || v.Number != 2 || v.Note != "说明" || v.Added != 2 || v.Modified != 2 || v.Deleted != 1 || v.CreatedBy != "alice" || v.Source != SourceEdit {
		t.Fatalf("%+v %v", v, err)
	}
	d, err := f.host.Diff(ctx(), alice, id, 2, 0, "")
	if err != nil || d.Base != 1 || len(d.Changes) != 5 {
		t.Fatalf("%+v %v", d, err)
	}
	d, err = f.host.Diff(ctx(), alice, id, 2, 1, "app.py")
	if err != nil || d.Added != 1 || d.Removed != 0 || !strings.Contains(d.Patch, "+print('more')") {
		t.Fatalf("%+v %v", d, err)
	}
	if d, err = f.host.Diff(ctx(), alice, id, 1, 2, "app.py"); err != nil || d.Removed != 1 {
		t.Fatalf("%+v %v", d, err)
	}
	if d, err = f.host.Diff(ctx(), alice, id, 2, 1, "data.bin"); err != nil || !d.Binary || d.Patch != "" {
		t.Fatalf("%+v %v", d, err)
	}
	if d, err = f.host.Diff(ctx(), alice, id, 1, 0, ""); err != nil || d.Base != 0 || len(d.Changes) != 5 {
		t.Fatalf("%+v %v", d, err)
	}
	_, err = f.host.Diff(ctx(), alice, id, 2, 1, "资料/说明.txt")
	wantCode(t, err, CodeNotFound)
	_, err = f.host.Diff(ctx(), alice, id, 2, 9, "")
	wantCode(t, err, CodeNotFound)
	file, err := f.host.File(ctx(), alice, id, 2, "data.bin")
	if err != nil || !file.Binary || file.Content != "" {
		t.Fatalf("%+v %v", file, err)
	}
	if file, err = f.host.File(ctx(), alice, id, 2, "bin/tool"); err != nil || !file.File.Exec {
		t.Fatalf("%+v %v", file, err)
	}
	if file, err = f.host.File(ctx(), alice, id, 2, "run.sh"); err != nil || file.File.Exec {
		t.Fatalf("%+v %v", file, err)
	}
	for _, path := range []string{"lib/util.py", "../../units.db", "/etc/passwd", ""} {
		_, err = f.host.File(ctx(), alice, id, 2, path)
		wantCode(t, err, CodeNotFound)
	}
	// What somebody else stored meanwhile is named.
	_, err = f.host.Edit(ctx(), alice, id, Edit{Base: 1, Put: app("print('mine')\n")})
	wantCode(t, err, CodeVersionStale)
	var e *webservice.Error
	if errors.As(err, &e); fmt.Sprint(e.Details["changed"]) != "[app.py bin/tool data.bin lib/util.py run.sh]" || e.Details["latest"] != 2 {
		t.Fatalf("%v", e.Details)
	}
	_, err = f.host.Edit(ctx(), alice, id, Edit{Base: 2, Put: app("print('hello')\nprint('more')\n")})
	wantCode(t, err, CodeNoChanges)
	for name, edit := range map[string]Edit{
		"nothing":                {Base: 2},
		"outside":                {Base: 2, Put: []EditedFile{{Path: "../x", Content: []byte("x")}}},
		"absolute":               {Base: 2, Put: []EditedFile{{Path: "/x", Content: []byte("x")}}},
		"a directory":            {Base: 2, Put: []EditedFile{{Path: "x/", Content: []byte("x")}}},
		"a secret file":          {Base: 2, Put: []EditedFile{{Path: ".env", Content: []byte("x")}}},
		"dependencies":           {Base: 2, Put: []EditedFile{{Path: "node_modules/x.js", Content: []byte("x")}}},
		"the platform's own":     {Base: 2, Put: []EditedFile{{Path: OriginFile, Content: []byte("{}")}}},
		"a file as a directory":  {Base: 2, Put: []EditedFile{{Path: "app.py/x", Content: []byte("x")}}},
		"twice":                  {Base: 2, Put: []EditedFile{{Path: "a", Content: []byte("x")}, {Path: "./a", Content: []byte("y")}}},
		"put and deleted":        {Base: 2, Put: app("x"), Delete: []string{"app.py"}},
		"deleting what is not":   {Base: 2, Delete: []string{"not-there"}},
		"without its manifest":   {Base: 2, Delete: []string{ManifestFile}},
		"with a broken manifest": {Base: 2, Put: []EditedFile{{Path: ManifestFile, Content: []byte("{")}}},
		"a secret's value":       {Base: 2, Put: []EditedFile{{Path: ManifestFile, Content: []byte(`{"schema":1,"profile":"python-web","start":["python3","app.py"],"env":[{"name":"K","secret":true,"value":"v"}]}`)}}},
		"too long a note":        {Base: 2, Note: strings.Repeat("长", 1001), Put: app("x")},
		"too large":              {Base: 2, Put: []EditedFile{{Path: "a", Content: make([]byte, MaxEditBytes+1)}}},
	} {
		if _, err := f.host.Edit(ctx(), alice, id, edit); code(err) != CodeInvalidArgument {
			t.Errorf("%s: %v", name, err)
		}
	}
	if v, err := f.host.View(ctx(), alice, id); err != nil || v.LatestVersion != 2 {
		t.Fatalf("%+v %v", v, err)
	}
	// A changed manifest is what the version is.
	if v, err = f.host.Edit(ctx(), alice, id, Edit{Base: 2, Put: []EditedFile{{Path: ManifestFile, Content: []byte(strings.Replace(plainManifest, "/health", "/alive", 1))}}}); err != nil || v.Manifest.Health != "/alive" {
		t.Fatalf("%+v %v", v, err)
	}
}

// The directory a version runs from has everything a build needs: times,
// execute bits, the same content as the version, and nothing besides.
func TestAVersionIsLaidOutAsItIs(t *testing.T) {
	f := newFixture(t)
	id := f.imported(alice, merged(plainProject(), map[string]string{"a/b/c/d.txt": "deep", "empty.txt": ""}), false).Unit.ID
	_, tree, err := f.host.Files(ctx(), alice, id, 1)
	if err != nil {
		t.Fatal(err)
	}
	// Who lays a version out has the unit's turn: a look at it meanwhile would
	// take the directory for a leftover.
	unlock, err := f.host.locks.lock(ctx(), id)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	dir, err := f.store.materialize(ctx(), id, tree)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(dir, f.store.workRoot()+string(filepath.Separator)+id) {
		t.Fatal(dir)
	}
	found := 0
	err = filepath.WalkDir(dir, func(name string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		found++
		rel, _ := filepath.Rel(dir, name)
		file, ok := tree.Find(filepath.ToSlash(rel))
		info, statErr := os.Stat(name)
		data, readErr := os.ReadFile(name)
		if !ok || statErr != nil || readErr != nil || measure(data).Hash != file.Hash || !info.ModTime().Equal(file.Time) || (info.Mode().Perm()&0o111 != 0) != file.Exec {
			t.Errorf("%s: %v %v %v", rel, ok, info, errors.Join(statErr, readErr))
		}
		return nil
	})
	if err != nil || found != len(tree) {
		t.Fatalf("%d of %d files: %v", found, len(tree), err)
	}
	f.store.dropWork(id, dir)
	if len(f.workDirs()) != 1 {
		t.Fatal("a directory that is needed was removed")
	}
	f.store.dropWork(id)
	f.noWork()
	for _, unit := range []string{"", "..", "wu_../x", "a/b", "wu_A"} {
		if _, err = f.store.materialize(ctx(), unit, tree); err == nil {
			t.Errorf("%q was laid out", unit)
		}
	}
}

// Changes are told to whoever listens: a record's with the record, a unit's
// without, and to the account it belongs to.
func TestChangesAreAnnounced(t *testing.T) {
	f := newFixture(t)
	events := make(chan Event, 1000)
	cancel := f.host.Subscribe(func(e Event) { events <- e })
	id := f.imported(alice, plainProject(), true).Unit.ID
	f.ready(id)
	deadline := time.After(5 * time.Second)
	unit, ready, over := false, false, false
	for !unit || !ready || !over {
		select {
		case e := <-events:
			if e.Unit != id || e.Owner != alice || e.Agent != "agent-1" || e.Record != nil && e.Run != nil {
				t.Fatalf("%+v", e)
			}
			unit = unit || e.Record == nil && e.Run == nil
			ready = ready || e.Record != nil && e.Record.State == "ready"
			over = over || e.Run != nil && e.Run.Over()
		case <-deadline:
			t.Fatalf("unit %v, ready %v, over %v", unit, ready, over)
		}
	}
	cancel()
	// A conversation's own website is none of it.
	scope, _ := f.conversation("site", map[string]string{"app.py": "print(1)\n"}, webservice.Spec{Profile: "python-web", StartArgv: []string{"python3", "app.py"}})
	_ = scope
	if Of(f.manager) != f.host || Of(nil) != nil {
		t.Fatal("the manager does not know its host")
	}
	manager := f.manager
	f.close()
	if Of(manager) != nil {
		t.Fatal("a closed host is still found")
	}
}
