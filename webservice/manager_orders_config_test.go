package webservice

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

// A service's own settings can come with the order that starts it: its first
// generation has them, and there is no second one for their sake.
func TestDeployCarriesTheServicesSettings(t *testing.T) {
	ctx := context.Background()
	first := ServiceConfig{CPUs: 1.5, MemoryMiB: 768, PidsLimit: 300, StartTimeoutSeconds: 120}
	has := func(t *testing.T, m *Manager, scope Scope, id string, want ServiceConfig) {
		t.Helper()
		state, err := m.ServiceConfig(scope, id)
		if err != nil || state.Config != want {
			t.Fatalf("its settings: %+v %v, want %+v", state.Config, err, want)
		}
	}
	t.Run("a new service", func(t *testing.T) {
		m, s, unit, runner, _ := sourceFixture(t)
		runner.with(func(r *buildingRunner) { r.hold = true })
		run, err := m.Deploy(ctx, unit, DeployOrder{OperationID: "one", Spec: appSpec("app"), Config: &first})
		if err != nil {
			t.Fatal(err)
		}
		// It shows what it is going to have while it is still being built.
		if r, _ := m.current(run.ServiceID); r.Runtime.MemoryMiB != 768 || r.Runtime.PidsLimit != 300 {
			t.Fatalf("while it is built: %+v", r.Runtime)
		}
		runner.with(func(r *buildingRunner) { r.hold = false })
		if done := waitRun(t, m, unit, run.ID, runOver); done.State != RunSucceeded || done.Generation != 1 {
			t.Fatalf("%+v %+v", done, done.Error)
		}
		record := waitCurrent(t, m, run.ServiceID, func(r Record) bool { return r.State == "ready" })
		if record.Generation != 1 || record.Runtime.CPUs != 1.5 || record.Runtime.MemoryMiB != 768 || record.Runtime.PidsLimit != 300 || len(runner.launchedFrom(run.ServiceID)) != 1 {
			t.Fatalf("the first generation: %+v", record.Runtime)
		}
		has(t, m, unit, run.ServiceID, first)
		// The same order again is the same order; with other settings it is not.
		if again, err := m.Deploy(ctx, unit, DeployOrder{OperationID: "one", Spec: appSpec("app"), Config: &first}); err != nil || again.ID != run.ID {
			t.Fatalf("a repeated order: %+v %v", again, err)
		}
		other := first
		other.MemoryMiB = 1024
		_, err = m.Deploy(ctx, unit, DeployOrder{OperationID: "one", Spec: appSpec("app"), Config: &other})
		requireCode(t, err, "IDEMPOTENCY_CONFLICT")
		_, err = m.Deploy(ctx, unit, DeployOrder{OperationID: "one", Spec: appSpec("app")})
		requireCode(t, err, "IDEMPOTENCY_CONFLICT")
		has(t, m, unit, run.ServiceID, first)

		// Without any, a later version keeps them; with none of its own, they go.
		writeApp(t, s, "v2")
		next, err := m.Deploy(ctx, unit, DeployOrder{OperationID: "two", ServiceID: run.ServiceID, Spec: appSpec("app")})
		if err != nil {
			t.Fatal(err)
		}
		waitRun(t, m, unit, next.ID, runOver)
		has(t, m, unit, run.ServiceID, first)
		if r := waitGeneration(t, m, run.ServiceID, 2); r.Runtime.MemoryMiB != 768 {
			t.Fatalf("the next version: %+v", r.Runtime)
		}
		writeApp(t, s, "v3")
		plain, err := m.Deploy(ctx, unit, DeployOrder{OperationID: "three", ServiceID: run.ServiceID, Spec: appSpec("app"), Config: &ServiceConfig{}})
		if err != nil {
			t.Fatal(err)
		}
		waitRun(t, m, unit, plain.ID, runOver)
		has(t, m, unit, run.ServiceID, ServiceConfig{})
		m.mu.Lock()
		left := len(m.disk.Configs)
		m.mu.Unlock()
		if left != 0 {
			t.Fatalf("settings that say nothing are kept: %d", left)
		}
		if r := waitGeneration(t, m, run.ServiceID, 3); r.Runtime.MemoryMiB == 768 || r.Runtime.CPUs == 1.5 {
			t.Fatalf("without settings: %+v", r.Runtime)
		}
	})
	t.Run("a new version of one that runs", func(t *testing.T) {
		m, s, unit, runner, _ := sourceFixture(t)
		one := deployApp(t, m, unit, "one", "", appSpec("app"))
		runner.with(func(r *buildingRunner) { r.hold = true })
		writeApp(t, s, "v2")
		run, err := m.Deploy(ctx, unit, DeployOrder{OperationID: "two", ServiceID: one.ServiceID, Spec: appSpec("app"), Config: &first})
		if err != nil {
			t.Fatal(err)
		}
		waitRun(t, m, unit, run.ID, func(run BuildRun) bool { return run.State == RunBuilding })
		if r, _ := m.current(one.ServiceID); r.Generation != 1 || r.State != "ready" || r.Runtime.MemoryMiB == 768 {
			t.Fatalf("what runs meanwhile: %+v", r)
		}
		runner.with(func(r *buildingRunner) { r.hold = false })
		waitRun(t, m, unit, run.ID, runOver)
		if r := waitGeneration(t, m, one.ServiceID, 2); r.Runtime.MemoryMiB != 768 || r.Runtime.PidsLimit != 300 {
			t.Fatalf("the new version: %+v", r.Runtime)
		}
		has(t, m, unit, one.ServiceID, first)
	})
	t.Run("a result that is put into use again", func(t *testing.T) {
		m, s, unit, _, _ := sourceFixture(t)
		one := deployApp(t, m, unit, "one", "", appSpec("app"))
		writeApp(t, s, "v2")
		deployApp(t, m, unit, "two", one.ServiceID, appSpec("app"))
		back, err := m.ActivateResult(ctx, Scope{Owner: unit.Owner, Unit: unit.Unit}, ActivateOrder{OperationID: "back", ServiceID: one.ServiceID, Artifact: *one.Result, Config: &first})
		if err != nil {
			t.Fatal(err)
		}
		if done := waitRun(t, m, unit, back.ID, runOver); done.State != RunSucceeded {
			t.Fatalf("%+v %+v", done, done.Error)
		}
		if r := waitGeneration(t, m, one.ServiceID, 3); r.Runtime.MemoryMiB != 768 || r.Artifact.Digest != one.Result.Digest {
			t.Fatalf("the result: %+v", r)
		}
		has(t, m, unit, one.ServiceID, first)
	})
	t.Run("one that was stopped", func(t *testing.T) {
		m, _, unit, runner, _ := sourceFixture(t)
		one := deployApp(t, m, unit, "one", "", appSpec("app"))
		if _, err := m.Execute(ctx, unit, Request{Action: "stop", OperationID: "stop", ServiceID: one.ServiceID}); err != nil {
			t.Fatal(err)
		}
		waitCurrent(t, m, one.ServiceID, func(r Record) bool { return r.State == "stopped" })
		for i, order := range []DeployOrder{{OperationID: "by-id", ServiceID: one.ServiceID, Spec: appSpec("app"), Config: &first}, {OperationID: "by-name", Spec: appSpec("app"), Config: &ServiceConfig{MemoryMiB: 512}}} {
			runner.with(func(r *buildingRunner) { r.hold = true; r.built = map[string]bool{} })
			run, err := m.Deploy(ctx, unit, order)
			if err != nil {
				t.Fatal(err)
			}
			if r, _ := m.current(one.ServiceID); r.Runtime.MemoryMiB != order.Config.MemoryMiB {
				t.Fatalf("%s, while it is built: %+v", order.OperationID, r.Runtime)
			}
			runner.with(func(r *buildingRunner) { r.hold = false })
			waitRun(t, m, unit, run.ID, runOver)
			r := waitGeneration(t, m, one.ServiceID, 2+i)
			if r.Runtime.MemoryMiB != order.Config.MemoryMiB {
				t.Fatalf("%s: %+v", order.OperationID, r.Runtime)
			}
			has(t, m, unit, one.ServiceID, *order.Config)
			if _, err := m.Execute(ctx, unit, Request{Action: "stop", OperationID: "stop-" + order.OperationID, ServiceID: one.ServiceID}); err != nil {
				t.Fatal(err)
			}
			waitCurrent(t, m, one.ServiceID, func(r Record) bool { return r.State == "stopped" })
		}
	})
	t.Run("a conversation's website", func(t *testing.T) {
		m, s, _, _ := buildingFixture(t)
		run, err := m.Deploy(ctx, s, DeployOrder{OperationID: "one", Spec: goSpec("svc"), Config: &ServiceConfig{MemoryMiB: 512}})
		if err != nil {
			t.Fatal(err)
		}
		waitRun(t, m, s, run.ID, runOver)
		if r := waitGeneration(t, m, run.ServiceID, 1); r.Runtime.MemoryMiB != 512 {
			t.Fatalf("%+v", r.Runtime)
		}
	})
	t.Run("what the administrator does not allow", func(t *testing.T) {
		m, _, unit, _, _ := sourceFixture(t)
		one := deployApp(t, m, unit, "one", "", appSpec("app"))
		for name, config := range map[string]ServiceConfig{"memory": {MemoryMiB: 1 << 20}, "cpus": {CPUs: 500}, "pids": {PidsLimit: 3}, "wait": {StartTimeoutSeconds: 1 << 20}} {
			_, err := m.Deploy(ctx, unit, DeployOrder{OperationID: "new-" + name, Spec: appSpec("other"), Config: &config})
			requireCode(t, err, "INVALID_SETTINGS")
			_, err = m.Deploy(ctx, unit, DeployOrder{OperationID: "next-" + name, ServiceID: one.ServiceID, Spec: appSpec("app"), Config: &config})
			requireCode(t, err, "INVALID_SETTINGS")
			_, err = m.ActivateResult(ctx, unit, ActivateOrder{OperationID: "back-" + name, ServiceID: one.ServiceID, Artifact: *one.Result, Config: &config})
			requireCode(t, err, "INVALID_SETTINGS")
		}
		has(t, m, unit, one.ServiceID, ServiceConfig{})
		// Nothing came of any of them.
		if rows, _, raw := listed(t, m, unit); len(rows) != 1 {
			t.Fatalf("services: %s", raw)
		}
		if r, _ := m.current(one.ServiceID); r.Generation != 1 || r.State != "ready" {
			t.Fatalf("the service: %+v", r)
		}
		// Nor where the order itself is refused.
		_, err := m.Deploy(ctx, unit, DeployOrder{OperationID: "bad", ServiceID: one.ServiceID, Spec: Spec{Name: "app", ProjectRoot: "app", Profile: "nothing-web", StartArgv: []string{"x"}}, Config: &first})
		if err == nil {
			t.Fatal("an unknown profile was accepted")
		}
		has(t, m, unit, one.ServiceID, ServiceConfig{})

	})
	t.Run("a process limit on a platform that has not negotiated the contract", func(t *testing.T) {
		m, s, _, _ := managerFixture(t)
		_, err := m.Deploy(ctx, s, DeployOrder{OperationID: "one", Spec: Spec{Name: "app", ProjectRoot: "site", Profile: "python-web", StartArgv: []string{"python3", "app.py"}}, Config: &ServiceConfig{PidsLimit: 300}})
		requireCode(t, err, "FEATURE_UNAVAILABLE")
	})
}

// Settings can be saved without anything being restarted. What runs goes on as
// it is, and its next start has them.
func TestSettingsAreSavedWithoutARestart(t *testing.T) {
	ctx := context.Background()
	m, s, unit, runner, _ := sourceFixture(t)
	one := deployApp(t, m, unit, "one", "", appSpec("app"))
	site := startReady(t, m, s, startRequest("site", "site"))
	for name, tc := range map[string]struct {
		scope Scope
		id    string
	}{"a standing service": {unit, one.ServiceID}, "one whose unit names no source": {Scope{Owner: unit.Owner, Unit: unit.Unit}, one.ServiceID}, "a website": {s, site.ServiceID}} {
		before, _ := m.current(tc.id)
		config := ServiceConfig{MemoryMiB: 700 + len(name)}
		state, err := m.SaveServiceConfig(ctx, tc.scope, tc.id, config)
		if err != nil || state.Config != config || !state.RestartRequired || state.Effective.MemoryMiB != config.MemoryMiB {
			t.Fatalf("%s: %+v %v", name, state, err)
		}
		time.Sleep(60 * time.Millisecond)
		if after, _ := m.current(tc.id); after.Generation != before.Generation || after.State != "ready" || after.ControlID != before.ControlID || after.Runtime != before.Runtime {
			t.Fatalf("%s: it was touched: %+v", name, after)
		}
		// Saved again it says the same, and saving nothing takes them back.
		if again, err := m.SaveServiceConfig(ctx, tc.scope, tc.id, config); err != nil || again != state {
			t.Fatalf("%s: saved again: %+v %v", name, again, err)
		}
	}
	if len(runner.launchedFrom(one.ServiceID)) != 1 {
		t.Fatal("the service was started again")
	}
	if _, err := m.Execute(ctx, unit, Request{Action: "restart", OperationID: "again", ServiceID: one.ServiceID}); err != nil {
		t.Fatal(err)
	}
	if r := waitGeneration(t, m, one.ServiceID, 2); r.Runtime.MemoryMiB < 700 {
		t.Fatalf("its next start: %+v", r.Runtime)
	}
	if state, err := m.SaveServiceConfig(ctx, unit, one.ServiceID, ServiceConfig{}); err != nil || state.Config != (ServiceConfig{}) {
		t.Fatalf("taken back: %+v %v", state, err)
	}
	_, err := m.SaveServiceConfig(ctx, unit, one.ServiceID, ServiceConfig{MemoryMiB: 1 << 20})
	requireCode(t, err, "INVALID_SETTINGS")
	_, err = m.SaveServiceConfig(ctx, unit, "ws_nothing", ServiceConfig{})
	requireCode(t, err, "NOT_FOUND")
	_, err = m.SaveServiceConfig(ctx, Scope{Owner: "owner-b", Session: "s", Workspace: s.Workspace}, one.ServiceID, ServiceConfig{})
	requireCode(t, err, "NOT_FOUND")
	_, err = m.SaveServiceConfig(ctx, unit, site.ServiceID, ServiceConfig{})
	requireCode(t, err, "NOT_FOUND")
	gone, stop := context.WithCancel(ctx)
	stop()
	if _, err = m.SaveServiceConfig(gone, unit, one.ServiceID, ServiceConfig{}); err == nil {
		t.Fatal("saved for a caller that went away")
	}
	// What is on disk is what was said.
	options := m.options
	if _, err = m.SaveServiceConfig(ctx, unit, one.ServiceID, ServiceConfig{CPUs: 0.5}); err != nil {
		t.Fatal(err)
	}
	if err = m.Close(); err != nil {
		t.Fatal(err)
	}
	next, err := NewManager(options)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = next.Close() })
	if state, err := next.ServiceConfig(unit, one.ServiceID); err != nil || state.Config != (ServiceConfig{CPUs: 0.5}) {
		t.Fatalf("after a restart of the host: %+v %v", state, err)
	}
}

// A standing service keeps its address however it is started again, also when
// its lease has run out meanwhile. A conversation's website gets another one
// with another lease, as ever.
func TestAStandingServiceKeepsItsLeaseID(t *testing.T) {
	ctx := context.Background()
	var later atomic.Int64
	m, s, unit, _, _ := sourceFixture(t, func(o *Options) { o.Now = func() time.Time { return time.Now().Add(time.Duration(later.Load())) } })
	policy := DefaultPolicy()
	policy.MaxServiceLeaseSeconds = 3600
	if _, err := m.UpdateSettings(ctx, policy); err != nil {
		t.Fatal(err)
	}
	one := deployApp(t, m, unit, "one", "", appSpec("app"))
	record := waitCurrent(t, m, one.ServiceID, func(r Record) bool { return r.State == "ready" })
	site := startReady(t, m, s, startRequest("site", "site"))
	lease := record.LeaseID
	if lease == "" || site.LeaseID == "" {
		t.Fatalf("leases: %q %q", lease, site.LeaseID)
	}
	// Stopped and started by name.
	if _, err := m.Execute(ctx, unit, Request{Action: "stop", OperationID: "stop", ServiceID: one.ServiceID}); err != nil {
		t.Fatal(err)
	}
	waitCurrent(t, m, one.ServiceID, func(r Record) bool { return r.State == "stopped" })
	again := deployApp(t, m, unit, "two", "", appSpec("app"))
	if r := waitGeneration(t, m, again.ServiceID, 2); again.ServiceID != one.ServiceID || r.LeaseID != lease {
		t.Fatalf("started again: %+v", r)
	}
	// Run out, and started anew.
	later.Store(int64(2 * time.Hour))
	waitCurrent(t, m, one.ServiceID, func(r Record) bool { return r.State == "expired" })
	anew := deployApp(t, m, unit, "three", "", appSpec("app"))
	r := waitGeneration(t, m, anew.ServiceID, 3)
	if anew.ServiceID != one.ServiceID || r.LeaseID != lease || !r.LeaseExpiresAt.After(m.now().Add(30*time.Minute)) {
		t.Fatalf("started anew: %+v", r)
	}
	// Not a website: another lease is another address.
	waitCurrent(t, m, site.ServiceID, func(r Record) bool { return r.State == "expired" })
	if _, err := m.Execute(ctx, s, startRequest("site-again", "site")); err != nil {
		t.Fatal(err)
	}
	if r := waitGeneration(t, m, site.ServiceID, 2); r.LeaseID == site.LeaseID || r.LeaseID == "" {
		t.Fatalf("a website's next lease: %q", r.LeaseID)
	}
}

// The digest of a project's source is a build's: what a run says of what it was
// given, and what a generation that runs its result says it was made from.
func TestBuildSourceDigestIsABuilds(t *testing.T) {
	ctx := context.Background()
	m, s, _, _ := buildingFixture(t)
	service, run := deployed(t, m, s, "svc")
	receipt, err := BuildSourceDigest(ctx, s.Workspace, "svc")
	if err != nil || receipt.Digest != run.Source.Digest || receipt.Digest != service.SourceDigest || receipt.Files != run.Source.Files || receipt.Bytes != run.Source.Bytes {
		t.Fatalf("%+v %v, the run was given %+v, the service runs %s", receipt, err, run.Source, service.SourceDigest)
	}
	again, _ := json.Marshal(receipt)
	// An execute bit alone is another source to a build.
	if err := os.Chmod(filepath.Join(s.Workspace, "svc", "main.go"), 0755); err != nil {
		t.Fatal(err)
	}
	if bit, err := BuildSourceDigest(ctx, s.Workspace, "svc"); err != nil || bit.Digest == receipt.Digest {
		t.Fatalf("with an execute bit: %+v %v", bit, err)
	}
	if err := os.Chmod(filepath.Join(s.Workspace, "svc", "main.go"), 0644); err != nil {
		t.Fatal(err)
	}
	if back, err := BuildSourceDigest(ctx, s.Workspace, "svc"); err != nil || back.Digest != receipt.Digest {
		t.Fatalf("%s: %+v %v", again, back, err)
	}
	writeProject(t, s, "svc", "v2")
	if other, err := BuildSourceDigest(ctx, s.Workspace, "svc"); err != nil || other.Digest == receipt.Digest {
		t.Fatalf("other source: %+v %v", other, err)
	}
	for _, bad := range []string{"../svc", "/svc", "nothing"} {
		if _, err := BuildSourceDigest(ctx, s.Workspace, bad); err == nil {
			t.Errorf("%s has a digest", bad)
		}
	}
	gone, stop := context.WithCancel(ctx)
	stop()
	if _, err := BuildSourceDigest(gone, s.Workspace, "svc"); err == nil {
		t.Error("read for a caller that went away")
	}
}
