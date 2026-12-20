package webservice

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

// A build is a job on the runner. A build run is the host's account of one
// order: read the source, have the runner build or test it, and, when the
// order says so, put the result into use. The running generation of a service
// keeps serving while its next version is built; it is stopped only once there
// is a result to start, and if that result does not answer in time the last
// one that did is started again.
//
// Runs are kept one file each under builds/ in the manager's private root, so
// that a build that takes minutes never rewrites the service registry and one
// that outlives the host process is picked up again by the next.

// What a run is for.
const (
	PurposeArtifact = "artifact"
	PurposeTest     = "test"
)

// BuildRun.State values. A run is over in the last four.
const (
	RunPreparing  = "preparing"  // reading the source and handing it to the runner
	RunQueued     = "queued"     // the runner has it and has not begun
	RunBuilding   = "building"   // build steps are running
	RunTesting    = "testing"    // test steps are running
	RunActivating = "activating" // the result is being put into use
	RunSucceeded  = "succeeded"
	RunFailed     = "failed"
	RunTimedOut   = "timed-out"
	RunCancelled  = "cancelled"
)

// BuildRunStep.Kind and BuildRunStep.State values.
const (
	StepSource = "source" // the project is read and sent to the runner
	StepBuild  = "build"  // one of the specification's build steps
	StepTest   = "test"   // one of its test steps
	StepStart  = "start"  // the running generation is stopped and the new one started and checked

	StepPending   = "pending"
	StepRunning   = "running"
	StepSucceeded = "succeeded"
	StepFailed    = "failed"
	StepCancelled = "cancelled"
	StepSkipped   = "skipped"
)

// Error codes of build runs, beside the runner's own (see types.go).
const (
	CodeTestsFailed       = "TESTS_FAILED"
	CodeBuildNotCancelled = "BUILD_NOT_CANCELLABLE"
	CodeStartInterrupted  = "START_INTERRUPTED"
)

// BuildOrder asks for a project's build or test steps to be run without
// changing what any service runs. It is what an Agent's build and test of a
// working copy come to; Deploy is the order that also puts the result into
// use. The source of a standing service without build steps is collected and
// checked as a deploy of it would be (see Deploy).
type BuildOrder struct {
	// OperationID makes the order idempotent: repeating it returns the run it
	// started, and reusing it for another order is refused.
	OperationID string
	// ServiceID names the service the source belongs to, when there is one. It
	// selects that service's dependency cache on the runner; nothing about the
	// service is changed.
	ServiceID string
	// Spec is the complete specification. Its ProjectRoot is read under the
	// scope's Workspace; its Build and Artifact, or its Test, are what is run.
	Spec Spec
	// Purpose is PurposeArtifact (the default) or PurposeTest.
	Purpose string
	// Test also runs Spec.Test after a build. A test that does not pass fails
	// the run.
	Test bool
}

// DeployOrder asks for a project to be built and put into use: the new version
// of an existing service, or a new service in the slot Spec.Name.
type DeployOrder struct {
	OperationID string
	// ServiceID is the service to replace; empty starts a new one, exactly as
	// the start action does.
	ServiceID string
	// Spec is the complete specification the service runs with from now on.
	// For an existing service its Name and LeaseSeconds are ignored: a new
	// version changes neither the slot nor the lease.
	Spec Spec
	// Test runs Spec.Test after the build and before anything is stopped; a
	// test that does not pass leaves the running version as it is.
	Test bool
	// Config are the service's own settings from now on, in place of the ones it
	// had; nil leaves those. They are saved when the order is accepted, and the
	// generation it starts has them.
	Config *ServiceConfig
}

// ActivateOrder asks for a build result the host still keeps to be put into
// use without building: going back to an earlier version.
type ActivateOrder struct {
	OperationID string
	ServiceID   string
	// Artifact is the result, as a finished run's Result gives it.
	Artifact ArtifactRef
	// Spec is the specification to run it with. Nil means the one it last ran
	// with, which the host knows only for the results it keeps on its own
	// account (see Results).
	Spec *Spec
	// Config is as in DeployOrder.
	Config *ServiceConfig
}

// BuildRun is the state of one order, from its receipt to its end.
type BuildRun struct {
	ID          string `json:"build_id"`
	ServiceID   string `json:"service_id,omitempty"`
	Name        string `json:"name,omitempty"`
	OperationID string `json:"operation_id,omitempty"`
	Purpose     string `json:"purpose"`
	// Activate is set when the run ends by putting its result into use.
	Activate bool   `json:"activate,omitempty"`
	State    string `json:"state"`
	// Steps lists what the run does in order: the source, each build step,
	// each test step, and the start. Their times say how long each took.
	Steps []BuildRunStep `json:"steps"`
	// Source is what was sent to the runner.
	Source *SourceReceipt `json:"source,omitempty"`
	// Reused reports that the runner already had the result of the same
	// source, steps and toolchains, and built nothing.
	Reused bool `json:"reused,omitempty"`
	// Artifact describes the build's result, and Result names it for
	// ActivateOrder and HoldResults.
	Artifact   *ArtifactInfo     `json:"artifact,omitempty"`
	Result     *ArtifactRef      `json:"result,omitempty"`
	Toolchains map[string]string `json:"toolchains,omitempty"`
	Tests      *TestSummary      `json:"tests,omitempty"`
	// Generation is the service generation that runs, or was to run, the result.
	Generation int `json:"generation,omitempty"`
	// Error is why a run that is over did not succeed. Excerpt holds the last
	// lines the failed step printed; the whole output is read with BuildRunLogs.
	Error   *Error `json:"error,omitempty"`
	Excerpt string `json:"excerpt,omitempty"`
	// Missing are the dependencies that the build of a run that failed did not
	// get, and what it could have instead (build_missing.go).
	Missing []MissingDependency `json:"missing,omitempty"`
	// Rollback is set when the new version did not answer and the last one
	// that had was started again.
	Rollback   *BuildRollback `json:"rollback,omitempty"`
	CreatedAt  time.Time      `json:"created_at"`
	UpdatedAt  time.Time      `json:"updated_at"`
	FinishedAt time.Time      `json:"finished_at,omitzero"`
}

// Over reports whether the run has ended.
func (r BuildRun) Over() bool {
	return r.State == RunSucceeded || r.State == RunFailed || r.State == RunTimedOut || r.State == RunCancelled
}

// BuildRunStep is one line of a run's progress.
type BuildRunStep struct {
	Kind string `json:"kind"`
	// Name is the runner's name for a build or test step, or its command.
	Name      string   `json:"name"`
	Toolchain string   `json:"toolchain,omitempty"`
	Argv      []string `json:"argv,omitempty"`
	State     string   `json:"state"`
	ExitCode  int      `json:"exit_code,omitempty"`
	// StartedAt and FinishedAt are zero until the step starts and ends.
	StartedAt  time.Time `json:"started_at,omitzero"`
	FinishedAt time.Time `json:"finished_at,omitzero"`
	LogBytes   int64     `json:"log_bytes,omitempty"`
}

// BuildRollback records a version that was given up and what happened next.
type BuildRollback struct {
	// State is "restoring" while the earlier result is being started,
	// "restored" once it answers, and "failed" if it does not either.
	State string `json:"state"`
	// Reason is why the new version was given up, and FailedGeneration the
	// generation that ran it; its record is kept in the service's history.
	Reason           *Error `json:"reason"`
	FailedGeneration int    `json:"failed_generation"`
	// Generation runs the restored result, which is Artifact.
	Generation int          `json:"generation,omitempty"`
	Artifact   *ArtifactRef `json:"artifact,omitempty"`
	// WaitedSeconds is how long the new version was given to answer.
	// DownSeconds is how long the service did not answer at all: from the
	// stop of the generation that was running to the restored one's answer.
	WaitedSeconds float64 `json:"waited_seconds"`
	DownSeconds   float64 `json:"down_seconds,omitempty"`
	// Error is why restoring failed.
	Error *Error `json:"error,omitempty"`
}

// BuildRunEvent is what SubscribeBuildRuns delivers: a run after each change,
// with the private scope it belongs to so that a listener can route it. For a
// run of a service that is the service's scope as it is now, which for a
// website that was kept is its unit's; for a run of no service it is the scope
// that ordered it.
type BuildRunEvent struct {
	Owner, Session, Unit string
	Run                  BuildRun
}

// Release is a build result that a generation of a service ran and answered
// its health check with, together with the specification it ran under. The
// newest one that is not what just failed is what a rollback starts.
type Release struct {
	Artifact     ArtifactRef `json:"artifact"`
	Spec         Spec        `json:"spec"`
	SpecDigest   string      `json:"spec_digest"`
	SourceDigest string      `json:"source_digest,omitempty"`
	Generation   int         `json:"generation"`
	At           time.Time   `json:"at"`
}

// knownArtifact is a build result the runner holds for an owner: the build
// that made it or was last answered with it, and when the host was last told
// so. BuildID is empty for one that was found on the runner.
type knownArtifact struct {
	BuildID string    `json:"build_id"`
	At      time.Time `json:"at"`
}

// abandonedBuild is a runner build the host stopped waiting for before it
// heard how the build ended.
type abandonedBuild struct {
	Owner string    `json:"owner"`
	At    time.Time `json:"at"`
}

// ServiceResults is what the host keeps of a service's build results.
type ServiceResults struct {
	// Current is what the running generation was started from, if anything.
	Current *ArtifactRef `json:"current,omitempty"`
	// Releases are the results that answered, newest first: at most the
	// current one and the one before it. The host keeps these on its own.
	Releases []Release `json:"releases"`
	// Held are the digests kept because HoldResults asked for them.
	Held []string `json:"held"`
}

// hostRun is a run with what the host needs to carry it out. It is the
// content of the run's file.
type hostRun struct {
	BuildRun
	FileVersion int    `json:"file_version"`
	Owner       string `json:"owner"`
	Session     string `json:"session"`
	Unit        string `json:"unit,omitempty"`
	Workspace   string `json:"workspace,omitempty"`
	// Key is the operation the run completes, empty for a run that changes no
	// service. Order is the digest of what was asked, for idempotency, and
	// Subject what the run is about: one unfinished run of a kind per subject.
	Key     string `json:"key,omitempty"`
	Slot    string `json:"slot,omitempty"`
	Order   string `json:"order"`
	Subject string `json:"subject"`
	Spec    Spec   `json:"spec"`
	Tested  bool   `json:"tested,omitempty"`
	// Fresh is set when the service generation was created for this run and
	// has never run; otherwise the run replaces a generation that is running.
	Fresh bool `json:"fresh,omitempty"`
	// Preset is a result that was given with the order instead of being built,
	// and PresetSource the digest of the source it was made from, where the
	// host knows it.
	Preset       *ArtifactRef `json:"preset,omitempty"`
	PresetSource string       `json:"preset_source,omitempty"`
	// Collect is set when the run's result is the source as it is: a standing
	// service without build steps, built by a build without steps.
	Collect bool `json:"collect,omitempty"`
	// Parts are the runner builds the run consists of, by purpose.
	Parts map[string]*runPart `json:"parts,omitempty"`
	// StoppedAt is when the generation that was running was stopped, and
	// LaunchedAt when the new one was started.
	StoppedAt  time.Time `json:"stopped_at,omitzero"`
	LaunchedAt time.Time `json:"launched_at,omitzero"`
	// Cancelled is set once a cancel was asked for.
	Cancelled bool `json:"cancelled,omitempty"`

	done chan struct{}
	// replaced is set when a later request took over the service this run was
	// to change. The run ends as soon as it notices.
	replaced bool
}

// runPart is one build on the runner. Sent is set once the runner has the
// source or said it needs none; from then on the build can be followed by its
// ID alone, which is what lets a run outlive the host process.
type runPart struct {
	BuildID string `json:"build_id"`
	Sent    bool   `json:"sent,omitempty"`
	Done    bool   `json:"done,omitempty"`
}

func (r *hostRun) scope() Scope {
	return Scope{Owner: r.Owner, Session: r.Session, Unit: r.Unit, Workspace: r.Workspace}
}

// public is the run as it may leave the host: a deep copy without the scope,
// the workspace path or the operation key.
func (r *hostRun) public() BuildRun {
	data, _ := json.Marshal(r.BuildRun)
	var out BuildRun
	_ = json.Unmarshal(data, &out)
	if out.Steps == nil {
		out.Steps = []BuildRunStep{}
	}
	return out
}

func (r *hostRun) builds() bool {
	return r.Purpose == PurposeArtifact && r.Preset == nil && (len(r.Spec.Build) > 0 || r.Collect)
}

// artifact is what the runner is to keep of the run's build: what the
// specification says, or, of a service that builds nothing and says nothing,
// its whole source.
func (r *hostRun) artifact() *ArtifactSpec {
	if r.Spec.Artifact == nil && r.Collect {
		return &ArtifactSpec{Include: []string{"."}}
	}
	return r.Spec.Artifact
}

// collectsLocked reports that a service's result is its source as it is. That
// is so for a standing service without build steps, where the platform can
// keep one; a conversation's website is started from its source.
func (m *Manager) collectsLocked(scope Scope, spec Spec) bool {
	return scope.Unit != "" && len(spec.Build) == 0 && m.view.SourceArtifacts()
}

// sourceOfLocked is the digest of the source that a service's result was made
// from, empty when nothing about the service says so any more.
func (m *Manager) sourceOfLocked(r Record, digest string) string {
	if r.Artifact != nil && r.Artifact.Digest == digest {
		return r.SourceDigest
	}
	for _, release := range m.disk.Releases[r.ServiceID] {
		if release.Artifact.Digest == digest {
			return release.SourceDigest
		}
	}
	return ""
}

// runsKeptResultLocked reports that a service runs a build result that is
// still kept, so that it can be started again without reading any source.
func (m *Manager) runsKeptResultLocked(r Record) bool {
	if r.Artifact == nil || !m.view.Negotiated || !m.view.Has(FeatureArtifactLaunch) {
		return false
	}
	_, kept := m.disk.Artifacts[r.Owner][r.Artifact.Digest]
	return kept
}

func (r *hostRun) tests() bool {
	return (r.Purpose == PurposeTest || r.Tested) && len(r.Spec.Test) > 0
}

const (
	hostBuildsDir = "builds"
	// A run's file is a few kilobytes; anything larger is not one.
	runFileLimit = 4 << 20
	// Finished runs are kept this long and this many per subject.
	runRetention = 14 * 24 * time.Hour
	runsKept     = 20
	// A build of a service's source that was put into use nowhere keeps its
	// result this long, for the deploy of the same source that usually follows:
	// the runner answers that one with the result instead of building again.
	loneResultKept = 24 * time.Hour
	// A build the host gave up without hearing how it ended is asked about for
	// this long. A build may take that long at most.
	abandonedKept = 24 * time.Hour
	excerptBytes  = 2000
	excerptLines  = 30
)

var (
	runIDForm = regexp.MustCompile(`^bld_[0-9a-f]{32}$`)
	// A result is named by the SHA-256 of what it holds.
	resultDigestForm = regexp.MustCompile(`^[a-f0-9]{64}$`)
)

func newRunID() string { return randomID("bld_") }

// ---- the run store ----

func (m *Manager) saveRunLocked(run *hostRun) error {
	run.FileVersion = 1
	data, err := json.Marshal(run)
	if err != nil {
		return err
	}
	if len(data) > runFileLimit {
		return errors.New("build run exceeds storage bound")
	}
	dir := filepath.Join(m.options.Root, hostBuildsDir)
	if err = os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".run-*")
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
	return os.Rename(temporary, filepath.Join(dir, run.ID+".json"))
}

// loadRuns reads the runs a previous process left. A file that cannot be read
// is skipped: a damaged account of a build must not keep the websites from
// being managed.
func (m *Manager) loadRuns() {
	dir := filepath.Join(m.options.Root, hostBuildsDir)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasPrefix(name, ".run-") {
			_ = os.Remove(filepath.Join(dir, name))
			continue
		}
		id := strings.TrimSuffix(name, ".json")
		if !runIDForm.MatchString(id) || id == name {
			continue
		}
		info, err := entry.Info()
		if err != nil || !info.Mode().IsRegular() || info.Size() > runFileLimit {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			continue
		}
		var run hostRun
		if json.Unmarshal(data, &run) != nil || run.FileVersion != 1 || run.ID != id || run.Owner == "" || run.Session == "" {
			continue
		}
		run.done = make(chan struct{})
		if run.Over() {
			close(run.done)
		}
		m.runs[id] = &run
		if run.Key != "" {
			m.runKeys[run.Key] = id
		}
		if !run.Over() && run.Activate && run.ServiceID != "" {
			m.pending[run.ServiceID] = id
		}
	}
}

// followBuildsAgain takes the builds that unfinished runs go on with off the
// list of builds that were given up. A host that is closed while it gives one
// up has not ended its run, and the next one would stop the very build the run
// follows. A run that was cancelled gives its build up again by itself.
func (m *Manager) followBuildsAgain() {
	m.mu.Lock()
	defer m.mu.Unlock()
	followed := []string{}
	for _, run := range m.runs {
		if run.Over() {
			continue
		}
		for _, part := range run.Parts {
			if _, listed := m.disk.Abandoned[part.BuildID]; listed && part.Sent && !part.Done {
				followed = append(followed, part.BuildID)
			}
		}
	}
	if len(followed) == 0 {
		return
	}
	_ = m.commitLocked(func(d *diskState) {
		for _, id := range followed {
			delete(d.Abandoned, id)
		}
	})
}

// resumeRuns takes up the runs that were not over when the previous process
// stopped. One whose source never reached the runner cannot be continued.
func (m *Manager) resumeRuns() {
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, run := range m.runs {
		if run.Over() {
			continue
		}
		m.wg.Add(1)
		if run.State == RunActivating {
			go m.resumeActivation(id)
		} else {
			go m.driveRun(id)
		}
	}
}

// changeRun applies a change to a run, stores it and tells the listeners.
func (m *Manager) changeRun(id string, change func(*hostRun)) {
	m.mu.Lock()
	run := m.runs[id]
	if run == nil {
		m.mu.Unlock()
		return
	}
	event := m.changeRunLocked(run, change)
	m.mu.Unlock()
	m.publishRun(event)
}

func (m *Manager) changeRunLocked(run *hostRun, change func(*hostRun)) BuildRunEvent {
	change(run)
	run.UpdatedAt = m.now()
	_ = m.saveRunLocked(run)
	event := BuildRunEvent{Owner: run.Owner, Session: run.Session, Unit: run.Unit, Run: run.public()}
	// A run follows its service (see runVisibleLocked): a website that was
	// kept while it was being built is its unit's from then on.
	if r, ok := m.disk.Records[run.ServiceID]; ok && run.ServiceID != "" {
		event.Owner, event.Session, event.Unit = r.Owner, r.Session, r.Unit
	}
	return event
}

func (m *Manager) publishRun(event BuildRunEvent) {
	m.subscriberMu.Lock()
	listeners := make([]func(BuildRunEvent), 0, len(m.runListeners))
	for _, listener := range m.runListeners {
		listeners = append(listeners, listener)
	}
	m.subscriberMu.Unlock()
	for _, listener := range listeners {
		listener(event)
	}
}

// SubscribeBuildRuns adds a listener that is told of every change to every
// run: each step that starts or ends, and the end of the run. The returned
// function removes it. The event names the private scope the run belongs to;
// pass only its Run on.
func (m *Manager) SubscribeBuildRuns(listener func(BuildRunEvent)) (cancel func()) {
	m.subscriberMu.Lock()
	defer m.subscriberMu.Unlock()
	if m.runListeners == nil {
		m.runListeners = map[int]func(BuildRunEvent){}
	}
	m.nextSubscriber++
	id := m.nextSubscriber
	m.runListeners[id] = listener
	return func() {
		m.subscriberMu.Lock()
		defer m.subscriberMu.Unlock()
		delete(m.runListeners, id)
	}
}

// finishRun ends a run. Steps that never started are marked as skipped, or as
// cancelled when the run was.
func (m *Manager) finishRun(id, state string, failure *Error) {
	m.mu.Lock()
	run := m.runs[id]
	if run == nil || run.Over() {
		m.mu.Unlock()
		return
	}
	event := m.changeRunLocked(run, func(run *hostRun) {
		now := m.now()
		run.State, run.FinishedAt = state, now
		if failure != nil {
			copied := *failure
			run.Error = &copied
		}
		for i := range run.Steps {
			step := &run.Steps[i]
			switch step.State {
			case StepPending:
				step.State = StepSkipped
				if state == RunCancelled {
					step.State = StepCancelled
				}
			case StepRunning:
				step.FinishedAt = now
				step.State = StepFailed
				if state == RunCancelled {
					step.State = StepCancelled
				} else if state == RunSucceeded {
					step.State = StepSucceeded
				}
			}
		}
	})
	if m.pending[run.ServiceID] == id {
		delete(m.pending, run.ServiceID)
	}
	close(run.done)
	m.pruneRunsLocked(run.Subject)
	if _, exists := m.disk.Records[run.ServiceID]; run.ServiceID != "" && !exists {
		m.forgetRunLocked(id)
	}
	// What the run leaves unreferenced can go at the next round.
	m.nextCollect = time.Time{}
	m.mu.Unlock()
	m.publishRun(event)
}

// pruneRunsLocked drops the oldest finished runs of a subject beyond what is
// kept, and every finished run past its retention.
func (m *Manager) pruneRunsLocked(subject string) {
	now := m.now()
	same := []*hostRun{}
	for id, run := range m.runs {
		if !run.Over() {
			continue
		}
		if now.Sub(run.FinishedAt) > runRetention {
			m.forgetRunLocked(id)
			continue
		}
		if run.Subject == subject {
			same = append(same, run)
		}
	}
	sort.Slice(same, func(i, j int) bool { return same[i].CreatedAt.After(same[j].CreatedAt) })
	for i := runsKept; i < len(same); i++ {
		m.forgetRunLocked(same[i].ID)
	}
}

func (m *Manager) forgetRunLocked(id string) {
	run := m.runs[id]
	if run == nil {
		return
	}
	if m.runKeys[run.Key] == id {
		delete(m.runKeys, run.Key)
	}
	delete(m.runs, id)
	_ = os.Remove(filepath.Join(m.options.Root, hostBuildsDir, id+".json"))
}

// ---- reading runs ----

// runVisibleLocked decides whether a scope may see a run. A run that belongs
// to a service follows the service, so a website that was kept takes the runs
// of its builds with it.
func (m *Manager) runVisibleLocked(scope Scope, run *hostRun) bool {
	if m.fencedLocked(scope) {
		return false
	}
	if r, ok := m.disk.Records[run.ServiceID]; ok && run.ServiceID != "" {
		return owns(scope, r)
	}
	return run.Owner == scope.Owner && run.Session == scope.Session && run.Unit == scope.Unit
}

func (m *Manager) runForLocked(scope Scope, id string) (*hostRun, error) {
	run := m.runs[id]
	if run == nil || !runIDForm.MatchString(id) || !m.runVisibleLocked(scope, run) {
		return nil, Fail(CodeBuildNotFound, "build not found")
	}
	return run, nil
}

// BuildRun returns one run: the receipt of an order and its state afterwards.
func (m *Manager) BuildRun(scope Scope, id string) (BuildRun, error) {
	scope, err := checkScope(scope)
	if err != nil {
		return BuildRun{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	run, err := m.runForLocked(scope, id)
	if err != nil {
		return BuildRun{}, err
	}
	return run.public(), nil
}

// BuildRuns lists the runs of a service, newest first, or with an empty
// service ID the runs of this scope that belong to no service. Finished runs
// are kept for two weeks, the newest twenty of each service.
func (m *Manager) BuildRuns(scope Scope, serviceID string) ([]BuildRun, error) {
	scope, err := checkScope(scope)
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if serviceID != "" {
		if _, err = m.ownedLocked(scope, serviceID); err != nil {
			return nil, err
		}
	}
	selected := []*hostRun{}
	for _, run := range m.runs {
		if run.ServiceID == serviceID && m.runVisibleLocked(scope, run) {
			selected = append(selected, run)
		}
	}
	sort.Slice(selected, func(i, j int) bool {
		if !selected[i].CreatedAt.Equal(selected[j].CreatedAt) {
			return selected[i].CreatedAt.After(selected[j].CreatedAt)
		}
		return selected[i].ID > selected[j].ID
	})
	runs := make([]BuildRun, 0, len(selected))
	for _, run := range selected {
		runs = append(runs, run.public())
	}
	return runs, nil
}

// BuildRunLogs reads the output of one build or test step by cursor, while it
// runs and afterwards. step is the step's index in the run's Steps; an empty
// cursor starts at the beginning, and each page's NextCursor continues it. The
// source and start steps have no output of their own: what a service prints
// once it is started is its log, read with the logs action.
func (m *Manager) BuildRunLogs(ctx context.Context, scope Scope, id string, step int, cursor string, limit int) (LogPage, error) {
	scope, err := checkScope(scope)
	if err != nil {
		return LogPage{}, err
	}
	if limit < 0 || limit > 65536 {
		return LogPage{}, Fail("INVALID_ARGUMENT", "log limit must be at most 64 KiB")
	}
	if limit == 0 {
		limit = 16384
	}
	m.mu.Lock()
	run, err := m.runForLocked(scope, id)
	var build string
	var index int
	if err == nil {
		build, index, err = run.outputOf(step)
	}
	m.mu.Unlock()
	if err != nil {
		return LogPage{}, err
	}
	builder, ok := m.options.Runner.(Builder)
	if !ok {
		return LogPage{}, cannotBuild("this platform's runner cannot build")
	}
	return builder.BuildLogs(ctx, build, index, cursor, limit)
}

// outputOf maps a step of the run to the runner build that ran it and the
// step's index there.
func (r *hostRun) outputOf(step int) (string, int, error) {
	if step < 0 || step >= len(r.Steps) {
		return "", 0, Fail("INVALID_ARGUMENT", "the run has no such step")
	}
	kind := r.Steps[step].Kind
	purpose := PurposeArtifact
	switch kind {
	case StepBuild:
	case StepTest:
		purpose = PurposeTest
	default:
		return "", 0, Fail("INVALID_ARGUMENT", "the "+kind+" step has no output of its own; a started service's output is its log")
	}
	part := r.Parts[purpose]
	if part == nil || part.BuildID == "" || !part.Sent {
		return "", 0, Fail(CodeBuildNotFound, "this step has not started")
	}
	index := 0
	for _, earlier := range r.Steps[:step] {
		if earlier.Kind == kind {
			index++
		}
	}
	return part.BuildID, index, nil
}

// CancelBuildRun stops a run that has not begun to put its result into use.
// A service that was running keeps running what it ran; a service that was
// being started for the first time by this run is left stopped. Once the
// running generation is being replaced the run cannot be cancelled any more:
// stop the service, or activate another result. Cancelling a run that is over
// changes nothing and returns it.
func (m *Manager) CancelBuildRun(ctx context.Context, scope Scope, id string) (BuildRun, error) {
	scope, err := checkScope(scope)
	if err != nil {
		return BuildRun{}, err
	}
	m.mu.Lock()
	run, err := m.runForLocked(scope, id)
	if err != nil {
		m.mu.Unlock()
		return BuildRun{}, err
	}
	if run.Over() {
		defer m.mu.Unlock()
		return run.public(), nil
	}
	if run.State == RunActivating {
		m.mu.Unlock()
		return BuildRun{}, Fail(CodeBuildNotCancelled, "the new version is already being started; stop the service or activate another result instead")
	}
	m.cancelRunLocked(run)
	done := run.done
	m.mu.Unlock()
	select {
	case <-done:
	case <-ctx.Done():
	case <-m.ctx.Done():
	case <-time.After(10 * time.Second):
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return run.public(), nil
}

func (m *Manager) cancelRunLocked(run *hostRun) {
	if !run.Cancelled {
		run.Cancelled = true
		_ = m.saveRunLocked(run)
	}
	if cancel := m.runCancel[run.ID]; cancel != nil {
		cancel()
	}
}

func cannotBuild(why string) *Error {
	return &Error{Code: "BUILD_UNAVAILABLE", Message: why + ": a service is started from its source as it is. Leave out build, test and artifact"}
}

// ---- orders ----

// Build runs a project's build steps, its test steps, or both, and changes no
// service. The run it returns is the receipt: its State says how far it is,
// BuildRun reads it again, BuildRunLogs its output, CancelBuildRun stops it.
// A newer order for the same service (or, without one, the same slot) and
// purpose cancels an older one that is still running: the older one is about
// source that has since changed.
//
// To build the working copy of an existing service, name the service and use
// the service's own scope (for a standing service, the unit's), with the
// Workspace set to where the copy is. The build then uses the service's
// dependency cache, and its result is kept for a day, or until a newer build
// of the service replaces it, so that a Deploy of the same source that follows
// is answered by the runner with that result instead of a second build. The
// result of a build that names no service is deleted when the run is over:
// the runner reuses results within one service only.
//
// An account may have only so many builds under way at a time (the policy's
// MaxBuildsPerUser, four unless an administrator set it). An order beyond that
// is refused with QUOTA_EXCEEDED, details.scope "builds", and can be repeated
// once one of them has ended; an order that replaces an older one takes that
// one's place. The same holds for Deploy and for a start or restart that builds.
func (m *Manager) Build(ctx context.Context, scope Scope, order BuildOrder) (BuildRun, error) {
	if err := ctx.Err(); err != nil {
		return BuildRun{}, err
	}
	scope, err := checkScope(scope)
	if err != nil {
		return BuildRun{}, err
	}
	if !operationName.MatchString(order.OperationID) {
		return BuildRun{}, Fail("INVALID_ARGUMENT", "operation_id is required")
	}
	if order.Purpose == "" {
		order.Purpose = PurposeArtifact
	}
	if order.Purpose != PurposeArtifact && order.Purpose != PurposeTest || order.Purpose == PurposeTest && order.Test {
		return BuildRun{}, Fail("INVALID_ARGUMENT", "purpose is artifact, optionally with tests, or test")
	}
	if scope.Workspace, err = canonicalWorkspace(scope.Workspace, m.options.Root); err != nil {
		return BuildRun{}, err
	}
	requested := digest(order)
	key := scopeKey(scope) + ":" + order.OperationID
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return BuildRun{}, Fail("FEATURE_DISABLED", "service manager is closed")
	}
	if m.fencedLocked(scope) {
		return BuildRun{}, Fail("NOT_FOUND", "conversation has been deleted")
	}
	if existing := m.runs[m.runKeys[key]]; existing != nil {
		if existing.Order != requested {
			return BuildRun{}, Fail("IDEMPOTENCY_CONFLICT", "operation_id was already used with different arguments")
		}
		return existing.public(), nil
	}
	if _, used := m.disk.Operations[key]; used {
		return BuildRun{}, Fail("IDEMPOTENCY_CONFLICT", "operation_id was already used with different arguments")
	}
	if order.ServiceID != "" {
		if _, err = m.ownedLocked(scope, order.ServiceID); err != nil {
			return BuildRun{}, err
		}
		if m.disk.DeletingServices[order.ServiceID] {
			return BuildRun{}, deletionPending()
		}
	}
	spec, err := normalizeSpec(order.Spec, m.policyLocked(), m.view, specUse{standing: scope.Unit != ""})
	if err != nil {
		return BuildRun{}, err
	}
	collect := order.Purpose == PurposeArtifact && m.collectsLocked(scope, spec)
	if order.Purpose == PurposeArtifact && len(spec.Build) == 0 && !collect {
		return BuildRun{}, Fail("INVALID_ARGUMENT", "the specification has no build steps: there is nothing to build")
	}
	if (order.Purpose == PurposeTest || order.Test) && len(spec.Test) == 0 {
		return BuildRun{}, Fail("INVALID_ARGUMENT", "the specification has no test steps: there is nothing to test")
	}
	run := m.newRunLocked(scope, key, requested, spec)
	run.ServiceID, run.Purpose, run.Tested, run.Collect = order.ServiceID, order.Purpose, order.Test, collect
	run.Subject = runSubject(scope, order.ServiceID, spec.Name)
	replaces := func(other *hostRun) bool {
		return !other.Activate && other.Subject == run.Subject && other.Purpose == run.Purpose
	}
	if err = m.admitBuildLocked(run, replaces); err != nil {
		return BuildRun{}, err
	}
	for _, other := range m.runs {
		if !other.Over() && replaces(other) {
			m.cancelRunLocked(other)
		}
	}
	if err = m.startRunLocked(run); err != nil {
		return BuildRun{}, err
	}
	return run.public(), nil
}

func runSubject(scope Scope, serviceID, slot string) string {
	if serviceID != "" {
		return serviceID
	}
	return scopeKey(scope) + ":" + slot
}

// admitBuildLocked refuses an order that would give its account more builds
// under way than the administrator allows. What counts is a run that still has
// work for the runner: not one that was cancelled or replaced and is on its
// way out, not one whose result is being put into use, and not one that builds
// and tests nothing. replaces selects the runs this order takes the place of,
// which have no place either.
func (m *Manager) admitBuildLocked(run *hostRun, replaces func(*hostRun) bool) error {
	if !run.builds() && !run.tests() {
		return nil
	}
	current := 0
	for _, other := range m.runs {
		if other.Owner != run.Owner || other.Over() || other.State == RunActivating || other.Cancelled || other.replaced || !other.builds() && !other.tests() || replaces(other) {
			continue
		}
		current++
	}
	if limit := m.policyLocked().Limits().MaxBuildsPerUser; current >= limit {
		return &Error{Code: "QUOTA_EXCEEDED", Message: fmt.Sprintf("Your account already has %d builds under way, the most it may have at a time. Wait for one to end or cancel one, or ask an administrator to increase the limit.", current), Retryable: true, Details: map[string]any{"scope": "builds", "current": current, "limit": limit}}
	}
	return nil
}

// replacesRunsOf selects the runs a start, restart or deploy of a service takes
// the place of: the ones that were to change the same service and have not
// begun to.
func replacesRunsOf(serviceID string) func(*hostRun) bool {
	return func(other *hostRun) bool { return other.ServiceID == serviceID && other.Activate }
}

// newRunLocked makes a run for a specification that has been normalized. The
// caller fills in what it is for and starts it.
func (m *Manager) newRunLocked(scope Scope, key, order string, spec Spec) *hostRun {
	now := m.now()
	run := &hostRun{Owner: scope.Owner, Session: scope.Session, Unit: scope.Unit, Workspace: scope.Workspace, Key: key, Order: order, Spec: spec, Parts: map[string]*runPart{}, done: make(chan struct{})}
	run.ID, run.Name, run.Purpose, run.State = newRunID(), spec.Name, PurposeArtifact, RunPreparing
	run.OperationID = operationID(key)
	run.CreatedAt, run.UpdatedAt = now, now
	return run
}

// startRunLocked lays out a run's steps, stores it and starts it.
func (m *Manager) startRunLocked(run *hostRun) error {
	run.Steps = []BuildRunStep{}
	if run.builds() || run.tests() {
		run.Steps = append(run.Steps, BuildRunStep{Kind: StepSource, Name: StepSource, State: StepPending})
	}
	if run.builds() {
		for _, step := range run.Spec.Build {
			run.Steps = append(run.Steps, plannedStep(StepBuild, step))
		}
	}
	if run.tests() {
		for _, step := range run.Spec.Test {
			run.Steps = append(run.Steps, plannedStep(StepTest, step))
		}
	}
	if run.Activate {
		run.Steps = append(run.Steps, BuildRunStep{Kind: StepStart, Name: StepStart, State: StepPending})
	}
	if err := m.saveRunLocked(run); err != nil {
		return err
	}
	m.runs[run.ID] = run
	if run.Key != "" {
		m.runKeys[run.Key] = run.ID
	}
	if run.Activate {
		m.pending[run.ServiceID] = run.ID
	}
	m.wg.Add(1)
	go m.driveRun(run.ID)
	return nil
}

func plannedStep(kind string, step BuildStep) BuildRunStep {
	return BuildRunStep{Kind: kind, Name: clipText(strings.Join(step.Argv, " "), 200), Toolchain: step.Toolchain, Argv: slices.Clone(step.Argv), State: StepPending}
}

// ---- carrying a run out ----

// driveRun is a run's own goroutine: the runner builds it needs, one after the
// other, and then, for a run that activates, its turn on the service's queue.
func (m *Manager) driveRun(id string) {
	defer m.wg.Done()
	ctx, cancel := context.WithCancel(m.ctx)
	defer cancel()
	m.mu.Lock()
	run := m.runs[id]
	if run == nil || run.Over() {
		m.mu.Unlock()
		return
	}
	m.runCancel[id] = cancel
	builds, tests, activates, service := run.builds(), run.tests(), run.Activate, run.ServiceID
	// What a previous process already finished of this run.
	finished := map[string]bool{}
	for purpose, part := range run.Parts {
		finished[purpose] = part.Done
	}
	if run.Cancelled {
		cancel()
	}
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		delete(m.runCancel, id)
		m.mu.Unlock()
	}()
	state, failure := "", (*Error)(nil)
	if builds && !finished[PurposeArtifact] {
		state, failure = m.runnerPart(ctx, id, PurposeArtifact)
	}
	if failure == nil && tests && !finished[PurposeTest] {
		state, failure = m.runnerPart(ctx, id, PurposeTest)
	}
	if m.ctx.Err() != nil {
		return // the manager is closing; the next one takes the run up again
	}
	if failure == nil {
		if why := m.runAbandoned(id); why != nil {
			state, failure = RunCancelled, why
		}
	}
	if failure != nil {
		m.failRun(id, state, failure, false)
		return
	}
	if !activates {
		m.finishRun(id, RunSucceeded, nil)
		return
	}
	done := make(chan struct{})
	m.mu.Lock()
	m.queueLocked(service, func() { defer close(done); m.activate(id) })
	m.mu.Unlock()
	select {
	case <-done:
	case <-m.ctx.Done():
	}
}

// runAbandoned reports why a run should not go on: it was cancelled, or the
// service it was to change has since been stopped, restarted, deleted or given
// another order.
func (m *Manager) runAbandoned(id string) *Error {
	m.mu.Lock()
	defer m.mu.Unlock()
	run := m.runs[id]
	if run == nil {
		return &Error{Code: "OPERATION_CANCELLED", Message: "the build run is gone"}
	}
	if run.Cancelled {
		return &Error{Code: "OPERATION_CANCELLED", Message: "the build was cancelled"}
	}
	if m.disk.DeletedOwners[run.Owner] || run.Unit == "" && run.ServiceID == "" && m.disk.Deleted[scopeKey(run.scope())] {
		return &Error{Code: "OPERATION_CANCELLED", Message: "the conversation or account the build belonged to was deleted"}
	}
	if !run.Activate {
		return nil
	}
	record, ok := m.disk.Records[run.ServiceID]
	superseded := &Error{Code: "OPERATION_CANCELLED", Message: "a later request for this service replaced the one this build was for"}
	if !ok || m.disk.DeletingServices[run.ServiceID] || m.fencedLocked(scopeOf(record)) || record.ControlID != run.Key {
		return superseded
	}
	switch {
	case record.Generation == run.Generation:
		// The generation this run starts exists and has not run: it was made
		// for the run, or the swap got as far as making it.
		if record.State == "stopping" || !active(record.State) {
			return superseded
		}
	case run.Fresh || record.Generation != run.Generation-1:
		return superseded
	}
	return nil
}

// failRun ends a run that did not get as far as a result. The operation it was
// to complete is settled first, so that a run that is over leaves nothing
// pending: a service that was running keeps running, and one that has nothing
// to run, because it was created for the run or for an earlier one that this
// run's order took over from, is failed or stopped. queued says that the caller
// already has the service's turn.
func (m *Manager) failRun(id, state string, failure *Error, queued bool) {
	m.mu.Lock()
	run := m.runs[id]
	if run == nil {
		m.mu.Unlock()
		return
	}
	key, service, fresh, activates, generation := run.Key, run.ServiceID, run.Fresh, run.Activate, run.Generation
	m.mu.Unlock()
	defer m.finishRun(id, state, failure)
	if !activates {
		return
	}
	cancelled := state == RunCancelled
	m.mu.Lock()
	record, ok := m.disk.Records[service]
	idle := ok && record.ControlID == key && active(record.State) && record.State != "stopping" && !m.disk.DeletingServices[service]
	if fresh {
		idle = idle && record.Generation == generation
	} else {
		// The generation still waited for its own build when this order came.
		idle = idle && record.Phase == "build"
	}
	if !idle {
		m.mu.Unlock()
		if fresh || cancelled {
			m.completeOp(key, context.Canceled)
		} else {
			m.completeOp(key, failure)
		}
		return
	}
	if cancelled {
		record.State, record.TerminalTarget = "stopping", "stopped"
		record.Revision++
		record.UpdatedAt = m.now()
		if err := m.commitLocked(func(d *diskState) { d.Records[service] = record }); err != nil {
			m.mu.Unlock()
			return
		}
		m.queueLocked(service, func() { m.stop(record, "", "stopped") })
		m.mu.Unlock()
		m.completeOp(key, context.Canceled)
		m.notify(record)
		return
	}
	m.mu.Unlock()
	if queued {
		m.failAndStop(record, key, failure)
		return
	}
	done := make(chan struct{})
	m.mu.Lock()
	m.queueLocked(service, func() { defer close(done); m.failAndStop(record, key, failure) })
	m.mu.Unlock()
	select {
	case <-done:
	case <-m.ctx.Done():
	}
}

func (m *Manager) walkLimits() walkLimits {
	limits := walkLimits{files: m.options.BuildSourceFiles, bytes: m.options.BuildSourceBytes}
	if limits.files <= 0 {
		limits.files = defaultBuildSourceFiles
	}
	if limits.bytes <= 0 {
		limits.bytes = defaultBuildSourceBytes
	}
	return limits
}

// runnerPart carries out one runner build of a run and waits for its end. It
// returns the state the run ends in and why when the build did not succeed.
func (m *Manager) runnerPart(ctx context.Context, id, purpose string) (string, *Error) {
	builder, ok := m.options.Runner.(Builder)
	if !ok {
		return RunFailed, cannotBuild("this platform's runner cannot build")
	}
	m.mu.Lock()
	run := m.runs[id]
	part, stale := run.Parts[purpose], ""
	switch {
	case part == nil:
		part = &runPart{BuildID: id}
		if purpose == PurposeTest && run.Purpose != PurposeTest {
			part.BuildID = newRunID()
		}
		run.Parts[purpose] = part
		_ = m.saveRunLocked(run)
	case !part.Sent:
		// A previous process created this build and stopped before the runner
		// had its source. What the runner makes of half a stream is its own
		// affair: start over under another name.
		stale, part.BuildID = part.BuildID, newRunID()
		_ = m.saveRunLocked(run)
	}
	buildID, sent := part.BuildID, part.Sent
	built := run.Source
	owner, session, service, workspace, spec, artifact := run.Owner, run.Session, run.ServiceID, run.Workspace, run.Spec, run.artifact()
	// A preview has blue/green runtime identities but one isolated build cache.
	if r := m.disk.Records[service]; r.PreviewID != "" {
		service = r.PreviewID
	}
	limits := m.walkLimits()
	if run.Collect {
		// Source that is kept as it is is bounded as a website's: what could be
		// started from it before still can, and nothing else.
		limits = websiteShape.limits
	}
	// What the build may use is the administrator's to say, as it is now.
	allowed := m.policyLocked().BuildLimits(m.view.BuildLimits)
	m.mu.Unlock()
	if stale != "" {
		m.abandonBuild(builder, owner, stale)
	}
	kind, working, steps := StepBuild, RunBuilding, spec.Build
	if purpose == PurposeTest {
		kind, working, steps = StepTest, RunTesting, spec.Test
	}
	if steps == nil {
		steps = []BuildStep{} // a build without steps says so
	}
	stopped := func(err error) (string, *Error) {
		if why := m.runAbandoned(id); why != nil {
			return RunCancelled, why
		}
		if ctx.Err() != nil {
			return RunCancelled, &Error{Code: "OPERATION_CANCELLED", Message: "the build was cancelled"}
		}
		return RunFailed, asError(err)
	}
	var build Build
	if !sent {
		for attempt := 0; ; attempt++ {
			m.changeRun(id, func(run *hostRun) {
				run.State = RunPreparing
				if step := run.step(StepSource); step != nil && step.State != StepSucceeded {
					step.State, step.StartedAt = StepRunning, m.now()
				}
			})
			announced, err := projectDigest(ctx, workspace, spec.ProjectRoot, limits)
			if err == nil && built != nil && built.Digest != announced.Digest {
				err = Fail("SOURCE_CHANGED", "the project changed between its build and its tests; finish edits and retry")
			}
			if err == nil {
				err = m.enterBuild(ctx, owner)
			}
			if err != nil {
				return stopped(err)
			}
			request := BuildRequest{BuildID: buildID, Owner: owner, Scope: session, ServiceID: service, Purpose: purpose, Profile: spec.Profile, Version: spec.Version, Steps: steps, SourceDigest: announced.Digest, Limits: allowed}
			if purpose == PurposeArtifact {
				request.Artifact = artifact
			}
			createCtx, cancelCreate := context.WithTimeout(ctx, time.Minute)
			build, err = builder.CreateBuild(createCtx, request)
			cancelCreate()
			if err != nil {
				if unanswered(err) {
					// The runner may have made the build all the same, and would
					// keep a place for it until it gives up waiting for a source.
					m.abandonBuild(builder, owner, buildID)
				}
				return stopped(err)
			}
			if build.State == BuildWaitingSource {
				err = m.sendSource(ctx, builder, buildID, workspace, spec.ProjectRoot, limits, announced)
			}
			var changed *Error
			if errors.As(err, &changed) && changed.Code == "SOURCE_CHANGED" && attempt == 0 && ctx.Err() == nil {
				// The project was edited between the announcement and the stream.
				// That build can no longer be given its source; ask for another.
				m.abandonBuild(builder, owner, buildID)
				buildID = newRunID()
				m.changeRun(id, func(run *hostRun) { run.Parts[purpose].BuildID = buildID })
				continue
			}
			if err != nil {
				m.abandonBuild(builder, owner, buildID)
				return stopped(err)
			}
			m.changeRun(id, func(run *hostRun) {
				run.Parts[purpose].Sent = true
				run.Source = &announced
				if step := run.step(StepSource); step != nil && step.State != StepSucceeded {
					step.State, step.FinishedAt = StepSucceeded, m.now()
				}
			})
			break
		}
	}
	// Follow the build. One lost answer is not the build's end; a runner that
	// cannot be reached for this long is.
	var unreachable time.Time
	asked := sent // a build just created has already said where it is
	for {
		if asked {
			statusCtx, cancelStatus := context.WithTimeout(ctx, 30*time.Second)
			status, err := builder.BuildStatus(statusCtx, buildID)
			cancelStatus()
			var refused *Error
			switch {
			case err == nil:
				build, unreachable = status, time.Time{}
			case m.ctx.Err() != nil:
				return "", nil
			case ctx.Err() != nil:
				m.abandonBuild(builder, owner, buildID)
				return stopped(err)
			case errors.As(err, &refused) && refused.Code == CodeBuildNotFound:
				return RunFailed, &Error{Code: CodeBuildNotFound, Message: "the runner no longer has this build; it was probably restarted. Start the build again", Retryable: true}
			default:
				if unreachable.IsZero() {
					unreachable = time.Now()
				}
				if time.Since(unreachable) > m.options.BuildPatience {
					m.abandonBuild(builder, owner, buildID)
					return RunFailed, &Error{Code: "RUNNER_UNAVAILABLE", Message: "the runner could not be asked about this build for too long; its state is unknown", Retryable: true}
				}
			}
		}
		asked = true
		m.mirrorBuild(id, kind, working, steps, build)
		if build.State == BuildSucceeded || build.State == BuildFailed || build.State == BuildTimedOut || build.State == BuildCancelled {
			break
		}
		if why := m.runAbandoned(id); why != nil {
			m.abandonBuild(builder, owner, buildID)
			return RunCancelled, why
		}
		select {
		case <-ctx.Done():
			if m.ctx.Err() != nil {
				return "", nil
			}
			m.abandonBuild(builder, owner, buildID)
			return stopped(ctx.Err())
		case <-time.After(min(m.options.PollInterval, time.Second)):
		}
	}
	return m.concludePart(ctx, builder, id, purpose, kind, build)
}

func (r *hostRun) step(kind string) *BuildRunStep {
	for i := range r.Steps {
		if r.Steps[i].Kind == kind {
			return &r.Steps[i]
		}
	}
	return nil
}

// unanswered reports that a call ended without the runner's word on it: it may
// have been carried out. A client says so with the same code a runner uses when
// it cannot do something for now.
func unanswered(err error) bool {
	var refused *Error
	return !errors.As(err, &refused) || refused.Code == "RUNNER_UNAVAILABLE"
}

// abandonBuild tells the runner to stop a build nobody waits for any more, and
// reads the answer. A host that is closing leaves its builds alone: the next
// one follows them. One that is closed while it waits for the answer has not
// heard it, and the next one asks again.
func (m *Manager) abandonBuild(builder Builder, owner, buildID string) {
	if m.ctx.Err() != nil {
		return
	}
	// The runner waits up to ten seconds for the build to stop before it answers.
	ctx, cancel := context.WithTimeout(m.ctx, 15*time.Second)
	build, err := builder.CancelBuild(ctx, buildID)
	cancel()
	m.mu.Lock()
	defer m.mu.Unlock()
	m.noteAbandonedLocked(owner, buildID, build, err)
}

// noteAbandonedLocked takes in what the runner said of a build the host gave
// up. There are three answers:
//
//   - The build is over without a result, or the runner no longer knows it:
//     nothing is left of it.
//   - The build succeeded. The cancel came too late, and the runner keeps the
//     result. The host notes it as one more result the runner holds for this
//     account, and the collector deletes it by the rule for all of them. It is
//     not deleted here: the runner keeps one copy of the same content per
//     account, and that content may be what a service runs.
//   - The build is not over yet (the runner is still stopping it), or the
//     runner did not answer. How it ends is not known, so the build is written
//     down and asked about again at the collector's rounds, for a day.
func (m *Manager) noteAbandonedLocked(owner, buildID string, build Build, err error) {
	var refused *Error
	over := err == nil && (build.State == BuildSucceeded || build.State == BuildFailed || build.State == BuildTimedOut || build.State == BuildCancelled)
	settled := over || errors.As(err, &refused) && refused.Code == CodeBuildNotFound
	result := ""
	if over && build.State == BuildSucceeded && build.Artifact != nil && resultDigestForm.MatchString(build.Artifact.Digest) {
		result = build.Artifact.Digest
	}
	_, listed := m.disk.Abandoned[buildID]
	_, known := m.disk.Artifacts[owner][result]
	note := result != "" && !known
	if settled && !listed && !note || !settled && listed {
		return
	}
	now := m.now()
	_ = m.commitLocked(func(d *diskState) {
		if !settled {
			if d.Abandoned == nil {
				d.Abandoned = map[string]abandonedBuild{}
			}
			d.Abandoned[buildID] = abandonedBuild{Owner: owner, At: now}
			return
		}
		delete(d.Abandoned, buildID)
		if note {
			if d.Artifacts == nil {
				d.Artifacts = map[string]map[string]knownArtifact{}
			}
			if d.Artifacts[owner] == nil {
				d.Artifacts[owner] = map[string]knownArtifact{}
			}
			d.Artifacts[owner][result] = knownArtifact{BuildID: buildID, At: now}
		}
	})
	// What this leaves unreferenced, or no longer in the way, can go now.
	m.nextCollect = time.Time{}
}

// settleAbandonedLocked asks the runner again about the builds it has not said
// the end of. A cancel is what is asked: it stops a build that the first one
// never reached, and of a build that is over it returns the end unchanged.
func (m *Manager) settleAbandonedLocked(now time.Time) {
	if len(m.disk.Abandoned) == 0 || m.settling || now.Before(m.nextSettle) {
		return
	}
	m.nextSettle = now.Add(m.options.ArtifactInterval)
	builder, builds := m.options.Runner.(Builder)
	type unsettled struct{ id, owner string }
	asked, dropped := []unsettled{}, []string{}
	for id, build := range m.disk.Abandoned {
		if !builds || now.Sub(build.At) > abandonedKept {
			// Nobody will say any more how this one ended.
			dropped = append(dropped, id)
		} else {
			asked = append(asked, unsettled{id, build.Owner})
		}
	}
	if len(dropped) > 0 {
		_ = m.commitLocked(func(d *diskState) {
			for _, id := range dropped {
				delete(d.Abandoned, id)
			}
		})
		m.nextCollect = time.Time{}
	}
	if len(asked) == 0 {
		return
	}
	sort.Slice(asked, func(i, j int) bool { return asked[i].id < asked[j].id })
	m.settling = true
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		for _, item := range asked {
			ctx, cancel := context.WithTimeout(m.ctx, 15*time.Second)
			build, err := builder.CancelBuild(ctx, item.id)
			cancel()
			if m.ctx.Err() != nil {
				break
			}
			m.mu.Lock()
			if _, waiting := m.disk.Abandoned[item.id]; waiting {
				m.noteAbandonedLocked(item.owner, item.id, build, err)
			}
			m.mu.Unlock()
		}
		m.mu.Lock()
		m.settling = false
		m.mu.Unlock()
	}()
}

// sendSource streams the project to the runner. Nothing is buffered: the
// runner reads from the walk over the files. A project that changed since its
// digest was announced is reported as such, by the host or by the runner,
// whichever notices.
func (m *Manager) sendSource(ctx context.Context, builder Builder, buildID, workspace, project string, limits walkLimits, announced SourceReceipt) error {
	// The runner gives a source a quarter of an hour to arrive.
	ctx, cancel := context.WithTimeout(ctx, 20*time.Minute)
	defer cancel()
	reader, writer := io.Pipe()
	result := make(chan error, 1)
	go func() {
		sent, err := streamProject(ctx, workspace, project, limits, writer)
		if err == nil && sent.Digest != announced.Digest {
			err = Fail("SOURCE_CHANGED", "project changed while its source was being sent; finish edits and retry")
		}
		_ = writer.CloseWithError(err)
		result <- err
	}()
	received, err := builder.PutBuildSource(ctx, buildID, reader)
	_ = reader.CloseWithError(errors.New("the runner stopped reading the source"))
	var found *Error
	if streamErr := <-result; errors.As(streamErr, &found) {
		// What the walk found explains the failure better than the transport's
		// account of a stream that ended early.
		return found
	}
	if err != nil {
		return err
	}
	if received.Digest != announced.Digest {
		return Fail("SOURCE_CHANGED", "the runner received a different source than was announced; finish edits and retry")
	}
	return nil
}

// runStepState puts a runner's word for a step's state into the host's.
func runStepState(state string) string {
	switch strings.ToLower(state) {
	case "", "pending", "queued", "waiting":
		return StepPending
	case "running", "started":
		return StepRunning
	case "succeeded", "success", "passed", "ok", "done":
		return StepSucceeded
	case "failed", "error", "timed-out", "timeout":
		return StepFailed
	case "cancelled", "canceled":
		return StepCancelled
	case "skipped":
		return StepSkipped
	}
	return state
}

// mirrorBuild copies what the runner says about a build into the run: its
// state and one line per step. A runner may report steps the specification
// does not list (collecting the result is one); they are shown where they are.
func (m *Manager) mirrorBuild(id, kind, working string, planned []BuildStep, build Build) {
	m.mu.Lock()
	run := m.runs[id]
	if run == nil || run.Over() {
		m.mu.Unlock()
		return
	}
	state := run.State
	switch build.State {
	case BuildQueued, BuildWaitingSource:
		state = RunQueued
	case BuildRunning, BuildSucceeded, BuildFailed, BuildTimedOut, BuildCancelled:
		state = working
	}
	mirrored := make([]BuildRunStep, 0, max(len(planned), len(build.Steps)))
	for i, reported := range build.Steps {
		step := BuildRunStep{Kind: kind, Name: reported.Name, Toolchain: reported.Toolchain, State: runStepState(reported.State), ExitCode: reported.ExitCode, StartedAt: reported.StartedAt, FinishedAt: reported.FinishedAt, LogBytes: reported.LogBytes}
		if i < len(planned) {
			step.Argv = slices.Clone(planned[i].Argv)
			if step.Toolchain == "" {
				step.Toolchain = planned[i].Toolchain
			}
			if step.Name == "" {
				step.Name = clipText(strings.Join(planned[i].Argv, " "), 200)
			}
		}
		mirrored = append(mirrored, step)
	}
	for i := len(build.Steps); i < len(planned); i++ {
		mirrored = append(mirrored, plannedStep(kind, planned[i]))
	}
	steps := make([]BuildRunStep, 0, len(run.Steps)+len(mirrored))
	placed := false
	for _, step := range run.Steps {
		if step.Kind != kind {
			steps = append(steps, step)
		} else if !placed {
			steps, placed = append(steps, mirrored...), true
		}
	}
	reused := run.Reused || build.Reused && kind == StepBuild
	toolchains := map[string]string{}
	for toolchain, image := range run.Toolchains {
		toolchains[toolchain] = image
	}
	for toolchain, image := range build.Toolchains {
		toolchains[toolchain] = image
	}
	if len(toolchains) == 0 {
		toolchains = nil
	}
	before, _ := json.Marshal([]any{run.State, run.Steps, run.Reused, run.Toolchains})
	after, _ := json.Marshal([]any{state, steps, reused, toolchains})
	if string(before) == string(after) {
		m.mu.Unlock()
		return
	}
	event := m.changeRunLocked(run, func(run *hostRun) {
		run.State, run.Steps, run.Reused, run.Toolchains = state, steps, reused, toolchains
	})
	m.mu.Unlock()
	m.publishRun(event)
}

// concludePart turns a finished runner build into the run's next state: a
// result that is now known to the host, a test summary, or a failure with the
// last lines of what the failed step printed.
func (m *Manager) concludePart(ctx context.Context, builder Builder, id, purpose, kind string, build Build) (string, *Error) {
	var summary *TestSummary
	if purpose == PurposeTest && (build.State == BuildSucceeded || build.State == BuildFailed) {
		// The reports of a run that failed are what says which cases did.
		reportCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
		files, err := builder.BuildReports(reportCtx, build.BuildID)
		cancel()
		if err == nil {
			m.mu.Lock()
			steps := slices.Clone(m.runs[id].Spec.Test)
			m.mu.Unlock()
			printed, cut := m.printedReports(ctx, builder, build, steps, files)
			parsed := ParseTestReports(append(files, printed...))
			parsed.Truncated = cut
			summary = &parsed
		}
	}
	if build.State == BuildSucceeded {
		if purpose == PurposeArtifact {
			if build.Artifact == nil || !resultDigestForm.MatchString(build.Artifact.Digest) {
				return RunFailed, &Error{Code: CodeArtifactInvalid, Message: "the runner reported a finished build without a result"}
			}
			info := *build.Artifact
			m.mu.Lock()
			run := m.runs[id]
			err := m.commitLocked(func(d *diskState) {
				if d.Artifacts == nil {
					d.Artifacts = map[string]map[string]knownArtifact{}
				}
				if d.Artifacts[run.Owner] == nil {
					d.Artifacts[run.Owner] = map[string]knownArtifact{}
				}
				// Also one that is known already: this build confirms it.
				d.Artifacts[run.Owner][info.Digest] = knownArtifact{BuildID: build.BuildID, At: m.now()}
			})
			if err != nil {
				m.mu.Unlock()
				return RunFailed, asError(err)
			}
			event := m.changeRunLocked(run, func(run *hostRun) {
				run.Artifact, run.Parts[purpose].Done = &info, true
				run.Result = &ArtifactRef{BuildID: build.BuildID, Digest: info.Digest, Entry: info.Entry}
			})
			m.mu.Unlock()
			m.publishRun(event)
			return "", nil
		}
		m.changeRun(id, func(run *hostRun) { run.Tests, run.Parts[purpose].Done = summary, true })
		if summary != nil && summary.Failed > 0 {
			return RunFailed, testsFailed(*summary)
		}
		return "", nil
	}
	failure := build.Error
	state := RunFailed
	switch build.State {
	case BuildTimedOut:
		state = RunTimedOut
		if failure == nil {
			failure = &Error{Code: CodeBuildTimeout, Message: "the build ran out of time"}
		}
	case BuildCancelled:
		state = RunCancelled
		if failure == nil {
			failure = &Error{Code: "OPERATION_CANCELLED", Message: "the build was cancelled on the runner"}
		}
	}
	// Which step failed: the one the runner marked or named. A failure that
	// belongs to no step (the result could not be collected) points at none;
	// what explains it is then at the end of the last step's output.
	failed, last := -1, -1
	for i, step := range build.Steps {
		if runStepState(step.State) == StepFailed {
			failed = i
			break
		}
		if !step.StartedAt.IsZero() {
			last = i
		}
	}
	if failure == nil {
		failure = &Error{Code: CodeBuildFailed, Message: "a build step failed"}
		if failed >= 0 {
			failure.Message = fmt.Sprintf("step %d (%s) exited with code %d", failed+1, build.Steps[failed].Name, build.Steps[failed].ExitCode)
		}
	}
	copied := *failure
	failure = &copied
	details := map[string]any{}
	for name, value := range failure.Details {
		details[name] = value
	}
	if named, ok := details["step"].(float64); ok && failed < 0 && named >= 0 && int(named) < len(build.Steps) {
		failed = int(named)
	}
	// Point at the step by its place in the run's own list, which is what
	// BuildRunLogs takes; the runner counts within one build.
	delete(details, "step")
	if failed >= 0 {
		m.mu.Lock()
		if run := m.runs[id]; run != nil {
			seen := 0
			for i, step := range run.Steps {
				if step.Kind != kind {
					continue
				}
				if seen == failed {
					details["step"] = i
				}
				seen++
			}
		}
		m.mu.Unlock()
	}
	if failure.Details = details; len(details) == 0 {
		failure.Details = nil
	}
	excerpt := ""
	if from := max(failed, last); from >= 0 && build.State != BuildCancelled {
		excerpt = m.outputTail(ctx, builder, build.BuildID, from)
	}
	if purpose == PurposeTest && summary != nil && summary.Failed > 0 {
		failure = testsFailed(*summary)
	}
	var missing []MissingDependency
	if build.State == BuildFailed || build.State == BuildTimedOut {
		python := ""
		m.mu.Lock()
		if run := m.runs[id]; run != nil && run.Spec.Profile == "python-web" {
			python = run.Spec.Version
		}
		m.mu.Unlock()
		missing = m.findMissing(ctx, build, excerpt, python)
	}
	m.changeRun(id, func(run *hostRun) {
		run.Excerpt, run.Missing = excerpt, missing
		if purpose == PurposeTest {
			run.Tests = summary
		}
	})
	return state, failure
}

// printedReports reads the reports that were printed instead of written. "go
// test -json" writes its events to standard output and has no option to write
// them to a file, and a step is a command, not a shell line that could
// redirect it. So for a test step that ran "go test" with -json and of which
// the runner collected no report file, the step's output is the report. cut
// says that the runner had shortened that output, so the counts may be short.
func (m *Manager) printedReports(ctx context.Context, builder Builder, build Build, steps []BuildStep, files []ReportFile) (printed []ReportFile, cut bool) {
	collected := map[int]bool{}
	for _, file := range files {
		collected[file.Step] = true
	}
	for i, step := range steps {
		if collected[i] || i >= len(build.Steps) || build.Steps[i].StartedAt.IsZero() && runStepState(build.Steps[i].State) == StepPending {
			continue
		}
		if len(step.Argv) < 2 || path.Base(step.Argv[0]) != "go" || step.Argv[1] != "test" || !slices.Contains(step.Argv, "-json") {
			continue
		}
		readCtx, cancel := context.WithTimeout(ctx, time.Minute)
		var output strings.Builder
		cursor := ""
		for pages := 0; pages < 400 && output.Len() < 8<<20; pages++ {
			page, err := builder.BuildLogs(readCtx, build.BuildID, i, cursor, 65536)
			if err != nil {
				break
			}
			output.WriteString(page.Text)
			cut = cut || page.Truncated
			if page.EOF || page.Text == "" || page.NextCursor == cursor {
				break
			}
			cursor = page.NextCursor
		}
		cancel()
		if output.Len() > 0 {
			printed = append(printed, ReportFile{Step: i, Name: "output of test step " + strconv.Itoa(i+1), Data: []byte(output.String())})
		}
	}
	return printed, cut
}

func testsFailed(summary TestSummary) *Error {
	return &Error{Code: CodeTestsFailed, Message: fmt.Sprintf("%d of %d tests did not pass", summary.Failed, summary.Failed+summary.Passed), Details: map[string]any{"passed": summary.Passed, "failed": summary.Failed, "skipped": summary.Skipped}}
}

// outputTail reads a step's output to its end and keeps the last lines. A
// step's output is at most a few megabytes on the runner.
func (m *Manager) outputTail(ctx context.Context, builder Builder, buildID string, step int) string {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	tail, cursor := "", ""
	for pages := 0; pages < 200; pages++ {
		page, err := builder.BuildLogs(ctx, buildID, step, cursor, 65536)
		if err != nil {
			break
		}
		tail += page.Text
		if len(tail) > 2*excerptBytes {
			tail = tail[len(tail)-2*excerptBytes:]
		}
		if page.EOF || page.Text == "" || page.NextCursor == cursor {
			break
		}
		cursor = page.NextCursor
	}
	return closingLines(tail, excerptLines, excerptBytes)
}

// closingLines keeps the end of a text: at most so many lines and bytes, starting
// on a line.
func closingLines(text string, lines, limit int) string {
	text = strings.TrimRight(strings.ToValidUTF8(text, "\uFFFD"), "\r\n \t")
	start := len(text)
	for kept := 0; kept < lines; kept++ {
		// The line that ends where the kept part begins.
		before := start
		if before > 0 && before < len(text) {
			before-- // the newline between that line and the kept part
		}
		next := strings.LastIndexByte(text[:before], '\n')
		if len(text)-(next+1) > limit {
			if kept == 0 {
				// One line longer than everything allowed: keep its end.
				start = len(text) - limit
				for start < len(text) && text[start]&0xC0 == 0x80 {
					start++
				}
			}
			break
		}
		start = next + 1
		if next < 0 {
			break
		}
	}
	return text[start:]
}

// ---- putting a result into use ----

// activate is a run's turn on its service's queue: stop the generation that is
// running, start the next from the run's result (or, for a service without
// build steps, from its source), and go back to the last result that answered
// if this one does not.
func (m *Manager) activate(id string) {
	if why := m.runAbandoned(id); why != nil {
		m.failRun(id, RunCancelled, why, true)
		return
	}
	m.mu.Lock()
	run := m.runs[id]
	if run.Cancelled {
		// A cancel that arrived after the check above: it is still in time.
		m.mu.Unlock()
		m.failRun(id, RunCancelled, &Error{Code: "OPERATION_CANCELLED", Message: "the build was cancelled"}, true)
		return
	}
	scope, key, service := run.scope(), run.Key, run.ServiceID
	record := m.disk.Records[service]
	// In place: the generation to start is already the record's. That is so for
	// a service that was not running when the order came, and for a swap that
	// a previous process carried as far as making the new generation.
	fresh := record.Generation == run.Generation
	event := m.changeRunLocked(run, func(run *hostRun) {
		run.State = RunActivating
		if step := run.step(StepStart); step != nil && step.StartedAt.IsZero() {
			step.State, step.StartedAt = StepRunning, m.now()
		}
	})
	m.mu.Unlock()
	m.publishRun(event)

	if !fresh {
		if !m.now().Before(record.LeaseExpiresAt) {
			m.endActivation(id, RunFailed, Fail("LEASE_EXPIRED", "the service's lease ran out while its new version was built; start a new lease for it"))
			return
		}
		if active(record.State) {
			record.State, record.TerminalTarget = "stopping", "stopped"
			if m.saveRecord(record) != nil {
				m.endActivation(id, RunCancelled, &Error{Code: "OPERATION_CANCELLED", Message: "a later request for this service replaced the one this build was for"})
				return
			}
			record, _ = m.current(service)
			m.notify(record)
			m.changeRun(id, func(run *hostRun) { run.StoppedAt = m.now() })
		}
		m.stop(record, "", "stopped")
		stopped, ok := m.current(service)
		if !ok || stopped.State != "stopped" || stopped.ControlID != key || !m.now().Before(stopped.LeaseExpiresAt) {
			m.endActivation(id, RunFailed, Fail("STOP_UNCONFIRMED", "the running generation was not confirmed stopped, so the new version was not started"))
			return
		}
	}
	m.mu.Lock()
	run = m.runs[id]
	record, ok := m.disk.Records[service]
	if !ok || m.fencedLocked(scope) || m.disk.DeletingServices[service] || record.ControlID != key {
		m.mu.Unlock()
		m.endActivation(id, RunCancelled, &Error{Code: "OPERATION_CANCELLED", Message: "a later request for this service replaced the one this build was for"})
		return
	}
	old := record
	if !fresh {
		record.Generation++
		record.Instance = Instance{}
	}
	record.Revision++
	record.State, record.Phase = "preparing", "snapshot"
	record.Spec, record.SpecDigest = run.Spec, specDigest(run.Spec)
	if scope.Workspace != "" {
		record.Workspace = scope.Workspace
	}
	record.SourceDigest, record.Artifact = "", nil
	if ref := run.result(); ref != nil {
		record.Artifact, record.Phase, record.SourceDigest = ref, "starting", run.PresetSource
		if run.Source != nil {
			record.SourceDigest = run.Source.Digest
		}
	}
	record.LastError, record.LastHealth, record.TerminalTarget = nil, nil, ""
	record.UpdatedAt = m.now()
	record.Runtime = m.runtimeLocked(record)
	err := m.commitLocked(func(d *diskState) {
		if !fresh {
			remember(d, old)
		}
		d.Records[service] = record
	})
	if err == nil {
		run.Generation, run.LaunchedAt = record.Generation, m.now()
		_ = m.saveRunLocked(run)
	}
	m.mu.Unlock()
	if err != nil {
		m.endActivation(id, RunFailed, err)
		return
	}
	m.launch(scope, service, record.Generation, key)
	m.settleActivation(id, scope, record.Generation)
}

// result is what a run's new generation is started from: what it built, or
// what it was given; nil for a service that runs its source as it is.
func (r *hostRun) result() *ArtifactRef {
	if r.Preset != nil {
		ref := *r.Preset
		return &ref
	}
	if r.Result != nil && (len(r.Spec.Build) > 0 || r.Collect) {
		ref := *r.Result
		return &ref
	}
	return nil
}

// endActivation ends a run whose activation did not get as far as a start, and
// its operation with it.
func (m *Manager) endActivation(id, state string, why error) {
	m.mu.Lock()
	key := ""
	if run := m.runs[id]; run != nil {
		key = run.Key
	}
	m.mu.Unlock()
	if state == RunCancelled {
		m.completeOp(key, context.Canceled)
	} else {
		m.completeOp(key, why)
	}
	m.finishRun(id, state, asError(why))
}

// settleActivation looks at what a start came to. The start itself has
// completed the operation: with success, or with the reason it failed.
func (m *Manager) settleActivation(id string, scope Scope, generation int) {
	if m.ctx.Err() != nil {
		return
	}
	m.mu.Lock()
	run := m.runs[id]
	key, service, stoppedAt, launchedAt := run.Key, run.ServiceID, run.StoppedAt, run.LaunchedAt
	record, ok := m.disk.Records[service]
	m.mu.Unlock()
	switch {
	case ok && record.Generation == generation && record.State == "ready":
		m.finishRun(id, RunSucceeded, nil)
		return
	case !ok || record.Generation != generation || record.ControlID != key || record.State != "failed":
		// Stopped, expired, deleted or replaced while it started.
		why := &Error{Code: "OPERATION_CANCELLED", Message: "the service was stopped or given another request while its new version started"}
		if ok && record.Generation == generation && record.LastError != nil {
			why = record.LastError
		}
		m.finishRun(id, RunCancelled, why)
		return
	}
	reason := record.LastError
	if reason == nil {
		reason = &Error{Code: "START_FAILED", Message: "the new version did not start"}
	}
	rollback := &BuildRollback{State: "restoring", Reason: reason, FailedGeneration: generation, WaitedSeconds: secondsOf(m.now().Sub(launchedAt))}
	release, possible := m.rollbackTarget(record)
	if !possible {
		m.finishRun(id, RunFailed, reason)
		return
	}
	m.changeRun(id, func(run *hostRun) {
		ref := release.Artifact
		rollback.Artifact = &ref
		run.Rollback = rollback
	})
	restored, err := m.restore(scope, record, release)
	m.changeRun(id, func(run *hostRun) {
		run.Rollback.Generation = restored.Generation
		if err != nil {
			run.Rollback.State, run.Rollback.Error = "failed", asError(err)
			return
		}
		run.Rollback.State = "restored"
		if !stoppedAt.IsZero() {
			run.Rollback.DownSeconds = secondsOf(m.now().Sub(stoppedAt))
		}
	})
	m.rolledBack(key, reason, restored, err)
	m.finishRun(id, RunFailed, reason)
}

func secondsOf(d time.Duration) float64 {
	return float64(d.Round(100*time.Millisecond)) / float64(time.Second)
}

// rollbackTarget is what a service goes back to when a generation does not
// start: the newest release that answered its health check, unless that is
// what just failed. The same result under another specification is another
// release, so a start command that broke a version does not take the version
// down with it. When the failed generation is the newest release itself (it
// was restarted and no longer starts), nothing older is brought back: that
// would silently change which version runs.
func (m *Manager) rollbackTarget(failed Record) (Release, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.view.Negotiated || !m.view.Has(FeatureArtifactLaunch) || !m.now().Before(failed.LeaseExpiresAt) || m.disk.DeletingServices[failed.ServiceID] || m.fencedLocked(scopeOf(failed)) {
		return Release{}, false
	}
	releases := m.disk.Releases[failed.ServiceID]
	if len(releases) == 0 {
		return Release{}, false
	}
	release := releases[0]
	if failed.Artifact != nil && release.Artifact.Digest == failed.Artifact.Digest && release.SpecDigest == failed.SpecDigest {
		return Release{}, false
	}
	if _, kept := m.disk.Artifacts[failed.Owner][release.Artifact.Digest]; !kept {
		return Release{}, false
	}
	return release, true
}

// restore starts a service's earlier release as its next generation. The
// failed generation stays in the history with the reason it failed.
func (m *Manager) restore(scope Scope, failed Record, release Release) (Record, error) {
	m.mu.Lock()
	record, ok := m.disk.Records[failed.ServiceID]
	if !ok || record.Generation != failed.Generation || record.ControlID != failed.ControlID || record.State != "failed" || m.disk.DeletingServices[failed.ServiceID] {
		m.mu.Unlock()
		return Record{}, &Error{Code: "OPERATION_CANCELLED", Message: "the service was given another request before its earlier version could be started again"}
	}
	old := record
	record.Generation++
	record.Revision++
	record.Instance = Instance{}
	record.State, record.Phase = "preparing", "starting"
	lease, name := record.Spec.LeaseSeconds, record.Spec.Name
	record.Spec = release.Spec
	record.Spec.LeaseSeconds, record.Spec.Name = lease, name
	record.SpecDigest = specDigest(record.Spec)
	ref := release.Artifact
	record.Artifact, record.SourceDigest = &ref, release.SourceDigest
	record.LastError, record.LastHealth, record.TerminalTarget = nil, nil, ""
	record.UpdatedAt = m.now()
	record.Runtime = m.runtimeLocked(record)
	err := m.commitLocked(func(d *diskState) { remember(d, old); d.Records[record.ServiceID] = record })
	m.mu.Unlock()
	if err != nil {
		return Record{}, err
	}
	m.notify(record)
	m.launch(scope, record.ServiceID, record.Generation, "")
	current, ok := m.current(record.ServiceID)
	if ok && current.Generation == record.Generation && current.State == "ready" {
		return current, nil
	}
	if ok && current.Generation == record.Generation && current.LastError != nil {
		return current, current.LastError
	}
	return record, &Error{Code: "START_FAILED", Message: "the earlier version did not start either"}
}

// rolledBack says in the operation's result that the service went back. The
// operation stays failed: what it asked for did not happen.
func (m *Manager) rolledBack(key string, reason *Error, restored Record, err error) {
	if key == "" {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	_ = m.commitLocked(func(d *diskState) {
		op, ok := d.Operations[key]
		if !ok {
			return
		}
		failure := *reason
		details := map[string]any{}
		for name, value := range reason.Details {
			details[name] = value
		}
		if err == nil {
			failure.Message += "; the last version that worked was started again and is running"
			details["rolled_back"], details["generation"] = true, restored.Generation
		} else {
			failure.Message += "; the last version that worked could not be started again either"
			details["rolled_back"] = false
		}
		failure.Details = details
		op.Status, op.Error = "failed", &failure
		d.Operations[key] = op
	})
}

// resumeActivation takes up a run that was putting its result into use when
// the previous process stopped. The record says how far it got.
func (m *Manager) resumeActivation(id string) {
	defer m.wg.Done()
	m.mu.Lock()
	run := m.runs[id]
	if run == nil || run.Over() {
		m.mu.Unlock()
		return
	}
	service := run.ServiceID
	done := make(chan struct{})
	m.queueLocked(service, func() {
		defer close(done)
		m.mu.Lock()
		run := m.runs[id]
		scope, key, generation := run.scope(), run.Key, run.Generation
		record, ok := m.disk.Records[service]
		rolling := run.Rollback != nil
		m.mu.Unlock()
		if !ok || record.ControlID != key {
			m.finishRun(id, RunCancelled, &Error{Code: "OPERATION_CANCELLED", Message: "a later request for this service replaced the one this build was for"})
			return
		}
		if record.Generation < generation || record.Generation == generation && record.Instance == (Instance{}) && !rolling {
			// Nothing of the new generation was started yet: do it now.
			m.activate(id)
			return
		}
		if record.State == "reconciling" {
			m.check(record)
			record, _ = m.current(service)
		}
		if record.State == "ready" && !rolling && record.Generation == generation {
			m.completeOp(key, nil)
			m.finishRun(id, RunSucceeded, nil)
			return
		}
		interrupted := &Error{Code: CodeStartInterrupted, Message: "the host was restarted while this version was being started", Retryable: true}
		if rolling {
			var reason *Error
			m.changeRun(id, func(run *hostRun) {
				reason = run.Rollback.Reason
				run.Rollback.State = "failed"
				if record.State == "ready" {
					run.Rollback.State, run.Rollback.Generation = "restored", record.Generation
				} else {
					run.Rollback.Error = interrupted
				}
			})
			m.finishRun(id, RunFailed, reason)
			return
		}
		if active(record.State) && record.State != "stopping" {
			m.failAndStop(record, key, interrupted)
		}
		m.settleActivation(id, scope, generation)
	})
	m.mu.Unlock()
	select {
	case <-done:
	case <-m.ctx.Done():
	}
}

// ---- which results are kept ----

// noteReleaseLocked records that a generation started from a build result has
// answered its health check. The host keeps two releases of a service on its
// own account: the one that runs and the one before it, which is where a
// rollback goes.
func (m *Manager) noteReleaseLocked(r Record) {
	if r.Artifact == nil {
		return
	}
	releases := m.disk.Releases[r.ServiceID]
	if len(releases) > 0 && releases[0].Artifact.Digest == r.Artifact.Digest && releases[0].SpecDigest == r.SpecDigest && releases[0].Generation == r.Generation {
		return
	}
	spec := r.Spec
	spec.LeaseSeconds, spec.DisplayName = 0, ""
	release := Release{Artifact: *r.Artifact, Spec: spec, SpecDigest: r.SpecDigest, SourceDigest: r.SourceDigest, Generation: r.Generation, At: m.now()}
	kept := []Release{release}
	for _, earlier := range releases {
		if len(kept) < 2 && (earlier.Artifact.Digest != release.Artifact.Digest || earlier.SpecDigest != release.SpecDigest) {
			kept = append(kept, earlier)
		}
	}
	_ = m.commitLocked(func(d *diskState) {
		if d.Releases == nil {
			d.Releases = map[string][]Release{}
		}
		d.Releases[r.ServiceID] = kept
	})
	m.nextCollect = time.Time{}
}

// Results reports what the host keeps of a service's build results.
func (m *Manager) Results(scope Scope, serviceID string) (ServiceResults, error) {
	scope, err := checkScope(scope)
	if err != nil {
		return ServiceResults{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.fencedLocked(scope) {
		return ServiceResults{}, Fail("NOT_FOUND", "conversation not found")
	}
	r, err := m.ownedLocked(scope, serviceID)
	if err != nil {
		return ServiceResults{}, err
	}
	results := ServiceResults{Releases: []Release{}, Held: []string{}}
	if r.Artifact != nil {
		ref := *r.Artifact
		results.Current = &ref
	}
	data, _ := json.Marshal(m.disk.Releases[serviceID])
	_ = json.Unmarshal(data, &results.Releases)
	if results.Releases == nil {
		results.Releases = []Release{}
	}
	results.Held = append(results.Held, m.disk.Held[serviceID]...)
	return results, nil
}

// HoldResults replaces the set of build results the caller wants kept for a
// service beside the ones the host keeps on its own. It is how a version
// store keeps the results of the versions it still offers to go back to: call
// it with the digests of all of them whenever that set changes. The answer is
// the digests that are in fact kept; one that is missing from it is gone from
// the runner, and its version has to be built again before it can run.
//
// The rule for a result nobody holds: the runner keeps it while a service of
// the account runs it, while it is one of a service's two newest releases
// that answered, while a run that built it is not over, and, for a build of a
// service's source that was put into use nowhere, for a day or until a newer
// such build of the service replaces it. Everything else is deleted from the
// runner at the next maintenance round, and all of a service's results when
// the service is.
func (m *Manager) HoldResults(ctx context.Context, scope Scope, serviceID string, digests []string) ([]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	scope, err := checkScope(scope)
	if err != nil {
		return nil, err
	}
	if len(digests) > 200 {
		return nil, Fail("INVALID_ARGUMENT", "at most 200 results can be held for one service")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return nil, Fail("FEATURE_DISABLED", "service manager is closed")
	}
	if m.fencedLocked(scope) {
		return nil, Fail("NOT_FOUND", "conversation not found")
	}
	r, err := m.ownedLocked(scope, serviceID)
	if err != nil {
		return nil, err
	}
	if m.disk.DeletingServices[serviceID] {
		return nil, deletionPending()
	}
	// A result the collector is deleting at this moment cannot be taken back.
	referenced := m.referencedLocked()[r.Owner]
	held := []string{}
	for _, digest := range digests {
		_, known := m.disk.Artifacts[r.Owner][digest]
		if known && (!m.collecting[r.Owner] || referenced[digest]) && !slices.Contains(held, digest) {
			held = append(held, digest)
		}
	}
	sort.Strings(held)
	if slices.Equal(held, m.disk.Held[serviceID]) {
		return held, nil
	}
	err = m.commitLocked(func(d *diskState) {
		if d.Held == nil {
			d.Held = map[string][]string{}
		}
		if d.Held[serviceID] = held; len(held) == 0 {
			delete(d.Held, serviceID)
		}
	})
	if err != nil {
		return nil, err
	}
	m.nextCollect = time.Time{}
	return held, nil
}

// referencedLocked lists, per owner, the results something still needs.
func (m *Manager) referencedLocked() map[string]map[string]bool {
	referenced := map[string]map[string]bool{}
	mark := func(owner, digest string) {
		if referenced[owner] == nil {
			referenced[owner] = map[string]bool{}
		}
		referenced[owner][digest] = true
	}
	for id, r := range m.disk.Records {
		if r.Artifact != nil {
			mark(r.Owner, r.Artifact.Digest)
		}
		for _, release := range m.disk.Releases[id] {
			mark(r.Owner, release.Artifact.Digest)
		}
		for _, digest := range m.disk.Held[id] {
			mark(r.Owner, digest)
		}
	}
	now := m.now()
	newest := map[string]*hostRun{}
	for _, run := range m.runs {
		if !run.Over() {
			if ref := run.result(); ref != nil {
				mark(run.Owner, ref.Digest)
			} else if run.Result != nil {
				mark(run.Owner, run.Result.Digest)
			}
			continue
		}
		// The runner reuses a result within one service only, so the result of
		// a build that was for no service is of no further use to anyone.
		if run.State == RunSucceeded && !run.Activate && run.ServiceID != "" && run.Result != nil && now.Sub(run.FinishedAt) < loneResultKept {
			if other := newest[run.ServiceID]; other == nil || run.FinishedAt.After(other.FinishedAt) {
				newest[run.ServiceID] = run
			}
		}
	}
	for _, run := range newest {
		mark(run.Owner, run.Result.Digest)
	}
	for owner, digests := range m.reading {
		for digest := range digests {
			mark(owner, digest)
		}
	}
	return referenced
}

// enterBuild waits out a round of the collector for this owner. The runner may
// answer a new build with a result it already has, and that must not be one
// the collector is deleting at the same moment.
func (m *Manager) enterBuild(ctx context.Context, owner string) error {
	for {
		m.mu.Lock()
		busy := m.collecting[owner]
		m.mu.Unlock()
		if !busy {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(20 * time.Millisecond):
		}
	}
}

// collectLocked starts a round that deletes, on the runner, the build results
// nothing refers to any more. An owner with a run that is not over, or with a
// build the runner has not said the end of, is left for a later round: its
// build may be about to be answered with one of them.
func (m *Manager) collectLocked(now time.Time) {
	builder, ok := m.options.Runner.(Builder)
	if !ok || len(m.disk.Artifacts) == 0 || m.collectingNow || now.Before(m.nextCollect) {
		return
	}
	m.nextCollect = now.Add(m.options.ArtifactInterval)
	building := map[string]bool{}
	for _, run := range m.runs {
		if !run.Over() {
			building[run.Owner] = true
		}
	}
	// A build the host gave up may still be running on the runner.
	for _, build := range m.disk.Abandoned {
		building[build.Owner] = true
	}
	referenced := m.referencedLocked()
	type garbage struct{ owner, digest string }
	doomed := []garbage{}
	for owner, digests := range m.disk.Artifacts {
		if building[owner] {
			continue
		}
		for digest := range digests {
			if !referenced[owner][digest] {
				doomed = append(doomed, garbage{owner, digest})
				m.collecting[owner] = true
			}
		}
	}
	if len(doomed) == 0 {
		return
	}
	sort.Slice(doomed, func(i, j int) bool {
		return doomed[i].owner < doomed[j].owner || doomed[i].owner == doomed[j].owner && doomed[i].digest < doomed[j].digest
	})
	m.collectingNow = true
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		retry := false
		for _, item := range doomed {
			ctx, cancel := context.WithTimeout(m.ctx, 30*time.Second)
			err := builder.DeleteArtifact(ctx, item.owner, item.digest)
			cancel()
			var refused *Error
			gone := err == nil || errors.As(err, &refused) && (refused.Code == CodeArtifactInvalid || refused.Code == "NOT_FOUND" || refused.Code == CodeBuildNotFound)
			if !gone {
				retry = true
				continue
			}
			m.mu.Lock()
			_ = m.commitLocked(func(d *diskState) {
				delete(d.Artifacts[item.owner], item.digest)
				if len(d.Artifacts[item.owner]) == 0 {
					delete(d.Artifacts, item.owner)
				}
			})
			m.mu.Unlock()
		}
		m.mu.Lock()
		m.collecting, m.collectingNow = map[string]bool{}, false
		if retry {
			m.nextCollect = m.now().Add(m.options.ArtifactInterval)
		}
		m.mu.Unlock()
	}()
}

// ---- what start, restart and the receipts need of build runs ----

// runOfLocked is the run that belongs to an operation, or else the unfinished
// run that is about to start or replace a service.
func (m *Manager) runOfLocked(key, serviceID string) *BuildRun {
	var run *hostRun
	if key != "" {
		run = m.runs[m.runKeys[key]]
	}
	if run == nil && serviceID != "" {
		run = m.runs[m.pending[serviceID]]
	}
	if run == nil {
		return nil
	}
	public := run.public()
	return &public
}

// attachBuild adds a run to a receipt as "build". This is how a start or a
// restart says that it is building: the record keeps saying what is true of
// the generation that runs, and build.state and build.steps say how far its
// next version is.
func attachBuild(receipt json.RawMessage, build *BuildRun) json.RawMessage {
	if build == nil {
		return receipt
	}
	var fields map[string]any
	if json.Unmarshal(receipt, &fields) != nil {
		return receipt
	}
	fields["build"] = build
	data, _ := json.Marshal(fields)
	return data
}

// interruptRunsLocked stops waiting on a service's unfinished runs after a
// later request took the service over. Each finds out why when it looks at the
// record, and ends as cancelled.
func (m *Manager) interruptRunsLocked(serviceID, except string) {
	for id, run := range m.runs {
		if run.ServiceID == serviceID && run.Activate && !run.Over() && id != except && run.State != RunActivating {
			run.replaced = true
			if cancel := m.runCancel[id]; cancel != nil {
				cancel()
			}
		}
	}
}

// dropRunLocked removes a run that was registered but whose order could not be
// recorded. Its goroutine finds nothing and ends.
func (m *Manager) dropRunLocked(run *hostRun) {
	if m.pending[run.ServiceID] == run.ID {
		delete(m.pending, run.ServiceID)
	}
	if cancel := m.runCancel[run.ID]; cancel != nil {
		cancel()
	}
	m.forgetRunLocked(run.ID)
}

// dropRunsLocked removes the selected runs with what they belonged to: the
// finished ones at once, the others as soon as they notice.
func (m *Manager) dropRunsLocked(selected func(*hostRun) bool) {
	for id, run := range m.runs {
		if !selected(run) {
			continue
		}
		if run.Over() {
			m.forgetRunLocked(id)
			continue
		}
		run.Cancelled = true
		if cancel := m.runCancel[id]; cancel != nil {
			cancel()
		}
	}
}

// presetLocked checks an order that starts a kept build result, and returns the
// specification to run it with. It takes a platform that runs such a service;
// whether it could build one does not matter, since the result is there.
func (m *Manager) presetLocked(record Record, plan *deployment, spec Spec, recorded bool) (Spec, error) {
	if !m.view.Negotiated || !m.view.Has(FeatureArtifactLaunch) {
		return spec, cannotBuild("this platform's runner cannot start a service from a build result")
	}
	digest := plan.Preset.Digest
	if _, known := m.disk.Artifacts[record.Owner][digest]; !known || m.collecting[record.Owner] && !m.referencedLocked()[record.Owner][digest] {
		return spec, &Error{Code: CodeArtifactInvalid, Message: "this build result is no longer kept on the runner; build the version again"}
	}
	if recorded {
		found := false
		for _, release := range m.disk.Releases[record.ServiceID] {
			if release.Artifact.Digest == digest {
				spec, found = release.Spec, true
				spec.Name, spec.LeaseSeconds = record.Spec.Name, record.Spec.LeaseSeconds
				if plan.Preset.Entry == "" {
					plan.Preset.Entry = release.Artifact.Entry
				}
				break
			}
		}
		if !found {
			return spec, Fail("INVALID_ARGUMENT", "the host no longer knows the specification this result ran with; give the one to run it with")
		}
	}
	if _, usable := m.view.Profile(spec.Profile, spec.Version); !usable {
		// Say so now: what runs is stopped before the next is started.
		return spec, m.view.unavailable(spec.Profile, spec.Version)
	}
	for _, arg := range spec.StartArgv {
		if strings.Contains(arg, "{{ARTIFACT}}") && plan.Preset.Entry == "" {
			return spec, Fail("INVALID_ARGUMENT", "the start command uses {{ARTIFACT}}, so the result's entry is needed")
		}
	}
	return spec, nil
}

// acceptRunLocked accepts a restart that is carried out by a build run. A
// service that is running keeps running, untouched, until the run has a result
// to replace it with; one that is not running gets its next generation now,
// waiting for the build as a first start does. It unlocks mu.
func (m *Manager) acceptRunLocked(scope Scope, key, order string, record Record, spec Spec, plan *deployment) (json.RawMessage, error) {
	now := m.now()
	run := m.newRunLocked(scope, key, order, spec)
	run.ServiceID, run.Subject, run.Activate = record.ServiceID, record.ServiceID, true
	run.Tested, run.Collect = plan != nil && plan.Test, m.collectsLocked(scope, spec)
	if plan != nil && plan.Preset != nil {
		preset, result := *plan.Preset, *plan.Preset
		run.Preset, run.Result, run.Collect = &preset, &result, false
		run.PresetSource = m.sourceOfLocked(record, preset.Digest)
	}
	if err := m.admitBuildLocked(run, replacesRunsOf(record.ServiceID)); err != nil {
		m.mu.Unlock()
		return nil, err
	}
	old := record
	record.ControlID = key
	record.Revision++
	record.UpdatedAt = now
	if active(old.State) {
		run.Generation = record.Generation + 1
	} else {
		run.Fresh = true
		record.Generation++
		run.Generation = record.Generation
		record.Spec, record.SpecDigest = spec, specDigest(spec)
		if scope.Workspace != "" {
			record.Workspace = scope.Workspace
		}
		record.Runtime = m.runtimeWithLocked(m.policyLocked(), record, m.orderedConfigLocked(record.ServiceID, plan))
		record.SourceDigest, record.Artifact, record.Instance = "", nil, Instance{}
		record.State, record.Phase = "preparing", "snapshot"
		if run.builds() || run.tests() {
			record.Phase = "build"
		}
		record.LastError, record.StorageWarning, record.LastHealth, record.TerminalTarget = nil, nil, nil, ""
	}
	op := operation{Action: "restart", Digest: order, ServiceID: record.ServiceID, Generation: run.Generation, Status: "accepted", Created: now}
	err := m.startRunLocked(run)
	if err == nil {
		err = m.commitLocked(func(d *diskState) {
			if run.Fresh {
				remember(d, old)
			}
			d.Records[record.ServiceID] = record
			d.Operations[key] = op
			plan.saveConfig(d, record.ServiceID)
		})
		if err != nil {
			m.dropRunLocked(run)
		}
	}
	if err != nil {
		m.mu.Unlock()
		return nil, err
	}
	if cancel := m.launchCancel[record.ServiceID]; cancel != nil {
		cancel()
	}
	m.interruptRunsLocked(record.ServiceID, run.ID)
	started := run.public()
	m.mu.Unlock()
	m.notify(record)
	return attachBuild(receipt(record, operationID(key), true), &started), nil
}

// released notes what a generation that has just answered its health check
// means for the service's releases. One that runs its source as it is ends the
// line: there is no result of it to go back to, and going back past it to an
// older version would not be going back.
func (m *Manager) released(r Record) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if current, ok := m.disk.Records[r.ServiceID]; !ok || current.Generation != r.Generation {
		return
	}
	if r.Artifact != nil {
		m.noteReleaseLocked(r)
	} else if len(m.disk.Releases[r.ServiceID]) > 0 {
		_ = m.commitLocked(func(d *diskState) { delete(d.Releases, r.ServiceID) })
		m.nextCollect = time.Time{}
	}
}

// rollBackFailed is the rollback of a start or restart that no build run
// carries out: a generation that failed to start is replaced by the service's
// newest release, if it has one that is not what failed.
func (m *Manager) rollBackFailed(scope Scope, id string, generation int, key string) {
	if m.ctx.Err() != nil {
		return
	}
	failed, ok := m.current(id)
	if !ok || failed.Generation != generation || failed.State != "failed" || failed.ControlID != key {
		return
	}
	release, possible := m.rollbackTarget(failed)
	if !possible {
		return
	}
	reason := failed.LastError
	if reason == nil {
		reason = &Error{Code: "START_FAILED", Message: "the new version did not start"}
	}
	restored, err := m.restore(scope, failed, release)
	m.rolledBack(key, reason, restored, err)
}

// runOfReceipt takes the run out of the receipt of an accepted order: the run
// as it was when the order was accepted, or, for an order that was repeated,
// as it is now.
func runOfReceipt(receipt json.RawMessage) (BuildRun, error) {
	var fields struct {
		Build *BuildRun `json:"build"`
	}
	if json.Unmarshal(receipt, &fields) != nil || fields.Build == nil {
		return BuildRun{}, Fail("OPERATION_RESULT_EXPIRED", "the details of this order are no longer kept; it was not repeated")
	}
	if fields.Build.Steps == nil {
		fields.Build.Steps = []BuildRunStep{}
	}
	return *fields.Build, nil
}

// Deploy builds a project and puts the result into use. It is the start action
// (no ServiceID) or the restart action with a complete replacement
// specification (an existing service), carried out by a build run:
//
//   - The source is read from Spec.ProjectRoot under the scope's Workspace, so
//     to deploy a stored version, materialize it into a directory and bind
//     that directory as the Workspace.
//   - While the build runs, a service that was running keeps running what it
//     ran. A build or a test that fails changes nothing about it.
//   - Then the running generation is stopped and the result started. If it
//     does not answer its health check within its start wait, it is stopped
//     and the service's newest release that did answer is started again; the
//     run then ends as failed with Rollback saying what happened.
//   - A specification without build steps is deployed the same way. On a
//     platform with FeatureSourceArtifact a standing service's source is then
//     kept as a result like a build's, so that such a version can be gone back
//     to as well; a website's source, and any on another platform, is started
//     as it is, and the host keeps no source to bring it back from.
//
// The run is returned at once, in state "preparing"; follow it with BuildRun
// or SubscribeBuildRuns. It is over in one of four states: succeeded (the new
// version runs), failed or timed-out (Error says why; with Rollback set, the
// earlier version runs again), cancelled (by CancelBuildRun, or because a
// later stop, restart, deploy or deletion took the service over). By the time
// a run is over, the operation it carried out is settled too: the status
// action shows it completed, failed with the same reason, or cancelled. The
// service's record changes as it does for a start or a restart, and its
// receipts carry the run as "build".
//
// OperationID makes the order idempotent, as for every mutating request. A
// second order for a service replaces a first that has not begun to replace
// the running generation.
func (m *Manager) Deploy(ctx context.Context, scope Scope, order DeployOrder) (BuildRun, error) {
	scope, err := checkScope(scope)
	if err != nil {
		return BuildRun{}, err
	}
	if order.Test && len(order.Spec.Test) == 0 {
		return BuildRun{}, Fail("INVALID_ARGUMENT", "the specification has no test steps: there is nothing to test")
	}
	request := Request{Action: "start", OperationID: order.OperationID, Spec: order.Spec}
	if order.ServiceID != "" {
		spec := order.Spec
		spec.Name, spec.LeaseSeconds = "", 0
		request = Request{Action: "restart", OperationID: order.OperationID, ServiceID: order.ServiceID, Replacement: &spec}
	}
	receipt, err := m.execute(ctx, scope, request, &deployment{Test: order.Test, Config: order.Config})
	if err != nil {
		return BuildRun{}, err
	}
	return runOfReceipt(receipt)
}

// ActivateResult puts a build result the runner still holds into use without
// building: going back to an earlier version, or forward again. It is carried
// out like a Deploy from the point where the result exists, including the
// return to the newest release if the activated one does not answer. A result
// that is no longer kept is refused with ARTIFACT_INVALID; deploy that
// version's source again instead.
func (m *Manager) ActivateResult(ctx context.Context, scope Scope, order ActivateOrder) (BuildRun, error) {
	scope, err := checkScope(scope)
	if err != nil {
		return BuildRun{}, err
	}
	if order.ServiceID == "" || !resultDigestForm.MatchString(order.Artifact.Digest) {
		return BuildRun{}, Fail("INVALID_ARGUMENT", "a service and a build result are required")
	}
	preset := order.Artifact
	request := Request{Action: "restart", OperationID: order.OperationID, ServiceID: order.ServiceID}
	if order.Spec != nil {
		spec := *order.Spec
		spec.Name, spec.LeaseSeconds = "", 0
		request.Replacement = &spec
	}
	receipt, err := m.execute(ctx, scope, request, &deployment{Preset: &preset, Recorded: order.Spec == nil, Config: order.Config})
	if err != nil {
		return BuildRun{}, err
	}
	return runOfReceipt(receipt)
}
