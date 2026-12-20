package webservice

import (
	"context"
	"slices"
	"testing"
	"time"
)

// contentOverRPC reads results the way a deployment does, through the runner's
// control connection.
type contentOverRPC struct {
	*jointRunner
	*RunnerRPCClient
}

func (c contentOverRPC) Capabilities(ctx context.Context) (Capabilities, error) {
	return c.jointRunner.Capabilities(ctx)
}
func (c contentOverRPC) Preflight(ctx context.Context) error { return c.jointRunner.Preflight(ctx) }
func (c contentOverRPC) Start(ctx context.Context, l Launch) (Instance, error) {
	return c.jointRunner.Start(ctx, l)
}
func (c contentOverRPC) Inspect(ctx context.Context, r Record) (RuntimeStatus, error) {
	return c.jointRunner.Inspect(ctx, r)
}
func (c contentOverRPC) Stop(ctx context.Context, r Record) error { return c.jointRunner.Stop(ctx, r) }
func (c contentOverRPC) Renew(ctx context.Context, r Record) error {
	return c.jointRunner.Renew(ctx, r)
}
func (c contentOverRPC) Logs(ctx context.Context, r Record, cursor string, n int) (LogPage, error) {
	return c.jointRunner.Logs(ctx, r, cursor, n)
}
func (c contentOverRPC) DeleteData(ctx context.Context, r Record) error {
	return c.jointRunner.DeleteData(ctx, r)
}
func (c contentOverRPC) Profiles(ctx context.Context) ([]string, error) {
	return c.jointRunner.Profiles(ctx)
}

// A result read through the host, its client and the runner's real code (on its
// fake Docker): what each side's own tests stand in for with a fake.
func TestSeamReadResult(t *testing.T) {
	docker, fake := newFakeBuilds(t, nil)
	client, _, _ := buildRPC(t, docker)
	tree := newTree()
	fake.mu.Lock()
	fake.collect = func(map[string]any) (int, any) {
		return 0, map[string]any{"digest": tree.digest, "bytes": 10, "files": 5, "entry": "", "left": 0, "left_names": []string{}}
	}
	fake.mu.Unlock()
	m, s, _, _ := contractFixture(t, func(o *Options) {
		o.Runner = contentOverRPC{&jointRunner{capabilityRunner: o.Runner.(*capabilityRunner), DockerRunner: docker}, client}
		caps, err := docker.Capabilities(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		o.Gateway.(*capabilityGateway).caps = GatewayCapabilities{WebsitePool: caps.WebsitePool, DropsWebsitePeers: true}
		o.ArtifactInterval = 10 * time.Millisecond
	})
	if !m.Capabilities().Has(FeatureArtifactContent) {
		t.Fatalf("%+v", m.Capabilities())
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	writeWorkspaceFiles(t, s.Workspace, map[string]string{"app/server.js": "v1"})
	full := unitScope(s, "wu_app")
	unit := Scope{Owner: s.Owner, Unit: "wu_app"}
	run, err := m.Deploy(ctx, full, DeployOrder{OperationID: "one", Spec: Spec{Name: "app", ProjectRoot: "app", Profile: "go-web", StartArgv: []string{"python3", "server.js"}}})
	if err != nil {
		t.Fatal(err)
	}
	first := waitRun(t, m, full, run.ID, runOver)
	if first.State != RunSucceeded || first.Result == nil || first.Result.Digest != tree.digest {
		t.Fatalf("%+v %+v", first, first.Error)
	}
	fake.mu.Lock()
	fake.trees[docker.buildName(first.ID)+"-out"] = &tree.fakeTree
	fake.mu.Unlock()

	content, err := m.ReadResult(ctx, unit, first.ServiceID, tree.digest)
	if err != nil {
		t.Fatal(err)
	}
	entries, err := listTree(t, content)
	if err != nil || !slices.Equal(entries, tree.want) {
		t.Fatalf("%v\ngot  %q\nwant %q", err, entries, tree.want)
	}
	// It is there for as long as it is read, whatever lets go of it.
	if err = m.DeleteService(ctx, unit, first.ServiceID); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond) // several rounds of maintenance
	if page, _, err := docker.ListArtifacts(ctx, s.Owner, "", 0); err != nil || len(page) != 1 {
		t.Fatalf("%+v %v", page, err)
	}
	_, err = m.ReadResult(ctx, unit, first.ServiceID, tree.digest)
	requireCode(t, err, "NOT_FOUND")
	if err = content.Close(); err != nil {
		t.Fatal(err)
	}
	waitTold(t, "that it is deleted", func() bool {
		page, _, err := docker.ListArtifacts(ctx, s.Owner, "", 0)
		return err == nil && len(page) == 0
	})
}
