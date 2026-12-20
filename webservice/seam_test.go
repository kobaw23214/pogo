package webservice

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// These tests check what the host's manager and the runner's build code
// assume of each other: the manager drives the runner's real build code, on
// the runner tests' fake Docker. seam_it_test.go does the same on a real
// Docker. They belong to neither side: a change to the stream of a build's
// source, to its digest, or to what a build reports has to keep both passing.

// jointRunner runs services in memory and builds with the runner line's code.
type jointRunner struct {
	*capabilityRunner
	*DockerRunner
}

func (j *jointRunner) Preflight(context.Context) error { return nil }
func (j *jointRunner) Start(ctx context.Context, l Launch) (Instance, error) {
	return j.capabilityRunner.Start(ctx, l)
}
func (j *jointRunner) Inspect(ctx context.Context, r Record) (RuntimeStatus, error) {
	return j.capabilityRunner.Inspect(ctx, r)
}
func (j *jointRunner) Stop(ctx context.Context, r Record) error {
	return j.capabilityRunner.Stop(ctx, r)
}
func (j *jointRunner) Renew(ctx context.Context, r Record) error {
	return j.capabilityRunner.Renew(ctx, r)
}
func (j *jointRunner) Logs(ctx context.Context, r Record, c string, n int) (LogPage, error) {
	return j.capabilityRunner.Logs(ctx, r, c, n)
}
func (j *jointRunner) DeleteData(ctx context.Context, r Record) error {
	return j.capabilityRunner.DeleteData(ctx, r)
}
func (j *jointRunner) Profiles(ctx context.Context) ([]string, error) {
	return j.capabilityRunner.Profiles(ctx)
}

// The runner's own word on what it offers, so the host's checks of a
// specification are made against real registry rows.
func (j *jointRunner) Capabilities(ctx context.Context) (Capabilities, error) {
	return j.DockerRunner.Capabilities(ctx)
}

func TestSeamHostStreamIsWhatTheRunnerTakes(t *testing.T) {
	workspace := t.TempDir()
	stamp := time.Date(2025, 2, 3, 4, 5, 6, 0, time.UTC)
	writeWorkspaceFiles(t, workspace, map[string]string{"svc/go.mod": "module svc\n", "svc/cmd/app/main.go": "package main\n", "svc/scripts/run.sh": "#!/bin/sh\n", "svc/scripts/group.sh": "#!/bin/sh\n", "svc/static/a/b.css": "a{}"})
	_ = os.MkdirAll(filepath.Join(workspace, "svc", "empty"), 0755)
	_ = os.Chmod(filepath.Join(workspace, "svc", "scripts", "run.sh"), 0755)
	// Not the owner: whatever counts as executable, what the host announces and
	// what it streams have to agree on it.
	_ = os.Chmod(filepath.Join(workspace, "svc", "scripts", "group.sh"), 0654)
	_ = os.Chtimes(filepath.Join(workspace, "svc", "go.mod"), stamp, stamp)
	limits := walkLimits{files: defaultBuildSourceFiles, bytes: defaultBuildSourceBytes}
	announced, err := projectDigest(context.Background(), workspace, "svc", limits)
	if err != nil {
		t.Fatal(err)
	}
	reader, writer := io.Pipe()
	go func() {
		_, err := streamProject(context.Background(), workspace, "svc", limits, writer)
		_ = writer.CloseWithError(err)
	}()
	var cleaned bytes.Buffer
	summary, err := cleanSource(reader, &cleaned, intakeLimits{bytes: defaultSourceBytes, files: defaultSourceFiles})
	if err != nil {
		t.Fatalf("the runner refuses the host's stream: %v", err)
	}
	if !summary.matches(announced.Digest) || summary.files != announced.Files || summary.bytes != announced.Bytes {
		t.Fatalf("the runner reads another source: %+v, announced %+v", summary, announced)
	}
	if summary.streamed != summary.walked || summary.markedStreamed != summary.markedWalked {
		t.Fatalf("stream order and walk order differ: %+v, announced %s", summary, announced.Digest)
	}
	entries, _ := readSourceStream(t, cleaned.Bytes())
	if entries["scripts/run.sh"].mode != 0755 || entries["go.mod"].mode != 0644 || !entries["go.mod"].modified.Equal(stamp) || entries["empty"].kind == 0 {
		t.Fatalf("what the runner keeps of the stream: %+v", entries)
	}
}

// The form of the digest that marks what can be executed, which the host does
// not announce yet. It is written out here by the rule: a line for each file in
// the order of a walk, and a mark where the stream says that it can be executed.
func TestSeamRunnerTakesTheMarkedDigestOfTheHostsStream(t *testing.T) {
	workspace := t.TempDir()
	writeWorkspaceFiles(t, workspace, map[string]string{"svc/a/z.go": "package a\n", "svc/a-b/run": "x", "svc/a.sh": "#!/bin/sh\n", "svc/group.sh": "#!/bin/sh\n", "svc/go.mod": "module svc\n"})
	for name, mode := range map[string]fs.FileMode{"a-b/run": 0700, "a.sh": 0755, "group.sh": 0654} {
		if err := os.Chmod(filepath.Join(workspace, "svc", name), mode); err != nil {
			t.Fatal(err)
		}
	}
	var stream bytes.Buffer
	if _, err := streamProject(context.Background(), workspace, "svc", walkLimits{files: defaultBuildSourceFiles, bytes: defaultBuildSourceBytes}, &stream); err != nil {
		t.Fatal(err)
	}
	executable := map[string]bool{}
	for reader := tar.NewReader(bytes.NewReader(stream.Bytes())); ; {
		h, err := reader.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		executable[h.Name] = h.Typeflag == tar.TypeReg && h.Mode&0111 != 0
	}
	if !executable["a-b/run"] || !executable["a.sh"] || executable["go.mod"] || executable["a/z.go"] {
		t.Fatalf("what the stream says can be executed: %v", executable)
	}
	digest := func(marked func(name string) bool) string {
		t.Helper()
		root, lines := filepath.Join(workspace, "svc"), sha256.New()
		err := filepath.WalkDir(root, func(file string, entry fs.DirEntry, err error) error {
			if err != nil || entry.IsDir() {
				return err
			}
			content, err := os.ReadFile(file)
			if err != nil {
				return err
			}
			name, _ := filepath.Rel(root, file)
			fmt.Fprintf(lines, "%s\x00%d\x00%x", filepath.ToSlash(name), len(content), sha256.Sum256(content))
			if marked(filepath.ToSlash(name)) {
				fmt.Fprint(lines, "\x00x")
			}
			fmt.Fprint(lines, "\n")
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		return hex.EncodeToString(lines.Sum(nil))
	}
	summary, err := cleanSource(bytes.NewReader(stream.Bytes()), io.Discard, intakeLimits{bytes: defaultSourceBytes, files: defaultSourceFiles})
	if err != nil {
		t.Fatal(err)
	}
	if want := digest(func(name string) bool { return executable[name] }); !summary.matches(want) || summary.markedWalked != want || summary.markedStreamed != want {
		t.Errorf("the runner reads another source: %+v, marked %s", summary, want)
	}
	if want := digest(func(string) bool { return false }); !summary.matches(want) {
		t.Errorf("the runner does not take the form without marks: %+v, %s", summary, want)
	}
	for _, other := range []string{"go.mod", "a.sh"} { // one mark too many, one too few
		if wrong := digest(func(name string) bool { return executable[name] != (name == other) }); summary.matches(wrong) {
			t.Errorf("%s is marked wrongly, and the runner takes it", other)
		}
	}
}

func TestSeamHostDrivesTheRunnersBuilds(t *testing.T) {
	docker, _ := newFakeBuilds(t, nil)
	var runner *jointRunner
	m, s, _, _ := contractFixture(t, func(o *Options) {
		runner = &jointRunner{capabilityRunner: o.Runner.(*capabilityRunner), DockerRunner: docker}
		o.Runner = runner
		caps, err := docker.Capabilities(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		o.Gateway.(*capabilityGateway).caps = GatewayCapabilities{WebsitePool: caps.WebsitePool, DropsWebsitePeers: true}
		o.ArtifactInterval = 10 * time.Millisecond
	})
	view := m.Capabilities()
	if !view.Negotiated || !view.Has(FeatureBuild) || !view.Has(FeatureArtifactLaunch) || view.BuildLimits == nil {
		t.Fatalf("the runner's capabilities as the host sees them: %+v", view)
	}
	writeProject(t, s, "svc", "v1")
	ctx := context.Background()
	spec := goSpec("svc")
	spec.Test = []BuildStep{{Toolchain: "go", Argv: []string{"go", "test", "-json", "./..."}}}
	built, err := m.Build(ctx, s, BuildOrder{OperationID: "seam-build", Spec: spec})
	if err != nil {
		t.Fatalf("the host refuses a specification for the runner's own profile: %v", err)
	}
	done := waitRun(t, m, s, built.ID, runOver)
	if done.State != RunSucceeded || done.Result == nil || !resultDigestForm.MatchString(done.Result.Digest) || done.Result.Entry != "app" {
		t.Fatalf("a build on the runner's code: %+v %+v", done, done.Error)
	}
	if got := stepKinds(done); got != "source:succeeded build:succeeded build:succeeded" {
		t.Fatalf("steps: %s", got)
	}
	if done.Steps[1].Name != "go mod download" || done.Steps[2].StartedAt.IsZero() || done.Toolchains["go"] == "" {
		t.Fatalf("steps as mirrored: %+v %v", done.Steps, done.Toolchains)
	}
	page, err := m.BuildRunLogs(ctx, s, built.ID, 2, "", 0)
	if err != nil || !strings.Contains(page.Text, "go build") {
		t.Fatalf("a step's output through the host: %+v %v", page, err)
	}
	// A build for no service keeps nothing: the host asks the runner to delete
	// the result, by a name the runner accepts.
	deadline := time.Now().Add(5 * time.Second)
	for {
		m.mu.Lock()
		left := len(m.disk.Artifacts[s.Owner])
		m.mu.Unlock()
		if left == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the runner never confirmed the deletion of the result")
		}
		time.Sleep(5 * time.Millisecond)
	}
	// Tests: a build of its own on the runner; no report file comes back, and
	// what the fake step printed is no event stream, so nothing is counted.
	tested, err := m.Build(ctx, s, BuildOrder{OperationID: "seam-test", Spec: spec, Purpose: PurposeTest})
	if err != nil {
		t.Fatal(err)
	}
	done = waitRun(t, m, s, tested.ID, runOver)
	if done.State != RunSucceeded || done.Tests == nil || done.Tests.Reports != 0 {
		t.Fatalf("a test run on the runner's code: %+v %+v %+v", done, done.Error, done.Tests)
	}
	// Cancelling reaches the runner.
	held, err := m.Build(ctx, s, BuildOrder{OperationID: "seam-cancel", Spec: spec})
	if err != nil {
		t.Fatal(err)
	}
	if cancelled, err := m.CancelBuildRun(ctx, s, held.ID); err != nil || !cancelled.Over() {
		t.Fatalf("cancel: %+v %v", cancelled, err)
	}
	if build, err := docker.BuildStatus(ctx, held.ID); err == nil && !buildOver(build.State) {
		t.Fatalf("the runner still runs a cancelled build: %+v", build)
	}
}
