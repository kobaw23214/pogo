package webunit

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yosukeno/pogo/webservice"
)

// desk is an Agent's conversation: its workspace, and what it orders from there.
type desk struct {
	f    *fixture
	work Work
	n    int
}

func (f *fixture) desk(session string) *desk {
	f.t.Helper()
	dir := filepath.Join(f.dir, "desks", session)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		f.t.Fatal(err)
	}
	return &desk{f: f, work: Work{Owner: alice, Agent: "agent-1", Session: session, Workspace: dir}}
}

// next is the conversation's next order.
func (d *desk) next() Work {
	d.n++
	w := d.work
	w.Operation = fmt.Sprintf("op-%d", d.n)
	return w
}

func (d *desk) path(name string) string {
	return filepath.Join(d.work.Workspace, filepath.FromSlash(name))
}

// write puts files into the workspace; a name ending in "!" is executable, and
// an empty content takes a file out.
func (d *desk) write(folder string, files map[string]string) {
	d.f.t.Helper()
	for name, content := range files {
		name, exec := strings.CutSuffix(name, "!")
		full := d.path(folder + "/" + name)
		if content == "" {
			if err := os.Remove(full); err != nil {
				d.f.t.Fatal(err)
			}
			continue
		}
		mode := os.FileMode(0o644)
		if exec {
			mode = 0o755
		}
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			d.f.t.Fatal(err)
		}
		if err := errors.Join(os.WriteFile(full, []byte(content), mode), os.Chmod(full, mode)); err != nil {
			d.f.t.Fatal(err)
		}
	}
}

// read is what a folder of the workspace holds but for its mark; the name of an
// executable file ends in "!", that of a link in "@", of a directory in "/".
func (d *desk) read(folder string) map[string]string {
	d.f.t.Helper()
	out := map[string]string{}
	root := d.path(folder)
	err := filepath.WalkDir(root, func(name string, e fs.DirEntry, err error) error {
		if err != nil || name == root {
			return err
		}
		rel, _ := filepath.Rel(root, name)
		rel = filepath.ToSlash(rel)
		info, err := e.Info()
		switch {
		case err != nil:
			return err
		case rel == ".pogo":
			return fs.SkipDir
		case e.IsDir():
			out[rel+"/"] = ""
		case !info.Mode().IsRegular():
			target, _ := os.Readlink(name)
			out[rel+"@"] = target
		default:
			data, err := os.ReadFile(name)
			if err != nil {
				return err
			}
			if info.Mode().Perm()&0o111 != 0 {
				rel += "!"
			}
			out[rel] = string(data)
		}
		return nil
	})
	if err != nil {
		d.f.t.Fatal(err)
	}
	return out
}

// files is read without the directories.
func (d *desk) files(folder string) map[string]string {
	out := d.read(folder)
	for name := range out {
		if strings.HasSuffix(name, "/") {
			delete(out, name)
		}
	}
	return out
}

func (d *desk) mark(folder string) Origin {
	d.f.t.Helper()
	data, err := os.ReadFile(d.path(folder + "/" + OriginFile))
	if err != nil {
		d.f.t.Fatal(err)
	}
	var o Origin
	if err = json.Unmarshal(data, &o); err != nil {
		d.f.t.Fatal(err)
	}
	return o
}

func (d *desk) checkout(unit, folder string, version int) CheckedOut {
	d.f.t.Helper()
	out, err := d.f.host.Checkout(ctx(), d.next(), unit, folder, webservice.VersionRef{Number: version})
	if err != nil {
		d.f.t.Fatalf("checkout: %v", err)
	}
	return out
}

func details(err error) map[string]any {
	var e *webservice.Error
	if errors.As(err, &e) {
		return e.Details
	}
	return nil
}

func TestAVersionIsCheckedOut(t *testing.T) {
	f := newFixture(t)
	id := f.imported(alice, plainProject(), false).Unit.ID
	u := f.unit(id)
	d := f.desk("c1")
	out := d.checkout(id, "", 0)
	if out.Unit.ID != id || out.Name != "演示" || out.Version != 1 || out.Folder != u.Slot || out.Files != len(plainProject()) || out.Bytes == 0 {
		t.Fatalf("%+v", out)
	}
	if got := d.files(u.Slot); !reflect.DeepEqual(got, plainProject()) {
		t.Fatalf("%v", got)
	}
	_, tree, err := f.host.Files(ctx(), alice, id, 1)
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range tree {
		info, err := os.Stat(d.path(u.Slot + "/" + file.Path))
		if err != nil || !info.ModTime().Equal(file.Time) {
			t.Errorf("%s: %v %v %v", file.Path, info.ModTime(), file.Time, err)
		}
	}
	v, err := f.store.version(ctx(), id, 1)
	if err != nil {
		t.Fatal(err)
	}
	if o := d.mark(u.Slot); o.Schema != 1 || o.Unit != id || o.Name != "演示" || o.Version != 1 || o.Digest != "sha256:"+v.Digest || time.Since(o.ExportedAt) > time.Minute {
		t.Fatalf("%+v", o)
	}
	// Nothing but the copy was left in the workspace.
	entries, err := os.ReadDir(d.work.Workspace)
	if err != nil || len(entries) != 1 {
		t.Fatalf("%v %v", entries, err)
	}
	// The newest one is what there is to work on, whatever is in use.
	f.edited(id, 1, map[string]string{"app.py": "print('two')\n", "lib/util.py": ""})
	d = f.desk("new-workspace")
	if out = d.checkout(id, "second/copy", 0); out.Version != 2 || out.Folder != "second/copy" {
		t.Fatalf("%+v", out)
	}
	two := merged(plainProject(), map[string]string{"app.py": "print('two')\n", "lib/util.py": ""})
	if got := d.files("second/copy"); !reflect.DeepEqual(got, two) {
		t.Fatalf("%v", got)
	}
	d = f.desk("historical-workspace")
	if out = d.checkout(id, "first", 1); out.Version != 1 || !reflect.DeepEqual(d.files("first"), plainProject()) {
		t.Fatalf("%+v", out)
	}
	// An empty directory is a place for one, as it is written.
	d = f.desk("empty-workspace")
	if err = os.MkdirAll(d.path("empty/in here"), 0o755); err != nil {
		t.Fatal(err)
	}
	if out = d.checkout(id, "./empty//in here/", 2); out.Folder != "empty/in here" || !reflect.DeepEqual(d.files("empty/in here"), two) {
		t.Fatalf("%+v", out)
	}
	for name, number := range map[string]int{"gone": 3, "negative": -1} {
		d = f.desk(name)
		_, err = f.host.Checkout(ctx(), d.next(), id, name, webservice.VersionRef{Number: number})
		wantCode(t, err, CodeNotFound)
		if _, err = os.Lstat(d.path(name)); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("something was written for a version that is not there")
		}
	}
	entriesOf, err := f.store.Audit(ctx(), alice, id)
	if err != nil {
		t.Fatal(err)
	}
	if last := entriesOf[len(entriesOf)-1]; last.Action != "checkout" || last.Detail != "2 empty-workspace" || last.Actor != "alice" {
		t.Fatalf("%+v", last)
	}
	// A website that was kept after its directory was gone has no source.
	scope, r := f.conversation("site", map[string]string{"app.py": "print('kept')\n"}, webservice.Spec{Profile: "python-web", StartArgv: []string{"python3", "app.py"}, HealthPath: "/health"})
	if err = os.RemoveAll(filepath.Join(scope.Workspace, "site")); err != nil {
		t.Fatal(err)
	}
	kept, err := f.host.Keep(ctx(), KeepOrder{Scope: scope, ServiceID: r.ServiceID, Agent: "agent-1", By: "alice"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.host.Checkout(ctx(), d.next(), kept.Unit.ID, "", webservice.VersionRef{})
	wantCode(t, err, CodeNoSource)
	_, err = f.host.Checkout(ctx(), d.next(), kept.Unit.ID, "", webservice.VersionRef{Number: 1})
	wantCode(t, err, CodeNotFound)
	// Not even a mark that was made up for it has anything proposed for it.
	d.write("made up", merged(plainProject(), map[string]string{OriginFile: fmt.Sprintf(`{"schema":1,"unit":%q,"name":"x","version":1,"exported_at":"2026-11-26T00:00:00Z","digest":"sha256:00"}`, kept.Unit.ID)}))
	_, err = f.host.Propose(ctx(), d.next(), "", "made up", "m", "", (&people{}).asking())
	if code(err) != CodeVersionStale && code(err) != CodeCheckoutConflict {
		t.Fatal(err)
	}
	if got := details(err); got["based_on"] != 1 {
		t.Fatalf("%v", got)
	}
}

// What an Agent does it does to the services that are on it, for the account
// its conversation belongs to. Any other is not there.
func TestAnAgentReachesItsOwnServicesOnly(t *testing.T) {
	f := newFixture(t, buildsHere)
	id := f.imported(alice, builtProject(), false).Unit.ID
	mine := f.desk("c1")
	mine.checkout(id, "copy", 0)
	run := func() string {
		t.Helper()
		_, run, err := f.host.BuildCopy(ctx(), mine.next(), "", "copy", webservice.PurposeArtifact)
		if err != nil {
			t.Fatal(err)
		}
		return run.ID
	}()
	asked := &people{}
	for name, change := range map[string]func(*Work){
		"another Agent":   func(w *Work) { w.Agent = "agent-2" },
		"no Agent":        func(w *Work) { w.Agent = "" },
		"another account": func(w *Work) { w.Owner = bob },
	} {
		// Its workspace even holds a copy of the service.
		w := mine.next()
		change(&w)
		_, err := f.host.Checkout(ctx(), w, id, "other", webservice.VersionRef{})
		if code(err) != CodeNotFound {
			t.Errorf("%s: checkout: %v", name, err)
		}
		for _, purpose := range []string{webservice.PurposeArtifact, webservice.PurposeTest} {
			if _, _, err = f.host.BuildCopy(ctx(), w, "", "copy", purpose); code(err) != CodeNotFound {
				t.Errorf("%s: %s: %v", name, purpose, err)
			}
		}
		if _, err = f.host.AgentBuilds(ctx(), w, id); code(err) != CodeNotFound {
			t.Errorf("%s: builds: %v", name, err)
		}
		if _, _, err = f.host.AgentBuild(ctx(), w, run); code(err) != webservice.CodeBuildNotFound {
			t.Errorf("%s: build: %v", name, err)
		}
		if _, _, err = f.host.StopBuild(ctx(), w, run); code(err) != webservice.CodeBuildNotFound {
			t.Errorf("%s: cancel: %v", name, err)
		}
		mine.write("copy", map[string]string{"main.go": "package main // changed\n"})
		if _, err = f.host.Propose(ctx(), w, "", "copy", "changed", "", asked.asking()); code(err) != CodeNotFound {
			t.Errorf("%s: propose: %v", name, err)
		}
		if f.host.Standing(ctx(), w.Owner, w.Agent) {
			t.Errorf("%s is said to have services", name)
		}
	}
	if !f.host.Standing(ctx(), alice, "agent-1") {
		t.Error("the Agent is said to have none")
	}
	if len(asked.seen()) != 0 || f.unit(id).Last != 1 {
		t.Error("something came of it")
	}
	// A service that was taken off its Agent, or is being deleted, is not the
	// Agent's any more either.
	if _, err := f.host.Move(ctx(), alice, id, "", "alice"); err != nil {
		t.Fatal(err)
	}
	_, err := f.host.Checkout(ctx(), mine.next(), id, "other", webservice.VersionRef{})
	wantCode(t, err, CodeNotFound)
	if f.host.Standing(ctx(), alice, "agent-1") {
		t.Error("a service without an Agent counts as an Agent's")
	}
	// Nor is it that of a conversation without one.
	w := mine.next()
	w.Agent = ""
	_, err = f.host.Checkout(ctx(), w, id, "other", webservice.VersionRef{})
	wantCode(t, err, CodeNotFound)
	_, _, err = f.host.AgentBuild(ctx(), w, run)
	wantCode(t, err, webservice.CodeBuildNotFound)
	if f.host.Standing(ctx(), alice, "") {
		t.Error("a conversation without an Agent is said to have services")
	}
}

// A checkout never overwrites what it did not write, or what was changed since.
func TestACheckoutOverwritesNothing(t *testing.T) {
	f := newFixture(t)
	id := f.imported(alice, plainProject(), false).Unit.ID
	other := f.imported(alice, merged(plainProject(), map[string]string{"app.py": "print('another')\n"}), false).Unit.ID
	f.edited(id, 1, map[string]string{"app.py": "print('two')\n", "lib/util.py": "", "new/more.txt": "more\n", "run.sh": "#!/bin/sh\nexec true\n"})
	type test struct {
		change  func(d *desk)
		reason  string
		basedOn int
		changed []string
	}
	tests := map[string]test{
		"a file was changed":         {func(d *desk) { d.write("copy", map[string]string{"app.py": "print('mine')\n"}) }, "edited", 1, []string{"app.py"}},
		"a file was added":           {func(d *desk) { d.write("copy", map[string]string{"lib/mine.py": "1\n"}) }, "edited", 1, []string{"lib/mine.py"}},
		"a file was deleted":         {func(d *desk) { d.write("copy", map[string]string{"lib/util.py": ""}) }, "edited", 1, []string{"lib/util.py"}},
		"a file was made executable": {func(d *desk) { _ = os.Chmod(d.path("copy/app.py"), 0o755) }, "edited", 1, []string{"app.py"}},
		"a file became a link": {func(d *desk) {
			_ = os.Remove(d.path("copy/app.py"))
			_ = os.Symlink("lib/util.py", d.path("copy/app.py"))
		}, "edited", 1, []string{"app.py"}},
		"a link was added": {func(d *desk) { _ = os.Symlink("app.py", d.path("copy/extra.py")) }, "edited", 1, []string{"extra.py"}},
		"several things were done": {func(d *desk) {
			d.write("copy", map[string]string{"z.py": "z\n", "app.py": "", "lib/util.py": "VALUE = 2\n"})
		}, "edited", 1, []string{"app.py", "lib/util.py", "z.py"}},
		"it is a copy of another one": {func(d *desk) { _ = os.RemoveAll(d.path("copy")); d.checkout(other, "copy", 0) }, "not-a-copy", 0, nil},
		"the mark is gone":            {func(d *desk) { _ = os.Remove(d.path("copy/" + OriginFile)) }, "not-a-copy", 0, nil},
		"the mark says nothing":       {func(d *desk) { d.write("copy", map[string]string{OriginFile: "{}"}) }, "not-a-copy", 0, nil},
		"the mark is a directory": {func(d *desk) {
			_ = os.Remove(d.path("copy/" + OriginFile))
			_ = os.Mkdir(d.path("copy/"+OriginFile), 0o755)
		}, "not-a-copy", 0, nil},
		"the mark is larger than a mark": {func(d *desk) { d.write("copy", map[string]string{OriginFile: strings.Repeat(" ", 1<<20)}) }, "not-a-copy", 0, nil},
		"there are other files": {func(d *desk) {
			_ = os.RemoveAll(d.path("copy"))
			d.write("copy", map[string]string{"notes.txt": "mine\n"})
		}, "not-a-copy", 0, nil},
		"there is a file in the place": {func(d *desk) {
			_ = os.RemoveAll(d.path("copy"))
			_ = os.WriteFile(d.path("copy"), []byte("mine\n"), 0o644)
		}, "not-a-copy", 0, nil},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			d := f.desk(strings.ReplaceAll(name, " ", "-"))
			d.checkout(id, "copy", 1)
			tc.change(d)
			before, mark := d.read("."), []byte(nil)
			if data, err := os.ReadFile(d.path("copy/" + OriginFile)); err == nil {
				mark = data
			}
			for _, number := range []int{1, 2, 0} {
				out, err := f.host.Checkout(ctx(), d.next(), id, "copy", webservice.VersionRef{Number: number})
				if tc.reason == "edited" && number != 2 {
					if err != nil || !out.Reused || out.Version != 1 {
						t.Fatalf("reopen: %+v %v", out, err)
					}
				} else {
					wantCode(t, err, CodeCheckoutConflict)
					if got := details(err); got["project_root"] != "copy" {
						t.Fatal(got)
					}
				}
			}
			if tc.reason == "edited" {
				info, err := f.host.WorkspaceCopy(ctx(), d.work, "copy")
				if err != nil || info.ChangedCount != len(tc.changed) {
					t.Fatalf("changes: %+v %v", info, err)
				}
			}
			if after := d.read("."); !reflect.DeepEqual(after, before) {
				t.Fatalf("it was changed: %v, was %v", after, before)
			}
			if data, err := os.ReadFile(d.path("copy/" + OriginFile)); err == nil && string(data) != string(mark) {
				t.Fatalf("its mark was changed: %s", data)
			}
		})
	}
	t.Run("beneath a file", func(t *testing.T) {
		d := f.desk("beneath")
		if err := os.WriteFile(d.path("at"), []byte("mine\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		_, err := f.host.Checkout(ctx(), d.next(), id, "at/copy", webservice.VersionRef{Number: 1})
		wantCode(t, err, CodeCheckoutConflict)
		if details(err)["reason"] != "not-a-copy" {
			t.Fatal(err)
		}
	})
	t.Run("many files", func(t *testing.T) {
		d := f.desk("many")
		d.checkout(id, "copy", 1)
		for i := range conflictFiles + 7 {
			d.write("copy", map[string]string{fmt.Sprintf("mine-%03d.txt", i): "x"})
		}
		info, err := f.host.WorkspaceCopy(ctx(), d.work, "copy")
		if err != nil || info.ChangedCount != conflictFiles+7 {
			t.Fatalf("changed count: %+v %v", info, err)
		}
		if len(info.Changes) != copyChangesListed || info.ChangesOmitted != conflictFiles+7-copyChangesListed || info.Changes[0] != (CopyChange{Path: "mine-000.txt", Status: Added}) {
			t.Fatalf("listed: %d %d %+v", len(info.Changes), info.ChangesOmitted, info.Changes[0])
		}

	})
}

// The remembered file index still gives exact local changes and conflict paths
// after version retention has removed the source version from the service.
func TestAPrunedBaseStillDescribesTheSharedCopy(t *testing.T) {
	f := newFixture(t)
	id := f.imported(alice, plainProject(), false).Unit.ID
	f.edited(id, 1, map[string]string{"app.py": "print(2)\n"})
	d := f.desk("c1")
	d.checkout(id, "copy", 2)
	d.write("copy", map[string]string{"app.py": "print('local')\n", "mine.txt": "mine", "node_modules/x/index.js": "ignored"})
	for i := 2; i < 25; i++ {
		f.edited(id, i, map[string]string{"app.py": fmt.Sprintf("print(%d)\n", i+1)})
	}
	if _, err := f.store.version(ctx(), id, 2); code(err) != CodeNotFound {
		t.Fatal("base version was not pruned")
	}
	out := d.checkout(id, "", 0)
	if !out.Reused || out.Folder != "copy" || out.Version != 2 || out.Latest != 25 {
		t.Fatalf("%+v", out)
	}
	info, err := f.host.WorkspaceCopy(ctx(), d.work, "copy/app.py")
	if err != nil || info.ChangedCount != 2 || !slices.Equal(info.Conflicts, []string{"app.py"}) {
		t.Fatalf("status %+v %v", info, err)
	}
	if d.files("copy")["app.py"] != "print('local')\n" {
		t.Fatal("opening a stale copy overwrote it")
	}
}

// Whatever a package can hold, the copy made of it counts as unchanged.
func TestACopyOfWhateverWasImportedIsClean(t *testing.T) {
	f := newFixture(t)
	project := merged(plainProject(), map[string]string{
		".env.example": "A=\n", ".gitignore": "*.pyc\n", "target/out.jar": "x", "docs/target": "a file\n", "bin/tool!": "#!/bin/sh\n",
		"café/naïve.txt": "é\n", "a b/c d.txt": "spaces\n", "empty.txt": " ", "深/层/次/的/文件.md": "# 标题\n", "id_rsa.pub": "public\n", "x.pem": "private\n",
	})
	imp := f.check(alice, zipped(t, project))
	made, err := f.host.Confirm(ctx(), alice, Confirmation{Token: imp.Token, Mode: imp.Mode, Name: "各种", By: "alice"}, false)
	if err != nil {
		t.Fatal(err)
	}
	id := made.Unit.ID
	f.edited(id, 1, map[string]string{"app.py": "print('two')\n"})
	d := f.desk("c1")
	d.checkout(id, "copy", 2)
	if out := d.checkout(id, "copy", 0); !out.Reused || out.Version != 2 {
		t.Fatalf("%+v", out)
	}
	asked := &people{}
	_, err = f.host.Propose(ctx(), d.next(), "", "copy", "nothing", "", asked.asking())
	wantCode(t, err, CodeNoChanges)
}

// The same order again is answered as it was, and not carried out again.
func TestACheckoutIsMadeOnce(t *testing.T) {
	f := newFixture(t)
	id := f.imported(alice, plainProject(), false).Unit.ID
	d := f.desk("c1")
	w := d.next()
	first, err := f.host.Checkout(ctx(), w, id, "copy", webservice.VersionRef{})
	if err != nil {
		t.Fatal(err)
	}
	f.edited(id, 1, map[string]string{"app.py": "print('two')\n"})
	d.write("copy", map[string]string{"app.py": "print('mine')\n"})
	f.reopen()
	again, err := f.host.Checkout(ctx(), w, id, "copy", webservice.VersionRef{})
	if err != nil || again.Version != 1 || again.Folder != first.Folder || again.Files != first.Files || again.Bytes != first.Bytes || again.Name != first.Name || again.Unit.ID != id {
		t.Fatalf("%+v %v, was %+v", again, err, first)
	}
	if d.files("copy")["app.py"] != "print('mine')\n" {
		t.Fatal("it was carried out again")
	}
	for name, order := range map[string]func() error{
		"another folder": func() error { _, err := f.host.Checkout(ctx(), w, id, "copy2", webservice.VersionRef{}); return err },
		"another version": func() error {
			_, err := f.host.Checkout(ctx(), w, id, "copy", webservice.VersionRef{Number: 1})
			return err
		},
		"another order": func() error {
			_, _, err := f.host.BuildCopy(ctx(), w, "", "copy", webservice.PurposeArtifact)
			return err
		},
		"a proposal": func() error {
			_, err := f.host.Propose(ctx(), w, "", "copy", "m", "", (&people{}).asking())
			return err
		},
	} {
		if err := order(); code(err) != CodeIdempotencyConflict {
			t.Errorf("%s: %v", name, err)
		}
	}
	// Another conversation, or account, has the name for itself.
	if _, err = f.host.Checkout(ctx(), func() Work { w := f.desk("c2").next(); return w }(), id, "copy", webservice.VersionRef{}); err != nil {
		t.Fatal(err)
	}
	// One that failed was not carried out: it may be ordered again.
	w = d.next()
	_, err = f.host.Checkout(ctx(), w, id, "copy", webservice.VersionRef{Number: 2})
	wantCode(t, err, CodeCheckoutConflict)
	if out, err := f.host.Checkout(ctx(), w, id, "copy", webservice.VersionRef{}); err != nil || !out.Reused || out.Version != 1 {
		t.Fatalf("%+v %v", out, err)
	}
	// After a month the name is free again.
	f.store.now = func() time.Time { return time.Now().Add(31 * 24 * time.Hour) }
	d.checkout(id, "", 0) // forgets
	w.Operation = "op-1"
	if out, err := f.host.Checkout(ctx(), w, id, "", webservice.VersionRef{}); err != nil || out.Folder != "copy" {
		t.Fatalf("%+v %v", out, err)
	}
}

func TestWhichFoldersCanHoldACopy(t *testing.T) {
	f := newFixture(t)
	id := f.imported(alice, plainProject(), false).Unit.ID
	d := f.desk("c1")
	for _, folder := range []string{".", "./", "/", "/tmp/x", "..", "../x", "a/../..", "a/../../x", `a\b`, "a\x00b", ".pogo", ".pogo/x", "a/.pogo/x", ".pogo-x", ".git", "a/.git", "node_modules/x", ".env", "x.key", "venv", " ", strings.Repeat("a/", 300) + "a"} {
		_, err := f.host.Checkout(ctx(), d.next(), id, folder, webservice.VersionRef{Number: 1})
		if code(err) != "INVALID_PROJECT_ROOT" {
			t.Errorf("%q: %v", folder, err)
		}
		if folder != "" {
			if _, _, err = f.host.BuildCopy(ctx(), d.next(), "", folder, webservice.PurposeArtifact); code(err) != "INVALID_PROJECT_ROOT" {
				t.Errorf("build %q: %v", folder, err)
			}
			if _, err = f.host.Propose(ctx(), d.next(), "", folder, "m", "", (&people{}).asking()); code(err) != "INVALID_PROJECT_ROOT" {
				t.Errorf("propose %q: %v", folder, err)
			}
		}
	}
	if entries, err := os.ReadDir(d.work.Workspace); err != nil || len(entries) != 0 {
		t.Fatalf("%v %v", entries, err)
	}
	for folder, want := range map[string]string{"a/../b": "b", "./c/": "c", "d e": "d e", "名字": "名字", "..e": "..e", "f.env": "f.env"} {
		d = f.desk("clean-" + want)
		if out := d.checkout(id, folder, 1); out.Folder != want || CopyFolder(folder) != want {
			t.Errorf("%q: %+v", folder, out)
		}
	}
	// A workspace that is not there, or not where it is said to be.
	if err := os.Symlink(d.work.Workspace, filepath.Join(f.dir, "link")); err != nil {
		t.Fatal(err)
	}
	for _, workspace := range []string{"", "relative", filepath.Join(f.dir, "gone"), filepath.Join(f.dir, "link")} {
		w := d.next()
		w.Workspace = workspace
		_, err := f.host.Checkout(ctx(), w, id, "copy", webservice.VersionRef{Number: 1})
		if code(err) != "INVALID_PROJECT_ROOT" || strings.Contains(err.Error(), f.dir) {
			t.Errorf("%q: %v", workspace, err)
		}
	}
}

// The workspace is the Agent's to write, links included. None leads a checkout,
// a build or a proposal anywhere else.
func TestNoLinkLeadsOutOfTheWorkspace(t *testing.T) {
	f := newFixture(t)
	id := f.imported(alice, plainProject(), false).Unit.ID
	f.edited(id, 1, map[string]string{"app.py": "print('two')\n", "lib/util.py": "VALUE = 2\n"})
	outside := realDir(t)
	if err := errors.Join(os.MkdirAll(filepath.Join(outside, "project", ".pogo"), 0o755), os.MkdirAll(filepath.Join(outside, "empty"), 0o755),
		os.WriteFile(filepath.Join(outside, "project", ManifestFile), []byte(plainManifest), 0o644),
		os.WriteFile(filepath.Join(outside, "project", "app.py"), []byte("print('outside')\n"), 0o644),
		os.WriteFile(filepath.Join(outside, "project", filepath.FromSlash(OriginFile)), fmt.Appendf(nil, `{"schema":1,"unit":%q,"name":"x","version":2,"exported_at":"2026-11-26T00:00:00Z","digest":"sha256:00"}`, id), 0o644)); err != nil {
		t.Fatal(err)
	}
	was := everything(t, outside)
	link := func(t *testing.T, target, at string) {
		t.Helper()
		if err := errors.Join(os.MkdirAll(filepath.Dir(at), 0o755), os.RemoveAll(at), os.Symlink(target, at)); err != nil {
			t.Fatal(err)
		}
	}
	for name, tc := range map[string]struct {
		prepare func(t *testing.T, d *desk)
		folder  string
	}{
		"the folder is one":                   {func(t *testing.T, d *desk) { link(t, filepath.Join(outside, "project"), d.path("copy")) }, "copy"},
		"the folder is one to an empty place": {func(t *testing.T, d *desk) { link(t, filepath.Join(outside, "empty"), d.path("copy")) }, "copy"},
		"the folder is one to nothing":        {func(t *testing.T, d *desk) { link(t, filepath.Join(outside, "nothing"), d.path("copy")) }, "copy"},
		"it is beneath one":                   {func(t *testing.T, d *desk) { link(t, outside, d.path("at")) }, "at/empty"},
		"a directory of the copy is one": {func(t *testing.T, d *desk) {
			d.checkout(id, "copy", 1)
			link(t, filepath.Join(outside, "project"), d.path("copy/lib"))
		}, "copy"},
		"the mark's directory is one": {func(t *testing.T, d *desk) {
			d.checkout(id, "copy", 1)
			link(t, filepath.Join(outside, "project", ".pogo"), d.path("copy/.pogo"))
		}, "copy"},
		"the mark is one": {func(t *testing.T, d *desk) {
			d.checkout(id, "copy", 1)
			link(t, filepath.Join(outside, "project", filepath.FromSlash(OriginFile)), d.path("copy/"+OriginFile))
		}, "copy"},
		"the manifest is one": {func(t *testing.T, d *desk) {
			d.checkout(id, "copy", 1)
			link(t, filepath.Join(outside, "project", ManifestFile), d.path("copy/"+ManifestFile))
		}, "copy"},
		"a file is one": {func(t *testing.T, d *desk) {
			d.checkout(id, "copy", 1)
			link(t, filepath.Join(outside, "project", "app.py"), d.path("copy/app.py"))
		}, "copy"},
		"a link inside the workspace, relative": {func(t *testing.T, d *desk) { d.checkout(id, "real", 1); link(t, "real", d.path("copy")) }, "copy"},
	} {
		t.Run(name, func(t *testing.T) {
			d := f.desk("link-" + strings.ReplaceAll(strings.ReplaceAll(name, " ", "-"), ",", ""))
			tc.prepare(t, d)
			asked := &people{}
			for _, number := range []int{1, 2} {
				if out, err := f.host.Checkout(ctx(), d.next(), id, tc.folder, webservice.VersionRef{Number: number}); err == nil {
					if !out.Reused || out.Version != number || tc.folder != "copy" || !(name == "the manifest is one" || name == "a file is one" || name == "a directory of the copy is one") {
						t.Errorf("unexpected checkout: %+v", out)
					}
				} else if strings.Contains(err.Error(), outside) || strings.Contains(err.Error(), f.dir) {
					t.Errorf("the refusal says where things are: %v", err)
				}
			}
			if _, _, err := f.host.BuildCopy(ctx(), d.next(), "", tc.folder, webservice.PurposeArtifact); err == nil {
				t.Error("it was built")
			}
			if _, err := f.host.Propose(ctx(), d.next(), "", tc.folder, "m", "", asked.asking()); err == nil {
				t.Error("it was proposed")
			}
			if len(asked.seen()) != 0 || f.unit(id).Last != 2 {
				t.Error("something came of it")
			}
			if now := everything(t, outside); string(now) != string(was) {
				t.Error("something outside was changed")
			}
			entries, err := os.ReadDir(filepath.Join(outside, "empty"))
			if err != nil || len(entries) != 0 {
				t.Errorf("%v %v", entries, err)
			}
		})
	}
}

// A checkout that cannot be finished leaves no half of it behind.
func TestACheckoutThatFailsLeavesNothing(t *testing.T) {
	f := newFixture(t)
	id := f.imported(alice, plainProject(), false).Unit.ID
	d := f.desk("c1")
	_, tree, err := f.host.Files(ctx(), alice, id, 1)
	if err != nil {
		t.Fatal(err)
	}
	// What is stored of one file is gone.
	last := tree[len(tree)-1]
	if err = os.Remove(f.store.objects.path(last.Hash)); err != nil {
		t.Fatal(err)
	}
	for _, folder := range []string{"copy", "a/b/copy"} {
		if _, err = f.host.Checkout(ctx(), d.next(), id, folder, webservice.VersionRef{Number: 1}); err == nil {
			t.Fatal("it was checked out")
		}
		if got := d.files("."); len(got) != 0 {
			t.Fatalf("%v", got)
		}
	}
	if err = os.Mkdir(d.path("empty"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err = f.host.Checkout(ctx(), d.next(), id, "empty", webservice.VersionRef{Number: 1}); err == nil {
		t.Fatal("it was checked out")
	}
	if info, err := os.Stat(d.path("empty")); err != nil || !info.IsDir() {
		t.Fatalf("%v %v", info, err)
	}
	// What one left behind whose process ended is removed by a later one, and one
	// that is under way is not touched.
	f.edited(id, 1, map[string]string{last.Path: "again\n"})
	for name, age := range map[string]time.Duration{"old": 7 * time.Hour, "new": time.Hour} {
		d.write("a/"+copyPart+name, map[string]string{"half/of/it.txt": "x"})
		at := time.Now().Add(-age)
		if err = os.Chtimes(d.path("a/"+copyPart+name), at, at); err != nil {
			t.Fatal(err)
		}
	}
	d.checkout(id, "a/copy", 2)
	if got := d.files("a"); got[copyPart+"old/half/of/it.txt"] != "" || got[copyPart+"new/half/of/it.txt"] != "x" || got["copy/"+last.Path] != "again\n" {
		t.Fatalf("%v", got)
	}
}

// The digest of a copy is the one the manager gives what is built of it, or
// "tests of exactly this source" would be of another.
func TestACopyHasTheDigestOfItsBuild(t *testing.T) {
	f := newFixture(t, buildsHere)
	id := f.imported(alice, builtProject(), false).Unit.ID
	digests := map[string]string{}
	for name, change := range map[string]func(*desk){
		"as it is":           func(*desk) {},
		"a file was changed": func(d *desk) { d.write("copy", map[string]string{"main.go": "package main // changed\n"}) },
		"executable for all": func(d *desk) { d.write("copy", map[string]string{"main.go!": "package main\n"}) },
		"for the group":      func(d *desk) { _ = os.Chmod(d.path("copy/main.go"), 0o610) },
		"what no version holds": func(d *desk) {
			d.write("copy", map[string]string{"target/out!": "x", "secret/x.txt": "kept\n", ".DS_Store": "x", "lib/a.tmp": "y"})
		},
		"what nothing sees": func(d *desk) {
			d.write("copy", map[string]string{".env": "A=1\n", ".env.example": "A=\n", "node_modules/x/i.js": "1", ".git/config": "x", "k.pem": "x", "__pycache__/x.pyc": "x"})
		},
		"names in other letters": func(d *desk) { d.write("copy", map[string]string{"资料/说明.txt": "x", "a b/é.txt": "y"}) },
	} {
		d := f.desk("digest-" + strings.ReplaceAll(name, " ", "-"))
		d.checkout(id, "copy", 1)
		change(d)
		u, run, err := f.host.BuildCopy(ctx(), d.next(), "", "copy", webservice.PurposeArtifact)
		if err == nil {
			run, err = f.host.WaitForBuild(ctx(), u, run.ID, time.Minute)
		}
		if err != nil || run.State != webservice.RunSucceeded || run.Source == nil {
			t.Fatalf("%s: %+v %v", name, run, err)
		}
		files, err := f.store.objects.stage()
		if err != nil {
			t.Fatal(err)
		}
		got, err := f.store.collectProject(ctx(), d.work.Workspace, "copy", files)
		files.close()
		if err != nil {
			t.Fatal(err)
		}
		if got.source != run.Source.Digest || got.source == "" {
			t.Errorf("%s: the copy is %s, what was built of it %s", name, got.source, run.Source.Digest)
		}
		// As a version it is the same to a build but for what a version does not
		// hold of it: other files, and who else may execute one.
		if exact := name != "what no version holds" && name != "for the group"; got.exact != exact {
			t.Errorf("%s: exact %v", name, got.exact)
		}
		digests[name] = got.source
	}
	// What nothing sees, and who else may execute a file, make no difference.
	for name, same := range map[string]string{"what nothing sees": "as it is", "for the group": "executable for all"} {
		if digests[name] != digests[same] {
			t.Errorf("%s is another source than %s", name, same)
		}
	}
	seen := map[string]bool{}
	for _, digest := range digests {
		seen[digest] = true
	}
	if len(seen) != len(digests)-2 {
		t.Errorf("%v", digests)
	}
}
