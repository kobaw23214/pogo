package webunit

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/yosukeno/pogo/webservice"
)

func TestWorkspaceOpenSharesOneFolderAcrossSessions(t *testing.T) {
	f := newFixture(t)
	u := f.imported(alice, plainProject(), false).Unit
	d := f.desk("workspace-a")
	// An unrelated directory keeps its contents, even when it has the slot's name.
	d.write(u.Slot, map[string]string{"mine.txt": "keep"})
	d.write(u.Slot+"-"+u.ID, map[string]string{"also-mine.txt": "keep"})
	type reply struct {
		out WorkspaceCopy
		err error
	}
	results := make(chan reply, 2)
	start := make(chan struct{})
	for _, sid := range []string{"chat-a", "chat-b"} {
		w := d.work
		w.Session = sid
		w.Operation = "open"
		go func() { <-start; out, err := f.host.OpenWorkspace(ctx(), w, u.ID, ""); results <- reply{out, err} }()
	}
	close(start)
	first, second := <-results, <-results
	if first.err != nil || second.err != nil || !first.out.Found || first.out.ProjectRoot != u.Slot+"-"+u.ID+"-2" || first.out.ProjectRoot != second.out.ProjectRoot || first.out.ChangedCount != 0 || first.out.SourceDigest != second.out.SourceDigest {
		t.Fatalf("open results: %+v %+v", first, second)
	}
	folder := first.out.ProjectRoot
	d.write(folder, map[string]string{"app.py": "local change", "local-only.txt": "mine"})
	agent := d.checkout(u.ID, "", 0)
	if !agent.Reused || agent.Folder != folder || agent.Version != 1 {
		t.Fatal(agent)
	}
	f.edited(u.ID, 1, map[string]string{"app.py": "somebody else's change", "server-only.txt": "theirs"})
	info, err := f.host.WorkspaceCopy(ctx(), d.work, folder+"/lib/util.py")
	if err != nil || !info.Found || !info.CanActivate || info.BasedOn != 1 || info.LatestVersion != 2 || info.ChangedCount != 2 || info.SourceDigest == first.out.SourceDigest || !slices.Equal(info.Conflicts, []string{"app.py"}) {
		t.Fatalf("bar: %+v %v", info, err)
	}
	// What a version made of it holds, for its owner to see first.
	if fmt.Sprint(info.Changes) != "[{app.py modified} {local-only.txt added}]" || info.ChangesOmitted != 0 {
		t.Fatalf("changes: %+v", info.Changes)
	}
	if got := d.files(folder); got["app.py"] != "local change" || got["local-only.txt"] != "mine" || got["server-only.txt"] != "" {
		t.Fatalf("opening replaced local work: %v", got)
	}
	if got := d.files(u.Slot); !reflect.DeepEqual(got, map[string]string{"mine.txt": "keep"}) {
		t.Fatal(got)
	}
	if moved, err := f.host.Checkout(ctx(), d.next(), u.ID, "other/place", webservice.VersionRef{}); code(err) != CodeCheckoutConflict || details(err)["project_root"] != folder || moved.Folder != "" {
		t.Fatalf("unexpected second checkout: %+v %v", moved, err)
	}
	if _, err = os.Stat(d.path("other/place")); !os.IsNotExist(err) {
		t.Fatal("a second copy was created")
	}
	other := f.desk("workspace-b").checkout(u.ID, "", 0)
	if other.Version != 2 || other.Reused {
		t.Fatal(other)
	}
	if info, err = f.host.WorkspaceCopy(ctx(), d.work, u.Slot+"/mine.txt"); err != nil || info.Found {
		t.Fatalf("ordinary directory: %+v %v", info, err)
	}
	if err = os.Symlink(d.path(u.Slot), d.path(folder+"/link")); err != nil {
		t.Fatal(err)
	}
	if info, err = f.host.WorkspaceCopy(ctx(), d.work, folder+"/link/mine.txt"); err != nil || info.Found {
		t.Fatalf("link outside copy: %+v %v", info, err)
	}
}

func TestWorkspaceLegacySelectionRenameAndOriginValidation(t *testing.T) {
	f := newFixture(t)
	u := f.imported(alice, plainProject(), false).Unit
	src := f.desk("source")
	src.checkout(u.ID, "original", 0)
	d := f.desk("legacy")
	for _, p := range []string{"nested/one", "two"} {
		if err := os.MkdirAll(filepath.Dir(d.path(p)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.CopyFS(d.path(p), os.DirFS(src.path("original"))); err != nil {
			t.Fatal(err)
		}
	}
	d.write("nested/one", map[string]string{"app.py": "one"})
	d.write("two", map[string]string{"app.py": "two"})
	_, err := f.host.OpenWorkspace(ctx(), d.next(), u.ID, "")
	wantCode(t, err, CodeCheckoutConflict)
	if got := details(err); got["reason"] != "multiple-copies" || !slices.Equal(got["project_roots"].([]string), []string{"nested/one", "two"}) {
		t.Fatal(got)
	}
	info, err := f.host.OpenWorkspace(ctx(), d.next(), u.ID, "nested/one")
	if err != nil || info.ProjectRoot != "nested/one" || info.ChangedCount != 1 {
		t.Fatalf("%+v %v", info, err)
	}
	f.reopen()
	_, _, err = f.host.BuildCopy(ctx(), d.next(), u.ID, "two", webservice.PurposeArtifact)
	wantCode(t, err, CodeCheckoutConflict)
	if d.files("two")["app.py"] != "two" {
		t.Fatal("the other legacy copy was changed")
	}
	if err = os.RemoveAll(d.path("two")); err != nil {
		t.Fatal(err)
	}
	if err = os.Rename(d.path("nested/one"), d.path("moved")); err != nil {
		t.Fatal(err)
	}
	d.write("nested/one", map[string]string{"unrelated.txt": "keep"})
	info, err = f.host.OpenWorkspace(ctx(), d.next(), u.ID, "")
	if err != nil || info.ProjectRoot != "moved" || info.ChangedCount != 1 {
		t.Fatalf("rename: %+v %v", info, err)
	}
	f.edited(u.ID, 1, map[string]string{"app.py": "v2"})
	v, err := f.store.version(ctx(), u.ID, 2)
	if err != nil {
		t.Fatal(err)
	}
	mark := f.store.mark(u, 2, v.Digest)
	root, err := openWorkspace(d.work.Workspace)
	if err != nil {
		t.Fatal(err)
	}
	err = writeMark(root, "moved", mark)
	root.Close()
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.host.WorkspaceCopy(ctx(), d.work, "moved")
	wantCode(t, err, CodeCheckoutConflict)
	_, _, err = f.host.BuildWorkspace(ctx(), d.next(), u.ID, "moved", webservice.PurposeArtifact)
	wantCode(t, err, CodeCheckoutConflict)
	if d.files("moved")["app.py"] != "one" {
		t.Fatal("a forged mark changed local content")
	}
	if got := d.files("nested/one"); !reflect.DeepEqual(got, map[string]string{"unrelated.txt": "keep"}) {
		t.Fatal(got)
	}
}

func TestWorkspaceBaseRepairUsesCommittedTransition(t *testing.T) {
	f := newFixture(t)
	u := f.imported(alice, plainProject(), false).Unit
	d := f.desk("repair")
	out := d.checkout(u.ID, "copy", 0)
	from := d.mark(out.Folder)
	f.edited(u.ID, 1, map[string]string{"app.py": "changed"})
	d.write(out.Folder, map[string]string{"app.py": "changed"})
	v, err := f.store.version(ctx(), u.ID, 2)
	if err != nil {
		t.Fatal(err)
	}
	to := f.store.mark(u, 2, v.Digest)
	err = f.host.tx(ctx(), func(tx *sql.Tx) error { return f.host.recordWorkspaceBaseTx(ctx(), tx, d.work, out.Folder, from, to) })
	if err != nil {
		t.Fatal(err)
	}
	// Crash after the DB commit, before the on-disk mark. It is repaired
	// on ordinary reopening, without touching the edited files.
	f.reopen()
	view, err := f.host.OpenWorkspace(ctx(), d.next(), u.ID, "")
	if err != nil || view.BasedOn != 2 || view.ChangedCount != 0 || d.mark(out.Folder).Version != 2 {
		t.Fatalf("repair: %+v %v", view, err)
	}
	err = f.host.tx(ctx(), func(tx *sql.Tx) error {
		if _, err := tx.Exec("DELETE FROM versions WHERE unit=? AND number=1", u.ID); err != nil {
			return err
		}
		return f.host.revertWorkspaceBaseTx(ctx(), tx, d.work, out.Folder, to, from)
	})
	if err != nil {
		t.Fatal(err)
	}
	if err = f.host.advanceWorkspaceCopy(ctx(), d.work, u, out.Folder, to, from); err != nil {
		t.Fatal(err)
	}
	if d.mark(out.Folder).Version != 1 || d.files(out.Folder)["app.py"] != "changed" {
		t.Fatal("rollback discarded source or lost its previous base")
	}
}

func TestWorkspaceEditorCanBuildUntilGrantRevoked(t *testing.T) {
	f := newFixture(t, buildsHere)
	u := f.imported(alice, testedProject(), false).Unit
	d := f.desk("editor")
	d.work.Owner = bob
	d.work.By = "bob"
	account := func(id string) context.Context { return WithWorkspaceAccount(ctx(), bob, id) }
	_, err := f.host.OpenWorkspace(account("bob-1"), d.next(), u.ID, "")
	wantCode(t, err, CodeNotFound)
	_, err = f.host.SetEditors(ctx(), alice, u.ID, 0, []string{"bob-1"}, "alice")
	if err != nil {
		t.Fatal(err)
	}
	info, err := f.host.OpenWorkspace(account("bob-1"), d.next(), u.ID, "")
	if err != nil || !info.Found || info.CanActivate {
		t.Fatalf("editor: %+v %v", info, err)
	}
	for _, kind := range []string{webservice.PurposeArtifact, webservice.PurposeTest} {
		_, run, err := f.host.BuildWorkspace(account("bob-1"), d.next(), u.ID, info.ProjectRoot, kind)
		if err != nil || run.ID == "" {
			t.Fatalf("%s: %+v %v", kind, run, err)
		}
		if _, err = f.host.WaitForBuild(ctx(), u, run.ID, 10*time.Second); err != nil {
			t.Fatal(err)
		}
	}
	w := d.next()
	_, err = f.host.Checkout(account("bob-1"), w, u.ID, "", webservice.VersionRef{})
	if err != nil {
		t.Fatal(err)
	}
	other := d.next()
	other.Agent = "another"
	_, err = f.host.Checkout(account("bob-1"), other, u.ID, "", webservice.VersionRef{})
	wantCode(t, err, CodeNotFound)
	_, err = f.host.Checkout(account("bob-recreated"), w, u.ID, "", webservice.VersionRef{})
	wantCode(t, err, CodeNotFound)
	_, _, err = f.host.BuildWorkspace(account("bob-recreated"), d.next(), u.ID, info.ProjectRoot, webservice.PurposeArtifact)
	wantCode(t, err, CodeNotFound)
	_, err = f.host.SetEditors(ctx(), alice, u.ID, 1, nil, "alice")
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.host.Checkout(account("bob-1"), w, u.ID, "", webservice.VersionRef{})
	wantCode(t, err, CodeNotFound)
	bar, err := f.host.WorkspaceCopy(account("bob-1"), d.work, info.ProjectRoot)
	if err != nil || bar.Found || bar.ServiceID != "" || bar.Name != "" {
		t.Fatalf("after revoke: %+v %v", bar, err)
	}
	_, _, err = f.host.BuildWorkspace(account("bob-1"), d.next(), u.ID, info.ProjectRoot, webservice.PurposeTest)
	wantCode(t, err, CodeNotFound)
	if len(d.files(info.ProjectRoot)) == 0 {
		t.Fatal("grant revocation removed working files")
	}
}
