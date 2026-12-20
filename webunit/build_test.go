package webunit

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yosukeno/pogo/webservice"
)

// What has build steps is built before it is started: by the manager, which
// also goes back from a version that does not answer. A unit only has to keep
// the source in place meanwhile and to notice what came of it.

func builtProject() map[string]string {
	return map[string]string{
		ManifestFile: `{"schema":1,"name":"built","profile":"go-web","version":"1.26","build":[{"toolchain":"go","argv":["go","build","-o","app","."]}],"artifact":{"include":["app"],"entry":"app"},"start":["{{ARTIFACT}}"],"health":"/health"}`,
		"go.mod":     "module built\n",
		"main.go":    "package main\n",
		"gen.sh!":    "#!/bin/sh\n",
	}
}

func buildsHere(f *fixture) { f.platform.building = true }

func source(text string) []EditedFile {
	return []EditedFile{{Path: "main.go", Content: []byte(text)}}
}

// build is the runner's build of a version, by its source, as it is now.
func (f *fixture) build(content string) fakeBuild {
	f.t.Helper()
	f.platform.mu.Lock()
	defer f.platform.mu.Unlock()
	for _, b := range f.platform.builds {
		if b.source["main.go"] == content {
			return *b
		}
	}
	f.t.Fatalf("nothing was built of %q", content)
	return fakeBuild{}
}

func TestAServiceWithBuildStepsIsBuiltFirst(t *testing.T) {
	f := newFixture(t, buildsHere)
	if p := f.host.Platform(); !p.Profiles[2].Build || p.Profiles[0].Build {
		t.Fatalf("%+v", p)
	}
	f.set(func(p *fakePlatform) { p.holdBuild = true })
	made := f.imported(alice, builtProject(), true)
	if made.StartError != nil {
		t.Fatal(made.StartError)
	}
	id := made.Unit.ID
	v := f.wait(id, "the build", func(v View) bool {
		return v.Activation != nil && v.Activation.Build != nil && v.Activation.Build.State == webservice.RunBuilding
	})
	if v.Activation.State != "building" || !v.Busy || v.State != "preparing" || v.Generation != 1 || len(v.Activation.Build.Steps) != 3 {
		t.Fatalf("%+v %+v", v, v.Activation)
	}
	// The runner may ask for the source as long as the build is not over.
	f.host.look(ctx(), id)
	if dirs := f.workDirs(); len(dirs) != 1 {
		t.Fatalf("%v", dirs)
	}
	built := time.Now().Truncate(time.Millisecond)
	f.set(func(p *fakePlatform) { p.holdBuild = false })
	if v = f.ready(id); v.Busy || v.CurrentVersion != 1 || v.Generation != 1 || v.LastError != nil || v.StartedAt == nil || v.StartedAt.Before(built) {
		t.Fatalf("%+v, built at %s", v, built)
	}
	f.noWork()
	b := f.build("package main\n")
	if !b.exec["gen.sh"] || b.exec["main.go"] || b.source["go.mod"] != "module built\n" || b.request.ServiceID != v.ServiceID || b.request.Scope != "unit:"+id {
		t.Fatalf("%+v", b)
	}
	if l := f.lastLaunch(); l.Record.Artifact == nil || l.Record.Artifact.Digest != b.result() || len(l.Archive) != 0 {
		t.Fatalf("%+v", l.Record.Artifact)
	}
	// The result is kept with the version it was made of.
	_, one, err := f.host.VersionDetail(ctx(), alice, id, 1)
	if err != nil || one.Outcome == nil || one.Outcome.State != "ready" || one.Result == nil || one.Result.Digest != b.result() || one.Result.Entry != "app" {
		t.Fatalf("%+v %+v %v", one.Outcome, one.Result, err)
	}
	if digests, err := f.store.Results(ctx(), alice, id); err != nil || len(digests) != 1 || digests[0] != b.result() {
		t.Fatalf("%v %v", digests, err)
	}
	// Starting it again builds nothing and reads no source: the result is there.
	if _, err = f.host.Restart(ctx(), alice, id, "alice"); err != nil {
		t.Fatal(err)
	}
	if dirs := f.workDirs(); len(dirs) != 0 {
		t.Fatalf("%v", dirs)
	}
	if v = f.wait(id, "the restart", func(v View) bool { return v.State == "ready" && v.Generation == 2 && v.Activation == nil }); v.CurrentVersion != 1 {
		t.Fatalf("%+v", v)
	}
	builds, err := f.host.Builds(ctx(), alice, id)
	if err != nil || len(builds) != 2 || readsSource(builds[0].BuildRun) || !readsSource(builds[1].BuildRun) || builds[0].Version != 1 || builds[1].Version != 1 || f.buildCount() != 1 {
		t.Fatalf("%+v %v", builds, err)
	}
	// Of the two it is the first that says how the version was built.
	if _, one, err = f.host.VersionDetail(ctx(), alice, id, 1); err != nil || one.BuildID != builds[1].ID {
		t.Fatalf("%q %v", one.BuildID, err)
	}
	if _, err = f.host.Stop(ctx(), alice, id, "alice"); err != nil {
		t.Fatal(err)
	}
	f.wait(id, "stopped", func(v View) bool { return v.State == "stopped" })
	if done, err := f.host.Delete(ctx(), alice, id, "alice"); err != nil || !done {
		t.Fatalf("%v %v", done, err)
	}
}

func (f *fixture) buildCount() int {
	f.platform.mu.Lock()
	defer f.platform.mu.Unlock()
	return len(f.platform.builds)
}

// The results of the versions kept whole are kept: the one in use, the one
// before it, the newest. Any other keeps only its record (records.go), and its
// result goes with its files.
func TestWhichResultsAreKept(t *testing.T) {
	f := newFixture(t, buildsHere)
	id := f.imported(alice, builtProject(), true).Unit.ID
	f.ready(id)
	use := func(number int) View {
		t.Helper()
		if _, err := f.host.Activate(ctx(), alice, id, number, "alice"); err != nil {
			t.Fatal(err)
		}
		return f.wait(id, "version", func(v View) bool {
			return v.State == "ready" && v.CurrentVersion == number && v.Activation == nil
		})
	}
	// kept waits until exactly these versions have a result, and the runner holds
	// what they have and nothing else.
	kept := func(want ...int) {
		t.Helper()
		for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
			_, versions, err := f.host.Versions(ctx(), alice, id)
			if err != nil {
				t.Fatal(err)
			}
			have, held := []int{}, 0
			f.platform.mu.Lock()
			for _, v := range versions {
				if v.Result != nil {
					have = append(have, v.Number)
					if f.platform.results[v.Result.Digest] {
						held++
					}
				}
			}
			runner := len(f.platform.results)
			f.platform.mu.Unlock()
			if slices.Equal(have, want) && held == len(want) && runner == len(want) {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("versions %v have results, the runner holds %d of them and %d in all; want %v", have, held, runner, want)
			}
		}
	}
	for n := 2; n <= 8; n++ {
		if _, err := f.host.Edit(ctx(), alice, id, Edit{Base: n - 1, Put: source(fmt.Sprintf("package main // %d\n", n))}); err != nil {
			t.Fatal(err)
		}
		use(n)
	}
	kept(8, 7)
	if v := f.ready(id); v.PreviousVersion != 7 {
		t.Fatalf("%+v", v)
	}
	if got := f.keepsOf(id); got != "8:files 7:files 6:record 5:record 4:record 3:record 2:record 1:record" {
		t.Fatal(got)
	}
	// The one before is gone back to without building.
	builds := f.buildCount()
	if v := use(7); v.PreviousVersion != 8 || f.buildCount() != builds {
		t.Fatalf("%d builds, were %d; %+v", f.buildCount(), builds, v)
	}
	kept(8, 7)
	// An older one keeps only its record: there is nothing of it to go back to.
	_, err := f.host.Activate(ctx(), alice, id, 4, "alice")
	wantCode(t, err, CodeVersionRecordOnly)
	f.reopen()
	f.ready(id)
	// Starting the same one again changes none of it.
	if _, err := f.host.Restart(ctx(), alice, id, "alice"); err != nil {
		t.Fatal(err)
	}
	if v := f.ready(id); v.PreviousVersion != 8 || v.CurrentVersion != 7 {
		t.Fatalf("%+v", v)
	}
	kept(8, 7)
	// A newer version is the newest: whole, with no result until it is built.
	if _, err := f.host.Edit(ctx(), alice, id, Edit{Base: 8, Put: source("package main // nine\n")}); err != nil {
		t.Fatal(err)
	}
	kept(8, 7)
	// Put into use, the one before it is 7, and 8 keeps only its record.
	if v := use(9); v.PreviousVersion != 7 || f.buildCount() != builds+1 {
		t.Fatalf("%d builds, were %d; %+v", f.buildCount(), builds, v)
	}
	kept(9, 7)
	if got := f.keepsOf(id); !strings.HasPrefix(got, "9:files 8:record 7:files 6:record") {
		t.Fatal(got)
	}
}

// What was in use before is not forgotten, however many versions come after.
func TestThePreviousVersionIsNotForgotten(t *testing.T) {
	f := newFixture(t)
	id := f.imported(alice, plainProject(), true).Unit.ID
	f.ready(id)
	f.edited(id, 1, map[string]string{"app.py": "print('two')\n"})
	if _, err := f.host.Activate(ctx(), alice, id, 2, "alice"); err != nil {
		t.Fatal(err)
	}
	f.wait(id, "version 2", func(v View) bool {
		return v.State == "ready" && v.CurrentVersion == 2 && v.PreviousVersion == 1 && v.Activation == nil
	})
	for i := 2; i < 7; i++ {
		f.edited(id, i, map[string]string{"app.py": fmt.Sprintf("print(%d)\n", i+1)})
	}
	if got := f.numbers(id); got != "[7 2 1]" {
		t.Fatal(got)
	}
	if _, err := f.host.Activate(ctx(), alice, id, 1, "alice"); err != nil {
		t.Fatal(err)
	}
}

// The result of a version goes with its files. One that is lost is built again.
func TestResultsAreKeptWithTheirVersions(t *testing.T) {
	f := newFixture(t, buildsHere)
	id := f.imported(alice, builtProject(), true).Unit.ID
	f.ready(id)
	results := []string{""}
	use := func(number int) View {
		t.Helper()
		if _, err := f.host.Activate(ctx(), alice, id, number, "alice"); err != nil {
			t.Fatal(err)
		}
		return f.wait(id, "version", func(v View) bool {
			return v.State == "ready" && v.CurrentVersion == number && v.Activation == nil
		})
	}
	for n := 1; n <= 4; n++ {
		text := "package main\n"
		if n > 1 {
			text = "package main // " + strings.Repeat("I", n) + "\n"
			if _, err := f.host.Edit(ctx(), alice, id, Edit{Base: n - 1, Put: source(text)}); err != nil {
				t.Fatal(err)
			}
			use(n)
		}
		b := f.build(text)
		results = append(results, b.result())
	}
	holds := func(want ...string) {
		t.Helper()
		for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
			f.platform.mu.Lock()
			have := len(f.platform.results) == len(want)
			for _, digest := range want {
				have = have && f.platform.results[digest]
			}
			f.platform.mu.Unlock()
			if have {
				return
			}
			if time.Now().After(deadline) {
				t.Fatal("the runner does not hold the results it should")
			}
		}
	}
	// 1 and 2 keep only their records: their results went with their files.
	time.Sleep(100 * time.Millisecond)
	holds(results[3], results[4])
	v := use(3)
	if f.buildCount() != 4 || f.lastLaunch().Record.Artifact.Digest != results[3] || f.lastLaunch().Record.Artifact.Entry != "app" {
		t.Fatalf("%d builds, %+v", f.buildCount(), f.lastLaunch().Record.Artifact)
	}
	// A new process sees to it as well.
	f.reopen()
	f.ready(id)
	time.Sleep(100 * time.Millisecond)
	holds(results[3], results[4])
	// A version that keeps only its record from then on takes its result with it.
	five := "package main // five\n"
	if _, err := f.host.Edit(ctx(), alice, id, Edit{Base: 4, Put: source(five)}); err != nil {
		t.Fatal(err)
	}
	use(5)
	built := f.build(five)
	holds(results[3], built.result())
	if _, err := f.host.Activate(ctx(), alice, id, 4, "alice"); code(err) != CodeVersionRecordOnly {
		t.Fatal(err)
	}
	// The runner may lose one without a word: what its version says is put right
	// when the host asks for it to be kept, and it is built again.
	if err := f.store.SetResult(ctx(), alice, id, 3, &webservice.ArtifactRef{BuildID: "bld_x", Digest: strings.Repeat("9", 64), Entry: "app"}); err != nil {
		t.Fatal(err)
	}
	f.host.look(ctx(), id)
	if _, three, err := f.host.VersionDetail(ctx(), alice, id, 3); err != nil || three.Result != nil {
		t.Fatalf("%+v %v", three.Result, err)
	}
	builds := f.buildCount()
	if v = use(3); f.buildCount() != builds+1 {
		t.Fatalf("%d builds, were %d; %+v", f.buildCount(), builds, v)
	}
}

// What a build prints and how it goes is read by whoever owns the service, and
// it can be cancelled until its result is put into use.
func TestBuildsAreReadAndCancelled(t *testing.T) {
	f := newFixture(t, buildsHere)
	id := f.imported(alice, builtProject(), true).Unit.ID
	f.ready(id)
	if _, err := f.host.Edit(ctx(), alice, id, Edit{Base: 1, Put: source("package main // two\n")}); err != nil {
		t.Fatal(err)
	}
	f.set(func(p *fakePlatform) { p.holdBuild = true })
	if _, err := f.host.Activate(ctx(), alice, id, 2, "alice"); err != nil {
		t.Fatal(err)
	}
	v := f.wait(id, "the build", func(v View) bool {
		return v.Activation != nil && v.Activation.Build != nil && v.Activation.Build.State == webservice.RunBuilding
	})
	build := v.Activation.Build.ID
	builds, err := f.host.Builds(ctx(), alice, id)
	if err != nil || len(builds) != 2 || builds[0].ID != build || builds[0].Version != 2 || builds[1].Version != 1 {
		t.Fatalf("%+v %v", builds, err)
	}
	if b, err := f.host.Build(ctx(), alice, id, build); err != nil || b.ID != build || b.Version != 2 || b.Over() {
		t.Fatalf("%+v %v", b, err)
	}
	if page, err := f.host.BuildLogs(ctx(), alice, id, build, 1, "", 0); err != nil || !strings.Contains(page.Text, "main.go") {
		t.Fatalf("%+v %v", page, err)
	}
	_, err = f.host.BuildLogs(ctx(), alice, id, build, 0, "", 0)
	wantCode(t, err, "INVALID_ARGUMENT")
	for _, who := range []func() error{
		func() error { _, err := f.host.Builds(ctx(), bob, id); return err },
		func() error { _, err := f.host.Build(ctx(), bob, id, build); return err },
		func() error { _, err := f.host.BuildLogs(ctx(), bob, id, build, 1, "", 0); return err },
		func() error { _, err := f.host.CancelBuild(ctx(), bob, id, build, "bob"); return err },
	} {
		wantCode(t, who(), CodeNotFound)
	}
	other := f.imported(alice, plainProject(), false).Unit.ID
	_, err = f.host.Build(ctx(), alice, other, build)
	wantCode(t, err, webservice.CodeBuildNotFound)
	if builds, err := f.host.Builds(ctx(), alice, other); err != nil || len(builds) != 0 {
		t.Fatalf("%+v %v", builds, err)
	}
	if _, err = f.host.CancelBuild(ctx(), alice, id, build, "alice"); err != nil {
		t.Fatal(err)
	}
	v = f.wait(id, "the end of it", func(v View) bool { return v.Activation == nil })
	if v.State != "ready" || v.Generation != 1 || v.CurrentVersion != 1 || v.Failure == nil || v.Failure.Code != "OPERATION_CANCELLED" {
		t.Fatalf("%+v", v)
	}
	_, two, err := f.host.VersionDetail(ctx(), alice, id, 2)
	if err != nil || two.Outcome != nil || two.BuildID != build {
		t.Fatalf("%+v %v", two.Outcome, err)
	}
	if b, err := f.host.CancelBuild(ctx(), alice, id, build, "alice"); err != nil || b.State != webservice.RunCancelled {
		t.Fatalf("%+v %v", b, err)
	}
	f.noWork()
}

func TestABuildThatFailsLeavesWhatRuns(t *testing.T) {
	f := newFixture(t, buildsHere)
	id := f.imported(alice, builtProject(), true).Unit.ID
	f.ready(id)
	if _, err := f.host.Edit(ctx(), alice, id, Edit{Base: 1, Put: source("does not compile\n")}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.host.Activate(ctx(), alice, id, 2, "alice"); err != nil {
		t.Fatal(err)
	}
	v := f.wait(id, "the end of it", func(v View) bool { return v.Activation == nil })
	if v.State != "ready" || v.Generation != 1 || v.CurrentVersion != 1 || v.LastError != nil || f.launchCount() != 1 {
		t.Fatalf("%+v after %d launches", v, f.launchCount())
	}
	_, two, err := f.host.VersionDetail(ctx(), alice, id, 2)
	if err != nil || v.Failure == nil || v.Failure.Code != webservice.CodeBuildFailed || two.Outcome == nil || two.Outcome.State != "failed" || two.Outcome.Error.Code != webservice.CodeBuildFailed || two.Outcome.BuildID == "" || !strings.Contains(two.Outcome.Excerpt, "undefined") || two.Outcome.WaitedSeconds != 0 || two.Result != nil {
		t.Fatalf("%+v %+v %v", v.Failure, two.Outcome, err)
	}
	f.noWork()
	// The first version of a service: there is nothing that runs.
	broken := f.imported(alice, merged(builtProject(), map[string]string{"main.go": "does not compile either\n"}), true).Unit.ID
	v = f.wait(broken, "its failure", func(v View) bool { return v.Activation == nil && v.State == "failed" })
	if v.LastError == nil || v.LastError.Code != webservice.CodeBuildFailed || v.CurrentVersion != 1 {
		t.Fatalf("%+v", v)
	}
	f.noWork()
	// One that is built and then does not answer.
	f.set(func(p *fakePlatform) { p.unhealthy = func(webservice.Record) bool { return true } })
	silent := f.imported(alice, merged(builtProject(), map[string]string{"main.go": "package main // silent\n"}), true).Unit.ID
	f.wait(silent, "its failure", func(v View) bool { return v.Activation == nil && v.State == "failed" })
	if _, one, err := f.host.VersionDetail(ctx(), alice, silent, 1); err != nil || one.Outcome.Error.Code != "HEALTH_CHECK_FAILED" || one.Outcome.WaitedSeconds <= 0 || one.Outcome.DownSeconds != 0 {
		t.Fatalf("%+v %v", one.Outcome, err)
	}
}

// The manager goes back from a built version that does not answer. The unit
// takes note of that and starts nothing itself.
func TestABuiltVersionThatDoesNotAnswer(t *testing.T) {
	f := newFixture(t, buildsHere)
	id := f.imported(alice, builtProject(), true).Unit.ID
	f.ready(id)
	if _, err := f.host.Edit(ctx(), alice, id, Edit{Base: 1, Put: source("exit two\n")}); err != nil {
		t.Fatal(err)
	}
	original := f.build("package main\n")
	first := original.result()
	f.set(func(p *fakePlatform) {
		p.unhealthy = func(r webservice.Record) bool { return r.Artifact != nil && r.Artifact.Digest != first }
	})
	if _, err := f.host.Activate(ctx(), alice, id, 2, "alice"); err != nil {
		t.Fatal(err)
	}
	v := f.wait(id, "the way back", func(v View) bool { return v.State == "ready" && v.Generation == 3 && v.Activation == nil })
	if v.CurrentVersion != 1 || v.LastError != nil || f.launchCount() != 3 || f.lastLaunch().Record.Artifact.Digest != first {
		t.Fatalf("%+v after %d launches", v, f.launchCount())
	}
	_, two, err := f.host.VersionDetail(ctx(), alice, id, 2)
	if err != nil || two.Outcome == nil || two.Outcome.State != "rolled-back" || two.Outcome.Restored != 1 || two.Outcome.Error == nil || two.Outcome.Error.Code != "HEALTH_CHECK_FAILED" || two.Outcome.WaitedSeconds <= 0 || two.Outcome.DownSeconds < two.Outcome.WaitedSeconds || two.Result != nil {
		t.Fatalf("%+v %v", two.Outcome, err)
	}
	f.noWork()
	// Where that does not answer either, the service is down. The newest is 3
	// now; 2 keeps only its record.
	if _, err = f.host.Edit(ctx(), alice, id, Edit{Base: 2, Put: source("exit three\n")}); err != nil {
		t.Fatal(err)
	}
	f.set(func(p *fakePlatform) {
		p.unhealthy = func(r webservice.Record) bool { return r.Generation > 3 }
	})
	if _, err = f.host.Activate(ctx(), alice, id, 3, "alice"); err != nil {
		t.Fatal(err)
	}
	v = f.wait(id, "a failure of both", func(v View) bool { return v.State == "failed" && v.Generation == 5 && v.Activation == nil })
	if v.CurrentVersion != 1 || v.LastError == nil {
		t.Fatalf("%+v", v)
	}
	if _, three, err := f.host.VersionDetail(ctx(), alice, id, 3); err != nil || three.Outcome.State != "failed" || three.Outcome.Restored != 0 {
		t.Fatalf("%+v %v", three.Outcome, err)
	}
	f.set(func(p *fakePlatform) { p.unhealthy = nil })
	if _, err = f.host.Start(ctx(), alice, id, "alice"); err != nil {
		t.Fatal(err)
	}
	if v = f.ready(id); v.CurrentVersion != 1 || v.LastError != nil || f.lastLaunch().Record.Artifact.Digest != first {
		t.Fatalf("%+v", v)
	}
	// Stopped on the way back, it is the version it was going back to that is
	// started next.
	f.set(func(p *fakePlatform) {
		p.unhealthy = func(r webservice.Record) bool { return r.Generation > v.Generation }
	})
	if _, err = f.host.Activate(ctx(), alice, id, 3, "alice"); err != nil {
		t.Fatal(err)
	}
	f.wait(id, "the way back", func(v View) bool { return v.Activation != nil && v.Activation.State == "restoring" })
	if _, err = f.host.Stop(ctx(), alice, id, "alice"); err != nil {
		t.Fatal(err)
	}
	if v = f.wait(id, "stopped", func(v View) bool { return v.State == "stopped" }); v.CurrentVersion != 1 || v.Activation != nil {
		t.Fatalf("%+v", v)
	}
	f.noWork()
}

// A build goes on in the runner while the host restarts, and the next process
// still has the source, and notices the end.
func TestABuildSurvivesARestartOfTheHost(t *testing.T) {
	f := newFixture(t, buildsHere)
	id := f.imported(alice, builtProject(), true).Unit.ID
	f.ready(id)
	if _, err := f.host.Edit(ctx(), alice, id, Edit{Base: 1, Put: source("package main // two\n")}); err != nil {
		t.Fatal(err)
	}
	f.set(func(p *fakePlatform) { p.holdBuild = true })
	if _, err := f.host.Activate(ctx(), alice, id, 2, "alice"); err != nil {
		t.Fatal(err)
	}
	f.wait(id, "the build", func(v View) bool {
		return v.Activation != nil && v.Activation.Build != nil && v.Activation.Build.State == webservice.RunBuilding
	})
	dirs := f.workDirs()
	f.reopen()
	f.host.review()
	f.host.look(ctx(), id)
	if now := f.workDirs(); len(now) != 1 || len(dirs) != 1 || now[0] != dirs[0] {
		t.Fatalf("%v became %v", dirs, now)
	}
	if data, err := os.ReadFile(filepath.Join(dirs[0], "main.go")); err != nil || string(data) != "package main // two\n" {
		t.Fatalf("%q %v", data, err)
	}
	if v := f.wait(id, "what still runs", func(v View) bool { return v.State == "ready" }); !v.Busy || v.Generation != 1 || v.CurrentVersion != 1 || v.Activation == nil || v.Activation.Version != 2 {
		t.Fatalf("%+v", v)
	}
	f.set(func(p *fakePlatform) { p.holdBuild = false })
	if v := f.wait(id, "version 2", func(v View) bool { return v.State == "ready" && v.CurrentVersion == 2 && v.Activation == nil }); v.Generation != 2 {
		t.Fatalf("%+v", v)
	}
	f.noWork()
}

func TestStoppingEndsABuild(t *testing.T) {
	f := newFixture(t, buildsHere)
	f.set(func(p *fakePlatform) { p.holdBuild = true })
	id := f.imported(alice, builtProject(), true).Unit.ID
	building := func(v View) bool {
		return v.Activation != nil && v.Activation.Build != nil && v.Activation.Build.State == webservice.RunBuilding
	}
	f.wait(id, "the build", building)
	if _, err := f.host.Stop(ctx(), alice, id, "alice"); err != nil {
		t.Fatal(err)
	}
	v := f.wait(id, "stopped", func(v View) bool { return v.State == "stopped" })
	if v.Activation != nil || v.LastError != nil || f.launchCount() != 0 {
		t.Fatalf("%+v", v)
	}
	f.noWork()
	// A later order takes the place of an earlier one.
	if _, err := f.host.Start(ctx(), alice, id, "alice"); err != nil {
		t.Fatal(err)
	}
	f.wait(id, "another build", building)
	if _, err := f.host.Edit(ctx(), alice, id, Edit{Base: 1, Put: source("package main // two\n")}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.host.Activate(ctx(), alice, id, 2, "alice"); err != nil {
		t.Fatal(err)
	}
	f.set(func(p *fakePlatform) { p.holdBuild = false })
	if v = f.ready(id); v.CurrentVersion != 2 || f.launchCount() != 1 {
		t.Fatalf("%+v after %d launches", v, f.launchCount())
	}
	if b, l := f.build("package main // two\n"), f.lastLaunch(); l.Record.Artifact.Digest != b.result() {
		t.Fatalf("%+v", l.Record.Artifact)
	}
	f.noWork()
	// And deleting ends everything.
	f.set(func(p *fakePlatform) { p.holdBuild = true })
	if _, err := f.host.Edit(ctx(), alice, id, Edit{Base: 2, Put: source("package main // three\n")}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.host.Activate(ctx(), alice, id, 3, "alice"); err != nil {
		t.Fatal(err)
	}
	f.wait(id, "the last build", building)
	if _, err := f.host.Delete(ctx(), alice, id, "alice"); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if _, err := f.host.View(ctx(), alice, id); code(err) == CodeNotFound {
			break
		} else if time.Now().After(deadline) {
			t.Fatalf("the unit is still there: %v", err)
		}
	}
	f.noWork()
	for deadline := time.Now().Add(10 * time.Second); f.build("package main // three\n").state != webservice.BuildCancelled; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("its build goes on")
		}
	}
}

// A service that has settings of its own before it first runs is started with
// them. One that is built has the time for that: it is built and started once.
func TestABuiltServiceWithSettingsOfItsOwn(t *testing.T) {
	f := newFixture(t, buildsHere)
	id := f.imported(alice, builtProject(), false).Unit.ID
	memory := 640.0
	if _, err := f.host.SetConfig(ctx(), alice, id, ConfigPatch{Resources: map[string]*float64{"memory_mib": &memory}}); err != nil {
		t.Fatal(err)
	}
	f.set(func(p *fakePlatform) { p.holdBuild = true })
	if _, err := f.host.Start(ctx(), alice, id, "alice"); err != nil {
		t.Fatal(err)
	}
	f.set(func(p *fakePlatform) { p.holdBuild = false })
	v := f.ready(id)
	if l := f.lastLaunch(); l.Record.Runtime.MemoryMiB != 640 || l.Record.Artifact == nil || v.CurrentVersion != 1 || v.Generation != 1 || f.launchCount() != 1 {
		t.Fatalf("%+v after %d launches", l.Record.Runtime, f.launchCount())
	}
	if runs, err := f.manager.BuildRuns(f.host.scope(f.unit(id)), v.ServiceID); err != nil || len(runs) != 1 {
		t.Fatalf("%+v %v", runs, err)
	}
	f.noWork()
	if config, err := f.host.Config(ctx(), alice, id); err != nil || config.RestartRequired || config.Resources.Running.MemoryMiB != 640 {
		t.Fatalf("%+v %v", config, err)
	}
	// Other settings start what was built again, with them.
	memory = 320
	if update, err := f.host.SetConfig(ctx(), alice, id, ConfigPatch{Resources: map[string]*float64{"memory_mib": &memory}}); err != nil || !update.Restarted {
		t.Fatalf("%+v %v", update, err)
	}
	f.wait(id, "the restart", func(v View) bool { return v.Generation == 2 && v.State == "ready" && v.Activation == nil })
	if l := f.lastLaunch(); l.Record.Runtime.MemoryMiB != 320 || l.Record.Artifact == nil || f.launchCount() != 2 || f.buildCount() != 1 {
		t.Fatalf("%+v after %d launches and %d builds", l.Record.Runtime, f.launchCount(), f.buildCount())
	}
}

// What was made of a version is started where it could not be made again, as
// long as it can run and is there.
func TestAKeptResultNeedsNoBuildEnvironment(t *testing.T) {
	f := newFixture(t, buildsHere)
	id := f.imported(alice, builtProject(), true).Unit.ID
	f.ready(id)
	use := func(number int) View {
		t.Helper()
		if _, err := f.host.Activate(ctx(), alice, id, number, "alice"); err != nil {
			t.Fatal(err)
		}
		return f.wait(id, "version", func(v View) bool {
			return v.State == "ready" && v.CurrentVersion == number && v.Activation == nil
		})
	}
	for number := 2; number <= 4; number++ {
		f.edited(id, number-1, map[string]string{"main.go": fmt.Sprintf("package main // %d\n", number)})
		if number < 4 {
			use(number)
		}
	}
	// 1 keeps only its record: 3 is in use, 2 was before it, 4 is the newest.
	problems := func(want ...string) {
		t.Helper()
		got := []string{}
		for number := 2; number <= 4; number++ {
			u, v, err := f.host.VersionDetail(ctx(), alice, id, number)
			if err != nil {
				t.Fatal(err)
			}
			code := ""
			if problem := f.host.VersionRunnable(ctx(), u, v.Version); problem != nil {
				code = problem.Code
			}
			got = append(got, code)
		}
		if !slices.Equal(got, want) {
			t.Fatalf("%q, want %q", got, want)
		}
	}
	problems("", "", "")
	f.close()
	f.platform.unbuildable = true
	f.open()
	f.ready(id)
	problems("", "", "BUILD_UNAVAILABLE")
	use(2)
	use(3)
	_, err := f.host.Activate(ctx(), alice, id, 4, "alice")
	wantCode(t, err, "BUILD_UNAVAILABLE")
	// A version whose result is lost would have to be built again. That says so
	// before anything is stopped.
	if err = f.store.SetResult(ctx(), alice, id, 2, &webservice.ArtifactRef{BuildID: "bld_x", Digest: strings.Repeat("9", 64), Entry: "app"}); err != nil {
		t.Fatal(err)
	}
	f.host.look(ctx(), id)
	if _, two, err := f.host.VersionDetail(ctx(), alice, id, 2); err != nil || two.Result != nil {
		t.Fatalf("%+v %v", two.Result, err)
	}
	launches := f.launchCount()
	_, err = f.host.Activate(ctx(), alice, id, 2, "alice")
	wantCode(t, err, "BUILD_UNAVAILABLE")
	if v := f.ready(id); v.CurrentVersion != 3 || f.launchCount() != launches {
		t.Fatalf("%+v after %d launches", v, f.launchCount()-launches)
	}
	problems("BUILD_UNAVAILABLE", "", "BUILD_UNAVAILABLE")
}

// What is kept of a source that nothing is built of is started where no more of
// it can be kept, and the source itself where what is kept cannot be started.
func TestAKeptSourceOnAPlatformThatHasChanged(t *testing.T) {
	f := newFixture(t, buildsHere, func(f *fixture) { f.platform.collecting = true })
	project := merged(plainProject(), map[string]string{ManifestFile: strings.Replace(plainManifest, `"start": ["python3", "app.py"]`, `"artifact": {"include": ["."], "entry": "app.py"}, "start": ["python3", "{{ARTIFACT}}"]`, 1)})
	entry := f.imported(alice, project, true).Unit.ID
	plain := f.imported(alice, plainProject(), true).Unit.ID
	for _, id := range []string{entry, plain} {
		f.ready(id)
		if _, v, err := f.host.VersionDetail(ctx(), alice, id, 1); err != nil || v.Result == nil {
			t.Fatalf("nothing is kept: %v", err)
		}
	}
	again := func(id string) webservice.Launch {
		t.Helper()
		before, err := f.host.View(ctx(), alice, id)
		if err == nil {
			_, err = f.host.Restart(ctx(), alice, id, "alice")
		}
		if err != nil {
			t.Fatal(err)
		}
		f.wait(id, "a restart", func(v View) bool {
			return v.State == "ready" && v.Generation == before.Generation+1 && v.Activation == nil
		})
		return f.lastLaunch()
	}
	f.close()
	f.platform.unbuildable = true
	f.open()
	for _, id := range []string{entry, plain} {
		if l := again(id); l.Record.Artifact == nil || len(l.Archive) > 0 {
			t.Fatalf("%+v", l.Record.Artifact)
		}
	}
	f.close()
	f.platform.building = false
	f.open()
	if l := again(plain); l.Record.Artifact != nil || untar(t, l.Archive)["app.py"] != "print('hello')\n" {
		t.Fatalf("%+v", l.Record.Artifact)
	}
}

// An earlier version is stored again as the newest one, to go on from: with what
// was built of it, and without being put into use.
func TestAnEarlierVersionIsStoredAgain(t *testing.T) {
	f := newFixture(t, buildsHere)
	id := f.imported(alice, builtProject(), true).Unit.ID
	f.ready(id)
	f.edited(id, 1, map[string]string{"main.go": "package main // two\n"})
	if _, err := f.host.Activate(ctx(), alice, id, 2, "alice"); err != nil {
		t.Fatal(err)
	}
	f.wait(id, "version 2", func(v View) bool { return v.State == "ready" && v.CurrentVersion == 2 && v.Activation == nil })
	f.edited(id, 2, map[string]string{"main.go": "package main // three\n", "extra.txt": "x"})
	_, one, err := f.host.VersionDetail(ctx(), alice, id, 1)
	if err != nil || one.Result == nil {
		t.Fatalf("%+v %v", one.Result, err)
	}
	builds, launches := f.buildCount(), f.launchCount()
	u, v, err := f.host.Copy(ctx(), alice, id, 1, Copy{Base: 3, By: "alice"})
	if err != nil {
		t.Fatal(err)
	}
	if v.Number != 4 || v.Source != SourceCopy || v.Note != "以 "+today(1)+" 为准" || v.Label != today(4) || v.Base != 3 || v.Digest != one.Digest || v.Result == nil || *v.Result != *one.Result || v.CreatedBy != "alice" ||
		v.Modified != 1 || v.Deleted != 1 || v.Added != 0 || u.Last != 4 || u.Current != 2 {
		t.Fatalf("%+v of %+v", v, u)
	}
	// 3, the newest it was stored after, keeps only its record now: what the
	// copy changed against it is counted, the files of 3 are gone.
	_, detail, err := f.host.VersionDetail(ctx(), alice, id, 4)
	if err != nil || detail.Compared != KeepsRecord || len(detail.Changes) != detail.Files {
		t.Fatalf("%+v %v", detail, err)
	}
	time.Sleep(50 * time.Millisecond)
	if f.launchCount() != launches {
		t.Fatal("a copy was put into use")
	}
	if images, err := f.host.toolchainsOf(ctx(), u, v); err != nil || images["go"] != "sha256:image-of-go" {
		t.Fatalf("%v %v", images, err)
	}
	// What was built of it is started as it is.
	if _, err = f.host.Activate(ctx(), alice, id, 4, "alice"); err != nil {
		t.Fatal(err)
	}
	f.wait(id, "version 4", func(v View) bool { return v.State == "ready" && v.CurrentVersion == 4 && v.Activation == nil })
	if f.buildCount() != builds || f.lastLaunch().Record.Artifact.Digest != one.Result.Digest {
		t.Fatalf("%d builds, %+v", f.buildCount()-builds, f.lastLaunch().Record.Artifact)
	}
	// Nothing new, or not from the newest.
	for name, attempt := range map[string]struct {
		number int
		copy   Copy
		code   string
	}{
		"the newest":                     {4, Copy{}, CodeNoChanges},
		"one that keeps only its record": {1, Copy{}, CodeVersionRecordOnly},
		"from an older one":              {2, Copy{Base: 3}, CodeVersionStale},
		"one that is not there":          {9, Copy{}, CodeNotFound},
		"with a note that is too long":   {2, Copy{Note: ptr(strings.Repeat("长", 1001))}, CodeInvalidArgument},
	} {
		_, _, err := f.host.Copy(ctx(), alice, id, attempt.number, attempt.copy)
		if code(err) != attempt.code {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, _, err = f.host.Copy(ctx(), bob, id, 2, Copy{}); code(err) != CodeNotFound {
		t.Fatal(err)
	}
	_, v, err = f.host.Copy(ctx(), alice, id, 2, Copy{Base: 4, Note: ptr(" 回到第二版再改 "), By: "alice"})
	if err != nil || v.Number != 5 || v.Note != "回到第二版再改" {
		t.Fatalf("%+v %v", v, err)
	}
	if _, v, err = f.host.Copy(ctx(), alice, id, 4, Copy{Note: ptr("")}); err != nil || v.Note != "" {
		t.Fatalf("%+v %v", v, err)
	}
	trail := f.trail(id, "version")
	if fmt.Sprint(trail) != "[alice 2 edit alice 3 edit alice 4 copy alice 5 copy  6 copy]" {
		t.Fatal(trail)
	}
}

// A kind that cannot be built here says so, with the reason the runner gives.
func TestAKindWithoutABuildEnvironment(t *testing.T) {
	f := newFixture(t, buildsHere, func(f *fixture) { f.platform.profiles[3].Reason = "cannot build: the build image is not there" })
	java := f.imported(alice, map[string]string{
		ManifestFile:    `{"schema":1,"name":"shop","profile":"java-web","version":"17","build":[{"toolchain":"java","argv":["mvn","-q","package"]}],"artifact":{"include":["target/app.jar"],"entry":"target/app.jar"},"start":["java","-jar","{{ARTIFACT}}"]}`,
		"src/Main.java": "class Main {}\n",
	}, true)
	if java.StartError == nil || java.StartError.Code != "BUILD_UNAVAILABLE" || !strings.Contains(java.StartError.Message, "the build image is not there") {
		t.Fatalf("%+v", java.StartError)
	}
	f.noWork()
}
