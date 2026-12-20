package webunit

import (
	"strings"
	"testing"
)

// Two people change the newest version at once. The first to store makes the
// version both began with keep only its record: nothing needs it whole any
// more. The second is refused as before, and told that which files changed
// since cannot be told, rather than given an empty list that reads as "none of
// yours" (pogo/docs/design/web-services.md 3.12).
func TestAStaleEditFromAVersionThatKeepsOnlyItsRecordSaysWhatChangedIsNotKnown(t *testing.T) {
	f := newFixture(t)
	id := f.imported(alice, plainProject(), true).Unit.ID
	f.ready(id)
	f.edited(id, 1, map[string]string{"app.py": "print(2)\n"})
	// Both begin with 2, the newest; 1 is in use. The first stores 3.
	f.edited(id, 2, map[string]string{"lib/util.py": "VALUE = 3\n"})
	if got := f.keepsOf(id); got != "3:files 2:record 1:files" {
		t.Fatal(got)
	}
	unknown := func(what, kept, says string, err error) {
		t.Helper()
		wantCode(t, err, CodeVersionStale)
		got := details(err)
		changed, ok := got["changed"].([]string)
		if !ok || len(changed) != 0 || got["base_kept"] != kept || got["base"] != 2 || got["base_label"] != today(2) || got["latest"] != 3 || got["latest_label"] != today(3) {
			t.Fatalf("%s: %v", what, got)
		}
		if !strings.Contains(err.Error(), today(2)+" is not the newest version any more: there is "+today(3)) || !strings.Contains(err.Error(), says) {
			t.Fatalf("%s: %v", what, err)
		}
	}
	second := Edit{Base: 2, By: "bob", Put: []EditedFile{{Path: "app.py", Content: []byte("print('bob')\n")}}}
	_, err := f.host.Edit(ctx(), alice, id, second)
	unknown("an edit", KeepsRecord, "Only the record of "+today(2)+" is kept: which files were changed since cannot be told", err)
	// Storing an earlier version again from a page that showed 2 as the newest.
	_, _, err = f.host.Copy(ctx(), alice, id, 1, Copy{Base: 2, By: "bob"})
	unknown("a copy", KeepsRecord, "Only the record of "+today(2)+" is kept", err)

	// From a version that is whole, what changed is named, and nothing more is said.
	_, err = f.host.Edit(ctx(), alice, id, Edit{Base: 1, By: "bob", Put: []EditedFile{{Path: "app.py", Content: []byte("print('bob')\n")}}})
	wantCode(t, err, CodeVersionStale)
	if got := details(err); strings.Join(got["changed"].([]string), " ") != "app.py lib/util.py" || got["base_kept"] != nil || strings.Contains(err.Error(), "cannot be told") {
		t.Fatalf("%v: %v", got, err)
	}
	// From one there never was, nothing is said of what is kept of it.
	_, err = f.host.Edit(ctx(), alice, id, Edit{Base: 9, By: "bob", Put: []EditedFile{{Path: "app.py", Content: []byte("print('bob')\n")}}})
	wantCode(t, err, CodeVersionStale)
	if got := details(err); len(got["changed"].([]string)) != 0 || got["base_kept"] != nil || strings.Contains(err.Error(), "cannot be told") {
		t.Fatalf("%v: %v", got, err)
	}

	// Dropped before records were kept, as a build from before them does: only
	// its label is known.
	f.close()
	rawExec(t, f.rawStore(), "DELETE FROM version_records WHERE number=2")
	f.open()
	if got := f.keepsOf(id); got != "3:files 2:name 1:files" {
		t.Fatal(got)
	}
	_, err = f.host.Edit(ctx(), alice, id, second)
	unknown("an edit from one of which only the name is kept", KeepsName, today(2)+" was dropped before records were kept: which files were changed since cannot be told", err)
}

// An Agent's working copy of the newest version falls behind the same way: the
// owner stores the next one in the panel meanwhile, and the version the copy
// was made of keeps only its record. The copy still has the list of the files
// it began with (workspace_binding.go): what the Agent reads names what was
// changed since from it, and what both changed, as where that version is whole,
// and says nothing of what is kept of it. So does what the panel's workspace
// bar is told when it stores the copy.
func TestAnAgentsCopyOfAVersionThatKeepsOnlyItsRecordIsStillToldWhatChanged(t *testing.T) {
	f := newFixture(t)
	id := f.imported(alice, plainProject(), true).Unit.ID
	f.ready(id)
	f.edited(id, 1, map[string]string{"app.py": "print(2)\n"})
	d := f.desk("c1")
	if out := d.checkout(id, "copy", 0); out.Version != 2 {
		t.Fatalf("%+v", out)
	}
	d.write("copy", map[string]string{"app.py": "print('agent')\n"})
	f.edited(id, 2, map[string]string{"app.py": "print('owner')\n", "lib/util.py": "VALUE = 3\n"})
	if got := f.keepsOf(id); got != "3:files 2:record 1:files" {
		t.Fatal(got)
	}
	told := func(what string, err error) {
		t.Helper()
		wantCode(t, err, CodeVersionStale)
		got := details(err)
		changed, _ := got["changed"].([]string)
		if strings.Join(changed, " ") != "app.py lib/util.py" || got["omitted"] != nil || got["based_on"] != 2 || got["based_on_label"] != today(2) || got["latest"] != 3 || got["latest_label"] != today(3) ||
			got["based_on_kept"] != nil || got["base_kept"] != nil || got["base"] != nil {
			t.Fatalf("%s: %v", what, got)
		}
		if conflicts, _ := got["conflicts"].([]string); strings.Join(conflicts, " ") != "app.py" {
			t.Fatalf("%s: %v", what, got)
		}
		if !strings.Contains(err.Error(), today(2)+" is not the newest version any more: there is "+today(3)) || strings.Contains(err.Error(), "cannot be told") {
			t.Fatalf("%s: %v", what, err)
		}
	}
	asked := accepts()
	_, err := d.propose("copy", "the Agent's", asked)
	told("the Agent's proposal", err)
	// The panel's workspace bar stores the same copy as a version of its own.
	w := d.next()
	w.Agent, w.By = "", "alice"
	_, err = f.host.SaveWorkspaceVersion(ctx(), w, id, WorkspaceVersionOrder{ProjectRoot: "copy", BasedOn: 2, Note: "from the workspace bar"})
	told("the workspace bar's version", err)
	// Nothing was stored, and nobody was asked.
	if got := f.keepsOf(id); len(asked.seen()) != 0 || got != "3:files 2:record 1:files" {
		t.Fatalf("%+v %s", asked.seen(), got)
	}
}

// Where the copy does not have that version any more, its list is of another
// one: as when another conversation of the Agent's, in the same folder, stored
// a version of the copy since this one began. Then what was changed since the
// version this one began with cannot be told, and that is what it reads.
func TestAConversationBehindItsSharedCopyIsToldWhatChangedIsNotKnown(t *testing.T) {
	f := newFixture(t)
	id := f.imported(alice, plainProject(), true).Unit.ID
	f.ready(id)
	f.edited(id, 1, map[string]string{"app.py": "print(2)\n"})
	first, second := f.desk("c1"), f.desk("c2")
	second.work.Workspace = first.work.Workspace
	// Both begin with 2, the newest; 1 is in use. The first stores 3 of the copy,
	// and it is put into use: 1 is the one to go back to.
	first.checkout(id, "copy", 0)
	if out := second.checkout(id, "./copy", 0); out.Version != 2 {
		t.Fatalf("%+v", out)
	}
	first.write("copy", map[string]string{"app.py": "print('first')\n"})
	if p := first.proposed("copy", "the first", accepts()); p.Request.Version != 3 || p.Request.State != RequestAccepted || first.mark("copy").Version != 3 {
		t.Fatalf("%+v", p)
	}
	f.wait(id, "version 3", func(v View) bool { return v.State == "ready" && v.CurrentVersion == 3 && v.Activation == nil })
	if got := f.keepsOf(id); got != "3:files 2:record 1:files" {
		t.Fatal(got)
	}
	second.write("copy", map[string]string{"lib/util.py": "VALUE = 2\n"})
	asked := accepts()
	_, err := second.propose("copy", "the second", asked)
	wantCode(t, err, CodeVersionStale)
	got := details(err)
	changed, ok := got["changed"].([]string)
	if !ok || len(changed) != 0 || got["based_on"] != 2 || got["based_on_label"] != today(2) || got["based_on_kept"] != KeepsRecord || got["latest"] != 3 || got["latest_label"] != today(3) ||
		got["base_kept"] != nil || got["base"] != nil || got["conflicts"] != nil {
		t.Fatalf("%v", got)
	}
	if !strings.Contains(err.Error(), today(2)+" is not the newest version any more: there is "+today(3)) || !strings.Contains(err.Error(), "Only the record of "+today(2)+" is kept: which files were changed since cannot be told") {
		t.Fatal(err)
	}
	// Nothing was stored, and nobody was asked.
	if got := f.keepsOf(id); len(asked.seen()) != 0 || got != "3:files 2:record 1:files" {
		t.Fatalf("%+v %s", asked.seen(), got)
	}
}
