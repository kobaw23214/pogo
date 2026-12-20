package webservice

import (
	"archive/tar"
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	buildLabel = "pogo.web.build"
	roleLabel  = "pogo.web.role"

	roleBuild       = "build-" // of everything that a build makes
	roleBuildSource = roleBuild + "source"
	roleBuildTemp   = roleBuild + "temp"
	roleBuildResult = roleBuild + "result"
	roleBuildCache  = roleBuild + "cache"
	roleBuildStep   = roleBuild + "step"
	roleBuildWatch  = roleBuild + "watch"
	roleBuildHelper = roleBuild + "helper"

	roleBuildNetwork = roleBuild + "network"

	roleArtifactCopy = "artifact-copy" // a generation's

	resultDir = "/out" // where a helper has the volume of a result

	killConfirm     = 20 * time.Second
	collectTimeout  = 10 * time.Minute
	volumeTimeout   = 2 * time.Minute
	replacePatience = 10 * time.Second
	createGrace     = 5 * time.Second
	latePause       = time.Second
	lateRounds      = 7 // two minutes
)

func (r *DockerRunner) buildName(id string) string {
	return r.opts.Prefix + "-build-" + digestID(r.opts.Installation + "\x00" + id)[:20]
}

// cacheVolume is the service's own: what a build leaves there no other
// service's build ever sees.
func (r *DockerRunner) cacheVolume(req BuildRequest) string {
	return r.opts.Prefix + "-cache-" + digestID(strings.Join([]string{r.opts.Installation, req.Owner, req.Scope, req.ServiceID}, "\x00"))[:20]
}

func (r *DockerRunner) cacheLabels(req BuildRequest) map[string]string {
	labels := map[string]string{managedLabel: "true", "pogo.web.installation": r.opts.Installation, "pogo.web.owner": digestID(req.Owner), "pogo.web.session": digestID(req.Scope), roleLabel: roleBuildCache}
	if req.ServiceID != "" {
		labels["pogo.web.service"] = req.ServiceID
	}
	return labels
}

func (r *DockerRunner) buildLabels(req BuildRequest, role string) map[string]string {
	labels := r.cacheLabels(req)
	labels[roleLabel], labels[buildLabel] = role, req.BuildID
	return labels
}

func volumeMount(source, target string, readOnly bool) map[string]any {
	return map[string]any{"Type": "volume", "Source": source, "Target": target, "ReadOnly": readOnly, "VolumeOptions": map[string]any{"NoCopy": true}}
}

// long is a request that may take its time: the context is its only limit.
func (r *DockerRunner) long(ctx context.Context, method, endpoint string, body io.Reader, content string) (*http.Response, error) {
	return r.rawWith(r.stream, ctx, method, endpoint, body, content)
}

// making asks Docker to make something of a build. Docker goes on with it when
// the build is cancelled meanwhile, and it would not be there yet when everything
// of the build is removed. So it is waited for, a moment.
func (r *DockerRunner) making(ctx context.Context, build string, do func(context.Context) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	b := &r.builds
	lasting, cancel := context.WithCancel(context.WithoutCancel(ctx))
	defer cancel()
	stop := context.AfterFunc(ctx, func() {
		select {
		case <-time.After(b.grace):
			cancel()
		case <-lasting.Done():
		}
	})
	defer stop()
	err := do(lasting)
	var refused *dockerError
	var typed *Error
	if err != nil && !errors.As(err, &refused) && !errors.As(err, &typed) {
		b.mu.Lock()
		defer b.mu.Unlock()
		if job := b.jobs[build]; job != nil {
			job.late = true
		}
	}
	return err
}

// lookAfter goes on removing everything of a build that is over, for a while, if
// there was no answer to a request that makes something of it: Docker may still
// make it, and it would keep the volumes of the build, and its service, from
// being removed.
func (r *DockerRunner) lookAfter(job *buildJob, keepResult bool) {
	b := &r.builds
	b.mu.Lock()
	defer b.mu.Unlock()
	if !job.late {
		return
	}
	b.wg.Add(1) // who calls is among those that are waited for
	go func() {
		defer b.wg.Done()
		pause := b.latePause
		for range lateRounds {
			select {
			case <-b.ctx.Done():
				return // the next process sweeps when it starts
			case <-time.After(pause):
			}
			ctx, cancel := context.WithTimeout(b.ctx, volumeTimeout)
			_ = r.removeBuildContainers(ctx, job.Request)
			r.removeBuildVolumes(ctx, job.Request, keepResult)
			cancel()
			pause *= 2
		}
	}()
}

func (r *DockerRunner) removeContainer(ctx context.Context, name string) error {
	for began := time.Now(); ; {
		// v: an image may declare volumes of its own.
		err := r.request(ctx, "DELETE", "/containers/"+name+"?force=true&v=true", nil, nil)
		if statusIs(err, 404) {
			return nil
		}
		// Somebody was about to, such as an earlier process that was killed then.
		var refused *dockerError
		if !errors.As(err, &refused) || !strings.Contains(refused.Message, "already in progress") || time.Since(began) > r.builds.patience {
			return err
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// removeVolume removes a volume that is no longer needed. One that cannot be
// removed now is left to the next sweep.
func (r *DockerRunner) removeVolume(ctx context.Context, name string) {
	ctx, cancel := context.WithTimeout(ctx, volumeTimeout)
	defer cancel()
	res, err := r.long(ctx, "DELETE", "/volumes/"+name, nil, "")
	if err == nil {
		res.Body.Close()
	} else if !statusIs(err, 404) {
		log.Printf("web build: volume %s could not be removed: %v", name, err)
	}
}

// removeBuildContainers removes everything of a build that runs, and what it
// runs on.
func (r *DockerRunner) removeBuildContainers(ctx context.Context, req BuildRequest) error {
	name := r.buildName(req.BuildID)
	suffixes := []string{"-load", "-help", "-watch"}
	for i := range req.Steps {
		suffixes = append(suffixes, "-s"+strconv.Itoa(i))
	}
	var failures []error
	for _, suffix := range suffixes {
		failures = append(failures, r.removeContainer(ctx, name+suffix))
	}
	if r.opts.DependencyProxy != "" && len(req.Steps) > 0 {
		failures = append(failures, r.removeBuildNetwork(ctx, name+"-net"))
	}
	return errors.Join(failures...)
}

// endBuildContainers does not return before they are gone, whatever becomes of
// Docker meanwhile: what still runs has the service's cache, which is the next
// build's. Only a runner that stops leaves them to the one after it.
func (r *DockerRunner) endBuildContainers(ctx context.Context, req BuildRequest) {
	for {
		err := r.removeBuildContainers(ctx, req)
		if err == nil {
			return
		}
		select {
		case <-time.After(time.Second):
			continue
		case <-r.builds.ctx.Done():
		case <-ctx.Done():
		}
		log.Printf("web build %s: its containers could not be removed: %v", req.BuildID, err)
		return
	}
}

// discardBuild removes whatever there is of a build that will not run.
func (r *DockerRunner) discardBuild(req BuildRequest) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*volumeTimeout)
	defer cancel()
	if err := r.removeBuildContainers(ctx, req); err != nil {
		log.Printf("web build %s: its containers could not be removed: %v", req.BuildID, err)
	}
	r.removeBuildVolumes(ctx, req, false)
}

func (r *DockerRunner) removeBuildVolumes(ctx context.Context, req BuildRequest, keepResult bool) {
	name := r.buildName(req.BuildID)
	r.removeVolume(ctx, name+"-src")
	r.removeVolume(ctx, name+"-tmp")
	if !keepResult {
		r.removeVolume(ctx, name+"-out")
	}
}

// receiveSource fills a volume with the source.
func (r *DockerRunner) receiveSource(ctx context.Context, req BuildRequest, source io.Reader) (SourceReceipt, error) {
	r.discardBuild(req) // what an attempt left that this process does not know of
	name := r.buildName(req.BuildID)
	err := r.making(ctx, req.BuildID, func(ctx context.Context) error {
		return r.ensureVolume(ctx, name+"-src", r.buildLabels(req, roleBuildSource))
	})
	if err != nil {
		return SourceReceipt{}, err
	}
	// A container that is never started, to put the files through.
	loader := helper{name: name + "-load", labels: r.buildLabels(req, roleBuildHelper), program: "pass", user: "1000:1000", memoryMiB: 64, mounts: []any{volumeMount(name+"-src", buildSourceDir, false)}}
	if err := r.createHelper(ctx, loader); err != nil {
		return SourceReceipt{}, err
	}
	defer r.dropHelper(loader.name)
	limits := r.intakeLimits()
	limits.anyTime = len(req.Steps) == 0 // as a start from a snapshot has them
	reading, writing := io.Pipe()
	var summary sourceSummary
	cleaned := make(chan error, 1)
	go func() {
		var err error
		summary, err = cleanSource(source, writing, limits)
		_ = writing.CloseWithError(err)
		cleaned <- err
	}()
	// false keeps the owner the archive names; see putArchive.
	res, err := r.long(ctx, "PUT", "/containers/"+loader.name+"/archive?copyUIDGID=false&path="+url.QueryEscape(buildSourceDir), reading, "application/x-tar")
	if err == nil {
		res.Body.Close()
	}
	_ = reading.CloseWithError(io.ErrClosedPipe)
	sourceErr := <-cleaned
	var typed *Error
	switch {
	case errors.As(sourceErr, &typed):
		return SourceReceipt{}, sourceErr // it is why Docker had no more to read
	case err != nil:
		return SourceReceipt{}, err
	case sourceErr != nil:
		return SourceReceipt{}, sourceErr
	case !summary.matches(req.SourceDigest):
		return SourceReceipt{}, &Error{Code: "SOURCE_CHANGED", Message: "the source that was sent is not the one that was announced", Details: map[string]any{"digest": summary.walked, "marked_digest": summary.markedWalked}}
	}
	return SourceReceipt{Files: summary.files, Bytes: summary.bytes, Digest: req.SourceDigest}, nil
}

// prepareBuild makes the rest of a build's volumes and gives them all to the
// user that steps run as. The cache is among them only now: the build before
// this one may have emptied it. Without steps nothing but the result is needed.
func (r *DockerRunner) prepareBuild(ctx context.Context, req BuildRequest) error {
	name, cache := r.buildName(req.BuildID), r.cacheVolume(req)
	if err := r.ownedResource(ctx, "/volumes/"+name+"-src", r.buildLabels(req, roleBuildSource)); statusIs(err, 404) {
		// Docker would make an empty one.
		return sourceMissing("the source of the build was removed before its turn came")
	} else if err != nil {
		return err
	}
	type volume struct {
		name, at string
		mode     int
		labels   map[string]string
	}
	volumes := []volume{{name + "-out", "/v/out", 0o755, r.buildLabels(req, roleBuildResult)}}
	if len(req.Steps) > 0 {
		volumes = append(volumes, volume{name + "-tmp", "/v/tmp", 0o1777, r.buildLabels(req, roleBuildTemp)}, volume{cache, "/v/cache", 0o755, r.cacheLabels(req)})
	}
	roots, mounts := map[string]int{"/v/src": 0o755}, []any{volumeMount(name+"-src", "/v/src", false)}
	for _, v := range volumes {
		if err := r.making(ctx, req.BuildID, func(ctx context.Context) error { return r.ensureVolume(ctx, v.name, v.labels) }); err != nil {
			return err
		}
		roots[v.at], mounts = v.mode, append(mounts, volumeMount(v.name, v.at, false))
	}
	return r.helper(ctx, helper{
		name: name + "-help", labels: r.buildLabels(req, roleBuildHelper), program: pythonOwnVolumes, config: map[string]any{"roots": roots},
		user: "0:0", capabilities: []string{"CHOWN", "FOWNER"}, memoryMiB: 64, timeout: 30 * time.Second, mounts: mounts,
	}, nil, nil)
}

// helper is a trusted program that runs once, in the runner's own image and
// without a network.
type helper struct {
	name         string
	labels       map[string]string
	program      string
	config       any
	user         string
	capabilities []string
	mounts       []any
	memoryMiB    int
	logMiB       int
	timeout      time.Duration
	replace      bool // what has its name
}

func (r *DockerRunner) createHelper(ctx context.Context, h helper) error {
	config, err := json.Marshal(h.config)
	if err != nil {
		return err
	}
	host := map[string]any{"NetworkMode": "none", "ReadonlyRootfs": true, "CapDrop": []string{"ALL"}, "SecurityOpt": []string{"no-new-privileges:true"}, "Memory": int64(h.memoryMiB) << 20, "NanoCpus": 1_000_000_000, "PidsLimit": 16, "Mounts": h.mounts,
		"LogConfig": map[string]any{"Type": "json-file", "Config": map[string]string{"max-size": strconv.Itoa(max(h.logMiB, 1)) + "m", "max-file": "1"}}}
	if len(h.capabilities) > 0 {
		host["CapAdd"] = h.capabilities
	}
	for began := time.Now(); ; {
		if h.replace {
			if err := r.removeContainer(ctx, h.name); err != nil {
				return err
			}
		}
		err := r.making(ctx, h.labels[buildLabel], func(ctx context.Context) error {
			return r.request(ctx, "POST", "/containers/create?name="+h.name, map[string]any{
				"Image": r.opts.Image, "Entrypoint": []string{r.opts.PythonPath, "-I", "-c", h.program, string(config)}, "Cmd": []string{}, "User": h.user, "WorkingDir": "/", "Labels": h.labels, "HostConfig": host,
			}, nil)
		})
		// For a moment a name outlives the container that it was of.
		if !h.replace || !statusIs(err, 409) || time.Since(began) > r.builds.patience {
			return err
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(100 * time.Millisecond):
		}
	}
}

func (r *DockerRunner) dropHelper(name string) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := r.removeContainer(ctx, name); err != nil {
		log.Printf("web build: helper %s could not be removed: %v", name, err)
	}
}

// startHelper starts a helper, unless it was started: by what an earlier process
// had asked for, of one by the same name, when it was killed.
func (r *DockerRunner) startHelper(ctx context.Context, name string) error {
	if err := r.request(ctx, "POST", "/containers/"+name+"/start", nil, nil); !statusIs(err, 304) {
		return err
	}
	return nil
}

// helper runs a helper to its end and decodes what it wrote. A refusal of its
// own comes back as it is. after is called while its volumes can still be read.
func (r *DockerRunner) helper(ctx context.Context, h helper, out any, after func(context.Context) error) error {
	ctx, cancel := context.WithTimeout(ctx, h.timeout)
	defer cancel()
	if err := r.createHelper(ctx, h); err != nil {
		return err
	}
	defer r.dropHelper(h.name)
	if err := r.startHelper(ctx, h.name); err != nil {
		return err
	}
	if err := r.waitExit(ctx, h.name); err != nil {
		return err
	}
	var state dockerContainer
	if err := r.request(ctx, "GET", "/containers/"+h.name+"/json", nil, &state); err != nil {
		return err
	}
	res, err := r.long(ctx, "GET", "/containers/"+h.name+"/logs?stdout=1&stderr=1", nil, "")
	if err != nil {
		return err
	}
	defer res.Body.Close()
	var output limitedBuffer
	if err := copyDockerLog(&output, res.Body); err != nil {
		return err
	}
	if err := helperSays(h.name, state, output.data, out); err != nil {
		return err
	}
	if after != nil {
		return after(ctx)
	}
	return nil
}

// helperSays decodes what a helper that has ended wrote.
func helperSays(name string, state dockerContainer, output []byte, out any) error {
	var refusal struct{ Error *Error }
	switch {
	case state.State.ExitCode == 2 && json.Unmarshal(output, &refusal) == nil && refusal.Error != nil && refusal.Error.Code != "":
		return refusal.Error
	case state.State.Running || state.State.ExitCode != 0:
		return fmt.Errorf("helper %s ended with %d (out of memory: %t): %.500q", name, state.State.ExitCode, state.State.OOMKilled, output)
	}
	if out != nil {
		if err := json.Unmarshal(output, out); err != nil {
			return fmt.Errorf("helper %s: %w", name, err)
		}
	}
	return nil
}

// limitedBuffer keeps the beginning.
type limitedBuffer struct{ data []byte }

func (b *limitedBuffer) Write(p []byte) (int, error) {
	b.data = append(b.data, p[:min(len(p), max(0, 64<<10-len(b.data)))]...)
	return len(p), nil
}

// waitExit returns once a container does not run. It survives a restart of
// Docker, which keeps none of its containers.
func (r *DockerRunner) waitExit(ctx context.Context, name string) error {
	for attempt := 0; ; attempt++ {
		res, err := r.long(ctx, "POST", "/containers/"+name+"/wait?condition=not-running", nil, "")
		if err == nil {
			_, err = io.Copy(io.Discard, io.LimitReader(res.Body, 64<<10))
			res.Body.Close()
			if err == nil {
				return nil
			}
		}
		var refused *dockerError
		if ctx.Err() != nil || errors.As(err, &refused) || attempt == 30 {
			return errors.Join(ctx.Err(), err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
	}
}

// buildOutcome is how a build ended.
type buildOutcome struct {
	state    string
	failure  *Error
	artifact *ArtifactInfo
	keep     bool // the result volume holds it
}

// runBuild is the whole of a build that has its turn. It is over for others
// once none of its containers is left; its volumes go after that.
func (r *DockerRunner) runBuild(ctx context.Context, job *buildJob) {
	began := time.Now()
	outcome, clearCache := r.carryOut(ctx, job)
	cleanup, cancel := context.WithTimeout(context.Background(), 4*volumeTimeout)
	defer cancel()
	r.endBuildContainers(cleanup, job.Request)
	b := &r.builds
	b.mu.Lock()
	if outcome.artifact != nil && errors.Is(context.Cause(ctx), errBuildCancelled) {
		// Cancelled while its result was being kept. Nobody will ask for it.
		b.mu.Unlock()
		r.dropArtifact(job.Request, outcome.artifact.Digest)
		outcome = buildOutcome{state: BuildCancelled}
		b.mu.Lock()
	}
	job.Build.State, job.Build.Error, job.Build.Artifact = outcome.state, outcome.failure, outcome.artifact
	job.logs = nil
	r.saveBuildOrLog(job)
	close(job.over)
	log.Printf("web build %s: %s after %s", job.Request.BuildID, job.Build.State, time.Since(began).Round(100*time.Millisecond))
	b.mu.Unlock()
	r.removeBuildVolumes(cleanup, job.Request, outcome.keep)
	if clearCache {
		r.removeVolume(cleanup, r.cacheVolume(job.Request))
	}
	r.lookAfter(job, outcome.keep)
}

func (r *DockerRunner) carryOut(ctx context.Context, job *buildJob) (outcome buildOutcome, clearCache bool) {
	req := job.Request
	if err := r.prepareBuild(ctx, req); err != nil {
		return r.unfinished(ctx, job, err), false
	}
	if len(req.Steps) == 0 {
		return r.collectResult(ctx, job, nil), false
	}
	job.cpus = r.availableCPUs(ctx, req.Limits.CPUs)
	if err := r.making(ctx, req.BuildID, func(ctx context.Context) (err error) {
		job.network, err = r.openBuildNetwork(ctx, req)
		return err
	}); err != nil {
		return r.unfinished(ctx, job, err), false
	}
	if job.network.name != "" {
		b := &r.builds
		b.mu.Lock()
		job.Build.StepAddress = job.network.step.String()
		r.saveBuildOrLog(job)
		b.mu.Unlock()
	}
	watch, err := r.startWatch(ctx, req)
	if err != nil {
		return r.unfinished(ctx, job, err), false
	}
	defer watch.stop()
	defer func() { clearCache = watch.cacheBytes() > int64(r.opts.BuildCacheMiB)<<20 }()
	deadline := time.Now().Add(time.Duration(req.Limits.Seconds) * time.Second)
	for i := range req.Steps {
		end, err := r.runStep(ctx, job, i, deadline, watch)
		if err != nil {
			return r.unfinished(ctx, job, err), false
		}
		if end.state != BuildSucceeded {
			if req.Purpose == purposeTest && end.state == BuildFailed {
				r.collectReports(ctx, job) // of the tests that did run
			}
			return buildOutcome{state: end.state, failure: end.failure}, false
		}
	}
	b := &r.builds
	b.mu.Lock()
	job.Build.Step = len(req.Steps)
	r.saveBuildOrLog(job)
	b.mu.Unlock()
	if req.Purpose == purposeTest {
		r.collectReports(ctx, job)
		return buildOutcome{state: BuildSucceeded}, false
	}
	return r.collectResult(ctx, job, watch), false
}

// unfinished is the end of a build for a reason that is not its own.
func (r *DockerRunner) unfinished(ctx context.Context, job *buildJob, err error) buildOutcome {
	switch cause := context.Cause(ctx); {
	case errors.Is(cause, errBuildCancelled):
		return buildOutcome{state: BuildCancelled}
	case cause != nil:
		return buildOutcome{state: BuildFailed, failure: buildInterrupted()}
	}
	var typed *Error
	if errors.As(err, &typed) {
		return buildOutcome{state: BuildFailed, failure: typed}
	}
	log.Printf("web build %s could not be carried out: %v", job.Request.BuildID, err)
	return buildOutcome{state: BuildFailed, failure: runnerUnavailable("the build could not be carried out; the runner's log says why")}
}

// availableCPUs: Docker refuses a container more processors than there are. On
// a machine with fewer a build is slower, that is all.
func (r *DockerRunner) availableCPUs(ctx context.Context, want float64) float64 {
	var info struct{ NCPU int }
	if err := r.request(ctx, "GET", "/info", nil, &info); err == nil && info.NCPU > 0 {
		return min(want, float64(info.NCPU))
	}
	return want
}

func (r *DockerRunner) startWatch(ctx context.Context, req BuildRequest) (*buildWatch, error) {
	name := r.buildName(req.BuildID)
	paths := []string{"/v/src", "/v/tmp", "/v/cache"}
	h := helper{
		name: name + "-watch", labels: r.buildLabels(req, roleBuildWatch), program: pythonWatch, config: map[string]any{"paths": paths, "pause": watchPause.Seconds(), "max_depth": maxTreeDepth},
		// Root, for this one capability: a build cannot hide a directory from it.
		user: "0:0", capabilities: []string{"DAC_READ_SEARCH"}, memoryMiB: 256, logMiB: 64, // a day of readings
		mounts: []any{volumeMount(name+"-src", paths[0], true), volumeMount(name+"-tmp", paths[1], true), volumeMount(r.cacheVolume(req), paths[2], true)},
	}
	if err := r.createHelper(ctx, h); err != nil {
		return nil, err
	}
	if err := r.request(ctx, "POST", "/containers/"+h.name+"/start", nil, nil); err != nil {
		return nil, err
	}
	following, stop := context.WithCancel(context.WithoutCancel(ctx))
	watch := newBuildWatch(int64(req.Limits.DiskMiB)<<20, stop)
	go func() {
		defer close(watch.ended)
		if err := r.followLog(following, h.name, watch); err != nil && following.Err() == nil {
			log.Printf("web build %s: measuring it failed: %v", req.BuildID, err)
		}
	}()
	return watch, nil
}

// followLog copies what a container writes until it ends.
func (r *DockerRunner) followLog(ctx context.Context, name string, out io.Writer) error {
	res, err := r.long(ctx, "GET", "/containers/"+name+"/logs?follow=1&stdout=1&stderr=1", nil, "")
	if err != nil {
		return err
	}
	defer res.Body.Close()
	return copyDockerLog(out, res.Body)
}

type stepEnd struct {
	state   string
	failure *Error
}

// runStep runs one step to its end. An error means that this could not be done.
func (r *DockerRunner) runStep(ctx context.Context, job *buildJob, index int, deadline time.Time, watch *buildWatch) (end stepEnd, err error) {
	req, step := job.Request, job.Request.Steps[index]
	name := r.buildName(req.BuildID) + "-s" + strconv.Itoa(index)
	output := &buildLog{}
	b := &r.builds
	b.mu.Lock()
	job.logs[index] = output
	job.Build.Step = index
	job.Build.Steps[index].State, job.Build.Steps[index].StartedAt = BuildRunning, time.Now().UTC()
	r.saveBuildOrLog(job)
	b.mu.Unlock()
	exit := 0
	defer func() {
		// Whatever happens, its container is gone before it is over.
		cleanup, cancel := context.WithTimeout(context.Background(), killConfirm)
		defer cancel()
		if removeErr := r.removeContainer(cleanup, name); removeErr != nil && err == nil {
			log.Printf("web build %s: step %d could not be removed: %v", req.BuildID, index, removeErr)
		}
		if err != nil {
			end.state = BuildFailed
			if errors.Is(context.Cause(ctx), errBuildCancelled) {
				end.state = BuildCancelled
			}
		}
		total, storeErr := r.storeBuildLog(req.BuildID, index, output)
		if storeErr != nil {
			log.Printf("web build %s: the output of step %d could not be kept: %v", req.BuildID, index, storeErr)
		}
		b.mu.Lock()
		defer b.mu.Unlock()
		s := &job.Build.Steps[index]
		s.State, s.ExitCode, s.FinishedAt, s.LogBytes = end.state, exit, time.Now().UTC(), total
		job.logs[index] = nil
		r.saveBuildOrLog(job)
	}()
	failed := func(failure *Error) (stepEnd, error) {
		if failure.Details == nil {
			failure.Details = map[string]any{}
		}
		failure.Details["step"] = index
		output.note("%s", failure.Message)
		return stepEnd{state: BuildFailed, failure: failure}, nil
	}
	notStarted := func(message string) (stepEnd, error) {
		exit = 127
		return failed(&Error{Code: CodeBuildFailed, Message: fmt.Sprintf("step %d could not be started: %s", index+1, message), Details: map[string]any{"reason": "step", "exit_code": exit}})
	}
	if err := r.making(ctx, req.BuildID, func(ctx context.Context) error {
		return r.request(ctx, "POST", "/containers/create?name="+name, r.stepBody(job, index), nil)
	}); err != nil {
		if statusIs(err, 404) {
			return failed(Fail("PROFILE_UNAVAILABLE", "the image of the "+step.Toolchain+" toolchain is not present any more").(*Error))
		}
		return end, err
	}
	if path.Clean(step.Workdir) != "." {
		// Docker would make it, and it would be root's.
		if ok, err := r.isDirectory(ctx, name, path.Join(buildSourceDir, step.Workdir)); err != nil {
			return end, err
		} else if !ok {
			return notStarted("there is no directory " + shorten(step.Workdir))
		}
	}
	if job.network.name != "" && step.Toolchain == "java" {
		if err := r.putMavenSettings(ctx, name); err != nil {
			return end, err
		}
	}
	if err := r.request(ctx, "POST", "/containers/"+name+"/start", nil, nil); err != nil {
		if what, ok := programRefused(err); ok {
			return notStarted(what)
		}
		return end, err
	}
	following, stopFollowing := context.WithCancel(context.WithoutCancel(ctx))
	defer stopFollowing()
	followed := make(chan error, 1)
	go func() { followed <- r.followLog(following, name, &pacedWriter{w: output}) }()
	waiting, stopWaiting := context.WithCancel(context.WithoutCancel(ctx))
	defer stopWaiting()
	exited := make(chan error, 1)
	go func() { exited <- r.waitExit(waiting, name) }()
	timer := time.NewTimer(time.Until(deadline))
	defer timer.Stop()
	timedOut, kill := false, true
	select {
	case err := <-exited:
		if err != nil {
			return end, err
		}
		kill = false
	case <-ctx.Done():
	case <-timer.C:
		timedOut = true
	case <-watch.over:
	case <-watch.ended:
		return end, errors.New("the watcher of the build ended")
	}
	// From here on it ends, whatever becomes of the build.
	closing, cancel := context.WithTimeout(context.WithoutCancel(ctx), killConfirm)
	defer cancel()
	if kill {
		if err := r.request(closing, "POST", "/containers/"+name+"/kill", nil, nil); err != nil && !statusIs(err, 409) && !statusIs(err, 404) {
			return end, err
		}
		select {
		case err := <-exited:
			if err != nil {
				return end, err
			}
		case <-closing.Done():
			return end, errors.New("the step was not seen to end")
		}
	}
	var c dockerContainer
	for attempt := 0; ; attempt++ {
		if err := r.request(closing, "GET", "/containers/"+name+"/json", nil, &c); err != nil {
			return end, err
		}
		// That memory ran out is reported on its own, perhaps a moment later.
		if kill || c.State.ExitCode == 0 || c.State.OOMKilled || attempt == 3 {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	exit = c.State.ExitCode
	r.finishLog(closing, name, output, followed, stopFollowing)
	if cause := context.Cause(ctx); cause != nil && kill {
		output.note("stopped")
		return end, cause
	}
	if timedOut {
		failure := &Error{Code: CodeBuildTimeout, Message: fmt.Sprintf("the build took more than the %d seconds it may take", req.Limits.Seconds), Details: map[string]any{"limit": "time", "seconds": req.Limits.Seconds}}
		end, err := failed(failure)
		end.state = BuildTimedOut
		return end, err
	}
	oom := exit != 0 && c.State.OOMKilled
	if why, over := watch.exceeded(closing); over && !oom {
		return failed(&Error{Code: CodeBuildLimitExceeded, Message: why, Details: watch.details(req.Limits.DiskMiB)})
	}
	switch {
	case exit == 0:
		return stepEnd{state: BuildSucceeded}, nil
	case oom:
		return failed(&Error{Code: CodeBuildLimitExceeded, Message: fmt.Sprintf("the build needs more than the %d MiB of memory it may use", req.Limits.MemoryMiB), Details: map[string]any{"limit": "memory", "memory_mib": req.Limits.MemoryMiB}})
	}
	if job.network.name != "" && step.Toolchain == "python" {
		r.notePipReasons(closing, name, index, output)
	}
	return failed(&Error{Code: CodeBuildFailed, Message: fmt.Sprintf("step %d ended with exit code %d", index+1, exit), Details: map[string]any{"reason": "step", "exit_code": exit}})
}

// finishLog waits for the rest of a step's output. If it was lost on the way it
// is read again as a whole.
func (r *DockerRunner) finishLog(ctx context.Context, name string, output *buildLog, followed <-chan error, stop func()) {
	lost := false
	select {
	case err := <-followed:
		lost = err != nil
	case <-time.After(5 * time.Second):
		stop()
		<-followed
		lost = true
	}
	if !lost {
		return
	}
	res, err := r.long(ctx, "GET", "/containers/"+name+"/logs?stdout=1&stderr=1", nil, "")
	if err != nil {
		return
	}
	defer res.Body.Close()
	again := &buildLog{}
	if copyDockerLog(again, res.Body) == nil && again.total >= output.size() {
		output.mu.Lock()
		output.head, output.tail, output.total = again.head, again.tail, again.total
		output.mu.Unlock()
	}
}

// programRefused is what Docker says about a program that cannot be executed,
// without what it says about itself. Whatever else keeps a container from
// starting is not the project's doing.
func programRefused(err error) (string, bool) {
	var refused *dockerError
	if !errors.As(err, &refused) {
		return "", false
	}
	i := strings.LastIndex(refused.Message, "exec: ")
	if i < 0 {
		return "", false
	}
	return shorten(strings.TrimSpace(refused.Message[i+len("exec: "):])), true
}

// isDirectory asks for a path inside a container. A link is not a directory.
func (r *DockerRunner) isDirectory(ctx context.Context, container, target string) (bool, error) {
	res, err := r.raw(ctx, "HEAD", "/containers/"+container+"/archive?path="+url.QueryEscape(target), nil, "")
	if statusIs(err, 404) || statusIs(err, 400) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	res.Body.Close()
	return statIsDirectory(res.Header.Get("X-Docker-Container-Path-Stat")), nil
}

// statIsDirectory reads Docker's description of a path: the mode is Go's.
func statIsDirectory(header string) bool {
	data, err := base64.StdEncoding.DecodeString(header)
	var stat struct{ Mode fs.FileMode }
	return err == nil && json.Unmarshal(data, &stat) == nil && stat.Mode.IsDir()
}

// stepBody is the container of a step: the same for every step but for its
// image, its command and its directory. What runs in it is untrusted.
func (r *DockerRunner) stepBody(job *buildJob, index int) map[string]any {
	req, step := job.Request, job.Request.Steps[index]
	name, memory, disk := r.buildName(req.BuildID), int64(req.Limits.MemoryMiB)<<20, int64(req.Limits.DiskMiB)<<20
	mounts := []any{volumeMount(name+"-src", buildSourceDir, false), volumeMount(r.cacheVolume(req), buildCacheDir, false), volumeMount(name+"-tmp", buildTempDir, false)}
	if r.opts.DependenciesVolume != "" {
		mounts = append(mounts, volumeMount(r.opts.DependenciesVolume, buildDepsDir, true))
	}
	host := map[string]any{
		"NetworkMode": cmp.Or(job.network.name, "none"), "ReadonlyRootfs": true, "CapDrop": []string{"ALL"}, "SecurityOpt": []string{"no-new-privileges:true"}, "Init": true,
		"Memory": memory, "MemorySwap": memory, "NanoCpus": int64(job.cpus * 1_000_000_000), "PidsLimit": buildPids,
		// Services go first, for processor time and when memory is short.
		"CpuShares": 512, "OomScoreAdj": 500,
		"Ulimits":   []any{map[string]any{"Name": "fsize", "Soft": disk, "Hard": disk}, map[string]any{"Name": "core", "Soft": 0, "Hard": 0}},
		"Mounts":    mounts,
		"LogConfig": map[string]any{"Type": "json-file", "Config": map[string]string{"max-size": "8m", "max-file": "2"}},
	}
	body := map[string]any{
		"Image": job.Build.Toolchains[step.Toolchain], "Entrypoint": step.Argv[:1], "Cmd": append([]string{}, step.Argv[1:]...), "User": "1000:1000",
		"WorkingDir": path.Join(buildSourceDir, step.Workdir), "Labels": r.buildLabels(req, roleBuildStep), "Env": buildEnv(step, index, r.opts.DependenciesVolume != "", job.network.name != ""),
		"Healthcheck": map[string]any{"Test": []string{"NONE"}}, "HostConfig": host,
	}
	if n := job.network; n.name != "" {
		body["NetworkingConfig"] = map[string]any{"EndpointsConfig": map[string]any{n.name: map[string]any{"IPAMConfig": map[string]any{"IPv4Address": n.step.String()}}}}
		// The proxy is known without asking for it, and whoever is asked has
		// nobody to ask in turn.
		host["ExtraHosts"], host["Dns"] = []string{dependencyHost + ":" + n.proxy.String()}, []string{noNameserver}
	}
	return body
}

// collectResult copies what is kept of a build that went well. The copy is not
// among what the build may use, but it may not take the last of the disk either;
// that of a build without steps, which nobody watches, is no larger than its
// source.
func (r *DockerRunner) collectResult(ctx context.Context, job *buildJob, watch *buildWatch) buildOutcome {
	req, name := job.Request, r.buildName(job.Request.BuildID)
	var summary struct {
		Digest, Entry string
		Bytes         int64
		Files, Left   int
		LeftNames     []string `json:"left_names"`
	}
	collecting, stop := context.WithCancel(ctx)
	defer stop()
	if watch != nil {
		go func() {
			select {
			case <-watch.over:
				stop()
			case <-collecting.Done():
			}
		}()
	}
	// Nothing was installed for what is kept without steps.
	var check func(context.Context) error
	if len(req.Steps) == 0 {
		check = func(ctx context.Context) error {
			res, err := r.long(ctx, "GET", "/containers/"+name+"-help/archive?path="+resultDir, nil, "")
			if err != nil {
				return err
			}
			defer res.Body.Close()
			return checkPlainResult(req.Profile, res.Body)
		}
	}
	err := r.helper(collecting, helper{
		name: name + "-help", labels: r.buildLabels(req, roleBuildHelper), program: pythonCollect, user: "1000:1000", memoryMiB: 512, timeout: collectTimeout,
		config: map[string]any{"source": buildSourceDir, "result": resultDir, "include": req.Artifact.Include, "entry": req.Artifact.Entry, "max_bytes": int64(req.Limits.DiskMiB) << 20, "max_files": maxArtifactFiles, "max_depth": maxTreeDepth},
		mounts: []any{volumeMount(name+"-src", buildSourceDir, true), volumeMount(name+"-out", resultDir, false)},
	}, &summary, check)
	if err == nil && (!sourceDigestForm.MatchString(summary.Digest) || summary.Files < 1) {
		err = errors.New("the collector did not say what it kept")
	}
	last := len(req.Steps) - 1
	if err != nil {
		var typed *Error
		if why := watch.reason(); why != "" && !errors.As(err, &typed) {
			err = &Error{Code: CodeBuildLimitExceeded, Message: why, Details: watch.details(req.Limits.DiskMiB)}
		}
		outcome := r.unfinished(ctx, job, err)
		if outcome.failure != nil {
			r.noteStep(job, last, "%s", outcome.failure.Message)
			if outcome.failure.Code == CodeBuildLimitExceeded {
				outcome.failure.Details["disk_mib"] = req.Limits.DiskMiB
			}
		}
		return outcome
	}
	info := ArtifactInfo{Digest: summary.Digest, Bytes: summary.Bytes, Files: summary.Files, Entry: summary.Entry}
	kept, err := r.keepArtifact(ctx, req, info, name+"-out")
	if err != nil {
		return r.unfinished(ctx, job, err)
	}
	note := fmt.Sprintf("kept %d files, %.1f MiB", summary.Files, float64(summary.Bytes)/(1<<20))
	if summary.Left > 0 {
		note += fmt.Sprintf("; left out %d that are links or no files: %s", summary.Left, strings.Join(summary.LeftNames, ", "))
		if summary.Left > len(summary.LeftNames) {
			note += " …"
		}
	}
	r.noteStep(job, last, "%s", note)
	return buildOutcome{state: BuildSucceeded, artifact: &info, keep: kept}
}

// noteStep adds a line to the output of a step that is over. A build without
// steps has no output to add it to.
func (r *DockerRunner) noteStep(job *buildJob, index int, format string, args ...any) {
	if index < 0 {
		return
	}
	b := &r.builds
	b.mu.Lock()
	defer b.mu.Unlock()
	step := &job.Build.Steps[index]
	output, err := loadBuildLog(r.buildLogPath(job.Request.BuildID, index), step.LogBytes)
	if err != nil {
		return
	}
	output.note(format, args...)
	if total, err := r.storeBuildLog(job.Request.BuildID, index, output); err == nil {
		step.LogBytes = total
	}
}

// collectReports keeps the files that a test's report patterns match. That
// there are none, or that they cannot be had, does not change how it went.
func (r *DockerRunner) collectReports(ctx context.Context, job *buildJob) {
	req, name := job.Request, r.buildName(job.Request.BuildID)
	var steps []map[string]any
	b := &r.builds
	b.mu.Lock()
	for i, step := range req.Steps {
		if step.Report != "" && !job.Build.Steps[i].FinishedAt.IsZero() {
			steps = append(steps, map[string]any{"step": i, "workdir": step.Workdir, "report": step.Report})
		}
	}
	b.mu.Unlock()
	if len(steps) == 0 {
		return
	}
	h := helper{
		name: name + "-help", labels: r.buildLabels(req, roleBuildHelper), program: pythonReports, user: "1000:1000", memoryMiB: 256, timeout: collectTimeout,
		config: map[string]any{"source": buildSourceDir, "result": resultDir, "steps": steps, "max_bytes": maxReportBytes, "max_files": maxReportFiles, "max_name": maxReportName, "max_depth": maxTreeDepth},
		mounts: []any{volumeMount(name+"-src", buildSourceDir, true), volumeMount(name+"-out", resultDir, false)},
	}
	var summary struct{ Files, Left int }
	reports := []ReportFile{}
	err := r.helper(ctx, h, &summary, func(ctx context.Context) error {
		res, err := r.long(ctx, "GET", "/containers/"+h.name+"/archive?path="+resultDir, nil, "")
		if err != nil {
			return err
		}
		defer res.Body.Close()
		reports, err = readReports(res.Body)
		return err
	})
	if err == nil {
		err = r.saveReports(req.BuildID, reports)
	}
	if err != nil {
		log.Printf("web build %s: its reports could not be kept: %v", req.BuildID, err)
		r.noteStep(job, steps[len(steps)-1]["step"].(int), "the report files could not be kept")
		return
	}
	if summary.Left > 0 {
		r.noteStep(job, steps[len(steps)-1]["step"].(int), "%d report files were left out; together they may have %d MiB", summary.Left, maxReportBytes>>20)
	}
}

// readReports reads them from Docker's archive of the directory they were
// copied to, one directory for each step.
func readReports(archive io.Reader) ([]ReportFile, error) {
	// Headers, and padding, are small next to what the files may have.
	reader := tar.NewReader(io.LimitReader(archive, 2*maxReportBytes+maxReportFiles*8<<10))
	reports := []ReportFile{}
	total := int64(0)
	for {
		h, err := reader.Next()
		if err == io.EOF {
			return reports, nil
		}
		if err != nil {
			return nil, err
		}
		step, name, ok := reportName(h.Name)
		if h.Typeflag != tar.TypeReg || !ok || len(name) > maxReportName || !utf8.ValidString(name) {
			continue
		}
		if total += h.Size; total > maxReportBytes || len(reports) >= maxReportFiles {
			return nil, errors.New("more reports than were to be copied")
		}
		data, err := io.ReadAll(reader)
		if err != nil {
			return nil, err
		}
		reports = append(reports, ReportFile{Step: step, Name: name, Data: data})
	}
}
