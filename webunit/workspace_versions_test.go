package webunit

import (
	"slices"
	"sync"
	"testing"

	"github.com/yosukeno/pogo/webservice"
)

func TestWorkspaceCandidateIsSavedOnceByItsEditor(t *testing.T) {
	f := newFixture(t, buildsHere)
	id := f.imported(alice, testedProject(), true).Unit.ID
	f.ready(id)
	editors, err := f.host.Editors(ctx(), alice, id)
	if err != nil {
		t.Fatal(err)
	}
	grant, err := f.host.SetEditors(ctx(), alice, id, editors.Revision, []string{bob}, "alice")
	if err != nil {
		t.Fatal(err)
	}
	desk := f.desk("editor")
	desk.work.Owner, desk.work.By = bob, "bob"
	copy, err := f.host.OpenWorkspace(ctx(), desk.next(), id, "")
	if err != nil {
		t.Fatal(err)
	}
	desk.write(copy.ProjectRoot, map[string]string{"main.go": "package main // made by bob\n"})
	w := desk.next()
	req := WorkspaceVersionOrder{ProjectRoot: copy.ProjectRoot, BasedOn: 1, Note: "edited in the workspace", Activate: true}
	_, err = f.host.SaveWorkspaceVersion(ctx(), w, id, req)
	wantCode(t, err, "PERMISSION_DENIED")
	req.Activate = false
	var wg sync.WaitGroup
	for range 3 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			result, err := f.host.SaveWorkspaceVersion(ctx(), w, id, req)
			if err != nil || result.Version != 2 || result.CurrentVersion != 1 || result.ActivationState != "" {
				t.Errorf("save: %+v %v", result, err)
			}
		}()
	}
	wg.Wait()
	v, err := f.store.version(ctx(), id, 2)
	if err != nil || v.CreatedBy != "bob" || f.numbers(id) != "[2 1]" || desk.mark(copy.ProjectRoot).Version != 2 || f.states(id) != "" {
		t.Fatalf("candidate %+v %v", v, err)
	}
	// Losing the disk marker update after the DB commit is recoverable by
	// looking up the same operation after reopening the store.
	old, _ := f.store.version(ctx(), id, 1)
	_ = remark(w.Workspace, copy.ProjectRoot, desk.mark(copy.ProjectRoot), f.store.mark(f.unit(id), 1, old.Digest))
	f.reopen()
	r, err := f.host.SaveWorkspaceVersion(ctx(), w, id, req)
	if err != nil || r.Version != 2 || desk.mark(copy.ProjectRoot).Version != 2 {
		t.Fatalf("replay: %+v %v", r, err)
	}
	_, err = f.host.SetEditors(ctx(), alice, id, grant.Revision, nil, "alice")
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.host.SaveWorkspaceVersion(ctx(), w, id, req)
	wantCode(t, err, CodeNotFound)
}

func TestWorkspaceFailedChecksNeedASecondOwnerDecision(t *testing.T) {
	f := newFixture(t, buildsHere)
	id := f.imported(alice, testedProject(), true).Unit.ID
	f.ready(id)
	d := f.desk("owner")
	d.work.By = "alice"
	d.checkout(id, "copy", 0)
	d.write("copy", map[string]string{"main.go": "package main // fails its test\n"})
	run := d.run("copy", webservice.PurposeTest)
	if run.State != webservice.RunFailed {
		t.Fatalf("expected failed test: %+v", run)
	}
	w := d.next()
	req := WorkspaceVersionOrder{ProjectRoot: "copy", BasedOn: 1, Note: "save with a known failure", Activate: true, ConfirmFailed: true}
	saved, err := f.host.SaveWorkspaceVersion(ctx(), w, id, req)
	if err != nil || saved.Version != 2 || saved.CurrentVersion != 1 || saved.ActivationState != "needs_confirmation" || !slices.Equal(saved.FailedChecks, []string{run.ID}) {
		t.Fatalf("first request: %+v %v", saved, err)
	}
	req.ConfirmFailed = false
	saved, err = f.host.SaveWorkspaceVersion(ctx(), w, id, req)
	if err != nil || saved.ActivationState != "needs_confirmation" || f.numbers(id) != "[2 1]" {
		t.Fatalf("unconfirmed retry: %+v %v", saved, err)
	}
	req.ConfirmFailed = true
	saved, err = f.host.SaveWorkspaceVersion(ctx(), w, id, req)
	if err != nil || saved.Version != 2 || saved.ActivationState != "starting" {
		t.Fatalf("confirm: %+v %v", saved, err)
	}
	f.wait(id, "confirmed v2", func(v View) bool { return v.CurrentVersion == 2 && v.Activation == nil })
	count := f.launchCount()
	saved, err = f.host.SaveWorkspaceVersion(ctx(), w, id, req)
	if err != nil || saved.ActivationState != "active" || f.launchCount() != count || f.numbers(id) != "[2 1]" {
		t.Fatalf("duplicate: %+v %v", saved, err)
	}
}

func TestWorkspaceManualMergeChecksTheLatestAndPreservesUpstreamFiles(t *testing.T) {
	f := newFixture(t)
	id := f.imported(alice, plainProject(), false).Unit.ID
	d := f.desk("editing")
	d.work.By = "alice"
	d.checkout(id, "copy", 0)
	d.write("copy", map[string]string{"local.txt": "local edit"})
	f.edited(id, 1, map[string]string{"remote.txt": "upstream edit"})
	req := WorkspaceVersionOrder{ProjectRoot: "copy", BasedOn: 1, Note: "manual merge"}
	_, err := f.host.SaveWorkspaceVersion(ctx(), d.next(), id, req)
	wantCode(t, err, CodeVersionStale)
	req.ResolvedAgainst = 2
	_, err = f.host.SaveWorkspaceVersion(ctx(), d.next(), id, req)
	wantCode(t, err, CodeVersionStale)
	if !slices.Equal(details(err)["conflicts"].([]string), []string{"remote.txt"}) {
		t.Fatal(details(err))
	}
	d.write("copy", map[string]string{"remote.txt": "upstream edit"})
	f.edited(id, 2, map[string]string{"another.txt": "a newer upstream version"})
	_, err = f.host.SaveWorkspaceVersion(ctx(), d.next(), id, req)
	wantCode(t, err, CodeVersionStale)
	d.write("copy", map[string]string{"another.txt": "a newer upstream version"})
	req.ResolvedAgainst = 3
	out, err := f.host.SaveWorkspaceVersion(ctx(), d.next(), id, req)
	if err != nil || out.Version != 4 || out.CurrentVersion != 1 || d.mark("copy").Version != 4 {
		t.Fatalf("%+v %v", out, err)
	}
	v, err := f.store.version(ctx(), id, 4)
	if err != nil || v.Base != 3 || v.Added != 1 || v.Modified != 0 || v.Deleted != 0 {
		t.Fatalf("wrong parent/diff: %+v %v", v, err)
	}
}

func TestWorkspaceIdenticalManualMergeAdvancesToExistingVersion(t *testing.T) {
	f := newFixture(t)
	id := f.imported(alice, plainProject(), false).Unit.ID
	d := f.desk("editing")
	d.checkout(id, "copy", 0)
	edits := map[string]string{"remote.txt": "shared edit"}
	f.edited(id, 1, edits)
	d.write("copy", edits)
	w := d.next()
	req := WorkspaceVersionOrder{ProjectRoot: "copy", BasedOn: 1, ResolvedAgainst: 2, Note: "agree with v2"}
	for range 2 {
		result, err := f.host.SaveWorkspaceVersion(ctx(), w, id, req)
		if err != nil || !result.AlreadyCurrent || result.Version != 2 || result.CurrentVersion != 1 || d.mark("copy").Version != 2 || f.numbers(id) != "[2 1]" {
			t.Fatalf("sync: %+v %v", result, err)
		}
	}
	d.write("copy", map[string]string{"next.txt": "next edit"})
	saved, err := f.host.SaveWorkspaceVersion(ctx(), d.next(), id, WorkspaceVersionOrder{ProjectRoot: "copy", BasedOn: 2, Note: "next edit"})
	if err != nil || saved.Version != 3 || saved.AlreadyCurrent {
		t.Fatalf("new edit: %+v %v", saved, err)
	}
}
