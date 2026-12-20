//go:build dockerit

package webservice

import (
	"archive/tar"
	"context"
	"errors"
	"fmt"
	"io"
	"runtime"
	"runtime/debug"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const itBigMiB = 300

// itMake leaves what a result may have in it: names that sort in other ways than
// they are walked, or are no text, directories with nothing in them, and one file
// that is far larger than anything should keep in memory.
const itMake = `set -e
mkdir -p out/a/b out/a/empty out/z-empty out/bin
printf abc > out/a/b/c.txt
printf dash > out/a-b
printf '#!/bin/sh\n' > out/bin/run
chmod 700 out/bin/run
: > out/zero
printf e > "out/$(printf 'caf\351')"
printf 2 > "out/日本語 \"quoted\" back\\slash"
ln -s zero out/link
dd if=/dev/urandom of=out/big bs=1M count=` // itBigMiB

// entriesOf is what an archive has, without what is in the files.
func entriesOf(content io.Reader) (entries []string, bytes int64, err error) {
	for reader := tar.NewReader(content); ; {
		h, err := reader.Next()
		if err == io.EOF {
			return entries, bytes, nil
		}
		if err != nil {
			return entries, bytes, err
		}
		n, err := io.Copy(io.Discard, reader)
		if err != nil {
			return entries, bytes, err
		}
		bytes += n
		entries = append(entries, fmt.Sprintf("%c %o %q", h.Typeflag, h.Mode, h.Name))
	}
}

// A result is had as it was stored, or not at all.
func (d *itBuilds) testContent(t *testing.T) {
	r := d.newRunner(t, nil)
	client, _, _ := buildRPC(t, r)
	ctx := context.Background()
	files := []tarEntry{tarFile("make.sh", itMake+fmt.Sprint(itBigMiB)+" status=none\n")}
	req := d.request(files, func(q *BuildRequest) {
		q.ServiceID, q.Artifact = "content", &ArtifactSpec{Include: []string{"out"}}
	}, "sh", "make.sh")
	build := d.build(t, r, req, files)
	if build.State != BuildSucceeded {
		t.Fatal(itLog(t, r, req.BuildID, 0))
	}
	want := []string{
		`5 755 "out/"`, `5 755 "out/a/"`, `5 755 "out/a/b/"`, `0 644 "out/a/b/c.txt"`, `5 755 "out/a/empty/"`, `0 644 "out/a-b"`, `0 644 "out/big"`, `5 755 "out/bin/"`, `0 755 "out/bin/run"`,
		`0 644 "out/caf\xe9"`, `5 755 "out/z-empty/"`, `0 644 "out/zero"`, `0 644 "out/日本語 \"quoted\" back\\slash"`,
	}
	readers := func() []string {
		return strings.Fields(dockerDo(t, "ps", "-a", "--format", "{{.Names}}", "--filter", "label="+roleLabel+"="+roleTreeRead, "--filter", "name="+itPrefix))
	}
	// What the runner holds of it meanwhile, and the client with it.
	defer debug.SetGCPercent(debug.SetGCPercent(20))
	most := func() (stop func() uint64) {
		runtime.GC()
		var before runtime.MemStats
		runtime.ReadMemStats(&before)
		var peak atomic.Uint64
		done, ended := make(chan struct{}), make(chan struct{})
		go func() {
			defer close(ended)
			for {
				select {
				case <-done:
					return
				case <-time.After(20 * time.Millisecond):
					var now runtime.MemStats
					runtime.ReadMemStats(&now)
					peak.Store(max(peak.Load(), now.HeapAlloc))
				}
			}
		}()
		return func() uint64 {
			close(done)
			<-ended
			return (max(peak.Load(), before.HeapAlloc) - before.HeapAlloc) >> 20
		}
	}
	for name, from := range map[string]ArtifactReader{"runner": r, "client": client} {
		stop, began := most(), time.Now()
		content, err := from.ReadArtifact(ctx, req.Owner, build.Artifact.Digest)
		if err != nil {
			t.Fatal(name, err)
		}
		entries, bytes, err := entriesOf(content)
		if err == nil {
			_, err = io.Copy(io.Discard, content)
		}
		if closing := content.Close(); err != nil || closing != nil || !slices.Equal(entries, want) || bytes != build.Artifact.Bytes {
			t.Errorf("%s: %v %v\n%s\nwant\n%s\n%d of %d bytes", name, err, closing, strings.Join(entries, "\n"), strings.Join(want, "\n"), bytes, build.Artifact.Bytes)
		}
		held := stop()
		t.Logf("%s: %d MiB in %s, holding %d MiB", name, bytes>>20, time.Since(began).Round(10*time.Millisecond), held)
		if held > 32 {
			t.Errorf("%s holds %d MiB", name, held)
		}
	}
	if left := readers(); len(left) != 0 {
		t.Errorf("left %v", left)
	}

	// Somebody reads it, slowly, while it is deleted and everything is swept.
	content, err := client.ReadArtifact(ctx, req.Owner, build.Artifact.Digest)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadFull(content, make([]byte, 1<<20)); err != nil {
		t.Fatal(err)
	}
	if err := r.DeleteArtifact(ctx, req.Owner, build.Artifact.Digest); err != nil {
		t.Fatal(err)
	}
	r.builds.swept = time.Time{}
	if err := r.ReconcileBuilds(ctx); err != nil {
		t.Fatal(err)
	}
	if left := d.volumesOf(t, req.BuildID); len(left) != 1 || len(readers()) != 1 {
		t.Fatalf("%v %v", left, readers())
	}
	_, err = client.ReadArtifact(ctx, req.Owner, build.Artifact.Digest)
	requireCode(t, err, CodeArtifactInvalid)
	n, err := io.Copy(io.Discard, content)
	if err != nil || n < build.Artifact.Bytes-1<<20 {
		t.Errorf("read %d more: %v", n, err)
	}
	_ = content.Close()
	soon(t, "gone with who read it", func() bool { return len(d.volumesOf(t, req.BuildID)) == 0 && len(readers()) == 0 })

	// Once more, and damaged in every way that somebody could.
	small := []tarEntry{tarFile("make.sh", "mkdir out; printf one > out/one; printf two > out/two; chmod 755 out/two; mkdir out/empty\n")}
	for damage, script := range map[string]string{
		"none":           "pass",
		"content":        "open('/out/files/out/two', 'w').write('TWO')",
		"longer":         "open('/out/files/out/two', 'a').write('!')",
		"mode":           "os.chmod('/out/files/out/two', 0o644)",
		"gone":           "os.remove('/out/files/out/one')",
		"more":           "open('/out/files/out/zzz', 'w').close()",
		"a link":         "os.remove('/out/files/out/one'); os.symlink('/etc/passwd', '/out/files/out/one')",
		"all files gone": "shutil.rmtree('/out/files')",
		"manifest":       "open('/out/manifest.json', 'a').write(' ')",
		"no manifest":    "os.remove('/out/manifest.json')",
	} {
		t.Run(damage, func(t *testing.T) {
			req := d.request(small, func(q *BuildRequest) {
				q.ServiceID, q.Artifact = "content", &ArtifactSpec{Include: []string{"out"}}
			}, "sh", "make.sh")
			build := d.build(t, r, req, small)
			if build.State != BuildSucceeded {
				t.Fatal(itLog(t, r, req.BuildID, 0))
			}
			saved, err := r.loadArtifact(req.Owner, build.Artifact.Digest)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = r.DeleteArtifact(ctx, req.Owner, build.Artifact.Digest) }()
			dockerDo(t, "run", "--rm", "--name", itPrefix+"-damage", "--network", "none", "--user", "0:0", "--mount", "type=volume,src="+saved.Volume+",dst=/out,volume-nocopy", "--entrypoint", "/usr/bin/python3", d.image, "-I", "-c", "import os, shutil; "+script)
			content, err := client.ReadArtifact(ctx, req.Owner, build.Artifact.Digest)
			var entries []string
			if err == nil {
				entries, _, err = entriesOf(content)
				_ = content.Close()
			}
			if damage == "none" {
				if err != nil || !slices.Equal(entries, []string{`5 755 "out/"`, `5 755 "out/empty/"`, `0 644 "out/one"`, `0 755 "out/two"`}) {
					t.Errorf("%v %q", err, entries)
				}
				return
			}
			var typed *Error
			if !errors.As(err, &typed) || typed.Code != CodeArtifactInvalid {
				t.Errorf("%v %q", err, entries)
			}
			t.Log(err)
		})
	}
	// One that was killed while somebody read leaves what it read through.
	again := d.build(t, r, d.request(small, func(q *BuildRequest) {
		q.ServiceID, q.Artifact = "content", &ArtifactSpec{Include: []string{"out/one"}}
	}, "sh", "make.sh"), small)
	saved, err := r.loadArtifact(req.Owner, again.Artifact.Digest)
	if err != nil {
		t.Fatal(err)
	}
	name, drop, err := r.openReader(ctx, saved.Volume, map[string]string{managedLabel: "true", "pogo.web.installation": itPrefix})
	if err != nil {
		t.Fatal(err)
	}
	defer drop()
	if err := d.newRunner(t, nil).ReconcileBuilds(ctx); err != nil {
		t.Fatal(err)
	}
	if left := readers(); slices.Contains(left, name) {
		t.Errorf("left %v", left)
	}
}
