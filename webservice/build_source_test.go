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
	"slices"
	"strings"
	"testing"
	"time"
)

type tarEntry struct {
	name    string
	content string
	mode    int64
	kind    byte
	link    string
	when    time.Time
}

var entryTime = time.Date(2026, 11, 25, 9, 30, 15, 0, time.UTC)

func tarFile(name, content string) tarEntry {
	return tarEntry{name: name, content: content, mode: 0644, kind: tar.TypeReg, when: entryTime}
}

func entriesTar(t *testing.T, entries ...tarEntry) []byte {
	t.Helper()
	var b bytes.Buffer
	w := tar.NewWriter(&b)
	for _, e := range entries {
		h := &tar.Header{Name: e.name, Typeflag: e.kind, Mode: e.mode, Linkname: e.link, ModTime: e.when, Uid: 501, Gid: 20, Uname: "someone"}
		if e.kind == tar.TypeReg {
			h.Size = int64(len(e.content))
		}
		if err := w.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(w, e.content[:h.Size]); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// entriesDigest is the digest of files in the order given, as snapshot.go makes it.
func entriesDigest(files ...tarEntry) string { return digestOfEntries(false, files) }

// markedDigest is the one that also says which of them may be executed.
func markedDigest(files ...tarEntry) string { return digestOfEntries(true, files) }

func digestOfEntries(marks bool, files []tarEntry) string {
	sum := sha256.New()
	for _, f := range files {
		content := sha256.Sum256([]byte(f.content))
		fmt.Fprintf(sum, "%s\x00%d\x00%s", f.name, len(f.content), hex.EncodeToString(content[:]))
		if marks && f.mode&0111 != 0 {
			sum.Write([]byte("\x00x"))
		}
		sum.Write([]byte("\n"))
	}
	return hex.EncodeToString(sum.Sum(nil))
}

var ordinaryIntake = intakeLimits{bytes: defaultSourceBytes, files: defaultSourceFiles}

func TestBuildSourceIsWrittenAgainFromScratch(t *testing.T) {
	before := time.Now().Add(-time.Second)
	input := entriesTar(t,
		tarEntry{name: "./", kind: tar.TypeDir, mode: 0777, when: entryTime},
		tarFile("./pom.xml", "<project/>"),
		tarEntry{name: "src/", kind: tar.TypeDir, mode: 0, when: entryTime},
		tarFile("src/main/java/App.java", "class App {}"),
		tarEntry{name: "mvnw", content: "#!/bin/sh\n", kind: tar.TypeReg, mode: 07777, when: entryTime},
		tarEntry{name: "epoch.txt", content: "x", kind: tar.TypeReg, mode: 0600, when: time.Unix(0, 0)},
		tarFile("src/empty", ""),
		tarFile(strings.Repeat("long/", 40)+"name", "deep"),
	)
	var out bytes.Buffer
	summary, err := cleanSource(bytes.NewReader(input), &out, ordinaryIntake)
	if err != nil {
		t.Fatal(err)
	}
	if summary.files != 6 || summary.bytes != int64(len("<project/>class App {}#!/bin/sh\nxdeep")) {
		t.Fatalf("%+v", summary)
	}
	headers := map[string]*tar.Header{}
	var order []string
	reader := tar.NewReader(&out)
	for {
		h, err := reader.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if headers[h.Name] != nil {
			t.Errorf("%s written twice", h.Name)
		}
		headers[h.Name], order = h, append(order, h.Name)
		if h.Uid != 1000 || h.Gid != 1000 || h.Uname != "" || len(h.PAXRecords) > 1 { // a long path needs one
			t.Errorf("%s: %d:%d %q %v", h.Name, h.Uid, h.Gid, h.Uname, h.PAXRecords)
		}
	}
	for name, want := range map[string]struct {
		kind byte
		mode int64
	}{
		"pom.xml": {tar.TypeReg, 0644}, "mvnw": {tar.TypeReg, 0755}, "epoch.txt": {tar.TypeReg, 0644}, "src/empty": {tar.TypeReg, 0644},
		"src/main/java/App.java": {tar.TypeReg, 0644}, strings.Repeat("long/", 40) + "name": {tar.TypeReg, 0644},
		// Also those the sender left out: what Docker makes by itself is root's.
		"src/": {tar.TypeDir, 0755}, "src/main/": {tar.TypeDir, 0755}, "src/main/java/": {tar.TypeDir, 0755}, "long/": {tar.TypeDir, 0755}, "long/long/": {tar.TypeDir, 0755},
	} {
		h := headers[name]
		if h == nil || h.Typeflag != want.kind || h.Mode != want.mode {
			t.Errorf("%s: %+v", name, h)
		}
	}
	for i, name := range order {
		for dir := filepath.Dir(strings.TrimSuffix(name, "/")); dir != "."; dir = filepath.Dir(dir) {
			if !slices.Contains(order[:i], dir+"/") {
				t.Errorf("%s comes before its directory %s", name, dir)
			}
		}
	}
	if !headers["pom.xml"].ModTime.Equal(entryTime) || !headers["mvnw"].ModTime.Equal(entryTime) {
		t.Errorf("times %s %s", headers["pom.xml"].ModTime, headers["mvnw"].ModTime)
	}
	// Maven does not copy resources whose time is the epoch, and says nothing.
	if when := headers["epoch.txt"].ModTime; when.Before(before) {
		t.Errorf("no real time: %s", when)
	}
	// Where no step will look at them, the times are what they are.
	out.Reset()
	if _, err := cleanSource(bytes.NewReader(input), &out, intakeLimits{bytes: ordinaryIntake.bytes, files: ordinaryIntake.files, anyTime: true}); err != nil {
		t.Fatal(err)
	}
	for reader := tar.NewReader(&out); ; {
		h, err := reader.Next()
		if err != nil {
			t.Fatal("epoch.txt is not there", err)
		}
		if h.Name == "epoch.txt" {
			if !h.ModTime.Equal(time.Unix(0, 0)) {
				t.Errorf("another time: %s", h.ModTime)
			}
			break
		}
	}
}

func TestBuildSourceDigestIsTheSnapshots(t *testing.T) {
	dir := t.TempDir()
	for name, content := range map[string]string{"a.txt": "1", "a/x": "2", "a/b.txt": "3", "a/b/y": "4", "B": "5", "a-c/z": "6", "nested/deep/file": ""} {
		p := filepath.Join(dir, "project", name)
		if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
	dir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	archive, digest, err := snapshot(dir, "project")
	if err != nil {
		t.Fatal(err)
	}
	summary, err := cleanSource(bytes.NewReader(archive), io.Discard, ordinaryIntake)
	if err != nil || !summary.matches(digest) || summary.files != 7 {
		t.Fatalf("%+v %v, snapshot digest %s", summary, err, digest)
	}
	// In whatever order the files come; and the order of the stream itself.
	files := []tarEntry{tarFile("a.txt", "1"), tarFile("B", "5"), tarFile("nested/deep/file", ""), tarFile("a/b/y", "4"), tarFile("a/x", "2"), tarFile("a-c/z", "6"), tarFile("a/b.txt", "3")}
	summary, err = cleanSource(bytes.NewReader(entriesTar(t, files...)), io.Discard, ordinaryIntake)
	if err != nil || !summary.matches(digest) || !summary.matches(entriesDigest(files...)) {
		t.Fatalf("%+v %v", summary, err)
	}
	for name, change := range map[string]func([]tarEntry) []tarEntry{
		"content": func(f []tarEntry) []tarEntry { f[1].content = "6"; return f },
		"name":    func(f []tarEntry) []tarEntry { f[1].name = "C"; return f },
		"missing": func(f []tarEntry) []tarEntry { return f[1:] },
		"more":    func(f []tarEntry) []tarEntry { return append(f, tarFile("z", "")) },
	} {
		summary, err := cleanSource(bytes.NewReader(entriesTar(t, change(slices.Clone(files))...)), io.Discard, ordinaryIntake)
		if err != nil || summary.matches(digest) {
			t.Errorf("%s: %+v %v", name, summary, err)
		}
	}
	if (sourceSummary{}).matches("") {
		t.Error("nothing matches nothing")
	}
}

// The digest may also say which files can be executed: what is built from them
// can be another thing.
func TestBuildSourceDigestMayMarkWhatCanBeExecuted(t *testing.T) {
	file := func(name, content string, mode int64) tarEntry {
		return tarEntry{name: name, content: content, mode: mode, kind: tar.TypeReg, when: entryTime}
	}
	summaryOf := func(files ...tarEntry) sourceSummary {
		t.Helper()
		summary, err := cleanSource(bytes.NewReader(entriesTar(t, files...)), io.Discard, ordinaryIntake)
		if err != nil {
			t.Fatal(err)
		}
		return summary
	}
	files := []tarEntry{file("cmd/app/main.go", "package main\n", 0644), file("cmd-line", "x", 0755), file("go.mod", "module svc\n", 0644), file("scripts/run.sh", "#!/bin/sh\n", 0755)}
	// The host and the acceptance scripts write them too. These were not made by
	// this code.
	const plain, marked = "b29a302a472c3eb3fd7ae858fb55003dd6156d1b7651225eb8a13894179e6bdb", "889e218a5293f454fa6de928852a216a6b5ca7d2883ba4b25ed0d4559a015503"
	if entriesDigest(files...) != plain || markedDigest(files...) != marked {
		t.Fatal("fixture", entriesDigest(files...), markedDigest(files...))
	}
	if s := summaryOf(files...); !s.matches(plain) || !s.matches(marked) {
		t.Errorf("%+v", s)
	}
	// In another order it has four: the stream's own, and that of a walk.
	backwards := slices.Clone(files)
	slices.Reverse(backwards)
	s := summaryOf(backwards...)
	for name, digest := range map[string]string{"plain, walked": plain, "marked, walked": marked, "plain, streamed": entriesDigest(backwards...), "marked, streamed": markedDigest(backwards...)} {
		if !s.matches(digest) {
			t.Errorf("%s: %+v", name, s)
		}
	}
	for _, other := range []string{"", "x", entriesDigest(files[1:]...), markedDigest(files[1:]...), markedDigest(files[2], files[0], files[1], files[3])} {
		if s.matches(other) {
			t.Errorf("%s: %+v", other, s)
		}
	}
	for mode, executable := range map[int64]bool{0644: false, 0600: false, 06644: false, 0: false, 0100: true, 0010: true, 0001: true, 0111: true, 0744: true, 07777: true} {
		s := summaryOf(file("run", "x", mode))
		if !s.matches(entriesDigest(file("run", "x", 0644))) || s.matches(markedDigest(file("run", "x", 0755))) != executable {
			t.Errorf("%o: %+v", mode, s)
		}
	}
	// What only differs in that is told apart by the marked one, whichever file it is.
	for i := range files {
		changed := slices.Clone(files)
		changed[i].mode ^= 0111
		if s := summaryOf(changed...); !s.matches(plain) || s.matches(marked) || !s.matches(markedDigest(changed...)) {
			t.Errorf("%s: %+v", files[i].name, s)
		}
	}
	// Without any both are one, and so they are with nothing but directories that
	// can be entered.
	none := []tarEntry{file("a/b", "1", 0644), {name: "c/", kind: tar.TypeDir, mode: 0777, when: entryTime}}
	if s := summaryOf(none...); !s.matches(markedDigest(none[0])) || markedDigest(none[0]) != entriesDigest(none[0]) {
		t.Errorf("%+v", s)
	}
}

func TestBuildSourceRefusesWhatIsNotAPlainTree(t *testing.T) {
	plain := tarFile("main.go", "package main")
	special := func(name string, kind byte, link string) tarEntry {
		return tarEntry{name: name, kind: kind, link: link, mode: 0644, when: entryTime}
	}
	for name, entries := range map[string][]tarEntry{
		"parent":                 {plain, tarFile("../outside", "x")},
		"parent in the middle":   {plain, tarFile("a/../../outside", "x")},
		"parent that goes back":  {plain, tarFile("a/../b", "x")},
		"absolute":               {plain, tarFile("/tmp/outside", "x")},
		"absolute directory":     {plain, special("/etc/", tar.TypeDir, "")},
		"backslash":              {plain, tarFile(`a\b`, "x")},
		"symbolic link":          {plain, special("link", tar.TypeSymlink, "/etc/passwd")},
		"hard link":              {plain, special("hard", tar.TypeLink, "main.go")},
		"device":                 {plain, special("device", tar.TypeChar, "")},
		"block device":           {plain, special("disk", tar.TypeBlock, "")},
		"pipe":                   {plain, special("pipe", tar.TypeFifo, "")},
		"the same file twice":    {plain, plain},
		"the same file, spelled": {plain, tarFile("./main.go", "other")},
		"a file as a directory":  {plain, tarFile("main.go/x", "x")},
		"a directory as a file":  {tarFile("a/x", "1"), tarFile("a", "2")},
		"directory over a file":  {plain, special("main.go/", tar.TypeDir, "")},
		"a name too long":        {plain, tarFile(strings.Repeat("n", 256), "x")},
		"a path too long":        {plain, tarFile(strings.Repeat("dir/", 300)+"x", "x")},
		"not text":               {plain, tarFile("caf\xe9", "x")},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := cleanSource(bytes.NewReader(entriesTar(t, entries...)), io.Discard, ordinaryIntake)
			requireCode(t, err, "INVALID_PROJECT_ROOT")
			t.Log(err)
		})
	}
	whole := entriesTar(t, plain, tarFile("b", strings.Repeat("x", 5000)))
	for name, data := range map[string][]byte{
		"nothing": nil, "an empty archive": entriesTar(t), "only directories": entriesTar(t, special("a/", tar.TypeDir, "")),
		"no archive": []byte(strings.Repeat("no tar at all ", 100)), "cut in a file": whole[:3000], "cut in a header": whole[:1100], "a zip": []byte("PK\x03\x04" + strings.Repeat("\x00", 600)),
	} {
		t.Run(name, func(t *testing.T) {
			_, err := cleanSource(bytes.NewReader(data), io.Discard, ordinaryIntake)
			requireCode(t, err, "INVALID_PROJECT_ROOT")
			t.Log(err)
		})
	}
}

func TestBuildSourceIsBounded(t *testing.T) {
	var many []tarEntry
	for i := range 11 {
		many = append(many, tarFile(fmt.Sprintf("f%d", i), "x"))
	}
	for name, tc := range map[string]struct {
		entries []tarEntry
		limits  intakeLimits
		limit   string
	}{
		"files":         {many, intakeLimits{bytes: 1 << 20, files: 10}, "files"},
		"bytes":         {[]tarEntry{tarFile("a", strings.Repeat("x", 600)), tarFile("b", strings.Repeat("x", 401))}, intakeLimits{bytes: 1000, files: 10}, "bytes"},
		"a single file": {[]tarEntry{tarFile("a", strings.Repeat("x", 1001))}, intakeLimits{bytes: 1000, files: 10}, "bytes"},
		"directories":   {[]tarEntry{tarFile("a/b/c/d/e/f/g/h/i/j/k/x", "x")}, intakeLimits{bytes: 1000, files: 10}, "files"},
	} {
		t.Run(name, func(t *testing.T) {
			var out bytes.Buffer
			_, err := cleanSource(bytes.NewReader(entriesTar(t, tc.entries...)), &out, tc.limits)
			requireCode(t, err, "SNAPSHOT_LIMIT_EXCEEDED")
			var typed *Error
			if !errors.As(err, &typed) || typed.Details["limit"] != tc.limit {
				t.Fatalf("%+v", typed)
			}
			if int64(out.Len()) > tc.limits.bytes+64<<10 {
				t.Fatalf("wrote %d bytes", out.Len())
			}
		})
	}
	// A header may claim any size; nothing is made of it but a refusal.
	claim := entriesTar(t, tarFile("a", "x"))
	copy(claim[124:136], "77777777777\x00") // 8 GiB, octal
	checksum := func(h []byte) {
		copy(h[148:156], "        ")
		sum := 0
		for _, b := range h[:512] {
			sum += int(b)
		}
		copy(h[148:156], fmt.Sprintf("%06o\x00 ", sum))
	}
	checksum(claim)
	_, err := cleanSource(bytes.NewReader(claim), io.Discard, ordinaryIntake)
	requireCode(t, err, "SNAPSHOT_LIMIT_EXCEEDED")
}

type brokenReader struct{ data io.Reader }

func (b brokenReader) Read(p []byte) (int, error) {
	n, err := b.data.Read(p)
	if err == io.EOF {
		err = errors.New("connection reset by peer 10.0.0.1")
	}
	return n, err
}

// A stream that stops is not a fault of the project.
func TestBuildSourceTellsAnInterruptedStreamFromABadArchive(t *testing.T) {
	data := entriesTar(t, tarFile("a", strings.Repeat("x", 5000)))
	_, err := cleanSource(brokenReader{bytes.NewReader(data[:3000])}, io.Discard, ordinaryIntake)
	var typed *Error
	if !errors.As(err, &typed) || typed.Code != "RUNNER_UNAVAILABLE" || !typed.Retryable || strings.Contains(typed.Message, "10.0.0.1") {
		t.Fatal(err)
	}
	// Nor is it when Docker does not take it.
	refused := errors.New("no space left on device")
	if _, err := cleanSource(bytes.NewReader(data), refusingWriter{refused}, ordinaryIntake); !errors.Is(err, refused) {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := cleanSource(&snapshotReader{ctx, bytes.NewReader(data)}, io.Discard, ordinaryIntake); !errors.As(err, &typed) || typed.Code != "RUNNER_UNAVAILABLE" {
		t.Fatal(err)
	}
}

type refusingWriter struct{ err error }

func (w refusingWriter) Write([]byte) (int, error) { return 0, w.err }
