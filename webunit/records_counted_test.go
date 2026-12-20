package webunit

import (
	"fmt"
	"testing"

	"github.com/yosukeno/pogo/webservice"
)

// What counts a unit's versions, or looks for the last one put into use,
// reads their records too (records.go): most versions keep only their record,
// and one that could not be put into use does once a newer one is stored.

// An Agent reads the last version put into use as it went, also where that
// one keeps only its record by now: not one that went before it.
func TestTheLastAttemptIsReadOfItsRecord(t *testing.T) {
	f := newFixture(t, buildsHere)
	id := f.imported(alice, builtProject(), true).Unit.ID
	f.ready(id)
	d := f.desk("c1")
	d.checkout(id, "copy", 0)
	d.write("copy", map[string]string{"main.go": "does not compile\n"})
	d.proposed("copy", "broken", accepts())
	f.wait(id, "the failure", func(v View) bool { return v.Failure != nil && v.Activation == nil && v.State == "ready" })
	f.edited(id, 2, map[string]string{"main.go": "package main // by hand\n"})
	if got := f.keepsOf(id); got != "3:files 2:record 1:files" {
		t.Fatal(got)
	}
	r, err := f.host.AgentStatus(ctx(), d.next(), id)
	if err != nil {
		t.Fatal(err)
	}
	// A record keeps no excerpt of what the build printed.
	if a := r.Attempt; a == nil || a.Version != today(2) || a.State != "failed" || a.Error == nil || a.Error.Code == "" || a.BuildID == "" || a.Excerpt != "" {
		t.Fatalf("the last attempt: %+v", r.Attempt)
	}
}

// A version an Agent made that was accepted and could not be built is told of,
// and the Agent asked about it, also where a newer one was stored while it was
// built: once it is not being put into use any more it keeps only its record.
func TestAnAgentsVersionNotUsedIsToldOfThoughOnlyItsRecordIsKept(t *testing.T) {
	f := newFixture(t, buildsHere)
	said := f.telling()
	woke := f.waking()
	id := f.imported(alice, builtProject(), true).Unit.ID
	f.ready(id)
	d := f.desk("c1")
	d.checkout(id, "copy", 0)
	d.write("copy", map[string]string{"main.go": "does not compile\n"})
	f.set(func(p *fakePlatform) { p.holdBuild = true })
	p := d.proposed("copy", "broken", accepts())
	if p.Request.State != RequestAccepted || p.Run == nil || p.Run.Over() {
		t.Fatalf("%+v", p)
	}
	// Its owner goes on meanwhile: what is being put into use stays whole.
	f.edited(id, 2, map[string]string{"main.go": "package main // by hand\n"})
	if got := f.keepsOf(id); got != "3:files 2:files 1:files" {
		t.Fatal(got)
	}
	f.set(func(p *fakePlatform) { p.holdBuild = false })
	f.wait(id, "the failure", func(v View) bool { return v.Failure != nil && v.Activation == nil && v.State == "ready" })
	if got := f.keepsOf(id); got != "3:files 2:record 1:files" {
		t.Fatal(got)
	}
	w := woke.expect(t, "not-used v2 to v1 [c1]")[0]
	if w.Build != p.Run.ID || w.Reason == nil {
		t.Fatalf("%+v", w)
	}
	said.expect(t, "not-used v2 to v1 "+w.Reason.Code)
}

// The owner's card for deleting a service at an Agent's ask counts every
// version that goes with it, the records too, as the panel counts them.
func TestTheDeleteCardCountsTheVersionsThatKeepOnlyTheirRecord(t *testing.T) {
	f := newFixture(t)
	id := f.imported(alice, plainProject(), true).Unit.ID
	f.ready(id)
	for base := 1; base <= 4; base++ {
		f.edited(id, base, map[string]string{"app.py": fmt.Sprintf("print(%d)\n", base+1)})
	}
	if got := f.keepsOf(id); got != "5:files 4:record 3:record 2:record 1:files" {
		t.Fatal(got)
	}
	usage, err := f.host.Usage(ctx(), alice, id)
	if err != nil || usage.Source.Versions != 5 || usage.Source.WithFiles != 2 {
		t.Fatalf("%+v %v", usage.Source, err)
	}
	o := no("还要用")
	if out := f.desk("c1").asked(Ask{Kind: AskDelete, Unit: id}, o); out.Answer != AnswerDeclined {
		t.Fatalf("%+v", out)
	}
	if c := o.seen()[0]; c.Gone == nil || c.Gone.Versions != usage.Source.Versions {
		t.Fatalf("the card says %+v, the panel %d versions", c.Gone, usage.Source.Versions)
	}
}

// A version saved from a workspace to be put into use once its owner confirms
// it, and replaced before they do, is said to be replaced when they confirm
// it, though only its record is kept by then; nothing is started.
func TestAConfirmedWorkspaceVersionReplacedMeanwhileKeepsItsRecord(t *testing.T) {
	f := newFixture(t, buildsHere)
	id := f.imported(alice, testedProject(), true).Unit.ID
	f.ready(id)
	d := f.desk("owner")
	d.work.By = "alice"
	d.checkout(id, "copy", 0)
	d.write("copy", map[string]string{"main.go": "package main // fails its test\n"})
	if run := d.run("copy", webservice.PurposeTest); run.State != webservice.RunFailed {
		t.Fatalf("expected failed test: %+v", run)
	}
	w := d.next()
	req := WorkspaceVersionOrder{ProjectRoot: "copy", BasedOn: 1, Note: "save with a known failure", Activate: true}
	saved, err := f.host.SaveWorkspaceVersion(ctx(), w, id, req)
	if err != nil || saved.Version != 2 || saved.ActivationState != "needs_confirmation" {
		t.Fatalf("first request: %+v %v", saved, err)
	}
	f.edited(id, 2, map[string]string{"main.go": "package main // by hand\n"})
	if got := f.keepsOf(id); got != "3:files 2:record 1:files" {
		t.Fatal(got)
	}
	count := f.launchCount()
	req.ConfirmFailed = true
	saved, err = f.host.SaveWorkspaceVersion(ctx(), w, id, req)
	if err != nil || saved.Version != 2 || saved.VersionLabel != today(2) || saved.ActivationState != "superseded" || saved.ActivationError != nil || f.launchCount() != count {
		t.Fatalf("confirmed: %+v %v", saved, err)
	}
	if v := f.ready(id); v.CurrentVersion != 1 || v.LatestVersion != 3 {
		t.Fatalf("%+v", v)
	}
}
