package webservice

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

// peers is a runner and a gateway that can be put back to builds from before
// the contract: those decode a record strictly, into what they know.
type peers struct {
	mu      sync.Mutex
	old     bool
	stuck   map[string]bool
	starts  chan struct{} // what a start waits for, if it is set
	refused []string
	calls   []string
}

// keeps has a service's stops fail, or succeed again.
func (p *peers) keeps(id string, stuck bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.stuck = map[string]bool{id: stuck}
}

func (p *peers) takes(call string, r Record) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.calls = append(p.calls, fmt.Sprintf("%s %d", call, r.Generation))
	if !p.old {
		return nil
	}
	data, _ := json.Marshal(r)
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(new(r79Record)); err != nil {
		p.refused = append(p.refused, fmt.Sprintf("%s %d: %v", call, r.Generation, err))
		return Fail("INVALID_REQUEST", "invalid runner request")
	}
	return nil
}

type peerRunner struct {
	*capabilityRunner
	*peers
}

func (r peerRunner) Capabilities(ctx context.Context) (Capabilities, error) {
	r.peers.mu.Lock()
	old := r.old
	r.peers.mu.Unlock()
	if old {
		return Capabilities{}, Fail("NOT_FOUND", "unknown runner operation")
	}
	return r.capabilityRunner.Capabilities(ctx)
}

func (r peerRunner) Start(ctx context.Context, l Launch) (Instance, error) {
	if err := r.takes("start", l.Record); err != nil {
		return Instance{}, err
	}
	r.peers.mu.Lock()
	gate := r.starts
	r.peers.mu.Unlock()
	if gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
			return Instance{}, ctx.Err()
		}
	}
	return r.capabilityRunner.Start(ctx, l)
}

func (r peerRunner) Inspect(ctx context.Context, rec Record) (RuntimeStatus, error) {
	if err := r.takes("inspect", rec); err != nil {
		return RuntimeStatus{}, err
	}
	return r.capabilityRunner.Inspect(ctx, rec)
}

func (r peerRunner) Stop(ctx context.Context, rec Record) error {
	if err := r.takes("stop", rec); err != nil {
		return err
	}
	r.peers.mu.Lock()
	stuck := r.stuck[rec.ServiceID]
	r.peers.mu.Unlock()
	if stuck {
		return Fail("STOP_UNCONFIRMED", "runtime still running")
	}
	return r.capabilityRunner.Stop(ctx, rec)
}

type peerGateway struct {
	*capabilityGateway
	*peers
}

func (g peerGateway) Capabilities(ctx context.Context) (GatewayCapabilities, error) {
	g.peers.mu.Lock()
	old := g.old
	g.peers.mu.Unlock()
	if old {
		return GatewayCapabilities{}, Fail("INVALID_REQUEST", "unknown control action")
	}
	return g.capabilityGateway.Capabilities(ctx)
}

func (g peerGateway) Apply(ctx context.Context, r Record) error {
	if err := g.takes("apply", r); err != nil {
		return err
	}
	return g.capabilityGateway.Apply(ctx, r)
}

func (g peerGateway) Revoke(ctx context.Context, r Record) error {
	if err := g.takes("revoke", r); err != nil {
		return err
	}
	return g.capabilityGateway.Revoke(ctx, r)
}

func (g peerGateway) Probe(ctx context.Context, r Record) (Health, error) {
	if err := g.takes("probe", r); err != nil {
		return Health{}, err
	}
	return g.capabilityGateway.Probe(ctx, r)
}

func (g peerGateway) Open(ctx context.Context, r Record) (Grant, error) {
	if err := g.takes("open", r); err != nil {
		return Grant{}, err
	}
	return g.capabilityGateway.Open(ctx, r)
}

// peerFixture is a manager on an upgraded platform. The peers can be put back
// one by one.
func peerFixture(t *testing.T) (m *Manager, s Scope, inner *capabilityRunner, runner, gateway *peers) {
	t.Helper()
	runner, gateway = &peers{}, &peers{}
	m, s, _, _ = contractFixture(t, func(o *Options) {
		inner = o.Runner.(*capabilityRunner)
		o.Runner = peerRunner{inner, runner}
		o.Gateway = peerGateway{o.Gateway.(*capabilityGateway), gateway}
	})
	return
}

// putBack replaces peers by older builds, or by newer ones again.
func putBack(t *testing.T, m *Manager, old bool, which ...*peers) {
	t.Helper()
	for _, p := range which {
		p.mu.Lock()
		p.old, p.refused, p.calls = old, nil, nil
		p.mu.Unlock()
	}
	if err := m.Preflight(context.Background()); err != nil {
		t.Fatal(err)
	}
}

// editRecord changes a record on the service's turn, so that no check of it that
// is under way puts back what it was.
func editRecord(t *testing.T, m *Manager, id string, change func(*Record)) Record {
	t.Helper()
	m.mu.Lock()
	turn := m.serviceLockLocked(id)
	m.mu.Unlock()
	turn.Lock()
	defer turn.Unlock()
	m.mu.Lock()
	defer m.mu.Unlock()
	record := m.disk.Records[id]
	change(&record)
	record.SpecDigest = specDigest(record.Spec)
	if err := m.commitLocked(func(d *diskState) { d.Records[id] = record }); err != nil {
		t.Fatal(err)
	}
	return record
}

// settledOp is what came of a service's last order, once that is noted: the
// record says so a moment before.
func settledOp(t *testing.T, m *Manager, s Scope, id string) (Record, string, *Error) {
	t.Helper()
	var record Record
	var status string
	var opError *Error
	waitTold(t, "what came of the order", func() bool {
		record, status, opError = operationOf(t, m, s, id)
		return status != "accepted" && status != "running"
	})
	return record, status, opError
}

// stoppedSite is a conversation's website that ran on the newer network and was
// stopped there.
func stoppedSite(t *testing.T, m *Manager, s Scope, q Request) Record {
	t.Helper()
	r := startReady(t, m, s, q)
	if r.Runtime.Network != NetworkLoopback {
		t.Fatalf("it did not run on the newer network: %+v", r.Runtime)
	}
	if _, err := m.Execute(context.Background(), s, Request{Action: "stop", OperationID: "stop-" + q.OperationID, ServiceID: r.ServiceID}); err != nil {
		t.Fatal(err)
	}
	waitManager(t, m, s, r.ServiceID, "stopped")
	r, _ = m.current(r.ServiceID)
	return r
}

// The platform was upgraded and put back again. A website from before the
// upgrade that was restarted in between, and stopped before the peers were put
// back, is restarted where it ran before: it keeps its service, its address and
// its data. Upgraded again, its next start moves it again.
func TestAWebsiteIsRestartedOnTheOlderNetwork(t *testing.T) {
	ctx := context.Background()
	for name, which := range map[string]func(runner, gateway *peers) []*peers{
		"both peers":  func(runner, gateway *peers) []*peers { return []*peers{runner, gateway} },
		"the gateway": func(_, gateway *peers) []*peers { return []*peers{gateway} },
		"the runner":  func(runner, _ *peers) []*peers { return []*peers{runner} },
	} {
		t.Run(name+" put back", func(t *testing.T) {
			m, s, inner, runner, gateway := peerFixture(t)
			q := startRequest("start", "site")
			q.DisplayName = "My site"
			before := stoppedSite(t, m, s, q)
			if _, err := m.SaveServiceConfig(ctx, s, before.ServiceID, ServiceConfig{MemoryMiB: 700}); err != nil {
				t.Fatal(err)
			}
			old := which(runner, gateway)
			putBack(t, m, true, old...)
			receipt, err := m.Execute(ctx, s, Request{Action: "restart", OperationID: "again", ServiceID: before.ServiceID})
			if err != nil {
				t.Fatal(err)
			}
			accepted := decodeRecord(t, receipt)
			if accepted.ServiceID != before.ServiceID || accepted.Generation != before.Generation+1 || accepted.State != "preparing" || accepted.OperationID != "again" {
				t.Fatalf("receipt: %s", receipt)
			}
			r := waitGeneration(t, m, before.ServiceID, before.Generation+1)
			if r.State != "ready" || contractRecord(r) || r.Runtime.MemoryMiB != 700 {
				t.Fatalf("%+v", r)
			}
			if r.LeaseID != before.LeaseID || !r.LeaseExpiresAt.Equal(before.LeaseExpiresAt) || r.DisplayName != "My site" || r.Workspace != before.Workspace || r.SpecDigest != before.SpecDigest || !reflect.DeepEqual(r.Spec, before.Spec) || r.Session != before.Session || !r.CreatedAt.Equal(before.CreatedAt) {
				t.Fatalf("it changed: %+v\n%+v", before, r)
			}
			// Nothing was sent that an older build cannot read, and nothing at all
			// of the generation that was confirmed stopped already.
			for _, p := range old {
				p.mu.Lock()
				if len(p.refused) != 0 {
					t.Errorf("sent to an older build: %v", p.refused)
				}
				for _, call := range p.calls {
					if strings.HasSuffix(call, fmt.Sprintf(" %d", before.Generation)) {
						t.Errorf("of the stopped generation: %s", call)
					}
				}
				p.mu.Unlock()
			}
			record, status, opError := settledOp(t, m, s, before.ServiceID)
			if status != "completed" || opError != nil || record.State != "ready" {
				t.Fatalf("%s %+v %+v", status, opError, record)
			}
			// Asked again it is the same start.
			again, err := m.Execute(ctx, s, Request{Action: "restart", OperationID: "again", ServiceID: before.ServiceID})
			if err != nil || decodeRecord(t, again).Generation != before.Generation+1 {
				t.Fatalf("%s %v", again, err)
			}
			if _, err = m.Execute(ctx, s, Request{Action: "open", OperationID: "open", ServiceID: before.ServiceID}); err != nil {
				t.Fatal(err)
			}
			inner.mu.Lock()
			starts := inner.starts
			inner.mu.Unlock()
			if starts != 2 {
				t.Fatalf("starts: %d", starts)
			}
			// Its history says where the other generation ran, and what it left is
			// what an older host can read.
			m.mu.Lock()
			past := m.disk.History[before.ServiceID][before.Generation]
			m.mu.Unlock()
			if past.Runtime.Network != NetworkLoopback || past.State != "stopped" {
				t.Fatalf("history: %+v", past)
			}
			var registry r79Disk
			data, err := os.ReadFile(filepath.Join(m.Root(), hostRegistryFile))
			if err != nil || json.Unmarshal(data, &registry) != nil || registry.Records[before.ServiceID].Generation != r.Generation {
				t.Fatalf("registry.json: %s %v", data, err)
			}
			if side, _ := readServices(t, m.Root()); side.Records[before.ServiceID].ServiceID != "" {
				t.Fatalf("services.json still has it: %+v", side.Records[before.ServiceID])
			}
			// From here on it is like any other website of an older platform.
			if _, err = m.Execute(ctx, s, Request{Action: "restart", OperationID: "once-more", ServiceID: before.ServiceID}); err != nil {
				t.Fatal(err)
			}
			if r = waitGeneration(t, m, before.ServiceID, before.Generation+2); contractRecord(r) || r.LeaseID != before.LeaseID {
				t.Fatalf("%+v", r)
			}
			putBack(t, m, false, old...)
			if _, err = m.Execute(ctx, s, Request{Action: "restart", OperationID: "upgraded", ServiceID: before.ServiceID}); err != nil {
				t.Fatal(err)
			}
			if r = waitGeneration(t, m, before.ServiceID, before.Generation+3); r.Runtime.Network != NetworkLoopback || r.LeaseID != before.LeaseID {
				t.Fatalf("%+v", r)
			}
		})
	}
}

// However it stopped, and with another specification as well.
func TestAWebsiteThatEndedIsRestartedOnTheOlderNetwork(t *testing.T) {
	ctx := context.Background()
	t.Run("it failed", func(t *testing.T) {
		m, s, inner, runner, gateway := peerFixture(t)
		r := startReady(t, m, s, startRequest("start", "site"))
		inner.set(func(c *capabilityRunner) { c.status[r.ServiceID] = RuntimeStatus{Exists: true, ExitCode: 1} })
		waitManager(t, m, s, r.ServiceID, "failed")
		inner.set(func(c *capabilityRunner) { delete(c.status, r.ServiceID) })
		ended, _ := m.current(r.ServiceID)
		if ended.LastError == nil || ended.LastHealth == nil {
			t.Fatalf("%+v", ended)
		}
		putBack(t, m, true, runner, gateway)
		m.mu.Lock()
		turn := m.serviceLockLocked(r.ServiceID)
		m.mu.Unlock()
		turn.Lock()
		_, err := m.Execute(ctx, s, Request{Action: "restart", OperationID: "again", ServiceID: r.ServiceID})
		next, _ := m.current(r.ServiceID)
		turn.Unlock()
		if err != nil {
			t.Fatal(err)
		}
		// Nothing of how the last one ended is said of the next.
		if next.State != "preparing" || next.Generation != 2 || next.LastError != nil || next.LastHealth != nil || next.TerminalTarget != "" || next.Instance != (Instance{}) {
			t.Fatalf("%+v", next)
		}
		if next = waitGeneration(t, m, r.ServiceID, 2); contractRecord(next) || next.LeaseID != r.LeaseID || next.LastError != nil {
			t.Fatalf("%+v", next)
		}
	})
	t.Run("it was gone", func(t *testing.T) {
		m, s, inner, runner, gateway := peerFixture(t)
		r := startReady(t, m, s, startRequest("start", "site"))
		inner.set(func(c *capabilityRunner) { c.status[r.ServiceID] = RuntimeStatus{} })
		waitManager(t, m, s, r.ServiceID, "interrupted")
		inner.set(func(c *capabilityRunner) { delete(c.status, r.ServiceID) })
		putBack(t, m, true, runner, gateway)
		if _, err := m.Execute(ctx, s, Request{Action: "restart", OperationID: "again", ServiceID: r.ServiceID}); err != nil {
			t.Fatal(err)
		}
		if next := waitGeneration(t, m, r.ServiceID, 2); contractRecord(next) || next.LeaseID != r.LeaseID {
			t.Fatalf("%+v", next)
		}
	})
	t.Run("with another specification", func(t *testing.T) {
		m, s, _, runner, gateway := peerFixture(t)
		before := stoppedSite(t, m, s, startRequest("start", "site"))
		putBack(t, m, true, runner, gateway)
		spec := before.Spec
		spec.StartArgv = []string{"python3", "app.py", "--verbose"}
		// One that needs what an older platform has not is refused as ever.
		other := spec
		other.Env = []EnvVar{{Name: "MODE", Value: "demo"}}
		_, err := m.Execute(ctx, s, Request{Action: "restart", OperationID: "newer", ServiceID: before.ServiceID, Replacement: &other})
		requireCode(t, err, "FEATURE_UNAVAILABLE")
		if r, _ := m.current(before.ServiceID); r.State != "stopped" || r.Generation != before.Generation {
			t.Fatalf("%+v", r)
		}
		if _, err = m.Execute(ctx, s, Request{Action: "restart", OperationID: "again", ServiceID: before.ServiceID, Replacement: &spec}); err != nil {
			t.Fatal(err)
		}
		if r := waitGeneration(t, m, before.ServiceID, 2); contractRecord(r) || r.LeaseID != before.LeaseID || len(r.Spec.StartArgv) != 3 || r.SpecDigest != specDigest(r.Spec) {
			t.Fatalf("%+v", r)
		}
	})
	t.Run("carried out by a run", func(t *testing.T) {
		m, s, _, runner, gateway := peerFixture(t)
		before := stoppedSite(t, m, s, startRequest("start", "site"))
		putBack(t, m, true, runner, gateway)
		run, err := m.Deploy(ctx, s, DeployOrder{OperationID: "again", ServiceID: before.ServiceID, Spec: before.Spec})
		if err != nil {
			t.Fatal(err)
		}
		if done := waitRun(t, m, s, run.ID, runOver); done.State != RunSucceeded {
			t.Fatalf("%+v %+v", done, done.Error)
		}
		if r, _ := m.current(before.ServiceID); contractRecord(r) || r.LeaseID != before.LeaseID || r.Generation != 2 {
			t.Fatalf("%+v", r)
		}
		runner.mu.Lock()
		defer runner.mu.Unlock()
		if len(runner.refused) != 0 {
			t.Fatal(runner.refused)
		}
	})
	t.Run("its lease ran out", func(t *testing.T) {
		m, s, _, runner, gateway := peerFixture(t)
		before := stoppedSite(t, m, s, startRequest("start", "site"))
		editRecord(t, m, before.ServiceID, func(r *Record) { r.LeaseExpiresAt = time.Now().Add(-time.Second) })
		putBack(t, m, true, runner, gateway)
		_, err := m.Execute(ctx, s, Request{Action: "restart", OperationID: "again", ServiceID: before.ServiceID})
		requireCode(t, err, "LEASE_EXPIRED")
	})
	t.Run("the account has no room", func(t *testing.T) {
		m, s, _, runner, gateway := peerFixture(t)
		before := stoppedSite(t, m, s, startRequest("start", "site"))
		putBack(t, m, true, runner, gateway)
		policy := DefaultPolicy()
		policy.MaxPerSession = 1
		if _, err := m.UpdateSettings(ctx, policy); err != nil {
			t.Fatal(err)
		}
		startReady(t, m, s, startRequest("other", "other"))
		_, err := m.Execute(ctx, s, Request{Action: "restart", OperationID: "again", ServiceID: before.ServiceID})
		requireCode(t, err, "QUOTA_EXCEEDED")
		if r, _ := m.current(before.ServiceID); r.State != "stopped" || r.Generation != before.Generation {
			t.Fatalf("%+v", r)
		}
	})
	t.Run("it does not start there either", func(t *testing.T) {
		m, s, inner, runner, gateway := peerFixture(t)
		before := stoppedSite(t, m, s, startRequest("start", "site"))
		putBack(t, m, true, runner, gateway)
		inner.set(func(c *capabilityRunner) { c.status[before.ServiceID] = RuntimeStatus{Exists: true, ExitCode: 1} })
		if _, err := m.Execute(ctx, s, Request{Action: "restart", OperationID: "again", ServiceID: before.ServiceID}); err != nil {
			t.Fatal(err)
		}
		if r := waitManager(t, m, s, before.ServiceID, "failed"); r.Generation != 2 || r.LastError == nil || r.LastError.Code != "SERVICE_EXITED" {
			t.Fatalf("%+v", r)
		}
		if _, status, opError := settledOp(t, m, s, before.ServiceID); status != "failed" || opError == nil {
			t.Fatalf("%s %+v", status, opError)
		}
	})
	t.Run("the host is restarted before it starts", func(t *testing.T) {
		m, s, _, runner, gateway := peerFixture(t)
		before := stoppedSite(t, m, s, startRequest("start", "site"))
		putBack(t, m, true, runner, gateway)
		options := m.options
		// The order is kept, and its start does not get its turn any more.
		m.mu.Lock()
		turn := m.serviceLockLocked(before.ServiceID)
		m.mu.Unlock()
		turn.Lock()
		if _, err := m.Execute(ctx, s, Request{Action: "restart", OperationID: "again", ServiceID: before.ServiceID}); err != nil {
			turn.Unlock()
			t.Fatal(err)
		}
		closed := make(chan error, 1)
		go func() { closed <- m.Close() }()
		time.Sleep(20 * time.Millisecond)
		turn.Unlock()
		if err := <-closed; err != nil {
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
		r := waitCurrent(t, next, before.ServiceID, func(r Record) bool { return !active(r.State) })
		if r.State != "interrupted" || contractRecord(r) || r.LeaseID != before.LeaseID {
			t.Fatalf("%+v", r)
		}
		if _, err = next.Execute(ctx, s, Request{Action: "restart", OperationID: "once-more", ServiceID: before.ServiceID}); err != nil {
			t.Fatal(err)
		}
		waitGeneration(t, next, before.ServiceID, before.Generation+2)
	})
}

// One that may still run there cannot be confirmed stopped by an older build,
// and one with anything else that is new cannot be started by one.
func TestWhatIsNotRestartedOnTheOlderNetwork(t *testing.T) {
	ctx := context.Background()
	t.Run("what runs", func(t *testing.T) {
		m, s, inner, runner, gateway := peerFixture(t)
		r := startReady(t, m, s, startRequest("start", "site"))
		putBack(t, m, true, runner, gateway)
		_, err := m.Execute(ctx, s, Request{Action: "restart", OperationID: "again", ServiceID: r.ServiceID})
		requireCode(t, err, "FEATURE_UNAVAILABLE")
		if current, _ := m.current(r.ServiceID); current.Generation != 1 || !active(current.State) || current.Runtime.Network != NetworkLoopback || current.ControlID != r.ControlID {
			t.Fatalf("%+v", current)
		}
		inner.mu.Lock()
		defer inner.mu.Unlock()
		if _, alive := inner.instances[r.ServiceID]; !alive || inner.starts != 1 {
			t.Fatal("it was disturbed")
		}
	})
	t.Run("what was not confirmed stopped", func(t *testing.T) {
		m, s, inner, runner, gateway := peerFixture(t)
		r := startReady(t, m, s, startRequest("start", "site"))
		inner.mu.Lock()
		inner.stopFailure = true
		inner.mu.Unlock()
		if _, err := m.Execute(ctx, s, Request{Action: "stop", OperationID: "stop", ServiceID: r.ServiceID}); err != nil {
			t.Fatal(err)
		}
		waitCurrent(t, m, r.ServiceID, func(r Record) bool {
			return r.State == "stopping" && r.LastError != nil && r.LastError.Code == "STOP_UNCONFIRMED"
		})
		putBack(t, m, true, runner, gateway)
		_, err := m.Execute(ctx, s, Request{Action: "restart", OperationID: "again", ServiceID: r.ServiceID})
		requireCode(t, err, "FEATURE_UNAVAILABLE")
		if current, _ := m.current(r.ServiceID); current.Generation != 1 || current.State != "stopping" {
			t.Fatalf("%+v", current)
		}
	})
	for name, change := range map[string]func(*Record){
		"a version":          func(r *Record) { r.Spec.Version = "3.11" },
		"build steps":        func(r *Record) { r.Spec.Build = []BuildStep{{Toolchain: "python", Argv: []string{"true"}}} },
		"test steps":         func(r *Record) { r.Spec.Test = []BuildStep{{Toolchain: "python", Argv: []string{"true"}}} },
		"a result's files":   func(r *Record) { r.Spec.Artifact = &ArtifactSpec{Include: []string{"."}} },
		"variables":          func(r *Record) { r.Spec.Env = []EnvVar{{Name: "A", Value: "b"}} },
		"secrets":            func(r *Record) { r.Spec.Secrets = []string{"TOKEN"} },
		"a wait of its own":  func(r *Record) { r.Spec.StartTimeoutSeconds = 90 },
		"a result":           func(r *Record) { r.Artifact = &ArtifactRef{Digest: "sha256:" + strings.Repeat("a", 64)} },
		"a limit of threads": func(r *Record) { r.Runtime.PidsLimit = 256 },
		"being brought back": func(r *Record) { r.Runtime.Restart = RestartOnFailure },
	} {
		t.Run(name, func(t *testing.T) {
			m, s, _, runner, gateway := peerFixture(t)
			before := stoppedSite(t, m, s, startRequest("start", "site"))
			record := editRecord(t, m, before.ServiceID, change)
			putBack(t, m, true, runner, gateway)
			_, err := m.Execute(ctx, s, Request{Action: "restart", OperationID: "again", ServiceID: before.ServiceID})
			requireCode(t, err, "FEATURE_UNAVAILABLE")
			if r, _ := m.current(before.ServiceID); r.State != "stopped" || r.Generation != before.Generation || r.Revision != record.Revision {
				t.Fatalf("%+v", r)
			}
		})
	}
	t.Run("a standing service", func(t *testing.T) {
		m, s, _, runner, gateway := peerFixture(t)
		unit := unitScope(s, "wu_api")
		r := startReady(t, m, unit, startRequest("start", "api"))
		if _, err := m.Execute(ctx, unit, Request{Action: "stop", OperationID: "stop", ServiceID: r.ServiceID}); err != nil {
			t.Fatal(err)
		}
		waitManager(t, m, unit, r.ServiceID, "stopped")
		putBack(t, m, true, runner, gateway)
		_, err := m.Execute(ctx, unit, Request{Action: "restart", OperationID: "again", ServiceID: r.ServiceID})
		requireCode(t, err, "FEATURE_UNAVAILABLE")
	})
	// On an upgraded platform a stopped website is restarted as it always was:
	// both peers confirm first that nothing of it is left.
	t.Run("on an upgraded platform", func(t *testing.T) {
		m, s, _, runner, gateway := peerFixture(t)
		before := stoppedSite(t, m, s, startRequest("start", "site"))
		putBack(t, m, false, runner, gateway)
		receipt, err := m.Execute(ctx, s, Request{Action: "restart", OperationID: "again", ServiceID: before.ServiceID})
		if err != nil || decodeRecord(t, receipt).State != "stopping" {
			t.Fatalf("%s %v", receipt, err)
		}
		if r := waitGeneration(t, m, before.ServiceID, 2); r.Runtime.Network != NetworkLoopback {
			t.Fatalf("%+v", r)
		}
		runner.mu.Lock()
		defer runner.mu.Unlock()
		if len(runner.calls) == 0 || runner.calls[0] != "stop 1" {
			t.Fatalf("%v", runner.calls)
		}
	})
}
