package webservice

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func waitGeneration(t *testing.T, m *Manager, id string, generation int) Record {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	var r Record
	for time.Now().Before(deadline) {
		if r, _ = m.current(id); r.Generation == generation && r.State == "ready" {
			return r
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("generation %d never became ready: %+v", generation, r)
	return r
}

// Changing one service's memory restarts that service and no other, on any
// platform: CPU and memory are fields every runner already understands.
func TestServiceConfigRestartsOnlyThatService(t *testing.T) {
	m, s, runner, _ := managerFixture(t)
	ctx := context.Background()
	first := startReady(t, m, s, startRequest("one", "one"))
	second := startReady(t, m, s, startRequest("two", "two"))
	before, err := m.ServiceConfig(s, first.ServiceID)
	if err != nil {
		t.Fatal(err)
	}
	if before.Config != (ServiceConfig{}) || before.Effective != (ServiceConfig{CPUs: 1, MemoryMiB: 512, PidsLimit: 128, StartTimeoutSeconds: 1}) || before.Limits != DefaultPolicy().Limits() || before.RestartRequired {
		t.Fatalf("a service without settings of its own does not show the defaults: %+v", before)
	}
	update, err := m.SetServiceConfig(ctx, s, first.ServiceID, ServiceConfig{CPUs: 1.5, MemoryMiB: 1024})
	if err != nil {
		t.Fatal(err)
	}
	if !update.Restarted || update.OperationID == "" || update.Error != nil || update.Config != (ServiceConfig{CPUs: 1.5, MemoryMiB: 1024}) {
		t.Fatalf("the change did not restart its service: %+v", update)
	}
	current := waitGeneration(t, m, first.ServiceID, first.Generation+1)
	if current.Runtime != (RuntimeConfig{InternalPort: 8080, CPUs: 1.5, MemoryMiB: 1024}) || current.LeaseID != first.LeaseID || !current.LeaseExpiresAt.Equal(first.LeaseExpiresAt) {
		t.Fatalf("the restart missed the settings or changed the lease: %+v", current)
	}
	if other, _ := m.current(second.ServiceID); other.Generation != second.Generation || other.Runtime != DefaultPolicy().Runtime() || other.State != "ready" {
		t.Fatalf("another service was touched: %+v", other)
	}
	runner.mu.Lock()
	starts, deleted := runner.starts, runner.deleted
	runner.mu.Unlock()
	if starts != 3 || deleted != 0 {
		t.Fatalf("starts=%d deleted=%d", starts, deleted)
	}
	// Saving the same settings again changes nothing and restarts nothing.
	update, err = m.SetServiceConfig(ctx, s, first.ServiceID, ServiceConfig{CPUs: 1.5, MemoryMiB: 1024})
	if err != nil || update.Restarted || update.RestartRequired {
		t.Fatalf("an unchanged save restarted the service: %+v %v", update, err)
	}
	// The start wait is used by the next start; it is no reason to restart.
	update, err = m.SetServiceConfig(ctx, s, first.ServiceID, ServiceConfig{CPUs: 1.5, MemoryMiB: 1024, StartTimeoutSeconds: 120})
	if err != nil || update.Restarted || update.Effective.StartTimeoutSeconds != 120 {
		t.Fatalf("a start wait restarted the service or was not kept: %+v %v", update, err)
	}
	if m.startWait(current) != 120*time.Second {
		t.Fatalf("start wait = %s", m.startWait(current))
	}
	// A global default changes; the service that set its own memory keeps it.
	policy := DefaultPolicy()
	policy.MemoryMiB = 768
	saved, err := m.UpdateSettings(ctx, policy)
	if err != nil {
		t.Fatal(err)
	}
	if len(saved.Restarted) != 1 || saved.Restarted[0].ServiceID != second.ServiceID {
		t.Fatalf("a new default restarted the wrong services: %+v", saved.Restarted)
	}
	waitSettingsRestart(t, m, second.ServiceID, "completed")
	if kept, _ := m.current(first.ServiceID); kept.Generation != current.Generation || kept.Runtime.MemoryMiB != 1024 {
		t.Fatalf("a service with its own memory followed the default: %+v", kept)
	}
	// Still a website an older host can manage, with its settings kept aside.
	if err = m.Close(); err != nil {
		t.Fatal(err)
	}
	written, _ := os.ReadFile(filepath.Join(m.Root(), hostRegistryFile))
	if again := r79Rewrite(t, m.Root(), nil); !bytes.Equal(written, again) {
		t.Fatal("per-service settings changed the registry's format")
	}
	reopened, err := NewManager(m.options)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	state, err := reopened.ServiceConfig(s, first.ServiceID)
	if err != nil || state.Config != (ServiceConfig{CPUs: 1.5, MemoryMiB: 1024, StartTimeoutSeconds: 120}) {
		t.Fatalf("settings did not survive a restart of the host: %+v %v", state, err)
	}
}

func TestServiceConfigStaysWithinTheCeilings(t *testing.T) {
	m, s, _, _ := contractFixture(t)
	ctx := context.Background()
	java := startReady(t, m, s, javaRequest("java", "java"))
	python := startReady(t, m, s, startRequest("python", "python"))
	// Processes default to the profile's number; 128 is how every runner reads
	// a record that names none, so it is not written.
	if java.Runtime.PidsLimit != 384 || python.Runtime.PidsLimit != 0 {
		t.Fatalf("default process limits: java=%d python=%d", java.Runtime.PidsLimit, python.Runtime.PidsLimit)
	}
	state, _ := m.ServiceConfig(s, java.ServiceID)
	if state.Defaults.PidsLimit != 384 || state.Effective.PidsLimit != 384 || state.Running.PidsLimit != 384 {
		t.Fatalf("java defaults: %+v", state)
	}
	for name, config := range map[string]ServiceConfig{
		"cpu above the ceiling":        {CPUs: 2.5},
		"cpu too small":                {CPUs: 0.05},
		"memory above the ceiling":     {MemoryMiB: 4096},
		"memory too small":             {MemoryMiB: 32},
		"processes above the ceiling":  {PidsLimit: 513},
		"processes too few":            {PidsLimit: 8},
		"start wait above the ceiling": {StartTimeoutSeconds: 301},
		"negative start wait":          {StartTimeoutSeconds: -1},
	} {
		_, err := m.SetServiceConfig(ctx, s, java.ServiceID, config)
		if err == nil {
			t.Errorf("%s was accepted", name)
			continue
		}
		requireCode(t, err, "INVALID_SETTINGS")
		if e := asError(err); e.Details["field"] == nil || e.Details["limit"] == nil {
			t.Errorf("%s: the refusal does not say which setting and what the limit is: %+v", name, e)
		}
	}
	if state, _ = m.ServiceConfig(s, java.ServiceID); state.Config != (ServiceConfig{}) {
		t.Fatalf("a refused change was saved: %+v", state)
	}
	// A profile with a default of its own gets its limit written out, also
	// when the service asks for 128: a runner would otherwise fill in the
	// profile's 384 for a record that names none.
	update, err := m.SetServiceConfig(ctx, s, java.ServiceID, ServiceConfig{PidsLimit: 128})
	if err != nil || !update.Restarted {
		t.Fatalf("lowering the process limit: %+v %v", update, err)
	}
	if current := waitGeneration(t, m, java.ServiceID, java.Generation+1); current.Runtime.PidsLimit != 128 {
		t.Fatalf("a java service asked for 128 processes and got %+v", current.Runtime)
	}
	if state, _ = m.ServiceConfig(s, java.ServiceID); state.Effective.PidsLimit != 128 || state.Running.PidsLimit != 128 || state.Defaults.PidsLimit != 384 || state.RestartRequired {
		t.Fatalf("java at 128 processes: %+v", state)
	}
	// For a profile without one, 128 is what every runner gives a record that
	// names no limit, and it is not written.
	update, err = m.SetServiceConfig(ctx, s, python.ServiceID, ServiceConfig{PidsLimit: 128})
	if err != nil || update.Restarted || update.RestartRequired {
		t.Fatalf("asking for the limit a website already has restarted it: %+v %v", update, err)
	}
	update, err = m.SetServiceConfig(ctx, s, python.ServiceID, ServiceConfig{PidsLimit: 256, MemoryMiB: 2048})
	if err != nil || !update.Restarted {
		t.Fatalf("raising the process limit: %+v %v", update, err)
	}
	raised := waitGeneration(t, m, python.ServiceID, python.Generation+1)
	if raised.Runtime.PidsLimit != 256 || raised.Runtime.MemoryMiB != 2048 {
		t.Fatalf("settings were not applied: %+v", raised.Runtime)
	}
	// The administrator lowers a ceiling below what the service set. Nothing is
	// restarted; the next start gets the ceiling.
	policy := DefaultPolicy()
	policy.MaxMemoryMiB = 1024
	if saved, err := m.UpdateSettings(ctx, policy); err != nil || len(saved.Restarted) != 0 {
		t.Fatalf("lowering a ceiling: %+v %v", saved, err)
	}
	state, _ = m.ServiceConfig(s, python.ServiceID)
	if state.Config.MemoryMiB != 2048 || state.Effective.MemoryMiB != 1024 || state.Running.MemoryMiB != 2048 || !state.RestartRequired {
		t.Fatalf("a lowered ceiling is not shown: %+v", state)
	}
	if _, err = m.Execute(ctx, s, Request{Action: "restart", OperationID: "again", ServiceID: python.ServiceID}); err != nil {
		t.Fatal(err)
	}
	if lowered := waitGeneration(t, m, python.ServiceID, raised.Generation+1); lowered.Runtime.MemoryMiB != 1024 {
		t.Fatalf("the next start ignored the ceiling: %+v", lowered.Runtime)
	}
}

func TestServiceConfigIsScopedAndGoesWithItsService(t *testing.T) {
	m, s, runner, _ := managerFixture(t)
	ctx := context.Background()
	site := startReady(t, m, s, startRequest("start", "site"))
	// A process limit is a contract field; this platform's peers would reject it.
	_, err := m.SetServiceConfig(ctx, s, site.ServiceID, ServiceConfig{PidsLimit: 256})
	requireCode(t, err, "FEATURE_UNAVAILABLE")
	other := s
	other.Owner = "someone-else"
	_, err = m.SetServiceConfig(ctx, other, site.ServiceID, ServiceConfig{MemoryMiB: 1024})
	requireCode(t, err, "NOT_FOUND")
	_, err = m.ServiceConfig(other, site.ServiceID)
	requireCode(t, err, "NOT_FOUND")
	_, err = m.SetServiceConfig(ctx, s, "ws_missing", ServiceConfig{MemoryMiB: 1024})
	requireCode(t, err, "NOT_FOUND")
	// A stopped service keeps its settings for the next start.
	if _, err = m.Execute(ctx, s, Request{Action: "stop", OperationID: "stop", ServiceID: site.ServiceID}); err != nil {
		t.Fatal(err)
	}
	waitManager(t, m, s, site.ServiceID, "stopped")
	update, err := m.SetServiceConfig(ctx, s, site.ServiceID, ServiceConfig{MemoryMiB: 1024})
	if err != nil || update.Restarted {
		t.Fatalf("a stopped service was started by a settings change: %+v %v", update, err)
	}
	b, err := m.Execute(ctx, s, startRequest("relaunch", "site"))
	if err != nil {
		t.Fatal(err)
	}
	if again := waitGeneration(t, m, decodeRecord(t, b).ServiceID, site.Generation+1); again.Runtime.MemoryMiB != 1024 {
		t.Fatalf("the next start did not use the saved settings: %+v", again.Runtime)
	}
	// The source is gone: the settings are saved, the running generation stays.
	if err = os.RemoveAll(filepath.Join(s.Workspace, "app")); err != nil {
		t.Fatal(err)
	}
	update, err = m.SetServiceConfig(ctx, s, site.ServiceID, ServiceConfig{MemoryMiB: 768})
	if err != nil || update.Restarted || update.Error == nil || update.Error.Code != "WORKSPACE_UNAVAILABLE" || !update.RestartRequired {
		t.Fatalf("a restart without source was not refused cleanly: %+v %v", update, err)
	}
	if kept, _ := m.current(site.ServiceID); kept.State != "ready" || kept.Runtime.MemoryMiB != 1024 {
		t.Fatalf("the running generation was stopped for a restart that cannot happen: %+v", kept)
	}
	if err = m.DeleteService(ctx, s, site.ServiceID); err != nil {
		t.Fatal(err)
	}
	awaitServiceAbsent(t, m, site.ServiceID)
	m.mu.Lock()
	_, kept := m.disk.Configs[site.ServiceID]
	m.mu.Unlock()
	if kept {
		t.Fatal("a deleted service left its settings behind")
	}
	_ = runner
}
