package webservice

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// left is a runner that stopped without a word: its builds as it left them, and
// the containers it made still there. The next one gets its options.
func left(t *testing.T, r *DockerRunner) DockerRunnerOptions {
	t.Helper()
	options := r.opts
	options.StateDir = filepath.Join(filepath.Dir(r.opts.StateDir), fmt.Sprintf("state-%d", time.Now().UnixNano()))
	if err := os.CopyFS(options.StateDir, os.DirFS(r.opts.StateDir)); err != nil {
		t.Fatal(err)
	}
	r.builds.mu.Lock()
	defer r.builds.mu.Unlock()
	r.builds.closed = true
	// Whatever it still does, it does to files of its own.
	r.opts.StateDir = t.TempDir()
	return options
}

func TestBuildsOfAnEarlierRunner(t *testing.T) {
	r, f := newFakeBuilds(t, func(o *DockerRunnerOptions) { o.BuildConcurrency = 1 })
	f.step = func(c *fakeBuildContainer) int { c.print("began\n"); <-c.killed; return 137 }
	finished := buildRequestOf(func(q *BuildRequest) { q.ServiceID = "finished" })
	f.mu.Lock()
	long := f.step
	f.step = func(c *fakeBuildContainer) int { c.print("output\n"); return 0 }
	f.mu.Unlock()
	done := buildNow(t, r, finished)
	doneLog := buildLogText(t, r, finished, 0)
	f.mu.Lock()
	f.step = long
	f.mu.Unlock()
	running, queued, waiting := buildRequestOf(func(q *BuildRequest) {
		q.Steps = append([]BuildStep{{Toolchain: "go", Argv: []string{"go", "version"}}}, q.Steps...)
	}), buildRequestOf(func(q *BuildRequest) { q.ServiceID = "another" }), buildRequestOf(func(q *BuildRequest) { q.ServiceID = "third" })
	createBuild(t, r, running)
	sendSource(t, r, running)
	soon(t, "running", func() bool { return buildLogText(t, r, running, 0) == "began\n" })
	createBuild(t, r, queued)
	sendSource(t, r, queued)
	createBuild(t, r, waiting)
	// Nobody else's.
	f.mu.Lock()
	for name, labels := range map[string]map[string]string{
		"foreign-out": {managedLabel: "true", "pogo.web.installation": "another", buildLabel: "x", roleLabel: roleBuildSource},
		"stray-src":   r.buildLabels(buildRequestOf(nil), roleBuildSource),
		"stray-out":   r.buildLabels(buildRequestOf(nil), roleBuildResult),
		"odd-data":    {managedLabel: "true", "pogo.web.installation": "qa-install", buildLabel: "x", roleLabel: "something else"},
	} {
		f.volumes[name] = labels
	}
	f.here["odd"] = true
	f.made["odd"] = &fakeBuildContainer{f: f, name: "odd", labels: map[string]string{managedLabel: "true", "pogo.web.installation": "qa-install", buildLabel: "x", roleLabel: "something else"}, body: map[string]any{}, killed: make(chan struct{}), changed: make(chan struct{})}
	f.mu.Unlock()

	next := f.runner(left(t, r))
	if build, err := next.BuildStatus(context.Background(), finished.BuildID); err != nil || mustJSON(t, build) != mustJSON(t, done) || buildLogText(t, next, finished, 0) != doneLog {
		t.Fatalf("%s %v", mustJSON(t, build), err)
	}
	build, err := next.BuildStatus(context.Background(), running.BuildID)
	if err != nil || build.State != BuildFailed || build.Error.Code != "BUILD_FAILED" || !build.Error.Retryable || build.Error.Details["reason"] != "runner-restarted" || build.Steps[0].State != BuildFailed || build.Steps[0].FinishedAt.IsZero() || build.Steps[1].State != BuildQueued {
		t.Fatalf("%s %v", mustJSON(t, build), err)
	}
	if build, err := next.CancelBuild(context.Background(), running.BuildID); err != nil || build.State != BuildFailed {
		t.Fatalf("%s %v", mustJSON(t, build), err)
	}
	if build, _ := next.BuildStatus(context.Background(), queued.BuildID); build.State != BuildQueued {
		t.Fatalf("%s", mustJSON(t, build))
	}
	if build, _ := next.BuildStatus(context.Background(), waiting.BuildID); build.State != BuildWaitingSource {
		t.Fatalf("%s", mustJSON(t, build))
	}
	f.mu.Lock()
	f.step = func(c *fakeBuildContainer) int { c.print("its turn\n"); return 0 }
	f.mu.Unlock()
	if err := next.ReconcileBuilds(context.Background()); err != nil {
		t.Fatal(err)
	}
	// What was running is gone, but not what it had written.
	name := next.buildName(running.BuildID)
	containers, volumes := f.present()
	for _, left := range slices.Concat(containers, volumes) {
		if strings.HasPrefix(left, name) || left == "stray-src" || left == "stray-out" {
			t.Errorf("left %s", left)
		}
	}
	if !slices.Contains(containers, "odd") {
		t.Error("removed a container that is no build's")
	}
	for _, kept := range []string{"foreign-out", "odd-data", next.buildName(finished.BuildID) + "-out", next.cacheVolume(running)} {
		if !slices.Contains(volumes, kept) {
			t.Errorf("%s is gone", kept)
		}
	}
	if log := buildLogText(t, next, running, 0); log != "began\npogo: the runner was restarted; the build ends here\n" {
		t.Errorf("%q", log)
	}
	if build := buildIs(t, next, queued); build.State != BuildSucceeded || !strings.HasPrefix(buildLogText(t, next, queued, 0), "its turn\n") {
		t.Fatalf("%s", mustJSON(t, build))
	}
	sendSource(t, next, waiting)
	if build := buildIs(t, next, waiting); build.State != BuildSucceeded {
		t.Fatalf("%s", mustJSON(t, build))
	}
	// The same result as before the restart.
	if build := createBuild(t, next, buildRequestOf(func(q *BuildRequest) { q.ServiceID = "finished" })); !build.Reused {
		t.Fatalf("%s", mustJSON(t, build))
	}
}

// What an earlier runner left running still writes to the service's cache.
func TestBuildsBeginOnceAnEarlierRunnersAreGone(t *testing.T) {
	r, f := newFakeBuilds(t, nil)
	f.step = func(c *fakeBuildContainer) int { c.print("began\n"); <-c.killed; return 137 }
	running, next := buildRequestOf(nil), buildRequestOf(nil)
	createBuild(t, r, running)
	sendSource(t, r, running)
	soon(t, "running", func() bool { return buildLogText(t, r, running, 0) == "began\n" })
	later := f.runner(left(t, r))
	f.mu.Lock()
	f.step = func(c *fakeBuildContainer) int { return 0 }
	f.mu.Unlock()
	createBuild(t, later, next)
	sendSource(t, later, next)
	time.Sleep(50 * time.Millisecond)
	if build, err := later.BuildStatus(context.Background(), next.BuildID); err != nil || build.State != BuildQueued {
		t.Errorf("%s %v", mustJSON(t, build), err)
	}
	if err := later.ReconcileBuilds(context.Background()); err != nil {
		t.Fatal(err)
	}
	if build := buildIs(t, later, next); build.State != BuildSucceeded {
		t.Fatalf("%s", mustJSON(t, build))
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	gone, began := slices.Index(f.order, "remove "+r.buildName(running.BuildID)+"-s0"), slices.Index(f.order, "create "+r.buildName(next.BuildID)+"-s0")
	if gone < 0 || began < gone {
		t.Errorf("removed at %d, begun at %d: %v", gone, began, f.order)
	}
}

// An upload that the runner did not live to see through is begun again.
func TestAnInterruptedUploadIsBegunAgain(t *testing.T) {
	r, f := newFakeBuilds(t, nil)
	f.putDelay = make(chan struct{})
	req := buildRequestOf(nil)
	createBuild(t, r, req)
	done := make(chan error, 1)
	go func() {
		_, err := r.PutBuildSource(context.Background(), req.BuildID, bytes.NewReader(entriesTar(t, builtSource...)))
		done <- err
	}()
	soon(t, "being received", func() bool { c := f.container(r.buildName(req.BuildID) + "-load"); return c != nil })
	next := f.runner(left(t, r))
	f.mu.Lock()
	delay := f.putDelay
	f.putDelay = nil
	f.mu.Unlock()
	if err := next.ReconcileBuilds(context.Background()); err != nil {
		t.Fatal(err)
	}
	if containers, _ := f.present(); len(containers) == 0 {
		t.Fatal("fixture: the loader is gone")
	}
	sendSource(t, next, req)
	if build := buildIs(t, next, req); build.State != BuildSucceeded {
		t.Fatalf("%s", mustJSON(t, build))
	}
	close(delay)
	<-done
}

func TestClosingTheRunnerEndsItsBuilds(t *testing.T) {
	r, f := newFakeBuilds(t, nil)
	f.step = func(c *fakeBuildContainer) int { c.print("working\n"); <-c.killed; return 137 }
	running, queued := buildRequestOf(nil), buildRequestOf(nil)
	for _, req := range []BuildRequest{running, queued} {
		createBuild(t, r, req)
		sendSource(t, r, req)
	}
	soon(t, "working", func() bool { return buildLogText(t, r, running, 0) == "working\n" })
	began := time.Now()
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	if took := time.Since(began); took > 30*time.Second {
		t.Errorf("took %s", took)
	}
	if containers, _ := f.present(); len(containers) != 0 {
		t.Errorf("left %v", containers)
	}
	build, _ := r.BuildStatus(context.Background(), running.BuildID)
	if build.State != BuildFailed || build.Error.Details["reason"] != "runner-restarted" || !build.Error.Retryable || buildLogText(t, r, running, 0) != "working\npogo: stopped\n" {
		t.Errorf("%s", mustJSON(t, build))
	}
	if build, _ := r.BuildStatus(context.Background(), queued.BuildID); build.State != BuildQueued {
		t.Errorf("%s", mustJSON(t, build))
	}
	_, err := r.CreateBuild(context.Background(), buildRequestOf(nil))
	requireCode(t, err, "RUNNER_UNAVAILABLE")
	// The next one goes on with what had not begun.
	f.mu.Lock()
	f.step = func(c *fakeBuildContainer) int { return 0 }
	f.mu.Unlock()
	next := f.runner(r.opts)
	if err := next.ReconcileBuilds(context.Background()); err != nil {
		t.Fatal(err)
	}
	if build := buildIs(t, next, queued); build.State != BuildSucceeded {
		t.Errorf("%s", mustJSON(t, build))
	}
}

// A result whose build did not come to say that it has one belongs to nobody.
// Unless another build found the same content there, and said so.
func TestResultsOfInterruptedBuildsAreNotKept(t *testing.T) {
	r, f := newFakeBuilds(t, nil)
	req, other := buildRequestOf(nil), buildRequestOf(func(q *BuildRequest) { q.ServiceID = "another" })
	digests := map[string]string{req.BuildID: digestID("alone"), other.BuildID: digestID("shared")}
	for _, q := range []BuildRequest{req, other} {
		job := newBuildJob(q, nil)
		job.Build.State = BuildRunning
		if err := r.saveBuild(job); err != nil {
			t.Fatal(err)
		}
		if kept, err := r.keepArtifact(context.Background(), q, ArtifactInfo{Digest: digests[q.BuildID], Files: 1}, r.buildName(q.BuildID)+"-out"); err != nil || !kept {
			t.Fatal(kept, err)
		}
		f.mu.Lock()
		f.volumes[r.buildName(q.BuildID)+"-out"] = r.buildLabels(q, roleBuildResult)
		f.mu.Unlock()
	}
	sharing := newBuildJob(buildRequestOf(nil), nil)
	sharing.Build.State, sharing.Build.Artifact = BuildSucceeded, &ArtifactInfo{Digest: digestID("shared"), Files: 1}
	if err := r.saveBuild(sharing); err != nil {
		t.Fatal(err)
	}
	next := f.runner(r.opts)
	if err := next.ReconcileBuilds(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, volumes := f.present(); !slices.Equal(volumes, []string{r.buildName(other.BuildID) + "-out"}) {
		t.Errorf("%v", volumes)
	}
	_, err := next.findArtifact(context.Background(), "owner-one", digestID("alone"))
	requireCode(t, err, "ARTIFACT_INVALID")
	if _, err := next.findArtifact(context.Background(), "owner-one", digestID("shared")); err != nil {
		t.Error(err)
	}
}

// Somebody tidied up Docker's volumes while the build waited.
func TestABuildWhoseSourceIsGone(t *testing.T) {
	r, f := newFakeBuilds(t, func(o *DockerRunnerOptions) { o.BuildConcurrency = 1 })
	hold := make(chan struct{})
	f.step = func(c *fakeBuildContainer) int { <-hold; return 0 }
	first, second := buildRequestOf(nil), buildRequestOf(func(q *BuildRequest) { q.ServiceID = "another" })
	for _, req := range []BuildRequest{first, second} {
		createBuild(t, r, req)
		sendSource(t, r, req)
	}
	f.mu.Lock()
	delete(f.volumes, r.buildName(second.BuildID)+"-src")
	f.mu.Unlock()
	close(hold)
	if build := buildIs(t, r, second); build.State != BuildFailed || build.Error.Code != "BUILD_FAILED" || build.Error.Details["reason"] != "source-missing" || !build.Error.Retryable {
		t.Fatalf("%s", mustJSON(t, build))
	}
	if c := f.container(r.buildName(second.BuildID) + "-s0"); c != nil {
		t.Error("a step ran without its source")
	}
}

func TestDamagedBuildRecordsAreLeftAlone(t *testing.T) {
	var logged bytes.Buffer
	log.SetOutput(&logged)
	defer log.SetOutput(os.Stderr)
	r, f := newFakeBuilds(t, nil)
	good := buildRequestOf(nil)
	buildNow(t, r, good)
	dir := filepath.Join(r.opts.StateDir, "builds")
	for name, content := range map[string]string{"damaged": "{", "another-id": `{"request":{"build_id":"x"},"build":{}}`, "steps": `{"request":{"build_id":"steps","steps":[{}]},"build":{"steps":[]}}`} {
		if err := os.MkdirAll(filepath.Join(dir, name), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name, "build.json"), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Join(dir, "empty"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "stray"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	next := f.runner(r.opts)
	if len(next.builds.jobs) != 1 || strings.Count(logged.String(), ": its record ") != 4 {
		t.Fatalf("%d jobs\n%s", len(next.builds.jobs), logged.String())
	}
	if build, err := next.BuildStatus(context.Background(), good.BuildID); err != nil || build.State != BuildSucceeded {
		t.Fatalf("%s %v", mustJSON(t, build), err)
	}
	// A result whose place cannot be read may be anywhere.
	artifacts := filepath.Join(r.opts.StateDir, "artifacts")
	if err := os.WriteFile(filepath.Join(artifacts, "x.json"), []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	f.volumes["unknown-out"] = r.buildLabels(buildRequestOf(nil), roleBuildResult)
	f.mu.Unlock()
	if err := next.ReconcileBuilds(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, volumes := f.present(); !slices.Contains(volumes, "unknown-out") {
		t.Fatal("removed a volume that may be a result")
	}
	if err := os.Remove(filepath.Join(artifacts, "x.json")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(artifacts, ".new-123"), []byte("{"), 0600); err != nil { // a write that was cut short
		t.Fatal(err)
	}
	if err := next.sweepBuilds(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, volumes := f.present(); slices.Contains(volumes, "unknown-out") || !slices.Contains(volumes, next.buildName(good.BuildID)+"-out") {
		t.Fatalf("%v", volumes)
	}
}

func TestDamagedResultRecordsAreNotUsed(t *testing.T) {
	r, f := newFakeBuilds(t, nil)
	f.refuse = func(method, endpoint string) int {
		if strings.Contains(endpoint, "..") || strings.Contains(endpoint, "/etc") {
			t.Errorf("asked Docker for %s", endpoint)
		}
		return 0
	}
	req := buildRequestOf(nil)
	build := buildNow(t, r, req)
	file := r.artifactPath("owner-one", build.Artifact.Digest)
	whole, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{
		"not JSON":       "{",
		"another owner":  strings.Replace(string(whole), digestID("owner-one"), digestID("owner-two"), 1),
		"another digest": strings.Replace(string(whole), build.Artifact.Digest, strings.Repeat("0", 64), 1),
		"a path":         strings.Replace(string(whole), r.buildName(req.BuildID)+"-out", "../../etc", 1),
	} {
		if content == string(whole) {
			t.Fatalf("fixture: %s changes nothing", name)
		}
		if err := os.WriteFile(file, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
		_, err := r.findArtifact(context.Background(), "owner-one", build.Artifact.Digest)
		requireCode(t, err, "ARTIFACT_INVALID")
		if other := createBuild(t, r, buildRequestOf(nil)); other.Reused {
			t.Errorf("%s: reused", name)
		}
	}
	// It can still be deleted.
	if err := r.DeleteArtifact(context.Background(), "owner-one", build.Artifact.Digest); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(file); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
}

func TestBuildsWithoutASourceEnd(t *testing.T) {
	r, _ := newFakeBuilds(t, nil)
	old, fresh := buildRequestOf(nil), buildRequestOf(nil)
	createBuild(t, r, old)
	createBuild(t, r, fresh)
	r.builds.mu.Lock()
	r.builds.jobs[old.BuildID].Build.CreatedAt = time.Now().Add(-sourceExpires - time.Second)
	r.builds.mu.Unlock()
	if err := r.ReconcileBuilds(context.Background()); err != nil {
		t.Fatal(err)
	}
	build, _ := r.BuildStatus(context.Background(), old.BuildID)
	if build.State != BuildFailed || build.Error.Code != "BUILD_FAILED" || build.Error.Details["reason"] != "source-missing" || !build.Error.Retryable {
		t.Fatalf("%s", mustJSON(t, build))
	}
	_, err := r.PutBuildSource(context.Background(), old.BuildID, strings.NewReader(""))
	requireCode(t, err, "STALE_OPERATION")
	if build, _ := r.BuildStatus(context.Background(), fresh.BuildID); build.State != BuildWaitingSource {
		t.Fatalf("%s", mustJSON(t, build))
	}
	// One that is on its way may take its time.
	r.builds.mu.Lock()
	job := r.builds.jobs[fresh.BuildID]
	job.Build.CreatedAt, job.uploading = time.Now().Add(-sourceExpires-time.Second), true
	r.builds.mu.Unlock()
	if err := r.ReconcileBuilds(context.Background()); err != nil {
		t.Fatal(err)
	}
	if build, _ := r.BuildStatus(context.Background(), fresh.BuildID); build.State != BuildWaitingSource {
		t.Fatalf("%s", mustJSON(t, build))
	}
}

func TestOldBuildsAreForgotten(t *testing.T) {
	r, f := newFakeBuilds(t, nil)
	keep := buildRequestOf(nil)
	build := buildNow(t, r, keep)
	fake := func(id, service, state string, age time.Duration, size int64) {
		t.Helper()
		req := buildRequestOf(func(q *BuildRequest) { q.BuildID, q.ServiceID = id, service })
		job := newBuildJob(req, nil)
		job.Build.State = state
		if err := r.saveBuild(job); err != nil {
			t.Fatal(err)
		}
		job.Build.UpdatedAt = time.Now().Add(-age)
		if size > 0 {
			file, err := os.Create(r.buildLogPath(id, 0))
			if err != nil {
				t.Fatal(err)
			}
			if err := file.Truncate(size); err != nil {
				t.Fatal(err)
			}
			file.Close()
		}
		if buildOver(state) {
			close(job.over)
		}
		r.builds.mu.Lock()
		r.builds.jobs[id] = job
		r.builds.mu.Unlock()
	}
	for i := range keepBuildsPerService + 5 {
		fake(fmt.Sprintf("many-%d", i), "many", BuildFailed, time.Duration(i+1)*time.Minute, 0)
	}
	fake("ancient", "quiet", BuildSucceeded, keepBuildAge+time.Hour, 0)
	fake("waits", "quiet", BuildWaitingSource, keepBuildAge+time.Hour, 0)
	for i := range 5 {
		fake(fmt.Sprintf("large-%d", i), "large", BuildFailed, time.Duration(i+1)*time.Hour, 300<<20)
	}
	if err := r.ReconcileBuilds(context.Background()); err != nil {
		t.Fatal(err)
	}
	known := func(id string) bool {
		_, err := r.BuildStatus(context.Background(), id)
		_, stat := os.Stat(r.buildDir(id))
		if (err == nil) != (stat == nil) {
			t.Errorf("%s: %v, %v", id, err, stat)
		}
		return err == nil
	}
	for id, want := range map[string]bool{
		keep.BuildID: true, "many-0": true, fmt.Sprintf("many-%d", keepBuildsPerService-1): true, fmt.Sprintf("many-%d", keepBuildsPerService): false, fmt.Sprintf("many-%d", keepBuildsPerService+4): false,
		"ancient": false, "waits": true, "large-0": true, "large-2": true, "large-3": false, "large-4": false,
	} {
		if known(id) != want {
			t.Errorf("%s: known %t", id, !want)
		}
	}
	// With the last build of a service goes its cache.
	cache := func(service string) string {
		return r.cacheVolume(BuildRequest{Owner: "owner-one", Scope: "session-one", ServiceID: service})
	}
	f.mu.Lock()
	for _, service := range []string{"many", "long-gone"} {
		f.volumes[cache(service)] = r.cacheLabels(BuildRequest{Owner: "owner-one", Scope: "session-one", ServiceID: service})
	}
	f.volumes["foreign-cache"] = map[string]string{managedLabel: "true", "pogo.web.installation": "another", roleLabel: roleBuildCache}
	f.mu.Unlock()
	if err := r.sweepCaches(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, volumes := f.present(); !slices.Contains(volumes, cache("many")) || !slices.Contains(volumes, cache("service-one")) || slices.Contains(volumes, cache("long-gone")) || !slices.Contains(volumes, "foreign-cache") {
		t.Errorf("%v", volumes)
	}
	// The result of a build that is forgotten is not.
	r.builds.mu.Lock()
	r.builds.jobs[keep.BuildID].Build.UpdatedAt = time.Now().Add(-keepBuildAge - time.Hour)
	r.builds.swept = time.Time{}
	r.builds.mu.Unlock()
	if err := r.ReconcileBuilds(context.Background()); err != nil {
		t.Fatal(err)
	}
	if known(keep.BuildID) {
		t.Error("still known")
	}
	if _, err := r.findArtifact(context.Background(), "owner-one", build.Artifact.Digest); err != nil {
		t.Error(err)
	}
	if _, volumes := f.present(); !slices.Contains(volumes, r.buildName(keep.BuildID)+"-out") {
		t.Error("its volume is gone")
	}
}

func TestStoredResultsAreListed(t *testing.T) {
	r, f := newFakeBuilds(t, nil)
	ctx := context.Background()
	list := func(owner, cursor string, limit int) (names []string, next string) {
		t.Helper()
		page, next, err := r.ListArtifacts(ctx, owner, cursor, limit)
		if err != nil || page == nil {
			t.Fatal(page, err)
		}
		for _, a := range page {
			names = append(names, a.Owner+" "+a.Digest[:6])
		}
		return names, next
	}
	if names, next := list("", "", 0); len(names) != 0 || next != "" {
		t.Fatal(names, next)
	}
	began := time.Now().Add(-time.Second)
	digests := map[string]string{}
	for _, name := range []string{"one", "two", "three"} {
		digests[name] = digestID(name)
	}
	short := func(owner, name string) string { return owner + " " + digests[name][:6] }
	n := 0
	for _, made := range [][2]string{{"b@example.com", "one"}, {"a", "two"}, {"a", "three"}, {"账号", "one"}, {"a", "one"}, {"b", "one"}} {
		n++
		service := fmt.Sprintf("service-%d", n)
		f.mu.Lock()
		f.collect = func(map[string]any) (int, any) { return 0, collectedResult(made[1]) }
		f.mu.Unlock()
		if build := buildNow(t, r, buildRequestOf(func(q *BuildRequest) { q.Owner, q.ServiceID = made[0], service })); build.State != BuildSucceeded {
			t.Fatalf("%s", mustJSON(t, build))
		}
	}
	want := []string{}
	for _, owner := range []string{"a", "b", "b@example.com", "账号"} {
		mine := []string{}
		for _, name := range []string{"one", "two", "three"} {
			if owner == "a" || name == "one" {
				mine = append(mine, short(owner, name))
			}
		}
		slices.Sort(mine)
		want = append(want, mine...)
	}
	if names, next := list("", "", 0); !slices.Equal(names, want) || next != "" {
		t.Fatalf("%v %q, want %v", names, next, want)
	}
	for _, limit := range []int{1, 2, 4, 5, 6, 1000} {
		var all []string
		cursor, pages := "", 0
		for {
			names, next := list("", cursor, limit)
			all = append(all, names...)
			if pages++; len(names) > limit || len(names) < limit && next != "" {
				t.Errorf("limit %d: %d of them, next %q", limit, len(names), next)
			}
			if cursor = next; cursor == "" {
				break
			}
		}
		if !slices.Equal(all, want) || pages != (len(want)+limit-1)/limit {
			t.Errorf("limit %d: %v in %d pages", limit, all, pages)
		}
	}
	// One owner's, also page by page.
	names, next := list("a", "", 2)
	rest, end := list("a", next, 2)
	if got := append(names, rest...); !slices.Equal(got, want[:3]) || next == "" || end != "" {
		t.Errorf("%v %q %q", got, next, end)
	}
	if names, _ := list("nobody", "", 0); len(names) != 0 {
		t.Errorf("%v", names)
	}
	page, _, err := r.ListArtifacts(ctx, "账号", "", 0)
	if err != nil || len(page) != 1 || page[0].Digest != digests["one"] || page[0].Bytes != 1234567 || page[0].Files != 3 || page[0].CreatedAt.Before(began) || page[0].CreatedAt.After(time.Now()) || page[0].CreatedAt.Location() != time.UTC {
		t.Errorf("%+v %v", page, err)
	}
	// What was listed before goes on being so while others come and go.
	first, next := list("", "", 3)
	if err := r.DeleteArtifact(ctx, "a", page[0].Digest); err != nil {
		t.Fatal(err)
	}
	rest, _ = list("", next, 0)
	if got := append(first, rest...); !slices.Equal(got, want) {
		t.Errorf("%v", got)
	}
	want = slices.DeleteFunc(want, func(name string) bool { return name == short("a", "one") })
	if names, _ := list("", "", 0); !slices.Equal(names, want) {
		t.Errorf("after one was deleted: %v", names)
	}
	// One whose volume somebody removed is not stored any more.
	saved, err := r.loadArtifact("b", digests["one"])
	if err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	labels := f.volumes[saved.Volume]
	delete(f.volumes, saved.Volume)
	f.mu.Unlock()
	want = slices.DeleteFunc(want, func(name string) bool { return name == short("b", "one") })
	if names, _ := list("", "", 0); !slices.Equal(names, want) {
		t.Errorf("without its volume: %v", names)
	}
	// Nor is one whose volume is another's.
	f.mu.Lock()
	labels = maps.Clone(labels)
	labels["pogo.web.owner"] = digestID("somebody else")
	f.volumes[saved.Volume] = labels
	f.mu.Unlock()
	if names, _ := list("", "", 0); !slices.Equal(names, want) {
		t.Errorf("another's volume: %v", names)
	}
	// Records that are damaged, or are no records, hide none of the others, and
	// one that is there twice is one.
	copied, err := os.ReadFile(r.artifactPath("a", digests["three"]))
	if err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string]string{"x.json": "{", "y.json": string(copied), "z.txt": "", ".new-1": "{"} {
		if err := os.WriteFile(filepath.Join(r.opts.StateDir, "artifacts", name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	// As if it was deleted between being seen and being read.
	records := filepath.Join(r.opts.StateDir, "artifacts")
	if err := os.Symlink("nowhere", filepath.Join(records, "v.json")); err != nil {
		t.Fatal(err)
	}
	if names, _ := list("", "", 0); !slices.Equal(names, want) {
		t.Errorf("beside damaged ones: %v", names)
	}
	// One that cannot be read may be a good one, and what is missing from the list
	// is taken for gone: then there is none.
	unlisted := func(why string) {
		t.Helper()
		if page, _, err := r.ListArtifacts(ctx, "", "", 0); err == nil {
			t.Errorf("%s: %+v", why, page)
		}
	}
	for _, name := range []string{"w.json", "zz.json"} { // before and after the damaged one
		if err := os.Mkdir(filepath.Join(records, name), 0700); err != nil {
			t.Fatal(err)
		}
		unlisted("beside one that cannot be read")
		if err := os.Remove(filepath.Join(records, name)); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Rename(records, records+"-away"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(records, nil, 0600); err != nil {
		t.Fatal(err)
	}
	unlisted("no record can be read")
	if err := os.Remove(records); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(records+"-away", records); err != nil {
		t.Fatal(err)
	}
	if names, _ := list("", "", 0); !slices.Equal(names, want) {
		t.Errorf("all can be read again: %v", names)
	}
	// Nor is one that is still being collected, or whose build was cancelled then.
	collecting, blocked := make(chan struct{}), make(chan struct{})
	f.mu.Lock()
	f.collect = func(map[string]any) (int, any) { close(collecting); <-blocked; return 0, collectedResult("late") }
	f.mu.Unlock()
	req := buildRequestOf(func(q *BuildRequest) { q.Owner = "late" })
	createBuild(t, r, req)
	sendSource(t, r, req)
	<-collecting
	if names, _ := list("late", "", 0); len(names) != 0 {
		t.Errorf("%v", names)
	}
	close(blocked)
	buildIs(t, r, req)
	if names, _ := list("late", "", 0); len(names) != 1 {
		t.Errorf("%v", names)
	}
	// The next runner lists the same.
	if page, _, err := f.runner(left(t, r)).ListArtifacts(ctx, "late", "", 0); err != nil || len(page) != 1 {
		t.Errorf("%v %v", page, err)
	}
	for name, call := range map[string]struct {
		cursor string
		limit  int
	}{"a cursor of another kind": {"!!!", 0}, "a cursor that says nothing": {"YQ", 0}, "a cursor without a digest": {base64.RawURLEncoding.EncodeToString([]byte(strings.Repeat("z", 64) + "owner")), 0}, "a negative limit": {"", -1}, "too many": {"", 1001}} {
		_, _, err := r.ListArtifacts(ctx, "", call.cursor, call.limit)
		requireCode(t, err, "INVALID_ARGUMENT")
		_ = name
	}
	// Docker cannot say what is there: then neither can the runner.
	f.mu.Lock()
	f.refuse = func(method, endpoint string) int {
		if method == "GET" && strings.HasSuffix(endpoint, "/volumes") {
			return 500
		}
		return 0
	}
	f.mu.Unlock()
	if page, _, err := r.ListArtifacts(ctx, "", "", 0); err == nil {
		t.Errorf("%v", page)
	}
}

func TestDeletingAServiceDeletesWhatItsBuildsLeft(t *testing.T) {
	r, f := newFakeBuilds(t, nil)
	mine, other := buildRequestOf(nil), buildRequestOf(func(q *BuildRequest) { q.ServiceID = "service-two" })
	build := buildNow(t, r, mine)
	buildNow(t, r, other)
	f.mu.Lock()
	f.step = func(c *fakeBuildContainer) int { <-c.killed; return 137 }
	f.mu.Unlock()
	running := buildRequestOf(func(q *BuildRequest) { q.Artifact.Include = []string{"running"} })
	createBuild(t, r, running)
	sendSource(t, r, running)
	buildIs(t, r, running, BuildRunning)
	rec := runnerRecord()
	rec.Unit = "unit-one"
	if err := r.DeleteData(context.Background(), rec); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{mine.BuildID, running.BuildID} {
		_, err := r.BuildStatus(context.Background(), id)
		requireCode(t, err, "BUILD_NOT_FOUND")
		if _, err := os.Stat(r.buildDir(id)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s: %v", id, err)
		}
	}
	if _, err := r.BuildStatus(context.Background(), other.BuildID); err != nil {
		t.Error(err)
	}
	containers, volumes := f.present()
	if len(containers) != 0 || slices.Contains(volumes, r.cacheVolume(mine)) || !slices.Contains(volumes, r.cacheVolume(other)) {
		t.Errorf("left %v %v", containers, volumes)
	}
	// Results are the host's: another version, or a delivery, may name them.
	if _, err := r.findArtifact(context.Background(), "owner-one", build.Artifact.Digest); err != nil {
		t.Error(err)
	}
	if err := r.DeleteData(context.Background(), rec); err != nil { // again
		t.Fatal(err)
	}
}

// Something that Docker has not removed yet has the cache of its builds.
func TestServiceIsNotDeletedWhileItsCacheIsInUse(t *testing.T) {
	r, f := newFakeBuilds(t, nil)
	req := buildRequestOf(nil)
	buildNow(t, r, req)
	cache, rec := r.cacheVolume(req), runnerRecord()
	rec.Unit = "unit-one"
	inUse := func(yes bool) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.volumeInUse[cache] = yes
	}
	inUse(true)
	for range 2 {
		requireCode(t, r.DeleteData(context.Background(), rec), "STOP_UNCONFIRMED")
		if _, volumes := f.present(); !slices.Contains(volumes, cache) {
			t.Fatal("it is gone")
		}
	}
	inUse(false)
	if err := r.DeleteData(context.Background(), rec); err != nil {
		t.Fatal(err)
	}
	if _, volumes := f.present(); slices.Contains(volumes, cache) {
		t.Error("it is still there")
	}
}

func TestBuildRecordsHoldWhatTheContractSays(t *testing.T) {
	r, _ := newFakeBuilds(t, nil)
	req := buildRequestOf(nil)
	buildNow(t, r, req)
	data, err := os.ReadFile(filepath.Join(r.buildDir(req.BuildID), "build.json"))
	if err != nil {
		t.Fatal(err)
	}
	var saved map[string]any
	if err := json.Unmarshal(data, &saved); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"request", "build", "key", "receipt", "queued_at"} {
		if saved[key] == nil {
			t.Errorf("no %s in %s", key, data)
		}
	}
}
