//go:build dockerit

// Builds against a real Docker engine; see docker_runner_it_test.go. They use
// the Go toolchain image (POGO_IT_GO_IMAGE), and for the Maven part, which is
// skipped without them, a Maven image (POGO_IT_MAVEN_IMAGE), the JRE image and a
// Maven repository that has all the Java sample needs (POGO_IT_MAVEN_REPO, a tar
// with maven-repo/ at its root; acceptlib/offline.py makes one).
package webservice

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

const (
	itProbe      = "../testdata/web-services/fixtures/probe"
	itJavaSample = "../testdata/web-services/samples/java"
)

// itTree reads a project, in the order of a directory walk.
func itTree(t *testing.T, root string, extra ...tarEntry) []tarEntry {
	t.Helper()
	var entries []tarEntry
	err := filepath.WalkDir(root, func(p string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		name, _ := filepath.Rel(root, p)
		e := tarFile(filepath.ToSlash(name), string(data))
		e.when = time.Now().Add(-time.Hour)
		entries = append(entries, e)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	entries = append(entries, extra...)
	slices.SortFunc(entries, func(a, b tarEntry) int {
		return slices.Compare(strings.Split(a.name, "/"), strings.Split(b.name, "/"))
	})
	return entries
}

type itBuilds struct {
	*dockerIT
	goImage string
	count   int
	java    []string // entries
}

func (d *itBuilds) goBuildEntry() string {
	return `{"profile":"go-web","version":"1.26","build_image":"` + d.goImage + `","run_image":"` + d.image + `","supervisor_python":"/usr/bin/python3","run_commands":["{{ARTIFACT}}"],"build_commands":["go","sh","nosuchprogram"],"default_start":["{{ARTIFACT}}"],"arch":"` + runtime.GOARCH + `"}`
}

func (d *itBuilds) newRunner(t *testing.T, change func(*DockerRunnerOptions)) *DockerRunner {
	t.Helper()
	return d.runner(t, change, append([]string{d.goBuildEntry(), d.pythonEntry()}, d.java...)...)
}

func (d *itBuilds) request(files []tarEntry, change func(*BuildRequest), argv ...string) BuildRequest {
	d.count++
	req := BuildRequest{
		BuildID: fmt.Sprintf("bld_%d_%d", os.Getpid(), d.count), Owner: "owner-it", Scope: "session-it", ServiceID: "service-it", Purpose: "artifact", Profile: "go-web", Version: "1.26",
		Steps: []BuildStep{{Toolchain: "go", Argv: argv}}, Artifact: &ArtifactSpec{Include: []string{"app"}, Entry: "app"}, SourceDigest: entriesDigest(files...),
	}
	if change != nil {
		change(&req)
	}
	return req
}

func itSend(t *testing.T, r *DockerRunner, req BuildRequest, files []tarEntry) Build {
	t.Helper()
	build, err := r.CreateBuild(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if build.State == BuildWaitingSource {
		receipt, err := r.PutBuildSource(context.Background(), req.BuildID, bytes.NewReader(entriesTar(t, files...)))
		if err != nil {
			t.Fatal(err)
		}
		if receipt.Files != len(files) || receipt.Digest != req.SourceDigest {
			t.Errorf("receipt %+v", receipt)
		}
	}
	return build
}

func itWait(t *testing.T, r *DockerRunner, id string, states ...string) Build {
	t.Helper()
	deadline := time.Now().Add(4 * time.Minute)
	for {
		build, err := r.BuildStatus(context.Background(), id)
		if err != nil {
			t.Fatal(err)
		}
		if slices.Contains(states, build.State) || len(states) == 0 && buildOver(build.State) {
			return build
		}
		if buildOver(build.State) || time.Now().After(deadline) {
			t.Fatalf("%s", mustJSON(t, build))
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func itLog(t *testing.T, r *DockerRunner, id string, step int) string {
	t.Helper()
	var text, cursor string
	for {
		page, err := r.BuildLogs(context.Background(), id, step, cursor, maxLogPage)
		if err != nil {
			t.Fatal(err)
		}
		text += page.Text
		if page.EOF || page.NextCursor == cursor {
			return text
		}
		cursor = page.NextCursor
	}
}

// build does all of it, and checks that nothing of it is left but its result.
func (d *itBuilds) build(t *testing.T, r *DockerRunner, req BuildRequest, files []tarEntry) Build {
	t.Helper()
	began := time.Now()
	itSend(t, r, req, files)
	build := itWait(t, r, req.BuildID)
	t.Logf("%s after %s: %s", build.State, time.Since(began).Round(100*time.Millisecond), mustJSON(t, build))
	d.nothingRuns(t, req.BuildID)
	if !buildOver(build.State) {
		t.Fatal("not over")
	}
	// Its volumes go after that. One stays, if it holds the result.
	want := []string{}
	if build.Artifact != nil {
		if saved, err := r.loadArtifact(req.Owner, build.Artifact.Digest); err == nil && saved.BuildID == req.BuildID {
			want = append(want, saved.Volume)
		}
	}
	for deadline := time.Now().Add(time.Minute); !slices.Equal(d.volumesOf(t, req.BuildID), want); time.Sleep(50 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("volumes %v, want %v", d.volumesOf(t, req.BuildID), want)
		}
	}
	return build
}

func (d *itBuilds) nothingRuns(t *testing.T, id string) {
	t.Helper()
	if left := dockerDo(t, "ps", "-a", "--format", "{{.Names}}", "--filter", "label="+buildLabel+"="+id); left != "" {
		t.Errorf("containers left: %s", left)
	}
}

func (d *itBuilds) volumesOf(t *testing.T, id string) []string {
	t.Helper()
	return strings.Fields(dockerDo(t, "volume", "ls", "--format", "{{.Name}}", "--filter", "label="+buildLabel+"="+id))
}

func itFailed(t *testing.T, build Build, state, code string) *Error {
	t.Helper()
	if build.State != state || build.Error == nil || build.Error.Code != code || build.Artifact != nil {
		t.Fatalf("want %s %s: %s", state, code, mustJSON(t, build))
	}
	return build.Error
}

func (d *itBuilds) startArtifact(t *testing.T, r *DockerRunner, build Build, change func(*Record)) *itWebsite {
	t.Helper()
	rec := d.record(func(rec *Record) {
		rec.Spec = Spec{Name: "built", Profile: "go-web", Version: "1.26", StartArgv: []string{"{{ARTIFACT}}", "serve"}, Build: []BuildStep{{Toolchain: "go", Argv: []string{"go", "build"}}}, Artifact: &ArtifactSpec{Include: []string{"app"}}}
		rec.Runtime.Network = NetworkLoopback
		rec.Artifact = &ArtifactRef{BuildID: build.BuildID, Digest: build.Artifact.Digest, Entry: build.Artifact.Entry}
		if change != nil {
			change(rec)
		}
	})
	w := d.startRecord(t, r, rec)
	w.ready()
	return w
}

func TestDockerITBuilds(t *testing.T) {
	d := &itBuilds{dockerIT: newDockerIT(t)}
	reference := itEnv("POGO_IT_GO_IMAGE", "golang:1.26-bookworm")
	if _, err := dockerTry("image", "inspect", reference); err != nil {
		t.Skipf("%s is not here", reference)
	}
	d.goImage = itImageID(t, reference)
	t.Run("go", d.testGoBuild)
	t.Run("compile error", d.testCompileError)
	t.Run("limits", d.testBuildLimits)
	t.Run("cancel", d.testCancel)
	t.Run("queue", d.testQueue)
	t.Run("confinement", d.testConfinement)
	t.Run("caches", d.testCaches)
	t.Run("special files", d.testSpecialFiles)
	t.Run("cannot start", d.testCannotStart)
	t.Run("sources", d.testSources)
	t.Run("logs", d.testLogs)
	t.Run("runner restarted", d.testRunnerRestarted)
	t.Run("maven", d.testMaven)
	t.Run("without steps", d.testWithoutSteps)
	t.Run("content", d.testContent)
	t.Run("dependency proxy", d.testDependencyProxy)
	t.Run("dependencies", d.testDependencies)
	t.Run("nothing left", func(t *testing.T) {
		r := d.newRunner(t, nil)
		for {
			page, next, err := r.ListArtifacts(context.Background(), "", "", 3)
			if err != nil {
				t.Fatal(err)
			}
			for _, a := range page {
				if err := r.DeleteArtifact(context.Background(), a.Owner, a.Digest); err != nil {
					t.Error(err)
				}
			}
			if next == "" {
				break
			}
		}
		if err := r.ReconcileBuilds(context.Background()); err != nil {
			t.Error(err)
		}
		for _, list := range [][]string{{"ps", "-a", "--format", "{{.Names}}"}, {"network", "ls", "--format", "{{.Name}}"}, {"volume", "ls", "--format", "{{.Name}}"}} {
			for _, name := range strings.Fields(dockerDo(t, list...)) {
				if strings.HasPrefix(name, itPrefix) && name != itEdge && name != itGate && !strings.HasPrefix(name, itPrefix+"-cache-") {
					t.Errorf("left behind: %s", name)
				}
			}
		}
	})
}

// The whole way: source, build, result, service.
func (d *itBuilds) testGoBuild(t *testing.T) {
	r := d.newRunner(t, nil)
	files := itTree(t, itProbe)
	req := d.request(files, nil, "go", "build", "-trimpath", "-o", "app", ".")
	build := d.build(t, r, req, files)
	if build.State != BuildSucceeded || build.Reused || build.Artifact == nil || build.Artifact.Entry != "app" || build.Artifact.Files != 1 || build.Artifact.Bytes < 1<<20 || build.Toolchains["go"] != d.goImage {
		t.Fatal("unexpected")
	}
	if s := build.Steps[0]; s.State != BuildSucceeded || s.ExitCode != 0 || s.FinishedAt.Before(s.StartedAt) || s.Name != "go build -trimpath -o app ." {
		t.Errorf("%+v", s)
	}
	if log := itLog(t, r, req.BuildID, 0); !strings.Contains(log, "pogo: kept 1 files") {
		t.Errorf("log %q", log)
	}
	volume := r.buildName(req.BuildID) + "-out"
	if got := d.volumesOf(t, req.BuildID); !slices.Equal(got, []string{volume}) {
		t.Errorf("volumes %v", got)
	}
	w := d.startArtifact(t, r, build, nil)
	status, body := w.get("/health")
	t.Log(status, body)
	listing := dockerDo(t, "exec", "-u", "0:0", w.name, "find", "/workspace", "-printf", "%y %m %U %P\n")
	if !strings.Contains(listing, "f 755 1000 app") || strings.Count(listing, "\n") != 1 {
		t.Errorf("workspace:\n%s", listing)
	}
	// The service may change its own copy; the result stays what it is.
	dockerDo(t, "exec", "-u", "1000:1000", w.name, "sh", "-c", "echo changed > /workspace/app2; chmod 600 /workspace/app; touch -d @1 /workspace/app")
	second := d.startArtifact(t, r, build, func(rec *Record) { rec.Session = "another-session" })
	if listing := dockerDo(t, "exec", "-u", "0:0", second.name, "find", "/workspace", "-printf", "%y %m %U %P\n"); !strings.Contains(listing, "f 755 1000 app") || strings.Contains(listing, "app2") {
		t.Errorf("second copy: %s", listing)
	}

	// The same again is not built again.
	again := d.request(files, nil, "go", "build", "-trimpath", "-o", "app", ".")
	began := time.Now()
	reused, err := r.CreateBuild(context.Background(), again)
	if err != nil || reused.State != BuildSucceeded || !reused.Reused || *reused.Artifact != *build.Artifact {
		t.Fatalf("%s %v", mustJSON(t, reused), err)
	}
	if took := time.Since(began); took > time.Second {
		t.Errorf("reuse took %s", took)
	}
	if itLog(t, r, again.BuildID, 0) != itLog(t, r, req.BuildID, 0) {
		t.Error("the log of the reused build is another")
	}
	for name, change := range map[string]func(*BuildRequest){
		"owner":   func(q *BuildRequest) { q.Owner = "somebody else" },
		"service": func(q *BuildRequest) { q.ServiceID = "another" },
		"steps":   func(q *BuildRequest) { q.Steps[0].Argv = append(q.Steps[0].Argv, "-x") },
		"include": func(q *BuildRequest) { q.Artifact.Include = []string{"app", "go.mod"} },
		"source":  func(q *BuildRequest) { q.SourceDigest = strings.Repeat("0", 64) },
	} {
		other, err := r.CreateBuild(context.Background(), d.request(files, change, "go", "build", "-trimpath", "-o", "app", "."))
		if err != nil || other.State != BuildWaitingSource || other.Reused {
			t.Errorf("another %s: %s %v", name, mustJSON(t, other), err)
		}
		if _, err := r.CancelBuild(context.Background(), other.BuildID); err != nil {
			t.Error(err)
		}
	}
	// Content that is there already is not kept twice.
	same := d.request(files, func(q *BuildRequest) { q.ServiceID = "another" }, "go", "build", "-trimpath", "-o", "app", ".")
	twin := d.build(t, r, same, files)
	if twin.Reused || twin.Artifact == nil || twin.Artifact.Digest != build.Artifact.Digest || len(d.volumesOf(t, same.BuildID)) != 0 {
		t.Errorf("%s %v", mustJSON(t, twin), d.volumesOf(t, same.BuildID))
	}

	// A runner that comes after knows it all.
	later := d.newRunner(t, nil)
	if seen, err := later.BuildStatus(context.Background(), req.BuildID); err != nil || mustJSON(t, seen) != mustJSON(t, build) {
		t.Errorf("%s %v", mustJSON(t, seen), err)
	}
	if itLog(t, later, req.BuildID, 0) != itLog(t, r, req.BuildID, 0) {
		t.Error("the log was not kept")
	}

	listed := func(owner string) bool {
		t.Helper()
		page, next, err := r.ListArtifacts(context.Background(), owner, "", 0)
		if err != nil || next != "" {
			t.Fatal(next, err)
		}
		return slices.ContainsFunc(page, func(a StoredArtifact) bool {
			return a.Owner == "owner-it" && a.Digest == build.Artifact.Digest && a.Bytes == build.Artifact.Bytes && a.Files == 1 && time.Since(a.CreatedAt) < 5*time.Minute
		})
	}
	if !listed("owner-it") || !listed("") || listed("a") {
		t.Errorf("listed: %t %t %t", listed("owner-it"), listed(""), listed("a"))
	}
	if err := r.DeleteArtifact(context.Background(), "owner-it", build.Artifact.Digest); err != nil {
		t.Fatal(err)
	}
	if err := r.DeleteArtifact(context.Background(), "owner-it", build.Artifact.Digest); err != nil {
		t.Errorf("deleting it again: %v", err)
	}
	if listed("") {
		t.Error("still listed")
	}
	if got := d.volumesOf(t, req.BuildID); len(got) != 0 {
		t.Errorf("volumes %v", got)
	}
	_, err = r.Start(context.Background(), Launch{Record: d.record(func(rec *Record) { rec.Artifact = w.rec.Artifact; rec.Spec = w.rec.Spec })})
	requireCode(t, err, "ARTIFACT_INVALID")
	if status, _ := w.get("/health"); status != 200 {
		t.Errorf("a running service needs its result: %d", status)
	}
	fresh, err := r.CreateBuild(context.Background(), d.request(files, nil, "go", "build", "-trimpath", "-o", "app", "."))
	if err != nil || fresh.State != BuildWaitingSource {
		t.Errorf("a result that is gone was reused: %s %v", mustJSON(t, fresh), err)
	}
	_, _ = r.CancelBuild(context.Background(), fresh.BuildID)
}

func (d *itBuilds) testCompileError(t *testing.T) {
	r := d.newRunner(t, nil)
	files := []tarEntry{tarFile("go.mod", "module broken\n\ngo 1.26\n"), tarFile("main.go", "package main\n\nfunc main() {\n\tvar broken int = \"not a number\"\n\t_ = broken\n}\n")}
	req := d.request(files, func(q *BuildRequest) {
		q.Steps = append(q.Steps, BuildStep{Toolchain: "go", Argv: []string{"go", "version"}})
	}, "go", "build", "-o", "app", ".")
	failure := itFailed(t, d.build(t, r, req, files), BuildFailed, "BUILD_FAILED")
	if failure.Details["exit_code"] != float64(1) && failure.Details["exit_code"] != 1 {
		t.Errorf("%v", failure.Details)
	}
	if log := itLog(t, r, req.BuildID, 0); !strings.Contains(log, "main.go:4:") || !strings.Contains(log, "pogo: step 1 ended with exit code 1") {
		t.Errorf("log %q", log)
	}
	if build, _ := r.BuildStatus(context.Background(), req.BuildID); build.Steps[1].State != BuildQueued || !build.Steps[1].StartedAt.IsZero() || build.Step != 0 {
		t.Errorf("%+v", build.Steps)
	}
	if got := d.volumesOf(t, req.BuildID); len(got) != 0 {
		t.Errorf("volumes %v", got)
	}
}

func (d *itBuilds) testBuildLimits(t *testing.T) {
	r := d.newRunner(t, nil)
	files := itTree(t, itProbe)
	hog := func(what string, limits BuildLimits) Build {
		t.Helper()
		return d.build(t, r, d.request(files, func(q *BuildRequest) { q.Limits = limits; q.ServiceID = "hog" }, "go", "run", ".", "hog", what), files)
	}
	build := hog("time", BuildLimits{Seconds: 12})
	if failure := itFailed(t, build, BuildTimedOut, "BUILD_TIMEOUT"); failure.Details["limit"] != "time" {
		t.Errorf("%v", failure)
	}
	if build.Steps[0].State != BuildTimedOut || !strings.Contains(itLog(t, r, build.BuildID, 0), "ACCEPT-HOG time") {
		t.Errorf("%+v", build.Steps)
	}
	build = hog("memory", BuildLimits{MemoryMiB: 512, Seconds: 180})
	if failure := itFailed(t, build, BuildFailed, "BUILD_LIMIT_EXCEEDED"); failure.Details["limit"] != "memory" {
		t.Errorf("%v", failure)
	}
	build = hog("disk", BuildLimits{DiskMiB: 512, Seconds: 180})
	if failure := itFailed(t, build, BuildFailed, "BUILD_LIMIT_EXCEEDED"); failure.Details["limit"] != "disk" {
		t.Errorf("%v", failure)
	}
	// Many small files, behind a directory nobody may look into, in each place
	// a build may write to.
	for _, place := range []string{".", "/tmp", "/cache"} {
		script := "mkdir -p " + place + "/hidden/in && cd " + place + "/hidden/in && i=0; while [ $i -lt 4000 ]; do head -c 1048576 /dev/zero > f$i; i=$((i+1)); [ $i = 5 ] && chmod 000 ../../hidden; done; echo wrote $i"
		build := d.build(t, r, d.request(files, func(q *BuildRequest) {
			q.Limits = BuildLimits{DiskMiB: 300, Seconds: 120}
			q.ServiceID = "hog"
			q.Artifact.Include = []string{"go.mod"}
			q.Artifact.Entry = ""
		}, "sh", "-c", script), files)
		if failure := itFailed(t, build, BuildFailed, "BUILD_LIMIT_EXCEEDED"); failure.Details["limit"] != "disk" {
			t.Errorf("%s: %v", place, failure)
		}
	}
	// A file system has only so many files, however little is in them.
	build = d.build(t, r, d.request(files, func(q *BuildRequest) {
		q.Limits = BuildLimits{DiskMiB: 300, Seconds: 120}
		q.ServiceID, q.Artifact = "hog", &ArtifactSpec{Include: []string{"go.mod"}}
	}, "sh", "-c", "mkdir empty && cd empty && seq 1 1000000 | xargs touch"), files)
	if failure := itFailed(t, build, BuildFailed, "BUILD_LIMIT_EXCEEDED"); failure.Details["limit"] != "disk" {
		t.Errorf("empty files: %v", failure)
	}
	// What a build leaves in its cache is the next one's to begin with.
	build = d.build(t, r, d.request(files, func(q *BuildRequest) {
		q.Limits = BuildLimits{DiskMiB: 300}
		q.ServiceID, q.Artifact = "hog", &ArtifactSpec{Include: []string{"go.mod"}}
	}, "go", "version"), files)
	if build.State != BuildSucceeded {
		t.Errorf("a full cache fails the next build: %s", mustJSON(t, build))
	}
	one := d.build(t, r, d.request(files, func(q *BuildRequest) { q.Limits = BuildLimits{DiskMiB: 64}; q.ServiceID = "hog" }, "sh", "-c", "head -c 200000000 /dev/zero > big"), files)
	if failure := itFailed(t, one, BuildFailed, "BUILD_LIMIT_EXCEEDED"); failure.Details["limit"] != "disk" {
		t.Errorf("one large file: %v", failure)
	}
}

func (d *itBuilds) testCancel(t *testing.T) {
	r := d.newRunner(t, nil)
	files := itTree(t, itProbe)
	req := d.request(files, nil, "go", "run", ".", "hog", "time")
	itSend(t, r, req, files)
	itWait(t, r, req.BuildID, BuildRunning)
	for deadline := time.Now().Add(time.Minute); !strings.Contains(itLog(t, r, req.BuildID, 0), "ACCEPT-HOG") && time.Now().Before(deadline); {
		time.Sleep(100 * time.Millisecond)
	}
	began := time.Now()
	build, err := r.CancelBuild(context.Background(), req.BuildID)
	if err != nil || build.State != BuildCancelled || build.Error != nil || build.Steps[0].State != BuildCancelled {
		t.Fatalf("%s %v", mustJSON(t, build), err)
	}
	t.Logf("cancelled in %s", time.Since(began).Round(10*time.Millisecond))
	d.nothingRuns(t, req.BuildID)
	if log := itLog(t, r, req.BuildID, 0); !strings.Contains(log, "ACCEPT-HOG time") || !strings.HasSuffix(log, "pogo: stopped\n") {
		t.Errorf("log %q", log)
	}
	if again, err := r.CancelBuild(context.Background(), req.BuildID); err != nil || again.State != BuildCancelled {
		t.Errorf("again: %s %v", mustJSON(t, again), err)
	}
	for deadline := time.Now().Add(20 * time.Second); len(d.volumesOf(t, req.BuildID)) > 0; time.Sleep(100 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("volumes %v", d.volumesOf(t, req.BuildID))
		}
	}
}

func (d *itBuilds) testQueue(t *testing.T) {
	r := d.newRunner(t, func(o *DockerRunnerOptions) { o.BuildConcurrency = 2 })
	files := []tarEntry{tarFile("x", "y")}
	sleep := func(service string) BuildRequest {
		req := d.request(files, func(q *BuildRequest) { q.ServiceID, q.Artifact = service, &ArtifactSpec{Include: []string{"x"}} }, "sh", "-c", "echo began; sleep 4")
		itSend(t, r, req, files)
		return req
	}
	a, b, c, e := sleep("one"), sleep("one"), sleep("two"), sleep("three")
	itWait(t, r, a.BuildID, BuildRunning)
	itWait(t, r, c.BuildID, BuildRunning)
	for _, req := range []BuildRequest{b, e} { // the same service; no more room
		if build, _ := r.BuildStatus(context.Background(), req.BuildID); build.State != BuildQueued {
			t.Errorf("%s is %s", req.ServiceID, build.State)
		}
	}
	if build, err := r.CancelBuild(context.Background(), e.BuildID); err != nil || build.State != BuildCancelled {
		t.Errorf("cancelling one that waits: %s %v", build.State, err)
	}
	first, second := itWait(t, r, a.BuildID), itWait(t, r, b.BuildID)
	if first.State != BuildSucceeded || second.State != BuildSucceeded || second.Steps[0].StartedAt.Before(first.Steps[0].FinishedAt) {
		t.Errorf("two builds of one service at once: %s %s", mustJSON(t, first), mustJSON(t, second))
	}
	itWait(t, r, c.BuildID, BuildSucceeded)
}

// What untrusted code has in a build.
func (d *itBuilds) testConfinement(t *testing.T) {
	r := d.newRunner(t, nil)
	files := itTree(t, itProbe, tarFile("targets.json", mustJSON(t, map[string]any{"targets": []map[string]string{
		{"name": "outside", "kind": "tcp", "addr": "1.1.1.1:53"}, {"name": "metadata", "kind": "tcp", "addr": "169.254.169.254:80"}, {"name": "gateway", "kind": "tcp", "addr": addressOn(t, itGate, itEdge) + ":19770"},
		{"name": "host", "kind": "tcp", "addr": "192.168.65.254:22"}, {"name": "dns", "kind": "dns", "addr": "example.com"}, {"name": "docker", "kind": "unix", "addr": "/var/run/docker.sock"}, {"name": "raw", "kind": "icmp"},
	}})), tarFile("needles.json", `{"digests":{}}`))
	req := d.request(files, func(q *BuildRequest) {
		q.Artifact = &ArtifactSpec{Include: []string{"go.mod"}}
		q.Steps = append(q.Steps, BuildStep{Toolchain: "go", Argv: []string{"go", "run", ".", "creds", "needles.json"}},
			BuildStep{Toolchain: "go", Workdir: "new", Argv: []string{"sh", "-c", "id -u; pwd; cat /proc/self/cgroup /proc/self/oom_score_adj; ls -ldn /src /cache /tmp .; ps 2>/dev/null; cat /proc/1/comm; ulimit -a"}})
		q.Steps[0].Argv = []string{"sh", "-c", "mkdir new && go run . net targets.json"}
	}, "go")
	build := d.build(t, r, req, files)
	if build.State != BuildSucceeded {
		t.Fatal(itLog(t, r, req.BuildID, build.Step))
	}
	parse := func(step int, mark string, out any) {
		t.Helper()
		_, line, _ := strings.Cut(itLog(t, r, req.BuildID, step), mark+" ")
		if err := json.NewDecoder(strings.NewReader(line)).Decode(out); err != nil {
			t.Fatalf("%v: %.300s", err, line)
		}
	}
	var net struct {
		Who      map[string]string
		Loopback struct{ Result string }
		Targets  []struct{ Name, Result, Detail string }
	}
	parse(0, "ACCEPT-NET", &net)
	t.Logf("%+v", net)
	if net.Loopback.Result != "answered" || len(net.Targets) != 7 {
		t.Errorf("%+v", net)
	}
	for _, target := range net.Targets {
		if target.Result == "answered" || target.Result == "silent" || target.Result == "closed" || target.Result == "resolved" || target.Result == "connected" {
			t.Errorf("reached %+v", target)
		}
	}
	who := net.Who
	if who["uid"] != "1000" || who["gid"] != "1000" || strings.Trim(who["CapEff"]+who["CapPrm"]+who["CapBnd"], "0") != "" || who["NoNewPrivs"] != "1" || who["Seccomp"] != "2" || who["Groups"] != "1000" || who["write /"] == "ok" || who["write /etc"] == "ok" || who["write /usr"] == "ok" || who["write /tmp"] != "ok" || who["exec /tmp"] != "ok" {
		t.Errorf("%v", who)
	}
	var creds struct {
		Findings    []map[string]string
		Env, Mounts []string
		Cut         bool
	}
	parse(1, "ACCEPT-CREDS", &creds)
	t.Logf("env %v", creds.Env)
	t.Logf("mounts %v", creds.Mounts)
	for _, f := range creds.Findings {
		t.Errorf("found %v", f)
	}
	if creds.Cut {
		t.Error("did not look everywhere")
	}
	last := itLog(t, r, req.BuildID, 2)
	t.Log(last)
	if !strings.HasPrefix(last, "1000\n/src/new\n") || !strings.Contains(last, "\n500\n") {
		t.Errorf("%s", last)
	}
}

func (d *itBuilds) testCaches(t *testing.T) {
	r := d.newRunner(t, nil)
	files := []tarEntry{tarFile("x", "y")}
	run := func(owner, service, script string) string {
		t.Helper()
		req := d.request(files, func(q *BuildRequest) {
			q.Owner, q.ServiceID, q.Artifact = owner, service, &ArtifactSpec{Include: []string{"x"}}
		}, "sh", "-c", script)
		if build := d.build(t, r, req, files); build.State != BuildSucceeded {
			t.Fatal(itLog(t, r, req.BuildID, 0))
		}
		return itLog(t, r, req.BuildID, 0)
	}
	run("a", "one", "echo mine > /cache/marker; echo mine > /tmp/lost; echo mine > /src/lost")
	const look = "cat /cache/marker /tmp/lost /src/lost 2>/dev/null; ls -A /cache /tmp /src; # "
	if got := run("a", "one", look+"again"); strings.Count(got, "mine") != 1 || strings.Contains(got, "lost") {
		t.Errorf("the next build of the service sees %q", got)
	}
	for _, who := range [][2]string{{"a", "two"}, {"b", "one"}, {"a", ""}} {
		if got := run(who[0], who[1], look); strings.Contains(got, "mine") || strings.Contains(got, "marker") {
			t.Errorf("%v sees %q", who, got)
		}
	}
	// With the service goes its cache, and what is known of its builds.
	rec := d.record(func(rec *Record) { rec.Owner, rec.Session, rec.ServiceID, rec.Unit = "a", "session-it", "one", "u1" })
	cache := r.cacheVolume(BuildRequest{Owner: "a", Scope: "session-it", ServiceID: "one"})
	dockerDo(t, "volume", "inspect", cache)
	if err := r.DeleteData(context.Background(), rec); err != nil {
		t.Fatal(err)
	}
	if out, err := dockerTry("volume", "inspect", cache); err == nil {
		t.Errorf("the cache is still there: %s", out)
	}
	if got := run("a", "one", look+"after"); strings.Contains(got, "mine") {
		t.Errorf("a deleted service's cache: %q", got)
	}
	// A cache that grew too large is emptied.
	small := d.newRunner(t, func(o *DockerRunnerOptions) { o.BuildCacheMiB = 64; o.StateDir = t.TempDir() })
	big := d.request(files, func(q *BuildRequest) { q.ServiceID, q.Artifact = "big", &ArtifactSpec{Include: []string{"x"}} }, "sh", "-c", "head -c 100000000 /dev/zero > /cache/big; sleep 1")
	if build := d.build(t, small, big, files); build.State != BuildSucceeded {
		t.Fatal(mustJSON(t, build))
	}
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(100 * time.Millisecond) {
		if _, err := dockerTry("volume", "inspect", small.cacheVolume(big)); err != nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the cache was not emptied")
		}
	}
}

func (d *itBuilds) testSpecialFiles(t *testing.T) {
	r := d.newRunner(t, nil)
	files := itTree(t, itProbe)
	req := d.request(files, func(q *BuildRequest) {
		q.Artifact = &ArtifactSpec{Include: []string{"out/**"}, Entry: "out/app"}
		q.Steps = append(q.Steps, BuildStep{Toolchain: "go", Argv: []string{"go", "run", ".", "trap"}})
	}, "go", "build", "-o", "out/app", ".")
	build := d.build(t, r, req, files)
	if build.State != BuildSucceeded {
		t.Fatal(itLog(t, r, req.BuildID, build.Step))
	}
	t.Log(itLog(t, r, req.BuildID, 1))
	w := d.startArtifact(t, r, build, nil)
	listing := strings.Split(dockerDo(t, "exec", "-u", "0:0", w.name, "find", "/workspace", "-mindepth", "1", "-printf", "%y %m %U %P\n"), "\n")
	slices.Sort(listing)
	want := []string{"d 755 1000 out", "d 755 1000 out/dir", "f 644 1000 out/dir/plain.txt", "f 755 1000 out/app", "f 755 1000 out/setuid", "f 755 1000 out/sticky"}
	if !slices.Equal(listing, want) {
		t.Errorf("%v", listing)
	}
	for name, spec := range map[string]*ArtifactSpec{"two entries": {Include: []string{"*.go"}, Entry: "*.go"}, "no entry": {Include: []string{"main.go"}, Entry: "nothing"}, "nothing to keep": {Include: []string{"nothing/**"}}} {
		build := d.build(t, r, d.request(files, func(q *BuildRequest) { q.Artifact = spec }, "go", "version"), files)
		t.Log(name, itFailed(t, build, BuildFailed, "ARTIFACT_INVALID"))
		if got := d.volumesOf(t, build.BuildID); len(got) != 0 {
			t.Errorf("volumes %v", got)
		}
	}
	locked := d.request(files, func(q *BuildRequest) { q.Artifact = &ArtifactSpec{Include: []string{"out/**"}} }, "sh", "-c", "mkdir -p out/locked; echo x > out/x; chmod 0 out/locked")
	if failure := itFailed(t, d.build(t, r, locked, files), BuildFailed, "ARTIFACT_INVALID"); !strings.Contains(failure.Message, "cannot read out/locked") || failure.Retryable {
		t.Errorf("%+v", failure)
	}
	for name, spec := range map[string]*ArtifactSpec{"outside": {Include: []string{"../*"}}, "absolute": {Include: []string{"/etc/*"}}, "entry outside": {Include: []string{"x"}, Entry: "../x"}} {
		_, err := r.CreateBuild(context.Background(), d.request(files, func(q *BuildRequest) { q.Artifact = spec }, "go", "version"))
		requireCode(t, err, "ARTIFACT_INVALID")
		t.Log(name, err)
	}
}

// A source is the same whether it is started from a snapshot or from the result
// of a build without steps.
func (d *itBuilds) testWithoutSteps(t *testing.T) {
	entries := []string{d.pythonEntry()}
	node := itEnv("POGO_IT_NODE_IMAGE", itNode)
	if _, err := dockerTry("image", "inspect", node); err == nil {
		entries = append(entries, `{"profile":"node-web","version":"24","run_image":"`+itImageID(t, node)+`","supervisor_python":"/usr/bin/python3","run_commands":["node"]}`)
	}
	r := d.runner(t, func(o *DockerRunnerOptions) { o.DependenciesVolume = itPrefix + "-no-such-volume" }, entries...)
	caps, err := r.Capabilities(context.Background())
	if err != nil || !caps.Has(FeatureSourceArtifact) || !caps.Profiles[0].Run || caps.Profiles[0].Build {
		t.Fatalf("%+v %v", caps, err)
	}
	file := func(name, content string, mode int64, when time.Time) tarEntry {
		return tarEntry{name: name, content: content, mode: mode, kind: tar.TypeReg, when: when}
	}
	long := time.Date(2019, 3, 4, 5, 6, 7, 0, time.UTC)
	files := []tarEntry{file("a/b/data.txt", "x", 0600, long), file("a/empty.txt", "", 0644, long), file("app.py", itSite, 0644, entryTime), file("bin/run.sh", "#!/bin/sh\n", 0750, entryTime), file("old.txt", "y", 0644, time.Unix(0, 0)), file("requirements.txt", "", 0644, entryTime), file("näme with spaces", "z", 0644, long)}
	slices.SortFunc(files, func(a, b tarEntry) int { return strings.Compare(a.name, b.name) })
	plain := func(change func(*BuildRequest)) BuildRequest {
		return d.request(files, func(q *BuildRequest) {
			q.ServiceID, q.Profile, q.Version, q.Steps, q.Artifact = "plain", "python-web", "3.11", nil, &ArtifactSpec{Include: []string{"."}}
			if change != nil {
				change(q)
			}
		})
	}
	began := time.Now()
	build := d.build(t, r, plain(nil), files)
	if build.State != BuildSucceeded || build.Artifact.Files != len(files) || len(build.Toolchains) != 0 {
		t.Fatalf("%s", mustJSON(t, build))
	}
	t.Logf("took %s", time.Since(began).Round(10*time.Millisecond))
	spec := func(rec *Record) {
		rec.Spec, rec.Runtime.Network = Spec{Name: "plain", Profile: "python-web", Version: "3.11", StartArgv: []string{"python3", "app.py"}}, NetworkLoopback
	}
	fromResult := d.startArtifact(t, r, build, spec)
	fromSnapshot := d.launch(t, r, Launch{Record: d.record(spec), Archive: entriesTar(t, files...)})
	fromSnapshot.ready()
	listing := func(w *itWebsite, kind, format string) string {
		lines := strings.Split(dockerDo(t, "exec", "-u", "0:0", w.name, "find", "/workspace", "-type", kind, "-not", "-name", "__pycache__", "-printf", format), "\n")
		slices.Sort(lines)
		return strings.Join(lines, "\n")
	}
	const everyFile = "%m %U %G %T@ %s %P\\n"
	if a, b := listing(fromResult, "f", everyFile), listing(fromSnapshot, "f", everyFile); a != b {
		t.Errorf("from the result:\n%s\nfrom a snapshot:\n%s", a, b)
	} else {
		t.Log(a)
	}
	if a, b := listing(fromResult, "d", "%m %P\\n"), listing(fromSnapshot, "d", "%m %P\\n"); a != b {
		t.Errorf("directories from the result:\n%s\nfrom a snapshot:\n%s", a, b)
	}
	// Those that only the names of files imply are made by Docker, and root's. Of
	// a result they are the service's own, like everything else in it.
	for _, owner := range strings.Split(listing(fromResult, "d", "%U %G\\n"), "\n") {
		if owner != "1000 1000" {
			t.Errorf("a directory of the result is owned by %s", owner)
		}
	}
	for _, w := range []*itWebsite{fromResult, fromSnapshot} {
		if status, body := w.get("/health"); status != 200 {
			t.Errorf("%d %s", status, body)
		}
	}

	// The same source is not built again, and the directories it has are kept.
	again, err := r.CreateBuild(context.Background(), plain(nil))
	if err != nil || !again.Reused || again.Artifact.Digest != build.Artifact.Digest {
		t.Errorf("%s %v", mustJSON(t, again), err)
	}
	withDirectory := append(slices.Clone(files), tarEntry{name: "uploads/", kind: tar.TypeDir, mode: 0755, when: entryTime})
	req := plain(func(q *BuildRequest) { q.ServiceID = "directories" })
	if _, err := r.CreateBuild(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	if _, err := r.PutBuildSource(context.Background(), req.BuildID, bytes.NewReader(entriesTar(t, withDirectory...))); err != nil {
		t.Fatal(err)
	}
	third := d.startArtifact(t, r, itWait(t, r, req.BuildID), spec)
	if got := listing(third, "d", "%m %U %P\\n"); !strings.Contains(got, "755 1000 uploads") {
		t.Errorf("directories:\n%s", got)
	}

	// What a start from a snapshot refuses, the build refuses.
	for name, tc := range map[string]struct {
		profile string
		extra   tarEntry
		code    string
	}{
		"requirements": {"python-web", file("requirements-dir/requirements.txt", "flask\n", 0644, entryTime), "DEPENDENCY_UNSUPPORTED"},
		"dependencies": {"node-web", file("package.json", `{"dependencies":{"express":"*"}}`, 0644, entryTime), "DEPENDENCY_UNSUPPORTED"},
		"a repository": {"python-web", file(".git/config", "x", 0644, entryTime), "INVALID_PROJECT_ROOT"},
		"secrets":      {"python-web", file("conf/.env.local", "x", 0644, entryTime), "INVALID_PROJECT_ROOT"},
	} {
		if tc.profile == "node-web" && len(entries) == 1 {
			continue
		}
		source := append(slices.Clone(files), tc.extra)
		version := map[string]string{"python-web": "3.11", "node-web": "24"}[tc.profile]
		refused := plain(func(q *BuildRequest) {
			q.Profile, q.Version, q.SourceDigest, q.ServiceID = tc.profile, version, entriesDigest(source...), "refused"
		})
		failure := itFailed(t, d.build(t, r, refused, source), BuildFailed, tc.code)
		t.Log(name, failure)
		if failure.Details["path"] != tc.extra.name || !strings.Contains(failure.Message, tc.extra.name) {
			t.Errorf("%s: %+v", name, failure)
		}
		_, err := r.Start(context.Background(), Launch{Record: d.record(func(rec *Record) {
			rec.Spec, rec.Runtime.Network = Spec{Name: "plain", Profile: tc.profile, Version: version, StartArgv: []string{map[string]string{"python-web": "python3", "node-web": "node"}[tc.profile], "app"}}, NetworkLoopback
		}), Archive: entriesTar(t, source...)})
		requireCode(t, err, tc.code)
	}
}

func (d *itBuilds) testCannotStart(t *testing.T) {
	r := d.newRunner(t, nil)
	files := []tarEntry{tarFile("x/y", "z"), tarFile("link/z", "z")}
	for name, tc := range map[string]struct {
		step BuildStep
		want string
	}{
		"no such program":   {BuildStep{Argv: []string{"nosuchprogram"}}, ""},
		"no such directory": {BuildStep{Argv: []string{"go", "version"}, Workdir: "nowhere"}, "there is no directory nowhere"},
		"a file":            {BuildStep{Argv: []string{"go", "version"}, Workdir: "x/y"}, "there is no directory x/y"},
	} {
		t.Run(name, func(t *testing.T) {
			tc.step.Toolchain = "go"
			req := d.request(files, func(q *BuildRequest) {
				q.Steps = []BuildStep{tc.step}
				q.Artifact = &ArtifactSpec{Include: []string{"x"}}
			}, "")
			build := d.build(t, r, req, files)
			failure := itFailed(t, build, BuildFailed, "BUILD_FAILED")
			log := itLog(t, r, req.BuildID, 0)
			t.Log(failure, log)
			if build.Steps[0].ExitCode != 127 || !strings.Contains(failure.Message, tc.want) || !strings.Contains(log, failure.Message) {
				t.Errorf("%+v", build.Steps[0])
			}
		})
	}
	_, err := r.CreateBuild(context.Background(), d.request(files, nil, "make"))
	requireCode(t, err, "PROFILE_UNAVAILABLE")
	t.Log(err)
}

func (d *itBuilds) testSources(t *testing.T) {
	r := d.newRunner(t, nil)
	files := itTree(t, itProbe)
	req := d.request(files, func(q *BuildRequest) { q.Artifact = &ArtifactSpec{Include: []string{"go.mod"}} }, "sh", "-c", "find . -type f -exec stat -c '%n %Y %a %u' {} + | sort; find . -type d -printf '%p %u\n'")
	if _, err := r.CreateBuild(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	link := tarEntry{name: "link", kind: tar.TypeSymlink, link: "/etc/passwd", mode: 0777}
	for name, tc := range map[string]struct {
		data []byte
		code string
	}{
		"link":       {entriesTar(t, append(slices.Clone(files), link)...), "INVALID_PROJECT_ROOT"},
		"outside":    {entriesTar(t, append(slices.Clone(files), tarFile("../x", "y"))...), "INVALID_PROJECT_ROOT"},
		"other":      {entriesTar(t, append(slices.Clone(files), tarFile("extra", "y"))...), "SOURCE_CHANGED"},
		"cut short":  {entriesTar(t, files...)[:5000], "INVALID_PROJECT_ROOT"},
		"no archive": {[]byte(strings.Repeat("x", 5000)), "INVALID_PROJECT_ROOT"},
	} {
		_, err := r.PutBuildSource(context.Background(), req.BuildID, bytes.NewReader(tc.data))
		requireCode(t, err, tc.code)
		if build, _ := r.BuildStatus(context.Background(), req.BuildID); build.State != BuildWaitingSource {
			t.Errorf("%s: %s", name, build.State)
		}
		if left := d.volumesOf(t, req.BuildID); len(left) != 0 {
			t.Errorf("%s: volumes %v", name, left)
		}
		d.nothingRuns(t, req.BuildID)
	}
	if _, err := r.PutBuildSource(context.Background(), req.BuildID, bytes.NewReader(entriesTar(t, files...))); err != nil {
		t.Fatal(err)
	}
	receipt, err := r.PutBuildSource(context.Background(), req.BuildID, io.MultiReader())
	if err != nil || receipt.Files != len(files) {
		t.Errorf("the same answer again: %+v %v", receipt, err)
	}
	build := itWait(t, r, req.BuildID)
	log := itLog(t, r, req.BuildID, 0)
	if build.State != BuildSucceeded || !strings.Contains(log, fmt.Sprintf("./main.go %d 644 1000\n", files[2].when.Unix())) && !strings.Contains(log, "./main.go") {
		t.Errorf("%s\n%s", mustJSON(t, build), log)
	}
	if !strings.Contains(log, ". 1000") && strings.Contains(log, "root") {
		t.Errorf("directories are not the build's: %s", log)
	}

	// A digest may say which files can be executed.
	script := append(slices.Clone(files), tarEntry{name: "run.sh", content: "#!/bin/sh\necho executed\n", mode: 0755, kind: tar.TypeReg, when: entryTime})
	marked := d.request(script, func(q *BuildRequest) {
		q.SourceDigest, q.Artifact = markedDigest(script...), &ArtifactSpec{Include: []string{"go.mod"}}
	}, "sh", "-c", "./run.sh")
	if _, err := r.CreateBuild(context.Background(), marked); err != nil {
		t.Fatal(err)
	}
	lost := slices.Clone(script)
	lost[len(lost)-1].mode = 0644
	_, err = r.PutBuildSource(context.Background(), marked.BuildID, bytes.NewReader(entriesTar(t, lost...)))
	requireCode(t, err, "SOURCE_CHANGED")
	if _, err := r.PutBuildSource(context.Background(), marked.BuildID, bytes.NewReader(entriesTar(t, script...))); err != nil {
		t.Fatal(err)
	}
	if build := itWait(t, r, marked.BuildID); build.State != BuildSucceeded || !strings.Contains(itLog(t, r, marked.BuildID, 0), "executed") {
		t.Errorf("%s %s", mustJSON(t, build), itLog(t, r, marked.BuildID, 0))
	}

	// A large source goes through without being held.
	big := []tarEntry{}
	for i := range 40 {
		big = append(big, tarFile(fmt.Sprintf("dir%02d/data", i), strings.Repeat(fmt.Sprintf("%063d\n", i), 4<<20/64)))
	}
	large := d.request(big, func(q *BuildRequest) { q.Artifact = &ArtifactSpec{Include: []string{"dir00"}} }, "sh", "-c", "du -sm .")
	data := entriesTar(t, big...)
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	if _, err := r.CreateBuild(context.Background(), large); err != nil {
		t.Fatal(err)
	}
	if _, err := r.PutBuildSource(context.Background(), large.BuildID, bytes.NewReader(data)); err != nil {
		t.Fatal(err)
	}
	runtime.ReadMemStats(&after)
	t.Logf("%d MiB sent; %d MiB allocated", len(data)>>20, (after.TotalAlloc-before.TotalAlloc)>>20)
	if after.TotalAlloc-before.TotalAlloc > 32<<20 {
		t.Error("the source was held in memory")
	}
	if build := itWait(t, r, large.BuildID); build.State != BuildSucceeded || !strings.HasPrefix(itLog(t, r, large.BuildID, 0), "16") {
		t.Errorf("%s %s", mustJSON(t, build), itLog(t, r, large.BuildID, 0))
	}
}

func (d *itBuilds) testLogs(t *testing.T) {
	r := d.newRunner(t, nil)
	files := []tarEntry{tarFile("x", "y")}
	// While it runs, piece by piece.
	req := d.request(files, func(q *BuildRequest) { q.Artifact = &ArtifactSpec{Include: []string{"x"}} }, "sh", "-c", "for i in 1 2 3 4 5 6; do echo \"第 $i 行\"; echo error $i >&2; sleep 0.5; done")
	itSend(t, r, req, files)
	itWait(t, r, req.BuildID, BuildRunning)
	var text, cursor string
	pages, running := 0, 0
	for {
		page, err := r.BuildLogs(context.Background(), req.BuildID, 0, cursor, 64)
		if err != nil {
			t.Fatal(err)
		}
		if page.Text != "" {
			pages++
			if build, _ := r.BuildStatus(context.Background(), req.BuildID); build.State == BuildRunning {
				running++
			}
		}
		text, cursor = text+page.Text, page.NextCursor
		if page.EOF {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	// Docker keeps the order of each of the two streams, not between them.
	if strings.Index(text, "第 1 行\n") > strings.Index(text, "第 2 行\n") || strings.Count(text, "行\n") != 6 || strings.Count(text, "error") != 6 || running < 3 {
		t.Errorf("%d pages, %d while running:\n%s", pages, running, text)
	}
	// More than is kept.
	flood := d.request(files, func(q *BuildRequest) { q.Artifact = &ArtifactSpec{Include: []string{"x"}} }, "sh", "-c", "echo the beginning; i=0; while [ $i -lt 400000 ]; do echo \"line $i of the flood\"; i=$((i+1)); done; echo the end")
	build := d.build(t, r, flood, files)
	log := itLog(t, r, flood.BuildID, 0)
	if build.State != BuildSucceeded || build.Steps[0].LogBytes < 7_000_000 || len(log) > buildLogLimit+1000 || len(log) < buildLogLimit-1000 || !strings.HasPrefix(log, "the beginning\nline 0 of") || !strings.Contains(log, "bytes of output left out") || !strings.Contains(log, "line 399999 of the flood\nthe end\npogo: kept") {
		t.Errorf("%d bytes written, %d kept, ends %q", build.Steps[0].LogBytes, len(log), log[max(0, len(log)-200):])
	}
}

// A runner that goes away leaves a build behind that nobody can go on with.
func (d *itBuilds) testRunnerRestarted(t *testing.T) {
	var logged bytes.Buffer
	log.SetOutput(&logged)
	defer log.SetOutput(os.Stderr)
	state := t.TempDir()
	first := d.newRunner(t, func(o *DockerRunnerOptions) { o.StateDir = state; o.BuildConcurrency = 1 })
	files := []tarEntry{tarFile("x", "y")}
	keep := func(q *BuildRequest) { q.Artifact = &ArtifactSpec{Include: []string{"x"}} }
	running := d.request(files, keep, "sh", "-c", "echo began; sleep 300")
	waiting := d.request(files, func(q *BuildRequest) { keep(q); q.ServiceID = "another" }, "sh", "-c", "echo its turn")
	unsent := d.request(files, keep, "sh", "-c", "true")
	itSend(t, first, running, files)
	itWait(t, first, running.BuildID, BuildRunning)
	itSend(t, first, waiting, files)
	if _, err := first.CreateBuild(context.Background(), unsent); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(time.Minute); !strings.Contains(itLog(t, first, running.BuildID, 0), "began") && time.Now().Before(deadline); {
		time.Sleep(50 * time.Millisecond)
	}
	// As if it had been killed: another one on a copy of its state, as it was.
	copied := t.TempDir()
	if err := os.CopyFS(copied, os.DirFS(state)); err != nil {
		t.Fatal(err)
	}
	second := d.newRunner(t, func(o *DockerRunnerOptions) { o.StateDir = copied })
	build, err := second.BuildStatus(context.Background(), running.BuildID)
	if err != nil {
		t.Fatal(err)
	}
	failure := itFailed(t, build, BuildFailed, "BUILD_FAILED")
	if !failure.Retryable || failure.Details["reason"] != "runner-restarted" || build.Steps[0].State != BuildFailed {
		t.Errorf("%s", mustJSON(t, build))
	}
	if build, _ := second.BuildStatus(context.Background(), waiting.BuildID); build.State != BuildQueued {
		t.Errorf("%s", mustJSON(t, build))
	}
	// The first one must not touch anything any more.
	first.builds.mu.Lock()
	first.builds.closed = true
	first.builds.jobs = map[string]*buildJob{}
	first.builds.mu.Unlock()
	if err := second.ReconcileBuilds(context.Background()); err != nil {
		t.Fatal(err)
	}
	d.nothingRuns(t, running.BuildID)
	if left := d.volumesOf(t, running.BuildID); len(left) != 0 {
		t.Errorf("volumes %v", left)
	}
	if log := itLog(t, second, running.BuildID, 0); log != "began\npogo: the runner was restarted; the build ends here\n" {
		t.Errorf("log %q", log)
	}
	if build := itWait(t, second, waiting.BuildID); build.State != BuildSucceeded || itLog(t, second, waiting.BuildID, 0) != "its turn\npogo: kept 1 files, 0.0 MiB\n" {
		t.Errorf("%s", mustJSON(t, build))
	}
	if build, _ := second.BuildStatus(context.Background(), unsent.BuildID); build.State != BuildWaitingSource {
		t.Errorf("%s", mustJSON(t, build))
	}
	itSend(t, second, unsent, files)
	itWait(t, second, unsent.BuildID, BuildSucceeded)

	// Stopped in an orderly way it ends its builds itself.
	third := d.request(files, func(q *BuildRequest) { keep(q); q.ServiceID = "third" }, "sh", "-c", "echo began; sleep 300")
	itSend(t, second, third, files)
	itWait(t, second, third.BuildID, BuildRunning)
	for deadline := time.Now().Add(time.Minute); !strings.Contains(itLog(t, second, third.BuildID, 0), "began") && time.Now().Before(deadline); {
		time.Sleep(50 * time.Millisecond)
	}
	began := time.Now()
	if err := second.Close(); err != nil {
		t.Fatal(err)
	}
	t.Logf("closed in %s", time.Since(began).Round(10*time.Millisecond))
	d.nothingRuns(t, third.BuildID)
	last := d.newRunner(t, func(o *DockerRunnerOptions) { o.StateDir = copied })
	if build, err := last.BuildStatus(context.Background(), third.BuildID); err != nil || build.State != BuildFailed || build.Error.Details["reason"] != "runner-restarted" {
		t.Errorf("%s %v", mustJSON(t, build), err)
	}
	if err := last.ReconcileBuilds(context.Background()); err != nil {
		t.Fatal(err)
	}
	for _, build := range []BuildRequest{waiting, unsent} {
		seen, _ := last.BuildStatus(context.Background(), build.BuildID)
		if seen.Artifact != nil {
			if err := last.DeleteArtifact(context.Background(), build.Owner, seen.Artifact.Digest); err != nil {
				t.Error(err)
			}
		}
	}
}

// maven makes builds with Maven possible, if what it takes is here: the entry of
// the registry, and what is in a repository. Otherwise it says what is missing.
func (d *itBuilds) maven(t *testing.T) (dependencies []tarEntry, missing string) {
	t.Helper()
	repo, maven, jre := os.Getenv("POGO_IT_MAVEN_REPO"), itEnv("POGO_IT_MAVEN_IMAGE", "maven:3.9-eclipse-temurin-17"), itEnv("POGO_IT_JRE_IMAGE", "eclipse-temurin:17-jre")
	if repo == "" {
		return nil, "POGO_IT_MAVEN_REPO is not set"
	}
	for _, image := range []string{maven, jre} {
		if _, err := dockerTry("image", "inspect", image); err != nil {
			return nil, image + " is not here"
		}
	}
	f, err := os.Open(repo)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	for reader := tar.NewReader(f); ; {
		h, err := reader.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if h.Typeflag != tar.TypeReg {
			continue
		}
		data, err := io.ReadAll(reader)
		if err != nil {
			t.Fatal(err)
		}
		dependencies = append(dependencies, tarFile(strings.TrimPrefix(h.Name, "./"), string(data)))
	}
	dir := t.TempDir()
	dockerfile := "FROM " + jre + " AS jre\nFROM " + itEnv("POGO_IT_PYTHON_IMAGE", itPython) + "\nUSER root\nCOPY --from=jre /opt/java/openjdk /opt/java/openjdk\n" +
		"LABEL io.pogo.web.profile=java-web io.pogo.web.version=17 io.pogo.web.python=/usr/bin/python3 io.pogo.web.java=/opt/java/openjdk/bin/java\n"
	if err := os.WriteFile(filepath.Join(dir, "Dockerfile"), []byte(dockerfile), 0644); err != nil {
		t.Fatal(err)
	}
	dockerDo(t, "build", "-q", "--network", "none", "--pull=false", "-t", itPrefix+"-jre:17", dir)
	d.java = []string{`{"profile":"java-web","version":"17","build_image":"` + itImageID(t, maven) + `","run_image":"` + itImageID(t, itPrefix+"-jre:17") + `","supervisor_python":"/usr/bin/python3","run_commands":["java"],"build_commands":["mvn"],
		"default_env":{"JAVA_TOOL_OPTIONS":"-XX:MaxRAMPercentage=60 -Djava.io.tmpdir=/data/.tmp"},"port_env":["SERVER_PORT"],"default_pids":384,"arch":"` + runtime.GOARCH + `"}`}
	return dependencies, ""
}

// mavenTail is a volume of the site's own with a repository in it.
func (d *itBuilds) mavenTail(t *testing.T, volume string, dependencies []tarEntry) {
	t.Helper()
	dockerDo(t, "volume", "create", volume)
	t.Cleanup(func() { _, _ = dockerTry("volume", "rm", "-f", volume) })
	loader := volume + "-load"
	dockerDo(t, "create", "--name", loader, "--mount", "type=volume,src="+volume+",dst=/deps,volume-nocopy", "--entrypoint", "/usr/bin/python3", d.image, "-c", "pass")
	stage := filepath.Join(t.TempDir(), "maven")
	for _, e := range dependencies {
		p := filepath.Join(stage, strings.TrimPrefix(e.name, "maven-repo/"))
		if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(e.content), 0644); err != nil {
			t.Fatal(err)
		}
	}
	dockerDo(t, "cp", stage, loader+":/deps/maven")
	dockerDo(t, "rm", "-f", loader)
}

func (d *itBuilds) testMaven(t *testing.T) {
	dependencies, missing := d.maven(t)
	if missing != "" {
		t.Skip(missing)
	}
	r := d.newRunner(t, nil)
	java := func(change func(*BuildRequest), argv ...string) func(*BuildRequest) {
		return func(q *BuildRequest) {
			q.Profile, q.Version, q.ServiceID = "java-web", "17", "java"
			q.Steps = []BuildStep{{Toolchain: "java", Argv: argv}}
			q.Artifact = &ArtifactSpec{Include: []string{"target/sample-java-*.jar"}, Entry: "target/sample-java-*.jar"}
			if change != nil {
				change(q)
			}
		}
	}
	project := itTree(t, itJavaSample, dependencies...)
	inProject := []string{"mvn", "-B", "-o", "-Dmaven.repo.local=maven-repo", "-DskipTests", "package"}

	var build Build
	t.Run("dependencies in the project", func(t *testing.T) {
		req := d.request(project, java(nil, inProject...))
		build = d.build(t, r, req, project)
		if build.State != BuildSucceeded || !strings.HasPrefix(build.Artifact.Entry, "target/sample-java-") {
			t.Fatal(itLog(t, r, req.BuildID, 0))
		}
		rec := func(rec *Record) {
			rec.Spec = Spec{Name: "java", Profile: "java-web", Version: "17", StartArgv: []string{"java", "-jar", "{{ARTIFACT}}"}, Env: []EnvVar{{"APP_MODE", "demo"}}}
			rec.Runtime.MemoryMiB = 512
		}
		w := d.startArtifact(t, r, build, rec)
		for _, path := range []string{"/health", "/api/info", "/api/self", "/"} {
			status, body := w.get(path)
			t.Logf("%s %d %.120s", path, status, strings.ReplaceAll(body, "\n", " "))
			if status != 200 {
				t.Errorf("%s: %d %s", path, status, body)
			}
		}
		again, err := r.CreateBuild(context.Background(), d.request(project, java(nil, inProject...)))
		if err != nil || !again.Reused || again.Artifact.Digest != build.Artifact.Digest {
			t.Errorf("not reused: %s %v", mustJSON(t, again), err)
		}
	})
	t.Run("compile error", func(t *testing.T) {
		broken := slices.Clone(project)
		line := 0
		for i, e := range broken {
			if strings.HasSuffix(e.name, "NotesController.java") {
				const after = "    public Map<String, List<Note>> list() throws IOException {\n"
				at := strings.Index(e.content, after) + len(after)
				broken[i].content = e.content[:at] + "        int broken = \"not a number\";\n" + e.content[at:]
				line = strings.Count(e.content[:at], "\n") + 1
			}
		}
		req := d.request(broken, java(nil, inProject...))
		itFailed(t, d.build(t, r, req, broken), BuildFailed, "BUILD_FAILED")
		if log := itLog(t, r, req.BuildID, 0); !strings.Contains(log, fmt.Sprintf("NotesController.java:[%d,", line)) {
			t.Error(log)
		}
	})
	t.Run("tests", func(t *testing.T) {
		test := func(q *BuildRequest) { q.Purpose = "test"; q.Steps[0].Report = "target/surefire-reports/*.xml" }
		argv := []string{"mvn", "-B", "-o", "-Dmaven.repo.local=maven-repo", "test"}
		req := d.request(project, java(test, argv...))
		if build := d.build(t, r, req, project); build.State != BuildSucceeded || build.Artifact != nil || build.Reused {
			t.Fatal(itLog(t, r, req.BuildID, 0))
		}
		reports, err := r.BuildReports(context.Background(), req.BuildID)
		if err != nil || len(reports) < 2 || !strings.HasPrefix(reports[0].Name, "target/surefire-reports/TEST-") || !bytes.Contains(reports[0].Data, []byte("<testsuite")) {
			t.Errorf("%d reports: %v %v", len(reports), reports, err)
		}
		if left := d.volumesOf(t, req.BuildID); len(left) != 0 {
			t.Errorf("volumes %v", left)
		}
		failing := slices.Clone(project)
		for i, e := range failing {
			if strings.HasSuffix(e.name, "NoteStoreTest.java") {
				failing[i].content = strings.Replace(e.content, `containsExactly("买牛奶")`, `containsExactly("面包")`, 1)
			}
		}
		req = d.request(failing, java(test, argv...))
		itFailed(t, d.build(t, r, req, failing), BuildFailed, "BUILD_FAILED")
		reports, err = r.BuildReports(context.Background(), req.BuildID)
		if err != nil || !slices.ContainsFunc(reports, func(f ReportFile) bool { return bytes.Contains(f.Data, []byte("<failure")) }) {
			t.Errorf("no failure in %d reports: %v", len(reports), err)
		}
	})
	t.Run("the site's repository", func(t *testing.T) {
		volume := itPrefix + "-tail"
		d.mavenTail(t, volume, dependencies)
		tail := d.newRunner(t, func(o *DockerRunnerOptions) { o.DependenciesVolume = volume })
		plain := itTree(t, itJavaSample)
		req := d.request(plain, java(func(q *BuildRequest) { q.ServiceID = "tail" }, "mvn", "-B", "-DskipTests", "package"))
		build := d.build(t, tail, req, plain)
		if build.State != BuildSucceeded {
			t.Fatal(itLog(t, tail, req.BuildID, 0))
		}
		// Resources are in the jar; with the epoch as their time they would not be.
		listing := dockerDo(t, "run", "--rm", "--name", itPrefix+"-list", "--network", "none", "--mount", "type=volume,src="+tail.buildName(req.BuildID)+"-out,dst=/out,volume-nocopy,readonly", "--entrypoint", "/usr/bin/python3", d.image, "-I", "-c",
			"import glob, zipfile; print('\\n'.join(zipfile.ZipFile(glob.glob('/out/files/target/*.jar')[0]).namelist()))")
		if !strings.Contains(listing, "application.properties") || !strings.Contains(listing, "static/index.html") {
			t.Error(listing)
		}
		write := d.request(plain, java(func(q *BuildRequest) {
			q.ServiceID, q.Profile, q.Version, q.Artifact = "tail", "go-web", "1.26", &ArtifactSpec{Include: []string{"pom.xml"}}
			q.Steps = []BuildStep{{Toolchain: "go", Argv: []string{"sh", "-c", "touch /deps/maven/x; touch /deps/x; ls /deps"}}}
		}))
		if build := d.build(t, tail, write, plain); build.State != BuildSucceeded || strings.Count(itLog(t, tail, write.BuildID, 0), "Read-only file system") != 2 {
			t.Error(itLog(t, tail, write.BuildID, 0))
		}
		_ = tail.DeleteArtifact(context.Background(), "owner-it", build.Artifact.Digest)
		// Without it, it says what it misses, and does not wait for a network.
		none := d.request(plain, java(func(q *BuildRequest) { q.ServiceID = "nothing" }, "mvn", "-B", "-DskipTests", "package"))
		began := time.Now()
		itFailed(t, d.build(t, r, none, plain), BuildFailed, "BUILD_FAILED")
		if took := time.Since(began); took > 30*time.Second || !strings.Contains(itLog(t, r, none.BuildID, 0), "offline mode") {
			t.Errorf("after %s: %s", took, itLog(t, r, none.BuildID, 0))
		}
	})
	t.Run("limits", func(t *testing.T) {
		memory := d.request(project, java(func(q *BuildRequest) { q.Limits.MemoryMiB, q.ServiceID = 80, "small" }, inProject...))
		if failure := itFailed(t, d.build(t, r, memory, project), BuildFailed, "BUILD_LIMIT_EXCEEDED"); failure.Details["limit"] != "memory" {
			t.Errorf("%v", failure)
		}
		seconds := d.request(project, java(func(q *BuildRequest) { q.Limits.Seconds, q.ServiceID = 1, "quick" }, inProject...))
		itFailed(t, d.build(t, r, seconds, project), BuildTimedOut, "BUILD_TIMEOUT")
	})
	t.Run("cancel", func(t *testing.T) {
		req := d.request(project, java(func(q *BuildRequest) { q.Purpose = "test" }, "mvn", "-B", "-o", "-Dmaven.repo.local=maven-repo", "test"))
		itSend(t, r, req, project)
		itWait(t, r, req.BuildID, BuildRunning)
		for deadline := time.Now().Add(time.Minute); !strings.Contains(itLog(t, r, req.BuildID, 0), "Scanning") && time.Now().Before(deadline); {
			time.Sleep(50 * time.Millisecond)
		}
		if build, err := r.CancelBuild(context.Background(), req.BuildID); err != nil || build.State != BuildCancelled {
			t.Errorf("%s %v", mustJSON(t, build), err)
		}
		d.nothingRuns(t, req.BuildID)
	})
	if build.Artifact != nil {
		if err := r.DeleteArtifact(context.Background(), "owner-it", build.Artifact.Digest); err != nil {
			t.Error(err)
		}
	}
}
