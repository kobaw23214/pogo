package webservice

import (
	"context"
	"errors"
	"io"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// dataRunner keeps a string as each service's data, and copies of it.
type dataRunner struct {
	*buildingRunner
	dmu     sync.Mutex
	data    map[string]string
	backups map[string][]DataBackup
	content map[string]string
	fails   map[string]error
	holds   map[string]chan struct{}
	order   []string
	at      time.Time
	reading int
	lost    func() // what a restore that fails leaves
}

// enter notes a call, waits where a test holds it, and fails where one says so.
func (r *dataRunner) enter(ctx context.Context, call, name string) error {
	r.dmu.Lock()
	r.order = append(r.order, strings.TrimSpace(call+" "+name))
	hold, err := r.holds[call], r.fails[call]
	r.dmu.Unlock()
	if hold != nil {
		select {
		case <-hold:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if err == nil {
		err = ctx.Err()
	}
	return err
}

func (r *dataRunner) add(service, id, content string, generation int) DataBackup {
	for _, b := range r.backups[service] {
		if b.ID == id {
			return b
		}
	}
	r.at = r.at.Add(time.Minute)
	b := DataBackup{ID: id, Generation: generation, Files: 1, Bytes: int64(len(content)), Digest: digest(content), CreatedAt: r.at}
	r.backups[service] = append(r.backups[service], b)
	r.content[service+id] = content
	return b
}

func (r *dataRunner) BackupData(ctx context.Context, rec Record, id string) (DataBackup, error) {
	if err := r.enter(ctx, "backup", id); err != nil {
		return DataBackup{}, err
	}
	r.dmu.Lock()
	defer r.dmu.Unlock()
	return r.add(rec.ServiceID, id, r.data[rec.ServiceID], rec.Generation), nil
}

func (r *dataRunner) ReceiveDataBackup(ctx context.Context, rec Record, id string, content io.Reader) (DataBackup, error) {
	if err := r.enter(ctx, "receive", id); err != nil {
		return DataBackup{}, err
	}
	data, err := io.ReadAll(content)
	if err != nil {
		return DataBackup{}, err
	}
	r.dmu.Lock()
	defer r.dmu.Unlock()
	return r.add(rec.ServiceID, id, string(data), 0), nil
}

func (r *dataRunner) DataBackups(ctx context.Context, rec Record) ([]DataBackup, error) {
	r.dmu.Lock()
	hold := r.holds["list"]
	if hold != nil {
		r.order = append(r.order, "list")
	}
	r.dmu.Unlock()
	if hold != nil {
		select {
		case <-hold:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	r.dmu.Lock()
	defer r.dmu.Unlock()
	if err := r.fails["list"]; err != nil {
		return nil, err
	}
	return append([]DataBackup(nil), r.backups[rec.ServiceID]...), nil
}

func (r *dataRunner) ReadDataBackup(_ context.Context, rec Record, id string) (io.ReadCloser, error) {
	r.dmu.Lock()
	defer r.dmu.Unlock()
	content, there := r.content[rec.ServiceID+id]
	if !there {
		return nil, Fail(CodeBackupNotFound, "there is no such backup")
	}
	return io.NopCloser(strings.NewReader(content)), nil
}

func (r *dataRunner) RestoreData(ctx context.Context, rec Record, id string) error {
	if err := r.enter(ctx, "restore", id); err != nil {
		r.dmu.Lock()
		defer r.dmu.Unlock()
		if r.lost != nil {
			r.lost()
		}
		return err
	}
	r.mu.Lock()
	_, running := r.instances[rec.ServiceID]
	r.mu.Unlock()
	r.dmu.Lock()
	defer r.dmu.Unlock()
	if running {
		r.violation("the data of a service that runs was replaced")
		return Fail("STOP_UNCONFIRMED", "it runs")
	}
	content, there := r.content[rec.ServiceID+id]
	if !there {
		return Fail(CodeBackupNotFound, "there is no such backup")
	}
	r.data[rec.ServiceID] = content
	return nil
}

func (r *dataRunner) DeleteDataBackup(ctx context.Context, rec Record, id string) error {
	if err := r.enter(ctx, "delete", id); err != nil {
		return err
	}
	r.dmu.Lock()
	defer r.dmu.Unlock()
	for i, b := range r.backups[rec.ServiceID] {
		if b.ID == id {
			r.backups[rec.ServiceID] = slices.Delete(r.backups[rec.ServiceID], i, i+1)
			return nil
		}
	}
	return Fail(CodeBackupNotFound, "there is no such backup")
}

func (r *dataRunner) Start(ctx context.Context, l Launch) (Instance, error) {
	r.dmu.Lock()
	hold := r.holds["start"]
	if hold != nil {
		r.order = append(r.order, "start")
	}
	r.dmu.Unlock()
	if hold != nil {
		select {
		case <-hold:
		case <-ctx.Done():
			return Instance{}, ctx.Err()
		}
	}
	return r.buildingRunner.Start(ctx, l)
}

func (r *dataRunner) ReadArtifact(_ context.Context, owner, digest string) (io.ReadCloser, error) {
	r.dmu.Lock()
	err := r.fails["read"]
	r.reading++
	r.dmu.Unlock()
	if err != nil {
		return nil, err
	}
	r.bmu.Lock()
	held := r.artifacts[owner][digest]
	r.bmu.Unlock()
	if !held {
		return nil, Fail(CodeArtifactInvalid, "the runner does not hold this build result")
	}
	return io.NopCloser(strings.NewReader("the files of " + digest)), nil
}

func (r *dataRunner) set2(change func(*dataRunner)) {
	r.dmu.Lock()
	defer r.dmu.Unlock()
	change(r)
}

func (r *dataRunner) calls() []string {
	r.dmu.Lock()
	defer r.dmu.Unlock()
	return append([]string{}, r.order...)
}

func (r *dataRunner) now(service string) string {
	r.dmu.Lock()
	defer r.dmu.Unlock()
	return r.data[service]
}

// hold keeps calls from going on until what it returns is called.
func (r *dataRunner) hold(call string) func() {
	gate := make(chan struct{})
	r.set2(func(r *dataRunner) { r.holds[call] = gate })
	return sync.OnceFunc(func() {
		r.set2(func(r *dataRunner) { delete(r.holds, call) })
		close(gate)
	})
}

// dataFixture is a manager with a standing service that runs and has data.
func dataFixture(t *testing.T, tweak ...func(*Options)) (*Manager, Scope, *dataRunner, *pickyGateway, BuildRun) {
	t.Helper()
	runner := &dataRunner{data: map[string]string{}, backups: map[string][]DataBackup{}, content: map[string]string{}, fails: map[string]error{}, holds: map[string]chan struct{}{}, at: time.Date(2026, 11, 26, 0, 0, 0, 0, time.UTC)}
	all := append([]func(*Options){func(o *Options) {
		runner.buildingRunner = o.Runner.(*buildingRunner)
		runner.caps.Features = append(runner.caps.Features, FeatureDataBackup, FeatureArtifactContent, FeatureSourceArtifact)
		o.Runner = runner
	}}, tweak...)
	m, s, _, gateway := buildingFixture(t, all...)
	unit := unitScope(s, "wu_app")
	run, err := m.Deploy(context.Background(), unit, DeployOrder{OperationID: "first", Spec: goSpec("svc")})
	if err != nil {
		t.Fatal(err)
	}
	first := waitRun(t, m, unit, run.ID, runOver)
	if first.State != RunSucceeded {
		t.Fatalf("%+v %+v", first, first.Error)
	}
	runner.set2(func(r *dataRunner) { r.data[first.ServiceID] = "one" })
	return m, Scope{Owner: unit.Owner, Unit: unit.Unit}, runner, gateway, first
}

// within bounds what a test waits for.
func within(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	return ctx
}

// Who holds a service's results may read them. One that is read is not deleted,
// whatever else lets go of it.
func TestReadResult(t *testing.T) {
	m, unit, runner, _, first := dataFixture(t)
	ctx := within(t)
	content, err := m.ReadResult(ctx, unit, first.ServiceID, first.Result.Digest)
	if err != nil {
		t.Fatal(err)
	}
	if data, err := io.ReadAll(content); err != nil || string(data) != "the files of "+first.Result.Digest {
		t.Fatalf("%s %v", data, err)
	}
	// Two newer versions push it out of what the host keeps.
	workspace, _ := m.current(first.ServiceID)
	full := Scope{Owner: unit.Owner, Unit: unit.Unit, Workspace: workspace.Workspace}
	for _, version := range []string{"v2", "v3"} {
		writeProject(t, full, "svc", version)
		run, err := m.Deploy(ctx, full, DeployOrder{OperationID: version, ServiceID: first.ServiceID, Spec: goSpec("svc")})
		if err != nil {
			t.Fatal(err)
		}
		if done := waitRun(t, m, full, run.ID, runOver); done.State != RunSucceeded {
			t.Fatalf("%+v %+v", done, done.Error)
		}
	}
	time.Sleep(150 * time.Millisecond) // several rounds of maintenance
	if !slices.Contains(runner.holdsOf(unit.Owner), first.Result.Digest) {
		t.Fatal("a result was deleted while it was read")
	}
	// Being read does not make it one of the service's again.
	second, err := m.ReadResult(ctx, unit, first.ServiceID, first.Result.Digest)
	if err == nil {
		second.Close()
	}
	if err = content.Close(); err != nil {
		t.Fatal(err)
	}
	_ = content.Close()
	waitTold(t, "that it is deleted", func() bool { return !slices.Contains(runner.holdsOf(unit.Owner), first.Result.Digest) })
	_, err = m.ReadResult(ctx, unit, first.ServiceID, first.Result.Digest)
	requireCode(t, err, CodeArtifactInvalid)
	m.mu.Lock()
	left := len(m.reading)
	m.mu.Unlock()
	if left != 0 {
		t.Fatalf("still being read: %d", left)
	}
}

func (r *dataRunner) holdsOf(owner string) []string { return r.buildingRunner.holds(owner) }

func TestReadResultIsTheServicesOwn(t *testing.T) {
	m, unit, runner, _, first := dataFixture(t)
	ctx := within(t)
	record, _ := m.current(first.ServiceID)
	other := Scope{Owner: unit.Owner, Unit: "wu_other", Workspace: record.Workspace}
	run, err := m.Deploy(ctx, other, DeployOrder{OperationID: "other", Spec: appSpecOf("other", "svc")})
	if err != nil {
		t.Fatal(err)
	}
	theirs := waitRun(t, m, other, run.ID, runOver)
	if theirs.State != RunSucceeded || theirs.Result.Digest == first.Result.Digest {
		t.Fatalf("%+v %+v", theirs, theirs.Error)
	}
	bare := Scope{Owner: other.Owner, Unit: other.Unit}
	// What it builds without putting it into use is its own as well.
	writeProject(t, other, "svc", "lone")
	lone, err := m.Build(ctx, Scope{Owner: unit.Owner, Unit: unit.Unit, Workspace: record.Workspace}, BuildOrder{OperationID: "lone", ServiceID: first.ServiceID, Spec: goSpec("svc")})
	if err != nil {
		t.Fatal(err)
	}
	built := waitRun(t, m, unit, lone.ID, runOver)
	if built.State != RunSucceeded {
		t.Fatalf("%+v %+v", built, built.Error)
	}
	for name, tc := range map[string]struct {
		scope   Scope
		service string
		digest  string
		code    string
	}{
		"its own":             {unit, first.ServiceID, first.Result.Digest, ""},
		"the other's own":     {bare, theirs.ServiceID, theirs.Result.Digest, ""},
		"a build of its":      {unit, first.ServiceID, built.Result.Digest, ""},
		"another service's":   {unit, first.ServiceID, theirs.Result.Digest, CodeArtifactInvalid},
		"through another":     {bare, first.ServiceID, first.Result.Digest, "NOT_FOUND"},
		"another account":     {Scope{Owner: "owner-b", Unit: unit.Unit}, first.ServiceID, first.Result.Digest, "NOT_FOUND"},
		"a conversation":      {Scope{Owner: unit.Owner, Session: "session"}, first.ServiceID, first.Result.Digest, "NOT_FOUND"},
		"none there is":       {unit, first.ServiceID, strings.Repeat("0", 64), CodeArtifactInvalid},
		"no digest":           {unit, first.ServiceID, "", CodeArtifactInvalid},
		"no service there is": {unit, "ws_nothing", first.Result.Digest, "NOT_FOUND"},
		"nobody":              {Scope{}, first.ServiceID, first.Result.Digest, "PERMISSION_DENIED"},
	} {
		content, err := m.ReadResult(ctx, tc.scope, tc.service, tc.digest)
		if tc.code == "" {
			if err != nil {
				t.Errorf("%s: %v", name, err)
				continue
			}
			content.Close()
			continue
		}
		if e := new(Error); !errors.As(err, &e) || e.Code != tc.code {
			t.Errorf("%s: %v, want %s", name, err, tc.code)
		}
	}
	// What the host holds for it at a caller's request is its own too, and what
	// it has lost is nobody's.
	if held, err := m.HoldResults(ctx, unit, first.ServiceID, []string{theirs.Result.Digest}); err != nil || len(held) != 1 {
		t.Fatalf("%v %v", held, err)
	}
	if content, err := m.ReadResult(ctx, unit, first.ServiceID, theirs.Result.Digest); err != nil {
		t.Error(err)
	} else {
		content.Close()
	}
	runner.bmu.Lock()
	delete(runner.artifacts[unit.Owner], first.Result.Digest)
	runner.bmu.Unlock()
	_, err = m.ReadResult(ctx, unit, first.ServiceID, first.Result.Digest)
	requireCode(t, err, CodeArtifactInvalid)
	// One that the host has found to be gone is not asked for.
	asked := runner.reading
	m.mu.Lock()
	err = m.commitLocked(func(d *diskState) { delete(d.Artifacts[unit.Owner], theirs.Result.Digest) })
	m.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	_, err = m.ReadResult(ctx, bare, theirs.ServiceID, theirs.Result.Digest)
	requireCode(t, err, CodeArtifactInvalid)
	if runner.reading != asked {
		t.Fatal("the runner was asked")
	}
	runner.set2(func(r *dataRunner) { r.fails["read"] = Fail("RUNNER_UNAVAILABLE", "away") })
	_, err = m.ReadResult(ctx, unit, first.ServiceID, built.Result.Digest)
	requireCode(t, err, "RUNNER_UNAVAILABLE")
	m.mu.Lock()
	left := len(m.reading)
	m.mu.Unlock()
	if left != 0 {
		t.Fatalf("still being read: %d", left)
	}
}

// Whichever way a result is the service's, it is.
func TestWhichResultsAreAServices(t *testing.T) {
	m, unit, _, _, first := dataFixture(t)
	ctx := within(t)
	id, digest := first.ServiceID, first.Result.Digest
	// No check of it has a say in what it ran.
	if _, err := m.Execute(ctx, unit, Request{Action: "stop", OperationID: "stop", ServiceID: id}); err != nil {
		t.Fatal(err)
	}
	waitManager(t, m, unit, id, "stopped")
	deleting(t, m, unit.Owner)
	m.mu.Lock()
	record, releases, runs := m.disk.Records[id], m.disk.Releases[id], m.runs
	m.mu.Unlock()
	for name, keep := range map[string]func(d *diskState, r *Record) (built bool){
		"it runs it":      func(_ *diskState, r *Record) bool { r.Artifact = record.Artifact; return false },
		"it ran it":       func(d *diskState, _ *Record) bool { d.Releases = map[string][]Release{id: releases}; return false },
		"it is held":      func(d *diskState, _ *Record) bool { d.Held = map[string][]string{id: {digest}}; return false },
		"its build":       func(*diskState, *Record) bool { return true },
		"nothing does it": func(*diskState, *Record) bool { return false },
	} {
		built := false
		only := func() error {
			m.mu.Lock()
			defer m.mu.Unlock()
			err := m.commitLocked(func(d *diskState) {
				r := d.Records[id]
				r.Artifact, d.Releases, d.Held = nil, nil, nil
				built = keep(d, &r)
				d.Records[id] = r
			})
			m.runs = map[string]*hostRun{}
			if built {
				for _, run := range runs {
					lone := *run
					lone.Activate, lone.State, lone.FinishedAt = false, RunSucceeded, m.now()
					m.runs[lone.ID] = &lone
				}
			}
			return err
		}
		if err := only(); err != nil {
			t.Fatal(err)
		}
		content, err := m.ReadResult(ctx, unit, id, digest)
		if err == nil {
			content.Close()
		}
		if ours := err == nil; ours == (name == "nothing does it") {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// appSpecOf is a Go service under another name, of the same project.
func appSpecOf(name, project string) Spec {
	spec := goSpec(name)
	spec.ProjectRoot = project
	spec.Artifact = &ArtifactSpec{Include: []string{"app"}, Entry: "app"}
	return spec
}

// deleting has the host be at the results of an account, and deletes none of
// them, until what it returns is called.
func deleting(t *testing.T, m *Manager, owner string) func() {
	t.Helper()
	waitTold(t, "that no results are being deleted", func() bool {
		m.mu.Lock()
		defer m.mu.Unlock()
		if m.collectingNow {
			return false
		}
		m.collectingNow, m.collecting[owner] = true, true
		return true
	})
	over := sync.OnceFunc(func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		m.collectingNow = false
		delete(m.collecting, owner)
	})
	t.Cleanup(over)
	return over
}

// One that is being deleted at this moment is not taken back.
func TestReadResultThatIsBeingDeleted(t *testing.T) {
	m, unit, runner, _, first := dataFixture(t)
	ctx := within(t)
	record, _ := m.current(first.ServiceID)
	full := Scope{Owner: unit.Owner, Unit: unit.Unit, Workspace: record.Workspace}
	finished := deleting(t, m, unit.Owner)
	m.mu.Lock()
	old := "0" + first.Result.Digest[1:]
	err := m.commitLocked(func(d *diskState) { d.Artifacts[unit.Owner][old] = d.Artifacts[unit.Owner][first.Result.Digest] })
	var over *hostRun
	for _, run := range m.runs {
		over = run
	}
	lone := *over
	lone.ID, lone.Activate, lone.State, lone.FinishedAt = "bld_lone", false, RunSucceeded, m.now().Add(-48*time.Hour)
	lone.Result = &ArtifactRef{Digest: old}
	m.runs[lone.ID] = &lone
	m.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	runner.bmu.Lock()
	runner.artifacts[unit.Owner][old] = true
	runner.bmu.Unlock()
	_, err = m.ReadResult(ctx, unit, first.ServiceID, old)
	requireCode(t, err, CodeArtifactInvalid)
	// One that something needs is not among those.
	content, err := m.ReadResult(ctx, full, first.ServiceID, first.Result.Digest)
	if err != nil {
		t.Fatal(err)
	}
	content.Close()
	finished()
	waitTold(t, "that it is deleted", func() bool { return !slices.Contains(runner.holdsOf(unit.Owner), old) })
	_, err = m.ReadResult(ctx, unit, first.ServiceID, old)
	requireCode(t, err, CodeArtifactInvalid)
}

func TestReadResultEndsWithItsReader(t *testing.T) {
	m, unit, _, _, first := dataFixture(t)
	ctx, cancel := context.WithCancel(within(t))
	if _, err := m.ReadResult(ctx, unit, first.ServiceID, first.Result.Digest); err != nil {
		t.Fatal(err)
	}
	reading := func() int {
		m.mu.Lock()
		defer m.mu.Unlock()
		return m.reading[unit.Owner][first.Result.Digest]
	}
	again, err := m.ReadResult(within(t), unit, first.ServiceID, first.Result.Digest)
	if err != nil || reading() != 2 {
		t.Fatalf("%d %v", reading(), err)
	}
	cancel() // it was never closed
	waitTold(t, "that the first is over", func() bool { return reading() == 1 })
	again.Close()
	if reading() != 0 {
		t.Fatal(reading())
	}
	gone, cancelled := context.WithCancel(within(t))
	cancelled()
	if _, err = m.ReadResult(gone, unit, first.ServiceID, first.Result.Digest); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestReadResultNeedsARunnerThatHandsItOut(t *testing.T) {
	m, unit, runner, _, first := dataFixture(t)
	runner.set(func(r *capabilityRunner) { r.caps.Features = without(r.caps.Features, FeatureArtifactContent) })
	if err := m.Preflight(within(t)); err != nil {
		t.Fatal(err)
	}
	_, err := m.ReadResult(within(t), unit, first.ServiceID, first.Result.Digest)
	requireCode(t, err, "FEATURE_UNAVAILABLE")
	if runner.reading != 0 {
		t.Fatal("it was asked all the same")
	}
	plain, s, _, _ := buildingFixture(t, func(o *Options) {
		inner := o.Runner.(*buildingRunner)
		inner.caps.Features = append(inner.caps.Features, FeatureArtifactContent)
	})
	service, run := deployed(t, plain, s, "svc")
	_, err = plain.ReadResult(within(t), s, service.ServiceID, run.Result.Digest)
	requireCode(t, err, "FEATURE_UNAVAILABLE")
}
