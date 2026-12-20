package webunit

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/yosukeno/pogo/webservice"
)

// Services is the part of the website manager a unit is run through.
type Services interface {
	Execute(context.Context, webservice.Scope, webservice.Request) (json.RawMessage, error)
	Deploy(context.Context, webservice.Scope, webservice.DeployOrder) (webservice.BuildRun, error)
	ActivateResult(context.Context, webservice.Scope, webservice.ActivateOrder) (webservice.BuildRun, error)
	Build(context.Context, webservice.Scope, webservice.BuildOrder) (webservice.BuildRun, error)
	HoldResults(ctx context.Context, scope webservice.Scope, id string, digests []string) ([]string, error)
	AdoptService(ctx context.Context, scope webservice.Scope, id, unit string) (json.RawMessage, error)
	DeleteService(ctx context.Context, scope webservice.Scope, id string) error
	ServiceConfig(scope webservice.Scope, id string) (webservice.ServiceConfigState, error)
	Runtime(scope webservice.Scope, id string) (webservice.RuntimeReport, error)
	UsageHistory(scope webservice.Scope, id string, since int64) (webservice.UsageHistory, error)
	UsageBrief(scope webservice.Scope, id string) (*webservice.UsageBrief, error)
	Settings() webservice.SettingsState
	Capabilities() webservice.CapabilityView
	BuildRun(scope webservice.Scope, build string) (webservice.BuildRun, error)
	BuildRuns(scope webservice.Scope, id string) ([]webservice.BuildRun, error)
	BuildRunLogs(ctx context.Context, scope webservice.Scope, build string, step int, cursor string, limit int) (webservice.LogPage, error)
	CancelBuildRun(ctx context.Context, scope webservice.Scope, build string) (webservice.BuildRun, error)
	WaitBuildRun(ctx context.Context, scope webservice.Scope, build string, wait time.Duration) (webservice.BuildRun, error)
	ReadResult(ctx context.Context, scope webservice.Scope, id, digest string) (io.ReadCloser, error)
	DataBackups(ctx context.Context, scope webservice.Scope, id string) ([]webservice.DataBackup, error)
	BackupData(ctx context.Context, scope webservice.Scope, id, operation string) (webservice.DataBackup, error)
	ReceiveDataBackup(ctx context.Context, scope webservice.Scope, id, operation string, content io.Reader) (webservice.DataBackup, error)
	ReadDataBackup(ctx context.Context, scope webservice.Scope, id, backup string) (io.ReadCloser, error)
	DeleteDataBackup(ctx context.Context, scope webservice.Scope, id, backup string) error
	RestoreData(ctx context.Context, scope webservice.Scope, order webservice.RestoreOrder) (webservice.DataRestore, error)
	LastDataRestore(ctx context.Context, scope webservice.Scope, id string) (webservice.DataRestore, bool, error)
	Subscribe(func(webservice.Record)) (cancel func())
	SubscribeBuildRuns(func(webservice.BuildRunEvent)) (cancel func())
}

var _ Services = (*webservice.Manager)(nil)

// Host runs the units of a store through a website manager. What changes what
// a unit runs is done one thing at a time per unit; what comes of it (a
// version that answers or does not, one the manager went back from, a deletion
// that went through) is noticed from the manager's changes, and after a restart
// of the process from what it has on record.
type Host struct {
	*Store
	services     Services
	locks        unitLocks
	orders       unitLocks // of Agents, by conversation and operation
	copies       unitLocks // shared working copies, by absolute workspace
	previewLocks unitLocks // lifecycle changes for one working copy
	previewWake  chan struct{}
	ctx          context.Context
	cancel       context.CancelFunc
	wg           sync.WaitGroup
	stop         func()

	mu        sync.Mutex
	seen      map[string]string        // the last state looked at, by unit
	held      map[string]string        // the results the manager was last asked to keep, by unit
	waiting   map[string]chan struct{} // closed when a request is decided, by request
	queue     []string                 // units to look at
	queued    map[string]bool
	again     map[string]bool // units to look at again in a moment
	signal    chan struct{}
	events    []Event
	eventSig  chan struct{}
	listeners map[int]func(Event)
	nextID    int
	// The previews an Agent started, by ID, for the service's page to say
	// whose they are (agent_preview.go). A restart forgets them.
	agentStarts map[string]agentStart
	shownRuns   map[string]time.Time // runs an Agent was shown the end of (wake.go)
	waking      atomic.Bool          // Agents are asked about their services (wake.go)
}

// Event says that something about a unit changed. Record is the service's
// record when that is what changed; it is private, and goes through
// webservice.PublicRecord before it leaves the host. Run is the build run of
// the service that changed, Notice what the owner is to be told.
type Event struct {
	Unit   string
	Owner  string
	Agent  string
	Record *webservice.Record
	Run    *webservice.BuildRun
	Notice *Notice
	// Wake asks the Agent on the unit to look into what became of it.
	Wake *Wake
}

var hosts sync.Map // *webservice.Manager → *Host, or unserved

// unserved is in the place of a host whose store could not be opened.
type unserved struct{}

// Unserved notes that a manager's units are there and cannot be reached: their
// store could not be opened.
func Unserved(manager *webservice.Manager) { hosts.Store(manager, unserved{}) }

// Missing reports that. Whatever must not leave them behind waits until they
// can be reached.
func Missing(manager *webservice.Manager) bool {
	if manager == nil {
		return false
	}
	h, _ := hosts.Load(manager)
	_, missing := h.(unserved)
	return missing
}

// Serve runs a store's units through a manager. The manager's secrets are to
// come from the store (Options.Secrets or SetSecretSource).
func Serve(manager *webservice.Manager, store *Store) *Host {
	h := newHost(store, manager)
	hosts.Store(manager, h)
	return h
}

// Of is the host of a manager's units, nil when it has none.
func Of(manager *webservice.Manager) *Host {
	if manager == nil {
		return nil
	}
	h, _ := hosts.Load(manager)
	host, _ := h.(*Host)
	return host
}

func newHost(store *Store, services Services) *Host {
	h := &Host{Store: store, services: services, seen: map[string]string{}, held: map[string]string{}, waiting: map[string]chan struct{}{}, queued: map[string]bool{}, again: map[string]bool{}, signal: make(chan struct{}, 1), eventSig: make(chan struct{}, 1), listeners: map[int]func(Event){}}
	h.ctx, h.cancel = context.WithCancel(context.Background())
	records, runs := services.Subscribe(h.recordChanged), services.SubscribeBuildRuns(h.runChanged)
	h.stop = func() { records(); runs() }
	h.reconcile()
	h.previewWake = make(chan struct{}, 1)
	h.wg.Add(3)
	go h.watchPreviews()
	go h.work()
	go h.deliver()
	return h
}

// Close stops noticing changes and closes the store. The manager is to be
// closed first: it still asks for secrets until then.
func (h *Host) Close() error {
	h.stop()
	h.cancel()
	h.wg.Wait()
	hosts.Range(func(key, value any) bool {
		if value == h {
			hosts.Delete(key)
		}
		return true
	})
	return h.Store.Close()
}

// Subscribe adds a listener for changes of units. It is called from a
// goroutine of the host's own, one event at a time.
func (h *Host) Subscribe(listener func(Event)) (cancel func()) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.nextID++
	id := h.nextID
	h.listeners[id] = listener
	wakeUp(h.eventSig)
	return func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		delete(h.listeners, id)
	}
}

// ---- noticing ----

// recordChanged is called by the manager from wherever a record changed, so it
// only writes down what there is to look at.
func (h *Host) recordChanged(r webservice.Record) {
	if r.Unit == "" {
		return
	}
	mark := fmt.Sprintf("%d %s %s %s", r.Generation, r.State, r.Phase, r.TerminalTarget)
	if r.LastError != nil {
		mark += " " + r.LastError.Code
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.tellLocked(Event{Unit: r.Unit, Owner: r.Owner, Record: &r})
	if h.seen[r.Unit] != mark {
		h.seen[r.Unit] = mark
		h.lookLocked(r.Unit)
	}
}

// runChanged is called for every step of every build run. Only the end of one
// may have changed what there is to look at: a build that failed leaves the
// record of the service that went on running as it was.
func (h *Host) runChanged(e webservice.BuildRunEvent) {
	if e.Unit == "" {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.tellLocked(Event{Unit: e.Unit, Owner: e.Owner, Run: &e.Run})
	if e.Run.Over() {
		h.lookLocked(e.Unit)
	}
}

// tellLocked queues an event for the listeners.
func (h *Host) tellLocked(e Event) {
	if len(h.events) < 4096 || e.Notice != nil || e.Wake != nil {
		h.events = append(h.events, e)
		wakeUp(h.eventSig)
	}
}

func wakeUp(signal chan struct{}) {
	select {
	case signal <- struct{}{}:
	default:
	}
}

func (h *Host) lookLocked(unit string) {
	if !h.queued[unit] {
		h.queued[unit] = true
		h.queue = append(h.queue, unit)
		wakeUp(h.signal)
	}
}

// lookAt has a unit looked at soon.
func (h *Host) lookAt(unit string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.lookLocked(unit)
}

// changed tells the listeners that a unit changed other than in its record or
// its builds.
func (h *Host) changed(u Unit) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.tellLocked(Event{Unit: u.ID, Owner: u.Owner, Agent: u.Agent})
}

func (h *Host) deliver() {
	defer h.wg.Done()
	for {
		select {
		case <-h.ctx.Done():
			return
		case <-h.eventSig:
		}
		for {
			h.mu.Lock()
			if len(h.listeners) == 0 {
				// The process has only begun. What is told once waits until there is
				// somebody to tell; whoever listens later looks at everything else.
				h.events = slices.DeleteFunc(h.events, func(e Event) bool { return e.Notice == nil })
			}
			if len(h.events) == 0 || len(h.listeners) == 0 {
				h.mu.Unlock()
				break
			}
			event := h.events[0]
			h.events = h.events[1:]
			listeners := make([]func(Event), 0, len(h.listeners))
			for _, listener := range h.listeners {
				listeners = append(listeners, listener)
			}
			h.mu.Unlock()
			if event.Record != nil || event.Run != nil {
				u, err := h.byID(h.ctx, event.Unit)
				if err != nil || u.Owner != event.Owner {
					continue
				}
				event.Agent = u.Agent
			}
			for _, listener := range listeners {
				listener(event)
			}
		}
	}
}

func (h *Host) work() {
	defer h.wg.Done()
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-h.ctx.Done():
			return
		case <-h.signal:
		case <-ticker.C:
			h.review()
		}
		for h.ctx.Err() == nil {
			h.mu.Lock()
			if len(h.queue) == 0 {
				h.mu.Unlock()
				break
			}
			unit := h.queue[0]
			h.queue = h.queue[1:]
			delete(h.queued, unit)
			h.mu.Unlock()
			h.look(h.ctx, unit)
		}
	}
}

// review looks at every unit something is under way with, in case a change
// went unnoticed, and at directories that may be left over.
func (h *Host) review() {
	units, err := h.list(h.ctx, "SELECT "+unitColumns+" FROM units WHERE activation<>'' OR state=?", UnitDeleting)
	if err != nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, u := range units {
		h.lookLocked(u.ID)
	}
	for _, id := range h.workUnits() {
		h.lookLocked(id)
	}
}

// reconcile finishes what the previous process was in the middle of.
func (h *Host) reconcile() {
	ctx, cancel := context.WithTimeout(h.ctx, time.Minute)
	defer cancel()
	units, err := h.list(ctx, "SELECT "+unitColumns+" FROM units")
	if err != nil {
		return
	}
	known := map[string]bool{}
	for _, u := range units {
		known[u.ID] = true
		if u.State == UnitKeeping || u.Service == "" {
			found := h.find(ctx, u)
			switch {
			case u.State == UnitKeeping && found == "":
				// The website never became this unit's.
				_ = h.remove(ctx, u, "")
				continue
			case u.State == UnitKeeping:
				u, _ = h.update(ctx, u.ID, func(u *Unit) error { u.State, u.Service = UnitActive, found; return nil })
			case found != "":
				// Started, and the process ended before that was written down.
				u, _ = h.update(ctx, u.ID, func(u *Unit) error { u.Service = found; return nil })
			}
		}
		if u.Service != "" || u.Activation != nil || u.State == UnitDeleting {
			h.lookAt(u.ID)
		}
	}
	for _, id := range h.workUnits() {
		if !known[id] {
			h.dropWork(id)
			continue
		}
		h.lookAt(id)
	}
}

// find is the ID of the service a unit has, as the manager knows it.
func (h *Host) find(ctx context.Context, u Unit) string {
	raw, err := h.services.Execute(ctx, h.scope(u), webservice.Request{Action: "list"})
	if err != nil {
		return ""
	}
	var list struct {
		Services []webservice.Record `json:"services"`
	}
	if json.Unmarshal(raw, &list) != nil {
		return ""
	}
	for _, r := range list.Services {
		if r.Unit == u.ID && (u.Service == "" || r.ServiceID == u.Service) {
			return r.ServiceID
		}
	}
	return ""
}

// ---- what the manager says ----

// scope is how a unit's service is reached. Only an order that reads source
// needs a directory besides.
func (h *Host) scope(u Unit) webservice.Scope {
	return webservice.Scope{Owner: u.Owner, Session: u.Session, Unit: u.ID}
}

// status is a service's record with the outcome of its latest operation.
type status struct {
	webservice.Record
	LatestOperation string            `json:"operation_id"`
	OperationStatus string            `json:"operation_status"`
	OperationError  *webservice.Error `json:"operation_error"`
	raw             json.RawMessage
}

// The states a service that is not running ends in.
var ended = []string{"stopped", "failed", "interrupted", "expired"}

func (s *status) running() bool { return s != nil && !slices.Contains(ended, s.State) }

// finishing reports that the order a service is under is not over, though the
// service is where that order leaves it: a restore that started it again is
// over just after that. The end of the order changes nothing of the record, so
// nothing has the unit looked at for it.
func (s *status) finishing() bool {
	return (s.OperationStatus == "accepted" || s.OperationStatus == "running") && s.Phase == "" && (s.State == "ready" || slices.Contains(ended, s.State))
}

// busy reports that a directory may still be read for this service: it is
// being stopped for its next generation, or that one is being prepared.
func (s *status) busy() bool {
	return s != nil && (s.State == "stopping" || s.State == "preparing" || s.OperationStatus == "accepted" || s.OperationStatus == "running")
}

// status is the manager's answer about a unit's service, nil when it has none.
func (h *Host) status(ctx context.Context, u Unit) (*status, error) {
	if u.Service == "" {
		return nil, nil
	}
	raw, err := h.services.Execute(ctx, h.scope(u), webservice.Request{Action: "status", ServiceID: u.Service})
	var refused *webservice.Error
	if errors.As(err, &refused) && refused.Code == CodeNotFound {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	s := &status{raw: raw}
	if err = json.Unmarshal(raw, s); err != nil {
		return nil, err
	}
	return s, nil
}

// run is the build run that carries an order out, nil when none does.
func (h *Host) run(u Unit, operation string) *webservice.BuildRun {
	if u.Service == "" {
		return nil
	}
	runs, err := h.services.BuildRuns(h.scope(u), u.Service)
	if err != nil {
		return nil
	}
	for i := range runs {
		if runs[i].OperationID == operation {
			return &runs[i]
		}
	}
	return nil
}

// reading reports that the source of a service may still be read: it is being
// stopped for its next generation, that one is being prepared, or a build may
// ask for it (again, when the host was restarted meanwhile).
func (h *Host) reading(u Unit, st *status) bool {
	if st == nil {
		return false
	}
	if st.busy() {
		return true
	}
	runs, err := h.services.BuildRuns(h.scope(u), u.Service)
	return err != nil || slices.ContainsFunc(runs, func(run webservice.BuildRun) bool { return !run.Over() })
}

// versionRunning is the version a service's generation runs: the one it was
// started with. A generation the manager started of its own accord, to go back
// to what last worked, runs the version its build result was made of.
func (h *Host) versionRunning(ctx context.Context, u Unit, st *status) int {
	number, err := h.versionOf(ctx, u.ID, st.Generation)
	if err != nil || number > 0 || st.Artifact == nil {
		return number
	}
	if number, err = h.versionWithResult(ctx, u.ID, st.Artifact.Digest, u.Current); err == nil && number > 0 {
		_ = h.recordStart(ctx, u.ID, st.Generation, number, h.now())
	}
	return number
}

// ---- starting ----

// wanted is the version a unit is to run: one that is being put into use, else
// the one in use.
func (u Unit) wanted() int {
	if u.Activation != nil {
		return u.Activation.Version
	}
	return u.Current
}

// owned reads a unit that something is to be done with.
func (h *Host) owned(ctx context.Context, owner, id string) (Unit, error) {
	u, err := h.unit(ctx, owner, id)
	if err == nil && u.State == UnitDeleting {
		err = fail(CodeUnitDeleting, "this service is being deleted")
	}
	return u, err
}

// turn is owned with the unit's lock.
func (h *Host) turn(ctx context.Context, owner, id string) (Unit, func(), error) {
	if _, err := h.owned(ctx, owner, id); err != nil {
		return Unit{}, nil, err
	}
	unlock, err := h.locks.lock(ctx, id)
	if err != nil {
		return Unit{}, nil, err
	}
	u, err := h.owned(ctx, owner, id)
	if err != nil {
		unlock()
		return Unit{}, nil, err
	}
	return u, unlock, nil
}

// spec is what a version is started with: its manifest, with the unit's own
// variables over it and the secrets it has. kept is set for one that is started
// from its result.
func (h *Host) spec(ctx context.Context, u Unit, m Manifest, kept bool) (webservice.Spec, error) {
	secrets, err := h.secrets(ctx, u)
	if err != nil {
		return webservice.Spec{}, err
	}
	spec := h.sourceSpec(u, m, kept)
	spec.Secrets = m.secretNames()
	for _, secret := range secrets {
		if !slices.Contains(spec.Secrets, secret.Name) {
			spec.Secrets = append(spec.Secrets, secret.Name)
		}
	}
	for _, v := range h.variables(u, m, spec.Secrets) {
		spec.Env = append(spec.Env, webservice.EnvVar{Name: v.Name, Value: v.Value})
	}
	return spec, nil
}

// sourceSpec describes only what accompanies a source tree. Previews and
// working-copy builds never consult the running service's settings or secrets.
func (h *Host) sourceSpec(u Unit, m Manifest, kept bool) webservice.Spec {
	ceiling := h.services.Settings().Limits.MaxStartTimeoutSeconds
	spec := webservice.Spec{
		Name: u.Slot, DisplayName: u.Name, ProjectRoot: ".", Profile: m.Profile, Version: m.Version,
		StartArgv: slices.Clone(m.Start), HealthPath: m.Health, StartTimeoutSeconds: min(m.StartTimeoutSeconds, ceiling),
	}
	switch {
	case len(m.Build) > 0:
		spec.Build, spec.Test, spec.Artifact = m.Build, m.Test, m.Artifact
	case kept || h.services.Capabilities().SourceArtifacts():
		spec.Artifact = m.Artifact // which of the source it runs from
	}
	return spec
}

// portNames are the names a kind of service gets its port in besides PORT.
func (h *Host) portNames(m Manifest) []string {
	row, _ := h.services.Capabilities().Profile(m.Profile, m.Version)
	return row.PortEnv
}

// Variable is a plain variable a service is started with.
type Variable struct {
	Name  string `json:"name"`
	Value string `json:"value"`
	// Own is set for a value the unit sets itself, over the manifest's if that
	// has one, which is Manifest then.
	Own      bool    `json:"own"`
	Manifest *string `json:"manifest,omitempty"`
}

// variables are the plain variables of a version of a unit, by name.
func (h *Host) variables(u Unit, m Manifest, secrets []string) []Variable {
	ports := h.portNames(m)
	byName := map[string]Variable{}
	for _, v := range m.Env {
		if !v.Secret {
			value := v.Value
			byName[v.Name] = Variable{Name: v.Name, Value: v.Value, Manifest: &value}
		}
	}
	for name, value := range u.Config.Env {
		v := byName[name]
		v.Name, v.Value, v.Own = name, value, true
		byName[name] = v
	}
	out := []Variable{}
	for name, v := range byName {
		if !slices.Contains(secrets, name) && !reservedEnv(name) && !slices.Contains(ports, name) {
			out = append(out, v)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// fromResult reports that a version is started from the result that was made of
// it, so that nothing has to be built. A service whose lifetime is over (an
// administrator may bound it) is started anew.
func (h *Host) fromResult(v Version, st *status) bool {
	return st != nil && v.Result != nil && h.now().Before(st.LeaseExpiresAt) && h.services.Capabilities().Has(webservice.FeatureArtifactLaunch)
}

// startable is why a version cannot be started on this platform now, or nil. It
// is what the manager would answer, said before anything is started.
func (h *Host) startable(v Version, st *status) error {
	if h.fromResult(v, st) {
		return usable(v.Manifest, h.services.Capabilities())
	}
	return runnable(v.Manifest, h.services.Capabilities())
}

// launched is a version that was asked to run, as a generation.
type launched struct {
	unit       Unit
	version    int
	operation  string
	generation int
}

// launch deploys a version: it starts the unit's service with it, or puts it in
// the place of the one that runs. The caller has the unit's lock. announce is
// called with the generation that will run before it is asked for.
func (h *Host) launch(ctx context.Context, u Unit, v Version, tree Tree, operation string, announce func(operation string, generation int) error) (launched, error) {
	st, err := h.status(ctx, u)
	if err != nil {
		return launched{}, err
	}
	kept := h.fromResult(v, st)
	if err = h.startable(v, st); err != nil {
		return launched{}, err
	}
	spec, err := h.spec(ctx, u, v.Manifest, kept)
	if err != nil {
		return launched{}, err
	}
	config, _ := h.settings(u, v.Manifest)
	out := launched{unit: u, version: v.Number, operation: operation, generation: 1}
	service := ""
	if st != nil {
		out.generation = st.Generation + 1
		if h.now().Before(st.LeaseExpiresAt) {
			service = u.Service
		}
	}
	if err = announce(out.operation, out.generation); err != nil {
		return launched{}, err
	}
	if err = h.recordStart(ctx, u.ID, out.generation, v.Number, h.now()); err != nil {
		return launched{}, err
	}
	var run webservice.BuildRun
	scope := h.scope(u)
	if kept {
		run, err = h.services.ActivateResult(ctx, scope, webservice.ActivateOrder{OperationID: out.operation, ServiceID: service, Artifact: *v.Result, Spec: &spec, Config: &config})
		if code := codeOf(err); code == webservice.CodeArtifactInvalid {
			// It is not there any more.
			if err = h.forgetResult(ctx, u.ID, v.Result.Digest); err != nil {
				return launched{}, err
			}
			if spec, err = h.spec(ctx, u, v.Manifest, false); err != nil {
				return launched{}, err
			}
		} else if err != nil {
			return launched{}, err
		}
	}
	if run.ID == "" {
		if scope.Workspace, err = h.materialize(ctx, u.ID, tree); err != nil {
			return launched{}, err
		}
		if run, err = h.services.Deploy(ctx, scope, webservice.DeployOrder{OperationID: out.operation, ServiceID: service, Spec: spec, Config: &config}); err != nil {
			h.removeDir(u.ID, scope.Workspace)
			return launched{}, err
		}
	}
	// From here on the service is there, whatever becomes of the request.
	ctx = context.WithoutCancel(ctx)
	if u.Service != run.ServiceID {
		if u, err = h.update(ctx, u.ID, func(u *Unit) error { u.Service = run.ServiceID; return nil }); err != nil {
			return launched{}, err
		}
	}
	if out.unit = u; out.generation != run.Generation {
		out.generation = run.Generation
		if err = errors.Join(h.recordStart(ctx, u.ID, out.generation, v.Number, h.now()), announce(out.operation, out.generation)); err != nil {
			return launched{}, err
		}
	}
	return out, h.recordRun(ctx, u.ID, run.ID, v.Number, readsSource(run))
}

// readsSource reports that a run has the runner do something with the source
// before it starts the service.
func readsSource(run webservice.BuildRun) bool {
	return slices.ContainsFunc(run.Steps, func(step webservice.BuildRunStep) bool { return step.Kind == webservice.StepSource })
}

// steady waits for a service that is being stopped to be stopped: the manager
// takes no order for it before.
func (h *Host) steady(ctx context.Context, u Unit) error {
	deadline := time.Now().Add(30 * time.Second)
	for {
		st, err := h.status(ctx, u)
		if err != nil || st == nil || st.State != "stopping" || time.Now().After(deadline) {
			return err
		}
		if st.Phase == webservice.PhaseRestoring {
			return &webservice.Error{Code: "SERVICE_NOT_READY", Message: "this service's data is being put back; try again when that is over", Retryable: true}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// begin puts a version into use. The caller has the unit's lock. Why it could
// not is kept with the unit as well as returned.
func (h *Host) begin(ctx context.Context, u Unit, number int, by string) (Unit, error) {
	return h.beginOperation(ctx, u, number, by, randomID("unit-"))
}

func (h *Host) beginOperation(ctx context.Context, u Unit, number int, by, operation string) (Unit, error) {
	before := u.Activation
	started, err := h.tryBegin(ctx, u, number, by, operation)
	after := context.WithoutCancel(ctx)
	if err != nil {
		if u, updateErr := h.update(after, u.ID, func(u *Unit) error {
			u.Activation = before
			if ctx.Err() == nil { // whoever asked is still there to be told
				u.Failure = asError(err)
			}
			return nil
		}); updateErr == nil {
			h.changed(u)
		}
		return u, err
	}
	if u, err = h.update(after, u.ID, func(u *Unit) error { u.Failure = nil; return nil }); err == nil {
		err = h.record(after, u.Owner, u.ID, by, "activate", strconv.Itoa(started.version))
	}
	h.lookAt(u.ID)
	h.changed(u)
	return u, err
}

func (h *Host) tryBegin(ctx context.Context, u Unit, number int, by, operation string) (launched, error) {
	// Whole until it is the one being put into use, which keeps it so.
	if number > 0 {
		release, err := h.pin(ctx, u.ID, number)
		if err != nil {
			return launched{}, err
		}
		defer release()
	}
	v, tree, err := h.source(ctx, u, number)
	if err != nil {
		return launched{}, err
	}
	if u.Service == "" {
		// Started once, and that could not be written down: it is still there.
		if found := h.find(ctx, u); found != "" {
			if u, err = h.update(ctx, u.ID, func(u *Unit) error { u.Service = found; return nil }); err != nil {
				return launched{}, err
			}
		}
	}
	st, err := h.status(ctx, u)
	if err == nil {
		err = h.startable(v, st)
	}
	if err == nil {
		err = h.steady(ctx, u)
	}
	if err != nil {
		return launched{}, err
	}
	return h.launch(ctx, u, v, tree, operation, func(operation string, generation int) error {
		_, err := h.updateTx(context.WithoutCancel(ctx), u.ID, func(tx *sql.Tx, u *Unit) error {
			// Its files were let go of before it was pinned: nothing of it is started.
			var whole int
			if err := tx.QueryRow("SELECT count(*) FROM versions WHERE unit=? AND number=?", u.ID, v.Number).Scan(&whole); err != nil || whole == 0 {
				return errors.Join(err, fail(CodeVersionRecordOnly, "only the record of "+v.Label+" is kept: its files were let go just now"))
			}
			u.Activation = &Activation{Version: v.Number, Operation: operation, Starting: generation, At: h.now().UTC(), By: by}
			return nil
		})
		return err
	})
}

// Activate puts a version into use, or goes back to one: the service that is
// running is stopped and started with that version. One with build steps is
// built first, while the service goes on running. Whether a version that does
// not answer is taken back is the manager's to decide.
func (h *Host) Activate(ctx context.Context, owner, id string, number int, by string) (Unit, error) {
	u, unlock, err := h.turn(ctx, owner, id)
	if err != nil {
		return Unit{}, err
	}
	defer unlock()
	if number < 1 {
		return Unit{}, fail(CodeNotFound, "version not found")
	}
	if _, err = h.whole(ctx, u, number); err != nil {
		return Unit{}, err
	}
	if u, err = h.begin(ctx, u, number, by); err != nil {
		return u, err
	}
	return u, h.decided(context.WithoutCancel(ctx), u)
}

// decided decides the requests that the version being put into use decides.
func (h *Host) decided(ctx context.Context, u Unit) error {
	a, run := u.Activation, ""
	if a == nil {
		return nil
	}
	if b := h.run(u, a.Operation); b != nil {
		run = b.ID
	}
	decided, err := h.requestsSettled(ctx, u, a.Version, run, a.By)
	h.tellDecided(decided...)
	return err
}

// Start starts a service that is not running, with the version in use.
func (h *Host) Start(ctx context.Context, owner, id, by string) (Unit, error) {
	u, unlock, err := h.turn(ctx, owner, id)
	if err != nil {
		return Unit{}, err
	}
	defer unlock()
	st, err := h.status(ctx, u)
	if err != nil {
		return Unit{}, err
	}
	if st.running() && st.State != "stopping" {
		return u, nil
	}
	return h.begin(ctx, u, u.wanted(), by)
}

// Restart starts a service again with the version in use, running or not.
func (h *Host) Restart(ctx context.Context, owner, id, by string) (Unit, error) {
	u, unlock, err := h.turn(ctx, owner, id)
	if err != nil {
		return Unit{}, err
	}
	defer unlock()
	return h.begin(ctx, u, u.wanted(), by)
}

// Stop stops a service. It stays stopped until it is started again.
func (h *Host) Stop(ctx context.Context, owner, id, by string) (Unit, error) {
	u, unlock, err := h.turn(ctx, owner, id)
	if err != nil {
		return Unit{}, err
	}
	defer unlock()
	st, err := h.status(ctx, u)
	if err != nil || !st.running() {
		return u, err
	}
	// A version that was being put into use is the one to start next, unless it
	// did not answer and the manager is going back from it.
	next := u.wanted()
	if a := u.Activation; a != nil {
		if run := h.run(u, a.Operation); run != nil && run.Rollback != nil {
			next = u.Current
		}
	}
	if _, err = h.services.Execute(ctx, h.scope(u), webservice.Request{Action: "stop", OperationID: randomID("unit-"), ServiceID: u.Service}); err != nil {
		return Unit{}, err
	}
	u, err = h.update(context.WithoutCancel(ctx), u.ID, func(u *Unit) error {
		u.Current = next
		u.Activation, u.Failure = nil, nil
		return nil
	})
	if err == nil {
		err = h.record(context.WithoutCancel(ctx), u.Owner, u.ID, by, "stop", "")
	}
	h.changed(u)
	return u, err
}

// Open is the service's address. It stays the same until its owner asks for
// another one.
func (h *Host) Open(ctx context.Context, owner, id string) (json.RawMessage, error) {
	u, err := h.owned(ctx, owner, id)
	if err != nil {
		return nil, err
	}
	st, err := h.status(ctx, u)
	if err != nil {
		return nil, err
	}
	if st == nil {
		return nil, fail("SERVICE_NOT_READY", "the service is not running")
	}
	// The manager writes down an operation for each address it gives. Asking
	// again under the same name is the same operation, so a page that asks
	// often adds one a day. One that failed, or whose grant is over, cannot be
	// asked again.
	operation := fmt.Sprintf("open-%s-%d-%s", st.LeaseID, st.Generation, h.now().UTC().Format("20060102"))
	raw, err := h.services.Execute(ctx, h.scope(u), webservice.Request{Action: "open", OperationID: operation, ServiceID: u.Service})
	var grant struct {
		PreviewURL string `json:"preview_url"`
	}
	var refused *webservice.Error
	if err == nil && json.Unmarshal(raw, &grant) == nil && grant.PreviewURL != "" || err != nil && !(errors.As(err, &refused) && (refused.Code == "GRANT_EXPIRED" || refused.Code == "OPERATION_RESULT_EXPIRED")) {
		return raw, err
	}
	return h.services.Execute(ctx, h.scope(u), webservice.Request{Action: "open", OperationID: randomID("open-"), ServiceID: u.Service})
}

// ---- what came of it ----

// look takes note of where a unit's service has got to.
func (h *Host) look(ctx context.Context, id string) {
	unlock, err := h.locks.lock(ctx, id)
	if err != nil {
		return
	}
	defer unlock()
	u, err := h.byID(ctx, id)
	if err != nil {
		var gone *webservice.Error
		if errors.As(err, &gone) && gone.Code == CodeNotFound {
			h.dropWork(id)
		}
		return
	}
	if u.State == UnitKeeping {
		return
	}
	if u.State == UnitDeleting {
		h.finishDelete(ctx, u)
		return
	}
	st, err := h.status(ctx, u)
	if err != nil {
		return
	}
	if st == nil {
		if u.Service != "" {
			// The service was removed with its account, or by an older host.
			if u, err = h.update(ctx, u.ID, func(u *Unit) error {
				u.Service, u.Session, u.Activation = "", "unit:"+u.ID, nil
				return nil
			}); err == nil {
				h.changed(u)
			}
		}
		h.dropWork(id)
		return
	}
	settling := u.Activation
	if u.Activation != nil {
		u = h.settle(ctx, u, st)
	} else if st.State == "ready" {
		h.answered(ctx, u, st)
	}
	if u.Activation == nil {
		if notice, ended := h.endedAs(ctx, u, st); ended {
			// What a version that was just being put into use ended as is the end
			// of the run that did that.
			build := ""
			if settling != nil {
				if run := h.run(u, settling.Operation); run != nil {
					build = run.ID
				}
			}
			h.tell(ctx, u, st.Generation, notice, build)
		}
	}
	if st.State == "ready" && st.OperationStatus != "accepted" && st.OperationStatus != "running" && h.services.Settings().Limits.MaxServiceLeaseSeconds == 0 && st.LeaseExpiresAt.Sub(h.now()) < endless {
		// Kept while it was stopped, it still had its conversation's lease when
		// it was started. A standing service does not expire.
		_, _ = h.services.Execute(ctx, h.scope(u), webservice.Request{Action: "renew", OperationID: randomID("unit-"), ServiceID: u.Service, Spec: webservice.Spec{LeaseSeconds: webservice.MaxLeaseSeconds}})
	}
	if st, err = h.status(ctx, u); err == nil && !h.reading(u, st) {
		h.dropWork(id)
	} else if err == nil && u.Activation == nil && st.finishing() && h.hasWork(id) {
		h.lookAgain(id)
	}
	h.hold(ctx, u)
}

// lookAgainAfter is how soon a unit is looked at again whose order is not over.
const lookAgainAfter = time.Second

// lookAgain has a unit looked at again in a moment: once, however often that is
// asked for meanwhile.
func (h *Host) lookAgain(unit string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.again[unit] || h.ctx.Err() != nil {
		return
	}
	h.again[unit] = true
	time.AfterFunc(lookAgainAfter, func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		delete(h.again, unit)
		h.lookLocked(unit)
	})
}

// hold has the manager keep the build results that a version is gone back to
// with, and takes those it does not keep from their versions.
func (h *Host) hold(ctx context.Context, u Unit) {
	digests, err := h.Results(ctx, u.Owner, u.ID)
	if err != nil {
		return
	}
	mark := u.Service + " " + strings.Join(digests, " ")
	h.mu.Lock()
	known := h.held[u.ID] == mark
	h.mu.Unlock()
	if known {
		return
	}
	kept, err := h.services.HoldResults(ctx, h.scope(u), u.Service, digests)
	if err != nil {
		return
	}
	gone, err := h.keepResults(ctx, u.ID, kept)
	if err != nil {
		return
	}
	if gone {
		digests = slices.DeleteFunc(digests, func(digest string) bool { return !slices.Contains(kept, digest) })
		mark = u.Service + " " + strings.Join(digests, " ")
		h.changed(u)
	}
	h.mu.Lock()
	h.held[u.ID] = mark
	h.mu.Unlock()
}

// answered records that the version a service runs answered its health check.
func (h *Host) answered(ctx context.Context, u Unit, st *status) {
	number := h.versionRunning(ctx, u, st)
	if number == 0 {
		return
	}
	news := h.worked(ctx, u, number, st)
	if u.Current != number {
		// The manager started it, without an order of this unit's.
		_, err := h.update(ctx, u.ID, func(u *Unit) error { u.Current = number; return nil })
		news = err == nil || news
	}
	if news {
		h.changed(u)
	}
}

// worked records that a version answered, and the build result it ran as. It
// reports whether either was news.
func (h *Host) worked(ctx context.Context, u Unit, number int, st *status) bool {
	v, err := h.version(ctx, u.ID, number)
	if err != nil {
		return false
	}
	news := false
	if v.Outcome == nil || v.Outcome.State != "ready" {
		news = h.setOutcome(ctx, u.ID, number, &Outcome{State: "ready", At: h.now().UTC()}) == nil
	}
	if st.Artifact != nil && (v.Result == nil || *v.Result != *st.Artifact) {
		news = h.SetResult(ctx, u.Owner, u.ID, number, st.Artifact) == nil || news
	}
	return news
}

// settle decides what became of a version that is being put into use, and
// returns the unit as it is then.
func (h *Host) settle(ctx context.Context, u Unit, st *status) Unit {
	a, run := u.Activation, h.run(u, u.Activation.Operation)
	h.decided(ctx, u) // if the process that put it into use did not get to it
	if run != nil && !run.Over() {
		return u // it is being built or started, or the manager is going back from it
	}
	if run != nil {
		_ = h.setRunToolchains(ctx, u.ID, run.ID, run.Toolchains)
	}
	if run != nil && run.Generation > 0 {
		// It was started once it was built, as the generation that came next then.
		a.Starting = run.Generation
		at, _ := startOf(run)
		if at.IsZero() {
			at = a.At
		}
		if h.recordStart(ctx, u.ID, a.Starting, a.Version, at) != nil {
			return u
		}
	}
	// Why the order failed, if the manager says that it did.
	var failure *webservice.Error
	switch {
	case run != nil && run.State != webservice.RunSucceeded:
		failure = run.Error
	case run == nil && st.LatestOperation == a.Operation && (st.OperationStatus == "failed" || st.OperationStatus == "cancelled"):
		failure = st.OperationError
	}
	now := h.now().UTC()
	failed := func(why *webservice.Error) *Outcome {
		out := &Outcome{State: "failed", At: now, Error: why, WaitedSeconds: now.Sub(a.At).Seconds()}
		if run != nil {
			out.BuildID, out.Excerpt = run.ID, run.Excerpt
			out.WaitedSeconds, out.DownSeconds = waited(run)
		}
		return out
	}
	finish := func(change func(*Unit)) {
		settled, err := h.update(ctx, u.ID, func(u *Unit) error {
			u.Activation = nil
			change(u)
			return nil
		})
		if err == nil {
			u = settled
			h.changed(u)
		}
	}
	switch {
	case st.Generation > a.Starting:
		// Something else was started since. Of its own accord the manager only
		// goes back to what last worked, from a version that did not.
		number := h.versionRunning(ctx, u, st)
		if failure != nil {
			outcome := failed(failure)
			if st.running() {
				outcome.State, outcome.Restored = "rolled-back", number
				build := ""
				if run != nil {
					build = run.ID
				}
				h.tell(ctx, u, a.Starting, Notice{Kind: NoticeRolledBack, Version: a.Version, Restored: number, Reason: failure}, build)
			}
			_ = h.setOutcome(ctx, u.ID, a.Version, outcome)
		}
		finish(func(u *Unit) {
			if number > 0 {
				u.Current = number
			}
			u.Failure = failure
		})
	case st.Generation == a.Starting && st.State == "ready":
		h.worked(ctx, u, a.Version, st)
		finish(func(u *Unit) { u.Current = a.Version })
	case st.Generation == a.Starting && st.State == "stopped":
		finish(func(u *Unit) { u.Current = a.Version })
	case st.Generation == a.Starting && !st.running():
		// It did not start. The version before stays the one in use if it had
		// answered, for the owner to start again.
		if st.LastError != nil {
			failure = st.LastError
		} else if failure == nil {
			failure = fail("START_FAILED", "the service did not start")
		}
		_ = h.setOutcome(ctx, u.ID, a.Version, failed(failure))
		before, err := h.version(ctx, u.ID, u.Current)
		answered := err == nil && !before.ReadyAt.IsZero()
		finish(func(u *Unit) {
			if !answered {
				u.Current = a.Version
			}
			u.Failure = failure
		})
	case st.Generation < a.Starting && failure != nil:
		// It was not built, or the service could not be stopped for it.
		notUsed := false
		if from, _ := startOf(run); run != nil && run.State != webservice.RunCancelled && from.IsZero() {
			notUsed = h.setOutcome(ctx, u.ID, a.Version, failed(failure)) == nil
		}
		finish(func(u *Unit) { u.Failure = failure })
		if notUsed {
			// Nobody is told: what runs is as it was. An Agent that made it is
			// asked to look into it.
			h.troubled(ctx, u, a, run.ID, failure)
		}
	case st.Generation < a.Starting && run == nil && st.State != "stopping" && st.LatestOperation != a.Operation && now.Sub(a.At) > 2*time.Minute:
		// The order never reached the manager.
		finish(func(u *Unit) { u.Failure = fail("START_FAILED", "the version was not started") })
	}
	return u
}

// startOf is when a run began to start its version and when that was over. Both
// are zero for one that did not get that far.
func startOf(run *webservice.BuildRun) (from, to time.Time) {
	if run == nil {
		return from, to
	}
	for _, step := range run.Steps {
		if step.Kind == webservice.StepStart && !step.StartedAt.IsZero() {
			return step.StartedAt, step.FinishedAt
		}
	}
	return from, to
}

// waited is how long a run's version was given to answer, and how long nothing
// did.
func waited(run *webservice.BuildRun) (waited, down float64) {
	if run.Rollback != nil {
		return run.Rollback.WaitedSeconds, run.Rollback.DownSeconds
	}
	from, to := startOf(run)
	return max(to.Sub(from).Seconds(), 0), 0
}

// ---- deleting ----

// Delete removes a service with its data, its source, all its versions and its
// secrets. What can be done at once is done before it returns; the rest is
// finished in the background, and done is false then.
func (h *Host) Delete(ctx context.Context, owner, id, by string) (done bool, err error) {
	u, err := h.unit(ctx, owner, id)
	if err != nil {
		return false, err
	}
	unlock, err := h.locks.lock(ctx, id)
	if err != nil {
		return false, err
	}
	defer unlock()
	if u.State != UnitDeleting {
		if u, err = h.update(ctx, id, func(u *Unit) error { u.State, u.Activation = UnitDeleting, nil; return nil }); err != nil {
			return false, err
		}
		if err = h.record(ctx, owner, id, by, "delete", u.Name); err != nil {
			return false, err
		}
		if pending, err := h.requests(ctx, id, RequestPending); err == nil {
			for _, r := range pending {
				h.tellDecided(r.ID) // nobody needs to decide that any more
			}
		}
		h.changed(u)
	}
	return h.finishDelete(ctx, u), nil
}

// finishDelete removes the service of a unit that is being deleted, and then
// the unit. The caller has its lock.
func (h *Host) finishDelete(ctx context.Context, u Unit) bool {
	if u.Service != "" {
		if err := h.services.DeleteService(ctx, h.scope(u), u.Service); err != nil {
			return false
		}
	}
	// The service is gone. That the unit goes with it does not depend on who
	// is still waiting.
	if err := h.remove(context.WithoutCancel(ctx), u, ""); err != nil {
		return false
	}
	h.mu.Lock()
	delete(h.seen, u.ID)
	delete(h.held, u.ID)
	h.mu.Unlock()
	h.changed(u)
	return true
}

// DeleteOwner removes everything an account keeps, when the account is deleted.
// The manager's own DeleteOwner is to be called first: it stops the services
// and lets nothing start again.
func (h *Host) DeleteOwner(ctx context.Context, owner, by string) error {
	h.dropImports(owner)
	units, err := h.units(ctx, owner, nil)
	if err != nil {
		return err
	}
	var failures []error
	for _, u := range units {
		unlock, err := h.locks.lock(ctx, u.ID)
		if err == nil {
			err = h.remove(ctx, u, by)
			unlock()
		}
		failures = append(failures, err)
	}
	if account := editorAccount(ctx, owner); account != "" {
		failures = append(failures, h.removeEditorAccount(ctx, account))
	}
	return errors.Join(failures...)
}

// Move puts a service on another Agent, one its owner reaches. Nothing else
// about it changes.
func (h *Host) Move(ctx context.Context, owner, id, agent, by string) (Unit, error) {
	u, err := h.owned(ctx, owner, id)
	if err != nil || u.Agent == agent {
		return u, err
	}
	if u, err = h.update(ctx, id, func(u *Unit) error { u.Agent = agent; return nil }); err != nil {
		return Unit{}, err
	}
	err = h.record(context.WithoutCancel(ctx), owner, id, by, "agent", agent)
	h.changed(u)
	return u, err
}

// ---- keeping a conversation's website ----

// KeepOrder names the website to keep: the conversation's scope, as the host
// bound it, and the service's ID.
type KeepOrder struct {
	Scope     webservice.Scope
	ServiceID string
	Agent     string
	Name      string // empty keeps the website's
	// Label is what its first version is called, empty for the first of the day.
	Label string
	By    string
}

// Kept is a website that became a service.
type Kept struct {
	Unit     Unit
	Warnings []Problem
	Skipped  []Skipped
}

// Keep makes a conversation's website a standing service. The container, the
// data and the address stay as they are and nothing is restarted. Its source,
// as the conversation's directory has it now, becomes version 1.
func (h *Host) Keep(ctx context.Context, order KeepOrder) (Kept, error) {
	owner := order.Scope.Owner
	raw, err := h.services.Execute(ctx, order.Scope, webservice.Request{Action: "status", ServiceID: order.ServiceID})
	if err != nil {
		return Kept{}, err
	}
	var r webservice.Record
	if err = json.Unmarshal(raw, &r); err != nil {
		return Kept{}, err
	}
	if !h.services.Capabilities().Negotiated {
		return Kept{}, fail("FEATURE_UNAVAILABLE", "a standing service needs a runner and a gateway that both support Web services; this platform's have not both been upgraded")
	}
	name := order.Name
	if name == "" {
		var public struct {
			Name string `json:"name"`
		}
		_ = json.Unmarshal(raw, &public)
		name = public.Name
	}
	if name, err = cleanName(name); err != nil {
		return Kept{}, err
	}
	files, err := h.objects.stage()
	if err != nil {
		return Kept{}, err
	}
	defer files.close()
	out := Kept{Warnings: []Problem{}, Skipped: []Skipped{}}
	u := newUnit(owner, order.Agent, name, OriginKeep, order.By)
	u.Slot, u.Session, u.Service, u.State = r.Spec.Name, order.Scope.Session, order.ServiceID, UnitKeeping
	if config, err := h.services.ServiceConfig(order.Scope, order.ServiceID); err == nil {
		u.Config.Resources = config.Config
	}
	var first *newVersion
	source, err := h.collectProject(ctx, order.Scope.Workspace, r.Spec.ProjectRoot, files)
	switch {
	case errors.Is(err, errNoProject):
		out.Warnings = append(out.Warnings, Problem{Code: CodeNoSource, File: r.Spec.ProjectRoot, Message: "the website's source directory is not there any more; the service is kept as it runs, and needs a package to be imported before it can be restarted"})
	case err != nil:
		return Kept{}, err
	default:
		if first, err = h.keptVersion(ctx, r, source, files, order.By); err != nil {
			return Kept{}, err
		}
		first.label = order.Label
		out.Warnings, out.Skipped = append(out.Warnings, source.warnings...), source.skipped
		if r.SourceDigest != "" && r.SourceDigest != source.snapshot {
			out.Warnings = append(out.Warnings, Problem{Code: "SOURCE_CHANGED_SINCE_START", Message: "the source was changed after the website was started; the first version is the source as it is now, and what runs is the older one until the next restart"})
		}
	}
	if u, err = h.create(ctx, u, first, files, h.services.Settings().Limits.MaxServicesPerUser); err != nil {
		return Kept{}, err
	}
	unlock, err := h.locks.lock(ctx, u.ID)
	if err != nil {
		_ = h.remove(context.WithoutCancel(ctx), u, order.By)
		return Kept{}, err
	}
	defer unlock()
	if _, err = h.services.AdoptService(ctx, order.Scope, order.ServiceID, u.ID); err != nil {
		_ = h.remove(context.WithoutCancel(ctx), u, order.By)
		return Kept{}, err
	}
	ctx = context.WithoutCancel(ctx)
	if u, err = h.update(ctx, u.ID, func(u *Unit) error { u.State = UnitActive; return nil }); err != nil {
		return Kept{}, err
	}
	if first != nil && (r.SourceDigest == "" || r.SourceDigest == source.snapshot) {
		if err = h.recordStart(ctx, u.ID, r.Generation, 1, h.now()); err == nil && r.State == "ready" {
			err = h.setOutcome(ctx, u.ID, 1, &Outcome{State: "ready", At: h.now().UTC()})
		}
		if err != nil {
			return Kept{}, err
		}
	}
	if st, err := h.status(ctx, u); err == nil && st != nil {
		if notice, ended := h.endedAs(ctx, u, st); ended {
			// It had ended before it was kept, and whoever keeps it sees that.
			_, _ = h.note(ctx, u.ID, st.Generation, notice)
		}
	}
	h.changed(u)
	out.Unit = u
	return out, nil
}

// keptVersion is the first version of a kept website: its source, with a
// manifest that says how it is run. One of its own that says the same stays.
func (h *Host) keptVersion(ctx context.Context, r webservice.Record, source *collected, files *staged, by string) (*newVersion, error) {
	m := Manifest{
		Schema: manifestSchema, Name: r.Spec.Name, Profile: r.Spec.Profile, Version: r.Spec.Version,
		Build: r.Spec.Build, Test: r.Spec.Test, Artifact: r.Spec.Artifact,
		Start: r.Spec.StartArgv, Health: r.Spec.HealthPath, StartTimeoutSeconds: r.Spec.StartTimeoutSeconds,
	}
	if m.Version == "" {
		m.Version = draftVersion(h.services.Capabilities(), m.Profile, "")
	}
	for _, v := range r.Spec.Env {
		m.Env = append(m.Env, ManifestEnv{Name: v.Name, Value: v.Value})
	}
	for _, name := range r.Spec.Secrets {
		m.Env = append(m.Env, ManifestEnv{Name: name, Secret: true})
	}
	v := &newVersion{tree: source.tree, manifest: m, source: SourceKeep, by: by}
	if f, ok := source.tree.Find(ManifestFile); ok {
		data, err := files.read(f.Hash, manifestBytes)
		if err != nil && !errors.Is(err, errTooMuch) {
			return nil, err
		}
		own, problems, _ := readManifest(data)
		if err == nil && len(problems) == 0 && own.Profile == m.Profile && (own.Version == "" || own.Version == m.Version) && own.Health == m.Health && slices.Equal(own.Start, m.Start) && slices.Equal(own.Env, m.Env) && len(own.Build) == len(m.Build) {
			v.manifest = own
			return v, nil
		}
		source.warnings = append(source.warnings, Problem{Code: "MANIFEST_REPLACED", File: ManifestFile, Message: "the manifest in the project says something else than how the website was started; version 1 has one that says the latter"})
	}
	if problems := checked(m); len(problems) > 0 {
		return nil, fail(CodeInvalidArgument, "this website cannot be described by a manifest: "+problems[0].Message)
	}
	file, err := files.put(ctx, ManifestFile, m.render(), h.now())
	if err != nil {
		return nil, err
	}
	v.tree = source.tree.With([]File{file})
	return v, nil
}
