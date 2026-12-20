package webservice

import (
	"context"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// stopAll gives the order, and does not wait for ever.
func stopAll(m *Manager) (NetworkStop, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return m.StopNetworkServices(ctx)
}

func networkIDs(services []NetworkService) []string {
	ids := []string{}
	for _, s := range services {
		ids = append(ids, s.ServiceID)
	}
	return ids
}

// Before the peers are put back, an administrator sees what has a place on the
// newer network, of whichever account, and stops all of it at once.
func TestEveryServiceOnTheNewerNetworkIsStopped(t *testing.T) {
	ctx := context.Background()
	m, s, runner, gateway := contractFixture(t)
	began := time.Now()
	named := startRequest("site", "site")
	named.DisplayName = "My site"
	site := startReady(t, m, s, named)
	other := s
	other.Owner, other.Session = "owner-0", "session-0"
	theirs := startReady(t, m, other, startRequest("theirs", "theirs"))
	unit := unitScope(s, "wu_api")
	standing := startReady(t, m, unit, startRequest("api", "api"))
	gone := startReady(t, m, s, startRequest("gone", "gone"))
	if _, err := m.Execute(ctx, s, Request{Action: "stop", OperationID: "stop", ServiceID: gone.ServiceID}); err != nil {
		t.Fatal(err)
	}
	waitManager(t, m, s, gone.ServiceID, "stopped")
	// One that has run since before the upgrade is where it was.
	older := startReady(t, m, s, startRequest("older", "older"))
	editRecord(t, m, older.ServiceID, func(r *Record) { r.Runtime.Network = NetworkLegacy })

	listed := m.NetworkServices()
	if want := []string{theirs.ServiceID, site.ServiceID, standing.ServiceID}; !reflect.DeepEqual(networkIDs(listed), want) && !reflect.DeepEqual(networkIDs(listed), []string{theirs.ServiceID, standing.ServiceID, site.ServiceID}) {
		t.Fatalf("listed: %+v", listed)
	}
	byID := map[string]NetworkService{}
	for _, l := range listed {
		byID[l.ServiceID] = l
		if l.State != "ready" || l.StartedAt.Before(began.Add(-time.Second)) || l.StartedAt.After(time.Now().Add(time.Second)) {
			t.Errorf("%+v", l)
		}
	}
	if l := byID[site.ServiceID]; l.Name != "My site" || l.Owner != s.Owner || l.Unit != "" {
		t.Errorf("%+v", l)
	}
	if l := byID[standing.ServiceID]; l.Name != "api" || l.Unit != "wu_api" {
		t.Errorf("%+v", l)
	}
	if l := byID[theirs.ServiceID]; l.Owner != "owner-0" {
		t.Errorf("%+v", l)
	}

	told := make(chan string, 64)
	defer m.Subscribe(func(r Record) {
		if r.State == "stopping" {
			told <- r.ServiceID
		}
	})()
	result, err := stopAll(m)
	if err != nil || result.Stopped != 3 || len(result.Failed) != 0 || result.Failed == nil {
		t.Fatalf("%+v %v", result, err)
	}
	if left := m.NetworkServices(); left == nil || len(left) != 0 {
		t.Fatalf("left: %+v", left)
	}
	for _, id := range []string{site.ServiceID, theirs.ServiceID, standing.ServiceID} {
		r, _ := m.current(id)
		if r.State != "stopped" || r.Generation != 1 || r.LastError != nil || r.TerminalTarget != "" {
			t.Errorf("%+v", r)
		}
		var op operation
		waitTold(t, "that the order is over", func() bool {
			m.mu.Lock()
			defer m.mu.Unlock()
			op = m.disk.Operations[r.ControlID]
			return op.Status != "accepted"
		})
		if op.Action != "stop" || op.Status != "completed" || op.ServiceID != id || !strings.HasPrefix(operationID(r.ControlID), "network_") {
			t.Errorf("%q: %+v", r.ControlID, op)
		}
	}
	runner.mu.Lock()
	if len(runner.instances) != 1 || runner.instances[older.ServiceID].ServiceID == "" {
		t.Errorf("left running: %+v", runner.instances)
	}
	runner.mu.Unlock()
	gateway.mu.Lock()
	if len(gateway.routes) != 1 {
		t.Errorf("left routed: %+v", gateway.routes)
	}
	gateway.mu.Unlock()
	seen := map[string]bool{}
	for len(told) > 0 {
		seen[<-told] = true
	}
	if len(seen) != 3 {
		t.Errorf("told of %v", seen)
	}
	// None comes back by itself, and each owner may start theirs again.
	time.Sleep(80 * time.Millisecond)
	if left := m.NetworkServices(); len(left) != 0 {
		t.Fatalf("came back: %+v", left)
	}
	if _, err = m.Execute(ctx, s, Request{Action: "restart", OperationID: "again", ServiceID: site.ServiceID}); err != nil {
		t.Fatal(err)
	}
	if r := waitGeneration(t, m, site.ServiceID, 2); r.LeaseID != site.LeaseID {
		t.Fatalf("%+v", r)
	}
	if listed = m.NetworkServices(); len(listed) != 1 || listed[0].ServiceID != site.ServiceID {
		t.Fatalf("%+v", listed)
	}
	// With nothing there it is no more than that.
	if _, err = stopAll(m); err != nil {
		t.Fatal(err)
	}
	if result, err = stopAll(m); err != nil || result.Stopped != 0 || result.Failed == nil || len(result.Failed) != 0 {
		t.Fatalf("%+v %v", result, err)
	}
}

// What is on its way to the network is stopped as well: a start, a restart, the
// next version of what runs, and what would be gone back to.
func TestWhatIsOnItsWayToTheNetworkIsStopped(t *testing.T) {
	ctx := context.Background()
	still := func(t *testing.T, m *Manager, id string, generation int) {
		t.Helper()
		time.Sleep(80 * time.Millisecond)
		if r, _ := m.current(id); r.State != "stopped" || r.Generation != generation {
			t.Fatalf("%+v", r)
		}
		if left := m.NetworkServices(); len(left) != 0 {
			t.Fatalf("%+v", left)
		}
	}
	t.Run("a start", func(t *testing.T) {
		m, s, _, gateway := contractFixture(t)
		gateway.mu.Lock()
		gateway.failProbe = true
		gateway.mu.Unlock()
		q := startRequest("slow", "slow")
		q.StartTimeoutSeconds = 60
		b, err := m.Execute(ctx, s, q)
		if err != nil {
			t.Fatal(err)
		}
		id := decodeRecord(t, b).ServiceID
		waitCurrent(t, m, id, func(r Record) bool { return r.State == "starting" })
		if listed := m.NetworkServices(); len(listed) != 1 || listed[0].State != "starting" {
			t.Fatalf("%+v", listed)
		}
		if result, err := stopAll(m); err != nil || result.Stopped != 1 || len(result.Failed) != 0 {
			t.Fatalf("%+v %v", result, err)
		}
		still(t, m, id, 1)
	})
	t.Run("a start that the runner is at", func(t *testing.T) {
		m, s, _, runner, _ := peerFixture(t)
		runner.mu.Lock()
		runner.starts = make(chan struct{})
		runner.mu.Unlock()
		b, err := m.Execute(ctx, s, startRequest("slow", "slow"))
		if err != nil {
			t.Fatal(err)
		}
		id := decodeRecord(t, b).ServiceID
		waitTold(t, "that it is being started", func() bool {
			runner.mu.Lock()
			defer runner.mu.Unlock()
			return slices.Contains(runner.calls, "start 1")
		})
		if result, err := stopAll(m); err != nil || result.Stopped != 1 || len(result.Failed) != 0 {
			t.Fatalf("%+v %v", result, err)
		}
		still(t, m, id, 1)
	})
	t.Run("a restart that stops what runs", func(t *testing.T) {
		m, s, runner, _ := contractFixture(t)
		r := startReady(t, m, s, startRequest("site", "site"))
		runner.mu.Lock()
		runner.stopFailure = true
		runner.mu.Unlock()
		if _, err := m.Execute(ctx, s, Request{Action: "restart", OperationID: "again", ServiceID: r.ServiceID}); err != nil {
			t.Fatal(err)
		}
		waitCurrent(t, m, r.ServiceID, func(r Record) bool { return r.State == "stopping" })
		go func() {
			time.Sleep(50 * time.Millisecond)
			runner.mu.Lock()
			runner.stopFailure = false
			runner.mu.Unlock()
		}()
		if result, err := stopAll(m); err != nil || result.Stopped != 1 || len(result.Failed) != 0 {
			t.Fatalf("%+v %v", result, err)
		}
		still(t, m, r.ServiceID, 1)
	})
	t.Run("a restart that has not had its turn", func(t *testing.T) {
		m, s, _, _ := contractFixture(t)
		r := startReady(t, m, s, startRequest("site", "site"))
		m.mu.Lock()
		turn := m.serviceLockLocked(r.ServiceID)
		m.mu.Unlock()
		turn.Lock()
		if _, err := m.Execute(ctx, s, Request{Action: "restart", OperationID: "again", ServiceID: r.ServiceID}); err != nil {
			turn.Unlock()
			t.Fatal(err)
		}
		go func() {
			time.Sleep(50 * time.Millisecond)
			turn.Unlock()
		}()
		if result, err := stopAll(m); err != nil || result.Stopped != 1 || len(result.Failed) != 0 {
			t.Fatalf("%+v %v", result, err)
		}
		still(t, m, r.ServiceID, 1)
	})
	t.Run("the next version of what runs", func(t *testing.T) {
		m, s, runner, _ := buildingFixture(t)
		service, _ := deployed(t, m, s, "svc")
		writeProject(t, s, "svc", "v2")
		runner.with(func(r *buildingRunner) { r.hold = true })
		run, err := m.Deploy(ctx, s, DeployOrder{OperationID: "v2", ServiceID: service.ServiceID, Spec: goSpec("svc")})
		if err != nil {
			t.Fatal(err)
		}
		waitRun(t, m, s, run.ID, func(run BuildRun) bool { return run.State == RunBuilding })
		if result, err := stopAll(m); err != nil || result.Stopped != 1 || len(result.Failed) != 0 {
			t.Fatalf("%+v %v", result, err)
		}
		runner.with(func(r *buildingRunner) { r.hold = false })
		if done := waitRun(t, m, s, run.ID, runOver); done.State != RunCancelled {
			t.Fatalf("%+v", done)
		}
		still(t, m, service.ServiceID, 1)
	})
	t.Run("a first version that is being built", func(t *testing.T) {
		m, s, runner, _ := buildingFixture(t)
		runner.with(func(r *buildingRunner) { r.hold = true })
		run, err := m.Deploy(ctx, s, DeployOrder{OperationID: "v1", Spec: goSpec("svc")})
		if err != nil {
			t.Fatal(err)
		}
		waitRun(t, m, s, run.ID, func(run BuildRun) bool { return run.State == RunBuilding })
		if listed := m.NetworkServices(); len(listed) != 1 || listed[0].State != "preparing" || time.Since(listed[0].StartedAt) > time.Minute {
			t.Fatalf("%+v", listed)
		}
		if result, err := stopAll(m); err != nil || result.Stopped != 1 || len(result.Failed) != 0 {
			t.Fatalf("%+v %v", result, err)
		}
		runner.with(func(r *buildingRunner) { r.hold = false })
		waitRun(t, m, s, run.ID, runOver)
		still(t, m, run.ServiceID, 1)
	})
	t.Run("a version that does not start", func(t *testing.T) {
		// Stopping it is not a reason to bring back the one before it.
		m, s, _, gateway := buildingFixture(t)
		service, _ := deployed(t, m, s, "svc")
		writeProject(t, s, "svc", "v2")
		spec := goSpec("svc")
		spec.StartArgv = append(spec.StartArgv, "--broken")
		spec.StartTimeoutSeconds = 60
		gateway.sick("--broken", true)
		run, err := m.Deploy(ctx, s, DeployOrder{OperationID: "v2", ServiceID: service.ServiceID, Spec: spec})
		if err != nil {
			t.Fatal(err)
		}
		waitCurrent(t, m, service.ServiceID, func(r Record) bool { return r.Generation == 2 && r.State == "starting" })
		if result, err := stopAll(m); err != nil || result.Stopped != 1 || len(result.Failed) != 0 {
			t.Fatalf("%+v %v", result, err)
		}
		if done := waitRun(t, m, s, run.ID, runOver); done.State != RunCancelled || done.Rollback != nil {
			t.Fatalf("%+v", done)
		}
		still(t, m, service.ServiceID, 2)
	})
	t.Run("a service that is being deleted", func(t *testing.T) {
		m, s, runner, _ := contractFixture(t)
		r := startReady(t, m, s, startRequest("site", "site"))
		runner.mu.Lock()
		runner.stopFailure = true
		runner.mu.Unlock()
		if err := m.DeleteService(ctx, s, r.ServiceID); err == nil {
			t.Fatal("it was deleted although it could not be stopped")
		}
		if listed := m.NetworkServices(); len(listed) != 1 || listed[0].State != "stopping" {
			t.Fatalf("%+v", listed)
		}
		before, _ := m.current(r.ServiceID)
		short, cancel := context.WithTimeout(ctx, 60*time.Millisecond)
		defer cancel()
		result, err := m.StopNetworkServices(short)
		if err != nil || result.Stopped != 0 || len(result.Failed) != 1 || result.Failed[0].Code != "STOP_UNCONFIRMED" {
			t.Fatalf("%+v %v", result, err)
		}
		if after, _ := m.current(r.ServiceID); after.ControlID != before.ControlID || after.Phase != before.Phase {
			t.Fatalf("its deletion was replaced: %+v", after)
		}
		runner.mu.Lock()
		runner.stopFailure = false
		runner.mu.Unlock()
		if result, err = stopAll(m); err != nil || result.Stopped != 1 && len(m.NetworkServices()) != 0 {
			t.Fatalf("%+v %v", result, err)
		}
		waitTold(t, "that it is deleted", func() bool { _, there := m.current(r.ServiceID); return !there })
	})
}

// What is not confirmed stopped is said, and the rest is stopped all the same.
func TestWhatIsNotConfirmedStoppedIsNamed(t *testing.T) {
	ctx := context.Background()
	m, s, _, runner, _ := peerFixture(t)
	stuck := startReady(t, m, s, startRequest("stuck", "stuck"))
	fine := startReady(t, m, s, startRequest("fine", "fine"))
	runner.keeps(stuck.ServiceID, true)
	short, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
	defer cancel()
	result, err := m.StopNetworkServices(short)
	if err != nil || result.Stopped != 1 || len(result.Failed) != 1 {
		t.Fatalf("%+v %v", result, err)
	}
	if f := result.Failed[0]; f.ServiceID != stuck.ServiceID || f.Name != "stuck" || f.Owner != s.Owner || f.Code != "STOP_UNCONFIRMED" || f.Message == "" {
		t.Fatalf("%+v", f)
	}
	if r, _ := m.current(fine.ServiceID); r.State != "stopped" {
		t.Fatalf("%+v", r)
	}
	if listed := m.NetworkServices(); len(listed) != 1 || listed[0].ServiceID != stuck.ServiceID || listed[0].State != "stopping" {
		t.Fatalf("%+v", listed)
	}
	// It is still being stopped, and that is what there is to do again.
	runner.keeps(stuck.ServiceID, false)
	if result, err = stopAll(m); err != nil || len(result.Failed) != 0 {
		t.Fatalf("%+v %v", result, err)
	}
	if r, _ := m.current(stuck.ServiceID); r.State != "stopped" {
		t.Fatalf("%+v", r)
	}
	gone, cancelled := context.WithCancel(ctx)
	cancelled()
	if _, err = m.StopNetworkServices(gone); err == nil {
		t.Fatal("a request that was given up stopped services")
	}
}

// What its owner starts again while the rest is still being stopped was stopped.
func TestWhatIsStartedAgainWasStopped(t *testing.T) {
	ctx := context.Background()
	m, s, _, runner, _ := peerFixture(t)
	stuck := startReady(t, m, s, startRequest("stuck", "stuck"))
	again := startReady(t, m, s, startRequest("again", "again"))
	runner.keeps(stuck.ServiceID, true)
	// Its owner does so the moment it is stopped.
	restarted := make(chan error, 1)
	defer m.Subscribe(func(r Record) {
		if r.ServiceID != again.ServiceID || r.State != "stopped" || r.Generation != 1 {
			return
		}
		_, err := m.Execute(ctx, s, Request{Action: "restart", OperationID: "restart", ServiceID: again.ServiceID})
		select {
		case restarted <- err:
		default: // the same order again
		}
	})()
	type answer struct {
		result NetworkStop
		err    error
	}
	answered := make(chan answer, 1)
	go func() {
		result, err := stopAll(m)
		answered <- answer{result, err}
	}()
	if err := <-restarted; err != nil {
		t.Fatal(err)
	}
	waitGeneration(t, m, again.ServiceID, 2)
	runner.keeps(stuck.ServiceID, false)
	got := <-answered
	if got.err != nil || got.result.Stopped != 2 || len(got.result.Failed) != 0 {
		t.Fatalf("%+v %v", got.result, got.err)
	}
	if r, _ := m.current(again.ServiceID); r.State != "ready" || r.Generation != 2 {
		t.Fatalf("%+v", r)
	}
}

// Once the peers were put back, they cannot stop what they do not know. It is
// left as it is, instead of being left neither running nor stopped.
func TestPeersThatWerePutBackAreNotAskedToStop(t *testing.T) {
	m, s, inner, runner, gateway := peerFixture(t)
	r := startReady(t, m, s, startRequest("site", "site"))
	before, _ := m.current(r.ServiceID)
	putBack(t, m, true, runner, gateway)
	if listed := m.NetworkServices(); len(listed) != 1 {
		t.Fatalf("%+v", listed)
	}
	result, err := stopAll(m)
	if err != nil || result.Stopped != 0 || len(result.Failed) != 1 || result.Failed[0].Code != "FEATURE_UNAVAILABLE" || result.Failed[0].ServiceID != r.ServiceID {
		t.Fatalf("%+v %v", result, err)
	}
	if after, _ := m.current(r.ServiceID); after.ControlID != before.ControlID || after.State == "stopping" {
		t.Fatalf("%+v", after)
	}
	inner.mu.Lock()
	_, alive := inner.instances[r.ServiceID]
	inner.mu.Unlock()
	if !alive {
		t.Fatal("it was stopped")
	}
	putBack(t, m, false, runner, gateway)
	waitManager(t, m, s, r.ServiceID, "ready")
	if result, err = stopAll(m); err != nil || result.Stopped != 1 {
		t.Fatalf("%+v %v", result, err)
	}
}

// When the present generation was started is known however it was.
func TestWhenAServiceOnTheNetworkWasStarted(t *testing.T) {
	ctx := context.Background()
	var later atomic.Int64
	m, s, runner, gateway := buildingFixture(t, func(o *Options) {
		o.Now = func() time.Time { return time.Now().Add(time.Duration(later.Load())) }
	})
	pass := func(d time.Duration) { later.Add(int64(d)) }
	started := func(id string) time.Time {
		t.Helper()
		for _, l := range m.NetworkServices() {
			if l.ServiceID == id {
				return l.StartedAt
			}
		}
		t.Fatal("not listed")
		return time.Time{}
	}
	service, _ := deployed(t, m, s, "svc")
	first := started(service.ServiceID)
	if first.IsZero() {
		t.Fatal("not known")
	}
	// A new name, more time and its health checks are no start.
	pass(time.Minute)
	if _, err := m.Execute(ctx, s, Request{Action: "rename", OperationID: "name", ServiceID: service.ServiceID, Spec: Spec{DisplayName: "Other"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Execute(ctx, s, Request{Action: "renew", OperationID: "renew", ServiceID: service.ServiceID, Spec: Spec{LeaseSeconds: 7200}}); err != nil {
		t.Fatal(err)
	}
	if at := started(service.ServiceID); !at.Equal(first) {
		t.Fatalf("%s, then %s", first, at)
	}
	// A version counts from when it was started, not from when it was ordered.
	writeProject(t, s, "svc", "v2")
	runner.with(func(r *buildingRunner) { r.hold = true })
	run, err := m.Deploy(ctx, s, DeployOrder{OperationID: "v2", ServiceID: service.ServiceID, Spec: goSpec("svc")})
	if err != nil {
		t.Fatal(err)
	}
	waitRun(t, m, s, run.ID, func(run BuildRun) bool { return run.State == RunBuilding })
	if at := started(service.ServiceID); !at.Equal(first) {
		t.Fatalf("while it is built: %s, then %s", first, at)
	}
	pass(10 * time.Minute)
	runner.with(func(r *buildingRunner) { r.hold = false })
	waitRun(t, m, s, run.ID, runOver)
	second := started(service.ServiceID)
	if second.Sub(first) < 11*time.Minute {
		t.Fatalf("%s, then %s", first, second)
	}
	// One that was gone back to counts from the version that did not start.
	pass(time.Minute)
	writeProject(t, s, "svc", "v3")
	bad := goSpec("svc")
	bad.StartArgv = append(bad.StartArgv, "--broken")
	gateway.sick("--broken", true)
	if run, err = m.Deploy(ctx, s, DeployOrder{OperationID: "v3", ServiceID: service.ServiceID, Spec: bad}); err != nil {
		t.Fatal(err)
	}
	waitTold(t, "that it is started", func() bool { r, _ := m.current(service.ServiceID); return r.Generation >= 3 })
	for range 200 {
		if done, _ := m.BuildRun(s, run.ID); runOver(done) {
			break
		}
		pass(10 * time.Second)
		time.Sleep(10 * time.Millisecond)
	}
	if done := waitRun(t, m, s, run.ID, runOver); done.Rollback == nil || done.Rollback.State != "restored" {
		t.Fatalf("%+v", done)
	}
	if at := started(service.ServiceID); at.Sub(second) < time.Minute {
		t.Fatalf("%s, then %s", second, at)
	}
	// And while it is being stopped, from when it was started.
	third := started(service.ServiceID)
	pass(time.Minute)
	m.mu.Lock()
	turn := m.serviceLockLocked(service.ServiceID)
	m.mu.Unlock()
	turn.Lock()
	_, err = m.Execute(ctx, s, Request{Action: "stop", OperationID: "stop", ServiceID: service.ServiceID})
	stopping := m.NetworkServices()
	turn.Unlock()
	if err != nil || len(stopping) != 1 || stopping[0].State != "stopping" || !stopping[0].StartedAt.Equal(third) {
		t.Fatalf("%s, then %+v %v", third, stopping, err)
	}
}
