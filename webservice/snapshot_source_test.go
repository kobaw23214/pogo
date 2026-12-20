package webservice

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

type streamEntry struct {
	kind     byte
	mode     int64
	uid, gid int
	modified time.Time
	body     string
}

func readSourceStream(t *testing.T, archive []byte) (map[string]streamEntry, []string) {
	t.Helper()
	entries, order := map[string]streamEntry{}, []string{}
	reader := tar.NewReader(bytes.NewReader(archive))
	for {
		header, err := reader.Next()
		if err == io.EOF {
			return entries, order
		}
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(reader)
		if err != nil {
			t.Fatal(err)
		}
		name := strings.TrimSuffix(header.Name, "/")
		if (header.Typeflag == tar.TypeDir) != strings.HasSuffix(header.Name, "/") {
			t.Fatalf("%q: only a directory's name ends in a slash", header.Name)
		}
		entries[name] = streamEntry{header.Typeflag, header.Mode, header.Uid, header.Gid, header.ModTime, string(body)}
		order = append(order, name)
	}
}

func writeWorkspaceFiles(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for name, data := range files {
		loc := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(loc), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(loc, []byte(data), 0644); err != nil {
			t.Fatal(err)
		}
	}
}

// What a build is given is the project as it is on disk: directories, real
// modification times and execute bits, owned by the build's user. Its digest
// is announced before it is sent, so the runner can check the stream against
// that number.
func TestBuildSourceIsStreamedAsTheProjectIs(t *testing.T) {
	workspace := t.TempDir()
	stamp := time.Date(2025, 2, 3, 4, 5, 6, 700_000_000, time.UTC)
	writeWorkspaceFiles(t, workspace, map[string]string{
		"svc/pom.xml": "<project/>", "svc/mvnw": "#!/bin/sh\n", "svc/src/main/resources/world.json": "{}",
		"svc/src/main/java/App.java": "class App {}", "svc/.env": "SECRET=1", "svc/node_modules/x/index.js": "x", "svc/deploy.key": "k",
		"other/readme": "not this project",
	})
	if err := os.MkdirAll(filepath.Join(workspace, "svc", "empty"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(workspace, "svc", "mvnw"), 0755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"svc/pom.xml", "svc/mvnw", "svc/src/main/resources/world.json", "svc/src/main/java/App.java", "svc/src/main/resources", "svc/empty"} {
		if err := os.Chtimes(filepath.Join(workspace, filepath.FromSlash(name)), stamp, stamp); err != nil {
			t.Fatal(err)
		}
	}
	limits := walkLimits{files: defaultBuildSourceFiles, bytes: defaultBuildSourceBytes}
	announced, err := projectDigest(context.Background(), workspace, "svc", limits)
	if err != nil {
		t.Fatal(err)
	}
	var archive bytes.Buffer
	sent, err := streamProject(context.Background(), workspace, "svc", limits, &archive)
	if err != nil {
		t.Fatal(err)
	}
	if sent != announced || sent.Files != 4 || sent.Bytes != int64(len("<project/>")+len("#!/bin/sh\n")+len("{}")+len("class App {}")) {
		t.Fatalf("announced %+v, sent %+v", announced, sent)
	}
	// It is the number a website's snapshot of this project has, with a mark
	// at the one file that can be executed.
	lines := map[string]string{"mvnw": "#!/bin/sh\n", "pom.xml": "<project/>", "src/main/java/App.java": "class App {}", "src/main/resources/world.json": "{}"}
	if want := digestOfLines(lines, "mvnw"); sent.Digest != want {
		t.Fatalf("build source digest %s, want %s", sent.Digest, want)
	}
	if _, plain, err := snapshot(workspace, "svc"); err != nil || plain != digestOfLines(lines) || plain == sent.Digest {
		t.Fatalf("snapshot digest %s, want the unmarked %s (%v)", plain, digestOfLines(lines), err)
	}
	entries, order := readSourceStream(t, archive.Bytes())
	want := []string{"empty", "mvnw", "pom.xml", "src", "src/main", "src/main/java", "src/main/java/App.java", "src/main/resources", "src/main/resources/world.json"}
	if !reflect.DeepEqual(order, want) {
		t.Fatalf("entries:\n got %v\nwant %v", order, want)
	}
	for name, entry := range entries {
		if entry.uid != buildSourceOwner || entry.gid != buildSourceOwner {
			t.Errorf("%s is owned by %d:%d", name, entry.uid, entry.gid)
		}
	}
	for _, name := range []string{"empty", "src", "src/main/resources"} {
		if entry := entries[name]; entry.kind != tar.TypeDir || entry.mode != 0755 {
			t.Errorf("%s: kind %q mode %o", name, entry.kind, entry.mode)
		}
	}
	for name, mode := range map[string]int64{"mvnw": 0755, "pom.xml": 0644, "src/main/resources/world.json": 0644} {
		entry := entries[name]
		if entry.kind != tar.TypeReg || entry.mode != mode || !entry.modified.Equal(stamp.Truncate(time.Second)) {
			t.Errorf("%s: kind %q mode %o modified %s", name, entry.kind, entry.mode, entry.modified.UTC())
		}
	}
	if entries["src/main/resources/world.json"].body != "{}" || !entries["src/main/resources"].modified.Equal(stamp.Truncate(time.Second)) {
		t.Fatalf("resources: %+v %+v", entries["src/main/resources/world.json"], entries["src/main/resources"])
	}
}

// A build's source may be four times what a website is started from, and it is
// never held in memory as a whole.
func TestBuildSourceIsNotHeldInMemory(t *testing.T) {
	workspace := t.TempDir()
	writeWorkspaceFiles(t, workspace, map[string]string{"big/go.mod": "module big\n"})
	const size = 64 << 20
	file, err := os.Create(filepath.Join(workspace, "big", "assets.bin"))
	if err != nil {
		t.Fatal(err)
	}
	if err = file.Truncate(size); err == nil {
		err = file.Close()
	}
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err = snapshot(workspace, "big"); err == nil {
		t.Fatal("a website was started from more than its 50 MiB")
	}
	requireCode(t, err, "SNAPSHOT_LIMIT_EXCEEDED")
	limits := walkLimits{files: defaultBuildSourceFiles, bytes: defaultBuildSourceBytes}
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	counted := &sourceCountingWriter{}
	sent, err := streamProject(context.Background(), workspace, "big", limits, counted)
	runtime.ReadMemStats(&after)
	if err != nil {
		t.Fatal(err)
	}
	if sent.Bytes != size+int64(len("module big\n")) || counted.n < size {
		t.Fatalf("sent %+v, wrote %d bytes", sent, counted.n)
	}
	if grown := after.TotalAlloc - before.TotalAlloc; grown > 8<<20 {
		t.Fatalf("streaming %d MiB allocated %d MiB", size>>20, grown>>20)
	}
	if counted.largest > 1<<20 {
		t.Fatalf("one write carried %d bytes", counted.largest)
	}
}

type sourceCountingWriter struct {
	n       int64
	largest int
}

func (w *sourceCountingWriter) Write(p []byte) (int, error) {
	w.n += int64(len(p))
	w.largest = max(w.largest, len(p))
	return len(p), nil
}

func TestBuildSourceLimitsAndRefusals(t *testing.T) {
	ctx := context.Background()
	workspace := t.TempDir()
	writeWorkspaceFiles(t, workspace, map[string]string{"p/a": "1", "p/b": "22", "p/c/d": "333"})
	for name, limits := range map[string]walkLimits{"files": {files: 2, bytes: 1 << 20}, "bytes": {files: 100, bytes: 5}} {
		_, err := projectDigest(ctx, workspace, "p", limits)
		requireCode(t, err, "SNAPSHOT_LIMIT_EXCEEDED")
		if e := asError(err); !strings.Contains(e.Message, "2 files") && name == "files" || !strings.Contains(e.Message, "5 bytes") && name == "bytes" {
			t.Errorf("%s: the refusal does not say the limit: %s", name, e.Message)
		}
		_, err = streamProject(ctx, workspace, "p", limits, io.Discard)
		requireCode(t, err, "SNAPSHOT_LIMIT_EXCEEDED")
	}
	fits := walkLimits{files: 3, bytes: 6}
	if receipt, err := projectDigest(ctx, workspace, "p", fits); err != nil || receipt.Files != 3 || receipt.Bytes != 6 {
		t.Fatalf("a project exactly at its limits: %+v %v", receipt, err)
	}
	// Links and special files are not followed and not sent.
	if err := os.Symlink("/etc/hosts", filepath.Join(workspace, "p", "link")); err != nil {
		t.Fatal(err)
	}
	_, err := streamProject(ctx, workspace, "p", fits, io.Discard)
	requireCode(t, err, "INVALID_PROJECT_ROOT")
	if err = os.Remove(filepath.Join(workspace, "p", "link")); err != nil {
		t.Fatal(err)
	}
	// A project with nothing to build from.
	if err = os.MkdirAll(filepath.Join(workspace, "hollow", "node_modules"), 0755); err != nil {
		t.Fatal(err)
	}
	_, err = projectDigest(ctx, workspace, "hollow", fits)
	requireCode(t, err, "INVALID_PROJECT_ROOT")
	// A writer that fails (the runner hung up) ends the walk with its error.
	broken := errors.New("connection reset")
	if _, err = streamProject(ctx, workspace, "p", fits, sourceFailingWriter{broken}); !errors.Is(err, broken) {
		t.Fatalf("a failed write was reported as %v", err)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err = streamProject(cancelled, workspace, "p", fits, io.Discard); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation was reported as %v", err)
	}
}

type sourceFailingWriter struct{ err error }

func (w sourceFailingWriter) Write([]byte) (int, error) { return 0, w.err }

// A file that changes between the announcement and the stream gives the stream
// another digest, which is how the caller and the runner both notice.
func TestBuildSourceDigestFollowsTheContent(t *testing.T) {
	ctx := context.Background()
	workspace := t.TempDir()
	writeWorkspaceFiles(t, workspace, map[string]string{"p/main.go": "package main\n"})
	limits := walkLimits{files: 10, bytes: 1 << 20}
	announced, err := projectDigest(ctx, workspace, "p", limits)
	if err != nil {
		t.Fatal(err)
	}
	writeWorkspaceFiles(t, workspace, map[string]string{"p/main.go": "package main // edited\n"})
	sent, err := streamProject(ctx, workspace, "p", limits, io.Discard)
	if err != nil || sent.Digest == announced.Digest {
		t.Fatalf("an edit kept the digest: %+v %+v (%v)", announced, sent, err)
	}
}

// The archive a website is started from is what it was: files only, and not
// owned by the build's user.
func TestWebsiteSnapshotKeepsItsShape(t *testing.T) {
	workspace := t.TempDir()
	writeWorkspaceFiles(t, workspace, map[string]string{"app/app.py": "print(1)", "app/static/site.css": "a{}"})
	if err := os.MkdirAll(filepath.Join(workspace, "app", "empty"), 0755); err != nil {
		t.Fatal(err)
	}
	archive, _, err := snapshot(workspace, "app")
	if err != nil {
		t.Fatal(err)
	}
	entries, order := readSourceStream(t, archive)
	if !reflect.DeepEqual(order, []string{"app.py", "static/site.css"}) {
		t.Fatalf("entries: %v", order)
	}
	for name, entry := range entries {
		if entry.kind != tar.TypeReg || entry.uid != 0 || entry.gid != 0 {
			t.Errorf("%s: %+v", name, entry)
		}
	}
}

// digestOfLines is a source digest written out: one line per file in walk
// order, name, size and content hash, and for the files named as executable a
// mark before the end of the line.
func digestOfLines(files map[string]string, executable ...string) string {
	names := []string{}
	for name := range files {
		names = append(names, name)
	}
	// A walk visits a directory's entries in name order, directory by
	// directory, which for these names is the order of their path elements.
	slices.SortFunc(names, func(a, b string) int { return slices.Compare(strings.Split(a, "/"), strings.Split(b, "/")) })
	manifest := sha256.New()
	for _, name := range names {
		content := sha256.Sum256([]byte(files[name]))
		fmt.Fprintf(manifest, "%s\x00%d\x00%s", name, len(files[name]), hex.EncodeToString(content[:]))
		if slices.Contains(executable, name) {
			manifest.Write([]byte("\x00x"))
		}
		manifest.Write([]byte("\n"))
	}
	return hex.EncodeToString(manifest.Sum(nil))
}

// Whether a file can be executed is part of what a build is given, so it is
// part of the digest of a build's source: a version that differs from the one
// before it only in an execute bit is another source, and the runner must not
// answer it with the earlier result. A project without executable files has
// the digest it always had, and a website's snapshot is not touched at all.
func TestExecuteBitIsPartOfABuildSourceDigest(t *testing.T) {
	workspace := t.TempDir()
	files := map[string]string{"go.mod": "module svc\n", "main.go": "package main\n", "run.sh": "#!/bin/sh\n", "tools/gen": "#!/bin/sh\necho\n"}
	onDisk := map[string]string{}
	for name, text := range files {
		onDisk["svc/"+name] = text
	}
	writeWorkspaceFiles(t, workspace, onDisk)
	limits := walkLimits{files: defaultBuildSourceFiles, bytes: defaultBuildSourceBytes}
	digests := func() (build, website string, modes map[string]int64) {
		t.Helper()
		announced, err := projectDigest(context.Background(), workspace, "svc", limits)
		if err != nil {
			t.Fatal(err)
		}
		var archive bytes.Buffer
		sent, err := streamProject(context.Background(), workspace, "svc", limits, &archive)
		if err != nil || sent != announced {
			t.Fatalf("announced %+v, sent %+v (%v)", announced, sent, err)
		}
		_, website, err = snapshot(workspace, "svc")
		if err != nil {
			t.Fatal(err)
		}
		entries, _ := readSourceStream(t, archive.Bytes())
		modes = map[string]int64{}
		for name, entry := range entries {
			if entry.kind == tar.TypeReg {
				modes[name] = entry.mode
			}
		}
		return sent.Digest, website, modes
	}
	plain := digestOfLines(files)
	build, website, _ := digests()
	if build != plain || website != plain {
		t.Fatalf("without executable files: build %s, website %s, want both %s", build, website, plain)
	}
	// Any execute bit makes a file one that can be executed.
	for name, mode := range map[string]os.FileMode{"run.sh": 0755, "tools/gen": 0654} {
		if err := os.Chmod(filepath.Join(workspace, "svc", filepath.FromSlash(name)), mode); err != nil {
			t.Fatal(err)
		}
	}
	build, website, modes := digests()
	if want := digestOfLines(files, "run.sh", "tools/gen"); build != want || build == plain {
		t.Fatalf("with two executable files: build digest %s, want %s (unmarked %s)", build, want, plain)
	}
	if website != plain {
		t.Fatalf("a website's snapshot digest changed with an execute bit: %s, want %s", website, plain)
	}
	// What the digest says of a file is what the stream says of it.
	if want := map[string]int64{"go.mod": 0644, "main.go": 0644, "run.sh": 0755, "tools/gen": 0755}; !reflect.DeepEqual(modes, want) {
		t.Fatalf("modes in the stream: %v, want %v", modes, want)
	}
	if err := os.Chmod(filepath.Join(workspace, "svc", "run.sh"), 0644); err != nil {
		t.Fatal(err)
	}
	if build, _, _ = digests(); build != digestOfLines(files, "tools/gen") {
		t.Fatalf("with one execute bit taken away: %s", build)
	}
}

// The sample all lanes agree on (the host, the runner and the acceptance
// scripts), worked out without any of their code: four files, two of which can
// be executed, and a directory whose name is the beginning of a file's, which
// is where the order of a walk and the order of names part.
func TestBuildSourceDigestOfTheSharedSample(t *testing.T) {
	workspace := t.TempDir()
	writeWorkspaceFiles(t, workspace, map[string]string{
		"svc/cmd/app/main.go": "package main\n", "svc/cmd-line": "x", "svc/go.mod": "module svc\n", "svc/scripts/run.sh": "#!/bin/sh\n",
	})
	for _, name := range []string{"cmd-line", "scripts/run.sh"} {
		if err := os.Chmod(filepath.Join(workspace, "svc", filepath.FromSlash(name)), 0755); err != nil {
			t.Fatal(err)
		}
	}
	const plain, marked = "b29a302a472c3eb3fd7ae858fb55003dd6156d1b7651225eb8a13894179e6bdb", "889e218a5293f454fa6de928852a216a6b5ca7d2883ba4b25ed0d4559a015503"
	build, err := projectDigest(context.Background(), workspace, "svc", walkLimits{files: defaultBuildSourceFiles, bytes: defaultBuildSourceBytes})
	if err != nil || build.Digest != marked || build.Files != 4 {
		t.Fatalf("the build's source: %+v (%v), want %s", build, err, marked)
	}
	if _, website, err := snapshot(workspace, "svc"); err != nil || website != plain {
		t.Fatalf("the website's snapshot: %s (%v), want %s", website, err, plain)
	}
}
