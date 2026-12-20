package webunit

import (
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yosukeno/pogo/webservice"
)

// woken is what the Agents on services were asked about, in order.
type woken struct {
	mu   sync.Mutex
	list []Wake
}

// waking has the host ask Agents, and listens from now on.
func (f *fixture) waking() *woken {
	f.host.WakeAgents(true)
	out := &woken{}
	f.host.Subscribe(func(e Event) {
		if e.Wake == nil {
			return
		}
		w := *e.Wake
		if e.Unit != w.Unit || e.Agent != w.Agent || e.Owner != w.Owner || w.Owner != alice || w.Agent != "agent-1" || w.Name != "演示" || w.At.IsZero() {
			f.t.Errorf("%+v", e)
		}
		if e.Notice != nil && (e.Notice.Wake == nil || e.Notice.Wake.State != WakeAsking || e.Notice.ID != w.Key || e.Notice.Kind != w.Kind) {
			f.t.Errorf("%+v %+v", e.Notice, e.Notice.Wake)
		}
		out.mu.Lock()
		defer out.mu.Unlock()
		out.list = append(out.list, w)
	})
	return out
}

func wakeBrief(w Wake) string {
	text := fmt.Sprintf("%s v%d", w.Kind, w.Version)
	if w.Restored > 0 {
		text += fmt.Sprintf(" to v%d", w.Restored)
	}
	return text + " " + fmt.Sprint(w.Sessions)
}

// expect waits until that was asked about, sees that nothing else is, and
// answers what was.
func (o *woken) expect(t *testing.T, want ...string) []Wake {
	t.Helper()
	if want == nil {
		want = []string{}
	}
	get := func() ([]string, []Wake) {
		o.mu.Lock()
		defer o.mu.Unlock()
		out := []string{}
		for _, w := range o.list {
			out = append(out, wakeBrief(w))
		}
		return out, append([]Wake{}, o.list...)
	}
	deadline := time.Now().Add(5 * time.Second)
	for got, _ := get(); fmt.Sprint(got) != fmt.Sprint(want) && time.Now().Before(deadline); got, _ = get() {
		time.Sleep(5 * time.Millisecond)
	}
	time.Sleep(100 * time.Millisecond)
	got, list := get()
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("asked about %v, want %v", got, want)
	}
	return list
}

// wakesListed are what became of asking about each of an account's notices,
// newest first.
func (f *fixture) wakesListed() []string {
	f.t.Helper()
	list, err := f.host.Notices(ctx(), alice, nil)
	if err != nil {
		f.t.Fatal(err)
	}
	out := []string{}
	for _, n := range list {
		switch {
		case n.Wake == nil:
			out = append(out, n.Kind+" -")
		case n.Wake.Session != "":
			out = append(out, n.Kind+" "+n.Wake.State+" in "+n.Wake.Session)
		default:
			out = append(out, n.Kind+" "+n.Wake.State)
		}
	}
	return out
}

// stopsAgain has a service that runs give up, and waits for that.
func (f *fixture) stopsAgain(id string) {
	f.t.Helper()
	f.set(func(p *fakePlatform) { p.gaveUp = true })
	f.wait(id, "its end", func(v View) bool { return v.State == "failed" })
}

// startsAgain has a service that gave up run again.
func (f *fixture) startsAgain(id string) {
	f.t.Helper()
	f.set(func(p *fakePlatform) { p.gaveUp = false })
	if _, err := f.host.Start(ctx(), alice, id, "alice"); err != nil {
		f.t.Fatal(err)
	}
	f.ready(id)
}

// A service that stopped by itself: the Agent on it is asked once, in the
// conversations that worked on it, the latest first; its owner sees in which.
// Once it runs again there is nothing to ask about.
func TestAnAgentIsAskedOnceAboutAServiceThatStopped(t *testing.T) {
	f := newFixture(t)
	woke := f.waking()
	id := f.imported(alice, plainProject(), true).Unit.ID
	f.ready(id)
	f.desk("c-early").checkout(id, "copy", 0)
	time.Sleep(5 * time.Millisecond)
	f.desk("c-late").checkout(id, "copy", 0)
	f.stopsAgain(id)
	w := woke.expect(t, "gave-up v1 [c-late c-early]")[0]
	if w.Unit != id || w.Reason == nil || w.Reason.Code != "SERVICE_RESTART_GAVE_UP" || w.Build != "" || time.Since(w.At) > time.Minute {
		t.Fatalf("%+v", w)
	}
	if got := f.wakesListed(); fmt.Sprint(got) != "[gave-up asking]" {
		t.Fatal(got)
	}
	if !f.host.WakeWanted(ctx(), w) {
		t.Fatal("a service that is still stopped is not worth asking about")
	}
	if err := f.host.WokeIn(ctx(), w, "c-late"); err != nil {
		t.Fatal(err)
	}
	if got := f.wakesListed(); fmt.Sprint(got) != "[gave-up asked in c-late]" {
		t.Fatal(got)
	}
	// The next process asks nothing again.
	f.reopen()
	again := f.waking()
	again.expect(t)
	if got := f.wakesListed(); fmt.Sprint(got) != "[gave-up asked in c-late]" {
		t.Fatal(got)
	}
	// It runs again: by the time the Agent would be asked, it is not needed.
	f.startsAgain(id)
	if f.host.WakeWanted(ctx(), w) {
		t.Fatal("a service that runs again is still worth asking about")
	}
	// Its time is over: nothing in its source to look into.
	policy := f.manager.Settings().Settings
	policy.MaxServiceLeaseSeconds = 1
	if _, err := f.manager.UpdateSettings(ctx(), policy); err != nil {
		t.Fatal(err)
	}
	short := f.imported(alice, plainProject(), true).Unit.ID
	f.wait(short, "the end of it", func(v View) bool { return v.State == "expired" })
	again.expect(t)
	// Nor is an Agent asked about another account's service, or where there is
	// no Agent.
	if list, _ := f.host.Notices(ctx(), bob, nil); len(list) != 0 {
		t.Fatal(list)
	}
}

// A version an Agent proposed went back to the one before: it is asked in the
// conversation it proposed that in, before any that worked on the service
// since, and not at all when it was shown already how that ended.
func TestAnAgentIsAskedWhereItProposedTheVersion(t *testing.T) {
	f := newFixture(t, buildsHere)
	woke := f.waking()
	id := f.imported(alice, builtProject(), true).Unit.ID
	f.ready(id)
	one := f.build("package main\n")
	first := one.result()
	f.set(func(p *fakePlatform) {
		p.unhealthy = func(r webservice.Record) bool { return r.Artifact != nil && r.Artifact.Digest != first }
	})
	proposer := f.desk("c-proposed")
	proposer.checkout(id, "copy", 0)
	proposer.write("copy", map[string]string{"main.go": "exit two\n"})
	f.set(func(p *fakePlatform) { p.holdBuild = true })
	p := proposer.proposed("copy", "two", accepts())
	if p.Request.State != RequestAccepted || p.Run == nil || p.Run.Over() {
		t.Fatalf("%+v", p)
	}
	time.Sleep(5 * time.Millisecond)
	f.desk("c-since").checkout(id, "copy", 1)
	f.set(func(p *fakePlatform) { p.holdBuild = false })
	f.wait(id, "the way back", func(v View) bool { return v.State == "ready" && v.CurrentVersion == 1 && v.Activation == nil })
	w := woke.expect(t, "rolled-back v2 to v1 [c-proposed c-since]")[0]
	if w.Build != p.Run.ID || w.Reason == nil {
		t.Fatalf("%+v", w)
	}
	if !f.host.WakeWanted(ctx(), w) {
		t.Fatal("nobody saw how it ended, and it is not worth asking about")
	}
	// The Agent waited for the run, and saw how it ended.
	if run, err := f.host.WaitForBuild(ctx(), f.unit(id), w.Build, time.Second); err != nil || !run.Over() {
		t.Fatalf("%+v %v", run, err)
	}
	if f.host.WakeWanted(ctx(), w) {
		t.Fatal("an Agent that saw how it ended is asked about it")
	}
}

// A version an Agent made was accepted and could not be built: its owner is
// told, and the Agent is asked. Its owner's own version is theirs.
func TestAnAgentIsAskedAboutAVersionThatWasNotUsed(t *testing.T) {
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
	f.set(func(p *fakePlatform) { p.holdBuild = false })
	f.wait(id, "the failure", func(v View) bool { return v.Failure != nil && v.Activation == nil && v.State == "ready" })
	w := woke.expect(t, "not-used v2 to v1 [c1]")[0]
	if w.Key != id+"-2-not-used" || w.Build != p.Run.ID || w.Reason == nil {
		t.Fatalf("%+v", w)
	}
	said.expect(t, "not-used v2 to v1 "+w.Reason.Code)
	if got := f.wakesListed(); fmt.Sprint(got) != "[not-used asking]" {
		t.Fatal(got)
	}
	if !f.host.WakeWanted(ctx(), w) {
		t.Fatal("not worth asking about")
	}
	// A newer version was made since: somebody is at it.
	if _, err := f.host.Edit(ctx(), alice, id, Edit{Base: 2, Put: source("package main // by hand\n")}); err != nil {
		t.Fatal(err)
	}
	if f.host.WakeWanted(ctx(), w) {
		t.Fatal("asked about a version there is a newer one of")
	}
	// The owner's version 3 does not build either: they know.
	if _, err := f.host.Edit(ctx(), alice, id, Edit{Base: 3, Put: source("does not compile either\n")}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.host.Activate(ctx(), alice, id, 4, "alice"); err != nil {
		t.Fatal(err)
	}
	f.wait(id, "another failure", func(v View) bool {
		return v.Failure != nil && v.Activation == nil && v.State == "ready" && v.LatestVersion == 4
	})
	woke.expect(t, "not-used v2 to v1 [c1]")
	said.expect(t, "not-used v2 to v1 "+w.Reason.Code)
}

// An owner decides whether, and how often in a day, the Agent on a service is
// asked. What came to nothing does not count.
func TestHowOftenAnAgentIsAsked(t *testing.T) {
	f := newFixture(t)
	woke := f.waking()
	id := f.imported(alice, plainProject(), true).Unit.ID
	f.ready(id)
	view, err := f.host.Config(ctx(), alice, id)
	if err != nil || !view.WakeAgent || view.WakesPerDay != DefaultWakesPerDay {
		t.Fatalf("%+v %v", view, err)
	}
	two := 2
	if update, err := f.host.SetConfig(ctx(), alice, id, ConfigPatch{WakesPerDay: &two, By: "alice"}); err != nil || update.WakesPerDay != 2 || !update.WakeAgent || update.Restarted {
		t.Fatalf("%+v %v", update, err)
	}
	for range 3 {
		f.stopsAgain(id)
		f.startsAgain(id)
	}
	asked := woke.expect(t, "gave-up v1 []", "gave-up v1 []")
	if got := f.wakesListed(); fmt.Sprint(got) != "[gave-up capped gave-up asking gave-up asking]" {
		t.Fatal(got)
	}
	recent, err := f.host.RecentNotices(ctx(), alice, id)
	if err != nil || len(recent) != 3 || recent[0].Wake.Limit != 2 {
		t.Fatalf("%+v %v", recent, err)
	}
	// Its owner sees how often, and from when it may be asked again.
	view, err = f.host.Config(ctx(), alice, id)
	if err != nil || view.WakesUsed != 2 || view.NextWakeAt == nil || time.Until(*view.NextWakeAt) < 23*time.Hour || time.Until(*view.NextWakeAt) > wakeDay {
		t.Fatalf("%+v %v", view, err)
	}
	// One that came to nothing gives its turn back.
	if err = f.host.WakeDropped(ctx(), asked[0], WakeSkipped, ""); err != nil {
		t.Fatal(err)
	}
	if view, err = f.host.Config(ctx(), alice, id); err != nil || view.WakesUsed != 1 || view.NextWakeAt != nil {
		t.Fatalf("%+v %v", view, err)
	}
	f.stopsAgain(id)
	f.startsAgain(id)
	woke.expect(t, "gave-up v1 []", "gave-up v1 []", "gave-up v1 []")
	if got := f.wakesListed(); fmt.Sprint(got) != "[gave-up asking gave-up capped gave-up asking gave-up skipped]" {
		t.Fatal(got)
	}
	// Switched off, the Agent is not asked, and its owner is shown why.
	off := false
	if update, err := f.host.SetConfig(ctx(), alice, id, ConfigPatch{WakeAgent: &off, By: "alice"}); err != nil || update.WakeAgent || update.WakesPerDay != 2 {
		t.Fatalf("%+v %v", update, err)
	}
	if f.host.WakeWanted(ctx(), asked[1]) {
		t.Fatal("asked although its owner switched that off")
	}
	f.stopsAgain(id)
	woke.expect(t, "gave-up v1 []", "gave-up v1 []", "gave-up v1 []")
	if got := f.wakesListed(); !strings.HasPrefix(fmt.Sprint(got), "[gave-up off gave-up asking") {
		t.Fatal(got)
	}
	// What may be set.
	for _, n := range []int{0, -1, MaxWakesPerDay + 1} {
		_, err := f.host.SetConfig(ctx(), alice, id, ConfigPatch{WakesPerDay: &n, By: "alice"})
		wantCode(t, err, CodeInvalidSettings)
	}
	on, three := true, DefaultWakesPerDay
	if update, err := f.host.SetConfig(ctx(), alice, id, ConfigPatch{WakeAgent: &on, WakesPerDay: &three, By: "alice"}); err != nil || !update.WakeAgent || update.WakesPerDay != DefaultWakesPerDay {
		t.Fatalf("%+v %v", update, err)
	}
	if u := f.unit(id); u.Config.NoWake || u.Config.WakesPerDay != 0 {
		t.Fatalf("the default is kept as such: %+v", u.Config)
	}
	if trail := f.trail(id, "config"); !strings.Contains(fmt.Sprint(trail), "wake_agent=false") || !strings.Contains(fmt.Sprint(trail), "wakes_per_day=2") {
		t.Fatal(trail)
	}
	// A host that was not told to ask nobody.
	f.host.WakeAgents(false)
	f.startsAgain(id)
	f.stopsAgain(id)
	woke.expect(t, "gave-up v1 []", "gave-up v1 []", "gave-up v1 []")
}

// Its owner may have the Agent look into a notice all the same ("让 Agent 排查"):
// switched off, or with the day's used up. That is not counted, and what the
// Agent is looking into is neither asked about again nor put away.
func TestAnOwnerHasTheAgentLookIntoItAnyway(t *testing.T) {
	f := newFixture(t)
	woke := f.waking()
	id := f.imported(alice, plainProject(), true).Unit.ID
	f.ready(id)
	off := false
	if _, err := f.host.SetConfig(ctx(), alice, id, ConfigPatch{WakeAgent: &off, By: "alice"}); err != nil {
		t.Fatal(err)
	}
	f.stopsAgain(id)
	woke.expect(t)
	recent, err := f.host.RecentNotices(ctx(), alice, id)
	if err != nil || len(recent) != 1 || recent[0].Wake == nil || recent[0].Wake.State != WakeOff || recent[0].Name != "演示" {
		t.Fatalf("%+v %v", recent, err)
	}
	notice := recent[0].ID
	_, err = f.host.WakeByOwner(ctx(), bob, id, notice, "bob")
	wantCode(t, err, CodeNotFound)
	_, err = f.host.WakeByOwner(ctx(), alice, id, id+"-99-gave-up", "alice")
	wantCode(t, err, CodeNotFound)
	w, err := f.host.WakeByOwner(ctx(), alice, id, notice, "alice")
	if err != nil || !w.ByOwner || w.Key != notice || w.Kind != NoticeGaveUp || w.Agent != "agent-1" || w.Owner != alice || w.Reason == nil {
		t.Fatalf("%+v %v", w, err)
	}
	if !f.host.WakeWanted(ctx(), w) {
		t.Fatal("what its owner asked for is not wanted although asking is off")
	}
	_, err = f.host.WakeByOwner(ctx(), alice, id, notice, "alice")
	wantCode(t, err, CodeUnitBusy)
	if view, err := f.host.Config(ctx(), alice, id); err != nil || view.WakesUsed != 0 {
		t.Fatalf("%+v %v", view, err)
	}
	wantCode(t, f.host.DismissNotice(ctx(), alice, id, notice, "alice"), CodeUnitBusy)
	listed := func(want string) {
		t.Helper()
		if got := f.wakesListed(); fmt.Sprint(got) != want {
			t.Fatal(got)
		}
	}
	listed("[gave-up asking]")
	if err = f.host.WokeIn(ctx(), w, "c1"); err != nil {
		t.Fatal(err)
	}
	listed("[gave-up asked in c1]")
	since := time.Now()
	if err = f.host.WakeStarted(ctx(), w, "c1"); err != nil {
		t.Fatal(err)
	}
	listed("[gave-up looking in c1]")
	if n, err := f.host.WakeDone(ctx(), w, "c1", since); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	listed("[gave-up done in c1]")
	if recent, _ = f.host.RecentNotices(ctx(), alice, id); len(recent) != 1 || !recent[0].Wake.ByOwner || recent[0].Wake.Session != "c1" {
		t.Fatalf("%+v", recent[0].Wake)
	}
	// Looked into, it may be put away, by its owner only, and is not one of the
	// recent ones any more; the account's notices still have it.
	wantCode(t, f.host.DismissNotice(ctx(), bob, id, notice, "bob"), CodeNotFound)
	if err = f.host.DismissNotice(ctx(), alice, id, notice, "alice"); err != nil {
		t.Fatal(err)
	}
	if recent, err = f.host.RecentNotices(ctx(), alice, id); err != nil || len(recent) != 0 {
		t.Fatalf("%+v %v", recent, err)
	}
	listed("[gave-up done in c1]")
	if trail := f.trail(id, "wake-owner"); fmt.Sprint(trail) != "[alice "+notice+"]" {
		t.Fatal(trail)
	}
	// A week on, a notice is not recent any more.
	f.startsAgain(id)
	f.stopsAgain(id)
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		if recent, _ = f.host.RecentNotices(ctx(), alice, id); len(recent) > 0 {
			break
		}
	}
	if len(recent) != 1 || recent[0].ID == notice || recent[0].Wake.State != WakeOff {
		t.Fatalf("%+v", recent)
	}
	f.store.now = func() time.Time { return time.Now().Add(recentFor + time.Minute) }
	if recent, _ = f.host.RecentNotices(ctx(), alice, id); len(recent) != 0 {
		t.Fatalf("%+v", recent)
	}
}

// A restart of Pogo cuts asking short: an Agent being asked was not, and gives
// its turn back; a run that was answering is over.
func TestARestartSettlesWhatItCutShort(t *testing.T) {
	f := newFixture(t)
	woke := f.waking()
	id := f.imported(alice, plainProject(), true).Unit.ID
	f.ready(id)
	f.stopsAgain(id)
	first := woke.expect(t, "gave-up v1 []")[0]
	if err := f.host.WokeIn(ctx(), first, "c1"); err != nil {
		t.Fatal(err)
	}
	if err := f.host.WakeStarted(ctx(), first, "c1"); err != nil {
		t.Fatal(err)
	}
	f.startsAgain(id)
	f.stopsAgain(id)
	woke.expect(t, "gave-up v1 []", "gave-up v1 []")
	f.reopen()
	if err := f.host.WakesCutShort(ctx()); err != nil {
		t.Fatal(err)
	}
	if got := f.wakesListed(); fmt.Sprint(got) != "[gave-up failed gave-up done in c1]" {
		t.Fatal(got)
	}
	notices, _ := f.host.Notices(ctx(), alice, nil)
	if why := notices[0].Wake.Why; why != WakeRestarted {
		t.Fatal(why)
	}
	if cut := notices[1].Wake; cut.Why != WakeRestarted || cut.Session != "c1" {
		t.Fatalf("%+v", cut)
	}
	if view, err := f.host.Config(ctx(), alice, id); err != nil || view.WakesUsed != 1 {
		t.Fatalf("%+v %v", view, err)
	}
	// Settled once.
	if err := f.host.WakesCutShort(ctx()); err != nil {
		t.Fatal(err)
	}
	if got := f.wakesListed(); fmt.Sprint(got) != "[gave-up failed gave-up done in c1]" {
		t.Fatal(got)
	}
}

// A version made before the service stopped (one waiting for its owner, say)
// is no sign that somebody is at it; one made since is. Why the Agent was not
// asked after all is kept with it.
func TestAVersionFromBeforeDoesNotKeepTheAgentAway(t *testing.T) {
	f := newFixture(t)
	woke := f.waking()
	id := f.imported(alice, plainProject(), true).Unit.ID
	f.ready(id)
	if _, err := f.host.Edit(ctx(), alice, id, Edit{Base: 1, Put: source("package main // waits\n")}); err != nil {
		t.Fatal(err)
	}
	f.stopsAgain(id)
	w := woke.expect(t, "gave-up v1 []")[0]
	if w.Last != 2 {
		t.Fatalf("%+v", w)
	}
	if why := f.host.WakeUnwanted(ctx(), w); why != "" {
		t.Fatalf("not asked because of a version from before: %s", why)
	}
	if _, err := f.host.Edit(ctx(), alice, id, Edit{Base: 2, Put: source("package main // since\n")}); err != nil {
		t.Fatal(err)
	}
	if why := f.host.WakeUnwanted(ctx(), w); why != WakeNewer {
		t.Fatal(why)
	}
	if err := f.host.WakeDropped(ctx(), w, WakeSkipped, WakeNewer); err != nil {
		t.Fatal(err)
	}
	notices, _ := f.host.Notices(ctx(), alice, nil)
	if got := notices[0].Wake; got.State != WakeSkipped || got.Why != WakeNewer || got.At == nil {
		t.Fatalf("%+v", got)
	}
	// Switched off meanwhile; and running again.
	off := false
	if _, err := f.host.SetConfig(ctx(), alice, id, ConfigPatch{WakeAgent: &off, By: "alice"}); err != nil {
		t.Fatal(err)
	}
	w.Last = 3
	if why := f.host.WakeUnwanted(ctx(), w); why != WakeOffNow {
		t.Fatal(why)
	}
	on := true
	if _, err := f.host.SetConfig(ctx(), alice, id, ConfigPatch{WakeAgent: &on, By: "alice"}); err != nil {
		t.Fatal(err)
	}
	f.startsAgain(id)
	if why := f.host.WakeUnwanted(ctx(), w); why != WakeRunning {
		t.Fatal(why)
	}
}

// A run that kept something it asked for while nobody was there to answer
// (asked.go) leaves it for the owner, as it does a version it proposed; what
// another conversation kept is not its.
func TestAWakeCountsWhatItKeptAsRequests(t *testing.T) {
	f := newFixture(t)
	id := f.imported(alice, plainProject(), true).Unit.ID
	f.ready(id)
	since := time.Now().Add(-time.Minute)
	w := Wake{Key: "n1", Unit: id, Owner: alice}
	if n, err := f.host.WakeDone(ctx(), w, "c1", since); err != nil || n != 0 {
		t.Fatalf("%d %v", n, err)
	}
	if out := f.desk("c1").asked(Ask{Kind: AskRestart, Unit: id, Message: "卡住了"}, keeping()); out.Answer != AnswerPending {
		t.Fatalf("%+v", out)
	}
	if n, err := f.host.WakeDone(ctx(), w, "c1", since); err != nil || n != 1 {
		t.Fatalf("%d %v", n, err)
	}
	if n, err := f.host.WakeDone(ctx(), w, "c2", since); err != nil || n != 0 {
		t.Fatalf("another conversation's: %d %v", n, err)
	}
}
