package webservice

import (
	"context"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const previewTestID = "wp_00000000000000000000000000000001"

type previewTestGateway struct {
	*pickyGateway
	target          string // guarded by pmu
	loseSwitchReply bool
}

func (g *previewTestGateway) PublishPreview(ctx context.Context, id string, r Record) (string, error) {
	g.pmu.Lock()
	defer g.pmu.Unlock()
	if id != r.PreviewID || r.State != "ready" {
		return "", Fail("INVALID_ROUTE", "candidate not ready")
	}
	changed := g.target != r.ServiceID
	g.target = r.ServiceID
	if changed && g.loseSwitchReply {
		g.loseSwitchReply = false
		return "", context.DeadlineExceeded
	}
	return "/_pogo/workspace/" + id + "/", nil
}
func (g *previewTestGateway) UnpublishPreview(ctx context.Context, id string) error {
	g.pmu.Lock()
	defer g.pmu.Unlock()
	g.target = ""
	return nil
}
func (g *previewTestGateway) published() string { g.pmu.Lock(); defer g.pmu.Unlock(); return g.target }

type previewTestRunner struct{ *buildingRunner }

func (r *previewTestRunner) ClearWorkspacePreviewCache(ctx context.Context, owner, id string) error {
	return nil
}

func previewFixture(t *testing.T) (*Manager, Scope, *buildingRunner, *previewTestGateway) {
	t.Helper()
	var gw *previewTestGateway
	m, s, runner, _ := buildingFixture(t, func(o *Options) {
		r := o.Runner.(*buildingRunner)
		r.caps.Features = append(r.caps.Features, FeatureSourceArtifact, FeatureWorkspacePreview)
		gw = &previewTestGateway{pickyGateway: o.Gateway.(*pickyGateway)}
		gw.caps.WorkspacePreview = true
		o.Runner, o.Gateway = &previewTestRunner{r}, gw
	})
	writeApp(t, s, "v1")
	return m, s, runner, gw
}

func TestPrivatePreviewPublishesHealthyCandidates(t *testing.T) {
	m, s, runner, gw := previewFixture(t)
	ctx := context.Background()
	exp := time.Now().Add(30 * time.Minute)
	if err := m.ReserveWorkspacePreview(ctx, s.Owner, previewTestID, exp); err != nil {
		t.Fatal(err)
	}
	spec := appSpec("app")
	spec.Secrets = []string{"SYNTHETIC_FIXTURE_NAME"}
	first, err := m.BuildWorkspacePreview(ctx, s, previewTestID, spec, "first")
	if err != nil {
		t.Fatal(first, err)
	}
	one, err := m.WorkspacePreviewRuntime(s.Owner, previewTestID)
	if err != nil || one.CurrentServiceID != first.ServiceID || one.BuildID != first.ID || gw.published() != first.ServiceID || one.URL == "" {
		t.Fatal(one, first, err)
	}
	l := runner.lastLaunch(t)
	if l.Record.PreviewID != previewTestID || l.Record.Unit != previewTestID || len(l.Secrets) > 0 || len(l.Record.Spec.Secrets) > 0 || l.Record.Artifact == nil {
		t.Fatalf("runtime %+v", l.Record)
	}
	if firstRequest := runner.build(t, first.ID).request; firstRequest.ServiceID != previewTestID || firstRequest.Scope != unitSessionPrefix+previewTestID {
		t.Fatal(firstRequest)
	}
	_, err = m.open(ctx, scopeOf(l.Record), l.Record, "session-link")
	if err == nil {
		t.Fatal("regular website open was allowed")
	}
	gw.sick("broken", true)
	writeApp(t, s, "broken")
	bad, err := m.BuildWorkspacePreview(ctx, s, previewTestID, appSpec("app", "broken"), "bad")
	if err == nil || bad.State != RunFailed || gw.published() != one.CurrentServiceID {
		t.Fatalf("failed candidate: %+v %v", bad, err)
	}
	writeApp(t, s, "lost-reply")
	gw.pmu.Lock()
	gw.loseSwitchReply = true
	gw.pmu.Unlock()
	if _, err = m.BuildWorkspacePreview(ctx, s, previewTestID, spec, "lost-reply"); err == nil || gw.published() != one.CurrentServiceID {
		t.Fatalf("unconfirmed switch: target %s, err %v", gw.published(), err)
	}
	writeApp(t, s, "v3")
	good, err := m.BuildWorkspacePreview(ctx, s, previewTestID, spec, "third")
	if err != nil || good.ServiceID == one.CurrentServiceID || gw.published() != good.ServiceID {
		t.Fatal(good, err)
	}
	two, err := m.WorkspacePreviewRuntime(s.Owner, previewTestID)
	if err != nil || two.URL != one.URL || two.CurrentServiceID != good.ServiceID {
		t.Fatal(two, err)
	}
	if _, err = m.WorkspacePreviewRuntime("bob", previewTestID); err == nil {
		t.Fatal("other account accessed runtime")
	}
	if err = m.StopWorkspacePreview(ctx, s.Owner, previewTestID); err != nil {
		t.Fatal(err)
	}
	if err = m.StopWorkspacePreview(ctx, s.Owner, previewTestID); err != nil {
		t.Fatal(err)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.disk.Previews) != 0 || len(m.disk.Records) != 0 || gw.published() != "" {
		t.Fatalf("resources remain: %v %v", m.disk.Previews, m.disk.Records)
	}
}

func TestWorkspacePreviewBudgetAndCapability(t *testing.T) {
	m, s, runner, gw := previewFixture(t)
	ctx := context.Background()
	policy := DefaultPolicy()
	policy.MaxPreviewsPerUser = 1
	policy.MaxPerUser = 1
	if _, err := m.UpdateSettings(ctx, policy); err != nil {
		t.Fatal(err)
	}
	exp := time.Now().Add(time.Minute)
	if err := m.ReserveWorkspacePreview(ctx, s.Owner, previewTestID, exp); err != nil {
		t.Fatal(err)
	}
	if err := m.ReserveWorkspacePreview(ctx, s.Owner, previewTestID, exp.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := m.ReserveWorkspacePreview(ctx, s.Owner, "wp_"+strings.Repeat("2", 32), exp); err == nil || !strings.Contains(err.Error(), "QUOTA_EXCEEDED") {
		t.Fatalf("second slot: %v", err)
	}
	if _, err := m.Execute(ctx, s, startRequest("start", "svc")); err == nil || !strings.Contains(err.Error(), "QUOTA_EXCEEDED") {
		t.Fatalf("ordinary service ignored preview: %v", err)
	}
	if use := m.Settings().Usage; use.Total != 1 || use.Users[s.Owner] != 1 || use.Services[s.Owner] != 0 {
		t.Fatal(use)
	}
	gw.set(func(g *capabilityGateway) { g.caps.WorkspacePreview = false })
	if err := m.Preflight(ctx); err != nil {
		t.Fatal(err)
	}
	if m.Capabilities().Has(FeatureWorkspacePreview) || m.Settings().Limits.MaxPreviewsPerUser != 0 {
		t.Fatal("old gateway exposes private preview")
	}
	if err := m.ReserveWorkspacePreview(ctx, s.Owner, previewTestID, exp); err == nil {
		t.Fatal("old gateway accepted preview")
	}
	gw.set(func(g *capabilityGateway) { g.caps.WorkspacePreview = true })
	runner.set(func(r *capabilityRunner) {
		r.caps.Features = slices.DeleteFunc(r.caps.Features, func(f string) bool { return f == FeatureWorkspacePreview })
	})
	if err := m.Preflight(ctx); err != nil {
		t.Fatal(err)
	}
	if m.Capabilities().Has(FeatureWorkspacePreview) || m.Settings().Limits.MaxPreviewsPerUser != 0 {
		t.Fatal("old runner exposes workspace preview")
	}
	if err := m.ReserveWorkspacePreview(ctx, s.Owner, previewTestID, exp); err == nil {
		t.Fatal("old runner accepted preview")
	}
	if err := m.StopWorkspacePreview(ctx, s.Owner, previewTestID); err == nil {
		t.Fatal("downgraded runner was treated as accepting cleanup")
	}
	runner.set(func(r *capabilityRunner) { r.caps.Features = append(r.caps.Features, FeatureWorkspacePreview) })
	if err := m.Preflight(ctx); err != nil {
		t.Fatal(err)
	}
	if !m.Capabilities().Has(FeatureWorkspacePreview) || m.Settings().Limits.MaxPreviewsPerUser != 1 {
		t.Fatal("upgraded peers did not report the configured preview quota")
	}
	if err := m.StopWorkspacePreview(ctx, s.Owner, previewTestID); err != nil {
		t.Fatalf("upgraded peers did not complete cleanup: %v", err)
	}

}

func TestWorkspacePreviewRecoversTheRouteAndExpires(t *testing.T) {
	var jump atomic.Int64
	m, s, runner, gw := previewFixture(t)
	ctx := context.Background()
	exp := time.Now().Add(25 * time.Minute)
	if err := m.ReserveWorkspacePreview(ctx, s.Owner, previewTestID, exp); err != nil {
		t.Fatal(err)
	}
	active, err := m.BuildWorkspacePreview(ctx, s, previewTestID, appSpec("app"), "restart-first")
	if err != nil {
		t.Fatal(err)
	}
	if err = m.ReserveWorkspacePreview(ctx, s.Owner, previewTestID, exp.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	waitCurrent(t, m, active.ServiceID, func(r Record) bool { return !r.LeaseExpiresAt.Before(exp.Add(time.Minute)) })
	if err = m.Close(); err != nil {
		t.Fatal(err)
	}
	gw.UnpublishPreview(ctx, previewTestID) // gateway process also restarted
	opts := m.options
	opts.Now = func() time.Time { return time.Now().Add(time.Duration(jump.Load())) }
	again, err := NewManager(opts)
	if err != nil {
		t.Fatal(err)
	}
	defer again.Close()
	if err = again.Preflight(ctx); err != nil {
		t.Fatal(err)
	}
	waitPreviewCondition(t, func() bool { return gw.published() == active.ServiceID })
	recovered, err := again.WorkspacePreviewRuntime(s.Owner, previewTestID)
	if err != nil || recovered.CurrentServiceID != active.ServiceID || recovered.BuildID != active.ID {
		t.Fatal(recovered, err)
	}
	jump.Store(int64(time.Hour))
	waitPreviewCondition(t, func() bool {
		again.mu.Lock()
		defer again.mu.Unlock()
		return len(again.disk.Previews) == 0 && len(again.disk.Records) == 0
	})
	if gw.published() != "" {
		t.Fatal("expired preview was published")
	}
	if _, err = again.WorkspacePreviewRuntime(s.Owner, previewTestID); err == nil {
		t.Fatal("expired preview is live")
	}
	runner.cmu.Lock()
	count := len(runner.launches)
	runner.cmu.Unlock()
	if count != 1 {
		t.Fatalf("recovery restarted a healthy runtime: %d launches", count)
	}
}

func waitPreviewCondition(t *testing.T, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(8 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatal("preview did not reach expected state")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestWorkspacePreviewStoppingDuringBuildCannotPublish(t *testing.T) {
	m, s, runner, gw := previewFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	if err := m.ReserveWorkspacePreview(ctx, s.Owner, previewTestID, time.Now().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	runner.with(func(r *buildingRunner) { r.hold = true })
	ended := make(chan error, 1)
	go func() {
		_, err := m.BuildWorkspacePreview(ctx, s, previewTestID, appSpec("app"), "during-stop")
		ended <- err
	}()
	waitPreviewCondition(t, func() bool {
		st, err := m.WorkspacePreviewRuntime(s.Owner, previewTestID)
		return err == nil && st.BuildID != ""
	})
	if err := m.StopWorkspacePreview(ctx, s.Owner, previewTestID); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-ended:
		if err == nil {
			t.Fatal("stopped build published")
		}
	case <-ctx.Done():
		t.Fatal("stopped build kept running")
	}
	if gw.published() != "" {
		t.Fatal("stopped candidate was published")
	}
}
