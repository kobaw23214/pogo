package webservice

import (
	"context"
	"errors"
	"fmt"
	"io"
	"reflect"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"
)

func waitCalls(t *testing.T, runner *dataRunner, call string) {
	t.Helper()
	waitTold(t, "that it comes to "+call, func() bool {
		return slices.ContainsFunc(runner.calls(), func(c string) bool { return strings.HasPrefix(c, call) })
	})
}

func dataBusyWith(m *Manager, id string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.dataWork[id] != nil
}

func TestBackupData(t *testing.T) {
	m, unit, runner, _, first := dataFixture(t)
	ctx := within(t)
	id := first.ServiceID
	if backups, err := m.DataBackups(ctx, unit, id); err != nil || backups == nil || len(backups) != 0 {
		t.Fatalf("%v %v", backups, err)
	}
	one, err := m.BackupData(ctx, unit, id, "one")
	if err != nil || !backupName.MatchString(one.ID) || !strings.HasPrefix(one.ID, "bak_") || one.Bytes != 3 || one.Generation != 1 {
		t.Fatalf("%+v %v", one, err)
	}
	runner.set2(func(r *dataRunner) { r.data[id] = "two" })
	two, err := m.BackupData(ctx, unit, id, "two")
	if err != nil || two.ID == one.ID {
		t.Fatalf("%+v %v", two, err)
	}
	// The same order again is the same backup.
	again, err := m.BackupData(ctx, unit, id, "one")
	if err != nil || !reflect.DeepEqual(again, one) {
		t.Fatalf("%+v %v", again, err)
	}
	if calls := runner.calls(); len(calls) != 2 {
		t.Fatalf("%v", calls)
	}
	backups, err := m.DataBackups(ctx, unit, id)
	if err != nil || len(backups) != 2 || backups[0].ID != two.ID || backups[1].ID != one.ID {
		t.Fatalf("%+v %v", backups, err)
	}
	content, err := m.ReadDataBackup(ctx, unit, id, one.ID)
	if err != nil {
		t.Fatal(err)
	}
	if data, _ := io.ReadAll(content); string(data) != "one" {
		t.Fatalf("%s", data)
	}
	content.Close()
	uploaded, err := m.ReceiveDataBackup(ctx, unit, id, "up", strings.NewReader("theirs"))
	if err != nil || !strings.HasPrefix(uploaded.ID, "upl_") || uploaded.Bytes != 6 {
		t.Fatalf("%+v %v", uploaded, err)
	}
	if again, err = m.ReceiveDataBackup(ctx, unit, id, "up", strings.NewReader("other")); err != nil || again.ID != uploaded.ID || again.Bytes != 6 {
		t.Fatalf("%+v %v", again, err)
	}
	if err = m.DeleteDataBackup(ctx, unit, id, one.ID); err != nil {
		t.Fatal(err)
	}
	requireCode(t, m.DeleteDataBackup(ctx, unit, id, one.ID), CodeBackupNotFound)
	if backups, err = m.DataBackups(ctx, unit, id); err != nil || len(backups) != 2 {
		t.Fatalf("%+v %v", backups, err)
	}
	if r, _ := m.current(id); r.State != "ready" || r.Generation != 1 {
		t.Fatalf("%+v", r)
	}
	if runner.now(id) != "two" {
		t.Fatal(runner.now(id))
	}
	// One whose ID nobody made is not asked for.
	before := len(runner.calls())
	for _, wrong := range []string{"", "bak_", "../x", "bak_" + strings.Repeat("g", 32), "xxx_" + strings.Repeat("0", 32), "bak_" + strings.Repeat("0", 33)} {
		requireCode(t, m.DeleteDataBackup(ctx, unit, id, wrong), CodeBackupNotFound)
		_, err = m.ReadDataBackup(ctx, unit, id, wrong)
		requireCode(t, err, CodeBackupNotFound)
		_, err = m.RestoreData(ctx, unit, RestoreOrder{OperationID: "r", ServiceID: id, BackupID: wrong})
		requireCode(t, err, CodeBackupNotFound)
	}
	if len(runner.calls()) != before {
		t.Fatalf("%v", runner.calls()[before:])
	}
	_, err = m.ReadDataBackup(ctx, unit, id, "bak_"+strings.Repeat("0", 32))
	requireCode(t, err, CodeBackupNotFound)
	for _, operation := range []string{"", "a b", strings.Repeat("x", 300)} {
		_, err = m.BackupData(ctx, unit, id, operation)
		requireCode(t, err, "INVALID_ARGUMENT")
		_, err = m.ReceiveDataBackup(ctx, unit, id, operation, strings.NewReader(""))
		requireCode(t, err, "INVALID_ARGUMENT")
	}
}

// What an order is about, and who gives it, makes the backup's name.
func TestABackupIsNamedForItsOrder(t *testing.T) {
	one := Scope{Owner: "owner", Session: "unit:wu_a", Unit: "wu_a"}
	two := Scope{Owner: "owner", Session: "unit:wu_b", Unit: "wu_b"}
	names := []string{
		backupID(backupMade, one, "ws_1", "op"), backupID(backupUploaded, one, "ws_1", "op"), backupID(backupReplaced, one, "ws_1", "op"),
		backupID(backupMade, two, "ws_1", "op"), backupID(backupMade, one, "ws_2", "op"), backupID(backupMade, one, "ws_1", "op2"),
	}
	sort.Strings(names)
	if len(slices.Compact(slices.Clone(names))) != len(names) {
		t.Fatal(names)
	}
	for _, name := range names {
		if !backupName.MatchString(name) {
			t.Error(name)
		}
	}
	if backupID(backupMade, one, "ws_1", "op") != backupID(backupMade, one, "ws_1", "op") {
		t.Fatal("the same order has two names")
	}
}

func TestAServiceHasFiveBackups(t *testing.T) {
	m, unit, runner, _, first := dataFixture(t)
	ctx := within(t)
	id := first.ServiceID
	made := []DataBackup{}
	for i := range MaxDataBackups {
		b, err := m.BackupData(ctx, unit, id, fmt.Sprintf("op-%d", i))
		if err != nil {
			t.Fatal(err)
		}
		made = append(made, b)
	}
	full := func(err error) {
		t.Helper()
		requireCode(t, err, "QUOTA_EXCEEDED")
		e := asError(err)
		oldest, _ := e.Details["oldest"].(map[string]any)
		if e.Details["scope"] != "data_backups" || e.Details["current"] != 5 || e.Details["limit"] != 5 || oldest["id"] != made[0].ID || oldest["created_at"] != made[0].CreatedAt || oldest["bytes"] != made[0].Bytes || !strings.Contains(e.Message, made[0].ID) {
			t.Fatalf("%+v %v", e, e.Details)
		}
	}
	_, err := m.BackupData(ctx, unit, id, "op-6")
	full(err)
	_, err = m.ReceiveDataBackup(ctx, unit, id, "op-6", strings.NewReader("x"))
	full(err)
	before, _ := m.current(id)
	_, err = m.RestoreData(ctx, unit, RestoreOrder{OperationID: "back", ServiceID: id, BackupID: made[2].ID})
	full(err)
	if after, _ := m.current(id); after.State != "ready" || after.ControlID != before.ControlID || after.Generation != 1 {
		t.Fatalf("%+v", after)
	}
	// One that is there is answered all the same.
	if b, err := m.BackupData(ctx, unit, id, "op-3"); err != nil || b.ID != made[3].ID {
		t.Fatalf("%+v %v", b, err)
	}
	if err = m.DeleteDataBackup(ctx, unit, id, made[0].ID); err != nil {
		t.Fatal(err)
	}
	if _, err = m.BackupData(ctx, unit, id, "op-6"); err != nil {
		t.Fatal(err)
	}
	if calls := runner.calls(); len(calls) != 7 {
		t.Fatalf("%v", calls)
	}
}

// While its data is copied a service may be paused: it is not taken for one that
// does not answer, and nothing else is done with it.
func TestABackupHasTheServicesTurn(t *testing.T) {
	m, unit, runner, gateway, first := dataFixture(t)
	ctx := within(t)
	id := first.ServiceID
	release := runner.hold("backup")
	type answer struct {
		backup DataBackup
		err    error
	}
	ask := func(ctx context.Context) chan answer {
		answers := make(chan answer, 1)
		go func() {
			b, err := m.BackupData(ctx, unit, id, "one")
			answers <- answer{b, err}
		}()
		return answers
	}
	first1 := ask(ctx)
	waitCalls(t, runner, "backup")
	gateway.mu.Lock()
	gateway.failProbe = true
	gateway.mu.Unlock()
	time.Sleep(150 * time.Millisecond) // many rounds of health checks
	if r, _ := m.current(id); r.State != "ready" {
		t.Fatalf("%s %+v", r.State, r.LastError)
	}
	// The same order waits for the same copy, another is refused.
	second := ask(ctx)
	for name, do := range map[string]func() error{
		"another":    func() error { _, err := m.BackupData(ctx, unit, id, "two"); return err },
		"an upload":  func() error { _, err := m.ReceiveDataBackup(ctx, unit, id, "up", strings.NewReader("x")); return err },
		"a deletion": func() error { return m.DeleteDataBackup(ctx, unit, id, "bak_"+strings.Repeat("0", 32)) },
	} {
		if e := asError(do()); e.Code != CodeDataBusy || !e.Retryable {
			t.Errorf("%s: %+v", name, e)
		}
	}
	if _, err := m.DataBackups(ctx, unit, id); err != nil {
		t.Errorf("the list: %v", err)
	}
	// Who stops waiting ends nothing.
	short, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
	defer cancel()
	if got := <-ask(short); !errors.Is(got.err, context.DeadlineExceeded) {
		t.Fatalf("%+v", got)
	}
	gateway.mu.Lock()
	gateway.failProbe = false
	gateway.mu.Unlock()
	release()
	for _, answers := range []chan answer{first1, second} {
		if got := <-answers; got.err != nil || got.backup.Bytes != 3 {
			t.Fatalf("%+v", got)
		}
	}
	if calls := runner.calls(); len(calls) != 1 {
		t.Fatalf("%v", calls)
	}
	if _, err := m.BackupData(ctx, unit, id, "two"); err != nil {
		t.Fatal(err)
	}
}

// What is done with the service in the meantime does not wait for a copy.
func TestWhatEndsABackup(t *testing.T) {
	for name, tc := range map[string]struct {
		do    func(*Manager, Scope, string) error
		state string
	}{
		"a stop": {func(m *Manager, unit Scope, id string) error {
			_, err := m.Execute(context.Background(), unit, Request{Action: "stop", OperationID: "stop", ServiceID: id})
			return err
		}, "stopped"},
		"stopping everything on the network": {func(m *Manager, _ Scope, _ string) error { _, err := stopAll(m); return err }, "stopped"},
		"a deletion":                         {func(m *Manager, unit Scope, id string) error { return m.DeleteService(context.Background(), unit, id) }, ""},
		"the account's end":                  {func(m *Manager, unit Scope, _ string) error { return m.DeleteOwner(context.Background(), unit.Owner) }, ""},
	} {
		t.Run(name, func(t *testing.T) {
			m, unit, runner, _, first := dataFixture(t)
			id := first.ServiceID
			defer runner.hold("backup")()
			ended := make(chan error, 1)
			go func() {
				_, err := m.BackupData(within(t), unit, id, "one")
				ended <- err
			}()
			waitCalls(t, runner, "backup")
			if err := tc.do(m, unit, id); err != nil {
				t.Fatal(err)
			}
			select {
			case err := <-ended:
				requireCode(t, err, "OPERATION_CANCELLED")
			case <-time.After(5 * time.Second):
				t.Fatal("the copy goes on")
			}
			if tc.state == "" {
				waitTold(t, "that it is gone", func() bool { _, there := m.current(id); return !there })
			} else {
				waitCurrent(t, m, id, func(r Record) bool { return r.State == tc.state })
			}
			if dataBusyWith(m, id) {
				t.Fatal("its backups are still taken")
			}
		})
	}
	// Who has a backup made before it wants to have both.
	for name, do := range map[string]func(*Manager, Scope, string) error{
		"a restart": func(m *Manager, full Scope, id string) error {
			_, err := m.Execute(context.Background(), Scope{Owner: full.Owner, Unit: full.Unit}, Request{Action: "restart", OperationID: "two", ServiceID: id})
			return err
		},
		"a restart of its source": func(m *Manager, full Scope, id string) error {
			_, err := m.Execute(context.Background(), full, Request{Action: "restart", OperationID: "two", ServiceID: id})
			return err
		},
		"the next version": func(m *Manager, full Scope, id string) error {
			_, err := m.Deploy(context.Background(), full, DeployOrder{OperationID: "two", ServiceID: id, Spec: goSpec("svc")})
			return err
		},
	} {
		t.Run("not "+name, func(t *testing.T) {
			m, unit, runner, _, first := dataFixture(t)
			id := first.ServiceID
			record, _ := m.current(id)
			full := Scope{Owner: unit.Owner, Unit: unit.Unit, Workspace: record.Workspace}
			if name == "a restart of its source" {
				runner.set(func(r *capabilityRunner) { r.caps.Features = without(r.caps.Features, FeatureSourceArtifact) })
				if err := m.Preflight(within(t)); err != nil {
					t.Fatal(err)
				}
				editRecord(t, m, id, func(r *Record) {
					r.Artifact = nil
					r.Spec = Spec{Name: "svc", ProjectRoot: "svc", Profile: "python-web", StartArgv: []string{"python3", "app.py"}, HealthPath: "/", LeaseSeconds: r.Spec.LeaseSeconds}
				})
			}
			release := runner.hold("backup")
			ended := make(chan error, 1)
			go func() {
				_, err := m.BackupData(within(t), unit, id, "one")
				ended <- err
			}()
			waitCalls(t, runner, "backup")
			writeProject(t, full, "svc", "v2")
			if err := do(m, full, id); err != nil {
				t.Fatal(err)
			}
			time.Sleep(100 * time.Millisecond)
			if r, _ := m.current(id); r.Generation != 1 {
				t.Fatalf("it did not wait: %+v", r)
			}
			release()
			if err := <-ended; err != nil {
				t.Fatal(err)
			}
			waitGeneration(t, m, id, 2)
		})
	}
	t.Run("the host's end", func(t *testing.T) {
		m, unit, runner, _, first := dataFixture(t)
		defer runner.hold("backup")()
		ended := make(chan error, 1)
		go func() {
			_, err := m.BackupData(within(t), unit, first.ServiceID, "one")
			ended <- err
		}()
		waitCalls(t, runner, "backup")
		if err := m.Close(); err != nil {
			t.Fatal(err)
		}
		if err := <-ended; err == nil {
			t.Fatal("it was made")
		}
		_, err := m.BackupData(within(t), unit, first.ServiceID, "two")
		requireCode(t, err, "FEATURE_DISABLED")
	})
}

// An upload leaves the service alone, and goes when its reader or the service
// does.
func TestAnUpload(t *testing.T) {
	t.Run("the service goes on", func(t *testing.T) {
		m, unit, runner, _, first := dataFixture(t)
		id := first.ServiceID
		release := runner.hold("receive")
		ended := make(chan error, 1)
		go func() {
			_, err := m.ReceiveDataBackup(within(t), unit, id, "up", strings.NewReader("theirs"))
			ended <- err
		}()
		waitCalls(t, runner, "receive")
		if _, err := m.Execute(within(t), unit, Request{Action: "restart", OperationID: "restart", ServiceID: id}); err != nil {
			t.Fatal(err)
		}
		waitGeneration(t, m, id, 2)
		if _, err := m.Execute(within(t), unit, Request{Action: "stop", OperationID: "stop", ServiceID: id}); err != nil {
			t.Fatal(err)
		}
		waitManager(t, m, unit, id, "stopped")
		release()
		if err := <-ended; err != nil {
			t.Fatal(err)
		}
	})
	t.Run("who sends it stops", func(t *testing.T) {
		m, unit, runner, _, first := dataFixture(t)
		defer runner.hold("receive")()
		ctx, cancel := context.WithCancel(within(t))
		ended := make(chan error, 1)
		go func() {
			_, err := m.ReceiveDataBackup(ctx, unit, first.ServiceID, "up", strings.NewReader("theirs"))
			ended <- err
		}()
		waitCalls(t, runner, "receive")
		cancel()
		if err := <-ended; !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
		if dataBusyWith(m, first.ServiceID) {
			t.Fatal("its backups are still taken")
		}
	})
	t.Run("the service is deleted", func(t *testing.T) {
		m, unit, runner, _, first := dataFixture(t)
		defer runner.hold("receive")()
		ended := make(chan error, 1)
		go func() {
			_, err := m.ReceiveDataBackup(within(t), unit, first.ServiceID, "up", strings.NewReader("theirs"))
			ended <- err
		}()
		waitCalls(t, runner, "receive")
		if err := m.DeleteService(within(t), unit, first.ServiceID); err != nil {
			t.Fatal(err)
		}
		requireCode(t, <-ended, "OPERATION_CANCELLED")
	})
	t.Run("what is wrong with it", func(t *testing.T) {
		m, unit, runner, _, first := dataFixture(t)
		runner.set2(func(r *dataRunner) {
			r.fails["receive"] = &Error{Code: CodeBackupInvalid, Message: "a link", Details: map[string]any{"path": "a/b"}}
		})
		_, err := m.ReceiveDataBackup(within(t), unit, first.ServiceID, "up", strings.NewReader("theirs"))
		requireCode(t, err, CodeBackupInvalid)
		if asError(err).Details["path"] != "a/b" {
			t.Fatal(err)
		}
	})
}

// Which services, in which state and for whom.
func TestWhoseDataIsBackedUp(t *testing.T) {
	m, unit, runner, gateway, first := dataFixture(t)
	ctx := within(t)
	id := first.ServiceID
	each := func(scope Scope, service string) map[string]error {
		_, list := m.DataBackups(ctx, scope, service)
		_, made := m.BackupData(ctx, scope, service, "op")
		_, received := m.ReceiveDataBackup(ctx, scope, service, "op", strings.NewReader("x"))
		_, read := m.ReadDataBackup(ctx, scope, service, "bak_"+strings.Repeat("0", 32))
		_, put := m.RestoreData(ctx, scope, RestoreOrder{OperationID: "put", ServiceID: service, BackupID: "bak_" + strings.Repeat("0", 32)})
		return map[string]error{"list": list, "make": made, "receive": received, "read": read, "restore": put, "delete": m.DeleteDataBackup(ctx, scope, service, "bak_"+strings.Repeat("0", 32))}
	}
	refused := func(what, code string, errs map[string]error) {
		t.Helper()
		for name, err := range errs {
			if e := new(Error); !errors.As(err, &e) || e.Code != code {
				t.Errorf("%s, %s: %v, want %s", what, name, err, code)
			}
		}
	}
	refused("another account", "NOT_FOUND", each(Scope{Owner: "owner-b", Unit: unit.Unit}, id))
	refused("another unit", "NOT_FOUND", each(Scope{Owner: unit.Owner, Unit: "wu_other"}, id))
	refused("a conversation", "NOT_FOUND", each(Scope{Owner: unit.Owner, Session: "session"}, id))
	refused("no service", "NOT_FOUND", each(unit, "ws_nothing"))
	refused("nobody", "PERMISSION_DENIED", each(Scope{}, id))
	if calls := runner.calls(); len(calls) != 0 {
		t.Fatalf("%v", calls)
	}
	record, _ := m.current(id)
	website := Scope{Owner: "owner-a", Session: "conversation", Workspace: record.Workspace}
	site := startReady(t, m, website, startRequestIn("site", "site", "svc"))
	refused("a website", "INVALID_ARGUMENT", each(website, site.ServiceID))

	// One that is being deleted, and one whose account is.
	runner.mu.Lock()
	runner.stopFailure = true
	runner.mu.Unlock()
	if err := m.DeleteService(ctx, website, site.ServiceID); err == nil {
		t.Fatal("it was deleted")
	}
	doomed := unitScope(Scope{Owner: "owner-d", Session: "session", Workspace: record.Workspace}, "wu_d")
	run, err := m.Deploy(ctx, doomed, DeployOrder{OperationID: "first", Spec: goSpec("svc")})
	if err != nil {
		t.Fatal(err)
	}
	theirs := waitRun(t, m, doomed, run.ID, runOver)
	bare := Scope{Owner: doomed.Owner, Unit: doomed.Unit}
	if err = m.DeleteService(ctx, bare, theirs.ServiceID); err == nil {
		t.Fatal("it was deleted")
	}
	refused("one that is being deleted", "SERVICE_DELETE_PENDING", each(bare, theirs.ServiceID))
	if err = m.DeleteOwner(ctx, doomed.Owner); err == nil {
		t.Fatal("the account was deleted")
	}
	refused("one whose account is", "NOT_FOUND", each(bare, theirs.ServiceID))
	if _, err = m.ReadResult(ctx, bare, theirs.ServiceID, theirs.Result.Digest); asError(err).Code != "NOT_FOUND" {
		t.Error(err)
	}
	runner.mu.Lock()
	runner.stopFailure = false
	runner.mu.Unlock()

	gone, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := m.BackupData(gone, unit, id, "op"); !errors.Is(err, context.Canceled) {
		t.Error(err)
	}
	if _, err := m.ReceiveDataBackup(gone, unit, id, "op", strings.NewReader("")); !errors.Is(err, context.Canceled) {
		t.Error(err)
	}
	if _, err := m.RestoreData(gone, unit, RestoreOrder{OperationID: "put", ServiceID: id, BackupID: "bak_" + strings.Repeat("0", 32)}); !errors.Is(err, context.Canceled) {
		t.Error(err)
	}
	// Stopped it can be copied as well.
	if _, err := m.Execute(ctx, unit, Request{Action: "stop", OperationID: "stop", ServiceID: id}); err != nil {
		t.Fatal(err)
	}
	waitManager(t, m, unit, id, "stopped")
	if _, err := m.BackupData(ctx, unit, id, "stopped"); err != nil {
		t.Fatal(err)
	}
	// Not while it is started.
	gateway.mu.Lock()
	gateway.failProbe = true
	gateway.mu.Unlock()
	if _, err := m.SaveServiceConfig(ctx, unit, id, ServiceConfig{StartTimeoutSeconds: 60}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Execute(ctx, unit, Request{Action: "restart", OperationID: "again", ServiceID: id}); err != nil {
		t.Fatal(err)
	}
	waitCurrent(t, m, id, func(r Record) bool { return r.Generation == 2 && r.State == "starting" })
	// It comes to its turn once the start is over, or was ended.
	if _, err := m.Execute(ctx, unit, Request{Action: "stop", OperationID: "stop-again", ServiceID: id}); err != nil {
		t.Fatal(err)
	}
	waitManager(t, m, unit, id, "stopped")
	gateway.mu.Lock()
	gateway.failProbe = false
	gateway.mu.Unlock()
	// Nor on a runner that cannot.
	runner.set(func(r *capabilityRunner) { r.caps.Features = without(r.caps.Features, FeatureDataBackup) })
	if err := m.Preflight(ctx); err != nil {
		t.Fatal(err)
	}
	before := len(runner.calls())
	refused("an older runner", "FEATURE_UNAVAILABLE", each(unit, id))
	if len(runner.calls()) != before {
		t.Fatalf("%v", runner.calls()[before:])
	}
	// One that cannot be asked says so.
	runner.set(func(r *capabilityRunner) { r.caps.Features = append(r.caps.Features, FeatureDataBackup) })
	if err := m.Preflight(ctx); err != nil {
		t.Fatal(err)
	}
	runner.set2(func(r *dataRunner) { r.fails["list"] = Fail("RUNNER_UNAVAILABLE", "away") })
	_, err = m.BackupData(ctx, unit, id, "away")
	requireCode(t, err, "RUNNER_UNAVAILABLE")
	_, err = m.DataBackups(ctx, unit, id)
	requireCode(t, err, "RUNNER_UNAVAILABLE")
	_, err = m.RestoreData(ctx, unit, RestoreOrder{OperationID: "put", ServiceID: id, BackupID: "bak_" + strings.Repeat("0", 32)})
	requireCode(t, err, "RUNNER_UNAVAILABLE")
	if dataBusyWith(m, id) {
		t.Fatal("its backups are still taken")
	}
}

func startRequestIn(operation, name, project string) Request {
	q := startRequest(operation, name)
	q.ProjectRoot = project
	return q
}

// What was cut off says that it was.
func TestWhatIsSaidOfACopyThatWasCutOff(t *testing.T) {
	live := context.Background()
	stopped, cancel := context.WithCancel(live)
	cancel()
	late, cancelled := context.WithDeadline(live, time.Now().Add(-time.Second))
	defer cancelled()
	away := Fail("RUNNER_UNAVAILABLE", "away")
	for name, tc := range map[string]struct {
		ctx  context.Context
		err  error
		code string
	}{
		"nothing":        {live, nil, ""},
		"it was made":    {stopped, nil, ""},
		"the runner":     {live, away, "RUNNER_UNAVAILABLE"},
		"it was stopped": {stopped, away, "OPERATION_CANCELLED"},
		"it took long":   {late, away, CodeDataTimeout},
	} {
		err := dataError(tc.ctx, tc.err, "the backup")
		if (err == nil) != (tc.code == "") || err != nil && asError(err).Code != tc.code {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// One that says it can and cannot is not asked.
func TestDataNeedsARunnerThatBacksItUp(t *testing.T) {
	m, s, _, _ := buildingFixture(t, func(o *Options) {
		inner := o.Runner.(*buildingRunner)
		inner.caps.Features = append(inner.caps.Features, FeatureDataBackup)
	})
	unit := unitScope(s, "wu_app")
	run, err := m.Deploy(within(t), unit, DeployOrder{OperationID: "first", Spec: goSpec("svc")})
	if err != nil {
		t.Fatal(err)
	}
	first := waitRun(t, m, unit, run.ID, runOver)
	_, err = m.DataBackups(within(t), Scope{Owner: unit.Owner, Unit: unit.Unit}, first.ServiceID)
	requireCode(t, err, "FEATURE_UNAVAILABLE")
}

// Nor is what is being started or stopped: that comes first.
func TestABackupWaitsForNeitherAStartNorAStop(t *testing.T) {
	ctx := within(t)
	m, unit, runner, _, first := dataFixture(t)
	record, _ := m.current(first.ServiceID)
	other := Scope{Owner: unit.Owner, Unit: "wu_new", Workspace: record.Workspace}
	runner.with(func(r *buildingRunner) { r.hold = true })
	run, err := m.Deploy(ctx, other, DeployOrder{OperationID: "new", Spec: appSpecOf("new", "svc")})
	if err != nil {
		t.Fatal(err)
	}
	waitRun(t, m, other, run.ID, func(run BuildRun) bool { return run.State == RunBuilding })
	_, err = m.BackupData(ctx, Scope{Owner: other.Owner, Unit: other.Unit}, run.ServiceID, "early")
	requireCode(t, err, "SERVICE_NOT_READY")
	runner.with(func(r *buildingRunner) { r.hold = false })
	waitRun(t, m, other, run.ID, runOver)

	runner.mu.Lock()
	runner.stopFailure = true
	runner.mu.Unlock()
	if _, err = m.Execute(ctx, unit, Request{Action: "stop", OperationID: "stop", ServiceID: first.ServiceID}); err != nil {
		t.Fatal(err)
	}
	waitCurrent(t, m, first.ServiceID, func(r Record) bool {
		return r.State == "stopping" && r.LastError != nil && r.LastError.Code == "STOP_UNCONFIRMED"
	})
	_, err = m.BackupData(ctx, unit, first.ServiceID, "late")
	requireCode(t, err, "SERVICE_NOT_READY")
	if !asError(err).Retryable {
		t.Fatal(err)
	}
	if calls := runner.calls(); len(calls) != 0 {
		t.Fatalf("%v", calls)
	}
	runner.mu.Lock()
	runner.stopFailure = false
	runner.mu.Unlock()
	waitManager(t, m, unit, first.ServiceID, "stopped")
	if _, err = m.BackupData(ctx, unit, first.ServiceID, "late"); err != nil {
		t.Fatal(err)
	}
}
