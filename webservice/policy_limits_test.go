package webservice

import (
	"bytes"
	"context"
	"math"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// The per-service ceilings are new policy fields. Unset, they read as their
// defaults; set, they are kept beside the registry, which stays in the format
// an older host reads and writes.
func TestPolicyLimitsDefaultAndStayOutOfTheRegistry(t *testing.T) {
	if got, want := DefaultPolicy().Limits(), (ServiceLimits{MaxCPUs: 2, MaxMemoryMiB: 2048, MaxPidsLimit: 512, MaxStartTimeoutSeconds: 300, MaxServicesPerUser: 10, MaxBuildsPerUser: 4, MaxPreviewsPerUser: 2}); got != want {
		t.Fatalf("default limits: %+v", got)
	}
	generous := DefaultPolicy()
	generous.CPUs, generous.MemoryMiB = 4, 4096
	if got := generous.Limits(); got.MaxCPUs != 4 || got.MaxMemoryMiB != 4096 {
		t.Fatalf("the platform default is not allowed by its own ceiling: %+v", got)
	}
	m, s, runner, _ := managerFixture(t)
	ctx := context.Background()
	b, err := m.Execute(ctx, s, startRequest("start", "site"))
	if err != nil {
		t.Fatal(err)
	}
	site := waitManager(t, m, s, decodeRecord(t, b).ServiceID, "ready")
	legacyLimits := DefaultPolicy().Limits()
	legacyLimits.MaxPreviewsPerUser = 0 // the gateway does not advertise private previews
	if m.Settings().Settings != DefaultPolicy() || m.Settings().Limits != legacyLimits {
		t.Fatalf("a fresh manager does not report the defaults: %+v", m.Settings())
	}
	policy := DefaultPolicy()
	policy.MaxCPUs, policy.MaxMemoryMiB, policy.MaxPidsLimit, policy.MaxStartTimeoutSeconds, policy.MaxServicesPerUser, policy.MaxServiceLeaseSeconds = 4, 4096, 1024, 600, 3, 30*24*3600
	policy.MaxBuildsPerUser = 6
	policy.BuildCPUs, policy.BuildMemoryMiB, policy.BuildSeconds, policy.BuildDiskMiB = 4, 4096, 1200, 8192
	update, err := m.UpdateSettings(ctx, policy)
	if err != nil {
		t.Fatal(err)
	}
	for _, effect := range []string{"max_cpus", "max_memory_mib", "max_pids_limit", "max_start_timeout_seconds", "max_services_per_user", "max_service_lease_seconds", "max_builds_per_user", "build_cpus", "build_memory_mib", "build_seconds", "build_disk_mib"} {
		if !slices.Contains(update.Effects.Immediate, effect) {
			t.Errorf("%s is not reported as changed: %+v", effect, update.Effects)
		}
	}
	if len(update.Restarted) != 0 || len(update.Effects.RestartRequired) != 0 {
		t.Fatalf("changing a ceiling restarted a website: %+v", update)
	}
	want := ServiceLimits{MaxCPUs: 4, MaxMemoryMiB: 4096, MaxPidsLimit: 1024, MaxStartTimeoutSeconds: 600, MaxServicesPerUser: 3, MaxServiceLeaseSeconds: 30 * 24 * 3600, MaxBuildsPerUser: 6}
	if state := m.Settings(); state.Settings != policy || state.Limits != want {
		t.Fatalf("saved limits are not reported: %+v", state)
	}
	if current, _ := m.current(site.ServiceID); current.Generation != site.Generation {
		t.Fatal("changing a ceiling restarted a website")
	}
	if err = m.Close(); err != nil {
		t.Fatal(err)
	}
	written, err := os.ReadFile(filepath.Join(m.Root(), hostRegistryFile))
	if err != nil {
		t.Fatal(err)
	}
	if again := r79Rewrite(t, m.Root(), nil); !bytes.Equal(written, again) || bytes.Contains(written, []byte("max_cpus")) || bytes.Contains(written, []byte("max_builds")) || bytes.Contains(written, []byte("build_")) {
		t.Fatalf("the new policy fields reached registry.json:\n%s", written)
	}
	// An older host runs for a while and its administrator raises the default
	// CPU above the ceiling that was set here.
	r79Rewrite(t, m.Root(), func(d *r79Disk) { d.Policy.CPUs = 8; d.Policy.MaxPerUser = 6 })
	reopened, err := NewManager(m.options)
	if err != nil {
		t.Fatalf("a ceiling an older host could not know about stopped the manager: %v", err)
	}
	defer reopened.Close()
	state := reopened.Settings()
	if state.Settings.CPUs != 8 || state.Settings.MaxPerUser != 6 || state.Limits.MaxCPUs != 8 {
		t.Fatalf("what the older host saved was not kept: %+v", state)
	}
	if state.Settings.MaxMemoryMiB != 4096 || state.Settings.MaxServicesPerUser != 3 || state.Limits.MaxPidsLimit != 1024 || state.Limits.MaxServiceLeaseSeconds != 30*24*3600 || state.Limits.MaxBuildsPerUser != 6 || state.Settings.BuildCPUs != 4 || state.Settings.BuildMemoryMiB != 4096 || state.Settings.BuildSeconds != 1200 || state.Settings.BuildDiskMiB != 8192 {
		t.Fatalf("the ceilings were lost while an older host ran: %+v", state)
	}
	// Saving the seven old fields alone, as the settings page from before the
	// ceilings does, puts every ceiling back to its default.
	plain := DefaultPolicy()
	if _, err = reopened.UpdateSettings(ctx, plain); err != nil {
		t.Fatal(err)
	}
	if reopened.Settings().Limits != legacyLimits || reopened.Settings().Settings != plain {
		t.Fatalf("limits after an old-style save: %+v", reopened.Settings())
	}
	_ = runner
}

func TestPolicyLimitsAreValidated(t *testing.T) {
	m, _, _, _ := managerFixture(t)
	for name, change := range map[string]func(*Policy){
		"cpu ceiling too high":          func(p *Policy) { p.MaxCPUs = 65 },
		"cpu ceiling below default":     func(p *Policy) { p.CPUs, p.MaxCPUs = 2, 1 },
		"memory ceiling too low":        func(p *Policy) { p.MaxMemoryMiB = 32 },
		"memory ceiling below default":  func(p *Policy) { p.MemoryMiB, p.MaxMemoryMiB = 1024, 512 },
		"process ceiling too low":       func(p *Policy) { p.MaxPidsLimit = 64 },
		"process ceiling too high":      func(p *Policy) { p.MaxPidsLimit = 1 << 20 },
		"start wait ceiling too low":    func(p *Policy) { p.MaxStartTimeoutSeconds = 30 },
		"start wait ceiling too high":   func(p *Policy) { p.MaxStartTimeoutSeconds = 7200 },
		"negative service count":        func(p *Policy) { p.MaxServicesPerUser = -1 },
		"negative service lifetime":     func(p *Policy) { p.MaxServiceLeaseSeconds = -5 },
		"negative build count":          func(p *Policy) { p.MaxBuildsPerUser = -1 },
		"more builds than a runner has": func(p *Policy) { p.MaxBuildsPerUser = 65 },
		"build cpu too small":           func(p *Policy) { p.BuildCPUs = 0.05 },
		"build cpu too large":           func(p *Policy) { p.BuildCPUs = 65 },
		"build cpu not a number":        func(p *Policy) { p.BuildCPUs = math.NaN() },
		"build memory too small":        func(p *Policy) { p.BuildMemoryMiB = 32 },
		"build memory too large":        func(p *Policy) { p.BuildMemoryMiB = 256<<10 + 1 },
		"negative build time":           func(p *Policy) { p.BuildSeconds = -1 },
		"build time over a day":         func(p *Policy) { p.BuildSeconds = 24*3600 + 1 },
		"build disk too small":          func(p *Policy) { p.BuildDiskMiB = 8 },
		"build disk too large":          func(p *Policy) { p.BuildDiskMiB = 1<<20 + 1 },
	} {
		policy := DefaultPolicy()
		change(&policy)
		_, err := m.UpdateSettings(context.Background(), policy)
		if err == nil {
			t.Errorf("%s was accepted", name)
			continue
		}
		requireCode(t, err, "INVALID_SETTINGS")
		if m.Settings().Settings != DefaultPolicy() {
			t.Fatalf("%s: a rejected save changed the policy", name)
		}
	}
}
