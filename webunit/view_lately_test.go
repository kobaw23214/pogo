package webunit

import (
	"testing"
	"time"

	"github.com/yosukeno/pogo/webservice"
)

// The list's second line (ui-details 50): what became of a service by itself
// is said while it holds, with whether the Agent is looking into it, and no
// longer once the service runs again, or once its owner put it away.
func TestTheListSaysAServiceStoppedUntilItRunsAgain(t *testing.T) {
	f := newFixture(t)
	f.waking()
	id := f.imported(alice, plainProject(), true).Unit.ID
	f.ready(id)
	if v := f.view(id); v.Lately != nil || v.Preview != nil {
		t.Fatalf("a service that runs has news: %+v %+v", v.Lately, v.Preview)
	}
	f.desk("c-late").checkout(id, "copy", 0)
	f.stopsAgain(id)
	var lately *Lately
	f.wait(id, "the Agent asked", func(v View) bool { lately = v.Lately; return lately != nil && lately.Wake != nil })
	if lately.Kind != NoticeGaveUp || lately.Version != 1 || lately.Reason == nil || lately.Reason.Code != "SERVICE_RESTART_GAVE_UP" || lately.Wake.State != WakeAsking || !lately.Looking || lately.At.IsZero() || lately.ID == "" {
		t.Fatalf("%+v %+v", lately, lately.Wake)
	}
	list, err := f.host.Notices(ctx(), alice, nil)
	if err != nil || len(list) != 1 || list[0].ID != lately.ID {
		t.Fatal(list, err)
	}
	// Asked in a conversation, at it there, and done: it looks into it until the run is over.
	w := Wake{Key: lately.ID, Unit: id, Owner: alice}
	if err := f.host.WokeIn(ctx(), w, "c-late"); err != nil {
		t.Fatal(err)
	}
	if v := f.view(id); v.Lately == nil || v.Lately.Wake == nil || v.Lately.Wake.State != WakeAsked || v.Lately.Wake.Session != "c-late" || !v.Lately.Looking {
		t.Fatalf("asked: %+v", v.Lately)
	}
	if err := f.host.WakeStarted(ctx(), w, "c-late"); err != nil {
		t.Fatal(err)
	}
	if v := f.view(id); v.Lately == nil || v.Lately.Wake.State != WakeLooking || !v.Lately.Looking {
		t.Fatalf("at it: %+v", v.Lately)
	}
	if _, err := f.host.WakeDone(ctx(), w, "c-late", time.Now().Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	if v := f.view(id); v.Lately == nil || v.Lately.Wake.State != WakeDone || v.Lately.Looking {
		t.Fatalf("done: %+v", v.Lately)
	}
	f.startsAgain(id)
	if v := f.view(id); v.Lately != nil {
		t.Fatalf("a service that runs again still has news: %+v", v.Lately)
	}
}

// What its owner put away ("知道了") is not said again, while it holds.
func TestTheListLeavesOutWhatItsOwnerPutAway(t *testing.T) {
	f := newFixture(t)
	id := f.imported(alice, plainProject(), true).Unit.ID
	f.ready(id)
	f.stopsAgain(id)
	v := f.wait(id, "the news", func(v View) bool { return v.Lately != nil })
	if err := f.host.DismissNotice(ctx(), alice, id, v.Lately.ID, "alice"); err != nil {
		t.Fatal(err)
	}
	if v := f.view(id); v.Lately != nil || v.State != "failed" {
		t.Fatalf("put away, still said: %+v %s", v.Lately, v.State)
	}
}

// A version that did not answer, and the one before runs again: said until
// another version is made.
func TestTheListSaysAServiceWentBackUntilThereIsANewerVersion(t *testing.T) {
	f := newFixture(t, buildsHere)
	id := f.imported(alice, builtProject(), true).Unit.ID
	f.ready(id)
	f.edited(id, 1, map[string]string{"main.go": "exit two\n"})
	one := f.build("package main\n")
	first := one.result()
	f.set(func(p *fakePlatform) {
		p.unhealthy = func(r webservice.Record) bool { return r.Artifact != nil && r.Artifact.Digest != first }
	})
	if _, err := f.host.Activate(ctx(), alice, id, 2, "alice"); err != nil {
		t.Fatal(err)
	}
	f.wait(id, "the way back", func(v View) bool { return v.State == "ready" && v.Activation == nil && v.Lately != nil })
	v := f.view(id)
	if v.Lately.Kind != NoticeRolledBack || v.Lately.Version != 2 || v.Lately.Restored != 1 || v.Lately.Wake != nil || v.CurrentVersion != 1 {
		t.Fatalf("%+v", v.Lately)
	}
	f.edited(id, 2, map[string]string{"main.go": "exit three\n"})
	if v := f.view(id); v.Lately != nil {
		t.Fatalf("a rollback is news after a newer version: %+v", v.Lately)
	}
}

// Previews of a service's working copies that run: how many, and the one an
// Agent started named first.
func TestTheListSaysWhosePreviewRuns(t *testing.T) {
	f, rt := newPreviewFixture(t)
	u := f.imported(alice, plainProject(), false).Unit
	d := f.desk("talk")
	out, err := f.host.Checkout(ctx(), d.next(), u.ID, "", webservice.VersionRef{})
	if err != nil {
		t.Fatal(err)
	}
	if v := f.view(u.ID); v.Preview != nil {
		t.Fatalf("%+v", v.Preview)
	}
	p := startAgentPreview(t, f, rt, d.next(), u.ID, out.Folder, true)
	if v := f.view(u.ID); v.Preview == nil || v.Preview.Count != 1 || !v.Preview.Agent || v.Preview.Account != "" {
		t.Fatalf("%+v", v.Preview)
	}
	if _, err := f.host.StopAgentPreview(ctx(), d.next(), p.PreviewID); err != nil {
		t.Fatal(err)
	}
	if v := f.view(u.ID); v.Preview != nil {
		t.Fatalf("a stopped preview is listed: %+v", v.Preview)
	}
}

func (f *fixture) view(id string) View {
	f.t.Helper()
	v, err := f.host.View(ctx(), alice, id)
	if err != nil {
		f.t.Fatal(err)
	}
	return v
}
