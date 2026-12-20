package webservice

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// A standing service without build steps and the comparing of results, with the
// host's manager and the runner's real build code (on its fake Docker) together:
// what each side's own tests stand in for with a fake.
func TestSeamStandingServiceWithoutBuildSteps(t *testing.T) {
	docker, fake := newFakeBuilds(t, nil)
	var kept atomic.Value
	kept.Store("a")
	fake.mu.Lock()
	fake.collect = func(map[string]any) (int, any) { return 0, collectedResult(kept.Load().(string)) }
	fake.mu.Unlock()
	var later atomic.Int64
	m, s, _, _ := contractFixture(t, func(o *Options) {
		runner := &jointRunner{capabilityRunner: o.Runner.(*capabilityRunner), DockerRunner: docker}
		o.Runner = runner
		caps, err := docker.Capabilities(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		o.Gateway.(*capabilityGateway).caps = GatewayCapabilities{WebsitePool: caps.WebsitePool, DropsWebsitePeers: true}
		o.ArtifactInterval, o.ReconcileInterval = 10*time.Millisecond, 10*time.Millisecond
		o.Now = func() time.Time { return time.Now().Add(time.Duration(later.Load())) }
	})
	view := m.Capabilities()
	if !view.SourceArtifacts() || !view.Has(FeatureArtifactList) || view.BuildConcurrency != 2 || m.Settings().BuildConcurrency != 2 {
		t.Fatalf("what the runner offers as the host sees it: %+v", view)
	}
	writeWorkspaceFiles(t, s.Workspace, map[string]string{"app/server.js": "v1", "app/public/a.css": "body{}"})
	ctx := context.Background()
	unit := unitScope(s, "wu_app")
	spec := Spec{Name: "app", ProjectRoot: "app", Profile: "go-web", StartArgv: []string{"python3", "server.js"}}
	run, err := m.Deploy(ctx, unit, DeployOrder{OperationID: "one", Spec: spec})
	if err != nil {
		t.Fatal(err)
	}
	first := waitRun(t, m, unit, run.ID, runOver)
	if first.State != RunSucceeded || stepKinds(first) != "source:succeeded start:succeeded" || first.Result == nil {
		t.Fatalf("first version: %+v %+v", first, first.Error)
	}
	build, err := docker.BuildStatus(ctx, first.ID)
	if err != nil || build.State != BuildSucceeded || len(build.Steps) != 0 || build.Artifact == nil || build.Artifact.Digest != first.Result.Digest {
		t.Fatalf("the runner's build: %+v %v", build, err)
	}
	// The same source is answered with the same result.
	again, err := m.Deploy(ctx, unit, DeployOrder{OperationID: "two", ServiceID: first.ServiceID, Spec: spec})
	if err != nil {
		t.Fatal(err)
	}
	if done := waitRun(t, m, unit, again.ID, runOver); done.State != RunSucceeded || !done.Reused || done.Result.Digest != first.Result.Digest {
		t.Fatalf("the same source: %+v %+v", done, done.Error)
	}
	// Another source is another result.
	kept.Store("b")
	writeWorkspaceFiles(t, s.Workspace, map[string]string{"app/server.js": "v2"})
	next, err := m.Deploy(ctx, unit, DeployOrder{OperationID: "three", ServiceID: first.ServiceID, Spec: spec})
	if err != nil {
		t.Fatal(err)
	}
	second := waitRun(t, m, unit, next.ID, runOver)
	if second.State != RunSucceeded || second.Reused || second.Result.Digest == first.Result.Digest {
		t.Fatalf("another source: %+v %+v", second, second.Error)
	}
	// The host forgets a result its service can go back to; the runner's list
	// brings it back, and nothing is deleted.
	m.mu.Lock()
	err = m.commitLocked(func(d *diskState) { delete(d.Artifacts[s.Owner], first.Result.Digest) })
	m.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	later.Store(int64(25 * time.Hour))
	deadline := time.Now().Add(5 * time.Second)
	for !knows(m, s.Owner, first.Result.Digest) {
		if time.Now().After(deadline) {
			t.Fatal("the runner's list did not bring a forgotten result back")
		}
		time.Sleep(5 * time.Millisecond)
	}
	time.Sleep(60 * time.Millisecond)
	page, rest, err := docker.ListArtifacts(ctx, "", "", 0)
	if err != nil || rest != "" || len(page) != 2 || page[0].Owner != s.Owner {
		t.Fatalf("results on the runner: %+v %q %v", page, rest, err)
	}
	back, err := m.ActivateResult(ctx, Scope{Owner: s.Owner, Unit: "wu_app"}, ActivateOrder{OperationID: "back", ServiceID: first.ServiceID, Artifact: *first.Result})
	if err != nil {
		t.Fatal(err)
	}
	if done := waitRun(t, m, unit, back.ID, runOver); done.State != RunSucceeded {
		t.Fatalf("going back: %+v %+v", done, done.Error)
	}
	// Restarting it as it is reads nothing.
	if _, err = m.Execute(ctx, Scope{Owner: s.Owner, Unit: "wu_app"}, Request{Action: "restart", OperationID: "again", ServiceID: first.ServiceID}); err != nil {
		t.Fatal(err)
	}
	waitCurrent(t, m, first.ServiceID, func(r Record) bool { return r.State == "ready" && r.Generation == 5 })
	if brief := second.Brief(time.Now()); len(brief.Steps) != 2 || brief.Result == nil || strings.Contains(brief.State, "fail") {
		t.Fatalf("brief: %+v", brief)
	}
}
