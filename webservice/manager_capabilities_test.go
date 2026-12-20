package webservice

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

// capabilityRunner is a runner that keeps a profile registry. A nil caps with
// notFound set answers the way an older runner does behind a newer client.
type capabilityRunner struct {
	*memoryRunner
	cmu      sync.Mutex
	caps     Capabilities
	notFound bool
	failing  error
	legacy   []string
	asked    int
	launches []Launch
	status   map[string]RuntimeStatus
	// onStart runs inside Start, before the manager first inspects the runtime.
	onStart func(Launch)
}

func (r *capabilityRunner) Capabilities(context.Context) (Capabilities, error) {
	r.cmu.Lock()
	defer r.cmu.Unlock()
	r.asked++
	if r.notFound {
		return Capabilities{}, Fail("NOT_FOUND", "unknown runner operation")
	}
	if r.failing != nil {
		return Capabilities{}, r.failing
	}
	return r.caps, nil
}

func (r *capabilityRunner) Profiles(context.Context) ([]string, error) {
	r.cmu.Lock()
	defer r.cmu.Unlock()
	if r.legacy == nil {
		return []string{"python-web"}, nil
	}
	return append([]string(nil), r.legacy...), nil
}

func (r *capabilityRunner) Start(ctx context.Context, l Launch) (Instance, error) {
	r.cmu.Lock()
	r.launches = append(r.launches, l)
	hook := r.onStart
	r.cmu.Unlock()
	if hook != nil {
		hook(l)
	}
	return r.memoryRunner.Start(ctx, l)
}

// Inspect reports what the memory runner knows, overlaid with whatever a test
// set for this service (restarts, a give-up, an exit reason).
func (r *capabilityRunner) Inspect(ctx context.Context, rec Record) (RuntimeStatus, error) {
	state, err := r.memoryRunner.Inspect(ctx, rec)
	r.cmu.Lock()
	defer r.cmu.Unlock()
	if override, ok := r.status[rec.ServiceID]; ok && err == nil {
		override.Instance = state.Instance
		return override, nil
	}
	return state, err
}

func (r *capabilityRunner) set(change func(*capabilityRunner)) {
	r.cmu.Lock()
	defer r.cmu.Unlock()
	change(r)
}

func (r *capabilityRunner) lastLaunch(t *testing.T) Launch {
	t.Helper()
	r.cmu.Lock()
	defer r.cmu.Unlock()
	if len(r.launches) == 0 {
		t.Fatal("nothing was launched")
	}
	return r.launches[len(r.launches)-1]
}

type capabilityGateway struct {
	*memoryGateway
	cmu     sync.Mutex
	caps    GatewayCapabilities
	failing error
	asked   int
}

func (g *capabilityGateway) Capabilities(context.Context) (GatewayCapabilities, error) {
	g.cmu.Lock()
	defer g.cmu.Unlock()
	g.asked++
	if g.failing != nil {
		return GatewayCapabilities{}, g.failing
	}
	return g.caps, nil
}

func (g *capabilityGateway) set(change func(*capabilityGateway)) {
	g.cmu.Lock()
	defer g.cmu.Unlock()
	change(g)
}

const testPool = "10.213.0.0/16"

func contractCapabilities() Capabilities {
	return Capabilities{
		Profiles: []ProfileInfo{
			{Profile: "python-web", Version: "3.11", Run: true, RunCommands: []string{"python", "python3"}},
			{Profile: "node-web", Version: "24", Run: true, RunCommands: []string{"node"}},
			{Profile: "java-web", Version: "17", Run: true, Build: true, RunCommands: []string{"java"}, PortEnv: []string{"SERVER_PORT"}, DefaultPids: 384},
			{Profile: "java-web", Version: "21", Run: true, RunCommands: []string{"java"}, PortEnv: []string{"SERVER_PORT"}, DefaultPids: 384},
			{Profile: "go-web", Version: "1.26", Run: false, Reason: "run image sha256:feed is not present on the runner"},
		},
		Features:    []string{FeatureLoopbackNetwork, FeatureSecretsFile, FeatureRestartLoop, FeatureUsage},
		WebsitePool: testPool,
	}
}

// contractFixture is a manager whose runner and gateway both speak the Web 服务
// contract and agree on the website pool, after one Preflight.
func contractFixture(t *testing.T, tweak ...func(*Options)) (*Manager, Scope, *capabilityRunner, *capabilityGateway) {
	t.Helper()
	old, scope, runner, gateway := managerFixture(t)
	_ = old.Close()
	o := old.options
	caps := &capabilityRunner{memoryRunner: runner, caps: contractCapabilities(), status: map[string]RuntimeStatus{}}
	gate := &capabilityGateway{memoryGateway: gateway, caps: GatewayCapabilities{WebsitePool: testPool, DropsWebsitePeers: true}}
	o.Runner, o.Gateway = caps, gate
	for _, change := range tweak {
		change(&o)
	}
	m, err := NewManager(o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.Close() })
	if err := m.Preflight(context.Background()); err != nil {
		t.Fatal(err)
	}
	return m, scope, caps, gate
}

// startReady starts a service and returns once its start has finished. The
// record says "ready" a moment before the start operation completes (the route
// is published once more in between), and a test that changes what the gateway
// answers must not race that last step.
func startReady(t *testing.T, m *Manager, s Scope, q Request) Record {
	t.Helper()
	b, err := m.Execute(context.Background(), s, q)
	if err != nil {
		t.Fatal(err)
	}
	id := decodeRecord(t, b).ServiceID
	waitManager(t, m, s, id, "ready")
	deadline := time.Now().Add(3 * time.Second)
	for {
		status, err := m.Execute(context.Background(), s, Request{Action: "status", ServiceID: id})
		var receipt struct {
			Operation string `json:"operation_status"`
		}
		if err == nil && json.Unmarshal(status, &receipt) == nil && receipt.Operation == "completed" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the start never completed: %s %v", status, err)
		}
		time.Sleep(2 * time.Millisecond)
	}
	r, _ := m.current(id)
	return r
}

// A runner and a gateway that know nothing about capabilities are today's
// deployment: the view is the old profile list and a start sends exactly the
// record it sent before.
func TestPreflightWithoutCapabilitiesChangesNothing(t *testing.T) {
	m, s, runner, _ := managerFixture(t)
	if err := m.Preflight(context.Background()); err != nil {
		t.Fatal(err)
	}
	view := m.Capabilities()
	if view.Negotiated || view.Loopback || len(view.Features) != 0 || !reflect.DeepEqual(view.Available(), []string{"python-web"}) {
		t.Fatalf("a runner without capabilities gained features: %+v", view)
	}
	if !reflect.DeepEqual(m.Profiles(), []string{"python-web"}) {
		t.Fatalf("profiles: %v", m.Profiles())
	}
	r := startReady(t, m, s, startRequest("start", "site"))
	want := Spec{Name: "site", ProjectRoot: "app", Profile: "python-web", StartArgv: []string{"python3", "app.py"}, HealthPath: "/", LeaseSeconds: 7200}
	if !reflect.DeepEqual(r.Spec, want) || r.Runtime != DefaultPolicy().Runtime() || r.Unit != "" || r.Artifact != nil {
		t.Fatalf("legacy start changed its record: %+v", r)
	}
	runner.mu.Lock()
	sent := runner.instances[r.ServiceID]
	runner.mu.Unlock()
	if sent.Runtime != DefaultPolicy().Runtime() || sent.SpecDigest != specDigest(want) {
		t.Fatalf("legacy start sent a different record: %+v", sent)
	}
	wire, _ := json.Marshal(sent)
	for _, field := range []string{`"version"`, `"env"`, `"secrets"`, `"start_timeout_seconds"`, `"pids_limit"`, `"network"`, `"restart"`, `"unit"`, `"artifact"`} {
		if strings.Contains(string(wire), field) {
			t.Fatalf("legacy record carries %s: %s", field, wire)
		}
	}
	// Everything the contract adds is refused with a reason rather than sent to
	// peers that would reject the record.
	for name, change := range map[string]func(*Request){
		"version": func(q *Request) { q.Version = "3.11" },
		"env":     func(q *Request) { q.Env = []EnvVar{{Name: "APP_MODE", Value: "demo"}} },
		"secrets": func(q *Request) { q.Secrets = []string{"API_TOKEN"} },
		"timeout": func(q *Request) { q.StartTimeoutSeconds = 120 },
		"inline":  func(q *Request) { q.StartArgv = []string{"python3", "app.py", "--port={{PORT}}"} },
	} {
		q := startRequest("new-"+name, "new-"+name)
		change(&q)
		_, err := m.Execute(context.Background(), s, q)
		if name == "inline" {
			requireCode(t, err, "INVALID_ARGUMENT")
			continue
		}
		requireCode(t, err, "FEATURE_UNAVAILABLE")
	}
	unit := s
	unit.Unit, unit.Session = "wu_1", "unit:wu_1"
	_, err := m.Execute(context.Background(), unit, startRequest("unit", "standing"))
	requireCode(t, err, "FEATURE_UNAVAILABLE")
}

func TestPreflightMergesRunnerAndGatewayCapabilities(t *testing.T) {
	m, s, runner, gateway := contractFixture(t)
	view := m.Capabilities()
	if !view.Negotiated || !view.Loopback || view.WebsitePool != testPool {
		t.Fatalf("contract not negotiated: %+v", view)
	}
	if !reflect.DeepEqual(view.Available(), []string{"python-web", "node-web", "java-web"}) || !reflect.DeepEqual(m.Profiles(), view.Available()) {
		t.Fatalf("available profiles: %v", view.Available())
	}
	if !reflect.DeepEqual(view.Versions("java-web"), []string{"17", "21"}) || len(view.Versions("go-web")) != 0 {
		t.Fatalf("versions: %v %v", view.Versions("java-web"), view.Versions("go-web"))
	}
	if !view.Has(FeatureRestartLoop) || view.Has(FeatureBuild) {
		t.Fatalf("features: %v", view.Features)
	}
	if row, ok := view.Profile("java-web", ""); !ok || row.Version != "17" || row.DefaultPids != 384 {
		t.Fatalf("default version is not the first runnable row: %+v", row)
	}
	// The unusable row stays visible to an administrator with its reason.
	missing := false
	for _, row := range view.Profiles {
		if row.Profile == "go-web" && !row.Run && strings.Contains(row.Reason, "sha256:feed") {
			missing = true
		}
	}
	if !missing {
		t.Fatalf("unavailable row or its reason was dropped: %+v", view.Profiles)
	}
	q := startRequest("go", "go")
	q.Profile, q.StartArgv = "go-web", []string{"./server"}
	_, err := m.Execute(context.Background(), s, q)
	requireCode(t, err, "PROFILE_UNAVAILABLE")
	if e := asError(err); !strings.Contains(e.Message, "sha256:feed") || !reflect.DeepEqual(e.Details["available"], []string{"python-web", "node-web", "java-web"}) {
		t.Fatalf("unavailable profile does not say what is missing: %+v", e)
	}
	q = startRequest("ruby", "ruby")
	q.Profile = "ruby-web"
	_, err = m.Execute(context.Background(), s, q)
	requireCode(t, err, "PROFILE_UNAVAILABLE")
	q = startRequest("java22", "java22")
	q.Profile, q.Version, q.StartArgv = "java-web", "22", []string{"java", "-jar", "app.jar"}
	_, err = m.Execute(context.Background(), s, q)
	requireCode(t, err, "PROFILE_UNAVAILABLE")
	if e := asError(err); !reflect.DeepEqual(e.Details["versions"], []string{"17", "21"}) {
		t.Fatalf("wrong version does not list the usable ones: %+v", e)
	}
	// The contract is asked again by every preflight.
	runner.set(func(r *capabilityRunner) { r.caps.Profiles[4].Run, r.caps.Profiles[4].Reason = true, "" })
	if err = m.Preflight(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(m.Profiles(), []string{"python-web", "node-web", "java-web", "go-web"}) {
		t.Fatalf("preflight did not refresh the view: %v", m.Profiles())
	}
	runner.cmu.Lock()
	asked := runner.asked
	runner.cmu.Unlock()
	gateway.cmu.Lock()
	gatewayAsked := gateway.asked
	gateway.cmu.Unlock()
	if asked < 2 || gatewayAsked < 2 {
		t.Fatalf("capabilities asked runner=%d gateway=%d times", asked, gatewayAsked)
	}
}

// The loopback layout needs all three: the runner offers it, the gateway drops
// connections from the website pool, and both name the same pool.
func TestLoopbackLayoutNeedsRunnerGatewayAndTheSamePool(t *testing.T) {
	for _, tc := range []struct {
		name     string
		runner   func(*capabilityRunner)
		gateway  func(*capabilityGateway)
		loopback bool
		reason   string
	}{
		{name: "agreed", loopback: true},
		{name: "same pool written differently", gateway: func(g *capabilityGateway) { g.caps.WebsitePool = "10.213.7.9/16" }, loopback: true},
		{name: "runner lacks the layout", runner: func(r *capabilityRunner) { r.caps.Features = []string{FeatureRestartLoop} }, reason: "runner"},
		{name: "gateway keeps website peers", gateway: func(g *capabilityGateway) { g.caps.DropsWebsitePeers = false }, reason: "gateway"},
		{name: "pools differ", gateway: func(g *capabilityGateway) { g.caps.WebsitePool = "10.214.0.0/16" }, reason: "10.214.0.0/16"},
		{name: "runner has no pool", runner: func(r *capabilityRunner) { r.caps.WebsitePool = "" }, reason: "pool"},
		{name: "gateway pool is not a network", gateway: func(g *capabilityGateway) { g.caps.WebsitePool = "website" }, reason: "website"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, s, runner, gateway := contractFixture(t)
			if tc.runner != nil {
				runner.set(tc.runner)
			}
			if tc.gateway != nil {
				gateway.set(tc.gateway)
			}
			if err := m.Preflight(context.Background()); err != nil {
				t.Fatal(err)
			}
			view := m.Capabilities()
			if view.Loopback != tc.loopback || !strings.Contains(view.LoopbackReason, tc.reason) || tc.loopback && view.LoopbackReason != "" {
				t.Fatalf("loopback=%v reason=%q", view.Loopback, view.LoopbackReason)
			}
			r := startReady(t, m, s, startRequest("start", "site"))
			want := NetworkLegacy
			if tc.loopback {
				want = NetworkLoopback
			}
			if r.Runtime.Network != want || runner.lastLaunch(t).Record.Runtime.Network != want {
				t.Fatalf("network layout = %q, want %q", r.Runtime.Network, want)
			}
		})
	}
}

// A generation that is already running keeps its layout; only the next one is
// decided by the view at that moment.
func TestCapabilityChangeLeavesRunningGenerationAlone(t *testing.T) {
	m, s, runner, gateway := contractFixture(t)
	gateway.set(func(g *capabilityGateway) { g.caps.DropsWebsitePeers = false })
	if err := m.Preflight(context.Background()); err != nil {
		t.Fatal(err)
	}
	first := startReady(t, m, s, startRequest("start", "site"))
	if first.Runtime.Network != NetworkLegacy {
		t.Fatalf("started on %q before the gateway was ready", first.Runtime.Network)
	}
	gateway.set(func(g *capabilityGateway) { g.caps.DropsWebsitePeers = true })
	if err := m.Preflight(context.Background()); err != nil {
		t.Fatal(err)
	}
	time.Sleep(60 * time.Millisecond) // several health rounds
	current, _ := m.current(first.ServiceID)
	if current.Generation != first.Generation || current.Runtime != first.Runtime || current.State != "ready" {
		t.Fatalf("a capability change touched the running generation: %+v", current)
	}
	runner.mu.Lock()
	starts := runner.starts
	runner.mu.Unlock()
	if starts != 1 {
		t.Fatalf("starts=%d", starts)
	}
	if _, err := m.Execute(context.Background(), s, Request{Action: "restart", OperationID: "restart", ServiceID: first.ServiceID}); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		current, _ = m.current(first.ServiceID)
		if current.Generation == first.Generation+1 && current.State == "ready" {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if current.Generation != first.Generation+1 || current.Runtime.Network != NetworkLoopback {
		t.Fatalf("the next generation did not move to the loopback layout: %+v", current)
	}
}

// One old peer is enough to keep every new field off the wire: an older runner
// or gateway decodes records strictly and would reject them.
func TestOneOldPeerKeepsTheContractOff(t *testing.T) {
	t.Run("old gateway", func(t *testing.T) {
		old, s, base, gateway := managerFixture(t)
		_ = old.Close()
		o := old.options
		runner := &capabilityRunner{memoryRunner: base, caps: contractCapabilities()}
		o.Runner, o.Gateway = runner, gateway // a gateway with no Capabilities method
		m, err := NewManager(o)
		if err != nil {
			t.Fatal(err)
		}
		defer m.Close()
		if err = m.Preflight(context.Background()); err != nil {
			t.Fatal(err)
		}
		view := m.Capabilities()
		if view.Negotiated || view.Loopback || len(view.Features) != 0 {
			t.Fatalf("contract on with an old gateway: %+v", view)
		}
		// java-web needs a process limit the old gateway cannot be told about.
		if !reflect.DeepEqual(view.Available(), []string{"python-web", "node-web"}) {
			t.Fatalf("offered a profile that needs the contract: %v", view.Available())
		}
		r := startReady(t, m, s, startRequest("start", "site"))
		if r.Runtime != DefaultPolicy().Runtime() {
			t.Fatalf("new runtime field sent past an old gateway: %+v", r.Runtime)
		}
		q := startRequest("env", "env")
		q.Env = []EnvVar{{Name: "A", Value: "b"}}
		_, err = m.Execute(context.Background(), s, q)
		requireCode(t, err, "FEATURE_UNAVAILABLE")
	})
	t.Run("old runner behind a new client", func(t *testing.T) {
		old, s, base, gateway := managerFixture(t)
		_ = old.Close()
		o := old.options
		runner := &capabilityRunner{memoryRunner: base, notFound: true, legacy: []string{"python-web", "node-web"}}
		o.Runner, o.Gateway = runner, &capabilityGateway{memoryGateway: gateway, caps: GatewayCapabilities{WebsitePool: testPool, DropsWebsitePeers: true}}
		m, err := NewManager(o)
		if err != nil {
			t.Fatal(err)
		}
		defer m.Close()
		if err = m.Preflight(context.Background()); err != nil {
			t.Fatal(err)
		}
		view := m.Capabilities()
		if view.Negotiated || view.Loopback || !reflect.DeepEqual(view.Available(), []string{"python-web", "node-web"}) {
			t.Fatalf("an old runner was not read through its profile list: %+v", view)
		}
		r := startReady(t, m, s, startRequest("start", "site"))
		if r.Runtime != DefaultPolicy().Runtime() {
			t.Fatalf("new runtime field sent to an old runner: %+v", r.Runtime)
		}
	})
}

// The view follows a peer that is replaced while the host keeps running.
func TestCapabilitiesAreRefreshedWithoutAnotherPreflight(t *testing.T) {
	m, _, _, gateway := contractFixture(t, func(o *Options) { o.CapabilityInterval = 10 * time.Millisecond })
	if !m.Capabilities().Loopback {
		t.Fatal("fixture did not negotiate the loopback layout")
	}
	gateway.set(func(g *capabilityGateway) { g.caps.WebsitePool = "10.99.0.0/16" })
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && m.Capabilities().Loopback {
		time.Sleep(5 * time.Millisecond)
	}
	if m.Capabilities().Loopback {
		t.Fatal("a changed gateway pool was never noticed")
	}
	// A transient failure keeps the last view; only "no such operation" means
	// the peer is an older build.
	gateway.set(func(g *capabilityGateway) { g.caps.WebsitePool = testPool })
	for time.Now().Before(deadline) && !m.Capabilities().Loopback {
		time.Sleep(5 * time.Millisecond)
	}
	gateway.set(func(g *capabilityGateway) {
		g.failing = Fail("GATEWAY_UNAVAILABLE", "private gateway connection unavailable")
	})
	time.Sleep(60 * time.Millisecond)
	if !m.Capabilities().Loopback {
		t.Fatal("one failed refresh dropped the negotiated view")
	}
}

// A service that uses contract fields cannot be handed to an older peer. When
// the platform loses the contract, restarting it is refused up front: stopping
// the old generation could not be confirmed, and the service would be left
// neither running nor stopped.
func TestContractServiceIsNotRestartedOnceThePlatformLosesTheContract(t *testing.T) {
	m, s, runner, gateway := contractFixture(t)
	q := startRequest("env", "svc")
	q.Env = []EnvVar{{Name: "APP_MODE", Value: "demo"}}
	withEnv := startReady(t, m, s, q)
	gateway.set(func(g *capabilityGateway) { g.failing = Fail("INVALID_REQUEST", "unknown control action") })
	if err := m.Preflight(context.Background()); err != nil {
		t.Fatal(err)
	}
	if m.Capabilities().Negotiated {
		t.Fatal("a gateway that no longer knows capabilities is still counted as negotiated")
	}
	_, err := m.Execute(context.Background(), s, Request{Action: "restart", OperationID: "restart", ServiceID: withEnv.ServiceID})
	requireCode(t, err, "FEATURE_UNAVAILABLE")
	_, err = m.SetServiceConfig(context.Background(), s, withEnv.ServiceID, ServiceConfig{MemoryMiB: 1024})
	if err != nil {
		t.Fatal(err)
	}
	if current, _ := m.current(withEnv.ServiceID); current.State != "ready" || current.Generation != withEnv.Generation {
		t.Fatalf("the running generation was disturbed: %+v", current)
	}
	runner.mu.Lock()
	starts := runner.starts
	runner.mu.Unlock()
	if starts != 1 {
		t.Fatalf("starts=%d", starts)
	}
	// A change of the platform defaults reports it instead of stopping it.
	policy := DefaultPolicy()
	policy.InternalPort = 9090
	saved, err := m.UpdateSettings(context.Background(), policy)
	if err != nil || len(saved.Restarted) != 1 || saved.Restarted[0].State != "failed" || saved.Restarted[0].Error == nil || saved.Restarted[0].Error.Code != "FEATURE_UNAVAILABLE" {
		t.Fatalf("a settings save on a platform without the contract: %+v %v", saved, err)
	}
	if current, _ := m.current(withEnv.ServiceID); current.State != "ready" || current.Generation != withEnv.Generation {
		t.Fatalf("a settings save disturbed the running generation: %+v", current)
	}
	policy.InternalPort = 8080
	if _, err = m.UpdateSettings(context.Background(), policy); err != nil {
		t.Fatal(err)
	}
	// It comes back once the platform does.
	gateway.set(func(g *capabilityGateway) { g.failing = nil })
	if err = m.Preflight(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err = m.Execute(context.Background(), s, Request{Action: "restart", OperationID: "restart-again", ServiceID: withEnv.ServiceID}); err != nil {
		t.Fatal(err)
	}
	if again := waitGeneration(t, m, withEnv.ServiceID, withEnv.Generation+1); again.Runtime.MemoryMiB != 1024 {
		t.Fatalf("restart after the platform came back: %+v", again.Runtime)
	}
}

type routeRefusingGateway struct {
	*capabilityGateway
	rmu    sync.Mutex
	refuse map[string]bool
	// once is refused until the host has taken note of a refusal: not every
	// call is one whose answer it looks at.
	once string
}

func (g *routeRefusingGateway) Apply(ctx context.Context, r Record) error {
	g.rmu.Lock()
	if g.once == r.ServiceID && r.State == "reconciling" {
		g.once = ""
	}
	refused := g.refuse[r.ServiceID] || g.once == r.ServiceID
	g.rmu.Unlock()
	if refused {
		return Fail("INVALID_ROUTE", "upstream is outside the website pool")
	}
	return g.capabilityGateway.Apply(ctx, r)
}

// When the website pool is changed, a generation that still has an address in
// the old one can never be routed again. It is stopped with the reason instead
// of being reconciled for ever; a website on the old layout keeps the old
// behaviour.
func TestLoopbackGenerationTheGatewayRefusesIsStopped(t *testing.T) {
	var refusing *routeRefusingGateway
	m, s, _, _ := contractFixture(t, func(o *Options) {
		refusing = &routeRefusingGateway{capabilityGateway: o.Gateway.(*capabilityGateway), refuse: map[string]bool{}}
		o.Gateway = refusing
	})
	moved := startReady(t, m, s, startRequest("moved", "moved"))
	if moved.Runtime.Network != NetworkLoopback {
		t.Fatalf("fixture did not use the loopback layout: %+v", moved.Runtime)
	}
	// One refusal may be a momentary reading: the service is retried.
	refusing.rmu.Lock()
	refusing.once = moved.ServiceID
	refusing.rmu.Unlock()
	// It is not ready only until the next round, which a test that polls may
	// not see; the route offered again in that round says so.
	waitTold(t, "that the route is offered again", func() bool {
		refusing.rmu.Lock()
		defer refusing.rmu.Unlock()
		return refusing.once == ""
	})
	if again := waitManager(t, m, s, moved.ServiceID, "ready"); again.Generation != moved.Generation {
		t.Fatalf("one refused route cost the service its generation: %+v", again)
	}
	refusing.rmu.Lock()
	refusing.refuse[moved.ServiceID] = true
	refusing.rmu.Unlock()
	failed := waitManager(t, m, s, moved.ServiceID, "failed")
	if failed.LastError == nil || failed.LastError.Code != "INVALID_ROUTE" || !strings.Contains(failed.LastError.Message, "pool") {
		t.Fatalf("a generation the gateway refuses: %+v", failed.LastError)
	}
	// Started again, it gets an address in the pool that is in use now.
	refusing.rmu.Lock()
	delete(refusing.refuse, moved.ServiceID)
	refusing.rmu.Unlock()
	if _, err := m.Execute(context.Background(), s, startRequest("again", "moved")); err != nil {
		t.Fatal(err)
	}
	waitGeneration(t, m, moved.ServiceID, moved.Generation+1)

	// The old layout: refused routes are retried, as they always were.
	refusing.capabilityGateway.set(func(g *capabilityGateway) { g.caps.DropsWebsitePeers = false })
	if err := m.Preflight(context.Background()); err != nil {
		t.Fatal(err)
	}
	plain := startReady(t, m, s, startRequest("plain", "plain"))
	if plain.Runtime.Network != NetworkLegacy {
		t.Fatalf("expected the old layout: %+v", plain.Runtime)
	}
	refusing.rmu.Lock()
	refusing.refuse[plain.ServiceID] = true
	refusing.rmu.Unlock()
	waitManager(t, m, s, plain.ServiceID, "reconciling")
	time.Sleep(60 * time.Millisecond)
	if r, _ := m.current(plain.ServiceID); r.State != "reconciling" {
		t.Fatalf("a website on the old layout was stopped for a refused route: %+v", r)
	}
}

// Losing or regaining control of the gateway is the moment its capabilities may
// have changed (it was replaced): the view is asked again at once, not at the
// next interval.
func TestCapabilitiesAreAskedAgainAfterGatewayControlChanges(t *testing.T) {
	m, _, _, gateway := contractFixture(t, func(o *Options) { o.CapabilityInterval = time.Hour })
	gateway.set(func(g *capabilityGateway) { g.caps.DropsWebsitePeers = false })
	time.Sleep(40 * time.Millisecond)
	if !m.Capabilities().Loopback {
		t.Fatal("the view was refreshed before its interval without a reason")
	}
	m.invalidateGrantCache() // what every gateway control failure does
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && m.Capabilities().Loopback {
		time.Sleep(5 * time.Millisecond)
	}
	if m.Capabilities().Loopback {
		t.Fatal("a gateway control change did not bring the capabilities up to date")
	}
}
