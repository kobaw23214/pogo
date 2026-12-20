package webservice

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestBuildGoesThroughItsStates(t *testing.T) {
	r, f := newFakeBuilds(t, nil)
	hold := make(chan struct{})
	f.step = func(c *fakeBuildContainer) int {
		c.print("compiling\n")
		<-hold
		c.print("done\n")
		return 0
	}
	req := buildRequestOf(nil)
	build := createBuild(t, r, req)
	if build.State != BuildWaitingSource || build.BuildID != req.BuildID || len(build.Steps) != 1 || build.Steps[0].State != BuildQueued || build.Steps[0].Name != "go build -o app ." || build.Steps[0].Toolchain != "go" || build.Toolchains["go"] != goBuildImage || build.CreatedAt.IsZero() {
		t.Fatalf("%s", mustJSON(t, build))
	}
	if containers, volumes := f.present(); len(containers)+len(volumes) != 0 {
		t.Fatalf("made %v %v before there is a source", containers, volumes)
	}
	again, err := r.CreateBuild(context.Background(), req)
	if err != nil || mustJSON(t, again) != mustJSON(t, build) {
		t.Fatalf("%s %v", mustJSON(t, again), err)
	}
	receipt, err := r.PutBuildSource(context.Background(), req.BuildID, bytes.NewReader(entriesTar(t, builtSource...)))
	if err != nil || receipt.Files != 2 || receipt.Bytes != 24 || receipt.Digest != req.SourceDigest {
		t.Fatalf("%+v %v", receipt, err)
	}
	buildIs(t, r, req, BuildRunning)
	soon(t, "compiling", func() bool { return buildLogText(t, r, req, 0) == "compiling\n" })
	running, _ := r.BuildStatus(context.Background(), req.BuildID)
	if running.Step != 0 || running.Steps[0].State != BuildRunning || running.Steps[0].StartedAt.IsZero() || running.Steps[0].LogBytes != 10 {
		t.Fatalf("%s", mustJSON(t, running))
	}
	close(hold)
	build = buildIs(t, r, req)
	step := build.Steps[0]
	if build.State != BuildSucceeded || build.Reused || build.Error != nil || *build.Artifact != (ArtifactInfo{Digest: digestID("a"), Bytes: 1234567, Files: 3, Entry: "app"}) || build.Step != 1 ||
		step.State != BuildSucceeded || step.ExitCode != 0 || step.FinishedAt.Before(step.StartedAt) || step.LogBytes == 0 {
		t.Fatalf("%s", mustJSON(t, build))
	}
	if log := buildLogText(t, r, req, 0); log != "compiling\ndone\npogo: kept 3 files, 1.2 MiB\n" {
		t.Fatalf("%q", log)
	}
	// Only the result and the service's cache are left.
	name := r.buildName(req.BuildID)
	soon(t, "cleaned up", func() bool {
		containers, volumes := f.present()
		return len(containers) == 0 && slices.Equal(volumes, slices.Sorted(slices.Values([]string{name + "-out", r.cacheVolume(req)})))
	})
	// The answer to a source that was received did not arrive, and it is sent again.
	second, err := r.PutBuildSource(context.Background(), req.BuildID, strings.NewReader("ignored"))
	if err != nil || second != receipt {
		t.Fatalf("%+v %v", second, err)
	}
	if again, err := r.CreateBuild(context.Background(), req); err != nil || again.State != BuildSucceeded || again.Reused {
		t.Fatalf("%s %v", mustJSON(t, again), err)
	}
	if cancelled, err := r.CancelBuild(context.Background(), req.BuildID); err != nil || cancelled.State != BuildSucceeded {
		t.Fatalf("%s %v", mustJSON(t, cancelled), err)
	}
}

// What a step's container may do is the same for every step, whatever it runs.
func TestBuildStepsAreConfined(t *testing.T) {
	r, f := newFakeBuilds(t, func(o *DockerRunnerOptions) { o.DependenciesVolume = "site-dependencies" })
	f.paths["/src/frontend"], f.volumes["site-dependencies"] = "dir", map[string]string{}
	req := buildRequestOf(func(q *BuildRequest) {
		q.Profile, q.Version = "java-web", "17"
		q.Steps = []BuildStep{{Toolchain: "node", Workdir: "frontend", Argv: []string{"npm", "run", "build"}}, {Toolchain: "java", Argv: []string{"mvn", "-B", "package"}}}
		q.Limits = BuildLimits{CPUs: 1.5, MemoryMiB: 768, Seconds: 30, DiskMiB: 512}
	})
	if build := buildNow(t, r, req); build.State != BuildSucceeded {
		t.Fatal(mustJSON(t, build))
	}
	name := r.buildName(req.BuildID)
	for i, want := range []struct {
		image, workdir string
		argv           []string
		env            []string
	}{
		{nodeBuildImage, "/src/frontend", []string{"npm", "run", "build"}, []string{"npm_config_cache=/cache/npm", "npm_config_offline=true"}},
		{javaBuildImage, "/src", []string{"mvn", "-B", "package"}, []string{"MAVEN_ARGS=-o -Dmaven.repo.local=/cache/m2 -Dstyle.color=never -Dmaven.repo.local.tail=/deps/maven", "MAVEN_CONFIG="}},
	} {
		c := f.container(fmt.Sprintf("%s-s%d", name, i))
		if c == nil || c.body["Image"] != want.image || c.body["WorkingDir"] != want.workdir || !slices.Equal(c.argv(), want.argv) || c.body["User"] != "1000:1000" || len(stringsOf(c.body["Entrypoint"])) != 1 {
			t.Fatalf("step %d: %+v", i, c)
		}
		env := stringsOf(c.body["Env"])
		for _, e := range append(want.env, "HOME=/tmp", "TMPDIR=/tmp") {
			if !slices.Contains(env, e) {
				t.Errorf("step %d: no %s in %v", i, e, env)
			}
		}
		host := c.host()
		for key, value := range map[string]any{
			"NetworkMode": "none", "ReadonlyRootfs": true, "Init": true, "Memory": float64(768 << 20), "MemorySwap": float64(768 << 20), "NanoCpus": 1.5e9, "PidsLimit": float64(512),
			"CpuShares": float64(512), "OomScoreAdj": float64(500), "Privileged": nil, "Binds": nil, "CapAdd": nil, "Tmpfs": nil, "Devices": nil, "PidMode": nil, "IpcMode": nil, "RestartPolicy": nil, "PortBindings": nil,
		} {
			if host[key] != value {
				t.Errorf("step %d: %s is %v, want %v", i, key, host[key], value)
			}
		}
		if !slices.Equal(stringsOf(host["CapDrop"]), []string{"ALL"}) || !slices.Equal(stringsOf(host["SecurityOpt"]), []string{"no-new-privileges:true"}) {
			t.Errorf("step %d: %v", i, host)
		}
		if got := mustJSON(t, host["Ulimits"]); got != `[{"Hard":536870912,"Name":"fsize","Soft":536870912},{"Hard":0,"Name":"core","Soft":0}]` {
			t.Errorf("step %d: %s", i, got)
		}
		var mounts []string
		for _, m := range host["Mounts"].([]any) {
			m := m.(map[string]any)
			mounts = append(mounts, fmt.Sprintf("%v %v→%v ro=%v nocopy=%v", m["Type"], m["Source"], m["Target"], m["ReadOnly"], m["VolumeOptions"].(map[string]any)["NoCopy"]))
		}
		wanted := []string{"volume " + name + "-src→/src ro=false nocopy=true", "volume " + r.cacheVolume(req) + "→/cache ro=false nocopy=true", "volume " + name + "-tmp→/tmp ro=false nocopy=true", "volume site-dependencies→/deps ro=true nocopy=true"}
		if !slices.Equal(mounts, wanted) {
			t.Errorf("step %d: %v", i, mounts)
		}
		if c.labels[buildLabel] != req.BuildID || c.labels[roleLabel] != "build-step" || c.labels[managedLabel] != "true" || c.labels["pogo.web.installation"] != "qa-install" || c.labels["pogo.web.owner"] != digestID("owner-one") || c.labels["pogo.web.session"] != digestID("session-one") || c.labels["pogo.web.service"] != "service-one" {
			t.Errorf("step %d: labels %v", i, c.labels)
		}
		if networks := c.body["NetworkingConfig"]; networks != nil {
			t.Errorf("step %d: %v", i, networks)
		}
	}
	// The trusted helpers have no network either, and no more than they need.
	for suffix, want := range map[string]struct {
		user  string
		caps  []string
		write []string
	}{
		"-load":  {"1000:1000", nil, []string{name + "-src"}},
		"-watch": {"0:0", []string{"DAC_READ_SEARCH"}, nil},
		"-help":  {"1000:1000", nil, []string{name + "-out"}}, // the collector, the last of that name
	} {
		c := f.container(name + suffix)
		host := c.host()
		if c.body["Image"] != runnerTestImage || c.body["User"] != want.user || host["NetworkMode"] != "none" || host["ReadonlyRootfs"] != true || host["Binds"] != nil || !slices.Equal(stringsOf(host["CapDrop"]), []string{"ALL"}) || !slices.Equal(stringsOf(host["SecurityOpt"]), []string{"no-new-privileges:true"}) {
			t.Errorf("%s: %v", suffix, c.body)
		}
		if caps, _ := host["CapAdd"].([]any); len(caps) != len(want.caps) || len(caps) > 0 && caps[0] != want.caps[0] {
			t.Errorf("%s: capabilities %v", suffix, caps)
		}
		var writable []string
		for _, m := range host["Mounts"].([]any) {
			if m := m.(map[string]any); m["ReadOnly"] != true {
				writable = append(writable, m["Source"].(string))
			}
		}
		if !slices.Equal(writable, want.write) {
			t.Errorf("%s may write to %v", suffix, writable)
		}
	}
	// Steps one after the other, and the collector after the last is gone.
	f.mu.Lock()
	order := slices.Clone(f.order)
	f.mu.Unlock()
	at := func(event string) int { return slices.Index(order, event) }
	collector := slices.Index(order[at("remove "+name+"-s1")+1:], "create "+name+"-help")
	if at("remove "+name+"-s0") < 0 || at("remove "+name+"-s0") > at("create "+name+"-s1") || collector < 0 {
		t.Errorf("order %v", order)
	}
}

// Docker refuses more processors than the machine has.
func TestBuildOnASmallMachine(t *testing.T) {
	for cpus, want := range map[int]float64{1: 1e9, 2: 2e9, 64: 2e9, 0: 2e9} {
		r, f := newFakeBuilds(t, nil)
		f.cpus = cpus
		req := buildRequestOf(nil)
		if build := buildNow(t, r, req); build.State != BuildSucceeded {
			t.Fatalf("%s", mustJSON(t, build))
		}
		if got := f.container(r.buildName(req.BuildID) + "-s0").host()["NanoCpus"]; got != want {
			t.Errorf("%d processors: %v, want %v", cpus, got, want)
		}
	}
}

func TestBuildSourceReachesTheVolumeAsItIs(t *testing.T) {
	r, f := newFakeBuilds(t, nil)
	req := buildRequestOf(nil)
	createBuild(t, r, req)
	sendSource(t, r, req)
	name := r.buildName(req.BuildID)
	c := f.container(name + "-load")
	buildIs(t, r, req)
	names := map[string]int64{}
	reader := tar.NewReader(bytes.NewReader(c.source))
	for {
		h, err := reader.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		names[h.Name] = h.ModTime.Unix()
	}
	if !maps.Equal(names, map[string]int64{"go.mod": entryTime.Unix(), "main.go": entryTime.Unix()}) {
		t.Fatalf("%v", names)
	}
	if c.started {
		t.Error("the loader was started")
	}
	// Then the volumes are given to the build: an archive leaves the root of its
	// target as it is.
	own := f.helper(pythonOwnVolumes)
	if got := mustJSON(t, own.config()["roots"]); got != `{"/v/cache":493,"/v/out":493,"/v/src":493,"/v/tmp":1023}` || own.body["User"] != "0:0" || !slices.Equal(stringsOf(own.host()["CapAdd"]), []string{"CHOWN", "FOWNER"}) || own.host()["NetworkMode"] != "none" {
		t.Errorf("%s %v", got, own.body)
	}
	events := slices.DeleteFunc(slices.Clone(f.order), func(e string) bool { return strings.HasPrefix(e, "make volume ") })
	if got := events[:6]; !slices.Equal(got, []string{"create " + name + "-load", "remove " + name + "-load", "create " + name + "-help", "start " + name + "-help", "remove " + name + "-help", "create " + name + "-watch"}) {
		t.Errorf("%v", got)
	}
}

func TestBuildWaitsForAnotherSourceAfterABadOne(t *testing.T) {
	r, f := newFakeBuilds(t, nil)
	req := buildRequestOf(nil)
	createBuild(t, r, req)
	for name, tc := range map[string]struct {
		source io.Reader
		code   string
		before func()
		after  func()
	}{
		"link":        {bytes.NewReader(entriesTar(t, append(slices.Clone(builtSource), tarEntry{name: "l", kind: tar.TypeSymlink, link: "/"})...)), "INVALID_PROJECT_ROOT", nil, nil},
		"digest":      {bytes.NewReader(entriesTar(t, tarFile("go.mod", "another"))), "SOURCE_CHANGED", nil, nil},
		"interrupted": {brokenReader{bytes.NewReader(entriesTar(t, builtSource...)[:700])}, "RUNNER_UNAVAILABLE", nil, nil},
		"docker refuses the files": {bytes.NewReader(entriesTar(t, builtSource...)), "RUNNER_UNAVAILABLE", func() {
			f.refuse = func(method, endpoint string) int {
				if method == "PUT" {
					return 500
				}
				return 0
			}
		}, func() { f.refuse = nil }},
		"docker refuses a volume": {bytes.NewReader(entriesTar(t, builtSource...)), "RUNNER_UNAVAILABLE", func() {
			f.refuse = func(method, endpoint string) int {
				if strings.HasSuffix(endpoint, "/volumes/create") {
					return 500
				}
				return 0
			}
		}, func() { f.refuse = nil }},
	} {
		t.Run(name, func(t *testing.T) {
			set := func(change func()) {
				if change != nil {
					f.mu.Lock()
					defer f.mu.Unlock()
					change()
				}
			}
			set(tc.before)
			_, err := r.PutBuildSource(context.Background(), req.BuildID, tc.source)
			set(tc.after)
			requireCode(t, err, tc.code)
			if strings.Contains(err.Error(), "fixture") {
				t.Errorf("Docker's own words: %v", err)
			}
			if build, _ := r.BuildStatus(context.Background(), req.BuildID); build.State != BuildWaitingSource {
				t.Fatalf("%s", mustJSON(t, build))
			}
			if containers, volumes := f.present(); len(containers) != 0 || len(volumes) > 1 || len(volumes) == 1 && volumes[0] != r.cacheVolume(req) {
				t.Fatalf("left %v %v", containers, volumes)
			}
		})
	}
	sendSource(t, r, req)
	if build := buildIs(t, r, req); build.State != BuildSucceeded {
		t.Fatal(mustJSON(t, build))
	}
	_, err := r.PutBuildSource(context.Background(), "bld_unknown", strings.NewReader(""))
	requireCode(t, err, "BUILD_NOT_FOUND")
}

// A build whose source is announced with what can be executed is held to that.
func TestBuildSourceIsHeldToItsMarks(t *testing.T) {
	r, _ := newFakeBuilds(t, nil)
	files := append(slices.Clone(builtSource), tarEntry{name: "run.sh", content: "#!/bin/sh\n", mode: 0755, kind: tar.TypeReg, when: entryTime})
	req := buildRequestOf(func(q *BuildRequest) { q.SourceDigest = markedDigest(files...) })
	createBuild(t, r, req)
	lost := slices.Clone(files)
	lost[1].mode, lost[2].mode = 0755, 0644 // another one
	_, err := r.PutBuildSource(context.Background(), req.BuildID, bytes.NewReader(entriesTar(t, lost...)))
	requireCode(t, err, "SOURCE_CHANGED")
	// What it says is in both forms: the host knows which is its own.
	var typed *Error
	if !errors.As(err, &typed) || typed.Details["digest"] != entriesDigest(lost...) || typed.Details["marked_digest"] != markedDigest(lost...) {
		t.Errorf("%+v", typed)
	}
	receipt, err := r.PutBuildSource(context.Background(), req.BuildID, bytes.NewReader(entriesTar(t, files...)))
	if err != nil || receipt.Digest != req.SourceDigest || receipt.Files != 3 {
		t.Fatalf("%+v %v", receipt, err)
	}
	if build := buildIs(t, r, req); build.State != BuildSucceeded {
		t.Fatalf("%s", mustJSON(t, build))
	}
	// A result is found again by what was announced, and by nothing else.
	for digest, reused := range map[string]bool{req.SourceDigest: true, entriesDigest(files...): false} {
		if build := createBuild(t, r, buildRequestOf(func(q *BuildRequest) { q.SourceDigest = digest })); build.Reused != reused {
			t.Errorf("%s: %s", digest, mustJSON(t, build))
		}
	}
	// The form without marks does not tell them apart.
	old := buildRequestOf(func(q *BuildRequest) { q.SourceDigest = entriesDigest(files...); q.ServiceID = "another" })
	createBuild(t, r, old)
	if _, err := r.PutBuildSource(context.Background(), old.BuildID, bytes.NewReader(entriesTar(t, lost...))); err != nil {
		t.Error(err)
	}
}

const (
	plainPython = `{"profile":"python-web","version":"3.11","run_image":"sha256:5555555555555555555555555555555555555555555555555555555555555555","supervisor_python":"/usr/bin/python3","run_commands":["python3"]}`
	plainNode   = `{"profile":"node-web","version":"24","run_image":"sha256:2525252525252525252525252525252525252525252525252525252525252525","supervisor_python":"/usr/bin/python3","run_commands":["node"]}`
)

// plainRunner can run Python and Node.js, and build nothing.
func plainRunner(t *testing.T, change func(*DockerRunnerOptions)) (*DockerRunner, *fakeBuilds) {
	t.Helper()
	r, f := newFakeBuilds(t, change, plainPython, plainNode)
	f.mu.Lock()
	f.imageLabels["sha256:2525252525252525252525252525252525252525252525252525252525252525"] = map[string]string{"io.pogo.web.profile": "node-web", "io.pogo.web.python": "/usr/bin/python3", "io.pogo.web.node": "/usr/local/bin/node"}
	f.mu.Unlock()
	return r, f
}

func plainRequest(change func(*BuildRequest)) BuildRequest {
	return buildRequestOf(func(q *BuildRequest) {
		q.Profile, q.Version, q.Steps, q.Artifact = "python-web", "3.11", nil, &ArtifactSpec{Include: []string{"."}}
		if change != nil {
			change(q)
		}
	})
}

// A result may be the source as it is. It needs no toolchain, and nothing that
// is only there for steps.
func TestBuildWithoutSteps(t *testing.T) {
	r, f := plainRunner(t, func(o *DockerRunnerOptions) { o.DependenciesVolume = "missing-dependencies" })
	var config map[string]any
	f.collect = func(c map[string]any) (int, any) { config = c; return 0, collectedResult("plain") }
	req := plainRequest(nil)
	build := createBuild(t, r, req)
	if build.State != BuildWaitingSource || len(build.Toolchains) != 0 || build.Steps == nil || len(build.Steps) != 0 {
		t.Fatalf("%s", mustJSON(t, build))
	}
	old := tarEntry{name: "main.go", content: "package main\n", mode: 0644, kind: tar.TypeReg, when: time.Unix(0, 0)}
	if _, err := r.PutBuildSource(context.Background(), req.BuildID, bytes.NewReader(entriesTar(t, builtSource[0], old))); err != nil {
		t.Fatal(err)
	}
	build = buildIs(t, r, req)
	if build.State != BuildSucceeded || build.Step != 0 || len(build.Steps) != 0 || build.Artifact == nil || build.Artifact.Digest != digestID("plain") {
		t.Fatalf("%s", mustJSON(t, build))
	}
	if got := mustJSON(t, config["include"]); got != `["."]` || config["entry"] != "" {
		t.Errorf("%v", config)
	}
	// Its files keep their times, whatever those are.
	loaded := f.container(r.buildName(req.BuildID) + "-load")
	for reader := tar.NewReader(bytes.NewReader(loaded.source)); ; {
		h, err := reader.Next()
		if err != nil {
			t.Fatal("main.go is not there", err)
		}
		if h.Name == "main.go" {
			if !h.ModTime.Equal(time.Unix(0, 0)) {
				t.Errorf("another time: %s", h.ModTime)
			}
			break
		}
	}
	soon(t, "cleaned up", func() bool {
		_, volumes := f.present()
		return slices.Equal(volumes, []string{r.buildName(req.BuildID) + "-out"})
	})
	f.mu.Lock()
	for _, event := range f.order {
		if strings.Contains(event, "-watch") || strings.Contains(event, "-s0") || strings.Contains(event, "-tmp") || strings.Contains(event, "-cache-") {
			t.Errorf("not needed: %s", event)
		}
	}
	f.mu.Unlock()
	own := f.helper(pythonOwnVolumes)
	if got := mustJSON(t, own.config()["roots"]); got != `{"/v/out":493,"/v/src":493}` || len(own.host()["Mounts"].([]any)) != 2 {
		t.Errorf("%s %v", got, own.host()["Mounts"])
	}
	// There is no output, and no step that could have one.
	_, err := r.BuildLogs(context.Background(), req.BuildID, 0, "", 0)
	requireCode(t, err, "INVALID_ARGUMENT")
	if reports, err := r.BuildReports(context.Background(), req.BuildID); err != nil || len(reports) != 0 {
		t.Errorf("%v %v", reports, err)
	}
	// The same request again is the same build, however no steps are written.
	again := req
	again.Steps = []BuildStep{}
	if build := createBuild(t, r, again); build.State != BuildSucceeded || build.BuildID != req.BuildID {
		t.Errorf("%s", mustJSON(t, build))
	}
	// The same source again is the same result, but not for another profile: its
	// rules were not looked at.
	if build := createBuild(t, r, plainRequest(func(q *BuildRequest) { q.Steps = []BuildStep{} })); !build.Reused || build.Artifact.Digest != digestID("plain") {
		t.Errorf("%s", mustJSON(t, build))
	}
	for name, change := range map[string]func(*BuildRequest){
		"profile": func(q *BuildRequest) { q.Profile, q.Version = "node-web", "24" },
		"include": func(q *BuildRequest) { q.Artifact = &ArtifactSpec{Include: []string{"app"}} },
		"service": func(q *BuildRequest) { q.ServiceID = "another" },
	} {
		if build := createBuild(t, r, plainRequest(change)); build.State != BuildWaitingSource {
			t.Errorf("another %s: %s", name, mustJSON(t, build))
		}
	}
	// A runner that comes after knows it too.
	if build, err := f.runner(left(t, r)).BuildStatus(context.Background(), req.BuildID); err != nil || build.State != BuildSucceeded {
		t.Errorf("%s %v", mustJSON(t, build), err)
	}
}

func TestBuildWithoutStepsIsChecked(t *testing.T) {
	r, f := plainRunner(t, nil)
	for name, tc := range map[string]struct {
		change func(*BuildRequest)
		code   string
	}{
		"a test":            {func(q *BuildRequest) { q.Purpose, q.Artifact = "test", nil }, "INVALID_ARGUMENT"},
		"nothing to keep":   {func(q *BuildRequest) { q.Artifact = nil }, "ARTIFACT_INVALID"},
		"no such profile":   {func(q *BuildRequest) { q.Profile = "php-web" }, "PROFILE_UNAVAILABLE"},
		"cannot be started": {func(q *BuildRequest) { q.Version = "2.7" }, "PROFILE_UNAVAILABLE"},
	} {
		_, err := r.CreateBuild(context.Background(), plainRequest(tc.change))
		requireCode(t, err, tc.code)
		_ = name
	}
	f.mu.Lock()
	f.imagesGone["sha256:5555555555555555555555555555555555555555555555555555555555555555"] = true
	f.mu.Unlock()
	_, err := r.CreateBuild(context.Background(), plainRequest(nil))
	requireCode(t, err, "PROFILE_UNAVAILABLE")
	f.mu.Lock()
	clear(f.imagesGone)
	f.mu.Unlock()
	// What has steps still needs its toolchain.
	_, err = r.CreateBuild(context.Background(), plainRequest(func(q *BuildRequest) { q.Steps = []BuildStep{{Toolchain: "python", Argv: []string{"pip"}}} }))
	requireCode(t, err, "PROFILE_UNAVAILABLE")
}

// What a start from a snapshot refuses, a build without steps refuses: what it
// makes is started as it is, too.
func TestBuildWithoutStepsRefusesWhatASnapshotMayNotHave(t *testing.T) {
	large := `{"x":"` + strings.Repeat("x", 1<<20) + `"}`
	for name, tc := range map[string]struct {
		profile string
		kept    map[string]string
		code    string
		path    string
	}{
		"nothing wrong":                    {"python-web", map[string]string{"files/app.py": "x", "files/package.json": `{"dependencies":{"a":"1"}}`, "files/requirements.txt": ""}, "", ""},
		"requirements":                     {"python-web", map[string]string{"files/app.py": "x", "files/requirements.txt": "flask\n"}, "DEPENDENCY_UNSUPPORTED", "requirements.txt"},
		"requirements further down":        {"python-web", map[string]string{"files/a/b/requirements.txt": " "}, "DEPENDENCY_UNSUPPORTED", "a/b/requirements.txt"},
		"requirements, another profile":    {"node-web", map[string]string{"files/requirements.txt": "flask"}, "DEPENDENCY_UNSUPPORTED", "requirements.txt"},
		"requirements of another name":     {"python-web", map[string]string{"files/requirements.txt.in": "flask", "files/dev-requirements.txt": "x"}, "", ""},
		"dependencies":                     {"node-web", map[string]string{"files/package.json": `{"dependencies":{"a":"1"}}`}, "DEPENDENCY_UNSUPPORTED", "package.json"},
		"development dependencies":         {"node-web", map[string]string{"files/web/package.json": `{"devDependencies":{"a":"1"}}`}, "DEPENDENCY_UNSUPPORTED", "web/package.json"},
		"optional dependencies":            {"node-web", map[string]string{"files/package.json": `{"optionalDependencies":{"a":"1"}}`}, "DEPENDENCY_UNSUPPORTED", "package.json"},
		"no dependencies":                  {"node-web", map[string]string{"files/package.json": `{"type":"module","dependencies":{},"devDependencies":null}`}, "", ""},
		"dependencies that are no object":  {"node-web", map[string]string{"files/package.json": `{"dependencies":[]}`}, "DEPENDENCY_UNSUPPORTED", "package.json"},
		"a package that cannot be read":    {"node-web", map[string]string{"files/package.json": `{`}, "INVALID_PROJECT_ROOT", "package.json"},
		"a package that is too large":      {"node-web", map[string]string{"files/package.json": large}, "INVALID_PROJECT_ROOT", "package.json"},
		"a package with room to spare":     {"node-web", map[string]string{"files/package.json": "{}" + strings.Repeat(" ", 1<<20)}, "INVALID_PROJECT_ROOT", "package.json"},
		"a package that is nothing":        {"node-web", map[string]string{"files/package.json": "null"}, "INVALID_PROJECT_ROOT", "package.json"},
		"a repository":                     {"python-web", map[string]string{"files/.git/config": "x"}, "INVALID_PROJECT_ROOT", ".git/config"},
		"a virtual environment":            {"python-web", map[string]string{"files/a/.venv/bin/python": "x"}, "INVALID_PROJECT_ROOT", "a/.venv/bin/python"},
		"installed packages":               {"node-web", map[string]string{"files/node_modules/a/index.js": "x"}, "INVALID_PROJECT_ROOT", "node_modules/a/index.js"},
		"secrets":                          {"python-web", map[string]string{"files/.env": "x"}, "INVALID_PROJECT_ROOT", ".env"},
		"secrets of an environment":        {"python-web", map[string]string{"files/conf/.env.production": "x"}, "INVALID_PROJECT_ROOT", "conf/.env.production"},
		"an empty directory of that name":  {"python-web", map[string]string{"files/app.py": "x", "manifest.json": `{"directories":["a","a/.git"],"files":[["app.py",false,1,"x"]]}`}, "INVALID_PROJECT_ROOT", "a/.git"},
		"what only looks like one of them": {"python-web", map[string]string{"files/.gitignore": "x", "files/.environment": "x", "files/venv/x": "x", "files/my.env": "x", "manifest.json": `{"directories":["node_modules2"],"files":[]}`}, "", ""},
	} {
		t.Run(name, func(t *testing.T) {
			r, f := plainRunner(t, nil)
			f.kept = tc.kept
			req := plainRequest(func(q *BuildRequest) {
				if tc.profile == "node-web" {
					q.Profile, q.Version = tc.profile, "24"
				}
			})
			build := buildNow(t, r, req)
			if tc.code == "" {
				if build.State != BuildSucceeded {
					t.Fatalf("%s", mustJSON(t, build))
				}
				return
			}
			if build.State != BuildFailed || build.Error == nil || build.Error.Code != tc.code || build.Error.Retryable || build.Artifact != nil || build.Error.Details["path"] != tc.path || build.Error.Message == "" {
				t.Fatalf("%s", mustJSON(t, build))
			}
			if _, err := r.findArtifact(context.Background(), req.Owner, digestID("a")); err == nil {
				t.Error("its result was kept")
			}
			soon(t, "cleaned up", func() bool { containers, volumes := f.present(); return len(containers)+len(volumes) == 0 })
			// The same source is refused again, not found again.
			if again := buildNow(t, r, plainRequest(func(q *BuildRequest) { q.Profile, q.Version = req.Profile, req.Version })); again.State != BuildFailed || again.Reused {
				t.Errorf("%s", mustJSON(t, again))
			}
		})
	}
	// With steps it is the project's own business: they may have installed it.
	// They may also look at the times.
	r, f := newFakeBuilds(t, nil)
	f.kept = map[string]string{"files/requirements.txt": "flask", "files/node_modules/a/package.json": `{"dependencies":{"b":"1"}}`}
	req := buildRequestOf(nil)
	createBuild(t, r, req)
	if _, err := r.PutBuildSource(context.Background(), req.BuildID, bytes.NewReader(entriesTar(t, builtSource[0], tarEntry{name: "main.go", content: "package main\n", mode: 0644, kind: tar.TypeReg, when: time.Unix(0, 0)}))); err != nil {
		t.Fatal(err)
	}
	if build := buildIs(t, r, req); build.State != BuildSucceeded {
		t.Fatalf("%s", mustJSON(t, build))
	}
	for reader := tar.NewReader(bytes.NewReader(f.container(r.buildName(req.BuildID) + "-load").source)); ; {
		h, err := reader.Next()
		if err == io.EOF {
			break
		}
		if err != nil || h.ModTime.Unix() <= 0 {
			t.Fatal(h, err)
		}
	}
}

func TestPlainResultIsReadToItsEnd(t *testing.T) {
	manifest, file := tarFile("out/manifest.json", `{"directories":["a"],"files":[]}`), tarFile("out/files/a/b.py", "x")
	whole := entriesTar(t, tarEntry{name: "out/", kind: tar.TypeDir, mode: 0755}, tarEntry{name: "out/files/a/", kind: tar.TypeDir, mode: 0755}, file, manifest)
	if err := checkPlainResult("python-web", bytes.NewReader(whole)); err != nil {
		t.Fatal(err)
	}
	// Rules about a file are not about a directory of its name.
	if err := checkPlainResult("node-web", bytes.NewReader(entriesTar(t, tarEntry{name: "out/files/package.json/", kind: tar.TypeDir, mode: 0755}, tarFile("out/files/package.json/x", "y"), manifest))); err != nil {
		t.Error(err)
	}
	for name, archive := range map[string][]byte{"no manifest": entriesTar(t, file), "nothing": nil, "cut off": whole[:1600], "no archive": []byte(strings.Repeat("x", 3000))} {
		err := checkPlainResult("python-web", bytes.NewReader(archive))
		var typed *Error
		if err == nil || errors.As(err, &typed) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestBuildWithoutStepsThatCannotBeCarriedOut(t *testing.T) {
	blocked := make(chan struct{})
	defer close(blocked)
	r, f := plainRunner(t, nil)
	// The archive of the result cannot be had, or is none.
	f.mu.Lock()
	f.refuse = func(method, endpoint string) int {
		if method == "GET" && strings.HasSuffix(endpoint, "/archive") {
			return 500
		}
		return 0
	}
	f.mu.Unlock()
	if build := buildNow(t, r, plainRequest(nil)); build.State != BuildFailed || build.Error.Code != "RUNNER_UNAVAILABLE" || !build.Error.Retryable {
		t.Errorf("%s", mustJSON(t, build))
	}
	f.mu.Lock()
	f.refuse = nil
	f.kept = map[string]string{"manifest.json": "{"}
	f.mu.Unlock()
	if build := buildNow(t, r, plainRequest(nil)); build.State != BuildFailed || build.Error.Code != "RUNNER_UNAVAILABLE" {
		t.Errorf("%s", mustJSON(t, build))
	}
	// The collector's own refusals come back as they are.
	f.mu.Lock()
	f.kept = nil
	f.collect = func(map[string]any) (int, any) {
		return 2, map[string]any{"error": map[string]any{"code": "ARTIFACT_INVALID", "message": "no file matches include: x"}}
	}
	f.mu.Unlock()
	if build := buildNow(t, r, plainRequest(nil)); build.State != BuildFailed || build.Error.Code != "ARTIFACT_INVALID" || !strings.Contains(build.Error.Message, "no file matches") {
		t.Errorf("%s", mustJSON(t, build))
	}
	f.mu.Lock()
	f.collect = func(map[string]any) (int, any) { <-blocked; return 0, collectedResult("a") }
	f.mu.Unlock()
	req := plainRequest(nil)
	createBuild(t, r, req)
	sendSource(t, r, req)
	soon(t, "collecting", func() bool {
		c := f.container(r.buildName(req.BuildID) + "-help")
		return c != nil && c.argv()[3] == pythonCollect && func() bool { defer c.lock()(); return c.running }()
	})
	if build, err := r.CancelBuild(context.Background(), req.BuildID); err != nil || build.State != BuildCancelled || build.Error != nil {
		t.Errorf("%s %v", mustJSON(t, build), err)
	}
	soon(t, "cleaned up", func() bool { containers, volumes := f.present(); return len(containers)+len(volumes) == 0 })
}

func TestBuildSourceIsReceivedOnce(t *testing.T) {
	r, f := newFakeBuilds(t, nil)
	f.putDelay = make(chan struct{})
	req := buildRequestOf(nil)
	createBuild(t, r, req)
	done := make(chan error, 1)
	go func() {
		_, err := r.PutBuildSource(context.Background(), req.BuildID, bytes.NewReader(entriesTar(t, builtSource...)))
		done <- err
	}()
	soon(t, "being received", func() bool { return f.container(r.buildName(req.BuildID)+"-load") != nil })
	_, err := r.PutBuildSource(context.Background(), req.BuildID, bytes.NewReader(entriesTar(t, builtSource...)))
	requireCode(t, err, "RUNNER_CAPACITY")
	// Cancelled meanwhile, it does not run.
	if build, err := r.CancelBuild(context.Background(), req.BuildID); err != nil || build.State != BuildCancelled {
		t.Fatalf("%s %v", mustJSON(t, build), err)
	}
	// It is not waited for either, whatever Docker does with it.
	requireCode(t, <-done, "STALE_OPERATION")
	close(f.putDelay)
	soon(t, "cleaned up", func() bool {
		containers, volumes := f.present()
		return len(containers)+len(volumes) == 0
	})
	_, err = r.PutBuildSource(context.Background(), req.BuildID, bytes.NewReader(entriesTar(t, builtSource...)))
	requireCode(t, err, "STALE_OPERATION")
	f.mu.Lock()
	defer f.mu.Unlock()
	for name, c := range f.made {
		if c.labels[roleLabel] == roleBuildStep {
			t.Errorf("%s was made", name)
		}
	}
}

// Cancelled when all of its source had come, but was not counted yet.
func TestBuildCancelledAsItsSourceIsThere(t *testing.T) {
	r, f := newFakeBuilds(t, nil)
	req := buildRequestOf(nil)
	arrived, cancelled := make(chan struct{}), make(chan struct{})
	f.mu.Lock()
	f.refuse = func(method, endpoint string) int {
		// What it was put through is removed once Docker has all of it.
		if loader := r.buildName(req.BuildID) + "-load"; method == "DELETE" && strings.HasSuffix(strings.Split(endpoint, "?")[0], loader) && f.here[loader] {
			f.refuse = nil
			f.mu.Unlock()
			close(arrived)
			<-cancelled
			f.mu.Lock()
		}
		return 0
	}
	f.mu.Unlock()
	createBuild(t, r, req)
	done := make(chan error, 1)
	go func() {
		_, err := r.PutBuildSource(context.Background(), req.BuildID, bytes.NewReader(entriesTar(t, builtSource...)))
		done <- err
	}()
	<-arrived
	build, err := r.CancelBuild(context.Background(), req.BuildID)
	close(cancelled)
	if err != nil || build.State != BuildCancelled {
		t.Fatalf("%s %v", mustJSON(t, build), err)
	}
	requireCode(t, <-done, "STALE_OPERATION")
	if containers, volumes := f.present(); len(containers)+len(volumes) != 0 {
		t.Errorf("left %v %v", containers, volumes)
	}
	if build, err := r.BuildStatus(context.Background(), req.BuildID); err != nil || build.State != BuildCancelled {
		t.Errorf("%s %v", mustJSON(t, build), err)
	}
}

func TestBuildRequestsAreChecked(t *testing.T) {
	r, f := newFakeBuilds(t, nil)
	long := strings.Repeat("x", 20000)
	largeStep := func(arguments int) BuildStep {
		return BuildStep{Toolchain: "go", Argv: append([]string{"go"}, slices.Repeat([]string{strings.Repeat("<", 2000)}, arguments)...)}
	}
	for name, tc := range map[string]struct {
		change func(*BuildRequest)
		code   string
	}{
		"no id":                    {func(q *BuildRequest) { q.BuildID = "" }, "INVALID_ARGUMENT"},
		"an id that is a path":     {func(q *BuildRequest) { q.BuildID = "../x" }, "INVALID_ARGUMENT"},
		"no owner":                 {func(q *BuildRequest) { q.Owner = "" }, "INVALID_ARGUMENT"},
		"no scope":                 {func(q *BuildRequest) { q.Scope = "" }, "INVALID_ARGUMENT"},
		"bad service":              {func(q *BuildRequest) { q.ServiceID = "a/b" }, "INVALID_ARGUMENT"},
		"no digest":                {func(q *BuildRequest) { q.SourceDigest = "" }, "INVALID_ARGUMENT"},
		"another digest":           {func(q *BuildRequest) { q.SourceDigest = strings.Repeat("g", 64) }, "INVALID_ARGUMENT"},
		"no purpose":               {func(q *BuildRequest) { q.Purpose = "" }, "INVALID_ARGUMENT"},
		"another purpose":          {func(q *BuildRequest) { q.Purpose = "deploy" }, "INVALID_ARGUMENT"},
		"a test without steps":     {func(q *BuildRequest) { q.Purpose, q.Steps = "test", nil }, "INVALID_ARGUMENT"},
		"too many steps":           {func(q *BuildRequest) { q.Steps = slices.Repeat(q.Steps, 21) }, "INVALID_ARGUMENT"},
		"no command":               {func(q *BuildRequest) { q.Steps[0].Argv = nil }, "INVALID_ARGUMENT"},
		"an empty command":         {func(q *BuildRequest) { q.Steps[0].Argv = []string{""} }, "INVALID_ARGUMENT"},
		"a long argument":          {func(q *BuildRequest) { q.Steps[0].Argv = []string{"go", long} }, "INVALID_ARGUMENT"},
		"a zero byte":              {func(q *BuildRequest) { q.Steps[0].Argv = []string{"go", "a\x00b"} }, "INVALID_ARGUMENT"},
		"very many long arguments": {func(q *BuildRequest) { q.Steps = slices.Repeat([]BuildStep{largeStep(64)}, 2) }, "INVALID_ARGUMENT"},
		"no toolchain":             {func(q *BuildRequest) { q.Steps[0].Toolchain = "" }, "INVALID_ARGUMENT"},
		"a toolchain that is none": {func(q *BuildRequest) { q.Steps[0].Toolchain = "Go/../x" }, "INVALID_ARGUMENT"},
		"workdir outside":          {func(q *BuildRequest) { q.Steps[0].Workdir = "../x" }, "INVALID_ARGUMENT"},
		"workdir inside, outside":  {func(q *BuildRequest) { q.Steps[0].Workdir = "a/../../x" }, "INVALID_ARGUMENT"},
		"absolute workdir":         {func(q *BuildRequest) { q.Steps[0].Workdir = "/etc" }, "INVALID_ARGUMENT"},
		"report of a build":        {func(q *BuildRequest) { q.Steps[0].Report = "*.xml" }, "INVALID_ARGUMENT"},
		"report outside":           {func(q *BuildRequest) { q.Purpose = "test"; q.Steps[0].Report = "../*.xml" }, "INVALID_ARGUMENT"},
		"too much memory":          {func(q *BuildRequest) { q.Limits.MemoryMiB = 1 << 20 }, "INVALID_ARGUMENT"},
		"too little memory":        {func(q *BuildRequest) { q.Limits.MemoryMiB = 1 }, "INVALID_ARGUMENT"},
		"negative time":            {func(q *BuildRequest) { q.Limits.Seconds = -1 }, "INVALID_ARGUMENT"},
		"no number of processors":  {func(q *BuildRequest) { q.Limits.CPUs = math.NaN() }, "INVALID_ARGUMENT"},
		"too much disk":            {func(q *BuildRequest) { q.Limits.DiskMiB = 1 << 30 }, "INVALID_ARGUMENT"},
		"no artifact":              {func(q *BuildRequest) { q.Artifact = nil }, "ARTIFACT_INVALID"},
		"nothing included":         {func(q *BuildRequest) { q.Artifact.Include = nil }, "ARTIFACT_INVALID"},
		"an empty pattern":         {func(q *BuildRequest) { q.Artifact.Include = []string{"a", ""} }, "ARTIFACT_INVALID"},
		"include outside":          {func(q *BuildRequest) { q.Artifact.Include = []string{"../*"} }, "ARTIFACT_INVALID"},
		"include goes back":        {func(q *BuildRequest) { q.Artifact.Include = []string{"a/../b"} }, "ARTIFACT_INVALID"},
		"include is absolute":      {func(q *BuildRequest) { q.Artifact.Include = []string{"/etc/*"} }, "ARTIFACT_INVALID"},
		"entry outside":            {func(q *BuildRequest) { q.Artifact.Entry = "../probe" }, "ARTIFACT_INVALID"},
		"too many patterns":        {func(q *BuildRequest) { q.Artifact.Include = slices.Repeat([]string{"a"}, 101) }, "ARTIFACT_INVALID"},
		"unknown profile":          {func(q *BuildRequest) { q.Profile = "php-web" }, "PROFILE_UNAVAILABLE"},
		"unknown version":          {func(q *BuildRequest) { q.Version = "1.0" }, "PROFILE_UNAVAILABLE"},
		"unknown toolchain":        {func(q *BuildRequest) { q.Steps[0].Toolchain = "rust" }, "PROFILE_UNAVAILABLE"},
		"another command":          {func(q *BuildRequest) { q.Steps[0].Argv[0] = "sh" }, "PROFILE_UNAVAILABLE"},
		"another command, later": {func(q *BuildRequest) {
			q.Steps = append(q.Steps, BuildStep{Toolchain: "go", Argv: []string{"bash", "-c", "x"}})
		}, "PROFILE_UNAVAILABLE"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := r.CreateBuild(context.Background(), buildRequestOf(tc.change))
			requireCode(t, err, tc.code)
		})
	}
	if entries, err := os.ReadDir(r.opts.StateDir); err != nil || len(entries) != 0 {
		t.Errorf("a refused build left %v %v", entries, err)
	}
	if len(r.builds.jobs) != 0 || len(f.order) != 0 {
		t.Errorf("%d jobs, %v", len(r.builds.jobs), f.order)
	}
	// What is left out is the runner's own.
	req := buildRequestOf(func(q *BuildRequest) { q.Limits = BuildLimits{MemoryMiB: 512}; q.Steps[0].Workdir = "a/../b" })
	createBuild(t, r, req)
	if got := r.builds.jobs[req.BuildID].Request.Limits; got != (BuildLimits{CPUs: 2, MemoryMiB: 512, Seconds: 600, DiskMiB: 4096}) {
		t.Errorf("%+v", got)
	}
	test := buildRequestOf(func(q *BuildRequest) { q.Purpose, q.Artifact = "test", nil; q.Steps[0].Report = "reports/**/*.xml" })
	createBuild(t, r, test)
	// The largest that is taken is also read again.
	large := buildRequestOf(func(q *BuildRequest) { q.Steps = []BuildStep{largeStep(86)} })
	createBuild(t, r, large)
	if build, err := f.runner(r.opts).BuildStatus(context.Background(), large.BuildID); err != nil || build.State != BuildWaitingSource {
		t.Errorf("%s %v", mustJSON(t, build), err)
	}
}

func TestBuildIDsAreNotTakenOver(t *testing.T) {
	r, _ := newFakeBuilds(t, nil)
	req := buildRequestOf(nil)
	createBuild(t, r, req)
	for name, tc := range map[string]struct {
		change func(*BuildRequest)
		code   string
	}{
		"owner":   {func(q *BuildRequest) { q.Owner = "owner-two" }, "PERMISSION_DENIED"},
		"scope":   {func(q *BuildRequest) { q.Scope = "session-two" }, "PERMISSION_DENIED"},
		"service": {func(q *BuildRequest) { q.ServiceID = "service-two" }, "PERMISSION_DENIED"},
		"source":  {func(q *BuildRequest) { q.SourceDigest = strings.Repeat("0", 64) }, "IDEMPOTENCY_CONFLICT"},
		"steps":   {func(q *BuildRequest) { q.Steps = []BuildStep{{Toolchain: "go", Argv: []string{"go", "vet"}}} }, "IDEMPOTENCY_CONFLICT"},
		"limits":  {func(q *BuildRequest) { q.Limits.Seconds = 5 }, "IDEMPOTENCY_CONFLICT"},
	} {
		other := req
		tc.change(&other)
		_, err := r.CreateBuild(context.Background(), other)
		requireCode(t, err, tc.code)
		_ = name
	}
	// The defaults may be written out.
	same := req
	same.Limits = BuildLimits{CPUs: 2, MemoryMiB: 2048, Seconds: 600, DiskMiB: 4096}
	if _, err := r.CreateBuild(context.Background(), same); err != nil {
		t.Error(err)
	}
}

func TestBuildToolchainsComeFromTheRegistry(t *testing.T) {
	second := strings.NewReplacer(`"17"`, `"21"`, javaBuildImage, registryJava21, registryJavaImage, registryJava21).Replace(javaBuildEntry)
	older := strings.NewReplacer(`"24"`, `"22"`, nodeBuildImage, "sha256:2222222222222222222222222222222222222222222222222222222222222222", `"supervisor_python"`, `"run_image":"sha256:7777777777777777777777777777777777777777777777777777777777777777","supervisor_python"`).Replace(nodeBuildEntry)
	none := `{"profile":"python-web","version":"3.11","run_image":"` + runnerTestImage + `","supervisor_python":"/usr/bin/python3","run_commands":["python3"]}`
	wrong := strings.Replace(goBuildEntry, `"default_start"`, `"arch":"amd64","default_start"`, 1)
	silent := `{"profile":"ruby-web","version":"3","build_image":"` + goBuildImage + `","run_image":"` + runnerTestImage + `","supervisor_python":"/usr/bin/python3","run_commands":["./run"]}`
	r, f := newFakeBuilds(t, nil, javaBuildEntry, second, older, nodeBuildEntry, none, wrong, silent)
	java21 := javaLabels()
	java21["io.pogo.web.version"] = "21"
	f.fakeDocker.mu.Lock()
	f.imageArch = map[string]string{goBuildImage: "arm64"}
	f.imageLabels[registryJava21], f.imageLabels[runnerTestImage] = java21, map[string]string{"io.pogo.web.profile": "python-web", "io.pogo.web.python": "/usr/bin/python3"}
	f.imageLabels["sha256:7777777777777777777777777777777777777777777777777777777777777777"] = map[string]string{"io.pogo.web.profile": "node-web", "io.pogo.web.python": "/usr/bin/python3", "io.pogo.web.node": "/usr/local/bin/node"}
	f.fakeDocker.mu.Unlock()
	f.imagesGone["sha256:2222222222222222222222222222222222222222222222222222222222222222"] = true
	use := func(profile, version string, toolchains ...string) (Build, error) {
		return r.CreateBuild(context.Background(), buildRequestOf(func(q *BuildRequest) {
			q.Profile, q.Version, q.Steps = profile, version, nil
			for _, name := range toolchains {
				q.Steps = append(q.Steps, BuildStep{Toolchain: name, Argv: []string{map[string]string{"java": "mvn", "node": "npm", "go": "go", "python": "pip", "ruby": "bundle"}[name]}})
			}
		}))
	}
	for _, tc := range []struct {
		profile, version string
		toolchains       []string
		want             map[string]string
	}{
		{"java-web", "17", []string{"java"}, map[string]string{"java": javaBuildImage}},
		{"java-web", "21", []string{"java"}, map[string]string{"java": registryJava21}},
		{"java-web", "", []string{"java"}, map[string]string{"java": javaBuildImage}}, // the first listed
		// Another language than the profile's: the first that can be used.
		{"java-web", "21", []string{"node", "java", "node"}, map[string]string{"java": registryJava21, "node": nodeBuildImage}},
		{"python-web", "3.11", []string{"node"}, map[string]string{"node": nodeBuildImage}},
	} {
		build, err := use(tc.profile, tc.version, tc.toolchains...)
		if err != nil || !maps.Equal(build.Toolchains, tc.want) {
			t.Errorf("%+v: %v %v", tc, build.Toolchains, err)
		}
	}
	for _, tc := range []struct {
		profile, version, toolchain, reason string
	}{
		{"node-web", "22", "node", "not present"},
		{"python-web", "3.11", "python", "no build image"},
		{"go-web", "1.26", "go", "built for arm64"},
		{"ruby-web", "3", "ruby", "no build_commands"},
		{"node-web", "24", "node", "no run image"}, // builds for others, but nothing could start it
	} {
		_, err := use(tc.profile, tc.version, tc.toolchain)
		requireCode(t, err, "PROFILE_UNAVAILABLE")
		if !strings.Contains(err.Error(), tc.reason) {
			t.Errorf("%+v: %v", tc, err)
		}
	}
	// The commands are named in the refusal.
	_, err := r.CreateBuild(context.Background(), buildRequestOf(func(q *BuildRequest) {
		q.Profile, q.Version, q.Steps = "java-web", "17", []BuildStep{{Toolchain: "java", Argv: []string{"gradle"}}}
	}))
	requireCode(t, err, "PROFILE_UNAVAILABLE")
	if !strings.Contains(err.Error(), "mvn") {
		t.Error(err)
	}
}

func TestBuildEnvironmentNamesNoSecretAndNoOtherHost(t *testing.T) {
	for _, toolchain := range []string{"go", "java", "node", "python", "anything"} {
		for _, dependencies := range []bool{false, true} {
			for _, proxy := range []bool{false, true} {
				env := buildEnv(BuildStep{Toolchain: toolchain, Argv: []string{"x"}}, 0, dependencies, proxy)
				if !slices.IsSorted(env) || !slices.Contains(env, "HOME=/tmp") {
					t.Errorf("%s: %v", toolchain, env)
				}
				for _, e := range env {
					name, value, _ := strings.Cut(strings.ToLower(e), "=")
					for _, word := range []string{"token", "secret", "passw", "credential", "api_key", "auth", "cookie", "session", "key"} {
						if strings.Contains(name, word) {
							t.Errorf("%s: %s", toolchain, e)
						}
					}
					if strings.Contains(strings.ReplaceAll(value, "http://pogo-deps:8090/", ""), "http") || strings.Contains(value, "pogo-deps") && !proxy || strings.Contains(value, "/deps") != (dependencies && toolchain == "java" && strings.HasPrefix(e, "MAVEN_ARGS")) {
						t.Errorf("%s: %s", toolchain, e)
					}
				}
			}
		}
	}
}

func TestBuildEnvironmentOfEachToolchain(t *testing.T) {
	for toolchain, want := range map[string]string{
		"go":     "CGO_ENABLED=0 GOCACHE=/cache/go-build GOFLAGS=-buildvcs=false GOMODCACHE=/cache/go-mod GOPATH=/cache/go GOPROXY=off GOTOOLCHAIN=local HOME=/tmp LANG=C.UTF-8 TMPDIR=/tmp",
		"java":   "HOME=/tmp LANG=C.UTF-8 MAVEN_ARGS=-o -Dmaven.repo.local=/cache/m2 -Dstyle.color=never MAVEN_CONFIG= TMPDIR=/tmp",
		"node":   "HOME=/tmp LANG=C.UTF-8 TMPDIR=/tmp npm_config_audit=false npm_config_cache=/cache/npm npm_config_fund=false npm_config_offline=true npm_config_update_notifier=false",
		"python": "HOME=/tmp LANG=C.UTF-8 PIP_BREAK_SYSTEM_PACKAGES=1 PIP_CACHE_DIR=/cache/pip PIP_DISABLE_PIP_VERSION_CHECK=1 PIP_NO_INDEX=1 PYTHONDONTWRITEBYTECODE=1 TMPDIR=/tmp",
		"other":  "HOME=/tmp LANG=C.UTF-8 TMPDIR=/tmp",
	} {
		if got := strings.Join(buildEnv(BuildStep{Toolchain: toolchain, Argv: []string{"pnpm"}}, 0, false, false), " "); got != want {
			t.Errorf("%s: %s", toolchain, got)
		}
	}
}

func TestBuildStopsAtTheStepThatFails(t *testing.T) {
	r, f := newFakeBuilds(t, nil)
	f.step = func(c *fakeBuildContainer) int {
		if strings.HasSuffix(c.name, "-s1") {
			c.print("main.go:4:19: cannot use\n")
			return 2
		}
		return 0
	}
	req := buildRequestOf(func(q *BuildRequest) {
		q.Steps = []BuildStep{{Toolchain: "go", Argv: []string{"go", "generate"}}, {Toolchain: "go", Argv: []string{"go", "build"}}, {Toolchain: "go", Argv: []string{"go", "vet"}}}
	})
	build := buildNow(t, r, req)
	if build.State != BuildFailed || build.Artifact != nil || build.Step != 1 || build.Error.Code != "BUILD_FAILED" || build.Error.Retryable || mustJSON(t, build.Error.Details) != `{"exit_code":2,"reason":"step","step":1}` {
		t.Fatalf("%s", mustJSON(t, build))
	}
	if got := []string{build.Steps[0].State, build.Steps[1].State, build.Steps[2].State}; !slices.Equal(got, []string{BuildSucceeded, BuildFailed, BuildQueued}) || build.Steps[1].ExitCode != 2 || !build.Steps[2].StartedAt.IsZero() {
		t.Fatalf("%+v", build.Steps)
	}
	if log := buildLogText(t, r, req, 1); log != "main.go:4:19: cannot use\npogo: step 2 ended with exit code 2\n" {
		t.Fatalf("%q", log)
	}
	page, err := r.BuildLogs(context.Background(), req.BuildID, 2, "", 0)
	if err != nil || page.Text != "" || !page.EOF {
		t.Fatalf("%+v %v", page, err)
	}
	for _, step := range []int{-1, 3} {
		_, err := r.BuildLogs(context.Background(), req.BuildID, step, "", 0)
		requireCode(t, err, "INVALID_ARGUMENT")
	}
	_, err = r.BuildLogs(context.Background(), req.BuildID, 1, page.NextCursor, 0)
	requireCode(t, err, "INVALID_LOG_CURSOR")
	_, err = r.BuildLogs(context.Background(), req.BuildID, 0, "", maxLogPage+1)
	requireCode(t, err, "INVALID_LOG_CURSOR")
	_, err = r.BuildLogs(context.Background(), "bld_unknown", 0, "", 0)
	requireCode(t, err, "BUILD_NOT_FOUND")
	soon(t, "cleaned up", func() bool {
		containers, volumes := f.present()
		return len(containers) == 0 && slices.Equal(volumes, []string{r.cacheVolume(req)})
	})
	// A build that failed is not reused.
	if next := createBuild(t, r, buildRequestOf(func(q *BuildRequest) { q.Steps = req.Steps })); next.State != BuildWaitingSource {
		t.Fatalf("%s", mustJSON(t, next))
	}
}

func TestBuildSaysWhichLimitItExceeded(t *testing.T) {
	blocked := func(c *fakeBuildContainer) int { c.print("working\n"); <-c.killed; return 137 }
	for name, tc := range map[string]struct {
		limits  BuildLimits
		step    func(*fakeBuildContainer) int
		watch   func(*fakeBuildContainer)
		state   string
		code    string
		details string
		log     string
	}{
		"time": {BuildLimits{Seconds: 1}, blocked, nil, BuildTimedOut, "BUILD_TIMEOUT", `{"limit":"time","seconds":1,"step":0}`, "more than the 1 seconds"},
		"memory": {BuildLimits{MemoryMiB: 768}, func(c *fakeBuildContainer) int {
			c.update(func() { c.oom = true })
			return 1
		}, nil, BuildFailed, "BUILD_LIMIT_EXCEEDED", `{"limit":"memory","memory_mib":768,"step":0}`, "more than the 768 MiB of memory"},
		"memory, reported late": {BuildLimits{MemoryMiB: 768}, func(c *fakeBuildContainer) int {
			c.update(func() {
				looked := 0
				c.f.refuse = func(method, endpoint string) int {
					if method == "GET" && strings.HasSuffix(endpoint, "/"+c.name+"/json") {
						looked++
						c.oom = looked > 2
					}
					return 0
				}
			})
			return 137
		}, nil, BuildFailed, "BUILD_LIMIT_EXCEEDED", `{"limit":"memory","memory_mib":768,"step":0}`, "memory"},
		"disk": {BuildLimits{DiskMiB: 512}, blocked, func(c *fakeBuildContainer) {
			c.print("%s%s", readingLine(1, 100<<20, 0, 900<<20, 1<<40), readingLine(2, 300<<20, 100<<20, 1100<<20, 1<<40))
			<-c.killed
		}, BuildFailed, "BUILD_LIMIT_EXCEEDED", `{"disk_mib":512,"limit":"disk","step":0,"used_mib":600}`, "more than the 512 MiB of disk"},
		"disk, at the very end": {BuildLimits{DiskMiB: 512}, func(c *fakeBuildContainer) int {
			time.Sleep(50 * time.Millisecond)
			c.print("No space left\n")
			return 1
		}, func(c *fakeBuildContainer) {
			c.print("%s", readingLine(1, 300<<20, 0, 0, 1<<40))
			// The next one may have begun before the step ended.
			time.Sleep(700 * time.Millisecond)
			c.print("%s", readingLine(2, 400<<20, 0, 0, 1<<40))
			time.Sleep(100 * time.Millisecond)
			c.print("%s", readingLine(3, 513<<20, 0, 0, 1<<40))
			<-c.killed
		}, BuildFailed, "BUILD_LIMIT_EXCEEDED", `{"disk_mib":512,"limit":"disk","step":0,"used_mib":513}`, "disk"},
		"the machine's disk": {BuildLimits{DiskMiB: 512}, blocked, func(c *fakeBuildContainer) {
			c.print("%s", readingLine(1, 1<<20, 0, 0, 100<<20))
			<-c.killed
		}, BuildFailed, "BUILD_LIMIT_EXCEEDED", `{"disk_mib":512,"limit":"disk","step":0,"used_mib":1}`, "disk of this machine"},
		"a tree that cannot be measured": {BuildLimits{DiskMiB: 512}, blocked, func(c *fakeBuildContainer) {
			c.print("%s{\"deep\":true}\n", readingLine(1, 1<<20, 0, 0, 1<<40))
			<-c.killed
		}, BuildFailed, "BUILD_LIMIT_EXCEEDED", `{"disk_mib":512,"limit":"disk","step":0,"used_mib":1}`, "nested deeper"},
		"none of them": {BuildLimits{DiskMiB: 512}, func(c *fakeBuildContainer) int { return 1 }, nil, BuildFailed, "BUILD_FAILED", `{"exit_code":1,"reason":"step","step":0}`, "exit code 1"},
		"none of them, although a helper process was killed": {BuildLimits{DiskMiB: 512}, func(c *fakeBuildContainer) int {
			c.update(func() { c.oom = true })
			return 0
		}, nil, BuildSucceeded, "", "", ""},
	} {
		t.Run(name, func(t *testing.T) {
			r, f := newFakeBuilds(t, nil)
			f.step = tc.step
			if tc.watch != nil {
				f.watch = tc.watch
			}
			req := buildRequestOf(func(q *BuildRequest) { q.Limits = tc.limits })
			build := buildNow(t, r, req)
			if build.State != tc.state || build.Steps[0].State != tc.state {
				t.Fatalf("%s", mustJSON(t, build))
			}
			if tc.code == "" {
				return
			}
			if build.Error.Code != tc.code || mustJSON(t, build.Error.Details) != tc.details || build.Error.Retryable {
				t.Fatalf("%s", mustJSON(t, build.Error))
			}
			if log := buildLogText(t, r, req, 0); !strings.Contains(log, "pogo: ") || !strings.Contains(log, tc.log) || !strings.Contains(build.Error.Message, tc.log) {
				t.Errorf("%q %q", log, build.Error.Message)
			}
			if containers, _ := f.present(); len(containers) != 0 {
				t.Errorf("left %v", containers)
			}
		})
	}
}

func TestBuildStepThatCannotStart(t *testing.T) {
	for name, tc := range map[string]struct {
		prepare func(*fakeBuilds)
		change  func(*BuildRequest)
		code    string
		message string
	}{
		"no such program": {func(f *fakeBuilds) {
			f.startError = `failed to create task for container: OCI runtime create failed: runc create failed: unable to start container process: error during container init: exec: "go": executable file not found in $PATH`
		}, nil, "BUILD_FAILED", `"go": executable file not found in $PATH`},
		"no such directory": {nil, func(q *BuildRequest) { q.Steps[0].Workdir = "nowhere" }, "BUILD_FAILED", "no directory nowhere"},
		"a file":            {func(f *fakeBuilds) { f.paths["/src/sub"] = "file" }, func(q *BuildRequest) { q.Steps[0].Workdir = "sub" }, "BUILD_FAILED", "no directory sub"},
		"a link":            {func(f *fakeBuilds) { f.paths["/src/sub"] = "link" }, func(q *BuildRequest) { q.Steps[0].Workdir = "sub" }, "BUILD_FAILED", "no directory sub"},
		"no image any more": {nil, nil, "PROFILE_UNAVAILABLE", "go toolchain"},
	} {
		t.Run(name, func(t *testing.T) {
			r, f := newFakeBuilds(t, nil)
			if tc.prepare != nil {
				tc.prepare(f)
			}
			req := buildRequestOf(tc.change)
			createBuild(t, r, req)
			if tc.code == "PROFILE_UNAVAILABLE" {
				f.mu.Lock()
				f.imagesGone[goBuildImage] = true
				f.mu.Unlock()
			}
			sendSource(t, r, req)
			build := buildIs(t, r, req)
			if build.State != BuildFailed || build.Error.Code != tc.code || !strings.Contains(build.Error.Message, tc.message) || strings.Contains(build.Error.Message, "OCI") || build.Error.Details["step"] != 0 {
				t.Fatalf("%s", mustJSON(t, build))
			}
			if tc.code == "BUILD_FAILED" && (build.Steps[0].ExitCode != 127 || !strings.Contains(buildLogText(t, r, req, 0), tc.message)) {
				t.Fatalf("%+v %q", build.Steps[0], buildLogText(t, r, req, 0))
			}
		})
	}
	r, f := newFakeBuilds(t, nil)
	f.paths["/src/sub/dir"] = "dir"
	if build := buildNow(t, r, buildRequestOf(func(q *BuildRequest) { q.Steps[0].Workdir = "./sub/dir/" })); build.State != BuildSucceeded {
		t.Fatalf("%s", mustJSON(t, build))
	}
}

// Trouble with Docker is not the project's, and can be tried again.
func TestBuildThatCannotBeCarriedOut(t *testing.T) {
	for name, prepare := range map[string]func(f *fakeBuilds){
		"no watcher": func(f *fakeBuilds) {
			f.refuse = func(method, endpoint string) int {
				if strings.HasSuffix(endpoint, "-watch/start") {
					return 500
				}
				return 0
			}
		},
		"the watcher ends": func(f *fakeBuilds) {
			f.watch = func(c *fakeBuildContainer) { c.print("%s", readingLine(1, 0, 0, 0, 1<<40)) }
			f.step = func(c *fakeBuildContainer) int { <-c.killed; return 137 }
		},
		"the watcher says nothing sensible": func(f *fakeBuilds) {
			f.watch = func(c *fakeBuildContainer) { c.print("Traceback\n"); <-c.killed }
			f.step = func(c *fakeBuildContainer) int { <-c.killed; return 137 }
		},
		"a step that Docker cannot start": func(f *fakeBuilds) {
			f.startError = "failed to create task for container: failed to set up container networking: no space left on device"
		},
		"no step": func(f *fakeBuilds) {
			f.refuse = func(method, endpoint string) int {
				if method == "GET" && strings.HasSuffix(endpoint, "-s0/json") {
					return 500
				}
				return 0
			}
		},
		"the collector fails": func(f *fakeBuilds) {
			f.collect = func(map[string]any) (int, any) { return 3, map[string]string{"exception": "MemoryError"} }
		},
		"the collector is odd": func(f *fakeBuilds) {
			f.collect = func(map[string]any) (int, any) { return 0, map[string]string{"digest": "../x"} }
		},
		"the collector is mute": func(f *fakeBuilds) { f.collect = func(map[string]any) (int, any) { return 0, nil } },
	} {
		t.Run(name, func(t *testing.T) {
			r, f := newFakeBuilds(t, nil)
			req := buildRequestOf(nil)
			createBuild(t, r, req)
			f.mu.Lock()
			prepare(f)
			f.mu.Unlock()
			sendSource(t, r, req)
			build := buildIs(t, r, req)
			if build.State != BuildFailed || build.Error.Code != "RUNNER_UNAVAILABLE" || !build.Error.Retryable || build.Artifact != nil {
				t.Fatalf("%s", mustJSON(t, build))
			}
			soon(t, "cleaned up", func() bool {
				containers, volumes := f.present()
				return len(containers) == 0 && len(volumes) == 1
			})
		})
	}
}

func TestBuildResultsThatAreNotWhatWasAskedFor(t *testing.T) {
	for name, tc := range map[string]struct {
		refusal map[string]any
		code    string
	}{
		"nothing matches": {map[string]any{"code": "ARTIFACT_INVALID", "message": "no file matches include: app", "details": map[string]any{}}, "ARTIFACT_INVALID"},
		"too large":       {map[string]any{"code": "BUILD_LIMIT_EXCEEDED", "message": "the build result is larger", "details": map[string]any{"limit": "disk"}}, "BUILD_LIMIT_EXCEEDED"},
	} {
		t.Run(name, func(t *testing.T) {
			r, f := newFakeBuilds(t, nil)
			f.collect = func(map[string]any) (int, any) { return 2, map[string]any{"error": tc.refusal} }
			req := buildRequestOf(nil)
			build := buildNow(t, r, req)
			if build.State != BuildFailed || build.Error.Code != tc.code || build.Error.Message != tc.refusal["message"] || build.Artifact != nil || build.Steps[0].State != BuildSucceeded {
				t.Fatalf("%s", mustJSON(t, build))
			}
			if log := buildLogText(t, r, req, 0); !strings.HasSuffix(log, "pogo: "+build.Error.Message+"\n") {
				t.Errorf("%q", log)
			}
			soon(t, "cleaned up", func() bool { _, volumes := f.present(); return slices.Equal(volumes, []string{r.cacheVolume(req)}) })
		})
	}
	r, f := newFakeBuilds(t, nil)
	var config map[string]any
	f.collect = func(c map[string]any) (int, any) {
		config = c
		out := collectedResult("a")
		out["left"], out["left_names"] = 7, []string{"a", "b"}
		return 0, out
	}
	req := buildRequestOf(func(q *BuildRequest) {
		q.Artifact = &ArtifactSpec{Include: []string{"app", "public/**"}, Entry: "a*"}
		q.Limits.DiskMiB = 64
	})
	if build := buildNow(t, r, req); build.State != BuildSucceeded {
		t.Fatalf("%s", mustJSON(t, build))
	}
	if got := mustJSON(t, config); got != `{"entry":"a*","include":["app","public/**"],"max_bytes":67108864,"max_depth":256,"max_files":100000,"result":"/out","source":"/src"}` {
		t.Errorf("%s", got)
	}
	if log := buildLogText(t, r, req, 0); !strings.HasSuffix(log, "pogo: kept 3 files, 1.2 MiB; left out 7 that are links or no files: a, b …\n") {
		t.Errorf("%q", log)
	}
}

func TestBuildReusesTheSameResult(t *testing.T) {
	r, f := newFakeBuilds(t, nil)
	first := buildRequestOf(nil)
	build := buildNow(t, r, first)
	f.mu.Lock()
	before := len(f.order)
	f.mu.Unlock()
	again := buildRequestOf(func(q *BuildRequest) { q.Limits.Seconds = 5 })
	reused := createBuild(t, r, again)
	if reused.State != BuildSucceeded || !reused.Reused || *reused.Artifact != *build.Artifact || mustJSON(t, reused.Steps) != mustJSON(t, build.Steps) || reused.Step != build.Step {
		t.Fatalf("%s", mustJSON(t, reused))
	}
	if buildLogText(t, r, again, 0) != buildLogText(t, r, first, 0) || buildLogText(t, r, again, 0) == "" {
		t.Error("the log is another")
	}
	f.mu.Lock()
	if len(f.order) != before {
		t.Errorf("did something: %v", f.order[before:])
	}
	f.mu.Unlock()
	_, err := r.PutBuildSource(context.Background(), again.BuildID, strings.NewReader(""))
	requireCode(t, err, "STALE_OPERATION")
	for name, change := range map[string]func(*BuildRequest){
		"owner":   func(q *BuildRequest) { q.Owner = "owner-two" },
		"scope":   func(q *BuildRequest) { q.Scope = "session-two" },
		"service": func(q *BuildRequest) { q.ServiceID = "service-two" },
		"source":  func(q *BuildRequest) { q.SourceDigest = strings.Repeat("0", 64) },
		"argv":    func(q *BuildRequest) { q.Steps[0].Argv = []string{"go", "build", "-o", "app", ".", "-x"} },
		"workdir": func(q *BuildRequest) { q.Steps[0].Workdir = "sub" },
		"more":    func(q *BuildRequest) { q.Steps = append(q.Steps, q.Steps[0]) },
		"include": func(q *BuildRequest) { q.Artifact.Include = []string{"app", "x"} },
		"entry":   func(q *BuildRequest) { q.Artifact.Entry = "ap?" },
		"a test":  func(q *BuildRequest) { q.Purpose = "test" },
		"toolchain": func(q *BuildRequest) {
			q.Profile, q.Version, q.Steps[0].Toolchain, q.Steps[0].Argv[0] = "java-web", "17", "java", "mvn"
		},
	} {
		if other := createBuild(t, r, buildRequestOf(change)); other.State != BuildWaitingSource || other.Reused {
			t.Errorf("another %s: %s", name, mustJSON(t, other))
		}
	}
	// Nor when the other has the same content, made in another way: what is
	// said of the build, and its output, are still the first one's.
	for _, change := range []func(*BuildRequest){func(q *BuildRequest) { q.Owner = "owner-three" }, func(q *BuildRequest) { q.Scope = "session-three" }, func(q *BuildRequest) { q.ServiceID = "service-three" }} {
		if made := buildNow(t, r, buildRequestOf(func(q *BuildRequest) { change(q); q.Steps[0].Argv = []string{"go", "build", "-v"} })); made.Artifact.Digest != build.Artifact.Digest {
			t.Fatalf("fixture: %s", mustJSON(t, made))
		}
		if other := createBuild(t, r, buildRequestOf(change)); other.State != BuildWaitingSource {
			t.Errorf("%s", mustJSON(t, other))
		}
	}
	// The same tag, another image.
	moved := strings.Replace(goBuildEntry, goBuildImage, "sha256:6161616161616161616161616161616161616161616161616161616161616161", 1)
	options := r.opts
	options.ProfilesFile = writeRegistry(t, registryFile(moved))
	if other := createBuild(t, f.runner(options), buildRequestOf(nil)); other.State != BuildWaitingSource {
		t.Errorf("another image: %s", mustJSON(t, other))
	}
	// Not once the result is gone, however it went.
	volume := r.buildName(first.BuildID) + "-out"
	f.mu.Lock()
	labels := f.volumes[volume]
	delete(f.volumes, volume)
	f.mu.Unlock()
	if other := createBuild(t, r, buildRequestOf(nil)); other.State != BuildWaitingSource {
		t.Errorf("no volume: %s", mustJSON(t, other))
	}
	f.mu.Lock()
	foreign := maps.Clone(labels)
	foreign["pogo.web.owner"] = "foreign"
	f.volumes[volume] = foreign
	f.mu.Unlock()
	if other := createBuild(t, r, buildRequestOf(nil)); other.State != BuildWaitingSource {
		t.Errorf("another's volume: %s", mustJSON(t, other))
	}
	f.mu.Lock()
	f.volumes[volume] = labels
	f.mu.Unlock()
	if other := createBuild(t, r, buildRequestOf(nil)); !other.Reused {
		t.Errorf("it is there again: %s", mustJSON(t, other))
	}
	if err := r.DeleteArtifact(context.Background(), "owner-one", build.Artifact.Digest); err != nil {
		t.Fatal(err)
	}
	if other := createBuild(t, r, buildRequestOf(nil)); other.State != BuildWaitingSource {
		t.Errorf("deleted: %s", mustJSON(t, other))
	}
}

// Two builds of one owner with the same content need one volume between them.
func TestBuildKeepsTheSameContentOnce(t *testing.T) {
	r, f := newFakeBuilds(t, nil)
	first, second, other := buildRequestOf(nil), buildRequestOf(func(q *BuildRequest) { q.ServiceID = "service-two" }), buildRequestOf(func(q *BuildRequest) { q.Owner = "owner-two" })
	for _, req := range []BuildRequest{first, second, other} {
		if build := buildNow(t, r, req); build.State != BuildSucceeded || build.Reused || build.Artifact.Digest != digestID("a") {
			t.Fatalf("%s", mustJSON(t, build))
		}
	}
	results := func() []string {
		_, volumes := f.present()
		return slices.DeleteFunc(volumes, func(v string) bool { return !strings.HasSuffix(v, "-out") })
	}
	want := slices.Sorted(slices.Values([]string{r.buildName(first.BuildID) + "-out", r.buildName(other.BuildID) + "-out"}))
	soon(t, "only two volumes", func() bool { return slices.Equal(results(), want) })
	if err := r.DeleteArtifact(context.Background(), "owner-one", digestID("a")); err != nil {
		t.Fatal(err)
	}
	if got := results(); !slices.Equal(got, []string{r.buildName(other.BuildID) + "-out"}) {
		t.Fatalf("%v", got)
	}
	for range 2 { // none there is no error
		if err := r.DeleteArtifact(context.Background(), "owner-one", digestID("a")); err != nil {
			t.Fatal(err)
		}
	}
	for _, bad := range [][2]string{{"", digestID("a")}, {"owner-two", ""}, {"owner-two", "../../x"}} {
		requireCode(t, r.DeleteArtifact(context.Background(), bad[0], bad[1]), "INVALID_ARGUMENT")
	}
	// One that a start is copying from goes later.
	volume := r.buildName(other.BuildID) + "-out"
	f.mu.Lock()
	f.volumeInUse[volume] = true
	f.mu.Unlock()
	if err := r.DeleteArtifact(context.Background(), "owner-two", digestID("a")); err != nil {
		t.Fatal(err)
	}
	if _, err := r.findArtifact(context.Background(), "owner-two", digestID("a")); err == nil {
		t.Fatal("still found")
	}
	f.mu.Lock()
	f.volumeInUse[volume] = false
	f.mu.Unlock()
	if err := r.ReconcileBuilds(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := results(); len(got) != 0 {
		t.Fatalf("%v", got)
	}
}

func TestBuildsTakeTurns(t *testing.T) {
	r, f := newFakeBuilds(t, func(o *DockerRunnerOptions) { o.BuildConcurrency = 2 })
	var mu sync.Mutex
	release := map[string]chan struct{}{}
	f.step = func(c *fakeBuildContainer) int {
		mu.Lock()
		ch := release[c.labels[buildLabel]]
		mu.Unlock()
		select {
		case <-ch:
			return 0
		case <-c.killed:
			return 137
		}
	}
	send := func(service string) BuildRequest {
		req := buildRequestOf(func(q *BuildRequest) { q.ServiceID, q.SourceDigest = service, entriesDigest(builtSource...) })
		req.Artifact = &ArtifactSpec{Include: []string{"app" + req.BuildID}} // so that none is reused
		mu.Lock()
		release[req.BuildID] = make(chan struct{})
		mu.Unlock()
		createBuild(t, r, req)
		sendSource(t, r, req)
		return req
	}
	state := func(req BuildRequest) string {
		build, _ := r.BuildStatus(context.Background(), req.BuildID)
		return build.State
	}
	a, b, c, d, e := send("one"), send("one"), send("two"), send("three"), send("two")
	buildIs(t, r, a, BuildRunning)
	buildIs(t, r, c, BuildRunning)
	time.Sleep(30 * time.Millisecond)
	if state(b) != BuildQueued || state(d) != BuildQueued || state(e) != BuildQueued {
		t.Fatalf("%s %s %s", state(b), state(d), state(e))
	}
	// The same service waits for itself; another may go first.
	close(release[c.BuildID])
	buildIs(t, r, c)
	buildIs(t, r, d, BuildRunning)
	if state(b) != BuildQueued || state(e) != BuildQueued {
		t.Fatalf("%s %s", state(b), state(e))
	}
	if build, err := r.CancelBuild(context.Background(), e.BuildID); err != nil || build.State != BuildCancelled {
		t.Fatal(build.State, err)
	}
	close(release[a.BuildID])
	buildIs(t, r, a)
	buildIs(t, r, b, BuildRunning)
	close(release[b.BuildID])
	close(release[d.BuildID])
	buildIs(t, r, b)
	buildIs(t, r, d)
	first, _ := r.BuildStatus(context.Background(), a.BuildID)
	second, _ := r.BuildStatus(context.Background(), b.BuildID)
	if second.Steps[0].StartedAt.Before(first.Steps[0].FinishedAt) {
		t.Error("two builds of one service at the same time")
	}
	soon(t, "idle", func() bool {
		r.builds.mu.Lock()
		defer r.builds.mu.Unlock()
		return r.builds.active == 0 && len(r.builds.busy) == 0
	})
}

func TestBuildsThatWaitAreCounted(t *testing.T) {
	r, _ := newFakeBuilds(t, nil)
	for range maxPendingBuilds {
		createBuild(t, r, buildRequestOf(nil))
	}
	_, err := r.CreateBuild(context.Background(), buildRequestOf(nil))
	var typed *Error
	if !errors.As(err, &typed) || typed.Code != "RUNNER_CAPACITY" || !typed.Retryable {
		t.Fatal(err)
	}
	r.builds.mu.Lock()
	var one *buildJob
	for _, job := range r.builds.jobs {
		one = job
	}
	r.builds.mu.Unlock()
	if _, err := r.CancelBuild(context.Background(), one.Request.BuildID); err != nil {
		t.Fatal(err)
	}
	createBuild(t, r, buildRequestOf(nil))
}

func TestBuildIsCancelledWhereverItIs(t *testing.T) {
	blocked := make(chan struct{})
	for name, tc := range map[string]struct {
		prepare func(f *fakeBuilds)
		ready   func(f *fakeBuilds, name string) bool
		step    string
	}{
		"in a step": {func(f *fakeBuilds) {
			f.step = func(c *fakeBuildContainer) int { c.print("working\n"); <-c.killed; return 137 }
		}, func(f *fakeBuilds, name string) bool {
			c := f.container(name + "-s0")
			return c != nil && func() bool { defer c.lock()(); return len(c.log) > 0 }()
		}, BuildCancelled},
		"while its result is collected": {func(f *fakeBuilds) {
			f.collect = func(map[string]any) (int, any) { <-blocked; return 0, collectedResult("a") }
		}, func(f *fakeBuilds, name string) bool {
			c := f.container(name + "-help")
			return c != nil && c.argv()[3] == pythonCollect && func() bool { defer c.lock()(); return c.running }()
		}, BuildSucceeded},
	} {
		t.Run(name, func(t *testing.T) {
			r, f := newFakeBuilds(t, nil)
			tc.prepare(f)
			req := buildRequestOf(nil)
			createBuild(t, r, req)
			sendSource(t, r, req)
			soon(t, "there", func() bool { return tc.ready(f, r.buildName(req.BuildID)) })
			began := time.Now()
			build, err := r.CancelBuild(context.Background(), req.BuildID)
			if err != nil || build.State != BuildCancelled || build.Error != nil || build.Artifact != nil || build.Steps[0].State != tc.step {
				t.Fatalf("%s %v", mustJSON(t, build), err)
			}
			if took := time.Since(began); took > cancelConfirm*3/4 {
				t.Errorf("took %s", took)
			}
			if containers, _ := f.present(); len(containers) != 0 {
				t.Errorf("left %v", containers)
			}
			soon(t, "cleaned up", func() bool { _, volumes := f.present(); return len(volumes) == 1 })
			if again, err := r.CancelBuild(context.Background(), req.BuildID); err != nil || again.State != BuildCancelled {
				t.Errorf("%s %v", mustJSON(t, again), err)
			}
		})
	}
	close(blocked)
	r, _ := newFakeBuilds(t, nil)
	req := buildRequestOf(nil)
	createBuild(t, r, req)
	if build, err := r.CancelBuild(context.Background(), req.BuildID); err != nil || build.State != BuildCancelled || build.Steps[0].State != BuildQueued {
		t.Fatalf("%s %v", mustJSON(t, build), err)
	}
	_, err := r.CancelBuild(context.Background(), "bld_unknown")
	requireCode(t, err, "BUILD_NOT_FOUND")
}

// While one of its containers may still run a build is not over, and no other of
// its service begins.
func TestBuildIsNotOverBeforeItsContainersAreGone(t *testing.T) {
	r, f := newFakeBuilds(t, nil)
	req, next := buildRequestOf(nil), buildRequestOf(nil)
	refuse := func(step string, times int) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.refuse = func(method, endpoint string) int {
			if method == "DELETE" && strings.HasSuffix(strings.Split(endpoint, "?")[0], step) && f.here[step] && times != 0 {
				times--
				return 500
			}
			return 0
		}
	}
	step := r.buildName(req.BuildID) + "-s0"
	refuse(step, 3) // by the step, by the build, and by the build once more
	for _, q := range []BuildRequest{req, next} {
		createBuild(t, r, q)
		sendSource(t, r, q)
	}
	if build := buildIs(t, r, req); build.State != BuildSucceeded {
		t.Fatalf("%s", mustJSON(t, build))
	}
	if containers, _ := f.present(); slices.Contains(containers, step) {
		t.Errorf("%v", containers)
	}
	if build := buildIs(t, r, next); build.State != BuildSucceeded {
		t.Fatalf("%s", mustJSON(t, build))
	}
	f.mu.Lock()
	gone, began := slices.Index(f.order, "remove "+step), slices.Index(f.order, "create "+r.buildName(next.BuildID)+"-help")
	if gone < 0 || began < gone {
		t.Errorf("removed at %d, begun at %d: %v", gone, began, f.order)
	}
	f.mu.Unlock()
	// A runner that stops does not wait for what Docker does not do.
	req = buildRequestOf(func(q *BuildRequest) { q.ServiceID = "another" })
	refuse(r.buildName(req.BuildID)+"-s0", -1)
	createBuild(t, r, req)
	sendSource(t, r, req)
	soon(t, "tried", func() bool { build, _ := r.BuildStatus(context.Background(), req.BuildID); return build.Step == 1 })
	closing := time.Now()
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	if took := time.Since(closing); took > 30*time.Second {
		t.Errorf("took %s", took)
	}
	refuse("", 0)
}

// Cancelled after its result was found, but before anyone was told.
func TestBuildCancelledWhileItsResultIsKept(t *testing.T) {
	for _, shared := range []bool{false, true} {
		t.Run(fmt.Sprintf("shared %t", shared), func(t *testing.T) {
			r, f := newFakeBuilds(t, nil)
			if shared {
				buildNow(t, r, buildRequestOf(func(q *BuildRequest) { q.ServiceID = "before" }))
			}
			req := buildRequestOf(nil)
			held, cancelled := make(chan struct{}), make(chan struct{})
			f.mu.Lock()
			f.refuse = func(method, endpoint string) int {
				// Its watcher is removed when the steps are over and the result is
				// recorded, and before that only where there is none.
				if watch := r.buildName(req.BuildID) + "-watch"; method == "DELETE" && strings.HasSuffix(strings.Split(endpoint, "?")[0], watch) && f.here[watch] {
					f.refuse = nil
					f.mu.Unlock()
					close(held)
					<-cancelled
					f.mu.Lock()
				}
				return 0
			}
			f.mu.Unlock()
			createBuild(t, r, req)
			sendSource(t, r, req)
			<-held
			// It is told before the one who cancels it is answered.
			r.builds.mu.Lock()
			job := r.builds.jobs[req.BuildID]
			stop := job.stop
			job.stop = func(cause error) { stop(cause); close(cancelled) }
			r.builds.mu.Unlock()
			build, err := r.CancelBuild(context.Background(), req.BuildID)
			if err != nil || build.State != BuildCancelled || build.Artifact != nil || build.Error != nil {
				t.Fatalf("%s %v", mustJSON(t, build), err)
			}
			_, err = r.findArtifact(context.Background(), "owner-one", digestID("a"))
			if (err == nil) != shared {
				t.Errorf("the result is there: %v", err)
			}
			soon(t, "cleaned up", func() bool {
				_, volumes := f.present()
				return !slices.Contains(volumes, r.buildName(req.BuildID)+"-out")
			})
		})
	}
}

func TestTestRunsHandBackTheirReports(t *testing.T) {
	for _, failing := range []bool{false, true} {
		t.Run(fmt.Sprintf("failing %t", failing), func(t *testing.T) {
			r, f := newFakeBuilds(t, nil)
			f.paths["/src/frontend"] = "dir"
			f.step = func(c *fakeBuildContainer) int {
				if failing && strings.HasSuffix(c.name, "-s1") {
					return 1
				}
				return 0
			}
			var config map[string]any
			f.reports = func(c map[string]any) (map[string]string, any) {
				config = c
				return map[string]string{"0/reports/junit.xml": "<f/>", "1/target/TEST-a.xml": "<a/>", "1/target/TEST-b.xml": "<b/>", "x/y": "no", "stray": "no"}, map[string]any{"files": 3, "left": 2}
			}
			req := buildRequestOf(func(q *BuildRequest) {
				q.Purpose, q.Profile, q.Version = "test", "java-web", "17"
				q.Steps = []BuildStep{{Toolchain: "node", Workdir: "frontend", Argv: []string{"npm", "test"}, Report: "reports/*.xml"}, {Toolchain: "java", Argv: []string{"mvn", "test"}, Report: "target/*.xml"}, {Toolchain: "java", Argv: []string{"mvn", "verify"}, Report: "other/*.xml"}}
			})
			build := buildNow(t, r, req)
			want := BuildSucceeded
			if failing {
				want = BuildFailed
			}
			if build.State != want || build.Artifact != nil || build.Reused {
				t.Fatalf("%s", mustJSON(t, build))
			}
			reports, err := r.BuildReports(context.Background(), req.BuildID)
			if err != nil {
				t.Fatal(err)
			}
			slices.SortFunc(reports, func(a, b ReportFile) int { return strings.Compare(a.Name, b.Name) })
			if got := mustJSON(t, reports); got != mustJSON(t, []ReportFile{{0, "reports/junit.xml", []byte("<f/>")}, {1, "target/TEST-a.xml", []byte("<a/>")}, {1, "target/TEST-b.xml", []byte("<b/>")}}) {
				t.Fatalf("%s", got)
			}
			steps := mustJSON(t, config["steps"])
			if !strings.Contains(steps, `{"report":"reports/*.xml","step":0,"workdir":"frontend"},{"report":"target/*.xml","step":1,"workdir":""}`) || strings.Contains(steps, "other") == failing || config["max_bytes"] != float64(5<<20) {
				t.Errorf("%v", config)
			}
			last := map[bool]int{false: 2, true: 1}[failing]
			if log := buildLogText(t, r, req, last); !strings.HasSuffix(log, "pogo: 2 report files were left out; together they may have 5 MiB\n") {
				t.Errorf("%q", log)
			}
			soon(t, "cleaned up", func() bool { _, volumes := f.present(); return slices.Equal(volumes, []string{r.cacheVolume(req)}) })
			// Run again it is run again.
			if again := createBuild(t, r, buildRequestOf(func(q *BuildRequest) { q.Purpose, q.Profile, q.Version, q.Steps = "test", "java-web", "17", req.Steps })); again.State != BuildWaitingSource {
				t.Errorf("%s", mustJSON(t, again))
			}
		})
	}
	// Reports that cannot be had do not change how it went.
	r, f := newFakeBuilds(t, nil)
	f.refuse = func(method, endpoint string) int {
		if method == "GET" && strings.HasSuffix(endpoint, "/archive") {
			return 500
		}
		return 0
	}
	req := buildRequestOf(func(q *BuildRequest) { q.Purpose = "test"; q.Steps[0].Report = "*.xml" })
	if build := buildNow(t, r, req); build.State != BuildSucceeded {
		t.Fatalf("%s", mustJSON(t, build))
	}
	if reports, err := r.BuildReports(context.Background(), req.BuildID); err != nil || reports == nil || len(reports) != 0 {
		t.Fatalf("%v %v", reports, err)
	}
	if log := buildLogText(t, r, req, 0); !strings.Contains(log, "pogo: the report files could not be kept") {
		t.Errorf("%q", log)
	}
	_, err := r.BuildReports(context.Background(), "bld_unknown")
	requireCode(t, err, "BUILD_NOT_FOUND")
}

func TestReportsAreBounded(t *testing.T) {
	archive := func(entries ...tarEntry) *bytes.Reader { return bytes.NewReader(entriesTar(t, entries...)) }
	large := tarFile("out/0/a.xml", strings.Repeat("x", maxReportBytes))
	if reports, err := readReports(archive(large)); err != nil || len(reports) != 1 || len(reports[0].Data) != maxReportBytes {
		t.Fatal(len(reports), err)
	}
	if _, err := readReports(archive(large, tarFile("out/0/b.xml", "x"))); err == nil {
		t.Fatal("more than was to be copied")
	}
	var many []tarEntry
	for i := range maxReportFiles + 1 {
		many = append(many, tarFile(fmt.Sprintf("out/0/%d.xml", i), ""))
	}
	if _, err := readReports(archive(many[1:]...)); err != nil {
		t.Fatal(err)
	}
	if _, err := readReports(archive(many...)); err == nil {
		t.Fatal("more files than were to be copied")
	}
	name := strings.Repeat("n", maxReportName)
	reports, err := readReports(archive(tarFile("out/0/"+name, "x"), tarFile("out/1/m"+name, "x")))
	if err != nil || len(reports) != 1 || reports[0].Name != name {
		t.Fatalf("%+v %v", reports, err)
	}
	reports, err = readReports(archive(tarFile("out/0/caf\xe9.xml", "x"), tarEntry{name: "out/0/link", kind: tar.TypeSymlink, link: "/etc/passwd"}, tarFile("out/20/x", "x"), tarFile("out/-1/x", "x"), tarFile("out/0", "x"), tarFile("out/1/../../x", "x"), tarFile("out/2/a/b", "x")))
	if err != nil || len(reports) != 1 || reports[0].Step != 2 || reports[0].Name != "a/b" {
		t.Fatalf("%+v %v", reports, err)
	}
}

// A service of which no build was remembered is built again at that moment.
func TestBuildWaitsForItsOldCacheToBeRemoved(t *testing.T) {
	r, f := newFakeBuilds(t, nil)
	req, during := buildRequestOf(nil), make(chan string, 1)
	cache := r.cacheVolume(req)
	f.mu.Lock()
	f.volumes[cache] = r.cacheLabels(req)
	f.refuse = func(method, endpoint string) int {
		if method == "DELETE" && strings.HasSuffix(endpoint, "/volumes/"+cache) {
			f.refuse = nil
			f.mu.Unlock()
			_, err := r.CreateBuild(context.Background(), req)
			if err == nil {
				_, err = r.PutBuildSource(context.Background(), req.BuildID, bytes.NewReader(entriesTar(t, builtSource...)))
			}
			time.Sleep(50 * time.Millisecond)
			build, _ := r.BuildStatus(context.Background(), req.BuildID)
			during <- fmt.Sprint(build.State, err)
			f.mu.Lock()
		}
		return 0
	}
	f.mu.Unlock()
	if err := r.sweepCaches(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := <-during; got != fmt.Sprint(BuildQueued, nil) {
		t.Errorf("while its cache was removed: %s", got)
	}
	if build := buildIs(t, r, req); build.State != BuildSucceeded {
		t.Fatalf("%s", mustJSON(t, build))
	}
	if _, volumes := f.present(); !slices.Contains(volumes, cache) {
		t.Errorf("%v", volumes)
	}
	// Nor is the cache of a build that runs removed, whoever remembers it.
	f.step = func(c *fakeBuildContainer) int {
		r.builds.mu.Lock()
		job := r.builds.jobs[c.labels[buildLabel]]
		delete(r.builds.jobs, c.labels[buildLabel])
		r.builds.mu.Unlock()
		if err := r.sweepCaches(context.Background()); err != nil {
			t.Error(err)
		}
		r.builds.mu.Lock()
		r.builds.jobs[c.labels[buildLabel]] = job
		r.builds.mu.Unlock()
		return 0
	}
	r.builds.mu.Lock()
	clear(r.builds.jobs)
	r.builds.mu.Unlock()
	again := buildRequestOf(nil)
	createBuild(t, r, again)
	// While its step runs nobody remembers it, so it is not asked for by its ID.
	r.builds.mu.Lock()
	over := r.builds.jobs[again.BuildID].over
	r.builds.mu.Unlock()
	sendSource(t, r, again)
	select {
	case <-over:
	case <-time.After(time.Minute):
		t.Fatal("not over")
	}
	if build := buildIs(t, r, again); build.State != BuildSucceeded {
		t.Fatalf("%s", mustJSON(t, build))
	}
	if _, volumes := f.present(); !slices.Contains(volumes, cache) {
		t.Errorf("%v", volumes)
	}
}

// What the collector copies is room on the same disk.
func TestBuildResultLeavesRoomOnTheDisk(t *testing.T) {
	r, f := newFakeBuilds(t, nil)
	collecting, blocked := make(chan struct{}), make(chan struct{})
	defer close(blocked)
	f.watch = func(c *fakeBuildContainer) {
		c.print("%s", readingLine(1, 1<<20, 0, 0, 1<<40))
		<-collecting
		c.print("%s", readingLine(2, 1<<20, 0, 0, 100<<20))
		<-c.killed
	}
	f.collect = func(map[string]any) (int, any) {
		close(collecting)
		<-blocked
		return 0, collectedResult("a")
	}
	req := buildRequestOf(nil)
	began := time.Now()
	build := buildNow(t, r, req)
	if build.State != BuildFailed || build.Error == nil || build.Error.Code != "BUILD_LIMIT_EXCEEDED" || build.Error.Details["limit"] != "disk" || build.Error.Details["disk_mib"] == nil || !strings.Contains(build.Error.Message, "only 100 MiB left") || build.Artifact != nil {
		t.Fatalf("%s", mustJSON(t, build))
	}
	if took := time.Since(began); took > 15*time.Second {
		t.Errorf("took %s", took)
	}
	if log := buildLogText(t, r, req, len(build.Steps)-1); !strings.Contains(log, "pogo: the disk of this machine has only 100 MiB left") {
		t.Errorf("%q", log)
	}
	soon(t, "cleaned up", func() bool { _, volumes := f.present(); return len(volumes) == 1 })
}

func TestBuildCacheIsEmptiedWhenItGrowsTooLarge(t *testing.T) {
	for _, size := range []int64{100 << 20, 101 << 20} {
		r, f := newFakeBuilds(t, func(o *DockerRunnerOptions) { o.BuildCacheMiB = 100 })
		f.watch = func(c *fakeBuildContainer) { c.print("%s", readingLine(1, 0, 0, size, 1<<40)); <-c.killed }
		f.step = func(c *fakeBuildContainer) int { time.Sleep(30 * time.Millisecond); return 0 }
		req := buildRequestOf(nil)
		if build := buildNow(t, r, req); build.State != BuildSucceeded {
			t.Fatalf("%s", mustJSON(t, build))
		}
		soon(t, "idle", func() bool { r.builds.mu.Lock(); defer r.builds.mu.Unlock(); return r.builds.active == 0 })
		_, volumes := f.present()
		if kept := slices.Contains(volumes, r.cacheVolume(req)); kept != (size == 100<<20) {
			t.Errorf("%d MiB: kept %t", size>>20, kept)
		}
	}
}

// A build that waits for one that empties their cache gets it as it needs it.
func TestBuildCacheIsMadeAgainForTheNextBuild(t *testing.T) {
	r, f := newFakeBuilds(t, func(o *DockerRunnerOptions) { o.BuildCacheMiB = 100 })
	f.watch = func(c *fakeBuildContainer) { c.print("%s", readingLine(1, 0, 0, 200<<20, 1<<40)); <-c.killed }
	hold := make(chan struct{})
	var missing []string
	f.step = func(c *fakeBuildContainer) int {
		f.mu.Lock()
		for _, m := range c.host()["Mounts"].([]any) {
			if source := m.(map[string]any)["Source"].(string); f.volumes[source] == nil {
				missing = append(missing, source)
			}
		}
		f.mu.Unlock()
		<-hold
		return 0
	}
	first, second := buildRequestOf(nil), buildRequestOf(func(q *BuildRequest) { q.Artifact.Include = []string{"x"} })
	for _, req := range []BuildRequest{first, second} {
		createBuild(t, r, req)
		sendSource(t, r, req)
	}
	buildIs(t, r, first, BuildRunning)
	close(hold)
	if a, b := buildIs(t, r, first), buildIs(t, r, second); a.State != BuildSucceeded || b.State != BuildSucceeded {
		t.Fatalf("%s %s", mustJSON(t, a), mustJSON(t, b))
	}
	if len(missing) != 0 {
		t.Errorf("a step began without %v", missing)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	made := 0
	for _, event := range f.order {
		if event == "make volume "+r.cacheVolume(first) {
			made++
		}
	}
	owned := 0
	for _, c := range f.ever {
		if c.argv()[3] == pythonOwnVolumes && strings.Contains(mustJSON(t, c.host()["Mounts"]), r.cacheVolume(first)) {
			owned++
		}
	}
	if made != 2 || owned != 2 {
		t.Errorf("made %d times, given to the build %d times: %v", made, owned, f.order)
	}
}

func TestBuildsNeedTheDependenciesTheyArePromised(t *testing.T) {
	r, f := newFakeBuilds(t, func(o *DockerRunnerOptions) { o.DependenciesVolume = "site-dependencies" })
	_, err := r.CreateBuild(context.Background(), buildRequestOf(nil))
	requireCode(t, err, "PROFILE_UNAVAILABLE")
	capabilities, err := r.Capabilities(context.Background())
	if err != nil || capabilities.Profiles[0].Build || !capabilities.Profiles[0].Run || !strings.Contains(capabilities.Profiles[0].Reason, "site-dependencies") {
		t.Fatalf("%+v %v", capabilities, err)
	}
	f.mu.Lock()
	f.volumes["site-dependencies"] = map[string]string{}
	f.mu.Unlock()
	createBuild(t, r, buildRequestOf(nil))
	if capabilities, err = r.Capabilities(context.Background()); err != nil || !capabilities.Profiles[0].Build || capabilities.Profiles[0].Reason != "" {
		t.Fatalf("%+v %v", capabilities, err)
	}
}

func TestBuildOptionsAreChecked(t *testing.T) {
	var options DockerRunnerOptions
	if err := normalizeBuildOptions(&options); err != nil {
		t.Fatal(err)
	}
	if options.BuildConcurrency != 2 || options.BuildLimits != (BuildLimits{CPUs: 2, MemoryMiB: 2048, Seconds: 600, DiskMiB: 4096}) || options.BuildSourceMiB != 200 || options.BuildSourceFiles != 20000 || options.BuildCacheMiB != 4096 {
		t.Fatalf("%+v", options)
	}
	for name, change := range map[string]func(*DockerRunnerOptions){
		"concurrency":  func(o *DockerRunnerOptions) { o.BuildConcurrency = -1 },
		"memory":       func(o *DockerRunnerOptions) { o.BuildLimits.MemoryMiB = 1 },
		"time":         func(o *DockerRunnerOptions) { o.BuildLimits.Seconds = -5 },
		"source":       func(o *DockerRunnerOptions) { o.BuildSourceMiB = -1 },
		"files":        func(o *DockerRunnerOptions) { o.BuildSourceFiles = -1 },
		"cache":        func(o *DockerRunnerOptions) { o.BuildCacheMiB = 1 },
		"dependencies": func(o *DockerRunnerOptions) { o.DependenciesVolume = "/etc" },
	} {
		var options DockerRunnerOptions
		change(&options)
		requireCode(t, normalizeBuildOptions(&options), "INVALID_RUNNER_CONFIG")
		_ = name
	}
}

func TestCapabilitiesReportWhatCanBeBuilt(t *testing.T) {
	noImage := strings.Replace(goBuildEntry, `"build_image":"`+goBuildImage+`",`, "", 1)
	noImage = strings.Replace(noImage, "1.26", "1.25", 1)
	r, f := newFakeBuilds(t, func(o *DockerRunnerOptions) { o.BuildLimits.MemoryMiB = 4096 }, goBuildEntry, javaBuildEntry, nodeBuildEntry, noImage)
	f.imagesGone[javaBuildImage] = true
	capabilities, err := r.Capabilities(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !capabilities.Has(FeatureBuild) || !capabilities.Has(FeatureArtifactLaunch) || *capabilities.BuildLimits != (BuildLimits{CPUs: 2, MemoryMiB: 4096, Seconds: 600, DiskMiB: 4096}) {
		t.Fatalf("%+v", capabilities)
	}
	for i, want := range []struct {
		run, build bool
		reason     string
	}{
		{true, true, ""},
		{true, false, "cannot build: build image"},
		{false, true, "no run image is configured"}, // builds for others
		{true, false, ""},                           // does not mean to
	} {
		p := capabilities.Profiles[i]
		if p.Run != want.run || p.Build != want.build || (want.reason == "") != (p.Reason == "") || !strings.Contains(p.Reason, want.reason) {
			t.Errorf("%s %s: %+v", p.Profile, p.Version, p)
		}
	}
	f.fakeDocker.mu.Lock()
	f.missingImages = map[string]bool{runnerTestImage: true}
	f.fakeDocker.mu.Unlock()
	capabilities, err = r.Capabilities(context.Background())
	if err != nil || slices.ContainsFunc(capabilities.Profiles, func(p ProfileInfo) bool { return p.Build }) {
		t.Fatalf("builds without the helper image: %+v %v", capabilities, err)
	}
}

func TestBuildStateFilesArePrivate(t *testing.T) {
	r, _ := newFakeBuilds(t, nil)
	req := buildRequestOf(nil)
	buildNow(t, r, req)
	count := 0
	err := filepath.WalkDir(r.opts.StateDir, func(p string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := entry.Info()
		if err == nil && info.Mode().Perm()&0077 != 0 {
			t.Errorf("%s has mode %s", p, info.Mode())
		}
		count++
		return err
	})
	if err != nil || count < 6 {
		t.Fatal(count, err)
	}
}
