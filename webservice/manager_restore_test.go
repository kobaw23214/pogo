package webservice

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// restored waits for the end of a service's last restore.
func restored(t *testing.T, m *Manager, scope Scope, id string) DataRestore {
	t.Helper()
	var last DataRestore
	waitTold(t, "what came of the restore", func() bool {
		var there bool
		var err error
		last, there, err = m.LastDataRestore(context.Background(), scope, id)
		if err != nil || !there {
			t.Fatalf("%v %v", there, err)
		}
		return last.State != RestoreRunning
	})
	return last
}

// backedUp is a service whose data is "two", with a backup of when it was "one".
func backedUp(t *testing.T, tweak ...func(*Options)) (*Manager, Scope, *dataRunner, *pickyGateway, string, DataBackup) {
	t.Helper()
	m, unit, runner, gateway, first := dataFixture(t, tweak...)
	one, err := m.BackupData(within(t), unit, first.ServiceID, "one")
	if err != nil {
		t.Fatal(err)
	}
	runner.set2(func(r *dataRunner) { r.data[first.ServiceID], r.order = "two", nil })
	return m, unit, runner, gateway, first.ServiceID, one
}

func restoreOrder(id, backup string) RestoreOrder {
	return RestoreOrder{OperationID: "restore", ServiceID: id, BackupID: backup}
}

// contentOf is what a backup has.
func contentOf(t *testing.T, r *dataRunner, service, id string) string {
	t.Helper()
	r.dmu.Lock()
	defer r.dmu.Unlock()
	content, there := r.content[service+id]
	if !there {
		t.Fatalf("there is no backup %s", id)
	}
	return content
}

// A service that runs is stopped, its present data is backed up, the backup is
// put in its place and it is started again as it was.
func TestRestoreData(t *testing.T) {
	ctx := within(t)
	m, unit, runner, gateway, id, one := backedUp(t)
	before, _ := m.current(id)
	if _, there, err := m.LastDataRestore(ctx, unit, id); there || err != nil {
		t.Fatalf("%v %v", there, err)
	}
	routed := func() bool {
		gateway.mu.Lock()
		defer gateway.mu.Unlock()
		_, there := gateway.routes[id]
		return there
	}
	if !routed() {
		t.Fatal("it has no route")
	}
	// Its backups are free by the time it is told that the restore is over.
	var early atomic.Bool
	defer m.Subscribe(func(r Record) {
		if last, _, err := m.LastDataRestore(context.Background(), unit, id); err == nil && last.State != RestoreRunning && dataBusyWith(m, id) {
			early.Store(true)
		}
	})()
	release := runner.hold("restore")
	accepted, err := m.RestoreData(ctx, unit, restoreOrder(id, one.ID))
	if err != nil {
		t.Fatal(err)
	}
	if accepted.ServiceID != id || accepted.OperationID != "restore" || accepted.BackupID != one.ID || !strings.HasPrefix(accepted.PreviousID, "pre_") || !backupName.MatchString(accepted.PreviousID) || accepted.State != RestoreRunning || accepted.CreatedAt.IsZero() || !accepted.FinishedAt.IsZero() || accepted.Kept || accepted.Replaced {
		t.Fatalf("%+v", accepted)
	}
	waitCalls(t, runner, "restore")
	waitTold(t, "that the data it had is kept", func() bool {
		last, _, _ := m.LastDataRestore(ctx, unit, id)
		return last.Kept && !last.Replaced && last.State == RestoreRunning
	})
	// Meanwhile it is stopped for that, and nothing else is begun with it.
	during, _ := m.current(id)
	if during.State != "stopping" || during.Phase != PhaseRestoring || during.Generation != 1 || during.LastError != nil {
		t.Fatalf("%+v", during)
	}
	runner.mu.Lock()
	_, running := runner.instances[id]
	runner.mu.Unlock()
	if running || routed() {
		t.Fatal("it runs while its data is replaced")
	}
	time.Sleep(80 * time.Millisecond) // many rounds of maintenance
	if still, _ := m.current(id); still.State != "stopping" || still.Phase != PhaseRestoring {
		t.Fatalf("%+v", still)
	}
	_, err = m.Execute(ctx, unit, Request{Action: "restart", OperationID: "early", ServiceID: id})
	requireCode(t, err, "SERVICE_NOT_READY")
	_, err = m.BackupData(ctx, unit, id, "early")
	requireCode(t, err, CodeDataBusy)
	_, err = m.RestoreData(ctx, unit, RestoreOrder{OperationID: "early", ServiceID: id, BackupID: one.ID})
	requireCode(t, err, CodeDataBusy)
	// The same order is what it is.
	if again, err := m.RestoreData(ctx, unit, restoreOrder(id, one.ID)); err != nil || again.State != RestoreRunning || !again.Kept || again.CreatedAt != accepted.CreatedAt {
		t.Fatalf("%+v %v", again, err)
	}
	release()

	last := restored(t, m, unit, id)
	if last.State != RestoreSucceeded || !last.Kept || !last.Replaced || !last.Started || last.Error != nil || last.FinishedAt.Before(last.CreatedAt) || last.PreviousID != accepted.PreviousID {
		t.Fatalf("%+v %v", last, last.Error)
	}
	if calls := runner.calls(); !slices.Equal(calls, []string{"backup " + last.PreviousID, "restore " + one.ID}) {
		t.Fatalf("%v", calls)
	}
	if runner.now(id) != "one" || contentOf(t, runner, id, last.PreviousID) != "two" {
		t.Fatalf("%q %q", runner.now(id), contentOf(t, runner, id, last.PreviousID))
	}
	after, _ := m.current(id)
	if after.State != "ready" || after.Phase != "" || after.Generation != 2 || after.LeaseID != before.LeaseID || after.SpecDigest != before.SpecDigest || after.Artifact == nil || *after.Artifact != *before.Artifact || after.SourceDigest != before.SourceDigest || after.TerminalTarget != "" || after.LastError != nil {
		t.Fatalf("%+v", after)
	}
	if _, status, opError := settledOp(t, m, unit, id); status != "completed" || opError != nil {
		t.Fatalf("%s %+v", status, opError)
	}
	m.mu.Lock()
	past, op, left := m.disk.History[id][1], m.disk.Operations[after.ControlID], m.dataWork[id]
	m.mu.Unlock()
	if past.State != "stopped" || past.Phase != "" || past.TerminalTarget != "" {
		t.Fatalf("%+v", past)
	}
	if op.Action != "restore" || op.Status != "completed" || op.Error != nil || op.ServiceID != id || op.Generation != 2 {
		t.Fatalf("%+v", op)
	}
	if left != nil || early.Load() || !routed() {
		t.Fatalf("its backups: %v %v, its route: %v", left, early.Load(), routed())
	}
	if listed := m.NetworkServices(); len(listed) != 1 || !listed[0].StartedAt.Equal(accepted.CreatedAt) {
		t.Fatalf("%+v", listed)
	}
	// There are two backups now, and one more order is another.
	backups, err := m.DataBackups(ctx, unit, id)
	if err != nil || len(backups) != 2 || backups[0].ID != last.PreviousID {
		t.Fatalf("%+v %v", backups, err)
	}
	if again, err := m.RestoreData(ctx, unit, restoreOrder(id, one.ID)); err != nil || again.State != RestoreSucceeded {
		t.Fatalf("%+v %v", again, err)
	}
	if r, _ := m.current(id); r.Generation != 2 {
		t.Fatalf("it was done again: %+v", r)
	}
	other := restoreOrder(id, last.PreviousID)
	_, err = m.RestoreData(ctx, unit, other)
	requireCode(t, err, "IDEMPOTENCY_CONFLICT")
	other.OperationID = "back"
	if _, err = m.RestoreData(ctx, unit, other); err != nil {
		t.Fatal(err)
	}
	if last = restored(t, m, unit, id); last.State != RestoreSucceeded || runner.now(id) != "two" {
		t.Fatalf("%+v %q", last, runner.now(id))
	}
	// Only the last one is known, and one that is not changes nothing of it.
	_, err = m.RestoreData(ctx, unit, restoreOrder(id, one.ID))
	requireCode(t, err, "OPERATION_RESULT_EXPIRED")
	m.changeRestore(dataRestore{DataRestore: DataRestore{ServiceID: id}, Key: "another"}, func(r *dataRestore) { r.State = "changed" })
	if last, _, _ = m.LastDataRestore(ctx, unit, id); last.State != RestoreSucceeded || last.OperationID != "back" {
		t.Fatalf("%+v", last)
	}
	// Nor is anything started for it.
	stale, _ := m.current(id)
	for name, change := range map[string]func(*Record){"a later request": func(r *Record) { r.ControlID = "another" }, "a later generation": func(r *Record) { r.Generation-- }, "no such service": func(r *Record) { r.ServiceID = "ws_nothing" }} {
		r := stale
		change(&r)
		if err := m.startAgain(unit, r, true); err != errSuperseded {
			t.Errorf("%s: %v", name, err)
		}
	}
	if r, _ := m.current(id); r.Generation != stale.Generation {
		t.Fatalf("%+v", r)
	}
}

// It is kept in services.json, where an older host does not look, and goes with
// the service.
func TestWhatIsKnownOfARestore(t *testing.T) {
	ctx := within(t)
	m, unit, _, _, id, one := backedUp(t)
	if _, err := m.RestoreData(ctx, unit, restoreOrder(id, one.ID)); err != nil {
		t.Fatal(err)
	}
	last := restored(t, m, unit, id)
	registry, err := os.ReadFile(filepath.Join(m.Root(), hostRegistryFile))
	if err != nil || bytes.Contains(registry, []byte(last.PreviousID)) || bytes.Contains(registry, []byte(`"restores"`)) {
		t.Fatalf("%s %v", registry, err)
	}
	if side, _ := readServices(t, m.Root()); side.Restores[id].State != RestoreSucceeded || side.Restores[id].BackupID != one.ID {
		t.Fatalf("%+v", side.Restores)
	}
	for name, scope := range map[string]Scope{"another account": {Owner: "owner-b", Unit: unit.Unit}, "another unit": {Owner: unit.Owner, Unit: "wu_other"}, "a conversation": {Owner: unit.Owner, Session: "session"}} {
		if _, there, err := m.LastDataRestore(ctx, scope, id); there || err == nil || asError(err).Code != "NOT_FOUND" {
			t.Errorf("%s: %v %v", name, there, err)
		}
	}
	options := m.options
	if err = m.Close(); err != nil {
		t.Fatal(err)
	}
	next, err := NewManager(options)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = next.Close() })
	if err = next.Preflight(ctx); err != nil {
		t.Fatal(err)
	}
	if again, there, err := next.LastDataRestore(ctx, unit, id); err != nil || !there || again.State != RestoreSucceeded || again.PreviousID != last.PreviousID {
		t.Fatalf("%+v %v %v", again, there, err)
	}
	if err = next.DeleteService(ctx, unit, id); err != nil {
		t.Fatal(err)
	}
	if side, _ := readServices(t, next.Root()); len(side.Restores) != 0 {
		t.Fatalf("%+v", side.Restores)
	}
}

// One that does not run is left so, unless the order says otherwise.
func TestRestoreDataOfAServiceThatDoesNotRun(t *testing.T) {
	ctx := within(t)
	stop := func(t *testing.T, m *Manager, unit Scope, id string) Record {
		t.Helper()
		if _, err := m.Execute(ctx, unit, Request{Action: "stop", OperationID: "stop", ServiceID: id}); err != nil {
			t.Fatal(err)
		}
		waitManager(t, m, unit, id, "stopped")
		r, _ := m.current(id)
		return r
	}
	t.Run("it stays stopped", func(t *testing.T) {
		m, unit, runner, _, id, one := backedUp(t)
		before := stop(t, m, unit, id)
		release := runner.hold("restore")
		if _, err := m.RestoreData(ctx, unit, restoreOrder(id, one.ID)); err != nil {
			t.Fatal(err)
		}
		waitCalls(t, runner, "restore")
		if during, _ := m.current(id); during.State != "stopped" || during.Phase != "" {
			t.Fatalf("%+v", during)
		}
		release()
		last := restored(t, m, unit, id)
		if last.State != RestoreSucceeded || !last.Replaced || last.Started || runner.now(id) != "one" || contentOf(t, runner, id, last.PreviousID) != "two" {
			t.Fatalf("%+v %q", last, runner.now(id))
		}
		if after, _ := m.current(id); after.State != "stopped" || after.Generation != before.Generation {
			t.Fatalf("%+v", after)
		}
		if _, status, opError := settledOp(t, m, unit, id); status != "completed" || opError != nil {
			t.Fatalf("%s %+v", status, opError)
		}
	})
	t.Run("it is started", func(t *testing.T) {
		m, unit, runner, _, id, one := backedUp(t)
		before := stop(t, m, unit, id)
		order := restoreOrder(id, one.ID)
		order.Start = true
		if _, err := m.RestoreData(ctx, unit, order); err != nil {
			t.Fatal(err)
		}
		if last := restored(t, m, unit, id); last.State != RestoreSucceeded || !last.Started || runner.now(id) != "one" {
			t.Fatalf("%+v", last)
		}
		if after, _ := m.current(id); after.State != "ready" || after.Generation != before.Generation+1 || after.LeaseID != before.LeaseID {
			t.Fatalf("%+v", after)
		}
		m.mu.Lock()
		past := m.disk.History[id][1]
		m.mu.Unlock()
		if past.State != "stopped" {
			t.Fatalf("%+v", past)
		}
	})
	t.Run("a start that came before its turn", func(t *testing.T) {
		m, unit, runner, _, id, one := backedUp(t)
		stop(t, m, unit, id)
		m.mu.Lock()
		turn := m.serviceLockLocked(id)
		m.mu.Unlock()
		turn.Lock()
		_, err := m.RestoreData(ctx, unit, restoreOrder(id, one.ID))
		if err == nil {
			_, err = m.Execute(ctx, unit, Request{Action: "restart", OperationID: "start", ServiceID: id})
		}
		turn.Unlock()
		if err != nil {
			t.Fatal(err)
		}
		if last := restored(t, m, unit, id); last.State != RestoreSucceeded || !last.Replaced || last.Started || runner.now(id) != "one" {
			t.Fatalf("%+v", last)
		}
		waitGeneration(t, m, id, 2)
	})
	t.Run("a start that came in between", func(t *testing.T) {
		// It is started with the data that was put back, once, by that order.
		m, unit, runner, _, id, one := backedUp(t)
		stop(t, m, unit, id)
		release := runner.hold("restore")
		order := restoreOrder(id, one.ID)
		order.Start = true
		if _, err := m.RestoreData(ctx, unit, order); err != nil {
			t.Fatal(err)
		}
		waitCalls(t, runner, "restore")
		if _, err := m.Execute(ctx, unit, Request{Action: "restart", OperationID: "start", ServiceID: id}); err != nil {
			t.Fatal(err)
		}
		time.Sleep(60 * time.Millisecond)
		runner.mu.Lock()
		_, running := runner.instances[id]
		runner.mu.Unlock()
		if running {
			t.Fatal("it was started while its data was replaced")
		}
		release()
		if last := restored(t, m, unit, id); last.State != RestoreSucceeded || !last.Replaced || last.Started || runner.now(id) != "one" {
			t.Fatalf("%+v", last)
		}
		if after := waitGeneration(t, m, id, 2); after.State != "ready" {
			t.Fatalf("%+v", after)
		}
	})
	t.Run("there is no room for it any more", func(t *testing.T) {
		m, unit, runner, _, id, one := backedUp(t)
		stop(t, m, unit, id)
		policy := DefaultPolicy()
		policy.MaxTotal, policy.MaxPerUser, policy.MaxPerSession = 1, 1, 1
		if _, err := m.UpdateSettings(ctx, policy); err != nil {
			t.Fatal(err)
		}
		release := runner.hold("restore")
		order := restoreOrder(id, one.ID)
		order.Start = true
		if _, err := m.RestoreData(ctx, unit, order); err != nil {
			t.Fatal(err)
		}
		waitCalls(t, runner, "restore")
		record, _ := m.current(id)
		startReady(t, m, Scope{Owner: "owner-c", Session: "other", Workspace: record.Workspace}, startRequestIn("other", "other", "svc"))
		release()
		last := restored(t, m, unit, id)
		if last.State != RestoreFailed || !last.Replaced || last.Started || last.Error.Code != "QUOTA_EXCEEDED" || !strings.Contains(last.Error.Message, "the data was restored, but the service did not start with it") {
			t.Fatalf("%+v %v", last, last.Error)
		}
		if after, _ := m.current(id); after.State != "stopped" || after.Generation != 1 {
			t.Fatalf("%+v", after)
		}
	})
}

// Where nothing was replaced, the service runs again as it did.
func TestARestoreThatReplacesNothing(t *testing.T) {
	for name, tc := range map[string]struct {
		call  string
		err   error
		stays string
	}{
		"its present data cannot be kept": {"backup", Fail("STORAGE_LIMIT_EXCEEDED", "no room for the copy"), "no room for the copy"},
		"the backup cannot be put back":   {"restore", Fail(CodeBackupInvalid, "the copy is damaged"), "the copy is damaged"},
		// The runner refuses these before it changes anything (its handover, 5.3).
		"what the account holds cannot be measured": {"restore", Fail("STORAGE_CHECK_UNAVAILABLE", "another service of the account is being restored"), "another service of the account is being restored"},
		"the runner has no room for the call":       {"restore", Fail("RUNNER_CAPACITY", "too many calls at once"), "too many calls at once"},
		"the runner broke off before it replaced anything": {"restore", &Error{Code: "RUNNER_UNAVAILABLE", Message: "docker failed", Retryable: true, Details: map[string]any{"replaced": false}},
			"docker failed"},
	} {
		t.Run(name, func(t *testing.T) {
			ctx := within(t)
			m, unit, runner, _, id, one := backedUp(t)
			runner.set2(func(r *dataRunner) { r.fails[tc.call] = tc.err })
			if _, err := m.RestoreData(ctx, unit, restoreOrder(id, one.ID)); err != nil {
				t.Fatal(err)
			}
			last := restored(t, m, unit, id)
			if last.State != RestoreFailed || last.Kept || last.Replaced || !last.Started || last.Error == nil || last.Error.Code != asError(tc.err).Code || last.Error.Message != tc.stays+"; the data was left as it is. The service was started again" || last.Undecided {
				t.Fatalf("%+v %v", last, last.Error)
			}
			// What was kept for it is of no use any more.
			if backups, err := m.DataBackups(ctx, unit, id); err != nil || len(backups) != 1 || backups[0].ID != one.ID {
				t.Fatalf("%+v %v", backups, err)
			}
			if after, _ := m.current(id); after.State != "ready" || after.Generation != 2 || after.LastError != nil || runner.now(id) != "two" {
				t.Fatalf("%+v", after)
			}
			if _, status, opError := settledOp(t, m, unit, id); status != "failed" || opError == nil || opError.Code != last.Error.Code {
				t.Fatalf("%s %+v", status, opError)
			}
		})
		t.Run(name+", and it does not start again", func(t *testing.T) {
			ctx := within(t)
			m, unit, runner, _, id, one := backedUp(t)
			runner.set2(func(r *dataRunner) { r.fails[tc.call] = tc.err })
			runner.set(func(r *capabilityRunner) {
				r.onStart = func(l Launch) {
					r.set(func(r *capabilityRunner) { r.status[id] = RuntimeStatus{Exists: true, GaveUp: true, Restarts: 4} })
				}
			})
			if _, err := m.RestoreData(ctx, unit, restoreOrder(id, one.ID)); err != nil {
				t.Fatal(err)
			}
			last := restored(t, m, unit, id)
			if last.State != RestoreFailed || last.Replaced || last.Started || last.Error == nil || last.Error.Code != asError(tc.err).Code || !strings.Contains(last.Error.Message, "the data was left as it is. The service did not start again: SERVICE_RESTART_GAVE_UP") {
				t.Fatalf("%+v %v", last, last.Error)
			}
			if after, _ := m.current(id); after.State != "failed" || after.Generation != 2 {
				t.Fatalf("%+v", after)
			}
		})
		t.Run(name+", of one that does not run", func(t *testing.T) {
			ctx := within(t)
			m, unit, runner, _, id, one := backedUp(t)
			if _, err := m.Execute(ctx, unit, Request{Action: "stop", OperationID: "stop", ServiceID: id}); err != nil {
				t.Fatal(err)
			}
			waitManager(t, m, unit, id, "stopped")
			runner.set2(func(r *dataRunner) { r.fails[tc.call] = tc.err })
			order := restoreOrder(id, one.ID)
			order.Start = true
			if _, err := m.RestoreData(ctx, unit, order); err != nil {
				t.Fatal(err)
			}
			last := restored(t, m, unit, id)
			if last.State != RestoreFailed || last.Replaced || last.Started || last.Error.Message != tc.stays+"; the data was left as it is" {
				t.Fatalf("%+v %v", last, last.Error)
			}
			if after, _ := m.current(id); after.State != "stopped" || after.Generation != 1 {
				t.Fatalf("%+v", after)
			}
		})
	}
	t.Run("what was kept for it stays where it cannot be deleted", func(t *testing.T) {
		ctx := within(t)
		m, unit, runner, _, id, one := backedUp(t)
		runner.set2(func(r *dataRunner) {
			r.fails["restore"], r.fails["delete"] = Fail(CodeBackupInvalid, "the copy is damaged"), Fail("RUNNER_UNAVAILABLE", "away")
		})
		if _, err := m.RestoreData(ctx, unit, restoreOrder(id, one.ID)); err != nil {
			t.Fatal(err)
		}
		if last := restored(t, m, unit, id); last.State != RestoreFailed || !last.Kept || contentOf(t, runner, id, last.PreviousID) != "two" {
			t.Fatalf("%+v", last)
		}
	})
	// The runner was away on the way: it left either, and nobody knows which.
	for name, after := range map[string]string{"it was not replaced": "two", "it was replaced": "one"} {
		t.Run("the runner broke off, and "+name, func(t *testing.T) {
			ctx := within(t)
			m, unit, runner, _, id, one := backedUp(t)
			runner.set2(func(r *dataRunner) {
				r.fails["restore"] = Fail("RUNNER_UNAVAILABLE", "the connection was lost")
				r.lost = func() { r.data[id] = after }
			})
			if _, err := m.RestoreData(ctx, unit, restoreOrder(id, one.ID)); err != nil {
				t.Fatal(err)
			}
			last := restored(t, m, unit, id)
			if last.State != RestoreFailed || !last.Kept || last.Replaced || !last.Undecided || !last.Started || last.Error.Code != "RUNNER_UNAVAILABLE" || !strings.Contains(last.Error.Message, "the connection was lost; it is not known whether the data was replaced") || !strings.Contains(last.Error.Message, last.PreviousID+". The service was started again") {
				t.Fatalf("%+v %v", last, last.Error)
			}
			if runner.now(id) != after || contentOf(t, runner, id, last.PreviousID) != "two" {
				t.Fatalf("%q", runner.now(id))
			}
			if r, _ := m.current(id); r.State != "ready" || r.Generation != 2 {
				t.Fatalf("%+v", r)
			}
		})
	}
	// Past the point of no return the backup is put in place, by that call or by the
	// runner's next inspection or start of the service, which waits for it.
	t.Run("the runner broke off after it could not go back", func(t *testing.T) {
		ctx := within(t)
		m, unit, runner, _, id, one := backedUp(t)
		runner.set2(func(r *dataRunner) {
			r.fails["restore"] = &Error{Code: "RUNNER_UNAVAILABLE", Message: "the runner was stopped", Retryable: true, Details: map[string]any{"replaced": true}}
			r.lost = func() { r.data[id] = "one" }
		})
		if _, err := m.RestoreData(ctx, unit, restoreOrder(id, one.ID)); err != nil {
			t.Fatal(err)
		}
		last := restored(t, m, unit, id)
		if last.State != RestoreSucceeded || !last.Replaced || last.Undecided || !last.Kept || !last.Started || last.Error != nil {
			t.Fatalf("%+v %v", last, last.Error)
		}
		if runner.now(id) != "one" || contentOf(t, runner, id, last.PreviousID) != "two" {
			t.Fatalf("%q", runner.now(id))
		}
		if r, _ := m.current(id); r.State != "ready" || r.Generation != 2 {
			t.Fatalf("%+v", r)
		}
	})
	// A runner that does not say (an older one) leaves it open, as a lost connection does.
	t.Run("the runner broke off and did not say how far", func(t *testing.T) {
		ctx := within(t)
		m, unit, runner, _, id, one := backedUp(t)
		runner.set2(func(r *dataRunner) {
			r.fails["restore"] = &Error{Code: "RUNNER_UNAVAILABLE", Message: "the runner was stopped", Details: map[string]any{"replaced": "yes"}}
		})
		if _, err := m.RestoreData(ctx, unit, restoreOrder(id, one.ID)); err != nil {
			t.Fatal(err)
		}
		if last := restored(t, m, unit, id); last.State != RestoreFailed || !last.Undecided || last.Replaced || !last.Kept {
			t.Fatalf("%+v %v", last, last.Error)
		}
	})
	t.Run("it cannot be stopped", func(t *testing.T) {
		ctx := within(t)
		m, unit, runner, _, id, one := backedUp(t)
		runner.mu.Lock()
		runner.stopFailure = true
		runner.mu.Unlock()
		if _, err := m.RestoreData(ctx, unit, restoreOrder(id, one.ID)); err != nil {
			t.Fatal(err)
		}
		last := restored(t, m, unit, id)
		if last.State != RestoreFailed || last.Kept || last.Replaced || last.Started || last.Error.Code != "STOP_UNCONFIRMED" || !last.Error.Retryable {
			t.Fatalf("%+v %v", last, last.Error)
		}
		if calls := runner.calls(); len(calls) != 0 || runner.now(id) != "two" {
			t.Fatalf("%v", calls)
		}
		stuck, _ := m.current(id)
		if stuck.State != "stopping" || stuck.Phase != "" || stuck.LastError == nil || stuck.LastError.Code != "STOP_UNCONFIRMED" {
			t.Fatalf("%+v", stuck)
		}
		_, err := m.RestoreData(ctx, unit, RestoreOrder{OperationID: "again", ServiceID: id, BackupID: one.ID, Start: true})
		requireCode(t, err, "SERVICE_NOT_READY")
		// As soon as it can be it is, and the order can be given again.
		runner.mu.Lock()
		runner.stopFailure = false
		runner.mu.Unlock()
		waitManager(t, m, unit, id, "stopped")
		if _, err := m.RestoreData(ctx, unit, RestoreOrder{OperationID: "again", ServiceID: id, BackupID: one.ID, Start: true}); err != nil {
			t.Fatal(err)
		}
		if last = restored(t, m, unit, id); last.State != RestoreSucceeded || !last.Started || runner.now(id) != "one" {
			t.Fatalf("%+v %v", last, last.Error)
		}
	})
}

// A service that does not start with the data that was put back is left so, with
// the reason; the data it had is put back by another order.
func TestAServiceThatDoesNotStartWithItsBackup(t *testing.T) {
	ctx := within(t)
	m, unit, runner, _, id, one := backedUp(t)
	runner.set(func(r *capabilityRunner) {
		r.onStart = func(l Launch) {
			data := runner.now(id)
			r.set(func(r *capabilityRunner) {
				delete(r.status, id)
				if data == "one" {
					r.status[id] = RuntimeStatus{Exists: true, GaveUp: true, Restarts: 4, ExitReason: ExitReasonExit}
				}
			})
		}
	})
	if _, err := m.RestoreData(ctx, unit, restoreOrder(id, one.ID)); err != nil {
		t.Fatal(err)
	}
	last := restored(t, m, unit, id)
	if last.State != RestoreFailed || !last.Kept || !last.Replaced || last.Started || runner.now(id) != "one" {
		t.Fatalf("%+v %v", last, last.Error)
	}
	e := last.Error
	if e == nil || e.Code != "SERVICE_RESTART_GAVE_UP" || !strings.Contains(e.Message, "the data was restored, but the service did not start with it: website process kept exiting") || !strings.Contains(e.Message, last.PreviousID) ||
		e.Details["previous_id"] != last.PreviousID || e.Details["backup_id"] != one.ID || e.Details["replaced"] != true || detail(e, "restarts") != "4" {
		t.Fatalf("%+v %v", e, e.Details)
	}
	failed, status, opError := settledOp(t, m, unit, id)
	if failed.State != "failed" || failed.Generation != 2 || failed.LastError == nil || failed.LastError.Code != "SERVICE_RESTART_GAVE_UP" || status != "failed" || opError.Message != e.Message {
		t.Fatalf("%+v %s %+v", failed, status, opError)
	}
	if _, err := m.RestoreData(ctx, unit, RestoreOrder{OperationID: "back", ServiceID: id, BackupID: last.PreviousID, Start: true}); err != nil {
		t.Fatal(err)
	}
	back := restored(t, m, unit, id)
	if back.State != RestoreSucceeded || !back.Started || runner.now(id) != "two" || back.PreviousID == last.PreviousID || contentOf(t, runner, id, back.PreviousID) != "one" {
		t.Fatalf("%+v %v", back, back.Error)
	}
	if r, _ := m.current(id); r.State != "ready" || r.Generation != 3 {
		t.Fatalf("%+v", r)
	}
}

// A later order ends it where it is, and nothing is started by it any more.
func TestWhatEndsARestore(t *testing.T) {
	stop := func(m *Manager, unit Scope, id string) error {
		_, err := m.Execute(context.Background(), unit, Request{Action: "stop", OperationID: "stop", ServiceID: id})
		return err
	}
	for name, tc := range map[string]struct {
		at       string
		do       func(*Manager, Scope, string) error
		data     string
		state    string
		replaced bool
	}{
		"a stop while its data is kept":       {"backup", stop, "two", RestoreCancelled, false},
		"a stop while its data is replaced":   {"restore", stop, "two", RestoreCancelled, false},
		"stopping everything on the network":  {"restore", func(m *Manager, _ Scope, _ string) error { _, err := stopAll(m); return err }, "two", RestoreCancelled, false},
		"a stop while it is started again":    {"start", stop, "one", RestoreSucceeded, true},
		"a deletion while its data is kept":   {"backup", func(m *Manager, unit Scope, id string) error { return m.DeleteService(context.Background(), unit, id) }, "", "", false},
		"a deletion while it is started":      {"start", func(m *Manager, unit Scope, id string) error { return m.DeleteService(context.Background(), unit, id) }, "", "", false},
		"the account's end while it is under": {"restore", func(m *Manager, unit Scope, _ string) error { return m.DeleteOwner(context.Background(), unit.Owner) }, "", "", false},
	} {
		t.Run(name, func(t *testing.T) {
			ctx := within(t)
			m, unit, runner, gateway, id, one := backedUp(t)
			if tc.at == "start" {
				if _, err := m.SaveServiceConfig(ctx, unit, id, ServiceConfig{StartTimeoutSeconds: 60}); err != nil {
					t.Fatal(err)
				}
				gateway.mu.Lock()
				gateway.failProbe = true
				gateway.mu.Unlock()
			} else {
				defer runner.hold(tc.at)()
			}
			if _, err := m.RestoreData(ctx, unit, restoreOrder(id, one.ID)); err != nil {
				t.Fatal(err)
			}
			if tc.at == "start" {
				waitCurrent(t, m, id, func(r Record) bool { return r.Generation == 2 && r.State == "starting" })
			} else {
				waitCalls(t, runner, tc.at)
			}
			if err := tc.do(m, unit, id); err != nil {
				t.Fatal(err)
			}
			if tc.state == "" {
				waitTold(t, "that it is gone", func() bool { _, there := m.current(id); return !there })
				waitTold(t, "that it is over", func() bool { return !dataBusyWith(m, id) })
				return
			}
			last := restored(t, m, unit, id)
			if last.State != tc.state || last.Replaced != tc.replaced || last.Started || runner.now(id) != tc.data || last.Undecided != (tc.at == "restore") || last.Kept != (tc.at != "backup") {
				t.Fatalf("%+v %v %q", last, last.Error, runner.now(id))
			}
			if says := map[string]string{"backup": "came before its data was replaced", "restore": "it is either what it was or the backup"}[tc.at]; says != "" && !strings.Contains(last.Error.Message, says) {
				t.Fatalf("%v", last.Error)
			}
			waitManager(t, m, unit, id, "stopped")
			time.Sleep(60 * time.Millisecond)
			runner.mu.Lock()
			_, running := runner.instances[id]
			runner.mu.Unlock()
			if running || dataBusyWith(m, id) {
				t.Fatal("it was started all the same")
			}
			var op operation
			waitTold(t, "what came of the order", func() bool {
				m.mu.Lock()
				defer m.mu.Unlock()
				op = m.disk.Operations[scopeKey(Scope{Owner: unit.Owner, Session: "unit:" + unit.Unit, Unit: unit.Unit})+":restore"]
				return op.Status != "accepted"
			})
			if want := map[string]string{RestoreCancelled: "cancelled", RestoreSucceeded: "completed"}[tc.state]; op.Status != want {
				t.Fatalf("%+v", op)
			}
		})
	}
	t.Run("a stop before its turn", func(t *testing.T) {
		// That is what it is then, also where it cannot be stopped yet.
		ctx := within(t)
		m, unit, runner, _, id, one := backedUp(t)
		runner.mu.Lock()
		runner.stopFailure = true
		runner.mu.Unlock()
		m.mu.Lock()
		turn := m.serviceLockLocked(id)
		m.mu.Unlock()
		turn.Lock()
		_, err := m.RestoreData(ctx, unit, restoreOrder(id, one.ID))
		if err == nil {
			err = stop(m, unit, id)
		}
		turn.Unlock()
		if err != nil {
			t.Fatal(err)
		}
		if last := restored(t, m, unit, id); last.State != RestoreCancelled || last.Kept {
			t.Fatalf("%+v", last)
		}
		runner.mu.Lock()
		runner.stopFailure = false
		runner.mu.Unlock()
		waitManager(t, m, unit, id, "stopped")
		if calls := runner.calls(); len(calls) != 0 {
			t.Fatalf("%v", calls)
		}
	})
}

// What could not be carried out is refused while the service still runs.
func TestARestoreThatIsRefused(t *testing.T) {
	ctx := within(t)
	same := func(t *testing.T, m *Manager, id string, before Record) {
		t.Helper()
		if after, _ := m.current(id); after.State != before.State || after.Generation != before.Generation || after.ControlID != before.ControlID {
			t.Fatalf("%+v", after)
		}
		if _, there, err := m.LastDataRestore(ctx, scopeOf(before), id); there || err != nil {
			t.Fatalf("%v %v", there, err)
		}
		if dataBusyWith(m, id) {
			t.Fatal("its backups are taken")
		}
	}
	t.Run("a backup there is not", func(t *testing.T) {
		m, unit, _, _, id, _ := backedUp(t)
		before, _ := m.current(id)
		_, err := m.RestoreData(ctx, unit, restoreOrder(id, "bak_"+strings.Repeat("0", 32)))
		requireCode(t, err, CodeBackupNotFound)
		same(t, m, id, before)
		for _, operation := range []string{"", "a b"} {
			_, err = m.RestoreData(ctx, unit, RestoreOrder{OperationID: operation, ServiceID: id, BackupID: "bak_" + strings.Repeat("0", 32)})
			requireCode(t, err, "INVALID_ARGUMENT")
		}
	})
	t.Run("another order has its name", func(t *testing.T) {
		m, unit, _, _, id, one := backedUp(t)
		if _, err := m.Execute(ctx, unit, Request{Action: "open", OperationID: "restore", ServiceID: id}); err != nil {
			t.Fatal(err)
		}
		_, err := m.RestoreData(ctx, unit, restoreOrder(id, one.ID))
		requireCode(t, err, "IDEMPOTENCY_CONFLICT")
		record, _ := m.current(id)
		full := Scope{Owner: unit.Owner, Unit: unit.Unit, Workspace: record.Workspace}
		build, err := m.Build(ctx, full, BuildOrder{OperationID: "built", Spec: goSpec("svc")})
		if err != nil {
			t.Fatal(err)
		}
		waitRun(t, m, full, build.ID, runOver)
		_, err = m.RestoreData(ctx, unit, RestoreOrder{OperationID: "built", ServiceID: id, BackupID: one.ID})
		requireCode(t, err, "IDEMPOTENCY_CONFLICT")
		// And its own is no other's.
		if _, err = m.RestoreData(ctx, unit, RestoreOrder{OperationID: "mine", ServiceID: id, BackupID: one.ID}); err != nil {
			t.Fatal(err)
		}
		restored(t, m, unit, id)
		_, err = m.Execute(ctx, unit, Request{Action: "stop", OperationID: "mine", ServiceID: id})
		requireCode(t, err, "IDEMPOTENCY_CONFLICT")
		_, err = m.Build(ctx, full, BuildOrder{OperationID: "mine", Spec: goSpec("svc")})
		requireCode(t, err, "IDEMPOTENCY_CONFLICT")
	})
	t.Run("a version is being built", func(t *testing.T) {
		m, unit, runner, _, id, one := backedUp(t)
		record, _ := m.current(id)
		full := Scope{Owner: unit.Owner, Unit: unit.Unit, Workspace: record.Workspace}
		writeProject(t, full, "svc", "v2")
		runner.with(func(r *buildingRunner) { r.hold = true })
		run, err := m.Deploy(ctx, full, DeployOrder{OperationID: "two", ServiceID: id, Spec: goSpec("svc")})
		if err != nil {
			t.Fatal(err)
		}
		waitRun(t, m, full, run.ID, func(run BuildRun) bool { return run.State == RunBuilding })
		before, _ := m.current(id)
		_, err = m.RestoreData(ctx, unit, restoreOrder(id, one.ID))
		requireCode(t, err, "SERVICE_NOT_READY")
		if !asError(err).Retryable {
			t.Fatal(err)
		}
		same(t, m, id, before)
		runner.with(func(r *buildingRunner) { r.hold = false })
		waitRun(t, m, full, run.ID, runOver)
	})
	t.Run("another order has its backups", func(t *testing.T) {
		m, unit, runner, _, id, one := backedUp(t)
		release := runner.hold("backup")
		made := make(chan error, 1)
		go func() {
			_, err := m.BackupData(within(t), unit, id, "two")
			made <- err
		}()
		waitCalls(t, runner, "backup")
		_, err := m.RestoreData(ctx, unit, restoreOrder(id, one.ID))
		requireCode(t, err, CodeDataBusy)
		release()
		if err = <-made; err != nil {
			t.Fatal(err)
		}
	})
	t.Run("its lease ran out", func(t *testing.T) {
		m, unit, runner, _, id, one := backedUp(t)
		if _, err := m.Execute(ctx, unit, Request{Action: "stop", OperationID: "stop", ServiceID: id}); err != nil {
			t.Fatal(err)
		}
		waitManager(t, m, unit, id, "stopped")
		editRecord(t, m, id, func(r *Record) { r.LeaseExpiresAt = time.Now().Add(-time.Second) })
		order := restoreOrder(id, one.ID)
		order.Start = true
		_, err := m.RestoreData(ctx, unit, order)
		requireCode(t, err, "LEASE_EXPIRED")
		// Its data can be put back all the same.
		order.Start = false
		if _, err = m.RestoreData(ctx, unit, order); err != nil {
			t.Fatal(err)
		}
		if last := restored(t, m, unit, id); last.State != RestoreSucceeded || runner.now(id) != "one" {
			t.Fatalf("%+v %v", last, last.Error)
		}
	})
	t.Run("there is no room to start it", func(t *testing.T) {
		m, unit, _, _, id, one := backedUp(t)
		if _, err := m.Execute(ctx, unit, Request{Action: "stop", OperationID: "stop", ServiceID: id}); err != nil {
			t.Fatal(err)
		}
		waitManager(t, m, unit, id, "stopped")
		record, _ := m.current(id)
		startReady(t, m, Scope{Owner: "owner-c", Session: "other", Workspace: record.Workspace}, startRequestIn("other", "other", "svc"))
		policy := DefaultPolicy()
		policy.MaxTotal, policy.MaxPerUser, policy.MaxPerSession = 1, 1, 1
		if _, err := m.UpdateSettings(ctx, policy); err != nil {
			t.Fatal(err)
		}
		order := restoreOrder(id, one.ID)
		order.Start = true
		_, err := m.RestoreData(ctx, unit, order)
		requireCode(t, err, "QUOTA_EXCEEDED")
	})
	t.Run("it could not be started again", func(t *testing.T) {
		m, unit, runner, _, id, one := backedUp(t)
		before, _ := m.current(id)
		withProfile(t, m, runner.buildingRunner, "go-web", func(row *ProfileInfo) { row.Run, row.Reason = false, "run image is missing" })
		_, err := m.RestoreData(ctx, unit, restoreOrder(id, one.ID))
		requireCode(t, err, "PROFILE_UNAVAILABLE")
		same(t, m, id, before)
		withProfile(t, m, runner.buildingRunner, "go-web", func(row *ProfileInfo) { row.Run, row.Reason = true, "" })
		m.mu.Lock()
		err = m.commitLocked(func(d *diskState) { delete(d.Artifacts[unit.Owner], before.Artifact.Digest) })
		m.mu.Unlock()
		if err != nil {
			t.Fatal(err)
		}
		_, err = m.RestoreData(ctx, unit, restoreOrder(id, one.ID))
		requireCode(t, err, CodeArtifactInvalid)
		same(t, m, id, before)
	})
	t.Run("it runs its source as it is", func(t *testing.T) {
		m, unit, runner, _, id, one := backedUp(t)
		record := editRecord(t, m, id, func(r *Record) {
			r.Artifact = nil
			r.Spec = Spec{Name: "svc", ProjectRoot: "svc", Profile: "python-web", StartArgv: []string{"python3", "app.py"}, HealthPath: "/", LeaseSeconds: r.Spec.LeaseSeconds}
		})
		_, err := m.RestoreData(ctx, unit, restoreOrder(id, one.ID))
		requireCode(t, err, "INVALID_PROJECT_ROOT")
		full := Scope{Owner: unit.Owner, Unit: unit.Unit, Workspace: record.Workspace}
		withProfile(t, m, runner.buildingRunner, "python-web", func(row *ProfileInfo) { row.Run = false })
		_, err = m.RestoreData(ctx, full, restoreOrder(id, one.ID))
		requireCode(t, err, "PROFILE_UNAVAILABLE")
		withProfile(t, m, runner.buildingRunner, "python-web", func(row *ProfileInfo) { row.Run = true })
		if _, err = m.RestoreData(ctx, full, restoreOrder(id, one.ID)); err != nil {
			t.Fatal(err)
		}
		if last := restored(t, m, unit, id); last.State != RestoreSucceeded || !last.Started || runner.now(id) != "one" {
			t.Fatalf("%+v %v", last, last.Error)
		}
		if r, _ := m.current(id); r.State != "ready" || r.Generation != 2 || r.Artifact != nil {
			t.Fatalf("%+v", r)
		}
		_, err = m.RestoreData(ctx, Scope{Owner: unit.Owner, Unit: unit.Unit, Workspace: "relative"}, RestoreOrder{OperationID: "bad", ServiceID: id, BackupID: one.ID})
		if err == nil {
			t.Fatal("a workspace that is none was taken")
		}
	})
}

// A service whose lease runs out meanwhile is left stopped, with its data.
func TestARestoreThatOutlivesTheLease(t *testing.T) {
	ctx := within(t)
	m, unit, runner, _, id, one := backedUp(t)
	release := runner.hold("restore")
	if _, err := m.RestoreData(ctx, unit, restoreOrder(id, one.ID)); err != nil {
		t.Fatal(err)
	}
	waitCalls(t, runner, "restore")
	m.mu.Lock()
	err := m.commitLocked(func(d *diskState) {
		r := d.Records[id]
		r.LeaseExpiresAt = time.Now().Add(-time.Second)
		d.Records[id] = r
	})
	m.mu.Unlock()
	release()
	if err != nil {
		t.Fatal(err)
	}
	last := restored(t, m, unit, id)
	if last.State != RestoreFailed || !last.Replaced || last.Started || last.Error.Code != "LEASE_EXPIRED" || runner.now(id) != "one" {
		t.Fatalf("%+v %v", last, last.Error)
	}
	if r, _ := m.current(id); r.State != "stopped" || r.Phase != "" || r.TerminalTarget != "" || r.Generation != 1 {
		t.Fatalf("%+v", r)
	}
}

// A start that is under way is ended for it.
func TestARestoreOfAServiceThatIsStarted(t *testing.T) {
	ctx := within(t)
	m, unit, runner, _, id, one := backedUp(t)
	runner.set(func(r *capabilityRunner) { r.caps.Features = without(r.caps.Features, FeatureSourceArtifact) })
	if err := m.Preflight(ctx); err != nil {
		t.Fatal(err)
	}
	record := editRecord(t, m, id, func(r *Record) {
		r.Artifact = nil
		r.Spec = Spec{Name: "svc", ProjectRoot: "svc", Profile: "python-web", StartArgv: []string{"python3", "app.py"}, HealthPath: "/", LeaseSeconds: r.Spec.LeaseSeconds}
	})
	full := Scope{Owner: unit.Owner, Unit: unit.Unit, Workspace: record.Workspace}
	release := runner.hold("start")
	if _, err := m.Execute(ctx, full, Request{Action: "restart", OperationID: "again", ServiceID: id}); err != nil {
		t.Fatal(err)
	}
	waitCalls(t, runner, "start")
	if _, err := m.RestoreData(ctx, full, restoreOrder(id, one.ID)); err != nil {
		t.Fatal(err)
	}
	waitCalls(t, runner, "restore")
	release()
	if last := restored(t, m, unit, id); last.State != RestoreSucceeded || !last.Started || runner.now(id) != "one" {
		t.Fatalf("%+v %v", last, last.Error)
	}
	if r, _ := m.current(id); r.State != "ready" || r.Generation != 3 {
		t.Fatalf("%+v", r)
	}
}

// Two of the same order are one.
func TestTheSameRestoreTwiceAtOnce(t *testing.T) {
	ctx := within(t)
	m, unit, runner, _, id, one := backedUp(t)
	var errs [8]error
	var restores [8]DataRestore
	var wg sync.WaitGroup
	release := runner.hold("list")
	for i := range errs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			restores[i], errs[i] = m.RestoreData(ctx, unit, restoreOrder(id, one.ID))
		}()
	}
	waitTold(t, "that all have come as far", func() bool { return len(runner.calls()) == len(errs) })
	runner.set2(func(r *dataRunner) { r.order = nil })
	release()
	wg.Wait()
	for i, err := range errs {
		if err != nil || restores[i].PreviousID != restores[0].PreviousID {
			t.Fatalf("%+v %v", restores[i], err)
		}
	}
	if last := restored(t, m, unit, id); last.State != RestoreSucceeded {
		t.Fatalf("%+v", last)
	}
	if calls := runner.calls(); len(calls) != 2 {
		t.Fatalf("%v", calls)
	}
}

// The host was restarted on the way: how far it was is known, and the service is
// stopped, if it was not, and not started by anything.
func TestARestoreThatTheHostDidNotFinish(t *testing.T) {
	for name, tc := range map[string]struct {
		at       string
		kept     bool
		replaced bool
		says     string
	}{
		"its data was not kept yet":    {"backup", false, false, "before the data was replaced: it was left as it is"},
		"its data was being replaced":  {"restore", true, false, "it is either what it was or the backup. The data from before is kept as backup pre_"},
		"it was not started again yet": {"start", true, true, "after the data was replaced and before the service was started again. The data from before is kept as backup pre_"},
	} {
		t.Run(name, func(t *testing.T) {
			ctx := within(t)
			m, unit, runner, _, id, one := backedUp(t)
			if tc.at == "start" {
				// Its next generation is not there yet: the record is as it was while
				// its data was replaced.
				release := runner.hold("restore")
				if _, err := m.RestoreData(ctx, unit, restoreOrder(id, one.ID)); err != nil {
					t.Fatal(err)
				}
				waitCalls(t, runner, "restore")
				closed := make(chan error, 1)
				go func() { closed <- m.Close() }()
				if err := <-closed; err != nil {
					t.Fatal(err)
				}
				release()
				m.mu.Lock()
				last := m.disk.Restores[id]
				last.Kept, last.Replaced = true, true
				err := m.commitLocked(func(d *diskState) { d.Restores[id] = last })
				m.mu.Unlock()
				if err != nil {
					t.Fatal(err)
				}
			} else {
				defer runner.hold(tc.at)()
				if _, err := m.RestoreData(ctx, unit, restoreOrder(id, one.ID)); err != nil {
					t.Fatal(err)
				}
				waitCalls(t, runner, tc.at)
				if err := m.Close(); err != nil {
					t.Fatal(err)
				}
			}
			m.mu.Lock()
			key := m.disk.Restores[id].Key
			m.mu.Unlock()
			next, err := NewManager(m.options)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = next.Close() })
			if err = next.Preflight(ctx); err != nil {
				t.Fatal(err)
			}
			last, there, err := next.LastDataRestore(ctx, unit, id)
			if err != nil || !there || last.State != RestoreFailed || last.Kept != tc.kept || last.Replaced != tc.replaced || last.FinishedAt.IsZero() || last.Error == nil || last.Error.Code != CodeRestoreInterrupted || !last.Error.Retryable || !strings.Contains(last.Error.Message, tc.says) {
				t.Fatalf("%+v %v %v", last, last.Error, err)
			}
			next.mu.Lock()
			op := next.disk.Operations[key]
			next.mu.Unlock()
			if op.Status != "failed" || op.Error == nil || op.Error.Code != CodeRestoreInterrupted {
				t.Fatalf("%+v", op)
			}
			r := waitCurrent(t, next, id, func(r Record) bool { return !active(r.State) })
			if r.State != "stopped" || r.Phase != "" || r.Generation != 1 {
				t.Fatalf("%+v", r)
			}
			time.Sleep(60 * time.Millisecond)
			runner.mu.Lock()
			_, running := runner.instances[id]
			runner.mu.Unlock()
			if running {
				t.Fatal("it was started")
			}
			// It is put back, or started, as any other.
			runner.set2(func(r *dataRunner) { r.holds = map[string]chan struct{}{} })
			if _, err = next.RestoreData(ctx, unit, RestoreOrder{OperationID: "again", ServiceID: id, BackupID: one.ID, Start: true}); err != nil {
				t.Fatal(err)
			}
			if last = restored(t, next, unit, id); last.State != RestoreSucceeded || !last.Started || runner.now(id) != "one" {
				t.Fatalf("%+v %v", last, last.Error)
			}
		})
	}
	t.Run("while it was started again", func(t *testing.T) {
		ctx := within(t)
		m, unit, _, gateway, id, one := backedUp(t)
		if _, err := m.SaveServiceConfig(ctx, unit, id, ServiceConfig{StartTimeoutSeconds: 60}); err != nil {
			t.Fatal(err)
		}
		gateway.mu.Lock()
		gateway.failProbe = true
		gateway.mu.Unlock()
		if _, err := m.RestoreData(ctx, unit, restoreOrder(id, one.ID)); err != nil {
			t.Fatal(err)
		}
		waitCurrent(t, m, id, func(r Record) bool { return r.Generation == 2 && r.State == "starting" })
		if err := m.Close(); err != nil {
			t.Fatal(err)
		}
		gateway.mu.Lock()
		gateway.failProbe = false
		gateway.mu.Unlock()
		next, err := NewManager(m.options)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = next.Close() })
		if err = next.Preflight(ctx); err != nil {
			t.Fatal(err)
		}
		// What was started is looked at like anything else that runs.
		waitGeneration(t, next, id, 2)
		if last, _, _ := next.LastDataRestore(ctx, unit, id); last.State != RestoreFailed || !last.Replaced || last.Error.Code != CodeRestoreInterrupted {
			t.Fatalf("%+v", last)
		}
	})
	t.Run("of a service that is gone", func(t *testing.T) {
		d := diskState{Records: map[string]Record{}, Operations: map[string]operation{}, Restores: map[string]dataRestore{"ws_gone": {DataRestore: DataRestore{ServiceID: "ws_gone", State: RestoreRunning}}}}
		settleRestores(&d, time.Now())
		if len(d.Restores) != 0 {
			t.Fatalf("%+v", d.Restores)
		}
	})
}

// Every order in its own order: backups made, put back and deleted while others
// are, with the service stopped and started in between.
func TestRestoresAndBackupsTogether(t *testing.T) {
	m, unit, runner, _, id, one := backedUp(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	done := make(chan struct{})
	for worker := range 4 {
		go func() {
			defer func() { done <- struct{}{} }()
			for i := range 6 {
				name := fmt.Sprintf("w%d-%d", worker, i)
				switch (worker + i) % 4 {
				case 0:
					_, _ = m.BackupData(ctx, unit, id, name)
				case 1:
					_, _ = m.RestoreData(ctx, unit, RestoreOrder{OperationID: name, ServiceID: id, BackupID: one.ID, Start: true})
				case 2:
					if backups, err := m.DataBackups(ctx, unit, id); err == nil && len(backups) > 2 && backups[0].ID != one.ID {
						_ = m.DeleteDataBackup(ctx, unit, id, backups[0].ID)
					}
				case 3:
					_, _ = m.Execute(ctx, unit, Request{Action: []string{"stop", "restart"}[i%2], OperationID: name, ServiceID: id})
				}
			}
		}()
	}
	for range 4 {
		<-done
	}
	waitTold(t, "that all is over", func() bool {
		m.mu.Lock()
		defer m.mu.Unlock()
		r := m.disk.Records[id]
		return m.dataWork[id] == nil && m.busy[id] == 0 && m.pending[id] == "" && (r.State == "ready" || r.State == "stopped" || r.State == "failed")
	})
	m.mu.Lock()
	last := m.disk.Restores[id]
	m.mu.Unlock()
	if last.State == RestoreRunning {
		t.Fatalf("%+v", last)
	}
	runner.dmu.Lock()
	defer runner.dmu.Unlock()
	if len(runner.backups[id]) > MaxDataBackups {
		t.Fatalf("%d backups", len(runner.backups[id]))
	}
}
