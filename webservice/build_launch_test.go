package webservice

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
)

// artifactRecord is a service that starts from a build's result.
func artifactRecord(build Build, change func(*Record)) Record {
	rec := runnerRecord()
	rec.ServiceID = "service-built"
	rec.Spec = Spec{Name: "built", Profile: "go-web", Version: "1.26", StartArgv: []string{"{{ARTIFACT}}", "--port={{PORT}}"}, Build: []BuildStep{{Toolchain: "go", Argv: []string{"go", "build"}}}, Artifact: &ArtifactSpec{Include: []string{"app"}, Entry: "app"}}
	rec.Artifact = &ArtifactRef{BuildID: build.BuildID, Digest: build.Artifact.Digest, Entry: build.Artifact.Entry}
	if change != nil {
		change(&rec)
	}
	return rec
}

func TestStartFromABuildResult(t *testing.T) {
	r, f := newFakeBuilds(t, nil)
	var copied map[string]any
	f.launch = func(config map[string]any) (int, any) { copied = config; return 0, map[string]any{"files": 3} }
	req := buildRequestOf(nil)
	build := buildNow(t, r, req)
	rec := artifactRecord(build, func(rec *Record) {
		rec.Spec.StartArgv = []string{"{{ARTIFACT}}", "--config={{ARTIFACT}}.yml", "{{PORT}}"}
		rec.Runtime = RuntimeConfig{InternalPort: 8080, CPUs: 1, MemoryMiB: 512, Network: NetworkLoopback}
	})
	instance, err := r.Start(context.Background(), Launch{Record: rec, Archive: []byte("not looked at")})
	if err != nil {
		t.Fatal(err)
	}
	rec.Instance = instance
	name, _, work, _, _ := r.names(rec)
	if got := mustJSON(t, copied); got != fmt.Sprintf(`{"digest":"%s","entry":"app","result":"/result","work":"/workspace"}`, build.Artifact.Digest) {
		t.Errorf("%s", got)
	}
	// The result is read; the generation's own volume is written.
	c := f.helper(pythonLaunch)
	var mounts []string
	for _, m := range c.host()["Mounts"].([]any) {
		m := m.(map[string]any)
		mounts = append(mounts, fmt.Sprintf("%v→%v ro=%v", m["Source"], m["Target"], m["ReadOnly"]))
	}
	if !slices.Equal(mounts, []string{r.buildName(req.BuildID) + "-out→/result ro=true", work + "→/workspace ro=false"}) {
		t.Errorf("%v", mounts)
	}
	if c.body["User"] != "1000:1000" || c.host()["NetworkMode"] != "none" || c.host()["CapAdd"] != nil || c.labels[roleLabel] != roleArtifactCopy || !matchLabels(c.labels, r.labels(rec, true)) || c.name != name+"-copy" {
		t.Errorf("%v", c.body)
	}
	if containers, _ := f.present(); len(containers) != 0 {
		t.Errorf("left %v", containers)
	}
	f.fakeDocker.mu.Lock()
	config := f.containers[name].Files["/run/pogo-control"]["config.json"]
	_, snapshot := f.containers[name].Files["/workspace"]
	f.fakeDocker.mu.Unlock()
	var got map[string]any
	if json.Unmarshal(config, &got) != nil || mustJSON(t, got["argv"]) != `["/workspace/app","--config=/workspace/app.yml","8080"]` {
		t.Errorf("%s", config)
	}
	if snapshot {
		t.Error("a snapshot was unpacked over the result")
	}
	if again, err := r.Start(context.Background(), Launch{Record: rec}); err != nil || again != instance {
		t.Errorf("%+v %v", again, err)
	}
	if status, err := r.Inspect(context.Background(), rec); err != nil || !status.Running {
		t.Errorf("%+v %v", status, err)
	}
	if err := r.Stop(context.Background(), rec); err != nil {
		t.Fatal(err)
	}
	// The result outlives its services, and the next generation starts from it.
	rec.Generation, rec.Instance = 2, Instance{}
	if _, err := r.Start(context.Background(), Launch{Record: rec}); err != nil {
		t.Fatal(err)
	}
}

func TestStartOfOtherProfilesFromAResult(t *testing.T) {
	r, f := newFakeBuilds(t, nil)
	f.collect = func(map[string]any) (int, any) {
		out := collectedResult("jar")
		out["entry"] = "target/demo-1.jar"
		return 0, out
	}
	req := buildRequestOf(func(q *BuildRequest) {
		q.Profile, q.Version, q.Steps = "java-web", "17", []BuildStep{{Toolchain: "java", Argv: []string{"mvn", "package"}}}
	})
	build := buildNow(t, r, req)
	rec := artifactRecord(build, func(rec *Record) {
		rec.Spec.Profile, rec.Spec.Version, rec.Spec.StartArgv = "java-web", "17", []string{"java", "-jar", "{{ARTIFACT}}"}
	})
	if _, err := r.Start(context.Background(), Launch{Record: rec}); err != nil {
		t.Fatal(err)
	}
	name, _, _, _, _ := r.names(rec)
	f.fakeDocker.mu.Lock()
	config := string(f.containers[name].Files["/run/pogo-control"]["config.json"])
	f.fakeDocker.mu.Unlock()
	if !strings.Contains(config, `"argv":["/opt/java/openjdk/bin/java","-jar","/workspace/target/demo-1.jar"]`) || !strings.Contains(config, `"SERVER_PORT":"8080"`) {
		t.Errorf("%s", config)
	}
	// A result without an entry is run by a command of its profile.
	f.mu.Lock()
	f.collect = func(map[string]any) (int, any) {
		out := collectedResult("no entry")
		out["entry"] = ""
		return 0, out
	}
	f.mu.Unlock()
	plain := buildNow(t, r, buildRequestOf(func(q *BuildRequest) { q.Artifact.Entry = "" }))
	for argv, code := range map[string]string{"./app": "", "{{ARTIFACT}}": "START_FAILED", "./app {{ARTIFACT}}": "START_FAILED"} {
		rec := artifactRecord(plain, func(rec *Record) {
			rec.ServiceID, rec.Spec.StartArgv = "service-"+digestID(argv)[:8], strings.Fields(argv)
		})
		_, err := r.Start(context.Background(), Launch{Record: rec})
		if code == "" && err != nil {
			t.Error(err)
		} else if code != "" {
			requireCode(t, err, code)
		}
	}
}

func TestStartRefusesAResultThatIsNotThere(t *testing.T) {
	r, f := newFakeBuilds(t, nil)
	req := buildRequestOf(nil)
	build := buildNow(t, r, req)
	for name, change := range map[string]func(*Record){
		"another digest":       func(rec *Record) { rec.Artifact.Digest = strings.Repeat("0", 64) },
		"no digest":            func(rec *Record) { rec.Artifact.Digest = "" },
		"a digest that is not": func(rec *Record) { rec.Artifact.Digest = "sha256:1" },
		"another owner's":      func(rec *Record) { rec.Owner = "owner-two" },
		"an entry outside":     func(rec *Record) { rec.Artifact.Entry = "../../etc/passwd" },
		"an absolute entry":    func(rec *Record) { rec.Artifact.Entry = "/etc/passwd" },
		"an unclean entry":     func(rec *Record) { rec.Artifact.Entry = "a//b" },
	} {
		_, err := r.Start(context.Background(), Launch{Record: artifactRecord(build, change)})
		requireCode(t, err, "ARTIFACT_INVALID")
		_ = name
	}
	f.fakeDocker.mu.Lock()
	if f.creates+f.initCreates != 0 || len(f.networks) != 0 || len(f.fakeDocker.volumes) != 0 {
		t.Errorf("a refused start left something: %d %d %v", f.creates, f.initCreates, f.networks)
	}
	f.fakeDocker.mu.Unlock()
	if helper := f.helper(pythonLaunch); helper != nil {
		t.Error("something was copied")
	}
	// Found, but not what it should be.
	for name, tc := range map[string]struct {
		exit int
		out  any
		code string
	}{
		"damaged":   {2, map[string]any{"error": map[string]any{"code": "ARTIFACT_INVALID", "message": "the stored build result was damaged: app"}}, "ARTIFACT_INVALID"},
		"full disk": {2, map[string]any{"error": map[string]any{"code": "BUILD_LIMIT_EXCEEDED", "message": "the disk of this machine is full"}}, "START_FAILED"},
	} {
		f.mu.Lock()
		f.launch = func(map[string]any) (int, any) { return tc.exit, tc.out }
		f.mu.Unlock()
		rec := artifactRecord(build, func(rec *Record) { rec.ServiceID = "service-" + strings.Fields(name)[0] })
		_, err := r.Start(context.Background(), Launch{Record: rec})
		requireCode(t, err, tc.code)
		f.fakeDocker.mu.Lock()
		if f.creates != 0 {
			t.Errorf("%s: started", name)
		}
		f.fakeDocker.mu.Unlock()
		if err := r.Stop(context.Background(), rec); err != nil {
			t.Error(err)
		}
	}
	f.mu.Lock()
	f.launch = func(map[string]any) (int, any) {
		return 3, map[string]any{"exception": "FileNotFoundError", "detail": "/secret/path"}
	}
	f.mu.Unlock()
	rec := artifactRecord(build, func(rec *Record) { rec.ServiceID = "service-broken" })
	if _, err := r.Start(context.Background(), Launch{Record: rec}); err == nil {
		t.Error("started without a copy")
	}
	// Larger than a service's files may be.
	saved, err := r.loadArtifact("owner-one", build.Artifact.Digest)
	if err != nil {
		t.Fatal(err)
	}
	r.opts.RuntimeBytesLimit = saved.Bytes - 1
	_, err = r.Start(context.Background(), Launch{Record: artifactRecord(build, nil)})
	requireCode(t, err, "ARTIFACT_INVALID")
	r.opts.RuntimeBytesLimit = saved.Bytes
	f.mu.Lock()
	f.launch = func(map[string]any) (int, any) { return 0, nil }
	f.mu.Unlock()
	if _, err := r.Start(context.Background(), Launch{Record: artifactRecord(build, nil)}); err != nil {
		t.Error(err)
	}
}

// A start that was cut short while it copied leaves its helper. Stopping the
// generation, or starting it again, removes it.
func TestStartCleansUpAnInterruptedCopy(t *testing.T) {
	r, f := newFakeBuilds(t, nil)
	build := buildNow(t, r, buildRequestOf(nil))
	rec := artifactRecord(build, nil)
	name, _, _, _, _ := r.names(rec)
	leave := func(labels map[string]string) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.made[name+"-copy"] = &fakeBuildContainer{f: f, name: name + "-copy", labels: labels, body: map[string]any{}, killed: make(chan struct{}), changed: make(chan struct{})}
		f.here[name+"-copy"] = true
	}
	labels := r.labels(rec, true)
	labels[roleLabel] = roleArtifactCopy
	leave(labels)
	if _, err := r.Start(context.Background(), Launch{Record: rec}); err != nil {
		t.Fatal(err)
	}
	leave(labels)
	if err := r.Stop(context.Background(), rec); err != nil {
		t.Fatal(err)
	}
	if containers, _ := f.present(); len(containers) != 0 {
		t.Fatalf("left %v", containers)
	}
	foreign := r.labels(rec, true)
	foreign["pogo.web.owner"], foreign[roleLabel] = "foreign", roleArtifactCopy
	leave(foreign)
	rec.Generation = 1
	requireCode(t, r.Stop(context.Background(), rec), "PERMISSION_DENIED")
}
