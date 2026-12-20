package webservice

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

type Options struct {
	Root           string
	Installation   string
	Runner         Runner
	Gateway        Gateway
	OnChange       func(Record)
	PollInterval   time.Duration
	HealthInterval time.Duration
	StartTimeout   time.Duration
	// CapabilityInterval is how often a runner or gateway that reports
	// capabilities is asked again between preflights; 30 seconds by default.
	CapabilityInterval time.Duration
	// Secrets supplies secret values at each start. Without it a service that
	// declares secrets is started with none.
	Secrets SecretSource
	// Dependencies is the dependency proxy of builds, which says what a build
	// that failed did not get (BuildRun.Missing); nil without one.
	Dependencies DependencyIndex
	// BuildSourceBytes and BuildSourceFiles bound the source of one build;
	// 200 MiB and 20000 files by default.
	BuildSourceBytes int64
	BuildSourceFiles int
	// BuildPatience is how long a build's runner may be unreachable before the
	// build is given up; ten minutes by default.
	BuildPatience time.Duration
	// ArtifactInterval is how often build results nothing refers to any more
	// are deleted from the runner; a minute by default.
	ArtifactInterval time.Duration
	// ReconcileInterval is how often the results the host knows are compared
	// with the ones the runner holds, where it lists them; an hour by default.
	ReconcileInterval time.Duration
	Now               func() time.Time
}

// SecretSource holds the values of the secrets a service declares by name. It
// is asked at every start, for that start only: the manager passes the values
// to the runner in Launch.Secrets and keeps them nowhere, so they are in no
// record, registry file, log line, receipt or change event.
type SecretSource interface {
	ServiceSecrets(context.Context, SecretRequest) (map[string]string, error)
}

// SecretRequest identifies the service being started. Names is what its
// specification declares; a value for any other name is ignored, and a name
// with no value is simply not delivered.
type SecretRequest struct {
	Owner     string
	Unit      string
	Session   string
	ServiceID string
	Names     []string
}

type operation struct {
	Action     string    `json:"action"`
	Digest     string    `json:"digest"`
	ServiceID  string    `json:"service_id"`
	Generation int       `json:"generation"`
	Status     string    `json:"status"`
	Created    time.Time `json:"created"`
	Error      *Error    `json:"error,omitempty"`
}
type diskState struct {
	Version          int                        `json:"version"`
	Installation     string                     `json:"installation"`
	Records          map[string]Record          `json:"records"`
	History          map[string]map[int]Record  `json:"history"`
	Operations       map[string]operation       `json:"operations"`
	Deleted          map[string]bool            `json:"deleted"`
	DeletedOwners    map[string]bool            `json:"deleted_owners"`
	DeletingServices map[string]bool            `json:"deleting_services"`
	PreviewDomains   []string                   `json:"preview_domains,omitempty"`
	Policy           *Policy                    `json:"policy,omitempty"`
	PolicyRestarts   map[string]SettingsRestart `json:"policy_restarts"`
	// Configs holds each service's own settings. It is kept in services.json
	// (see splitState) and is never part of registry.json; nor are those below.
	Configs map[string]ServiceConfig `json:"configs,omitempty"`
	// Releases are each service's results that answered, newest first, and
	// Held the digests kept at a caller's request (see HoldResults).
	Releases map[string][]Release `json:"releases,omitempty"`
	Held     map[string][]string  `json:"held,omitempty"`
	// Artifacts are the results the runner holds, by owner and digest.
	Artifacts map[string]map[string]knownArtifact `json:"artifacts,omitempty"`
	// Abandoned are the runner builds the host gave up without hearing how they
	// ended, by build ID (see abandonBuild).
	Abandoned map[string]abandonedBuild `json:"abandoned,omitempty"`
	// Restores are the last order of each service to put its data back.
	Restores map[string]dataRestore  `json:"restores,omitempty"`
	Previews map[string]previewLease `json:"workspace_previews,omitempty"`
	// Egress is what services may reach outside (manager_egress.go).
	Egress *EgressState `json:"egress,omitempty"`
}

// registry.json is rewritten in full by whichever host version is running, and
// a host from before the Web 服务 contract decodes it into the fields it knows.
// A record that carried a newer field would lose it there, and with it the spec
// and runtime digests its container is labelled with. So a service whose
// current record uses any contract field is kept in services.json instead,
// together with its history. An older host never sees these services and
// leaves the file alone: they are not managed while it runs, and the next
// newer host picks them up exactly as they were. Everything else, including
// every operation receipt and deletion fence, stays in registry.json.
const (
	hostRegistryFile = "registry.json"
	hostServicesFile = "services.json"
)

type sideState struct {
	Version      int                                 `json:"version"`
	Installation string                              `json:"installation"`
	Records      map[string]Record                   `json:"records"`
	History      map[string]map[int]Record           `json:"history"`
	Policy       *sidePolicy                         `json:"policy,omitempty"`
	Configs      map[string]ServiceConfig            `json:"configs,omitempty"`
	Releases     map[string][]Release                `json:"releases,omitempty"`
	Held         map[string][]string                 `json:"held,omitempty"`
	Artifacts    map[string]map[string]knownArtifact `json:"artifacts,omitempty"`
	Abandoned    map[string]abandonedBuild           `json:"abandoned,omitempty"`
	Restores     map[string]dataRestore              `json:"restores,omitempty"`
	Previews     map[string]previewLease             `json:"workspace_previews,omitempty"`
	Egress       *EgressState                        `json:"egress,omitempty"`
}

func (s sideState) empty() bool {
	return len(s.Records) == 0 && len(s.History) == 0 && s.Policy == nil && len(s.Configs) == 0 && len(s.Releases) == 0 && len(s.Held) == 0 && len(s.Artifacts) == 0 && len(s.Abandoned) == 0 && len(s.Restores) == 0 && len(s.Previews) == 0 && s.Egress == nil
}

// contractSpec and contractRecord report whether a value uses a field that an
// older host, runner or gateway does not know. They must list every field the
// contract adds; TestContractRecordMatchesWhatAnOlderHostDrops checks them
// against the old shape field by field.
func contractSpec(s Spec) bool {
	return s.Version != "" || len(s.Build) > 0 || len(s.Test) > 0 || s.Artifact != nil || len(s.Env) > 0 || len(s.Secrets) > 0 || s.StartTimeoutSeconds != 0
}

func contractRecord(r Record) bool {
	return r.PreviewID != "" || r.Unit != "" || r.Artifact != nil || contractSpec(r.Spec) || r.Runtime.PidsLimit != 0 || r.Runtime.Network != "" || r.Runtime.Restart != "" || r.Runtime.Egress != ""
}

// movedRecord reports a record that uses nothing of the contract but the
// network: a website like those from before it, whose last start was on an
// upgraded platform.
func movedRecord(r Record) bool {
	moved := r.Runtime.Network != ""
	r.Runtime.Network = ""
	return moved && !contractRecord(r)
}

// splitState divides the in-memory state into what registry.json may hold and
// what must stay beside it. A service goes where its current record belongs.
func splitState(d diskState) (diskState, sideState) {
	legacy := d
	legacy.Records, legacy.History, legacy.Configs = map[string]Record{}, map[string]map[int]Record{}, nil
	legacy.Releases, legacy.Held, legacy.Artifacts, legacy.Abandoned, legacy.Restores = nil, nil, nil, nil, nil
	legacy.Previews, legacy.Egress = nil, nil
	side := sideState{Egress: d.Egress, Previews: d.Previews, Version: 1, Installation: d.Installation, Records: map[string]Record{}, History: map[string]map[int]Record{}, Configs: d.Configs, Releases: d.Releases, Held: d.Held, Artifacts: d.Artifacts, Abandoned: d.Abandoned, Restores: d.Restores}
	for id, r := range d.Records {
		if contractRecord(r) {
			side.Records[id] = r
		} else {
			legacy.Records[id] = r
		}
	}
	for id, generations := range d.History {
		if _, aside := side.Records[id]; aside {
			side.History[id] = generations
		} else {
			legacy.History[id] = generations
		}
	}
	if d.Policy != nil {
		if limits := d.Policy.side(); limits != (sidePolicy{}) {
			side.Policy = &limits
		}
		old := d.Policy.withSide(sidePolicy{})
		legacy.Policy = &old
	}
	return legacy, side
}

type Manager struct {
	previewBuilding map[string]string // active workers, keyed by stable working-copy ID

	mu         sync.Mutex
	settingsMu sync.Mutex
	options    Options
	disk       diskState
	// What each file held after its last successful write, so an unchanged
	// file is not rewritten and a service leaving services.json is first made
	// durable in registry.json.
	registryData      []byte
	servicesData      []byte
	servicesIDs       map[string]bool
	servicesKept      bool
	ctx               context.Context
	cancel            context.CancelFunc
	wg                sync.WaitGroup
	closed            bool
	locks             map[string]*sync.Mutex
	tails             map[string]chan struct{}
	busy              map[string]int
	launchCancel      map[string]context.CancelFunc
	grants            map[string]Grant
	grantEpoch        uint64
	nextHealth        map[string]time.Time
	failures          map[string]int
	successes         map[string]int
	profiles          []string
	workspaceResolver func(owner, session string) (string, error)
	// The capability view and the two answers it was built from. capabilityMu
	// keeps refreshes in order; the fields are read and written under mu.
	capabilityMu     sync.Mutex
	view             CapabilityView
	runnerCaps       *Capabilities
	gatewayCaps      *GatewayCapabilities
	profileNames     []string
	refreshing       bool
	nextCapabilities time.Time
	subscriberMu     sync.Mutex
	subscribers      map[int]func(Record)
	nextSubscriber   int
	// What the runner last said about each service, and how many restarts it
	// had reported when the service last answered a health check.
	reports  map[string]RuntimeReport
	restarts map[string]int
	// How many health rounds in a row the gateway refused a service's route.
	refusals map[string]int
	// Each running service's recent readings, for its usage curves (usage_history.go).
	usage map[string][]UsagePoint
	// The secret store, from Options.Secrets or SetSecretSource. It has its own
	// lock because it is read both with and without mu held.
	secretMu    sync.Mutex
	secretStore SecretSource
	// Build runs (manager_builds.go), under mu: every run by ID, the run of an
	// operation key, the unfinished run that will start or replace a service,
	// and how to interrupt a run that is being carried out.
	runs         map[string]*hostRun
	runKeys      map[string]string
	pending      map[string]string
	runCancel    map[string]context.CancelFunc
	runListeners map[int]func(BuildRunEvent)
	// The owners whose unreferenced build results are being deleted right now.
	collecting    map[string]bool
	collectingNow bool
	nextCollect   time.Time
	// Whether the builds in disk.Abandoned are being asked about right now.
	settling   bool
	nextSettle time.Time
	// Whether the runner's results are being listed right now.
	reconciling   bool
	nextReconcile time.Time
	// Who reads which build results, by owner and digest, and the order that has
	// a service's backups to itself (manager_data.go).
	reading  map[string]map[string]int
	dataWork map[string]*dataWork
}

// SetSecretSource attaches the secret store after construction, for a host
// that builds it later than the manager. It replaces Options.Secrets.
func (m *Manager) SetSecretSource(source SecretSource) {
	m.secretMu.Lock()
	m.secretStore = source
	m.secretMu.Unlock()
}

func (m *Manager) secretSource() SecretSource {
	m.secretMu.Lock()
	defer m.secretMu.Unlock()
	return m.secretStore
}

// RuntimeReport is what the runner last said about a service's current
// generation, without the internal address of its instance. It is refreshed by
// every health round.
type RuntimeReport struct {
	ServiceID  string        `json:"service_id"`
	Generation int           `json:"generation"`
	CheckedAt  time.Time     `json:"checked_at"`
	Running    bool          `json:"running"`
	Restarts   int           `json:"restarts,omitempty"`
	GaveUp     bool          `json:"gave_up,omitempty"`
	ExitReason string        `json:"exit_reason,omitempty"`
	Usage      *Usage        `json:"usage,omitempty"`
	Storage    *StorageUsage `json:"storage,omitempty"`
}

// Runtime returns the last report for a service; one that has not been
// inspected in its current generation has only its identity.
func (m *Manager) Runtime(scope Scope, id string) (RuntimeReport, error) {
	scope, err := checkScope(scope)
	if err != nil {
		return RuntimeReport{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.fencedLocked(scope) {
		return RuntimeReport{}, Fail("NOT_FOUND", "conversation not found")
	}
	r, err := m.ownedLocked(scope, id)
	if err != nil {
		return RuntimeReport{}, err
	}
	if report, ok := m.reports[id]; ok && report.Generation == r.Generation {
		return report, nil
	}
	return RuntimeReport{ServiceID: id, Generation: r.Generation}, nil
}

func (m *Manager) observed(r Record, state RuntimeStatus) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.reports == nil {
		m.reports = map[string]RuntimeReport{}
	}
	m.reports[r.ServiceID] = RuntimeReport{ServiceID: r.ServiceID, Generation: r.Generation, CheckedAt: m.now(), Running: state.Exists && state.Running, Restarts: state.Restarts, GaveUp: state.GaveUp, ExitReason: state.ExitReason, Usage: state.Usage, Storage: state.Storage}
	m.recordUsageLocked(r, state)
}

// exitFailure is why a process that is gone for good is gone. Running out of
// memory and a supervisor that stopped trying are told apart from a plain
// exit, whose wording stays what it always was.
func exitFailure(r Record, state RuntimeStatus, plain string) *Error {
	details := map[string]any{}
	if state.Restarts > 0 {
		details["restarts"] = state.Restarts
	}
	if state.ExitReason != "" {
		details["exit_reason"] = state.ExitReason
	}
	stopped := ""
	if state.GaveUp {
		stopped = fmt.Sprintf("after %d restarts it is no longer restarted automatically", state.Restarts)
	}
	switch {
	case state.ExitReason == ExitReasonOOM:
		runtime, _ := r.Runtime.Normalized()
		details["memory_mib"] = runtime.MemoryMiB
		message := fmt.Sprintf("website process was stopped for using more than its %d MiB of memory", runtime.MemoryMiB)
		if stopped != "" {
			message += "; " + stopped
		}
		return &Error{Code: "SERVICE_OUT_OF_MEMORY", Message: message, Details: details}
	case state.GaveUp:
		return &Error{Code: "SERVICE_RESTART_GAVE_UP", Message: "website process kept exiting; " + stopped, Details: details}
	}
	if len(details) == 0 {
		details = nil
	}
	return &Error{Code: "SERVICE_EXITED", Message: plain, Details: details}
}

// restartingNote explains a service that is not answering because its
// supervisor is bringing the process back. It is not a failure.
func restartingNote(r Record, state RuntimeStatus) *Error {
	details := map[string]any{"restarts": state.Restarts}
	message := "website process exited and is being restarted automatically"
	if state.ExitReason != "" {
		details["exit_reason"] = state.ExitReason
	}
	if state.ExitReason == ExitReasonOOM {
		runtime, _ := r.Runtime.Normalized()
		details["memory_mib"] = runtime.MemoryMiB
		message = fmt.Sprintf("website process used more than its %d MiB of memory and is being restarted automatically", runtime.MemoryMiB)
	}
	return &Error{Code: "SERVICE_RESTARTING", Message: message, Retryable: true, Details: details}
}

// neverUp reports a generation that does not come up: it has not answered one
// health check, and has exited both when it was started and when its supervisor
// started it again. The supervisor's further attempts, each after a longer
// pause, are for a version that worked and has to come back, also where it is
// started again as it is. They are not waited for where there is a version to go
// back to, and where the service never ran.
func (m *Manager) neverUp(r Record, state RuntimeStatus) bool {
	if r.Runtime.Restart != RestartOnFailure || r.LastHealth != nil || exits(state) < 2 {
		return false
	}
	if _, possible := m.rollbackTarget(r); possible {
		return true
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, past := range m.disk.History[r.ServiceID] {
		if past.LastHealth != nil {
			return false
		}
	}
	return true
}

// exits is how often a process that its supervisor brings back has exited: the
// supervisor counts how often it has started it again.
func exits(state RuntimeStatus) int {
	if state.Running {
		return state.Restarts
	}
	return state.Restarts + 1
}

// exitsFirst says how often a process exited that never answered.
func exitsFirst(state RuntimeStatus) string {
	often := fmt.Sprintf("%d times", exits(state))
	switch exits(state) {
	case 1:
		often = "once"
	case 2:
		often = "twice"
	}
	return "website process exited " + often + " before it answered its first health check"
}

// errRecovering marks a startup observation of a process that is between two
// runs under a supervisor that restarts it: keep waiting for it.
var errRecovering = errors.New("website process is being restarted")

var serviceName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,47}$`)
var operationName = regexp.MustCompile(`^[A-Za-z0-9_.:-]{1,128}$`)

func NewManager(o Options) (*Manager, error) {
	if o.Runner == nil || o.Gateway == nil {
		return nil, Fail("FEATURE_DISABLED", "runner and gateway are required")
	}
	if !filepath.IsAbs(o.Root) {
		return nil, errors.New("web service private root must be absolute")
	}
	if err := os.MkdirAll(o.Root, 0700); err != nil {
		return nil, err
	}
	for p := filepath.Clean(o.Root); ; p = filepath.Dir(p) {
		info, err := os.Lstat(p)
		if err != nil {
			return nil, err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return nil, errors.New("web service private storage must not traverse symlinks")
		}
		if filepath.Dir(p) == p {
			break
		}
	}
	if err := os.Chmod(o.Root, 0700); err != nil {
		return nil, err
	}
	if o.PollInterval <= 0 {
		o.PollInterval = time.Second
	}
	if o.HealthInterval <= 0 {
		o.HealthInterval = 5 * time.Second
	}
	if o.StartTimeout <= 0 {
		o.StartTimeout = 60 * time.Second
	}
	if o.CapabilityInterval <= 0 {
		o.CapabilityInterval = 30 * time.Second
	}
	if o.BuildPatience <= 0 {
		o.BuildPatience = 10 * time.Minute
	}
	if o.ArtifactInterval <= 0 {
		o.ArtifactInterval = time.Minute
	}
	if o.ReconcileInterval <= 0 {
		o.ReconcileInterval = time.Hour
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	ctx, cancel := context.WithCancel(context.Background())
	m := &Manager{options: o, ctx: ctx, cancel: cancel, locks: map[string]*sync.Mutex{}, tails: map[string]chan struct{}{}, busy: map[string]int{}, launchCancel: map[string]context.CancelFunc{}, grants: map[string]Grant{}, nextHealth: map[string]time.Time{}, failures: map[string]int{}, successes: map[string]int{}}
	m.previewBuilding = map[string]string{}

	m.secretStore = o.Secrets
	m.runs, m.runKeys, m.pending, m.runCancel, m.collecting = map[string]*hostRun{}, map[string]string{}, map[string]string{}, map[string]context.CancelFunc{}, map[string]bool{}
	// Until the first preflight the platform is the oldest one there is.
	m.profileNames = []string{legacyProfile}
	m.view = buildCapabilityView(nil, m.profileNames, nil, nil)
	m.profiles = m.view.Available()
	m.nextCapabilities = o.Now().Add(o.CapabilityInterval)
	m.disk = diskState{Version: 1, Installation: o.Installation, Records: map[string]Record{}, History: map[string]map[int]Record{}, Operations: map[string]operation{}, Deleted: map[string]bool{}, DeletedOwners: map[string]bool{}}
	data, err := os.ReadFile(filepath.Join(o.Root, hostRegistryFile))
	if err == nil {
		if len(data) > 16<<20 {
			return nil, errors.New("service registry is too large")
		}
		if err = json.Unmarshal(data, &m.disk); err != nil {
			return nil, err
		}
		if m.disk.Version != 1 || m.disk.Records == nil || m.disk.History == nil || m.disk.Operations == nil || m.disk.Deleted == nil {
			return nil, errors.New("invalid service registry")
		}
		if o.Installation != "" && o.Installation != m.disk.Installation {
			return nil, errors.New("service installation does not match registry")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if err = m.loadServices(); err != nil {
		return nil, err
	}
	if m.disk.Installation == "" {
		m.disk.Installation = randomID("inst_")
	}
	if m.disk.DeletedOwners == nil {
		m.disk.DeletedOwners = map[string]bool{}
	}
	if m.disk.DeletingServices == nil {
		m.disk.DeletingServices = map[string]bool{}
	}
	if m.disk.Policy == nil {
		policy := DefaultPolicy()
		m.disk.Policy = &policy
	}
	if err := m.disk.Policy.Validate(); err != nil {
		return nil, err
	}
	if m.disk.PolicyRestarts == nil {
		m.disk.PolicyRestarts = map[string]SettingsRestart{}
	}
	for id, r := range m.disk.Records {
		if id != r.ServiceID || r.Installation != m.disk.Installation || r.Generation < 1 || r.Owner == "" || r.Session == "" {
			return nil, errors.New("invalid service identity in registry")
		}
		if r.LeaseID == "" {
			r.LeaseID = randomID("lease_")
		}
		if r.DisplayName == "" {
			r.DisplayName = displayName(r)
		}
		if m.disk.DeletingServices[id] {
			r.State = "stopping"
			r.Phase = "deleting"
		} else if active(r.State) && r.State != "stopping" {
			r.State = "reconciling"
			r.Revision++
			r.UpdatedAt = o.Now()
		}
		m.disk.Records[id] = r
	}
	// Settings of a service that an older host deleted go with it, and so does
	// its claim on build results; the results themselves are deleted from the
	// runner by the next maintenance round that finds them unreferenced.
	for id := range m.disk.Configs {
		if _, exists := m.disk.Records[id]; !exists {
			delete(m.disk.Configs, id)
		}
	}
	forgetEgress(&m.disk)
	for id := range m.disk.Releases {
		if _, exists := m.disk.Records[id]; !exists {
			delete(m.disk.Releases, id)
		}
	}
	for id := range m.disk.Held {
		if _, exists := m.disk.Records[id]; !exists {
			delete(m.disk.Held, id)
		}
	}
	settleRestores(&m.disk, m.now())
	if err = m.write(m.disk); err != nil {
		cancel()
		return nil, err
	}
	m.loadRuns()
	m.followBuildsAgain()
	m.wg.Add(1)
	go m.maintain()
	m.resumeRuns()
	return m, nil
}

func (m *Manager) Root() string { return m.options.Root }
func (m *Manager) Preflight(ctx context.Context) error {
	if err := m.options.Runner.Preflight(ctx); err != nil {
		return err
	}
	if err := m.askCapabilities(ctx, true, false, true); err != nil {
		return err
	}
	err := m.options.Gateway.Preflight(ctx)
	if err != nil {
		m.invalidateGrantCache()
		return err
	}
	return m.askCapabilities(ctx, false, true, true)
}

// A gateway control failure can replace authority for every service, not just
// the one whose health check first observed it. Never replay an old receipt
// after that boundary, including one being opened concurrently.
func (m *Manager) invalidateGrantCache() {
	m.mu.Lock()
	m.grantEpoch++
	m.grants = map[string]Grant{}
	// The gateway may have been replaced, by a newer or an older build: ask for
	// its capabilities again on the next maintenance round.
	m.nextCapabilities = time.Time{}
	m.mu.Unlock()
}

type boundBackend struct {
	manager *Manager
	scope   Scope
}

func (m *Manager) Bind(s Scope) Backend { return &boundBackend{m, s} }
func (b *boundBackend) Execute(ctx context.Context, r Request) (json.RawMessage, error) {
	return b.manager.Execute(ctx, b.scope, r)
}

func randomID(prefix string) string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	return prefix + hex.EncodeToString(b[:])
}
func digest(v any) string {
	data, _ := json.Marshal(v)
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// A standing service belongs to a service unit instead of a conversation. Its
// scope names the unit and the session column of its record: "unit:<unit>" for
// a service created as one, or the conversation it was kept from, whose value
// stays so that the container, the data volume and the address do not change.
// A conversation's scope never reaches a unit's records, nor one unit another's.
const unitSessionPrefix = "unit:"

var unitName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$`)

// checkScope validates what the host bound. A unit scope that names no session
// gets the unit's own.
func checkScope(s Scope) (Scope, error) {
	if s.Unit != "" {
		if !unitName.MatchString(s.Unit) {
			return s, Fail("PERMISSION_DENIED", "a valid service unit is required")
		}
		if s.Session == "" {
			s.Session = unitSessionPrefix + s.Unit
		}
	} else if strings.HasPrefix(s.Session, unitSessionPrefix) {
		return s, Fail("PERMISSION_DENIED", "a service unit's scope must name its unit")
	}
	if s.Owner == "" || s.Session == "" || strings.ContainsRune(s.Owner+s.Session, 0) {
		return s, Fail("PERMISSION_DENIED", "host scope is required")
	}
	return s, nil
}

func scopeOf(r Record) Scope { return Scope{Owner: r.Owner, Session: r.Session, Unit: r.Unit} }

func owns(s Scope, r Record) bool {
	return r.Owner == s.Owner && r.Session == s.Session && r.Unit == s.Unit
}

func scopeKey(s Scope) string {
	if s.Unit != "" {
		return digest([]string{s.Owner, s.Session, s.Unit})
	}
	return digest([]string{s.Owner, s.Session})
}

// fencedLocked reports whether a scope's account was deleted, or, for a
// conversation's scope, the conversation. Deleting a conversation does not
// fence a standing service that was kept from it.
func (m *Manager) fencedLocked(s Scope) bool {
	return m.disk.DeletedOwners[s.Owner] || s.Unit == "" && m.disk.Deleted[scopeKey(s)]
}

// standingLease is the lifetime of a standing service: by default it does not
// expire, and an administrator may set the longest it runs before it has to be
// started again.
func standingLease(seconds int, policy Policy) (int, error) {
	longest := policy.MaxServiceLeaseSeconds
	if longest == 0 {
		longest = MaxLeaseSeconds
	}
	if seconds == 0 {
		return longest, nil
	}
	if seconds > longest {
		return 0, &Error{Code: "INVALID_ARGUMENT", Message: "lease_seconds is above the longest lifetime the administrator allows a standing service: " + strconv.Itoa(longest), Details: map[string]any{"limit": longest}}
	}
	return seconds, nil
}
func active(s string) bool {
	return s != "stopped" && s != "failed" && s != "interrupted" && s != "expired"
}

// PublicRecord deliberately omits the internal runner address and ownership
// wire fields. Callers must never publish Record directly to a user/event hub.
func PublicRecord(r Record) json.RawMessage {
	data, _ := json.Marshal(r)
	var v map[string]any
	_ = json.Unmarshal(data, &v)
	for _, k := range []string{"owner", "session", "installation", "instance", "control_id", "workspace"} {
		delete(v, k)
	}
	v["name"] = displayName(r)
	v["slot_name"] = r.Spec.Name
	v["profile"] = r.Spec.Profile
	v["project_root"] = r.Spec.ProjectRoot
	data, _ = json.Marshal(v)
	return data
}
func receipt(r Record, opID string, accepted bool) json.RawMessage {
	var v map[string]any
	_ = json.Unmarshal(PublicRecord(r), &v)
	if opID != "" {
		v["operation_id"] = opID
		v["accepted"] = accepted
	}
	b, _ := json.Marshal(v)
	return b
}

func operationReceipt(r Record, id string, op operation) json.RawMessage {
	var v map[string]any
	_ = json.Unmarshal(receipt(r, id, true), &v)
	v["operation_status"] = op.Status
	if op.Error != nil {
		v["operation_error"] = op.Error
	}
	b, _ := json.Marshal(v)
	return b
}

// specUse says what a specification is for, as far as that decides what the
// platform has to be able to do with it.
type specUse struct {
	// standing is set for a service unit's. Such a service may say which of its
	// source its result keeps without building anything, where the platform can
	// keep it (see CapabilityView.SourceArtifacts).
	standing bool
	// kept is set for one that is run with a result that is kept already. How
	// that result was made is checked as it always is, but it is not made
	// again: the platform need not be able to, as long as it can run it.
	kept bool
}

// normalizeSpec validates a startup specification against the policy and the
// platform's current capabilities.
func normalizeSpec(s Spec, policy Policy, view CapabilityView, use specUse) (Spec, error) {
	if !serviceName.MatchString(s.Name) {
		return s, Fail("INVALID_ARGUMENT", "name must be 1-48 lowercase letters, digits or hyphens")
	}
	var err error
	s.ProjectRoot, err = projectRelative(s.ProjectRoot)
	if err != nil {
		return s, err
	}
	if s.Profile == "" {
		s.Profile = legacyProfile
	}
	if s.Version != "" && !viewVersionName.MatchString(s.Version) {
		return s, Fail("INVALID_ARGUMENT", "version must be a runtime version such as 17 or 1.26")
	}
	if contractSpec(s) && !view.Negotiated {
		return s, contractUnavailable("this startup setting")
	}
	row, usable := view.Profile(s.Profile, s.Version)
	if !usable {
		return s, view.unavailable(s.Profile, s.Version)
	}
	if s.Version == "" && view.Negotiated {
		// Several versions: say which one this start means. A runner asked for
		// "java-web" alone takes the first row of its registry, usable or not.
		rows := 0
		for _, other := range view.Profiles {
			if other.Profile == s.Profile {
				rows++
			}
		}
		if rows > 1 {
			s.Version = row.Version
		}
	}
	if len(s.Build) > 0 || len(s.Test) > 0 || s.Artifact != nil {
		if s, err = normalizeBuild(s, row, view, use); err != nil {
			return s, err
		}
	}
	if len(s.BuildArgv) > 0 && view.Has(FeatureBuild) {
		// A runner that builds refuses it at the start; say here what to write.
		return s, Fail("INVALID_ARGUMENT", "build_argv is the older single-command form and is never run; describe build steps in build, with a toolchain each, and what they leave in artifact")
	}
	if s.Env, s.Secrets, err = normalizeEnvironment(s.Env, s.Secrets, row); err != nil {
		return s, err
	}
	if ceiling := policy.Limits().MaxStartTimeoutSeconds; s.StartTimeoutSeconds < 0 || s.StartTimeoutSeconds > ceiling {
		return s, &Error{Code: "INVALID_ARGUMENT", Message: "start_timeout_seconds must be between 1 and " + strconv.Itoa(ceiling) + ", the platform's ceiling", Details: map[string]any{"limit": ceiling}}
	}
	if s.DisplayName != "" {
		s.DisplayName, err = normalizeDisplayName(s.DisplayName)
		if err != nil {
			return s, err
		}
	}
	if len(s.StartArgv) == 0 || len(s.StartArgv) > 64 {
		return s, Fail("INVALID_ARGUMENT", "start_argv is required")
	}
	for i, argv := range [][]string{s.StartArgv, s.BuildArgv} {
		for _, arg := range argv {
			if arg == "" || len(arg) > 8192 || strings.ContainsRune(arg, 0) {
				return s, Fail("INVALID_ARGUMENT", "invalid argv token")
			}
			if !strings.Contains(arg, "{{") && !strings.Contains(arg, "}}") || arg == "{{HOST}}" || arg == "{{PORT}}" {
				continue
			}
			// A runner from before the contract substitutes whole tokens only.
			if !view.Negotiated || i == 1 {
				return s, Fail("INVALID_ARGUMENT", "only complete HOST and PORT template tokens are supported")
			}
			artifact, valid := argvTemplates(arg)
			if !valid {
				return s, Fail("INVALID_ARGUMENT", "only the templates {{HOST}}, {{PORT}}, {{DATA_DIR}} and {{ARTIFACT}} are supported in start_argv")
			}
			if artifact && (s.Artifact == nil || s.Artifact.Entry == "") {
				return s, Fail("INVALID_ARGUMENT", "{{ARTIFACT}} stands for the entry of a build result: it needs build steps and artifact.entry")
			}
		}
	}
	if s.HealthPath == "" {
		s.HealthPath = "/"
	}
	u, err := url.ParseRequestURI(s.HealthPath)
	if err != nil || u.IsAbs() || u.Host != "" || !strings.HasPrefix(s.HealthPath, "/") || strings.HasPrefix(s.HealthPath, "//") || len(s.HealthPath) > 1024 {
		return s, Fail("INVALID_ARGUMENT", "health_path must be a local HTTP path")
	}
	if s.LeaseSeconds == 0 {
		s.LeaseSeconds = policy.DefaultLeaseSeconds
	}
	if s.LeaseSeconds < 1 || s.LeaseSeconds > MaxLeaseSeconds {
		return s, Fail("INVALID_ARGUMENT", "lease_seconds must be positive and fit within the supported duration range")
	}
	return s, nil
}

const (
	manifestStepCount    = 16
	manifestIncludeCount = 64
	manifestPathBytes    = 512
)

var manifestToolchain = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)

// normalizeBuild validates the build, test and artifact parts of a
// specification. They need a runner that builds, and a profile it has a build
// environment for, unless the result is kept already; which toolchains and
// commands a step may use is the runner's to decide when the build is created.
func normalizeBuild(s Spec, row ProfileInfo, view CapabilityView, use specUse) (Spec, error) {
	// The result may be source that was not built, which takes no build
	// environment.
	source := use.standing && (use.kept || view.SourceArtifacts())
	if !use.kept && !view.Has(FeatureBuild) {
		return s, cannotBuild("build steps, test steps and build results are not available on this platform yet")
	}
	if !use.kept && !row.Build && !(source && len(s.Build) == 0 && len(s.Test) == 0) {
		why := ""
		if row.Reason != "" {
			why = " (" + row.Reason + ")"
		}
		return s, &Error{Code: "BUILD_UNAVAILABLE", Message: strings.TrimSpace(row.Profile+" "+row.Version) + " has no build environment on this platform" + why + ", so its build and test steps cannot be run"}
	}
	var err error
	if len(s.Build) > 0 {
		if !view.Has(FeatureArtifactLaunch) {
			return s, cannotBuild("this platform's runner cannot start a service from a build result")
		}
		if s.Artifact == nil {
			return s, Fail("INVALID_ARGUMENT", "build needs artifact.include: say which files of the build its result keeps")
		}
	} else if s.Artifact != nil && !source {
		return s, Fail("INVALID_ARGUMENT", "artifact is what build steps leave behind; a specification without build steps has none")
	}
	if s.Build, err = normalizeSteps("build", s.Build); err != nil {
		return s, err
	}
	if s.Test, err = normalizeSteps("test", s.Test); err != nil {
		return s, err
	}
	if s.Artifact != nil {
		artifact := ArtifactSpec{Include: slices.Clone(s.Artifact.Include), Entry: s.Artifact.Entry}
		if len(artifact.Include) == 0 || len(artifact.Include) > manifestIncludeCount {
			return s, Fail("INVALID_ARGUMENT", "artifact.include needs 1 to "+strconv.Itoa(manifestIncludeCount)+" patterns")
		}
		for _, pattern := range append(slices.Clone(artifact.Include), artifact.Entry) {
			if pattern == artifact.Entry && pattern == "" {
				continue
			}
			if !projectPattern(pattern) {
				return s, Fail("INVALID_ARGUMENT", "artifact pattern "+strconv.Quote(pattern)+" must be a path or glob inside the project")
			}
		}
		s.Artifact = &artifact
	}
	return s, nil
}

// projectPattern accepts a relative path or glob that stays inside the project.
func projectPattern(pattern string) bool {
	if pattern == "" || len(pattern) > manifestPathBytes || strings.ContainsAny(pattern, "\\\x00") || strings.HasPrefix(pattern, "/") {
		return false
	}
	for _, part := range strings.Split(pattern, "/") {
		if part == ".." {
			return false
		}
	}
	return true
}

func normalizeSteps(kind string, steps []BuildStep) ([]BuildStep, error) {
	if len(steps) > manifestStepCount {
		return nil, Fail("INVALID_ARGUMENT", kind+" has more than "+strconv.Itoa(manifestStepCount)+" steps")
	}
	if len(steps) == 0 {
		return nil, nil
	}
	steps = slices.Clone(steps)
	for i := range steps {
		step, where := &steps[i], kind+" step "+strconv.Itoa(i+1)
		if !manifestToolchain.MatchString(step.Toolchain) {
			return nil, Fail("INVALID_ARGUMENT", where+" needs a toolchain, such as java, go, node or python")
		}
		if step.Workdir != "" {
			if !projectPattern(step.Workdir) {
				return nil, Fail("INVALID_ARGUMENT", where+": workdir must be a directory inside the project")
			}
			if step.Workdir = path.Clean(step.Workdir); step.Workdir == "." {
				step.Workdir = ""
			}
		}
		if len(step.Argv) == 0 || len(step.Argv) > 64 {
			return nil, Fail("INVALID_ARGUMENT", where+" needs argv: a command and its arguments, at most 64")
		}
		step.Argv = slices.Clone(step.Argv)
		for _, arg := range step.Argv {
			if arg == "" || len(arg) > 8192 || strings.ContainsRune(arg, 0) {
				return nil, Fail("INVALID_ARGUMENT", where+": invalid argv token")
			}
			if strings.Contains(arg, "{{") || strings.Contains(arg, "}}") {
				return nil, Fail("INVALID_ARGUMENT", where+": templates are substituted in start_argv only")
			}
		}
		if step.Report != "" && (kind != "test" || !projectPattern(step.Report)) {
			return nil, Fail("INVALID_ARGUMENT", where+": report is a path or glob inside the project, and only test steps have one")
		}
	}
	return steps, nil
}

// deliverable refuses a specification whose secrets this platform could not
// hand to the process, instead of accepting it and failing at every start.
func (m *Manager) deliverable(s Spec, view CapabilityView) error {
	if len(s.Secrets) > 0 && m.secretSource() != nil && !view.Has(FeatureSecretsFile) {
		return &Error{Code: "FEATURE_UNAVAILABLE", Message: "this platform's runner cannot deliver secrets to a service"}
	}
	return nil
}

// argvTemplates checks the templates inside one argument. Each {{…}} must be
// one of the four names, closed, and not nested. It also reports whether the
// argument uses {{ARTIFACT}}.
func argvTemplates(arg string) (artifact, valid bool) {
	for {
		open, shut := strings.Index(arg, "{{"), strings.Index(arg, "}}")
		if open < 0 {
			return artifact, shut < 0
		}
		if shut < open {
			return artifact, false
		}
		switch arg[open+2 : shut] {
		case "HOST", "PORT", "DATA_DIR":
		case "ARTIFACT":
			artifact = true
		default:
			return artifact, false
		}
		arg = arg[shut+2:]
	}
}

const (
	manifestEnvCount    = 64
	manifestEnvValue    = 8192
	manifestEnvBytes    = 64 << 10
	manifestSecretCount = 32
)

var manifestEnvName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,127}$`)

// platformEnvironment names what the platform sets in every runtime. A service
// may not set these, anything under the platform's own prefix, a variable the
// dynamic loader reads (the supervisor that enforces the lease runs in the same
// container), or the names its profile uses to pass the port.
var platformEnvironment = []string{"HOST", "PORT", "HOME", "PATH", "PYTHONUNBUFFERED"}

func reservedEnvironmentName(name string, row ProfileInfo) bool {
	return strings.HasPrefix(name, "POGO_") || strings.HasPrefix(name, "LD_") || slices.Contains(platformEnvironment, name) || slices.Contains(row.PortEnv, name)
}

// normalizeEnvironment validates plain variables and the names of secrets, and
// returns both sorted by name: the order carries no meaning, and the digest of
// a specification should not depend on it.
func normalizeEnvironment(env []EnvVar, secrets []string, row ProfileInfo) ([]EnvVar, []string, error) {
	if len(env) > manifestEnvCount {
		return nil, nil, Fail("INVALID_ARGUMENT", "env has more than "+strconv.Itoa(manifestEnvCount)+" variables")
	}
	if len(secrets) > manifestSecretCount {
		return nil, nil, Fail("INVALID_ARGUMENT", "secrets names more than "+strconv.Itoa(manifestSecretCount)+" secrets")
	}
	check := func(kind, name string) error {
		if !manifestEnvName.MatchString(name) {
			return Fail("INVALID_ARGUMENT", kind+" name "+strconv.Quote(name)+" must be letters, digits and underscores, not starting with a digit")
		}
		if reservedEnvironmentName(name, row) {
			return Fail("INVALID_ARGUMENT", kind+" name "+name+" is set by the platform and cannot be overridden")
		}
		return nil
	}
	seen, total := map[string]bool{}, 0
	for _, variable := range env {
		if err := check("env", variable.Name); err != nil {
			return nil, nil, err
		}
		if seen[variable.Name] {
			return nil, nil, Fail("INVALID_ARGUMENT", "env name "+variable.Name+" is set twice")
		}
		seen[variable.Name] = true
		if len(variable.Value) > manifestEnvValue {
			return nil, nil, Fail("INVALID_ARGUMENT", "the value of env "+variable.Name+" is longer than "+strconv.Itoa(manifestEnvValue)+" bytes")
		}
		if strings.ContainsRune(variable.Value, 0) || !utf8.ValidString(variable.Value) {
			return nil, nil, Fail("INVALID_ARGUMENT", "the value of env "+variable.Name+" must be text without NUL")
		}
		total += len(variable.Name) + len(variable.Value)
	}
	if total > manifestEnvBytes {
		return nil, nil, Fail("INVALID_ARGUMENT", "env is larger than "+strconv.Itoa(manifestEnvBytes)+" bytes in total")
	}
	named := map[string]bool{}
	for _, name := range secrets {
		if err := check("secret", name); err != nil {
			return nil, nil, err
		}
		if named[name] {
			return nil, nil, Fail("INVALID_ARGUMENT", "secret name "+name+" is listed twice")
		}
		if seen[name] {
			return nil, nil, Fail("INVALID_ARGUMENT", name+" is both a plain variable and a secret")
		}
		named[name] = true
	}
	if len(env) > 0 {
		env = slices.Clone(env)
		slices.SortFunc(env, func(a, b EnvVar) int { return strings.Compare(a.Name, b.Name) })
	}
	if len(secrets) > 0 {
		secrets = slices.Clone(secrets)
		slices.Sort(secrets)
	}
	return env, secrets, nil
}

func specDigest(s Spec) string { s.LeaseSeconds = 0; s.DisplayName = ""; return digest(s) }

func (m *Manager) Execute(ctx context.Context, scope Scope, req Request) (json.RawMessage, error) {
	return m.execute(ctx, scope, req, nil)
}

// deployment is what Deploy and ActivateResult add to a start or a restart.
type deployment struct {
	PreviewID    string `json:"preview_id,omitempty"`
	PreviewEpoch string `json:"preview_epoch,omitempty"`
	// Test runs the specification's test steps before anything is stopped.
	Test bool `json:"test,omitempty"`
	// Preset is a build result to start instead of building one. Recorded asks
	// for the specification that result last ran with.
	Preset   *ArtifactRef `json:"preset,omitempty"`
	Recorded bool         `json:"recorded,omitempty"`
	// Config are the service's own settings from this order on.
	Config *ServiceConfig `json:"config,omitempty"`
}

func (m *Manager) execute(ctx context.Context, scope Scope, req Request, plan *deployment) (json.RawMessage, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	scope, err := checkScope(scope)
	if err != nil {
		return nil, err
	}
	if req.Action == "list" || req.Action == "status" || req.Action == "logs" {
		return m.read(ctx, scope, req)
	}
	if req.Action != "start" && req.Action != "stop" && req.Action != "restart" && req.Action != "renew" && req.Action != "open" && req.Action != "revoke" && req.Action != "rename" {
		return nil, Fail("INVALID_ARGUMENT", "unsupported web service action")
	}
	if !operationName.MatchString(req.OperationID) {
		return nil, Fail("INVALID_ARGUMENT", "operation_id is required")
	}
	inputDigest := digest(req)
	if plan != nil {
		inputDigest = digest([]any{req, plan})
	}
	workspace := scope.Workspace
	// A standing service has no conversation whose workspace is always there.
	// What reads no source needs none from its unit: stopping, renewing,
	// opening, starting a build result that is already kept, and restarting the
	// one that runs.
	bare := scope.Unit != "" && scope.Workspace == ""
	again := bare && req.Action == "restart" && req.Replacement == nil && plan == nil
	sourceless := bare && (again || req.Action == "stop" || req.Action == "renew" || req.Action == "open" || req.Action == "revoke" || plan != nil && plan.Preset != nil)
	if req.Action != "rename" && !sourceless {
		workspace, err = canonicalWorkspace(scope.Workspace, m.options.Root)
		if err != nil {
			return nil, err
		}
	}
	scope.Workspace = workspace
	if req.Action == "start" {
		m.mu.Lock()
		policy, view := m.policyLocked(), m.view
		m.mu.Unlock()
		if scope.Unit != "" {
			if req.LeaseSeconds, err = standingLease(req.LeaseSeconds, policy); err != nil {
				return nil, err
			}
		}
		req.Spec, err = normalizeSpec(req.Spec, policy, view, specUse{standing: scope.Unit != ""})
		if err == nil {
			err = m.deliverable(req.Spec, view)
		}
		if err != nil {
			return nil, err
		}
	}
	if req.Action == "renew" && (req.LeaseSeconds < 1 || req.LeaseSeconds > MaxLeaseSeconds) {
		return nil, Fail("INVALID_ARGUMENT", "lease_seconds must be positive and fit within the supported duration range")
	}
	if req.Action == "rename" {
		req.DisplayName, err = normalizeDisplayName(req.DisplayName)
		if err != nil {
			return nil, err
		}
	}
	key := scopeKey(scope) + ":" + req.OperationID
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil, Fail("FEATURE_DISABLED", "service manager is closed")
	}
	if m.fencedLocked(scope) {
		m.mu.Unlock()
		return nil, Fail("NOT_FOUND", "conversation has been deleted")
	}
	if scope.Unit != "" {
		// A record that names its unit cannot be sent to an older peer.
		if (req.Action == "start" || req.Action == "restart") && !m.view.Negotiated {
			m.mu.Unlock()
			return nil, contractUnavailable("a standing service")
		}
		if req.Action == "renew" {
			if _, err = standingLease(req.LeaseSeconds, m.policyLocked()); err != nil {
				m.mu.Unlock()
				return nil, err
			}
		}
	}
	if m.disk.DeletingServices[req.ServiceID] {
		_, err := m.ownedLocked(scope, req.ServiceID)
		m.mu.Unlock()
		if err != nil {
			return nil, err
		}
		return nil, deletionPending()
	}
	if _, recorded := m.disk.Operations[key]; !recorded && plan != nil && plan.Config != nil {
		if err = m.checkConfigLocked(*plan.Config); err != nil {
			m.mu.Unlock()
			return nil, err
		}
	}
	if _, recorded := m.disk.Operations[key]; !recorded && m.runs[m.runKeys[key]] != nil {
		// The ID belongs to a build order that changes no service (see Build).
		m.mu.Unlock()
		return nil, Fail("IDEMPOTENCY_CONFLICT", "operation_id was already used with different arguments")
	}
	if op, ok := m.disk.Operations[key]; ok {
		if m.disk.DeletingServices[op.ServiceID] {
			m.mu.Unlock()
			return nil, deletionPending()
		}
		if op.Digest != inputDigest {
			m.mu.Unlock()
			return nil, Fail("IDEMPOTENCY_CONFLICT", "operation_id was already used with different arguments")
		}
		if op.Status == "expired" || m.now().Sub(op.Created) > 7*24*time.Hour {
			m.mu.Unlock()
			return nil, Fail("OPERATION_RESULT_EXPIRED", "operation detail has expired; it was not repeated")
		}
		r, exists := m.disk.Records[op.ServiceID]
		if !exists {
			m.mu.Unlock()
			return nil, Fail("OPERATION_RESULT_EXPIRED", "operation details are no longer available")
		}
		if req.Action == "open" {
			if m.lifecycleURLs() && op.Status == "completed" && r.LeaseID != "" && r.State == "ready" && m.now().Before(r.LeaseExpiresAt) {
				lock := m.serviceLockLocked(r.ServiceID)
				m.mu.Unlock()
				lock.Lock()
				defer lock.Unlock()
				current, exists := m.current(r.ServiceID)
				if !exists || current.State != "ready" || !m.now().Before(current.LeaseExpiresAt) {
					return nil, Fail("SERVICE_NOT_READY", "website is not ready")
				}
				return m.open(ctx, scope, current, key)
			}
			g, ok := m.grants[key]
			valid := ok && g.Generation == r.Generation && r.State == "ready" && m.now().Before(g.ExpiresAt)
			m.mu.Unlock()
			if !valid && (op.Status == "accepted" || op.Status == "running") {
				return operationReceipt(r, req.OperationID, op), nil
			}
			if !valid {
				return nil, Fail("GRANT_EXPIRED", "use a new operation_id to open a new preview")
			}
			b, _ := json.Marshal(g)
			return b, nil
		}
		build := m.runOfLocked(key, "")
		m.mu.Unlock()
		return attachBuild(operationReceipt(r, req.OperationID, op), build), nil
	}
	var record Record
	if req.Action == "start" {
		for _, r := range m.disk.Records {
			// An older host cannot see a contract service and may have started
			// the same slot again while it ran. Prefer the one that is running,
			// then the newer, so the choice does not depend on map order.
			if owns(scope, r) && r.Spec.Name == req.Name && (record.ServiceID == "" || active(r.State) && !active(record.State) ||
				active(r.State) == active(record.State) && (r.CreatedAt.After(record.CreatedAt) || r.CreatedAt.Equal(record.CreatedAt) && r.ServiceID < record.ServiceID)) {
				record = r
			}
		}
		if m.disk.DeletingServices[record.ServiceID] {
			m.mu.Unlock()
			return nil, deletionPending()
		}
		if record.ServiceID != "" && active(record.State) {
			if plan != nil {
				m.mu.Unlock()
				return nil, Fail("SERVICE_ALREADY_EXISTS", "this slot already has a running service; name the service to deploy its next version")
			}
			if record.SpecDigest != specDigest(req.Spec) {
				m.mu.Unlock()
				return nil, Fail("SERVICE_ALREADY_EXISTS", "use restart to replace this service")
			}
			op := operation{Action: req.Action, Digest: inputDigest, ServiceID: record.ServiceID, Generation: record.Generation, Status: "completed", Created: m.now()}
			err = m.commitLocked(func(d *diskState) { d.Operations[key] = op })
			m.mu.Unlock()
			if err != nil {
				return nil, err
			}
			return receipt(record, req.OperationID, true), nil
		}
		if record.ServiceID == "" && scope.Unit != "" && scope.Session != unitSessionPrefix+scope.Unit {
			m.mu.Unlock()
			return nil, Fail("INVALID_ARGUMENT", "a new standing service is created in its unit's own scope; only a website that was kept carries its conversation there")
		}
		if plan != nil && plan.PreviewID != "" {
			var p previewLease
			p, err = m.activePreviewLocked(scope.Owner, plan.PreviewID)
			if err == nil && p.Epoch != plan.PreviewEpoch {
				err = Fail("LEASE_EXPIRED", "the workspace preview was reopened")
			}
		} else {
			err = m.quotaLocked(scope, record.ServiceID == "", true)
		}
		if err != nil {
			m.mu.Unlock()
			return nil, err
		}
		now := m.now()
		old := record
		if record.ServiceID == "" {
			record = Record{SchemaVersion: 1, ServiceID: randomID("ws_"), Owner: scope.Owner, Session: scope.Session, Unit: scope.Unit, Installation: m.disk.Installation, CreatedAt: now}
		}
		if plan != nil {
			record.PreviewID = plan.PreviewID
		}
		record.Generation++
		record.ControlID = key
		record.Revision++
		record.Spec = req.Spec
		if req.DisplayName != "" || record.DisplayName == "" {
			record.DisplayName = req.DisplayName
			if record.DisplayName == "" {
				record.DisplayName = req.Name
			}
		}
		record.Workspace = workspace
		// Its address comes of the lease, and a standing service keeps that
		// however often it is started. A website gets another with each lease.
		if scope.Unit == "" || record.LeaseID == "" {
			record.LeaseID = randomID("lease_")
		}
		record.Runtime = m.runtimeWithLocked(m.policyLocked(), record, m.orderedConfigLocked(record.ServiceID, plan))
		record.SpecDigest = specDigest(req.Spec)
		record.SourceDigest = ""
		record.Artifact = nil
		record.Instance = Instance{}
		record.State = "preparing"
		record.Phase = "snapshot"
		var run *hostRun
		if plan != nil || len(req.Spec.Build) > 0 || m.collectsLocked(scope, req.Spec) {
			// A build run starts this service: from the result of its build
			// steps or, for a standing service without any, of its source; else
			// at once.
			run = m.newRunLocked(scope, key, inputDigest, req.Spec)
			run.ServiceID, run.Subject, run.Activate, run.Fresh, run.Generation = record.ServiceID, record.ServiceID, true, true, record.Generation
			run.Tested, run.Collect = plan != nil && plan.Test, m.collectsLocked(scope, req.Spec)
			if run.builds() || run.tests() {
				record.Phase = "build"
			}
			if err = m.admitBuildLocked(run, replacesRunsOf(record.ServiceID)); err != nil {
				m.mu.Unlock()
				return nil, err
			}
		}
		record.LastError = nil
		record.StorageWarning = nil
		record.LastHealth = nil
		record.TerminalTarget = ""
		record.UpdatedAt = now
		record.LeaseExpiresAt = now.Add(time.Duration(req.LeaseSeconds) * time.Second)
		if record.PreviewID != "" {
			record.LeaseExpiresAt = m.disk.Previews[record.PreviewID].ExpiresAt
		}
		op := operation{Action: req.Action, Digest: inputDigest, ServiceID: record.ServiceID, Generation: record.Generation, Status: "accepted", Created: now}
		if run != nil {
			// The run's goroutine waits for mu, so it sees the record below.
			err = m.startRunLocked(run)
		}
		if err == nil {
			err = m.commitLocked(func(d *diskState) {
				if old.ServiceID != "" {
					remember(d, old)
				}
				d.Records[record.ServiceID] = record
				if record.PreviewID != "" && run != nil {
					p := d.Previews[record.PreviewID]
					p.BuildID = run.ID
					d.Previews[record.PreviewID] = p
				}
				d.Operations[key] = op
				plan.saveConfig(d, record.ServiceID)
			})
			if err != nil && run != nil {
				m.dropRunLocked(run)
			}
		}
		var build *BuildRun
		if err == nil && run == nil {
			m.queueLocked(record.ServiceID, func() {
				m.launch(scope, record.ServiceID, record.Generation, key)
				m.rollBackFailed(scope, record.ServiceID, record.Generation, key)
			})
		} else if err == nil {
			m.interruptRunsLocked(record.ServiceID, run.ID)
			started := run.public()
			build = &started
		}
		m.mu.Unlock()
		if err != nil {
			return nil, err
		}
		m.notify(record)
		return attachBuild(receipt(record, req.OperationID, true), build), nil
	}
	record, err = m.ownedLocked(scope, req.ServiceID)
	if err != nil {
		m.mu.Unlock()
		return nil, err
	}
	if req.Action == "rename" {
		record.DisplayName = req.DisplayName
		record.Revision++
		record.UpdatedAt = m.now()
		op := operation{Action: req.Action, Digest: inputDigest, ServiceID: record.ServiceID, Generation: record.Generation, Status: "completed", Created: m.now()}
		err = m.commitLocked(func(d *diskState) { d.Records[record.ServiceID] = record; d.Operations[key] = op })
		m.mu.Unlock()
		if err != nil {
			return nil, err
		}
		m.notify(record)
		return receipt(record, req.OperationID, true), nil
	}
	if req.Action == "open" && (!m.now().Before(record.LeaseExpiresAt) || record.State != "ready") {
		m.mu.Unlock()
		return nil, Fail("SERVICE_NOT_READY", "service is not ready")
	}
	if req.Action == "renew" && (record.State == "stopping" || record.State == "reconciling" || !active(record.State) || !m.now().Before(record.LeaseExpiresAt)) {
		m.mu.Unlock()
		return nil, Fail("LEASE_EXPIRED", "service cannot be renewed in its current state")
	}
	back := false
	if req.Action == "restart" {
		if contractRecord(record) && !m.view.Negotiated {
			// An older peer rejects a record with a contract field, so the old
			// generation could not be confirmed stopped. Leave it as it is. A
			// website that was moved to the newer network, and stopped there,
			// goes back to the older one.
			if back = !active(record.State) && movedRecord(record); !back {
				m.mu.Unlock()
				return nil, contractUnavailable("restarting this service")
			}
		}
		if !m.now().Before(record.LeaseExpiresAt) {
			m.mu.Unlock()
			return nil, Fail("LEASE_EXPIRED", "start a new lease for this service")
		}
		if record.State == "stopping" {
			m.mu.Unlock()
			return nil, Fail("SERVICE_NOT_READY", "service is already stopping")
		}
		if !active(record.State) {
			if err = m.quotaLocked(scope, false, true); err != nil {
				m.mu.Unlock()
				return nil, err
			}
		}
	}
	if req.Replacement != nil {
		replacement := *req.Replacement
		replacement.Name = record.Spec.Name
		replacement.LeaseSeconds = record.Spec.LeaseSeconds
		replacement, err = normalizeSpec(replacement, m.policyLocked(), m.view, specUse{standing: scope.Unit != "", kept: plan != nil && plan.Preset != nil})
		if err == nil {
			err = m.deliverable(replacement, m.view)
		}
		if err != nil {
			m.mu.Unlock()
			return nil, err
		}
		req.Replacement = &replacement
	}
	if req.Action == "restart" {
		spec := record.Spec
		if req.Replacement != nil {
			spec = *req.Replacement
		}
		if again {
			if record.Artifact == nil {
				// It runs its source as it is, and that has to be read again.
				m.mu.Unlock()
				return nil, Fail("INVALID_PROJECT_ROOT", "host workspace must be absolute")
			}
			result := *record.Artifact
			plan = &deployment{Preset: &result}
		}
		if plan != nil && plan.Preset != nil {
			if spec, err = m.presetLocked(record, plan, spec, plan.Recorded); err != nil {
				m.mu.Unlock()
				return nil, err
			}
		}
		if plan != nil || len(spec.Build) > 0 || m.collectsLocked(scope, spec) {
			// A service whose next version has to be built or collected, or is
			// a result already, is not stopped to be restarted: it runs until
			// there is something to replace it with. See acceptRunLocked.
			return m.acceptRunLocked(scope, key, inputDigest, record, spec, plan)
		}
		if back {
			return m.moveBackLocked(scope, key, inputDigest, record, req.Replacement)
		}
	}
	op := operation{Action: req.Action, Digest: inputDigest, ServiceID: record.ServiceID, Generation: record.Generation, Status: "accepted", Created: m.now()}
	if req.Action == "restart" {
		op.Generation++
	}
	if req.Action == "stop" || req.Action == "restart" {
		record.ControlID = key
		record.State = "stopping"
		record.TerminalTarget = "stopped"
		record.Revision++
		record.UpdatedAt = m.now()
	}
	err = m.commitLocked(func(d *diskState) { d.Records[record.ServiceID] = record; d.Operations[key] = op })
	if err != nil {
		m.mu.Unlock()
		return nil, err
	}
	if req.Action == "open" || req.Action == "revoke" {
		lock := m.serviceLockLocked(record.ServiceID)
		m.mu.Unlock()
		lock.Lock()
		defer lock.Unlock()
		if req.Action == "open" {
			return m.open(ctx, scope, record, key)
		}
		err = m.options.Gateway.CloseGrant(ctx, record, req.GrantID)
		if err == nil {
			m.mu.Lock()
			for cachedKey, grant := range m.grants {
				if grant.ServiceID == record.ServiceID && grant.Generation == record.Generation && grant.GrantID == req.GrantID {
					delete(m.grants, cachedKey)
				}
			}
			m.mu.Unlock()
		}
		m.completeOp(key, err)
		if err != nil {
			return nil, err
		}
		return receipt(record, req.OperationID, true), nil
	}
	if cancel := m.launchCancel[record.ServiceID]; cancel != nil && (req.Action == "stop" || req.Action == "restart") {
		cancel()
	}
	if req.Action == "stop" || req.Action == "restart" {
		m.interruptRunsLocked(record.ServiceID, "")
	}
	if req.Action == "stop" {
		m.cancelDataLocked(record.ServiceID, false)
	}
	m.queueLocked(record.ServiceID, func() {
		operationRecord := record
		if req.Action == "stop" || req.Action == "restart" {
			current, ok := m.current(record.ServiceID)
			if !ok || current.ControlID != key {
				m.completeOp(key, context.Canceled)
				return
			}
			operationRecord = current
		}
		switch req.Action {
		case "stop":
			m.stop(operationRecord, key, "stopped")
		case "restart":
			m.restart(scope, operationRecord, key, req.Replacement)
		case "renew":
			m.renew(operationRecord, key, req.LeaseSeconds)
		}
	})
	m.mu.Unlock()
	m.notify(record)
	return receipt(record, req.OperationID, true), nil
}

func (m *Manager) read(ctx context.Context, s Scope, q Request) (json.RawMessage, error) {
	m.mu.Lock()
	if m.fencedLocked(s) {
		m.mu.Unlock()
		return nil, Fail("NOT_FOUND", "conversation not found")
	}
	if q.Action == "list" {
		rows := []json.RawMessage{}
		for _, r := range m.disk.Records {
			if owns(s, r) {
				rows = append(rows, PublicRecord(r))
			}
		}
		quota := m.quotaUsageLocked(s)
		defaultLeaseSeconds := m.policyLocked().DefaultLeaseSeconds
		m.mu.Unlock()
		b, _ := json.Marshal(map[string]any{"services": rows, "quota": quota, "default_lease_seconds": defaultLeaseSeconds})
		return b, nil
	}
	r, err := m.ownedLocked(s, q.ServiceID)
	if err != nil {
		m.mu.Unlock()
		return nil, err
	}
	if q.Action == "status" {
		var latest operation
		latestID, latestKey := "", ""
		for key, op := range m.disk.Operations {
			if op.ServiceID == r.ServiceID && (latestID == "" || op.Created.After(latest.Created)) {
				latest = op
				latestID, latestKey = operationID(key), key
			}
		}
		// The build run of that operation, or the one that is under way.
		build := m.runOfLocked(latestKey, r.ServiceID)
		usage := m.usageBriefLocked(r)
		m.mu.Unlock()
		if latestID != "" {
			return attachUsage(attachBuild(operationReceipt(r, latestID, latest), build), usage), nil
		}
		return attachUsage(attachBuild(PublicRecord(r), build), usage), nil
	}
	if q.Generation > 0 && q.Generation != r.Generation {
		old, ok := m.disk.History[r.ServiceID][q.Generation]
		if !ok {
			m.mu.Unlock()
			return nil, Fail("NOT_FOUND", "generation not found")
		}
		r = old
	}
	runs, told := m.options.Runner.(RunLogger)
	told = told && m.view.Has(FeatureLogRuns)
	tail, tails := m.options.Runner.(TailLogger)
	tails = tails && told && m.view.Has(FeatureLogTail)
	if q.Previous && !told {
		// A runner that does not tell runs apart: the run before is the
		// generation before.
		old, ok := m.disk.History[r.ServiceID][r.Generation-1]
		if !ok {
			m.mu.Unlock()
			return nil, Fail("LOG_UNAVAILABLE", "no run before the current one is kept")
		}
		r = old
	}
	m.mu.Unlock()
	if q.LimitBytes < 0 || q.LimitBytes > 65536 {
		return nil, Fail("INVALID_ARGUMENT", "log limit must be at most 64 KiB")
	}
	if q.LimitBytes == 0 {
		q.LimitBytes = 16384
	}
	if err := (LogRead{Cursor: q.Cursor, Before: q.Before, Lines: q.TailLines}).check(); err != nil {
		return nil, err
	}
	var page LogPage
	switch {
	case q.TailLines > 0 && tails:
		which := LogRunCurrent
		if q.Previous {
			which = LogRunPrevious
		}
		page, err = tail.ReadLogs(ctx, r, LogRead{Run: which, Cursor: q.Cursor, Before: q.Before, Lines: q.TailLines, Limit: q.LimitBytes})
	case q.Before != "":
		// A runner that reads a log only from its beginning has no lines before
		// a cursor: the reader starts again, and reads it so.
		return nil, Fail("INVALID_LOG_CURSOR", "this runner reads a log from its beginning: read it again without a cursor")
	// Lines asked of a runner that reads a log only from its beginning are not
	// read so: the page, without Tail, says that it is the beginning.
	case q.Previous && told:
		page, err = runs.RunLogs(ctx, r, LogRunPrevious, q.Cursor, q.LimitBytes)
	default:
		page, err = m.options.Runner.Logs(ctx, r, q.Cursor, q.LimitBytes)
	}
	if err != nil {
		return nil, err
	}
	b, _ := json.Marshal(page)
	return b, nil
}

// operationID is the caller's part of an operation key. A key begins with the
// digest of the scope it was recorded under, which for a website that was kept
// is its conversation's, not the unit's that now reads it.
func operationID(key string) string {
	if len(key) > 65 && key[64] == ':' && strings.Trim(key[:64], "0123456789abcdef") == "" {
		return key[65:]
	}
	return key
}

func (m *Manager) ownedLocked(s Scope, id string) (Record, error) {
	r, ok := m.disk.Records[id]
	if ok && owns(s, r) {
		return r, nil
	}
	if ok && s.Unit == "" && r.Unit != "" && r.Owner == s.Owner && r.Session == s.Session {
		return Record{}, Fail("NOT_FOUND", "this website was kept as a standing service and is no longer managed from its conversation")
	}
	return Record{}, Fail("NOT_FOUND", "service not found")
}

type QuotaCount struct {
	Current int `json:"current"`
	Limit   int `json:"limit"`
}
type QuotaUsage struct {
	Session QuotaCount `json:"session"`
	User    QuotaCount `json:"user"`
	Total   QuotaCount `json:"total"`
	// Services is the account's standing services, reported in a unit's scope.
	Services *QuotaCount `json:"services,omitempty"`
}

// quotaUsageLocked counts a conversation's websites that are running, and,
// separately, an account's standing services whether they run or not. Neither
// takes a place from the other. The platform total is what protects the
// machine, so everything that runs has a place in it, standing or not.
func (m *Manager) quotaUsageLocked(s Scope) QuotaUsage {
	host, owner, session, standing := len(m.disk.Previews), m.previewCountLocked(s.Owner), 0, 0
	for _, r := range m.disk.Records {
		if r.PreviewID != "" {
			continue
		}
		running := m.countsActiveLocked(r)
		if running {
			host++
		}
		if r.Unit != "" {
			if r.Owner == s.Owner {
				standing++
			}
			continue
		}
		if running && r.Owner == s.Owner {
			owner++
			if r.Session == s.Session {
				session++
			}
		}
	}
	policy := m.policyLocked()
	usage := QuotaUsage{Session: QuotaCount{session, policy.MaxPerSession}, User: QuotaCount{owner, policy.MaxPerUser}, Total: QuotaCount{host, policy.MaxTotal}}
	if s.Unit != "" {
		usage.Services = &QuotaCount{standing, policy.Limits().MaxServicesPerUser}
	}
	return usage
}

// quotaLocked admits a service that is being created, started, or both. A
// standing service has a place among its account's standing services from the
// moment it is created (or kept), and a place in the platform total only while
// it runs; it takes no place of a conversation or of an account's websites.
func (m *Manager) quotaLocked(s Scope, creating, starting bool) error {
	usage := m.quotaUsageLocked(s)
	type count struct {
		scope          string
		current, limit int
		message        string
	}
	total := count{"total", usage.Total.Current, usage.Total.Limit, "The platform has reached its website limit. Stop an existing website or ask an administrator to increase the limit."}
	counts := []count{
		{"session", usage.Session.Current, usage.Session.Limit, "This conversation has reached its website limit. Stop an existing website or ask an administrator to increase the limit."},
		{"user", usage.User.Current, usage.User.Limit, "Your account has reached its website limit. Stop an existing website or ask an administrator to increase the limit."},
		total,
	}
	if s.Unit != "" {
		counts = nil
		if creating {
			counts = append(counts, count{"services", usage.Services.Current, usage.Services.Limit, "Your account has reached its limit of standing services. Delete one or ask an administrator to increase the limit."})
		}
		if starting {
			counts = append(counts, total)
		}
	}
	for _, cap := range counts {
		if cap.current >= cap.limit {
			return &Error{Code: "QUOTA_EXCEEDED", Message: cap.message, Details: map[string]any{"scope": cap.scope, "current": cap.current, "limit": cap.limit}}
		}
	}
	return nil
}
func (m *Manager) now() time.Time { return m.options.Now().UTC() }
func (m *Manager) notify(r Record) {
	if m.options.OnChange != nil {
		m.options.OnChange(r)
	}
	m.subscriberMu.Lock()
	listeners := make([]func(Record), 0, len(m.subscribers))
	for _, listener := range m.subscribers {
		listeners = append(listeners, listener)
	}
	m.subscriberMu.Unlock()
	for _, listener := range listeners {
		listener(r)
	}
}

// Subscribe adds a listener for every record change, beside Options.OnChange.
// A standing service has no conversation whose event stream could carry its
// changes, so whoever shows them subscribes here. The record is private: pass
// it through PublicRecord before it leaves the host. The returned function
// removes the listener.
func (m *Manager) Subscribe(listener func(Record)) (cancel func()) {
	m.subscriberMu.Lock()
	defer m.subscriberMu.Unlock()
	if m.subscribers == nil {
		m.subscribers = map[int]func(Record){}
	}
	m.nextSubscriber++
	id := m.nextSubscriber
	m.subscribers[id] = listener
	return func() {
		m.subscriberMu.Lock()
		defer m.subscriberMu.Unlock()
		delete(m.subscribers, id)
	}
}
func remember(d *diskState, r Record) {
	if d.History[r.ServiceID] == nil {
		d.History[r.ServiceID] = map[int]Record{}
	}
	d.History[r.ServiceID][r.Generation] = r
}
func (m *Manager) serviceLockLocked(id string) *sync.Mutex {
	if m.locks[id] == nil {
		m.locks[id] = &sync.Mutex{}
	}
	return m.locks[id]
}
func (m *Manager) queueLocked(id string, f func()) {
	lock := m.serviceLockLocked(id)
	previous := m.tails[id]
	done := make(chan struct{})
	m.tails[id] = done
	m.busy[id]++
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		defer close(done)
		defer func() { m.mu.Lock(); m.busy[id]--; m.mu.Unlock() }()
		if previous != nil {
			select {
			case <-previous:
			case <-m.ctx.Done():
				return
			}
		}
		lock.Lock()
		defer lock.Unlock()
		if m.ctx.Err() == nil {
			f()
		}
	}()
}

// loadServices merges services.json into the state read from registry.json. A
// crash between the two writes of one commit can leave a service in both files;
// the copy with the higher revision is the later one, and on a tie the copy
// that kept every field wins.
func (m *Manager) loadServices() error {
	data, err := os.ReadFile(filepath.Join(m.options.Root, hostServicesFile))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if len(data) > 16<<20 {
		return errors.New("service registry is too large")
	}
	var side sideState
	if err = json.Unmarshal(data, &side); err != nil {
		return err
	}
	if side.Version != 1 {
		return errors.New("invalid service registry")
	}
	if m.disk.Installation == "" {
		m.disk.Installation = side.Installation
	}
	if side.Installation != m.disk.Installation || m.options.Installation != "" && m.options.Installation != side.Installation {
		return errors.New("service installation does not match registry")
	}
	m.servicesData, m.servicesKept, m.servicesIDs = data, true, map[string]bool{}
	m.disk.Previews = side.Previews
	m.disk.Configs = side.Configs
	m.disk.Egress = side.Egress
	m.disk.Releases, m.disk.Held, m.disk.Artifacts, m.disk.Abandoned, m.disk.Restores = side.Releases, side.Held, side.Artifacts, side.Abandoned, side.Restores
	if side.Policy != nil {
		if m.disk.Policy == nil {
			policy := DefaultPolicy()
			m.disk.Policy = &policy
		}
		// An older host may have changed the defaults since these were saved.
		// A ceiling that no longer fits falls back to its default instead of
		// keeping the manager from starting.
		merged := m.disk.Policy.withSide(*side.Policy)
		for _, rule := range limitRules {
			if rule.invalid(merged) {
				rule.reset(&merged)
			}
		}
		*m.disk.Policy = merged
	}
	for id, r := range side.Records {
		m.servicesIDs[id] = true
		if current, both := m.disk.Records[id]; both && current.Revision > r.Revision {
			continue
		}
		m.disk.Records[id] = r
		if m.disk.History[id] == nil && len(side.History[id]) > 0 {
			m.disk.History[id] = map[int]Record{}
		}
		for generation, old := range side.History[id] {
			m.disk.History[id][generation] = old
		}
	}
	return nil
}

func (m *Manager) writeFile(name string, data []byte) error {
	f, err := os.CreateTemp(m.options.Root, "."+strings.TrimSuffix(name, ".json")+"-*")
	if err != nil {
		return err
	}
	temporary := f.Name()
	defer os.Remove(temporary)
	if err = f.Chmod(0600); err == nil {
		_, err = f.Write(data)
	}
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if err = os.Rename(temporary, filepath.Join(m.options.Root, name)); err != nil {
		return err
	}
	if dir, openErr := os.Open(m.options.Root); openErr == nil {
		err = dir.Sync()
		_ = dir.Close()
	}
	return err
}

func (m *Manager) writeServices(side sideState) error {
	data, err := json.Marshal(side)
	if err != nil {
		return err
	}
	if len(data) > 16<<20 {
		return errors.New("service registry exceeds storage bound")
	}
	if m.servicesKept && bytes.Equal(data, m.servicesData) {
		return nil
	}
	if err = m.writeFile(hostServicesFile, data); err != nil {
		return err
	}
	m.servicesData, m.servicesKept, m.servicesIDs = data, true, map[string]bool{}
	for id := range side.Records {
		m.servicesIDs[id] = true
	}
	return nil
}

// write stores the state in its two files. A service is never absent from
// both: one that moves into services.json is written there before it leaves
// registry.json, and one that moves back stays in services.json until
// registry.json holds it. services.json is created the first time something
// belongs in it; a deployment that uses no contract field never has one.
func (m *Manager) write(d diskState) error {
	legacy, side := splitState(d)
	data, err := json.Marshal(legacy)
	if err != nil {
		return err
	}
	if len(data) > 16<<20 {
		return errors.New("service registry exceeds storage bound")
	}
	returning := false
	if m.servicesKept || !side.empty() {
		held := side
		for id := range m.servicesIDs {
			r, back := legacy.Records[id]
			if !back {
				continue
			}
			if !returning {
				returning = true
				held.Records, held.History = maps.Clone(side.Records), maps.Clone(side.History)
			}
			held.Records[id] = r
			if generations := legacy.History[id]; generations != nil {
				held.History[id] = generations
			}
		}
		if err = m.writeServices(held); err != nil {
			return err
		}
	}
	if m.registryData == nil || !bytes.Equal(data, m.registryData) {
		if err = m.writeFile(hostRegistryFile, data); err != nil {
			return err
		}
		m.registryData = data
	}
	if returning {
		return m.writeServices(side)
	}
	return nil
}
func (m *Manager) commitLocked(change func(*diskState)) error {
	data, err := json.Marshal(m.disk)
	if err != nil {
		return err
	}
	var next diskState
	if err = json.Unmarshal(data, &next); err != nil {
		return err
	}
	change(&next)
	if err = m.write(next); err != nil {
		return err
	}
	m.disk = next
	return nil
}
func (m *Manager) saveRecord(r Record) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	current, ok := m.disk.Records[r.ServiceID]
	if m.disk.DeletingServices[r.ServiceID] {
		return deletionPending()
	}
	if !ok || current.Generation != r.Generation {
		return Fail("STALE_GENERATION", "service generation changed")
	}
	if current.ControlID != r.ControlID {
		return Fail("STALE_OPERATION", "a newer service control request was accepted")
	}
	if current.State == "stopping" && r.State != "stopping" && active(r.State) {
		return Fail("STALE_GENERATION", "service is stopping")
	}
	// Metadata edits can happen while a health or launch operation is in flight.
	// A stale runtime observation must never undo the user's current title, or
	// hand a website that was just kept back to its conversation.
	r.DisplayName = current.DisplayName
	r.Unit = current.Unit
	if r.PreviewID != "" && current.LeaseExpiresAt.After(r.LeaseExpiresAt) {
		r.LeaseExpiresAt = current.LeaseExpiresAt
	}
	if r.Workspace == "" {
		r.Workspace = current.Workspace
	}
	r.Revision = current.Revision + 1
	r.UpdatedAt = m.now()
	return m.commitLocked(func(d *diskState) { d.Records[r.ServiceID] = r })
}
func (m *Manager) current(id string) (Record, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.disk.Records[id]
	return r, ok
}
func (m *Manager) completeOp(key string, err error) {
	if key == "" {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	_ = m.commitLocked(func(d *diskState) {
		if op, ok := d.Operations[key]; ok {
			op.Status = "completed"
			if err != nil {
				op.Status = "failed"
				op.Error = asError(err)
				if errors.Is(err, context.Canceled) {
					op.Status = "cancelled"
					op.Error = &Error{Code: "OPERATION_CANCELLED", Message: "operation was cancelled or superseded"}
				}
			}
			d.Operations[key] = op
		}
	})
}
func asError(err error) *Error {
	var e *Error
	if errors.As(err, &e) {
		v := *e
		return &v
	}
	return &Error{Code: "RUNNER_UNAVAILABLE", Message: "managed service operation failed", Retryable: true}
}

func (m *Manager) launch(s Scope, id string, generation int, key string) {
	m.mu.Lock()
	deleted := m.fencedLocked(s) || m.disk.DeletingServices[id]
	m.mu.Unlock()
	if deleted {
		m.completeOp(key, context.Canceled)
		return
	}
	r, ok := m.current(id)
	if !ok || r.Generation != generation || r.State == "stopping" {
		m.completeOp(key, context.Canceled)
		return
	}
	controlID := r.ControlID
	wait := m.startWait(r)
	// Nine minutes for the snapshot and the runner, then the service's own wait
	// for its first HTTP answer: ten in all at the platform default.
	ctx, cancel := context.WithTimeout(m.ctx, 540*time.Second+wait)
	defer cancel()
	defer func() {
		if errors.Is(ctx.Err(), context.Canceled) && m.ctx.Err() == nil {
			m.completeOp(key, context.Canceled)
		}
	}()
	m.mu.Lock()
	m.launchCancel[id] = cancel
	m.mu.Unlock()
	defer func() { m.mu.Lock(); delete(m.launchCancel, id); m.mu.Unlock() }()
	// A generation that runs a build result is started from it: there is no
	// source to snapshot, and the runner copies the result into the generation's
	// own volume.
	var archive []byte
	var err error
	if r.Artifact == nil {
		archive, r.SourceDigest, err = snapshotContext(ctx, s.Workspace, r.Spec.ProjectRoot)
	}
	if err == nil {
		r.Phase = "starting"
		err = m.saveRecord(r)
	}
	var secrets map[string]string
	if err == nil {
		secrets, err = m.secrets(ctx, r)
	}
	if err == nil {
		r, _ = m.current(id)
		instance, startErr := m.options.Runner.Start(ctx, Launch{Record: r, Archive: archive, Secrets: secrets})
		r.Instance = instance
		err = startErr
		if saveErr := m.saveInstance(r); err == nil {
			err = saveErr
		}
	}
	if err != nil {
		if m.ctx.Err() != nil {
			return
		}
		m.failAndStop(r, key, err)
		return
	}
	r, _ = m.current(id)
	if r.State == "stopping" || ctx.Err() != nil {
		return
	}
	r.State = "starting"
	r.Phase = "http"
	if err = m.saveRecord(r); err != nil {
		return
	}
	r, _ = m.current(id)
	if err = m.options.Gateway.Apply(ctx, r); err != nil {
		m.failAndStop(r, key, err)
		return
	}
	deadline := m.now().Add(wait)
	// The runner enforces storage independently, including during HTTP startup.
	// Observe before and after the probe so a stopped/deleted writer's durable
	// cause wins over a later generic readiness timeout (or a stale HTTP 2xx).
	var last RuntimeStatus
	observeRuntime := func(previous Record) (Record, error, bool) {
		inspectCtx, inspectCancel := context.WithTimeout(ctx, 5*time.Second)
		state, inspectErr := m.options.Runner.Inspect(inspectCtx, previous)
		inspectCancel()
		current, exists := m.current(id)
		if !exists || current.Generation != generation || current.ControlID != controlID || current.State == "stopping" || !active(current.State) || ctx.Err() != nil {
			return Record{}, nil, false
		}
		if inspectErr != nil {
			return current, inspectErr, true
		}
		last = state
		m.observed(current, state)
		applyStorageStatus(&current, state)
		if storageFailure(state.LastError) || storageWarning(state.LastError) && !state.Running {
			current.LastError = asError(state.LastError)
			if m.saveRecord(current) == nil {
				m.failAndStop(current, key, state.LastError)
			}
			return Record{}, nil, false
		}
		gone := !state.Exists || state.GaveUp || !state.Running && current.Runtime.Restart != RestartOnFailure
		if gone || m.neverUp(current, state) {
			why := "website process exited before HTTP readiness"
			if !gone {
				why = exitsFirst(state)
			}
			if state.Storage == nil || m.saveRecord(current) == nil {
				m.failAndStop(current, key, exitFailure(current, state, why))
			}
			return Record{}, nil, false
		}
		if !state.Running {
			// Its supervisor is bringing it back; it has until the deadline.
			return current, errRecovering, true
		}
		return current, nil, true
	}
	for m.ctx.Err() == nil && ctx.Err() == nil {
		current, exists := m.current(id)
		if !exists || current.Generation != generation || current.ControlID != controlID || current.State == "stopping" {
			return
		}
		r = current
		var inspectErr error
		var observed bool
		r, inspectErr, observed = observeRuntime(r)
		if !observed {
			return
		}
		var health Health
		var checkErr error
		if inspectErr == nil {
			checkCtx, checkCancel := context.WithTimeout(ctx, 3*time.Second)
			health, checkErr = m.options.Gateway.Probe(checkCtx, r)
			checkCancel()
			r, inspectErr, observed = observeRuntime(r)
			if !observed {
				return
			}
		}
		if inspectErr == nil && checkErr == nil && health.Generation == generation && health.UpstreamStatus >= 200 && health.UpstreamStatus < 300 && health.GatewayStatus >= 200 && health.GatewayStatus < 300 {
			r.State = "ready"
			r.Phase = ""
			r.LastHealth = &health
			r.LastError = nil
			if err = m.saveRecord(r); err != nil {
				return
			}
			r, _ = m.current(id)
			if err = m.options.Gateway.Apply(ctx, r); err != nil {
				m.failAndStop(r, key, err)
				return
			}
			m.released(r)
			m.completeOp(key, nil)
			m.notify(r)
			return
		}
		if !m.now().Before(deadline) {
			why := inspectErr
			switch {
			case why != nil && !errors.Is(why, errRecovering):
			case last.ExitReason == ExitReasonOOM:
				why = exitFailure(r, last, "")
			case last.Restarts > 0:
				// It exited, and what was started again did not answer in time.
				why = exitFailure(r, last, exitsFirst(last))
			default:
				why = Fail("HEALTH_CHECK_FAILED", "service did not become HTTP-ready before the deadline")
			}
			m.failAndStop(r, key, why)
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(min(m.options.PollInterval, time.Second)):
		}
	}
}

// secrets reads the values for one start. A failure never quotes the store's
// error or a value, and it stops the start: a service is not run without the
// secrets it declares because the store could not be read.
func (m *Manager) secrets(ctx context.Context, r Record) (map[string]string, error) {
	store := m.secretSource()
	if len(r.Spec.Secrets) == 0 || store == nil {
		return nil, nil
	}
	if !m.Capabilities().Has(FeatureSecretsFile) {
		return nil, &Error{Code: "SECRETS_UNAVAILABLE", Message: "this platform's runner cannot deliver secrets; the service was not started", Retryable: true}
	}
	values, err := store.ServiceSecrets(ctx, SecretRequest{Owner: r.Owner, Unit: r.Unit, Session: r.Session, ServiceID: r.ServiceID, Names: slices.Clone(r.Spec.Secrets)})
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, &Error{Code: "SECRETS_UNAVAILABLE", Message: "the service's secrets could not be read; it was not started", Retryable: true}
	}
	delivered := map[string]string{}
	for _, name := range r.Spec.Secrets {
		value := values[name]
		if value == "" {
			continue
		}
		if len(value) > 64<<10 || strings.ContainsRune(value, 0) || !utf8.ValidString(value) {
			return nil, &Error{Code: "SECRETS_UNAVAILABLE", Message: "the value of secret " + name + " cannot be given to a process: it must be text of at most 64 KiB; the service was not started"}
		}
		delivered[name] = value
	}
	if len(delivered) == 0 {
		return nil, nil
	}
	return delivered, nil
}

func (m *Manager) saveInstance(r Record) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	cur, ok := m.disk.Records[r.ServiceID]
	if !ok || cur.Generation != r.Generation {
		return Fail("STALE_GENERATION", "instance generation changed")
	}
	cur.Instance = r.Instance
	cur.SourceDigest = r.SourceDigest
	cur.Revision++
	cur.UpdatedAt = m.now()
	return m.commitLocked(func(d *diskState) { d.Records[r.ServiceID] = cur })
}
func (m *Manager) failAndStop(r Record, key string, why error) {
	current, ok := m.current(r.ServiceID)
	if !ok || current.Generation != r.Generation || current.ControlID != r.ControlID {
		return
	}
	if current.State == "stopping" {
		m.completeOp(key, context.Canceled)
		return
	}
	current.State = "stopping"
	current.TerminalTarget = "failed"
	current.LastError = asError(why)
	if current.LastError.Code == "LEASE_EXPIRED" || !m.now().Before(current.LeaseExpiresAt) {
		current.TerminalTarget = "expired"
	}
	if m.saveRecord(current) != nil {
		return
	}
	m.stop(current, key, current.TerminalTarget)
}

func (m *Manager) stop(r Record, key, target string) {
	ctx, cancel := context.WithTimeout(m.ctx, 20*time.Second)
	defer cancel()
	revokeErr := m.options.Gateway.Revoke(ctx, r)
	stopErr := m.options.Runner.Stop(ctx, r)
	if m.ctx.Err() != nil {
		return
	}
	cur, ok := m.current(r.ServiceID)
	if !ok || cur.Generation != r.Generation || cur.ControlID != r.ControlID {
		return
	}
	if revokeErr != nil || stopErr != nil {
		cur.State = "stopping"
		cur.TerminalTarget = target
		if cur.LastError != nil && (cur.LastError.Code == "STORAGE_LIMIT_EXCEEDED" || cur.LastError.Code == "STORAGE_CHECK_UNAVAILABLE") {
			cause := *cur.LastError
			cause.Retryable = true
			cur.LastError = &cause
		} else {
			cur.LastError = &Error{Code: "STOP_UNCONFIRMED", Message: "service stop or access revocation was not confirmed", Retryable: true}
		}
		_ = m.saveRecord(cur)
		m.completeOp(key, cur.LastError)
		m.notify(cur)
		return
	}
	cur.State = target
	cur.Phase = ""
	cur.TerminalTarget = ""
	if cur.LastError != nil && (cur.LastError.Code == "STORAGE_LIMIT_EXCEEDED" || cur.LastError.Code == "STORAGE_CHECK_UNAVAILABLE") {
		cause := *cur.LastError
		cause.Retryable = false
		cur.LastError = &cause
	}
	_ = m.saveRecord(cur)
	if target == "failed" || (target == "expired" && key != "") {
		failure := cur.LastError
		if failure == nil {
			failure = &Error{Code: "START_FAILED", Message: "service failed"}
		}
		m.completeOp(key, failure)
	} else {
		m.completeOp(key, nil)
	}
	m.notify(cur)
}

// moveBackLocked restarts a stopped website whose last generation ran on the
// newer network, on a platform that was put back to peers that do not know it
// (see movedRecord). Its next generation runs on the older network, with the
// same service, lease and data. The last one was confirmed stopped by peers that
// knew it, and is not named to these, which could not read its record. It
// unlocks mu.
func (m *Manager) moveBackLocked(scope Scope, key, order string, record Record, replacement *Spec) (json.RawMessage, error) {
	old := record
	record = m.nextLocked(record, replacement)
	record.ControlID = key
	id, generation := record.ServiceID, record.Generation
	op := operation{Action: "restart", Digest: order, ServiceID: id, Generation: generation, Status: "accepted", Created: record.UpdatedAt}
	err := m.commitLocked(func(d *diskState) { remember(d, old); d.Records[id] = record; d.Operations[key] = op })
	if err == nil {
		m.queueLocked(id, func() { m.launch(scope, id, generation, key) })
	}
	m.mu.Unlock()
	if err != nil {
		return nil, err
	}
	m.notify(record)
	return receipt(record, operationID(key), true), nil
}

// nextLocked is the generation that follows a stopped one, to run what that one
// ran or a replacement.
func (m *Manager) nextLocked(r Record, replacement *Spec) Record {
	r.Generation++
	r.Revision++
	r.Instance = Instance{}
	r.State = "preparing"
	r.Phase = "snapshot"
	// A generation that ran a build result is restarted from the same result
	// (a restart with a specification that has build steps never comes here:
	// it is a build run). With a replacement specification the service runs
	// its source as it is from now on.
	if r.Artifact == nil || replacement != nil {
		r.Artifact, r.SourceDigest = nil, ""
	}
	r.LastError = nil
	r.LastHealth = nil
	r.TerminalTarget = ""
	if replacement != nil {
		r.Spec = *replacement
		r.SpecDigest = specDigest(*replacement)
	}
	r.UpdatedAt = m.now()
	r.Runtime = m.runtimeLocked(r)
	return r
}

func (m *Manager) restart(s Scope, old Record, key string, replacement *Spec) {
	m.stop(old, "", "stopped")
	r, ok := m.current(old.ServiceID)
	if !ok || r.State != "stopped" || !m.now().Before(r.LeaseExpiresAt) {
		m.completeOp(key, Fail("STOP_UNCONFIRMED", "old generation was not stopped"))
		return
	}
	m.mu.Lock()
	if m.fencedLocked(s) || m.disk.DeletingServices[r.ServiceID] || m.disk.Records[r.ServiceID].ControlID != key {
		m.mu.Unlock()
		m.completeOp(key, context.Canceled)
		return
	}
	old = r
	r = m.nextLocked(r, replacement)
	err := m.commitLocked(func(d *diskState) { remember(d, old); d.Records[r.ServiceID] = r })
	m.mu.Unlock()
	if err != nil {
		m.completeOp(key, err)
		return
	}
	m.launch(s, r.ServiceID, r.Generation, key)
	m.rollBackFailed(s, r.ServiceID, r.Generation, key)
}
func (m *Manager) renew(old Record, key string, seconds int) {
	r, ok := m.current(old.ServiceID)
	if !ok || r.Generation != old.Generation || r.State == "stopping" || r.State == "reconciling" || !active(r.State) || !m.now().Before(r.LeaseExpiresAt) {
		m.completeOp(key, Fail("LEASE_EXPIRED", "service cannot be renewed"))
		return
	}
	r.LeaseExpiresAt = m.now().Add(time.Duration(seconds) * time.Second)
	ctx, cancel := context.WithTimeout(m.ctx, 10*time.Second)
	defer cancel()
	err := m.options.Runner.Renew(ctx, r)
	if err == nil {
		err = m.saveRecord(r)
	}
	if err == nil {
		r, _ = m.current(r.ServiceID)
		err = m.options.Gateway.Apply(ctx, r)
		if err == nil && m.lifecycleURLs() {
			m.mu.Lock()
			for key, grant := range m.grants {
				if grant.ServiceID == r.ServiceID {
					grant.ExpiresAt = r.LeaseExpiresAt
					grant.LeaseExpiresAt = r.LeaseExpiresAt
					m.grants[key] = grant
				}
			}
			m.mu.Unlock()
		}
	}
	m.completeOp(key, err)
	if err == nil {
		m.notify(r)
	}
}
func (m *Manager) open(ctx context.Context, s Scope, r Record, key string) (json.RawMessage, error) {
	if r.PreviewID != "" {
		return nil, Fail("PERMISSION_DENIED", "open the workspace preview using its account-authorized address")
	}
	m.mu.Lock()
	if m.lifecycleURLs() {
		current, exists := m.disk.Records[r.ServiceID]
		if !exists || current.State != "ready" || !m.now().Before(current.LeaseExpiresAt) || m.fencedLocked(s) {
			m.mu.Unlock()
			return nil, Fail("SERVICE_NOT_READY", "website is not ready")
		}
		r = current
	}
	r.OperationID = strings.TrimPrefix(key, scopeKey(s)+":")
	epoch := m.grantEpoch
	m.mu.Unlock()
	// Names and other metadata can advance the registry revision independently
	// of periodic health checks. Publish that current revision before opening so
	// an immediate open after a rename never depends on the next health tick.
	if m.lifecycleURLs() {
		if err := m.options.Gateway.Apply(ctx, r); err != nil {
			m.invalidateGrantCache()
			m.completeOp(key, err)
			return nil, err
		}
	}
	g, err := m.options.Gateway.Open(ctx, r)
	if err != nil {
		var cause *Error
		if errors.As(err, &cause) && (cause.Code == "GATEWAY_UNAVAILABLE" || cause.Code == "CONTROL_SUPERSEDED") {
			m.invalidateGrantCache()
		}
		m.completeOp(key, err)
		return nil, err
	}
	m.mu.Lock()
	if epoch != m.grantEpoch {
		m.mu.Unlock()
		m.cleanupOpenGrant(ctx, r, g.GrantID)
		err = Fail("GRANT_EXPIRED", "gateway authority changed while opening preview; use a new operation_id")
		m.completeOp(key, err)
		return nil, err
	}
	cur, ok := m.disk.Records[r.ServiceID]
	if !ok || cur.Generation != r.Generation || cur.State != "ready" || m.fencedLocked(s) {
		m.mu.Unlock()
		m.cleanupOpenGrant(ctx, r, g.GrantID)
		err = Fail("SERVICE_NOT_READY", "service changed while opening preview")
		m.completeOp(key, err)
		return nil, err
	}
	u, parseErr := url.Parse(g.PreviewURL)
	pathPreview := parseErr == nil && IsPathPreviewURL(u)
	if parseErr != nil || !validManagedPreviewURL(u) {
		m.mu.Unlock()
		m.cleanupOpenGrant(ctx, r, g.GrantID)
		err = Fail("GATEWAY_UNAVAILABLE", "gateway returned an invalid preview origin")
		m.completeOp(key, err)
		return nil, err
	}
	if !pathPreview {
		domain := strings.ToLower(strings.SplitN(u.Hostname(), ".", 2)[1])
		known := false
		for _, d := range m.disk.PreviewDomains {
			if d == domain {
				known = true
			}
		}
		if !known {
			if err := m.commitLocked(func(d *diskState) { d.PreviewDomains = append(d.PreviewDomains, domain) }); err != nil {
				m.mu.Unlock()
				m.cleanupOpenGrant(ctx, r, g.GrantID)
				m.completeOp(key, err)
				return nil, err
			}
		}
	}
	m.grants[key] = g
	m.mu.Unlock()
	m.completeOp(key, nil)
	b, _ := json.Marshal(g)
	return b, nil
}

func (m *Manager) cleanupOpenGrant(ctx context.Context, r Record, grantID string) {
	// Legacy opens allocate a separate temporary grant. Lifecycle opens return
	// an address shared by every viewer for this lease; CloseGrant explicitly
	// rotates that whole address. A failed or superseded open must never revoke
	// an already shared website address as an incidental cleanup side effect.
	if m.lifecycleURLs() && r.LeaseID != "" {
		return
	}
	_ = m.options.Gateway.CloseGrant(ctx, r, grantID)
}

var previewURLPattern = regexp.MustCompile(`(?i)https?://[^\s"'<>)]+`)

// RedactPreviewURLs also works after restart: it remembers only the configured
// domains learned from signed grants, never persists bearer URLs or tokens.
func (m *Manager) RedactPreviewURLs(text string) string {
	text = RedactPathPreviewURLs(text)
	if m == nil {
		return text
	}
	m.mu.Lock()
	domains := append([]string(nil), m.disk.PreviewDomains...)
	m.mu.Unlock()
	text = previewURLPattern.ReplaceAllStringFunc(text, func(raw string) string {
		u, err := url.Parse(raw)
		if err != nil {
			return raw
		}
		host := strings.ToLower(u.Hostname())
		for _, domain := range domains {
			suffix := "." + domain
			if strings.HasSuffix(host, suffix) {
				label := strings.TrimSuffix(host, suffix)
				if label != "" && !strings.Contains(label, ".") {
					return "web-service:preview-redacted"
				}
			}
		}
		return raw
	})
	// The capability is the host's first label, and a host is also written
	// without its scheme, or with its slashes escaped inside tool JSON, where
	// the pass above does not see it. Path mode's reserved prefix is covered
	// in every spelling by RedactPathPreviewURLs; this is domain mode's.
	for _, domain := range domains {
		text = previewHostPattern(domain).ReplaceAllString(text, "${1}web-service:preview-redacted")
	}
	return text
}

// previewHostPattern matches a one-label host under domain, with an optional
// port and path, where no longer name continues it on the left.
func previewHostPattern(domain string) *regexp.Regexp {
	return regexp.MustCompile(`(?i)(^|[^a-z0-9.-])[a-z0-9-]+\.` + regexp.QuoteMeta(domain) + `(?::[0-9]+)?(?:/[^\s"'<>)\]]*)?`)
}

func (m *Manager) maintain() {
	defer m.wg.Done()
	ticker := time.NewTicker(m.options.PollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-m.ctx.Done():
			return
		case <-ticker.C:
			m.sweep()
		}
	}
}

// refreshCapabilitiesLocked asks again at intervals, so a runner or gateway
// that is replaced while the host keeps running is noticed. A deployment whose
// runner and gateway report no capabilities is never asked.
func (m *Manager) refreshCapabilitiesLocked(now time.Time) {
	_, runner := m.options.Runner.(CapabilityRunner)
	_, gateway := m.options.Gateway.(CapabilityGateway)
	if !runner && !gateway || m.refreshing || now.Before(m.nextCapabilities) {
		return
	}
	m.refreshing, m.nextCapabilities = true, now.Add(m.options.CapabilityInterval)
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		ctx, cancel := context.WithTimeout(m.ctx, 10*time.Second)
		defer cancel()
		_ = m.askCapabilities(ctx, true, true, false)
		m.mu.Lock()
		m.refreshing = false
		m.mu.Unlock()
	}()
}

func (m *Manager) sweep() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return
	}
	now := m.now()
	m.refreshCapabilitiesLocked(now)
	m.sweepPreviewsLocked(now)
	m.settleAbandonedLocked(now)
	m.reconcileLocked(now)
	m.collectLocked(now)
	for id, r := range m.disk.Records {
		if r.PreviewID != "" && !m.view.Has(FeatureWorkspacePreview) {
			continue
		}
		if m.busy[id] > 0 {
			continue
		}
		if m.disk.DeletingServices[id] {
			m.queueLocked(id, func() { _ = m.attemptServiceDeletion(id) })
			continue
		}
		if m.fencedLocked(scopeOf(r)) {
			m.queueLocked(id, func() {
				ctx, cancel := context.WithTimeout(m.ctx, 30*time.Second)
				defer cancel()
				_ = m.deleteRecord(ctx, r)
			})
			continue
		}
		if restart, pending := m.disk.PolicyRestarts[id]; pending && (restart.State == "accepted" || restart.State == "running") && "settings:"+restart.OperationID == r.ControlID {
			key := r.ControlID
			m.queueLocked(id, func() { m.runSettingsRestart(id, key) })
			continue
		}
		if !active(r.State) {
			continue
		}
		if !now.Before(r.LeaseExpiresAt) {
			r.State = "stopping"
			r.TerminalTarget = "expired"
			if err := m.commitLocked(func(d *diskState) { d.Records[id] = r }); err == nil {
				m.queueLocked(id, func() { m.stop(r, "", "expired") })
			}
			continue
		}
		if r.State == "stopping" {
			target := r.TerminalTarget
			if target == "" {
				target = "stopped"
			}
			m.queueLocked(id, func() { m.stop(r, "", target) })
			continue
		}
		if m.pending[id] != "" && r.Instance == (Instance{}) && (r.State == "preparing" || r.State == "reconciling") {
			continue // a build run is about to start it; there is nothing to check yet
		}
		if !now.Before(m.nextHealth[id]) {
			m.nextHealth[id] = now.Add(m.options.HealthInterval)
			m.queueLocked(id, func() { m.check(r) })
		}
	}
	for key, g := range m.grants {
		if !now.Before(g.ExpiresAt) {
			delete(m.grants, key)
		}
	}
}

// Temporary measurement failures are independent of process/HTTP readiness.
// Older runners returned them in LastError, so accept that wire shape too.
func applyStorageStatus(rec *Record, state RuntimeStatus) {
	if state.Storage != nil {
		rec.Storage = state.Storage
	}
	rec.StorageWarning = state.StorageWarning
	if storageWarning(state.LastError) {
		warning := *state.LastError
		warning.Retryable = true
		rec.StorageWarning = &warning
	}
	if state.Running && storageWarning(rec.LastError) {
		rec.LastError = nil
	}
}

func (m *Manager) check(old Record) {
	ctx, cancel := context.WithTimeout(m.ctx, 10*time.Second)
	defer cancel()
	state, err := m.options.Runner.Inspect(ctx, old)
	r, ok := m.current(old.ServiceID)
	if !ok || r.Generation != old.Generation || r.State == "stopping" {
		return
	}
	if err != nil {
		r.State = "reconciling"
		r.LastError = asError(err)
		_ = m.saveRecord(r)
		r, _ = m.current(r.ServiceID)
		_ = m.options.Gateway.Apply(ctx, r)
		m.notify(r)
		return
	}
	applyStorageStatus(&r, state)
	if storageFailure(state.LastError) || storageWarning(state.LastError) && !state.Running {
		// A runner may already have stopped/deleted the container independently.
		// Preserve its durable reason before absence is classified as interrupted;
		// Stop still confirms cleanup and revocation before releasing the quota.
		if m.saveRecord(r) == nil {
			m.failAndStop(r, "", state.LastError)
		}
		return
	}
	if !state.Exists {
		r.State = "stopping"
		r.TerminalTarget = "interrupted"
		_ = m.saveRecord(r)
		m.stop(r, "", "interrupted")
		return
	}
	r.Instance = state.Instance
	m.observed(r, state)
	if state.GaveUp || !state.Running && r.Runtime.Restart != RestartOnFailure {
		m.failAndStop(r, "", exitFailure(r, state, "website process exited"))
		return
	}
	if m.neverUp(r, state) {
		// The host was restarted while it started.
		m.failAndStop(r, "", exitFailure(r, state, exitsFirst(state)))
		return
	}
	if !state.Running {
		// The container is between two runs: its supervisor, or Docker's restart
		// policy, is bringing the process back. That is not a failure.
		r.State = "degraded"
		r.LastError = restartingNote(r, state)
		if m.saveRecord(r) == nil {
			r, _ = m.current(r.ServiceID)
			_ = m.options.Gateway.Apply(ctx, r)
			m.notify(r)
		}
		return
	}
	if r.State == "reconciling" {
		if err = m.options.Gateway.Preflight(ctx); err != nil {
			m.invalidateGrantCache()
			r.LastError = asError(err)
			_ = m.saveRecord(r)
			return
		}
		m.mu.Lock()
		m.nextCapabilities = time.Time{} // control is back; see invalidateGrantCache
		m.mu.Unlock()
	}
	if err = m.options.Gateway.Apply(ctx, r); err != nil {
		var refused *Error
		if errors.As(err, &refused) && refused.Code == "INVALID_ROUTE" && r.Runtime.Network == NetworkLoopback {
			// The gateway checks a loopback generation's address against the
			// website pool. A refusal that stays is final for this generation
			// (the pool was changed under it), so say so instead of reconciling
			// for ever. One refusal alone may be a momentary reading.
			m.mu.Lock()
			if m.refusals == nil {
				m.refusals = map[string]int{}
			}
			m.refusals[r.ServiceID]++
			final := m.refusals[r.ServiceID] >= 3
			m.mu.Unlock()
			if final {
				m.failAndStop(r, "", &Error{Code: "INVALID_ROUTE", Message: "the gateway refuses this service's address: it is outside the website pool now in use. Start the service again to give it an address in that pool"})
				return
			}
		}
		m.invalidateGrantCache()
		r.State = "reconciling"
		r.LastError = asError(err)
		_ = m.saveRecord(r)
		return
	}
	h, err := m.options.Gateway.Probe(ctx, r)
	good := err == nil && h.UpstreamStatus >= 200 && h.UpstreamStatus < 300 && h.GatewayStatus >= 200 && h.GatewayStatus < 300
	m.mu.Lock()
	delete(m.refusals, r.ServiceID) // the route was accepted
	if m.restarts == nil {
		m.restarts = map[string]int{}
	}
	if good {
		m.successes[r.ServiceID]++
		m.failures[r.ServiceID] = 0
		m.restarts[r.ServiceID] = state.Restarts
	} else {
		m.failures[r.ServiceID]++
		m.successes[r.ServiceID] = 0
	}
	successes, failures := m.successes[r.ServiceID], m.failures[r.ServiceID]
	// Restarted since it last answered: it is not answering because it is
	// being brought back.
	restarting := state.Restarts > m.restarts[r.ServiceID]
	m.mu.Unlock()
	if good {
		r.LastHealth = &h
		if r.State == "reconciling" || r.State == "starting" || r.State == "preparing" || (r.State == "degraded" && successes >= 2) {
			r.State = "ready"
			r.LastError = nil
		}
	} else if failures >= 3 || r.State == "reconciling" {
		r.State = "degraded"
		r.LastError = &Error{Code: "HEALTH_CHECK_FAILED", Message: "website HTTP health check failed", Retryable: true}
		if restarting {
			r.LastError = restartingNote(r, state)
		}
	}
	if m.saveRecord(r) == nil {
		r, _ = m.current(r.ServiceID)
		_ = m.options.Gateway.Apply(ctx, r)
		if good && r.State == "ready" {
			m.released(r)
		}
		m.notify(r)
	}
}

// AdoptService keeps a conversation's website as a standing service of a unit.
// The service keeps its ID, its session column and its lease ID, so its
// container, data and address stay exactly as they are, and nothing is
// restarted. From then on only the unit's scope reaches it, it no longer goes
// with its conversation, and its lifetime becomes a standing service's. The
// restart mode of a standing service applies from its next generation.
func (m *Manager) AdoptService(ctx context.Context, scope Scope, id, unit string) (json.RawMessage, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	scope, err := checkScope(scope)
	if err != nil {
		return nil, err
	}
	if scope.Unit != "" || !unitName.MatchString(unit) || !operationName.MatchString(id) {
		return nil, Fail("INVALID_ARGUMENT", "keeping a website needs its conversation's scope, its service ID and a valid service unit")
	}
	target := scope
	target.Unit = unit
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil, Fail("FEATURE_DISABLED", "service manager is closed")
	}
	if m.fencedLocked(scope) {
		m.mu.Unlock()
		return nil, Fail("NOT_FOUND", "conversation has been deleted")
	}
	r, err := m.ownedLocked(scope, id)
	if err == nil && m.disk.DeletingServices[id] {
		err = deletionPending()
	}
	if err == nil && !m.view.Negotiated {
		err = contractUnavailable("a standing service")
	}
	for _, other := range m.disk.Records {
		if err == nil && other.Owner == scope.Owner && other.Unit == unit && other.Spec.Name == r.Spec.Name {
			err = Fail("SERVICE_ALREADY_EXISTS", "this service unit already has a service in that slot")
		}
	}
	if err == nil {
		// It keeps the place in the platform total it already has.
		err = m.quotaLocked(target, true, false)
	}
	if err != nil {
		m.mu.Unlock()
		return nil, err
	}
	r.Unit = unit
	r.Revision++
	r.UpdatedAt = m.now()
	seconds, _ := standingLease(0, m.policyLocked())
	extend := active(r.State) && r.State != "stopping" && r.State != "reconciling" && m.now().Before(r.LeaseExpiresAt)
	key := scopeKey(target) + ":" + randomID("keep_")
	err = m.commitLocked(func(d *diskState) {
		d.Records[id] = r
		if extend {
			d.Operations[key] = operation{Action: "renew", Digest: digest([]any{"keep", unit}), ServiceID: id, Generation: r.Generation, Status: "accepted", Created: m.now()}
		}
	})
	if err == nil && extend {
		m.queueLocked(id, func() { m.renew(r, key, seconds) })
	}
	m.mu.Unlock()
	if err != nil {
		return nil, err
	}
	m.notify(r)
	return PublicRecord(r), nil
}

// DeleteSession removes a conversation's websites with their data. A standing
// service that was kept from the conversation is not one of them.
func (m *Manager) DeleteSession(ctx context.Context, owner, sid string) error {
	s := Scope{Owner: owner, Session: sid}
	m.mu.Lock()
	err := m.commitLocked(func(d *diskState) { d.Deleted[scopeKey(s)] = true })
	records := m.cancelLaunchesLocked(func(r Record) bool { return owns(s, r) })
	m.dropRunsLocked(func(run *hostRun) bool {
		return run.ServiceID == "" && run.Owner == owner && run.Session == sid && run.Unit == ""
	})
	m.mu.Unlock()
	if err != nil {
		return err
	}
	return m.deleteRecords(ctx, records)
}

func (m *Manager) cancelLaunchesLocked(selected func(Record) bool) []Record {
	records := []Record{}
	for _, r := range m.disk.Records {
		if selected(r) {
			records = append(records, r)
			if c := m.launchCancel[r.ServiceID]; c != nil {
				c()
			}
			m.cancelDataLocked(r.ServiceID, true)
		}
	}
	return records
}

func (m *Manager) deleteRecords(ctx context.Context, records []Record) error {
	for _, r := range records {
		m.mu.Lock()
		lock := m.serviceLockLocked(r.ServiceID)
		m.mu.Unlock()
		lock.Lock()
		if current, ok := m.current(r.ServiceID); ok {
			r = current
		}
		err := m.deleteRecord(ctx, r)
		lock.Unlock()
		if err != nil {
			return err
		}
	}
	return nil
}

// DeleteOwner fences even previously bound/in-flight Agent backends before
// attempting cleanup. It changes no account/session/source-file retention.
// An account's standing services are removed with it.
func (m *Manager) DeleteOwner(ctx context.Context, owner string) error {
	if owner == "" {
		return Fail("PERMISSION_DENIED", "owner is required")
	}
	m.mu.Lock()
	err := m.commitLocked(func(d *diskState) { d.DeletedOwners[owner] = true })
	sessions := map[string]bool{}
	for _, r := range m.disk.Records {
		if r.Owner == owner && r.Unit == "" {
			sessions[r.Session] = true
		}
	}
	standing := m.cancelLaunchesLocked(func(r Record) bool { return r.Owner == owner && r.Unit != "" })
	m.dropRunsLocked(func(run *hostRun) bool { return run.ServiceID == "" && run.Owner == owner })
	m.mu.Unlock()
	if err != nil {
		return err
	}
	var failures []error
	for sid := range sessions {
		if err := m.DeleteSession(ctx, owner, sid); err != nil {
			failures = append(failures, err)
		}
	}
	for _, r := range standing {
		if err := m.deleteRecords(ctx, []Record{r}); err != nil {
			failures = append(failures, err)
		}
	}
	return errors.Join(failures...)
}

func (m *Manager) deleteRecord(ctx context.Context, r Record) error {
	current, exists := m.current(r.ServiceID)
	if !exists {
		return nil
	}
	if current.Generation != r.Generation {
		return Fail("STALE_GENERATION", "cleanup generation changed")
	}
	// Even an unavailable gateway must not prevent stopping the runtime. Data
	// is removed only after both shutdown and access revocation are confirmed.
	revokeErr := m.options.Gateway.Revoke(ctx, r)
	stopErr := m.options.Runner.Stop(ctx, r)
	if err := errors.Join(revokeErr, stopErr); err != nil {
		return err
	}
	if err := m.options.Runner.DeleteData(ctx, r); err != nil {
		return err
	}
	m.mu.Lock()
	current, exists = m.disk.Records[r.ServiceID]
	if !exists || current.Generation != r.Generation {
		m.mu.Unlock()
		return Fail("STALE_GENERATION", "cleanup generation changed")
	}
	err := m.commitLocked(func(d *diskState) {
		delete(d.Records, r.ServiceID)
		delete(d.History, r.ServiceID)
		delete(d.PolicyRestarts, r.ServiceID)
		delete(d.DeletingServices, r.ServiceID)
		delete(d.Configs, r.ServiceID)
		delete(d.Releases, r.ServiceID)
		delete(d.Held, r.ServiceID)
		delete(d.Restores, r.ServiceID)
		forgetEgress(d)
	})
	if err == nil {
		// Its build runs go with it, and its results at the next maintenance round.
		m.dropRunsLocked(func(run *hostRun) bool { return run.ServiceID == r.ServiceID })
		m.nextCollect = time.Time{}
		for key, grant := range m.grants {
			if grant.ServiceID == r.ServiceID {
				delete(m.grants, key)
			}
		}
		delete(m.nextHealth, r.ServiceID)
		delete(m.failures, r.ServiceID)
		delete(m.successes, r.ServiceID)
		delete(m.reports, r.ServiceID)
		delete(m.usage, r.ServiceID)
		delete(m.restarts, r.ServiceID)
		delete(m.refusals, r.ServiceID)
	}
	m.mu.Unlock()
	if err == nil {
		// This transient final view prevents late pre-delete events from bringing
		// the service back in another open client. It is never stored as a site.
		current.State, current.Phase = "stopped", "deleted"
		current.LastError = nil
		current.TerminalTarget = ""
		current.Revision++
		current.UpdatedAt = m.now()
		m.notify(current)
	}
	return err
}
func (m *Manager) Close() error {
	m.mu.Lock()
	if !m.closed {
		m.closed = true
		m.cancel()
	}
	m.mu.Unlock()
	m.wg.Wait()
	return nil
}

var _ Backend = (*boundBackend)(nil)
