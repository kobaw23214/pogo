package webunit

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/yosukeno/pogo/webservice"
)

func backsUp(f *fixture) { f.platform.backing = true }

// held is what a service's data holds.
func (f *fixture) held(service string) string {
	f.platform.mu.Lock()
	defer f.platform.mu.Unlock()
	return f.platform.data[service]
}

func (f *fixture) hold(service, content string) {
	f.set(func(p *fakePlatform) { p.data[service] = content })
}

func (f *fixture) backups(id string) Backups {
	f.t.Helper()
	list, err := f.host.DataBackups(ctx(), alice, id)
	if err != nil {
		f.t.Fatal(err)
	}
	return list
}

func (f *fixture) backedUp(id, operation string) Backup {
	f.t.Helper()
	b, err := f.host.BackupData(ctx(), alice, id, operation, "alice")
	if err != nil {
		f.t.Fatal(err)
	}
	return b
}

// restored puts a backup back, and waits for the end of it.
func (f *fixture) restored(id, backup string, start bool) webservice.DataRestore {
	f.t.Helper()
	_, order, err := f.host.RestoreData(ctx(), alice, id, Restore{Backup: backup, Operation: randomID("r-"), Start: start, By: "alice"})
	if err != nil {
		f.t.Fatal(err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if last := f.backups(id).Restore; last != nil && last.OperationID == order.OperationID && last.State != webservice.RestoreRunning {
			return *last
		}
		time.Sleep(5 * time.Millisecond)
	}
	f.t.Fatalf("it is not over: %+v", f.backups(id).Restore)
	return webservice.DataRestore{}
}

func (f *fixture) trail(id string, action string) []string {
	f.t.Helper()
	entries, err := f.store.Audit(ctx(), alice, id)
	if err != nil {
		f.t.Fatal(err)
	}
	out := []string{}
	for _, e := range entries {
		if e.Action == action {
			out = append(out, e.Actor+" "+e.Detail)
		}
	}
	return out
}

// Data is copied, taken out, put in and put back. The service that runs is
// started again with the version it ran.
func TestAServicesDataIsBackedUpAndPutBack(t *testing.T) {
	f := newFixture(t, backsUp, buildsHere)
	said := f.telling()
	id := f.imported(alice, builtProject(), true).Unit.ID
	service := f.ready(id).ServiceID
	if list := f.backups(id); len(list.Backups) != 0 || list.Limit != 5 || list.Restore != nil {
		t.Fatalf("%+v", list)
	}
	f.hold(service, "one")
	first := f.backedUp(id, "op-1")
	if first.Kind != BackupMade || first.Bytes != 3 || first.Generation != 1 {
		t.Fatalf("%+v", first)
	}
	if again := f.backedUp(id, "op-1"); again.ID != first.ID || len(f.backups(id).Backups) != 1 || fmt.Sprint(f.trail(id, "backup")) != "[alice "+first.ID+"]" {
		t.Fatalf("%+v %v", again, f.trail(id, "backup"))
	}
	uploaded, err := f.host.ReceiveDataBackup(ctx(), alice, id, "op-2", bytes.NewReader(tarred("brought")), "alice")
	if err != nil || uploaded.Kind != BackupUploaded || f.held(service) != "one" {
		t.Fatalf("%+v %v", uploaded, err)
	}
	if _, err = f.host.ReceiveDataBackup(ctx(), alice, id, "op-3", strings.NewReader(strings.Repeat("no tar ", 200)), "alice"); code(err) != webservice.CodeBackupInvalid || asError(err).Details["path"] != "data.txt" {
		t.Fatal(err)
	}
	half := tarred(strings.Repeat("half of it", 100))[:700]
	if _, err = f.host.ReceiveDataBackup(ctx(), alice, id, "op-4", io.MultiReader(bytes.NewReader(half), failing{}), "alice"); code(err) != CodeUploadInterrupted || len(f.backups(id).Backups) != 2 {
		t.Fatal(err)
	}
	u, read, content, err := f.host.ReadDataBackup(ctx(), alice, id, first.ID)
	if err != nil || u.ID != id || read.ID != first.ID {
		t.Fatalf("%+v %v", read, err)
	}
	data, err := io.ReadAll(content)
	if err != nil || !bytes.Equal(data, tarred("one")) || content.Close() != nil {
		t.Fatalf("%q %v", data, err)
	}
	// Another version is in use by now: that is the one that goes on.
	f.edited(id, 1, map[string]string{"main.go": "package main // two\n"})
	if _, err = f.host.Activate(ctx(), alice, id, 2, "alice"); err != nil {
		t.Fatal(err)
	}
	f.wait(id, "version 2", func(v View) bool { return v.State == "ready" && v.CurrentVersion == 2 && v.Activation == nil })
	f.hold(service, "two")
	last := f.restored(id, first.ID, false)
	if last.State != webservice.RestoreSucceeded || !last.Started || !last.Kept || last.BackupID != first.ID || f.held(service) != "one" {
		t.Fatalf("%+v with %q", last, f.held(service))
	}
	v := f.ready(id)
	two := f.build("package main // two\n")
	if v.CurrentVersion != 2 || v.Generation != 3 || f.lastLaunch().Record.Artifact.Digest != two.result() || v.StartedAt == nil {
		t.Fatalf("%+v", v)
	}
	kinds := []string{}
	for _, b := range f.backups(id).Backups {
		kinds = append(kinds, b.Kind)
	}
	if fmt.Sprint(kinds) != "[replaced uploaded made]" {
		t.Fatal(kinds)
	}
	_, _, content, err = f.host.ReadDataBackup(ctx(), alice, id, last.PreviousID)
	if err != nil {
		t.Fatal(err)
	}
	if data, _ = io.ReadAll(content); !bytes.Equal(data, tarred("two")) {
		t.Fatalf("%q", data)
	}
	// What is stopped stays stopped, unless it is to be started.
	if _, err = f.host.Stop(ctx(), alice, id, "alice"); err != nil {
		t.Fatal(err)
	}
	f.wait(id, "stopped", func(v View) bool { return v.State == "stopped" })
	if last = f.restored(id, uploaded.ID, false); last.State != webservice.RestoreSucceeded || last.Started || f.held(service) != "brought" {
		t.Fatalf("%+v", last)
	}
	if v, err = f.host.View(ctx(), alice, id); err != nil || v.State != "stopped" {
		t.Fatalf("%+v %v", v, err)
	}
	if last = f.restored(id, first.ID, true); last.State != webservice.RestoreSucceeded || !last.Started {
		t.Fatalf("%+v", last)
	}
	if v = f.ready(id); v.Generation != 4 || v.CurrentVersion != 2 {
		t.Fatalf("%+v", v)
	}
	if got := f.trail(id, "restore"); len(got) != 3 || got[0] != "alice "+first.ID || got[1] != "alice "+uploaded.ID {
		t.Fatal(got)
	}
	for range 2 {
		if err = f.host.DeleteDataBackup(ctx(), alice, id, first.ID, "alice"); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, _, err = f.host.ReadDataBackup(ctx(), alice, id, first.ID); code(err) != webservice.CodeBackupNotFound {
		t.Fatal(err)
	}
	if got := f.trail(id, "delete-backup"); fmt.Sprint(got) != "[alice "+first.ID+"]" {
		t.Fatal(got)
	}
	said.expect(t) // none of it happened by itself
}

// The same order twice is one, and what a restore does not get to is as it was.
func TestRestoringTwiceAndInVain(t *testing.T) {
	f := newFixture(t, backsUp)
	said := f.telling()
	id := f.imported(alice, plainProject(), true).Unit.ID
	service := f.ready(id).ServiceID
	f.hold(service, "one")
	first := f.backedUp(id, "op-1")
	order := Restore{Backup: first.ID, Operation: "restore-1", By: "alice"}
	for range 2 {
		if _, _, err := f.host.RestoreData(ctx(), alice, id, order); err != nil {
			t.Fatal(err)
		}
	}
	// A service that runs its source as it is is given it again: that of the
	// version it ran, not a newer one.
	f.edited(id, 1, map[string]string{"app.py": "print('newer')\n"})
	v := f.wait(id, "the restart", func(v View) bool { return v.State == "ready" && v.Generation == 2 })
	if f.launchCount() != 2 || f.launched(1)["app.py"] != "print('hello')\n" || v.CurrentVersion != 1 {
		t.Fatalf("%d launches, %+v", f.launchCount(), v)
	}
	for last := f.backups(id).Restore; last.State == webservice.RestoreRunning; last = f.backups(id).Restore {
		time.Sleep(5 * time.Millisecond)
	}
	f.noWork()
	if _, again, err := f.host.RestoreData(ctx(), alice, id, order); err != nil || again.State != webservice.RestoreSucceeded || f.launchCount() != 2 {
		t.Fatalf("%+v %v", again, err)
	}
	if got := f.trail(id, "restore"); len(got) != 1 {
		t.Fatal(got)
	}
	// A backup there is none of changes nothing.
	for _, wrong := range []string{"", "bak_", "../x", "bak_00000000000000000000000000000000"} {
		_, _, err := f.host.RestoreData(ctx(), alice, id, Restore{Backup: wrong, Operation: "restore-" + randomID(""), By: "alice"})
		wantCode(t, err, webservice.CodeBackupNotFound)
	}
	f.noWork()
	if v = f.ready(id); v.Generation != 2 {
		t.Fatalf("%+v", v)
	}
	// Nothing else is begun with a service whose data is being put back.
	f.set(func(p *fakePlatform) { p.holdData = true })
	if _, _, err := f.host.RestoreData(ctx(), alice, id, Restore{Backup: first.ID, Operation: "restore-2", By: "alice"}); err != nil {
		t.Fatal(err)
	}
	v = f.wait(id, "the restore", func(v View) bool { return v.State == "stopping" && v.Phase == webservice.PhaseRestoring })
	if !v.Busy || v.Running && v.Generation != 2 {
		t.Fatalf("%+v", v)
	}
	begun := time.Now()
	for _, begin := range []func() (Unit, error){
		func() (Unit, error) { return f.host.Activate(ctx(), alice, id, 2, "alice") },
		func() (Unit, error) { return f.host.Restart(ctx(), alice, id, "alice") },
	} {
		_, err := begin()
		wantCode(t, err, "SERVICE_NOT_READY")
	}
	if took := time.Since(begun); took > 10*time.Second {
		t.Fatalf("refused after %v", took)
	}
	f.set(func(p *fakePlatform) { p.holdData = false })
	f.wait(id, "its end", func(v View) bool { return v.State == "ready" && v.Generation == 3 })
	// Data the service does not start with leaves it stopped, and its owner is
	// told; what it had is there to be put back.
	f.hold(service, "good")
	f.set(func(p *fakePlatform) { p.unhealthy = func(r webservice.Record) bool { return r.Generation == 4 } })
	last := f.restored(id, first.ID, false)
	if last.State != webservice.RestoreFailed || !last.Replaced || last.Started || last.Error == nil || f.held(service) != "one" {
		t.Fatalf("%+v", last)
	}
	f.wait(id, "its failure", func(v View) bool { return v.State == "failed" })
	said.expect(t, "gave-up v1 HEALTH_CHECK_FAILED")
	if last = f.restored(id, last.PreviousID, true); last.State != webservice.RestoreSucceeded || f.held(service) != "good" {
		t.Fatalf("%+v", last)
	}
	f.ready(id)
	said.expect(t, "gave-up v1 HEALTH_CHECK_FAILED")
}

// What cannot be done is refused, with the reason, and nobody reaches the data
// of somebody else's service.
func TestDataThatIsOutOfReach(t *testing.T) {
	f := newFixture(t, backsUp)
	never := f.imported(alice, plainProject(), false).Unit.ID
	if list := f.backups(never); len(list.Backups) != 0 {
		t.Fatalf("%+v", list)
	}
	id := f.imported(alice, plainProject(), true).Unit.ID
	service := f.ready(id).ServiceID
	f.hold(service, "mine")
	first := f.backedUp(id, "op-1")
	attempts := func(owner, id string) map[string]error {
		out := map[string]error{}
		_, out["list"] = f.host.DataBackups(ctx(), owner, id)
		_, out["make"] = f.host.BackupData(ctx(), owner, id, "op-x", "x")
		_, out["upload"] = f.host.ReceiveDataBackup(ctx(), owner, id, "op-y", bytes.NewReader(tarred("x")), "x")
		_, _, _, out["read"] = f.host.ReadDataBackup(ctx(), owner, id, first.ID)
		_, _, out["restore"] = f.host.RestoreData(ctx(), owner, id, Restore{Backup: first.ID, Operation: "op-z", By: "x"})
		out["delete"] = f.host.DeleteDataBackup(ctx(), owner, id, first.ID, "x")
		return out
	}
	for what, err := range attempts(alice, never) {
		if want := CodeNoData; what != "list" && code(err) != want || what == "list" && err != nil {
			t.Errorf("%s of a service that never ran: %v", what, err)
		}
	}
	for what, err := range attempts(bob, id) {
		if code(err) != CodeNotFound {
			t.Errorf("%s by another account: %v", what, err)
		}
	}
	// Another service's backup is none of this one's.
	other := f.imported(alice, plainProject(), true).Unit.ID
	f.ready(other)
	for what, err := range attempts(alice, other) {
		if want := webservice.CodeBackupNotFound; (what == "read" || what == "restore") && code(err) != want {
			t.Errorf("%s of another service's backup: %v", what, err)
		}
	}
	if list := f.backups(id).Backups; len(list) != 1 || list[0].ID != first.ID {
		t.Fatalf("another service's backup was deleted through this one: %+v", list)
	}
	// Five of them are enough.
	for i := len(f.backups(id).Backups); i < 5; i++ {
		f.backedUp(id, fmt.Sprint("more-", i))
	}
	_, err := f.host.BackupData(ctx(), alice, id, "too-many", "alice")
	wantCode(t, err, "QUOTA_EXCEEDED")
	if details := asError(err).Details; details["limit"] != 5 || details["oldest"] == nil {
		t.Fatalf("%+v", details)
	}
	_, _, err = f.host.RestoreData(ctx(), alice, id, Restore{Backup: first.ID, Operation: "no-room", By: "alice"})
	wantCode(t, err, "QUOTA_EXCEEDED")
	if v := f.ready(id); v.Generation != 1 {
		t.Fatalf("%+v", v)
	}
	// A service that is being deleted.
	f.set(func(p *fakePlatform) { p.failStop = true })
	if done, err := f.host.Delete(ctx(), alice, id, "alice"); err != nil || done {
		t.Fatal(done, err)
	}
	for what, err := range attempts(alice, id) {
		if code(err) != CodeUnitDeleting {
			t.Errorf("%s of a service that is being deleted: %v", what, err)
		}
	}
	f.set(func(p *fakePlatform) { p.failStop = false })
	f.close()
	// A platform that cannot.
	f.platform.backing = false
	f.open()
	for what, err := range attempts(alice, other) {
		if code(err) != "FEATURE_UNAVAILABLE" {
			t.Errorf("%s where the platform cannot: %v", what, err)
		}
	}
}

// Whoever waits for a copy may leave; it goes on and is waited for again.
func TestACopyOutlivesWhoeverWaitsForIt(t *testing.T) {
	f := newFixture(t, backsUp)
	id := f.imported(alice, plainProject(), true).Unit.ID
	f.ready(id)
	f.set(func(p *fakePlatform) { p.holdData = true })
	for range 2 {
		short, cancel := context.WithTimeout(ctx(), 50*time.Millisecond)
		_, err := f.host.BackupData(short, alice, id, "slow", "alice")
		cancel()
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatal(err)
		}
	}
	_, err := f.host.BackupData(ctx(), alice, id, "other", "alice")
	wantCode(t, err, webservice.CodeDataBusy)
	// The service can be looked at and changed meanwhile.
	if _, err = f.host.View(ctx(), alice, id); err != nil {
		t.Fatal(err)
	}
	f.edited(id, 1, map[string]string{"app.py": "print('two')\n"})
	if len(f.trail(id, "backup")) != 0 {
		t.Fatal("a copy that is not made is on record")
	}
	f.set(func(p *fakePlatform) { p.holdData = false })
	if b := f.backedUp(id, "slow"); len(f.backups(id).Backups) != 1 || f.backups(id).Backups[0].ID != b.ID || len(f.trail(id, "backup")) != 1 {
		t.Fatalf("%+v", f.backups(id))
	}
}
