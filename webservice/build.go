package webservice

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"maps"
	"path"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

// Builds (docs/design/web-services.md §3.3, §4.2) are background jobs. One is
// created with what it is to do, is given its source, waits for its turn, and
// runs: one container per step, each in its toolchain's image, over a volume
// with the source, the service's own cache and a disk for temporary files. What
// it keeps is copied to a result volume and known from then on by its digest.
//
//	waiting-source → queued → running → succeeded | failed | timed-out | cancelled
//
// Of a build the state directory has a record, the output of its steps and its
// reports. A runner that was restarted continues with those that had not begun
// and ends those that had: half a build cannot be continued.
const (
	purposeArtifact = "artifact"
	purposeTest     = "test"

	maxPendingBuilds  = 64
	sourceExpires     = 30 * time.Minute
	sourceTransfer    = 15 * time.Minute
	cancelConfirm     = 10 * time.Second
	defaultBuildCache = 4096 // MiB

	// buildRecipe is part of what a result was made from. It changes when the
	// runner comes to build differently.
	buildRecipe = 1
)

var (
	_ Builder        = (*DockerRunner)(nil)
	_ ArtifactLister = (*DockerRunner)(nil)
	_ ArtifactReader = (*DockerRunner)(nil)
	_ DataBackuper   = (*DockerRunner)(nil)

	errBuildCancelled = errors.New("build cancelled")
	errRunnerStopping = errors.New("runner stopping")

	sourceDigestForm = regexp.MustCompile(`^[a-f0-9]{64}$`)

	defaultBuildLimits = BuildLimits{CPUs: 2, MemoryMiB: 2048, Seconds: 600, DiskMiB: 4096}
	minBuildLimits     = BuildLimits{CPUs: 0.1, MemoryMiB: 64, Seconds: 1, DiskMiB: 16}
	maxBuildLimits     = BuildLimits{CPUs: 64, MemoryMiB: 256 << 10, Seconds: 24 * 3600, DiskMiB: 1 << 20}
)

// builds are the jobs of a runner.
type builds struct {
	mu     sync.Mutex // of everything here and in the jobs; not held over a call to Docker
	jobs   map[string]*buildJob
	busy   map[string]bool // cache volumes of running builds
	active int
	closed bool
	held   bool // while steps that an earlier process left may still run
	wg     sync.WaitGroup
	ctx    context.Context
	cancel context.CancelCauseFunc

	results sync.RWMutex    // of the records of results; held while a start copies one, never under mu
	readers map[string]bool // containers that trees are read through
	large   chan struct{}   // one place, for what is read of a tree with very many files

	grace     time.Duration // see making
	latePause time.Duration // see lookAfter
	patience  time.Duration // with what is being removed already

	sweepMu sync.Mutex
	swept   time.Time
}

type buildJob struct {
	savedBuild
	uploading bool
	cpus      float64                 // what its steps get, set when it runs
	network   buildNetwork            // that they are on
	logs      []*buildLog             // of the steps that began in this process
	stop      context.CancelCauseFunc // while it runs
	over      chan struct{}           // closed once it is
	late      bool                    // Docker did not answer a request to make something of it
}

// savedBuild is build.json.
type savedBuild struct {
	Request  BuildRequest   `json:"request"`
	Build    Build          `json:"build"`
	Key      string         `json:"key,omitempty"` // what an artifact is made from
	Receipt  *SourceReceipt `json:"receipt,omitempty"`
	QueuedAt time.Time      `json:"queued_at,omitzero"`
}

func buildOver(state string) bool {
	switch state {
	case BuildSucceeded, BuildFailed, BuildTimedOut, BuildCancelled:
		return true
	}
	return false
}

func normalizeBuildOptions(o *DockerRunnerOptions) error {
	if o.BuildConcurrency == 0 {
		o.BuildConcurrency = 2
	}
	if o.BuildSourceMiB == 0 {
		o.BuildSourceMiB = defaultSourceBytes >> 20
	}
	if o.BuildSourceFiles == 0 {
		o.BuildSourceFiles = defaultSourceFiles
	}
	if o.BuildCacheMiB == 0 {
		o.BuildCacheMiB = defaultBuildCache
	}
	o.BuildLimits = fillBuildLimits(o.BuildLimits, defaultBuildLimits)
	if err := checkBuildLimits(o.BuildLimits); err != nil {
		return Fail("INVALID_RUNNER_CONFIG", "build limits: "+err.Error())
	}
	if o.BuildConcurrency < 1 || o.BuildConcurrency > 64 || o.BuildSourceMiB < 1 || o.BuildSourceMiB > 4096 || o.BuildSourceFiles < 1 || o.BuildSourceFiles > 1_000_000 || o.BuildCacheMiB < 64 || o.BuildCacheMiB > 1<<20 {
		return Fail("INVALID_RUNNER_CONFIG", "invalid build settings")
	}
	if o.DependenciesVolume != "" && !runnerID.MatchString(o.DependenciesVolume) {
		return Fail("INVALID_RUNNER_CONFIG", "the dependencies volume must be named like a Docker volume")
	}
	return nil
}

// fillBuildLimits takes what a request leaves out from the runner's own.
func fillBuildLimits(l, from BuildLimits) BuildLimits {
	return BuildLimits{CPUs: cmp.Or(l.CPUs, from.CPUs), MemoryMiB: cmp.Or(l.MemoryMiB, from.MemoryMiB), Seconds: cmp.Or(l.Seconds, from.Seconds), DiskMiB: cmp.Or(l.DiskMiB, from.DiskMiB)}
}

func checkBuildLimits(l BuildLimits) error {
	lo, hi := minBuildLimits, maxBuildLimits
	for _, c := range []struct {
		name             string
		value, low, high float64
	}{{"cpus", l.CPUs, lo.CPUs, hi.CPUs}, {"memory_mib", float64(l.MemoryMiB), float64(lo.MemoryMiB), float64(hi.MemoryMiB)}, {"seconds", float64(l.Seconds), float64(lo.Seconds), float64(hi.Seconds)}, {"disk_mib", float64(l.DiskMiB), float64(lo.DiskMiB), float64(hi.DiskMiB)}} {
		if !(c.value >= c.low && c.value <= c.high) {
			return &Error{Code: "INVALID_ARGUMENT", Message: fmt.Sprintf("limits.%s must be between %v and %v", c.name, c.low, c.high), Details: map[string]any{"field": "limits." + c.name}}
		}
	}
	return nil
}

func (r *DockerRunner) intakeLimits() intakeLimits {
	return intakeLimits{bytes: int64(r.opts.BuildSourceMiB) << 20, files: r.opts.BuildSourceFiles}
}

func (r *DockerRunner) normalizeBuild(req BuildRequest) (BuildRequest, error) {
	invalid := func(what string) (BuildRequest, error) { return req, Fail("INVALID_ARGUMENT", what) }
	if !runnerID.MatchString(req.BuildID) {
		return invalid("build_id must be letters, digits, - and _")
	}
	if req.Owner == "" || req.Scope == "" || len(req.Owner) > 1024 || len(req.Scope) > 1024 || req.ServiceID != "" && !runnerID.MatchString(req.ServiceID) {
		return invalid("a build needs its owner and scope, and the service ID in its usual form")
	}
	if !sourceDigestForm.MatchString(req.SourceDigest) {
		return invalid("source_digest must be a SHA-256 in hexadecimal")
	}
	switch req.Purpose {
	case purposeArtifact:
		if err := checkArtifactSpec(req.Artifact); err != nil {
			return req, err
		}
	case purposeTest:
		req.Artifact = nil // a test keeps nothing
	default:
		return invalid("purpose must be artifact or test")
	}
	if err := checkSteps(req.Steps, req.Purpose); err != nil {
		return req, err
	}
	if len(req.Steps) == 0 {
		req.Steps = []BuildStep{} // which is the same as none
	}
	req.Limits = fillBuildLimits(req.Limits, r.opts.BuildLimits)
	if err := checkBuildLimits(req.Limits); err != nil {
		return req, err
	}
	// It is kept with the record, which has to be read again.
	if data, err := json.Marshal(req); err != nil || len(data) > maxBuildFile/4 {
		return invalid("the request is too large")
	}
	return req, nil
}

// CreateBuild returns at once. With an ID that exists it returns that build as
// it is. If the same source was already built with the same steps and images
// for the same service, the build is over: it has that result.
func (r *DockerRunner) CreateBuild(ctx context.Context, req BuildRequest) (Build, error) {
	req, err := r.normalizeBuild(req)
	if err != nil {
		return Build{}, err
	}
	b := &r.builds
	b.mu.Lock()
	build, known, err := b.existing(req)
	b.mu.Unlock()
	if known || err != nil {
		return build, err
	}
	toolchains, err := r.toolchains(ctx, req)
	if err != nil {
		return Build{}, err
	}
	if len(req.Steps) > 0 {
		if reason, err := r.dependenciesMissing(ctx); err != nil {
			return Build{}, err
		} else if reason != "" {
			return Build{}, Fail("PROFILE_UNAVAILABLE", "this runner cannot build: "+reason)
		}
	}
	job := newBuildJob(req, toolchains)
	earlier, err := r.reusableBuild(ctx, job)
	if err != nil {
		return Build{}, err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if build, known, err := b.existing(req); known || err != nil {
		return build, err
	}
	if b.closed {
		return Build{}, runnerUnavailable("the runner is stopping")
	}
	if earlier != nil {
		r.reuseLocked(job, earlier)
	} else {
		pending := 0
		for _, other := range b.jobs {
			if !buildOver(other.Build.State) {
				pending++
			}
		}
		if pending >= maxPendingBuilds {
			return Build{}, &Error{Code: "RUNNER_CAPACITY", Message: fmt.Sprintf("%d builds are already waiting or running", pending), Retryable: true}
		}
	}
	if err := r.saveBuild(job); err != nil {
		return Build{}, err
	}
	b.jobs[req.BuildID] = job
	return job.view(), nil
}

func runnerUnavailable(message string) *Error {
	return &Error{Code: "RUNNER_UNAVAILABLE", Message: message, Retryable: true}
}

func newBuildJob(req BuildRequest, toolchains map[string]string) *buildJob {
	now := time.Now().UTC()
	job := &buildJob{over: make(chan struct{}), savedBuild: savedBuild{Request: req, Build: Build{BuildID: req.BuildID, State: BuildWaitingSource, Toolchains: toolchains, Steps: []BuildStepState{}, CreatedAt: now, UpdatedAt: now}}}
	for _, step := range req.Steps {
		name := []rune(strings.Join(step.Argv, " "))
		if len(name) > 200 {
			name = append(name[:200], '…')
		}
		job.Build.Steps = append(job.Build.Steps, BuildStepState{Name: string(name), Toolchain: step.Toolchain, State: BuildQueued})
	}
	if req.Purpose == purposeArtifact {
		// Of the same service only: a build may have written to the service's
		// cache what makes the next one different, and no other service is to
		// depend on that. The profile has a part in it by its toolchains, and
		// without any by its rules.
		profile := ""
		if len(req.Steps) == 0 {
			profile = req.Profile
		}
		data, _ := json.Marshal(struct {
			Recipe                          int
			Owner, Scope, ServiceID, Source string
			Steps                           []BuildStep
			Artifact                        *ArtifactSpec
			Toolchains                      map[string]string
			Profile                         string `json:",omitempty"`
		}{buildRecipe, req.Owner, req.Scope, req.ServiceID, req.SourceDigest, req.Steps, req.Artifact, toolchains, profile})
		job.Key = digestID(string(data))
	}
	return job
}

// existing returns the build that was created with this ID before.
func (b *builds) existing(req BuildRequest) (Build, bool, error) {
	job := b.jobs[req.BuildID]
	if job == nil {
		return Build{}, false, nil
	}
	if job.Request.Owner != req.Owner || job.Request.Scope != req.Scope || job.Request.ServiceID != req.ServiceID {
		return Build{}, true, Fail("PERMISSION_DENIED", "a build with this ID belongs to another service")
	}
	have, _ := json.Marshal(job.Request)
	want, _ := json.Marshal(req)
	if string(have) != string(want) {
		return Build{}, true, Fail("IDEMPOTENCY_CONFLICT", "a build with this ID was created from another request")
	}
	return job.view(), true, nil
}

// view is a copy that does not change with the job.
func (j *buildJob) view() Build {
	build := j.Build
	build.Steps = slices.Clone(j.Build.Steps)
	for i, l := range j.logs {
		if l != nil {
			build.Steps[i].LogBytes = l.size()
		}
	}
	build.Toolchains = maps.Clone(j.Build.Toolchains)
	if j.Build.Artifact != nil {
		artifact := *j.Build.Artifact
		build.Artifact = &artifact
	}
	if j.Build.Error != nil {
		failure := *j.Build.Error
		failure.Details = maps.Clone(failure.Details)
		build.Error = &failure
	}
	return build
}

func (b *builds) job(id string) (*buildJob, error) {
	if job := b.jobs[id]; job != nil {
		return job, nil
	}
	return nil, Fail(CodeBuildNotFound, "there is no such build; it may have been too long ago")
}

// reusableBuild looks for the newest build with the same result.
func (r *DockerRunner) reusableBuild(ctx context.Context, job *buildJob) (*buildJob, error) {
	if job.Key == "" {
		return nil, nil
	}
	b := &r.builds
	b.mu.Lock()
	var earlier []*buildJob
	for _, other := range b.jobs {
		if other.Key == job.Key && other.Build.State == BuildSucceeded && other.Build.Artifact != nil {
			earlier = append(earlier, other)
		}
	}
	slices.SortFunc(earlier, func(x, y *buildJob) int { return y.Build.UpdatedAt.Compare(x.Build.UpdatedAt) })
	b.mu.Unlock()
	for _, other := range earlier {
		_, err := r.findArtifact(ctx, job.Request.Owner, other.Build.Artifact.Digest)
		var typed *Error
		if err == nil {
			return other, nil
		}
		if !errors.As(err, &typed) {
			return nil, err
		}
	}
	return nil, nil
}

func (r *DockerRunner) reuseLocked(job, earlier *buildJob) {
	view := earlier.view()
	job.Build.State, job.Build.Reused, job.Build.Steps, job.Build.Step, job.Build.Artifact = BuildSucceeded, true, view.Steps, view.Step, view.Artifact
	r.linkBuildLogs(earlier.Request.BuildID, job.Request.BuildID, len(view.Steps))
	close(job.over)
}

// PutBuildSource streams the source into the build's volume. If it fails the
// build still waits for its source.
func (r *DockerRunner) PutBuildSource(ctx context.Context, id string, source io.Reader) (SourceReceipt, error) {
	b := &r.builds
	b.mu.Lock()
	job, err := b.job(id)
	if err == nil {
		switch {
		case job.Receipt != nil:
			receipt := *job.Receipt
			b.mu.Unlock()
			return receipt, nil // it arrived, but the answer did not
		case job.Build.State != BuildWaitingSource:
			err = Fail("STALE_OPERATION", "the build does not wait for its source: it is "+job.Build.State)
		case job.uploading:
			err = &Error{Code: "RUNNER_CAPACITY", Message: "the build's source is already being received", Retryable: true}
		case b.closed:
			err = runnerUnavailable("the runner is stopping")
		default:
			job.uploading = true
			b.wg.Add(1)
			defer b.wg.Done()
		}
	}
	b.mu.Unlock()
	if err != nil {
		return SourceReceipt{}, err
	}
	bounded, cancel := context.WithTimeout(ctx, sourceTransfer)
	defer cancel()
	stop := context.AfterFunc(b.ctx, cancel)
	defer stop()
	go func() { // it is not worth receiving any more
		select {
		case <-job.over:
			cancel()
		case <-bounded.Done():
		}
	}()
	receipt, err := r.receiveSource(bounded, job.Request, source)
	if err != nil {
		var typed *Error
		if !errors.As(err, &typed) {
			log.Printf("web build %s: receiving its source failed: %v", id, err)
			err = runnerUnavailable("the source could not be stored")
		}
		r.discardBuild(job.Request) // before the next attempt may begin
	}
	b.mu.Lock()
	job.uploading = false
	cancelled := job.Build.State != BuildWaitingSource
	if err == nil && !cancelled {
		job.Receipt, job.QueuedAt, job.Build.State = &receipt, time.Now().UTC(), BuildQueued
		r.saveBuildOrLog(job)
		r.scheduleLocked()
	}
	b.mu.Unlock()
	if cancelled {
		if err == nil {
			r.discardBuild(job.Request)
		}
		r.lookAfter(job, false)
		err = Fail("STALE_OPERATION", "the build was cancelled while its source was being received")
	}
	if err != nil {
		return SourceReceipt{}, err
	}
	return receipt, nil
}

// scheduleLocked starts what may run: in the order in which the sources came,
// not two of one service at a time, and not more than the runner's number.
func (r *DockerRunner) scheduleLocked() {
	b := &r.builds
	if b.held {
		return
	}
	var queued []*buildJob
	for _, job := range b.jobs {
		if job.Build.State == BuildQueued {
			queued = append(queued, job)
		}
	}
	slices.SortFunc(queued, func(x, y *buildJob) int {
		return cmp.Or(x.QueuedAt.Compare(y.QueuedAt), strings.Compare(x.Request.BuildID, y.Request.BuildID))
	})
	for _, job := range queued {
		cache := r.cacheVolume(job.Request)
		if b.closed || b.active >= r.opts.BuildConcurrency {
			return
		}
		if b.busy[cache] {
			continue
		}
		b.busy[cache] = true
		b.active++
		b.wg.Add(1)
		ctx, stop := context.WithCancelCause(b.ctx)
		job.stop, job.Build.State, job.logs = stop, BuildRunning, make([]*buildLog, len(job.Request.Steps))
		r.saveBuildOrLog(job)
		go func() {
			defer b.wg.Done()
			defer stop(nil)
			r.runBuild(ctx, job)
			b.mu.Lock()
			defer b.mu.Unlock()
			delete(b.busy, cache)
			b.active--
			r.scheduleLocked()
		}()
	}
}

// endLocked is the end of a build that is not running.
func (r *DockerRunner) endLocked(job *buildJob, state string, failure *Error) {
	job.Build.State, job.Build.Error = state, failure
	r.saveBuildOrLog(job)
	close(job.over)
}

func (r *DockerRunner) BuildStatus(ctx context.Context, id string) (Build, error) {
	b := &r.builds
	b.mu.Lock()
	defer b.mu.Unlock()
	job, err := b.job(id)
	if err != nil {
		return Build{}, err
	}
	return job.view(), nil
}

// CancelBuild ends a build. Of one that is running it waits a moment for its
// containers to be gone; a build that is over stays as it is.
func (r *DockerRunner) CancelBuild(ctx context.Context, id string) (Build, error) {
	b := &r.builds
	b.mu.Lock()
	job, err := b.job(id)
	if err != nil {
		b.mu.Unlock()
		return Build{}, err
	}
	switch job.Build.State {
	case BuildWaitingSource, BuildQueued:
		queued := job.Build.State == BuildQueued
		r.endLocked(job, BuildCancelled, nil)
		if queued {
			b.wg.Add(1)
			go func() {
				defer b.wg.Done()
				r.discardBuild(job.Request)
			}()
		}
	case BuildRunning:
		job.stop(errBuildCancelled)
	}
	b.mu.Unlock()
	select {
	case <-job.over:
	case <-ctx.Done():
	case <-time.After(cancelConfirm):
	}
	return r.BuildStatus(ctx, id)
}

func (r *DockerRunner) BuildLogs(ctx context.Context, id string, step int, cursor string, limit int) (LogPage, error) {
	if limit == 0 {
		limit = defaultLogPage
	}
	if limit < 1 || limit > maxLogPage {
		return LogPage{}, Fail("INVALID_LOG_CURSOR", "invalid log page limit")
	}
	limit = max(limit, 4) // one character at least
	b := &r.builds
	b.mu.Lock()
	job, err := b.job(id)
	if err == nil && (step < 0 || step >= len(job.Build.Steps)) {
		err = Fail("INVALID_ARGUMENT", fmt.Sprintf("the build has %d steps, counted from 0", len(job.Build.Steps)))
	}
	if err != nil {
		b.mu.Unlock()
		return LogPage{}, err
	}
	state, finished := job.Build.Steps[step], buildOver(job.Build.State)
	var live *buildLog
	if step < len(job.logs) {
		live = job.logs[step]
	}
	b.mu.Unlock()
	scope := digestID(id)[:16]
	offset, err := parseLogCursor(cursor, scope, step)
	if err != nil {
		return LogPage{}, err
	}
	var page logSlice
	switch over := buildOver(state.State); {
	case live != nil:
		page = live.page(offset, limit, over)
	case over:
		if page, err = storedLogPage(r.buildLogPath(id, step), state.LogBytes, offset, limit); err != nil {
			return LogPage{}, Fail("LOG_UNAVAILABLE", "the output of this step was not kept")
		}
	default:
		// Not begun, and if the build is over it never will be.
		page = logSlice{next: offset, eof: finished}
	}
	return LogPage{FromCursor: cursor, NextCursor: logCursor(scope, step, page.next), Text: page.text, Truncated: page.cut, EOF: page.eof}, nil
}

// BuildReports are the files that the report patterns of a test matched, once
// it is over.
func (r *DockerRunner) BuildReports(ctx context.Context, id string) ([]ReportFile, error) {
	b := &r.builds
	b.mu.Lock()
	_, err := b.job(id)
	b.mu.Unlock()
	if err != nil {
		return nil, err
	}
	return r.loadReports(id)
}

// reportName is the path of a report below its step's workdir.
func reportName(name string) (step int, file string, ok bool) {
	parts := strings.SplitN(path.Clean(name), "/", 3)
	if len(parts) != 3 {
		return 0, "", false
	}
	if _, err := fmt.Sscanf(parts[1], "%d", &step); err != nil || step < 0 || step >= maxBuildSteps {
		return 0, "", false
	}
	return step, parts[2], true
}
