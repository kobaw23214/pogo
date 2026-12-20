package webservice

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yosukeno/pogo/webegress"
)

// egressFixture is a contract platform whose runner has an egress gateway.
func egressFixture(t *testing.T) (*Manager, Scope, *capabilityRunner) {
	t.Helper()
	m, s, runner, _ := contractFixture(t)
	runner.set(func(r *capabilityRunner) { r.caps.Features = append(r.caps.Features, FeatureEgress) })
	if err := m.Preflight(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !m.EgressAvailable() {
		t.Fatal("the platform cannot let services reach outside")
	}
	return m, s, runner
}

func mustPolicy(t *testing.T, mode string, lines ...string) *webegress.Policy {
	t.Helper()
	p, problems := webegress.NewPolicy(mode, lines)
	if len(problems) > 0 {
		t.Fatal(problems)
	}
	return &p
}

func restartReady(t *testing.T, m *Manager, s Scope, id, operation string) Record {
	t.Helper()
	before, _ := m.current(id)
	if _, err := m.Execute(context.Background(), s, Request{Action: "restart", ServiceID: id, OperationID: operation}); err != nil {
		t.Fatal(err)
	}
	return waitCurrent(t, m, id, func(r Record) bool { return r.Generation > before.Generation && r.State == "ready" })
}

// A service reaches outside only once an administrator approved it and turned
// the switch on, and only from its next start. A conversation's website never.
func TestEgressIsWhatTheAdministratorSaidFromTheNextStart(t *testing.T) {
	m, s, runner := egressFixture(t)
	ctx := context.Background()
	unit := unitScope(s, "wu_out")
	b, err := m.Execute(ctx, unit, startRequest("create", "api"))
	if err != nil {
		t.Fatal(err)
	}
	id := decodeRecord(t, b).ServiceID
	r := waitCurrent(t, m, id, func(r Record) bool { return r.State == "ready" })
	if r.Runtime.Egress != "" || runner.lastLaunch(t).Record.Runtime.Egress != "" {
		t.Fatalf("a service reaches outside unasked: %+v", r.Runtime)
	}
	policy := mustPolicy(t, webegress.ModeList, "api.example.com:443", "10.20.0.0/16:5432")
	status, err := m.SetEgress(id, policy, "admin")
	if err != nil {
		t.Fatal(err)
	}
	if status.Approved == nil || status.Approved.Policy != policy.String() || status.Approved.By != "admin" || status.Enabled || status.RestartRequired || status.Running != "" {
		t.Fatalf("approved with the switch off: %+v", status)
	}
	if r := restartReady(t, m, unit, id, "again-off"); r.Runtime.Egress != "" {
		t.Fatalf("the switch is off: %+v", r.Runtime)
	}
	changed, err := m.SetEgressEnabled(true, "admin")
	if err != nil {
		t.Fatal(err)
	}
	if len(changed) != 1 || changed[0] != id {
		t.Fatalf("turning the switch on changes %v", changed)
	}
	if status, _ := m.EgressStatus(id); !status.Enabled || !status.RestartRequired || status.Running != "" {
		t.Fatalf("before its next start: %+v", status)
	}
	r = restartReady(t, m, unit, id, "again-on")
	if r.Runtime.Egress != policy.String() || runner.lastLaunch(t).Record.Runtime.Egress != policy.String() {
		t.Fatalf("started with %q, want %q", r.Runtime.Egress, policy.String())
	}
	if status, _ := m.EgressStatus(id); status.Running != policy.String() || status.RestartRequired {
		t.Fatalf("after its next start: %+v", status)
	}
	if changed := m.EgressChanged(); len(changed) != 0 {
		t.Fatalf("nothing differs, and %v do", changed)
	}

	website := startReady(t, m, s, startRequest("site", "site"))
	if website.Runtime.Egress != "" {
		t.Fatalf("a conversation's website reaches outside: %+v", website.Runtime)
	}
	if _, err := m.SetEgress(website.ServiceID, policy, "admin"); err == nil || !strings.Contains(err.Error(), "standing") {
		t.Fatalf("a conversation's website was approved: %v", err)
	}

	changed, err = m.SetEgressEnabled(false, "admin")
	if err != nil || len(changed) != 1 || changed[0] != id {
		t.Fatalf("turning the switch off changes %v (%v)", changed, err)
	}
	if r := restartReady(t, m, unit, id, "again-off-2"); r.Runtime.Egress != "" {
		t.Fatalf("the switch was turned off: %+v", r.Runtime)
	}
	if _, err := m.SetEgress(id, nil, "admin"); err != nil {
		t.Fatal(err)
	}
	if status, _ := m.EgressStatus(id); status.Approved != nil {
		t.Fatalf("an approval that was taken away: %+v", status)
	}
}

// A runner without an egress gateway is sent no policy, whatever was approved:
// it would refuse the record.
func TestEgressNeedsTheRunnersGateway(t *testing.T) {
	m, s, runner, _ := contractFixture(t)
	ctx := context.Background()
	if m.EgressAvailable() {
		t.Fatal("available without the runner saying so")
	}
	unit := unitScope(s, "wu_plain")
	b, err := m.Execute(ctx, unit, startRequest("create", "api"))
	if err != nil {
		t.Fatal(err)
	}
	id := decodeRecord(t, b).ServiceID
	waitCurrent(t, m, id, func(r Record) bool { return r.State == "ready" })
	if _, err := m.SetEgress(id, mustPolicy(t, webegress.ModeOpen), "admin"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.SetEgressEnabled(true, "admin"); err != nil {
		t.Fatal(err)
	}
	if r := restartReady(t, m, unit, id, "again"); r.Runtime.Egress != "" || runner.lastLaunch(t).Record.Runtime.Egress != "" {
		t.Fatalf("an older runner was sent a policy: %+v", r.Runtime)
	}
	if status, _ := m.EgressStatus(id); status.Available || status.RestartRequired {
		t.Fatalf("%+v", status)
	}
}

// What an administrator said is kept beside registry.json, which an older host
// rewrites, and comes back after a restart of the host; it goes with the
// service.
func TestEgressIsKeptBesideTheRegistryAndGoesWithTheService(t *testing.T) {
	m, s, _ := egressFixture(t)
	ctx := context.Background()
	unit := unitScope(s, "wu_kept")
	b, err := m.Execute(ctx, unit, startRequest("create", "api"))
	if err != nil {
		t.Fatal(err)
	}
	id := decodeRecord(t, b).ServiceID
	waitCurrent(t, m, id, func(r Record) bool { return r.State == "ready" })
	policy := mustPolicy(t, webegress.ModeOpen, "10.1.0.0/16:3306")
	if _, err := m.SetEgress(id, policy, "admin"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.SetEgressEnabled(true, "admin"); err != nil {
		t.Fatal(err)
	}
	restartReady(t, m, unit, id, "again")
	registry, err := os.ReadFile(filepath.Join(m.options.Root, hostRegistryFile))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(registry), "egress") || strings.Contains(string(registry), "10.1.0.0") {
		t.Fatalf("registry.json has what an older host would drop: %s", registry)
	}
	services, err := os.ReadFile(filepath.Join(m.options.Root, hostServicesFile))
	if err != nil {
		t.Fatal(err)
	}
	var side sideState
	if err := json.Unmarshal(services, &side); err != nil {
		t.Fatal(err)
	}
	if side.Egress == nil || !side.Egress.Enabled || side.Egress.Approvals[id].Policy != policy.String() || side.Records[id].Runtime.Egress != policy.String() {
		t.Fatalf("services.json: %s", services)
	}

	o := m.options
	_ = m.Close()
	again, err := NewManager(o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = again.Close() })
	if !again.EgressEnabled() {
		t.Fatal("the switch did not come back")
	}
	if status, err := again.EgressStatus(id); err != nil || status.Approved == nil || status.Approved.Policy != policy.String() {
		t.Fatalf("the approval did not come back: %+v %v", status, err)
	}

	if err := again.DeleteService(ctx, unit, id); err != nil {
		t.Fatal(err)
	}
	waitCurrent(t, again, id, func(r Record) bool {
		again.mu.Lock()
		defer again.mu.Unlock()
		_, kept := again.disk.Egress.Approvals[id]
		return !kept
	})
}
