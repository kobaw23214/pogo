package webunit

import (
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yosukeno/pogo/webservice"
)

// told is what an owner was told, each as what happened to which version and
// why, in the order they were told it.
type told struct {
	mu   sync.Mutex
	list []Notice
}

// telling listens from now on, as a server does that has just begun.
func (f *fixture) telling() *told {
	out := &told{}
	f.host.Subscribe(func(e Event) {
		if e.Notice == nil {
			return
		}
		out.mu.Lock()
		defer out.mu.Unlock()
		if e.Unit != e.Notice.Unit || e.Agent != e.Notice.Agent || e.Owner != alice || e.Record != nil || e.Run != nil {
			f.t.Errorf("%+v", e)
		}
		out.list = append(out.list, *e.Notice)
	})
	return out
}

func brief(n Notice) string {
	text := fmt.Sprintf("%s v%d", n.Kind, n.Version)
	if n.Restored > 0 {
		text += fmt.Sprintf(" to v%d", n.Restored)
	}
	if n.Reason != nil {
		text += " " + n.Reason.Code
	}
	return text
}

func briefs(list []Notice) []string {
	out := []string{}
	for _, n := range list {
		out = append(out, brief(n))
	}
	return out
}

// expect waits until that was told, and sees that nothing else is.
func (o *told) expect(t *testing.T, want ...string) {
	t.Helper()
	if want == nil {
		want = []string{}
	}
	get := func() string {
		o.mu.Lock()
		defer o.mu.Unlock()
		return fmt.Sprint(briefs(o.list))
	}
	deadline := time.Now().Add(5 * time.Second)
	for get() != fmt.Sprint(want) && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	time.Sleep(100 * time.Millisecond) // half a dozen health rounds
	if got := get(); got != fmt.Sprint(want) {
		t.Fatalf("told %s, want %v", got, want)
	}
}

// listed is the list of an account's notices, oldest first.
func (f *fixture) listed(owner string, agent *string) []string {
	f.t.Helper()
	list, err := f.host.Notices(ctx(), owner, agent)
	if err != nil {
		f.t.Fatal(err)
	}
	out := []string{}
	for i := len(list) - 1; i >= 0; i-- {
		out = append(out, brief(list[i]))
	}
	return out
}

// What a service came to without its owner's doing is told once: not by every
// look at it, not by the next process, and again when it happens again.
func TestAnOwnerIsToldOnce(t *testing.T) {
	f := newFixture(t)
	said := f.telling()
	id := f.imported(alice, plainProject(), true).Unit.ID
	f.ready(id)
	said.expect(t)
	f.set(func(p *fakePlatform) { p.gaveUp = true })
	f.wait(id, "its end", func(v View) bool { return v.State == "failed" })
	said.expect(t, "gave-up v1 SERVICE_RESTART_GAVE_UP")
	list, err := f.host.Notices(ctx(), alice, nil)
	if err != nil || len(list) != 1 || list[0].Unit != id || list[0].Name != "演示" || list[0].Agent != "agent-1" || time.Since(list[0].At) > time.Minute || time.Since(list[0].At) < 0 || list[0].Reason.Details["restarts"] == nil {
		t.Fatalf("%+v %v", list, err)
	}
	said.mu.Lock()
	if first := said.list[0]; first.ID != list[0].ID || first.Name != "演示" || first.At.Sub(list[0].At).Abs() > time.Millisecond {
		t.Errorf("%+v, listed as %+v", first, list[0])
	}
	said.mu.Unlock()
	f.reopen()
	again := f.telling()
	again.expect(t)
	// It is started again, and gives up again.
	f.set(func(p *fakePlatform) { p.gaveUp = false })
	if _, err = f.host.Start(ctx(), alice, id, "alice"); err != nil {
		t.Fatal(err)
	}
	f.ready(id)
	again.expect(t)
	f.set(func(p *fakePlatform) { p.gaveUp = true })
	again.expect(t, "gave-up v1 SERVICE_RESTART_GAVE_UP")
	if list, err = f.host.Notices(ctx(), alice, nil); err != nil || len(list) != 2 || list[0].ID == list[1].ID || list[0].At.Before(list[1].At) {
		t.Fatalf("%+v %v", list, err)
	}
	for _, other := range []string{bob, ""} {
		if list := f.listed(other, nil); len(list) != 0 {
			t.Fatalf("%q is told of somebody else's: %v", other, list)
		}
	}
	agent, none := "agent-1", "agent-2"
	if len(f.listed(alice, &agent)) != 2 || len(f.listed(alice, &none)) != 0 {
		t.Fatalf("%v %v", f.listed(alice, &agent), f.listed(alice, &none))
	}
	// With the service goes what it came to, from the moment it is being deleted.
	f.set(func(p *fakePlatform) { p.gaveUp = false })
	if _, err = f.host.Start(ctx(), alice, id, "alice"); err != nil {
		t.Fatal(err)
	}
	f.ready(id)
	f.set(func(p *fakePlatform) { p.failStop = true })
	if done, err := f.host.Delete(ctx(), alice, id, "alice"); err != nil || done {
		t.Fatal(done, err)
	}
	if list := f.listed(alice, nil); len(list) != 0 {
		t.Fatal(list)
	}
	f.set(func(p *fakePlatform) { p.failStop = false })
	again.expect(t, "gave-up v1 SERVICE_RESTART_GAVE_UP")
}

// What a person did, and what they are waiting for, is no news.
func TestAnOwnerIsNotToldWhatTheyDid(t *testing.T) {
	f := newFixture(t, buildsHere)
	said := f.telling()
	id := f.imported(alice, builtProject(), true).Unit.ID
	f.ready(id)
	if _, err := f.host.Stop(ctx(), alice, id, "alice"); err != nil {
		t.Fatal(err)
	}
	f.wait(id, "stopped", func(v View) bool { return v.State == "stopped" })
	for _, again := range []func() (Unit, error){
		func() (Unit, error) { return f.host.Start(ctx(), alice, id, "alice") },
		func() (Unit, error) { return f.host.Restart(ctx(), alice, id, "alice") },
	} {
		before, err := f.host.View(ctx(), alice, id)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := again(); err != nil {
			t.Fatal(err)
		}
		f.wait(id, "another start", func(v View) bool {
			return v.State == "ready" && v.Generation > before.Generation && v.Activation == nil
		})
	}
	// A version that cannot be built leaves what runs as it was.
	if _, err := f.host.Edit(ctx(), alice, id, Edit{Base: 1, Put: source("does not compile\n")}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.host.Activate(ctx(), alice, id, 2, "alice"); err != nil {
		t.Fatal(err)
	}
	f.wait(id, "the failure", func(v View) bool { return v.Failure != nil && v.Activation == nil && v.State == "ready" })
	said.expect(t)
	if list := f.listed(alice, nil); len(list) != 0 {
		t.Fatal(list)
	}
}

// A service that disappears, whose time is over, and whose start comes to
// nothing.
func TestWhatAnOwnerIsToldOf(t *testing.T) {
	f := newFixture(t)
	said := f.telling()
	id := f.imported(alice, plainProject(), true).Unit.ID
	f.ready(id)
	f.set(func(p *fakePlatform) { clear(p.running) })
	f.wait(id, "its end", func(v View) bool { return v.State == "interrupted" })
	said.expect(t, "gave-up v1")
	// A start that fails, with the same version and with another one.
	f.set(func(p *fakePlatform) { p.failStart = true })
	f.edited(id, 1, map[string]string{"app.py": "print('two')\n"})
	for i, version := range []int{1, 2} {
		if _, err := f.host.Activate(ctx(), alice, id, version, "alice"); err != nil {
			t.Fatal(err)
		}
		f.wait(id, "a failure", func(v View) bool { return v.State == "failed" && v.Generation == i+2 && v.Activation == nil })
	}
	said.expect(t, "gave-up v1", "gave-up v1 START_FAILED", "gave-up v2 START_FAILED")
	// Its time is over.
	f.set(func(p *fakePlatform) { p.failStart = false })
	if _, err := f.host.Start(ctx(), alice, id, "alice"); err != nil {
		t.Fatal(err)
	}
	f.ready(id)
	policy := f.manager.Settings().Settings
	policy.MaxServiceLeaseSeconds = 1
	if _, err := f.manager.UpdateSettings(ctx(), policy); err != nil {
		t.Fatal(err)
	}
	f.wait(id, "a bounded start", func(v View) bool { return v.State == "ready" })
	if _, err := f.host.Stop(ctx(), alice, id, "alice"); err != nil {
		t.Fatal(err)
	}
	f.wait(id, "stopped", func(v View) bool { return v.State == "stopped" })
	said.expect(t, "gave-up v1", "gave-up v1 START_FAILED", "gave-up v2 START_FAILED")
	short := f.imported(alice, plainProject(), true).Unit.ID
	f.wait(short, "the end of it", func(v View) bool { return v.State == "expired" })
	said.expect(t, "gave-up v1", "gave-up v1 START_FAILED", "gave-up v2 START_FAILED", "expired v1")
	if list := f.listed(alice, nil); fmt.Sprint(list) != "[gave-up v1 gave-up v1 START_FAILED gave-up v2 START_FAILED expired v1]" {
		t.Fatal(list)
	}
}

// Going back from a version is told of, and what is worse than that.
func TestAnOwnerIsToldOfARollback(t *testing.T) {
	f := newFixture(t, buildsHere)
	said := f.telling()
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
	f.wait(id, "the way back", func(v View) bool { return v.State == "ready" && v.Generation == 3 && v.Activation == nil })
	said.expect(t, "rolled-back v2 to v1 HEALTH_CHECK_FAILED")
	f.reopen()
	said = f.telling()
	said.expect(t)
	f.edited(id, 2, map[string]string{"main.go": "exit three\n"})
	f.set(func(p *fakePlatform) {
		p.unhealthy = func(r webservice.Record) bool { return r.Generation > 3 }
	})
	if _, err := f.host.Activate(ctx(), alice, id, 3, "alice"); err != nil {
		t.Fatal(err)
	}
	f.wait(id, "a failure of both", func(v View) bool { return v.State == "failed" && v.Generation == 5 && v.Activation == nil })
	said.expect(t, "gave-up v1 HEALTH_CHECK_FAILED")
	if list := f.listed(alice, nil); fmt.Sprint(list) != "[rolled-back v2 to v1 HEALTH_CHECK_FAILED gave-up v1 HEALTH_CHECK_FAILED]" {
		t.Fatal(list)
	}
}

// What happens before anybody listens is told when somebody does, and what
// happened while there was no process when there is one again.
func TestAnOwnerIsToldWhenSomebodyCan(t *testing.T) {
	f := newFixture(t)
	id := f.imported(alice, plainProject(), true).Unit.ID
	f.ready(id)
	f.set(func(p *fakePlatform) { p.gaveUp = true })
	f.wait(id, "its end", func(v View) bool { return v.State == "failed" })
	deadline := time.Now().Add(5 * time.Second)
	for len(f.listed(alice, nil)) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("it was not noticed")
		}
		time.Sleep(5 * time.Millisecond)
	}
	time.Sleep(50 * time.Millisecond)
	f.telling().expect(t, "gave-up v1 SERVICE_RESTART_GAVE_UP")
	f.telling().expect(t) // whoever comes later is not told again

	f.set(func(p *fakePlatform) { p.gaveUp = false })
	if _, err := f.host.Start(ctx(), alice, id, "alice"); err != nil {
		t.Fatal(err)
	}
	f.ready(id)
	f.close()
	f.set(func(p *fakePlatform) { p.gaveUp = true })
	f.open()
	f.wait(id, "its end", func(v View) bool { return v.State == "failed" })
	f.telling().expect(t, "gave-up v1 SERVICE_RESTART_GAVE_UP")
}

// A website that had ended when it was kept is no news to whoever kept it.
func TestAKeptWebsiteIsNoNews(t *testing.T) {
	f := newFixture(t)
	said := f.telling()
	scope, r := f.conversation("site", map[string]string{"app.py": "print(1)\n"}, webservice.Spec{Profile: "python-web", StartArgv: []string{"python3", "app.py"}, LeaseSeconds: 3600})
	f.set(func(p *fakePlatform) { p.gaveUp = true })
	deadline := time.Now().Add(5 * time.Second)
	for state := ""; state != "failed"; {
		raw, err := f.manager.Execute(ctx(), scope, webservice.Request{Action: "status", ServiceID: r.ServiceID})
		var now webservice.Record
		if err == nil {
			err = json.Unmarshal(raw, &now)
		}
		if err != nil || time.Now().After(deadline) {
			t.Fatalf("%s %v", raw, err)
		}
		state = now.State
		time.Sleep(5 * time.Millisecond)
	}
	kept, err := f.host.Keep(ctx(), KeepOrder{Scope: scope, ServiceID: r.ServiceID, By: "alice"})
	if err != nil {
		t.Fatal(err)
	}
	id := kept.Unit.ID
	f.wait(id, "what was kept", func(v View) bool { return v.State == "failed" })
	said.expect(t)
	if list := f.listed(alice, nil); len(list) != 0 {
		t.Fatal(list)
	}
	f.set(func(p *fakePlatform) { p.gaveUp = false })
	if _, err = f.host.Start(ctx(), alice, id, "alice"); err != nil {
		t.Fatal(err)
	}
	f.ready(id)
	f.set(func(p *fakePlatform) { p.gaveUp = true })
	said.expect(t, "gave-up v1 SERVICE_RESTART_GAVE_UP")
}

// Few of a unit's notices are kept, and few of an account's are listed.
func TestNoticesAreForgottenInTime(t *testing.T) {
	f := newFixture(t)
	for unit, later := range []int{0, 1000} {
		id := f.imported(alice, plainProject(), false).Unit.ID
		for generation := 1; generation <= 2*noticesKept; generation++ {
			for _, fresh := range []bool{true, false} {
				n := Notice{Kind: NoticeGaveUp, Version: unit, Reason: &webservice.Error{Code: fmt.Sprint(generation)}, At: time.Unix(int64(later+generation), 0)}
				if got, err := f.host.note(ctx(), id, generation, n); err != nil || got != fresh {
					t.Fatalf("%v %v", got, err)
				}
			}
		}
		kept, oldest := 0, 0
		if err := f.store.db.QueryRow("SELECT count(*), min(generation) FROM notices WHERE unit=?", id).Scan(&kept, &oldest); err != nil || kept != noticesKept || oldest != noticesKept+1 {
			t.Fatalf("%d are kept, from generation %d on: %v", kept, oldest, err)
		}
	}
	list := f.listed(alice, nil)
	if len(list) != noticesListed || list[0] != fmt.Sprintf("gave-up v1 %d", 2*noticesKept-noticesListed+1) || list[len(list)-1] != fmt.Sprintf("gave-up v1 %d", 2*noticesKept) {
		t.Fatal(list)
	}
	if _, err := f.host.note(ctx(), "nobody", 1, Notice{Kind: NoticeGaveUp}); err == nil {
		t.Fatal("a notice about a service that does not exist was written down")
	}
}

// A service whose data was being put back when the host was restarted is left
// stopped, and its owner is told, once: not again by the next process, and not
// of what they do with it next.
func TestAnOwnerIsToldOfARestoreThatWasCutShort(t *testing.T) {
	f := newFixture(t, backsUp)
	said := f.telling()
	id := f.imported(alice, plainProject(), true).Unit.ID
	service := f.ready(id).ServiceID
	f.hold(service, "one")
	first := f.backedUp(id, "op-1")
	if last := f.restored(id, first.ID, false); last.State != webservice.RestoreSucceeded || !last.Started {
		t.Fatalf("%+v", last)
	}
	f.ready(id)
	said.expect(t)
	f.hold(service, "two")
	f.set(func(p *fakePlatform) { p.holdData = true })
	if _, _, err := f.host.RestoreData(ctx(), alice, id, Restore{Backup: first.ID, Operation: "restore-2", Start: true, By: "alice"}); err != nil {
		t.Fatal(err)
	}
	f.wait(id, "the restore", func(v View) bool { return v.State == "stopping" && v.Phase == webservice.PhaseRestoring })
	f.reopen()
	f.set(func(p *fakePlatform) { p.holdData = false })
	again := f.telling()
	again.expect(t, "restore-interrupted v1 RESTORE_INTERRUPTED")
	if v := f.wait(id, "stopped", func(v View) bool { return v.State == "stopped" }); v.Running || v.Generation != 2 || f.held(service) != "two" {
		t.Fatalf("%+v %q", v, f.held(service))
	}
	list, err := f.host.Notices(ctx(), alice, nil)
	if err != nil || len(list) != 1 || list[0].ID != id+"-2-"+NoticeRestoreInterrupted || list[0].Name != "演示" || list[0].Reason.Message == "" {
		t.Fatalf("%+v %v", list, err)
	}
	f.reopen()
	later := f.telling()
	later.expect(t)
	if _, err = f.host.Start(ctx(), alice, id, "alice"); err != nil {
		t.Fatal(err)
	}
	f.ready(id)
	if _, err = f.host.Stop(ctx(), alice, id, "alice"); err != nil {
		t.Fatal(err)
	}
	f.wait(id, "stopped again", func(v View) bool { return v.State == "stopped" && v.Generation == 3 })
	f.reopen()
	last := f.telling()
	last.expect(t)
	if got := f.listed(alice, nil); fmt.Sprint(got) != "[restore-interrupted v1 RESTORE_INTERRUPTED]" {
		t.Fatal(got)
	}
}

// One that was being started again with the data put back when the host was
// restarted goes on starting, and that is no news.
func TestARestoreCutShortWhileItStartsIsNoNews(t *testing.T) {
	f := newFixture(t, backsUp)
	slow := strings.Replace(plainManifest, `"health": "/health",`, `"health": "/health", "start_timeout_seconds": 60,`, 1)
	id := f.imported(alice, merged(plainProject(), map[string]string{ManifestFile: slow}), true).Unit.ID
	service := f.ready(id).ServiceID
	f.hold(service, "one")
	first := f.backedUp(id, "op-1")
	f.hold(service, "two")
	f.set(func(p *fakePlatform) { p.unhealthy = func(r webservice.Record) bool { return r.Generation == 2 } })
	if _, _, err := f.host.RestoreData(ctx(), alice, id, Restore{Backup: first.ID, Operation: "restore-1", By: "alice"}); err != nil {
		t.Fatal(err)
	}
	f.wait(id, "its start", func(v View) bool { return v.State == "starting" && v.Generation == 2 })
	f.reopen()
	again := f.telling()
	f.set(func(p *fakePlatform) { p.unhealthy = nil })
	f.wait(id, "its answer", func(v View) bool { return v.State == "ready" && v.Generation == 2 })
	if last := f.backups(id).Restore; last == nil || last.Error == nil || last.Error.Code != webservice.CodeRestoreInterrupted || !last.Replaced || f.held(service) != "one" {
		t.Fatalf("%+v %q", last, f.held(service))
	}
	again.expect(t)
}

// A restore that fails on its own is no news: its owner ordered it, and sees how
// it ended. The service stays stopped as it was.
func TestARestoreThatFailsIsNoNews(t *testing.T) {
	f := newFixture(t, backsUp)
	said := f.telling()
	id := f.imported(alice, plainProject(), true).Unit.ID
	service := f.ready(id).ServiceID
	f.hold(service, "one")
	first := f.backedUp(id, "op-1")
	if _, err := f.host.Stop(ctx(), alice, id, "alice"); err != nil {
		t.Fatal(err)
	}
	f.wait(id, "stopped", func(v View) bool { return v.State == "stopped" })
	f.set(func(p *fakePlatform) { p.holdData = true })
	if _, _, err := f.host.RestoreData(ctx(), alice, id, Restore{Backup: first.ID, Operation: "restore-1", By: "alice"}); err != nil {
		t.Fatal(err)
	}
	// The backup is gone by the time it is put back.
	f.set(func(p *fakePlatform) {
		kept := []fakeBackup{}
		for _, b := range p.copies[service] {
			if b.ID != first.ID {
				kept = append(kept, b)
			}
		}
		p.copies[service], p.holdData = kept, false
	})
	deadline := time.Now().Add(10 * time.Second)
	for last := f.backups(id).Restore; last.State == webservice.RestoreRunning; last = f.backups(id).Restore {
		if time.Now().After(deadline) {
			t.Fatalf("it is not over: %+v", last)
		}
		time.Sleep(5 * time.Millisecond)
	}
	if last := f.backups(id).Restore; last.State != webservice.RestoreFailed || last.Error == nil || last.Error.Code == webservice.CodeRestoreInterrupted {
		t.Fatalf("%+v", last)
	}
	if v := f.wait(id, "stopped", func(v View) bool { return v.State == "stopped" }); v.Running {
		t.Fatalf("%+v", v)
	}
	said.expect(t)
	// Nor is it when the next process looks at every service.
	f.reopen()
	again := f.telling()
	f.wait(id, "stopped", func(v View) bool { return v.State == "stopped" })
	again.expect(t)
}
