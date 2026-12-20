package webservice

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// Names that are not text are to Python one surrogate for each byte.
func TestManifestNamesArePythons(t *testing.T) {
	names := []string{"a", "a/b.txt", `"`, `\`, "\b\f\n\r\t\x00\x01\x1f ~\x7f", "é", "\u0080", "日本語", "😀/x", " ", "￿", "\U0010ffff", "\xff", "a\xffb", "\xc3", "\xe2\x82", "\xe2\x82x", "\xed\xa0\x80", "\xed\xb3\xbf", "\xf0\x9f\x98", "\xf4\x90\x80\x80", "\xc0\xaf", "ÿ\xff", "�"}
	random := rand.New(rand.NewSource(1))
	for range 500 {
		name := make([]byte, 1+random.Intn(12))
		for i := range name {
			name[i] = byte(random.Intn(256))
		}
		names = append(names, string(name))
	}
	var hexes []string
	for _, name := range names {
		hexes = append(hexes, hex.EncodeToString([]byte(name)))
	}
	out, err := exec.Command(pythonForNetworkTest(t), "-I", "-c", "import json, sys\nfor h in json.loads(sys.argv[1]): print(json.dumps(bytes.fromhex(h).decode('utf-8', 'surrogateescape')))", mustJSON(t, hexes)).Output()
	if err != nil {
		t.Fatal(err)
	}
	for i, want := range strings.Split(strings.TrimSuffix(string(out), "\n"), "\n") {
		if got := string(appendPythonName(nil, names[i])); got != want {
			t.Errorf("%q: got %s, want %s", names[i], got, want)
		}
		if back, ok := pythonName([]byte(want)); !ok || back != names[i] {
			t.Errorf("%s is %q to us (%t), and was %q", want, back, ok, names[i])
		}
	}
	for text, want := range map[string]string{`"\/é😀"`: "/é😀", `""`: ""} {
		if name, ok := pythonName([]byte(text)); !ok || name != want {
			t.Errorf("%s: %q %t", text, name, ok)
		}
	}
	for _, text := range []string{``, `"`, `a`, `"a`, `a"`, `"\"`, `"\x"`, `"\u12"`, `"\u123g"`, `"\ud800"`, `"\ud800x"`, `"\ud800A"`, `"\udc00"`, `"\ud83d\ud83d"`, `"\udfff"`} {
		if name, ok := pythonName([]byte(text)); ok {
			t.Errorf("%s is taken for %q", text, name)
		}
	}
}

// The digest of a tree is the same whoever computes it: the one that collects it,
// and the one that has only its files.
func TestManifestIsTheCollectors(t *testing.T) {
	root, result := t.TempDir(), t.TempDir()
	buildTree(t, root, map[string]string{"a/b/c.txt": "x", "a-b": "x run", "a/empty/": "", "ä ö/ü.txt": "y", "quote\"\\.txt": "z", "zero": "", "bin/tool": "x #!/bin/sh\n", "ignored/x": "x"})
	done, code := runHelper(t, pythonCollect, map[string]any{"source": root, "result": result, "include": []string{"a", "a-b", "ä ö/*", "*.txt", "zero", "bin/tool"}, "entry": "bin/tool", "max_bytes": 1 << 20, "max_files": 50, "max_depth": 32})
	if code != 0 {
		t.Fatal(done)
	}
	text, err := os.ReadFile(filepath.Join(result, treeManifest))
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := parseManifest(text)
	if err != nil {
		t.Fatal(err)
	}
	if len(parsed.directories) != 3 || len(parsed.files) != 6 {
		t.Fatalf("%s", text)
	}
	// In whatever order they come.
	rand.New(rand.NewSource(2)).Shuffle(len(parsed.files), func(i, j int) { parsed.files[i], parsed.files[j] = parsed.files[j], parsed.files[i] })
	slices.Reverse(parsed.directories)
	var again bytes.Buffer
	if err := parsed.writeManifest(&again); err != nil || again.String() != string(text) || parsed.digest() != done["digest"] {
		t.Errorf("got  %s\nwant %s", again.String(), text)
	}
	// Docker's archive of the files is what becomes the archive.
	var docker bytes.Buffer
	w := tar.NewWriter(&docker)
	if err := os.Remove(filepath.Join(result, treeManifest)); err != nil {
		t.Fatal(err)
	}
	if err := w.AddFS(os.DirFS(result)); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	var archive bytes.Buffer
	if err := parsed.copyTo(&archive, &docker, storedResult); err != nil {
		t.Fatal(err)
	}
	back, err := readTree(bytes.NewReader(archive.Bytes()))
	if err != nil || back.digest() != done["digest"] {
		t.Errorf("%v %+v", err, back)
	}
}

func TestManifestsThatAreNoneAreRefused(t *testing.T) {
	const file = `["a",false,1,"e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"]`
	for text, ok := range map[string]bool{
		`{"directories":[],"files":[]}`:                          true,
		`{"directories":["d","d/e"],"files":[` + file + `]}`:     true,
		`{"directories":[],"files":[` + file + `,` + file + `]}`: true,
		``:                                              false,
		`{}`:                                            false,
		`{"directories":[],"files":[]} `:                false,
		`{"directories":[],"files":[]`:                  false,
		`{"directories": [],"files":[]}`:                false,
		`{"files":[],"directories":[]}`:                 false,
		`{"directories":["d",],"files":[]}`:             false,
		`{"directories":["d""e"],"files":[]}`:           false,
		`{"directories":["d],"files":[]}`:               false,
		`{"directories":[1],"files":[]}`:                false,
		`{"directories":["/d"],"files":[]}`:             false,
		`{"directories":[".."],"files":[]}`:             false,
		`{"directories":["../d"],"files":[]}`:           false,
		`{"directories":["d/../e"],"files":[]}`:         false,
		`{"directories":["d/"],"files":[]}`:             false,
		`{"directories":["."],"files":[]}`:              false,
		`{"directories":[""],"files":[]}`:               false,
		`{"directories":["d\u0000"],"files":[]}`:        false,
		`{"directories":[],"files":[` + file[1:] + `]}`: false,
		`{"directories":[],"files":[` + file + `,]}`:    false,
		strings.Replace(`{"directories":[],"files":[`+file+`]}`, "false", "null", 1):      false,
		strings.Replace(`{"directories":[],"files":[`+file+`]}`, ",1,", ",-1,", 1):        false,
		strings.Replace(`{"directories":[],"files":[`+file+`]}`, ",1,", ",1.5,", 1):       false,
		strings.Replace(`{"directories":[],"files":[`+file+`]}`, ",1,", ",,", 1):          false,
		strings.Replace(`{"directories":[],"files":[`+file+`]}`, "e3b0", "E3B0", 1):       false,
		strings.Replace(`{"directories":[],"files":[`+file+`]}`, `b855"`, `b8"`, 1):       false,
		strings.Replace(`{"directories":[],"files":[`+file+`]}`, `b855"]`, `b855",1]`, 1): false,
	} {
		if _, err := parseManifest([]byte(text)); ok != (err == nil) {
			t.Errorf("%s: %v", text, err)
		}
	}
	// Wherever it breaks off.
	whole := `{"directories":["d","😀"],"files":[` + file + `,` + file + `]}`
	for i := range len(whole) {
		if got, err := parseManifest([]byte(whole[:i])); err == nil {
			t.Errorf("%s: %+v", whole[:i], got)
		}
	}
}

func TestWalkOrder(t *testing.T) {
	names := []string{"B", "a", "a/b", "a/b/c", "a/b-c", "a/c", "a-b", "a-b/x", "a.txt", "ab", "é"}
	for i, a := range names {
		for j, b := range names {
			if got := walkOrder(a, b); (got < 0) != (i < j) || (got == 0) != (i == j) {
				t.Errorf("%s, %s: %d", a, b, got)
			}
		}
	}
}

// aTree is a tree with what Docker's archive of it has.
type aTree struct {
	fakeTree
	digest string
	want   []string // of the archive that is given
}

func sha(content string) string {
	sum := sha256.Sum256([]byte(content))
	return hex.EncodeToString(sum[:])
}

var treeTime = time.Date(2026, 3, 4, 5, 6, 7, 800, time.UTC)

func dockerFile(name, content string, mode int64) tar.Header {
	return tar.Header{Name: treeFiles + "/" + name, Typeflag: tar.TypeReg, Mode: mode, Uid: 1000, Gid: 1000, ModTime: treeTime, PAXRecords: map[string]string{"POGO.content": content}}
}

func newTree() aTree {
	contents := tree{
		directories: []string{"a", "a-x", "a/empty", "z-empty", "ö-empty"},
		files:       []treeFile{{"a-b", false, 4, sha("dash")}, {"a/b/c.txt", false, 3, sha("abc")}, {"bin/run", true, 2, sha("#!")}, {"zero", false, 0, sha("")}, {"é\xff", false, 1, sha("e")}},
	}
	var manifest bytes.Buffer
	_ = contents.writeManifest(&manifest)
	return aTree{
		fakeTree: fakeTree{manifest: manifest.String(), files: []tar.Header{
			{Name: "files/a/", Typeflag: tar.TypeDir, Mode: 0755}, {Name: "files/a/b/", Typeflag: tar.TypeDir, Mode: 0755}, dockerFile("a/b/c.txt", "abc", 0644),
			dockerFile("a-b", "dash", 0644), {Name: "files/bin/", Typeflag: tar.TypeDir, Mode: 0755}, dockerFile("bin/run", "#!", 0755), dockerFile("zero", "", 0644), dockerFile("é\xff", "e", 0644),
		}},
		digest: contents.digest(),
		want: []string{
			"d 755 a/", "- 644 a/b/c.txt abc", "d 755 a/empty/", "- 644 a-b dash", "d 755 a-x/", "- 755 bin/run #!", "d 755 z-empty/", "- 644 zero ", "- 644 é\xff e", "d 755 ö-empty/",
		},
	}
}

// bigTree has one file, which takes more than one buffer.
func bigTree() aTree {
	content := strings.Repeat("0123456789abcdef", 2<<20/16)
	contents := tree{files: []treeFile{{"big", false, int64(len(content)), sha(content)}}}
	var manifest bytes.Buffer
	_ = contents.writeManifest(&manifest)
	return aTree{fakeTree: fakeTree{manifest: manifest.String(), files: []tar.Header{dockerFile("big", content, 0644)}}, digest: contents.digest(), want: []string{"- 644 big " + content}}
}

func listTree(t *testing.T, archive io.Reader) (entries []string, err error) {
	t.Helper()
	for reader := tar.NewReader(archive); ; {
		h, err := reader.Next()
		if err == io.EOF {
			// Who reads an archive need not look at what comes after its end.
			return entries, nil
		}
		if err != nil {
			return entries, err
		}
		content, err := io.ReadAll(reader)
		if err != nil {
			return entries, err
		}
		if h.Typeflag == tar.TypeDir {
			entries = append(entries, fmt.Sprintf("d %o %s", h.Mode, h.Name))
			continue
		}
		if h.Typeflag != tar.TypeReg || !h.ModTime.Equal(treeTime.Truncate(time.Second)) || h.Uid != 0 || h.Gid != 0 || h.Uname != "" {
			t.Errorf("%+v", h)
		}
		entries = append(entries, fmt.Sprintf("- %o %s %s", h.Mode, h.Name, content))
	}
}

// What an archive of a tree may not be taken for.
var damagedTrees = map[string]func(tree *aTree){
	"another content":   func(tree *aTree) { tree.files[2].PAXRecords["POGO.content"] = "abd" },
	"a longer file":     func(tree *aTree) { tree.files[2].PAXRecords["POGO.content"] = "abcd" },
	"a shorter file":    func(tree *aTree) { tree.files[5].PAXRecords["POGO.content"] = "#" },
	"not executable":    func(tree *aTree) { tree.files[5].Mode = 0644 },
	"executable":        func(tree *aTree) { tree.files[3].Mode = 0755 },
	"a file too few":    func(tree *aTree) { tree.files = tree.files[:7] },
	"the first is gone": func(tree *aTree) { tree.files = slices.Delete(tree.files, 2, 3) },
	"a file too many":   func(tree *aTree) { tree.files = append(tree.files, dockerFile("zz", "", 0644)) },
	"a file twice":      func(tree *aTree) { tree.files = append(tree.files, tree.files[7]) },
	"a link": func(tree *aTree) {
		tree.files[6] = tar.Header{Name: "files/zero", Typeflag: tar.TypeSymlink, Linkname: "/etc/passwd"}
	},
	"a hard link": func(tree *aTree) {
		tree.files[6] = tar.Header{Name: "files/zero", Typeflag: tar.TypeLink, Linkname: "files/a-b"}
	},
	"a pipe":             func(tree *aTree) { tree.files[6] = tar.Header{Name: "files/zero", Typeflag: tar.TypeFifo, Mode: 0644} },
	"outside":            func(tree *aTree) { tree.files[6].Name = "zero" },
	"above":              func(tree *aTree) { tree.files[6].Name = "files/../zero" },
	"no files":           func(tree *aTree) { tree.files = nil },
	"another manifest":   func(tree *aTree) { tree.manifest = strings.Replace(tree.manifest, "zero", "Zero", 1) },
	"no manifest":        func(tree *aTree) { tree.manifest = "" },
	"a manifest cut off": func(tree *aTree) { tree.manifest = tree.manifest[:100] },
	"too long a manifest": func(tree *aTree) {
		tree.manifest += strings.Repeat(" ", maxTreeManifest)
		tree.digest = sha(tree.manifest)
	},
}

// What may go wrong without the tree's being at fault.
var brokenArchives = map[string]func(w http.ResponseWriter, r *http.Request, files []byte){
	"Docker breaks off": func(w http.ResponseWriter, r *http.Request, files []byte) {
		_, _ = w.Write(files[:len(files)-1024-512])
	},
	"Docker breaks off in a file": func(w http.ResponseWriter, r *http.Request, files []byte) { _, _ = w.Write(files[:512*6+100]) },
	"Docker sends nothing":        func(w http.ResponseWriter, r *http.Request, files []byte) {},
	"Docker sends something else": func(w http.ResponseWriter, r *http.Request, files []byte) {
		_, _ = io.WriteString(w, strings.Repeat("x", 2048))
	},
	"Docker's connection is cut": func(w http.ResponseWriter, r *http.Request, files []byte) {
		_, _ = w.Write(files[:512*6+100])
		w.(http.Flusher).Flush()
		panic(http.ErrAbortHandler)
	},
	"Docker lists in another order": func(w http.ResponseWriter, r *http.Request, files []byte) {
		// The second file before the first.
		_, _ = w.Write(slices.Concat(files[:512*3], files[512*5:512*7], files[512*3:512*5], files[512*7:]))
	},
}

// storeTree makes a tree the result of a build.
func storeTree(t *testing.T, r *DockerRunner, f *fakeBuilds, tree aTree, argv ...string) BuildRequest {
	t.Helper()
	f.mu.Lock()
	f.collect = func(map[string]any) (int, any) {
		return 0, map[string]any{"digest": tree.digest, "bytes": 10, "files": 5, "entry": "app", "left": 0, "left_names": []string{}}
	}
	f.mu.Unlock()
	req := buildRequestOf(nil, argv...)
	if build := buildNow(t, r, req); build.State != BuildSucceeded {
		t.Fatalf("%s", mustJSON(t, build))
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.trees[r.buildName(req.BuildID)+"-out"] = &tree.fakeTree
	return req
}

func TestArtifactIsStreamed(t *testing.T) {
	r, f := newFakeBuilds(t, nil)
	tree := newTree()
	req := storeTree(t, r, f, tree)
	client, server, _ := buildRPC(t, r)
	for name, from := range map[string]ArtifactReader{"runner": r, "client": client} {
		content, err := from.ReadArtifact(context.Background(), req.Owner, tree.digest)
		if err != nil {
			t.Fatal(name, err)
		}
		entries, err := listTree(t, content)
		if err != nil || !slices.Equal(entries, tree.want) {
			t.Errorf("%s: %v\ngot  %q\nwant %q", name, err, entries, tree.want)
		}
		if rest, err := io.ReadAll(content); err != nil || len(bytes.Trim(rest, "\x00")) != 0 {
			t.Errorf("%s: %v %q", name, err, rest)
		}
		if err := content.Close(); err != nil {
			t.Error(err)
		}
		if n, err := content.Read(make([]byte, 1)); n != 0 || err == nil {
			t.Errorf("%s: read %d after it was closed", name, n)
		}
	}
	// The whole of it is an archive, and so many bytes whoever asks.
	res := postRunner(t, server, "artifact-content", map[string]string{"owner": req.Owner, "digest": tree.digest})
	defer res.Body.Close()
	data, err := io.ReadAll(res.Body)
	if err != nil || res.StatusCode != 200 || res.Header.Get("Content-Type") != "application/x-tar" || len(data)%512 != 0 {
		t.Errorf("%d %v %d %v", res.StatusCode, res.Header, len(data), err)
	}
	if containers, _ := f.present(); len(containers) != 0 {
		t.Errorf("left %v", containers)
	}
	for _, c := range f.ever {
		if c.labels[roleLabel] == roleTreeRead && (c.started || c.host()["NetworkMode"] != "none" || c.volumeOf() != r.buildName(req.BuildID)+"-out") {
			t.Errorf("%s: started %t, %v", c.name, c.started, c.host())
		}
	}
}

func postRunner(t *testing.T, server *httptest.Server, action string, input any) *http.Response {
	t.Helper()
	req, err := http.NewRequest("POST", server.URL+"/v1/runner/"+action, strings.NewReader(mustJSON(t, input)))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+strings.Repeat("f", 32))
	res, err := server.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

// readAll reads an archive as somebody does who does not look beyond its end.
func readAll(t *testing.T, from ArtifactReader, owner, digest string) ([]string, error) {
	t.Helper()
	content, err := from.ReadArtifact(context.Background(), owner, digest)
	if err != nil {
		return nil, err
	}
	defer content.Close()
	return listTree(t, content)
}

func TestDamagedArtifactIsNotStreamedAsIfItWereWhole(t *testing.T) {
	for name, damage := range damagedTrees {
		t.Run(name, func(t *testing.T) {
			r, f := newFakeBuilds(t, nil)
			tree := newTree()
			damage(&tree)
			tree.fakeTree.files = slices.Clone(tree.fakeTree.files)
			req := storeTree(t, r, f, tree)
			client, _, _ := buildRPC(t, r)
			for who, from := range map[string]ArtifactReader{"runner": r, "client": client} {
				entries, err := readAll(t, from, req.Owner, tree.digest)
				if err == nil {
					t.Fatalf("%s: %q", who, entries)
				}
				requireCode(t, err, CodeArtifactInvalid)
			}
			if containers, _ := f.present(); len(containers) != 0 {
				t.Errorf("left %v", containers)
			}
		})
	}
	for name, write := range brokenArchives {
		t.Run(name, func(t *testing.T) {
			r, f := newFakeBuilds(t, nil)
			tree := newTree()
			tree.write = write
			req := storeTree(t, r, f, tree)
			client, _, _ := buildRPC(t, r)
			if entries, err := readAll(t, r, req.Owner, tree.digest); err == nil || errors.As(err, new(*Error)) {
				t.Errorf("%q %v", entries, err)
			}
			entries, err := readAll(t, client, req.Owner, tree.digest)
			var typed *Error
			if !errors.As(err, &typed) || typed.Code != "RUNNER_UNAVAILABLE" || !typed.Retryable {
				t.Errorf("%q %v", entries, err)
			}
			if containers, _ := f.present(); len(containers) != 0 {
				t.Errorf("left %v", containers)
			}
		})
	}
}

func TestArtifactThatIsNotThereIsNotStreamed(t *testing.T) {
	r, f := newFakeBuilds(t, nil)
	tree := newTree()
	req := storeTree(t, r, f, tree)
	client, _, _ := buildRPC(t, r)
	for name, call := range map[string][2]string{"another's": {"somebody else", tree.digest}, "another digest": {req.Owner, sha("x")}, "no digest": {req.Owner, "x"}, "no owner": {"", tree.digest}, "a path": {req.Owner, "../" + tree.digest[3:]}} {
		for who, from := range map[string]ArtifactReader{"runner": r, "client": client} {
			_, err := readAll(t, from, call[0], call[1])
			if t.Run(name+"/"+who, func(t *testing.T) { requireCode(t, err, CodeArtifactInvalid) }); t.Failed() {
				t.Log(err)
			}
		}
	}
	f.mu.Lock()
	made := len(f.ever)
	labels := f.volumes[r.buildName(req.BuildID)+"-out"]
	delete(f.volumes, r.buildName(req.BuildID)+"-out")
	f.mu.Unlock()
	_, err := readAll(t, client, req.Owner, tree.digest)
	requireCode(t, err, CodeArtifactInvalid)
	f.mu.Lock()
	labels["pogo.web.owner"] = digestID("somebody else")
	f.volumes[r.buildName(req.BuildID)+"-out"] = labels
	f.mu.Unlock()
	if entries, err := readAll(t, client, req.Owner, tree.digest); err == nil {
		t.Errorf("another's volume: %q", entries)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.ever) != made {
		t.Errorf("%d containers were made to look", len(f.ever)-made)
	}
}

// A result may be deleted, and swept, while it is read. It is read to its end, and
// gone after that.
func TestArtifactStaysWhileItIsStreamed(t *testing.T) {
	r, f := newFakeBuilds(t, nil)
	tree := newTree()
	half, rest := make(chan struct{}), make(chan struct{})
	tree.write = func(w http.ResponseWriter, r *http.Request, files []byte) {
		_, _ = w.Write(files[:512*7])
		w.(http.Flusher).Flush()
		close(half)
		<-rest
		_, _ = w.Write(files[512*7:])
	}
	req := storeTree(t, r, f, tree)
	volume := r.buildName(req.BuildID) + "-out"
	content, err := r.ReadArtifact(context.Background(), req.Owner, tree.digest)
	if err != nil {
		t.Fatal(err)
	}
	defer content.Close()
	<-half
	if err := r.DeleteArtifact(context.Background(), req.Owner, tree.digest); err != nil {
		t.Fatal(err)
	}
	r.builds.swept = time.Time{}
	if err := r.ReconcileBuilds(context.Background()); err != nil {
		t.Fatal(err)
	}
	if containers, volumes := f.present(); len(containers) != 1 || !slices.Contains(volumes, volume) {
		t.Fatalf("%v %v", containers, volumes)
	}
	_, err = r.ReadArtifact(context.Background(), req.Owner, tree.digest)
	requireCode(t, err, CodeArtifactInvalid)
	close(rest)
	if entries, err := listTree(t, content); err != nil || !slices.Equal(entries, tree.want) {
		t.Errorf("%v %q", err, entries)
	}
	if _, err := io.Copy(io.Discard, content); err != nil {
		t.Error(err)
	}
	if containers, volumes := f.present(); len(containers) != 0 || slices.Contains(volumes, volume) {
		t.Errorf("left %v %v", containers, volumes)
	}
}

// Nor is one that was made again meanwhile, by another build, taken away.
func TestArtifactThatIsMadeAgainWhileItIsStreamedStays(t *testing.T) {
	r, f := newFakeBuilds(t, nil)
	tree := newTree()
	half, rest := make(chan struct{}), make(chan struct{})
	tree.write = func(w http.ResponseWriter, r *http.Request, files []byte) {
		w.(http.Flusher).Flush()
		close(half)
		<-rest
		_, _ = w.Write(files)
	}
	first := storeTree(t, r, f, tree)
	content, err := r.ReadArtifact(context.Background(), first.Owner, tree.digest)
	if err != nil {
		t.Fatal(err)
	}
	defer content.Close()
	<-half
	if err := r.DeleteArtifact(context.Background(), first.Owner, tree.digest); err != nil {
		t.Fatal(err)
	}
	tree.write = nil
	second := storeTree(t, r, f, tree)
	close(rest)
	if _, err := io.Copy(io.Discard, content); err != nil {
		t.Fatal(err)
	}
	if _, volumes := f.present(); slices.Contains(volumes, r.buildName(first.BuildID)+"-out") || !slices.Contains(volumes, r.buildName(second.BuildID)+"-out") {
		t.Errorf("%v", volumes)
	}
	if entries, err := readAll(t, r, second.Owner, tree.digest); err != nil || len(entries) != len(tree.want) {
		t.Errorf("%v %v", entries, err)
	}
}

// Who stops reading, or goes away, leaves nothing.
func TestArtifactReaderIsRemovedWhenNobodyReads(t *testing.T) {
	for name, stop := range map[string]func(content io.ReadCloser, cancel func()){
		"closed": func(content io.ReadCloser, cancel func()) { _ = content.Close() },
		"cancelled": func(content io.ReadCloser, cancel func()) {
			cancel()
			if _, err := io.Copy(io.Discard, content); !errors.Is(err, context.Canceled) {
				t.Errorf("%v", err)
			}
		},
	} {
		for _, through := range []string{"runner", "client"} {
			t.Run(name+"/"+through, func(t *testing.T) {
				r, f := newFakeBuilds(t, nil)
				tree := bigTree()
				tree.write = func(w http.ResponseWriter, r *http.Request, files []byte) {
					_, _ = w.Write(files[:1<<20])
					w.(http.Flusher).Flush()
					<-r.Context().Done()
				}
				req := storeTree(t, r, f, tree)
				var from ArtifactReader = r
				if through == "client" {
					from, _, _ = buildRPC(t, r)
				}
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				content, err := from.ReadArtifact(ctx, req.Owner, tree.digest)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := io.ReadFull(content, make([]byte, 700)); err != nil {
					t.Fatal(err)
				}
				stop(content, cancel)
				soon(t, "left alone", func() bool { containers, _ := f.present(); return len(containers) == 0 })
				_ = content.Close()
			})
		}
	}
}

func TestStoppingRunnerEndsItsStreams(t *testing.T) {
	r, f := newFakeBuilds(t, nil)
	tree := newTree()
	half := make(chan struct{})
	tree.write = func(w http.ResponseWriter, r *http.Request, files []byte) {
		_, _ = w.Write(files[:512*7])
		w.(http.Flusher).Flush()
		close(half)
		<-r.Context().Done()
	}
	req := storeTree(t, r, f, tree)
	content, err := r.ReadArtifact(context.Background(), req.Owner, tree.digest)
	if err != nil {
		t.Fatal(err)
	}
	<-half
	closed := make(chan error, 1)
	go func() { closed <- r.Close() }()
	if entries, err := listTree(t, content); err == nil {
		t.Errorf("%q", entries)
	}
	if err := <-closed; err != nil {
		t.Error(err)
	}
	if containers, _ := f.present(); len(containers) != 0 {
		t.Errorf("left %v", containers)
	}
	_, err = r.ReadArtifact(context.Background(), req.Owner, tree.digest)
	requireCode(t, err, "RUNNER_UNAVAILABLE")
}

// meanwhile does something just before a request is made.
type meanwhile struct {
	http.RoundTripper
	do func(r *http.Request)
}

func (m meanwhile) RoundTrip(r *http.Request) (*http.Response, error) {
	m.do(r)
	return m.RoundTripper.RoundTrip(r)
}

// It is not deleted between being found and being held: Docker would make an
// empty volume in its place.
func TestArtifactIsNotDeletedBeforeItIsHeld(t *testing.T) {
	for _, when := range []string{"/volumes/", "-read-"} {
		t.Run(when, func(t *testing.T) {
			r, f := newFakeBuilds(t, nil)
			tree := newTree()
			req := storeTree(t, r, f, tree)
			deleted := make(chan error, 1)
			var begun atomic.Bool
			r.http.Transport = meanwhile{r.http.Transport, func(q *http.Request) {
				if strings.Contains(q.URL.Path+q.URL.RawQuery, when) && begun.CompareAndSwap(false, true) {
					go func() { deleted <- r.DeleteArtifact(context.Background(), req.Owner, tree.digest) }()
					time.Sleep(200 * time.Millisecond)
				}
			}}
			content, err := r.ReadArtifact(context.Background(), req.Owner, tree.digest)
			if err != nil {
				t.Fatal(err)
			}
			defer content.Close()
			if err := <-deleted; err != nil {
				t.Error(err)
			}
			if entries, err := listTree(t, content); err != nil || !slices.Equal(entries, tree.want) {
				t.Errorf("%v %q", err, entries)
			}
			if _, err := io.Copy(io.Discard, content); err != nil {
				t.Error(err)
			}
			if _, volumes := f.present(); slices.Contains(volumes, r.buildName(req.BuildID)+"-out") {
				t.Errorf("%v", volumes)
			}
		})
	}
}

// What has to be known of very many files is known of one tree at a time.
func TestOneLargeTreeIsReadAtATime(t *testing.T) {
	r, f := newFakeBuilds(t, nil)
	ctx := context.Background()
	const files = 60_000
	var manifest strings.Builder
	manifest.WriteString(`{"directories":[],"files":[`)
	var headers []tar.Header
	for i := range files {
		if i > 0 {
			manifest.WriteByte(',')
		}
		fmt.Fprintf(&manifest, `["%06d",false,0,"%s"]`, i, sha(""))
		headers = append(headers, dockerFile(fmt.Sprintf("%06d", i), "", 0644))
	}
	manifest.WriteString("]}")
	if manifest.Len() <= largeTreeManifest {
		t.Fatal("it is not large")
	}
	tree := aTree{fakeTree: fakeTree{manifest: manifest.String(), files: headers}, digest: sha(manifest.String())}
	req := storeTree(t, r, f, tree)
	small := newTree()
	storeTree(t, r, f, small, "go", "build", "./small")
	first, err := r.ReadArtifact(ctx, req.Owner, tree.digest)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		_, err = r.ReadArtifact(ctx, req.Owner, tree.digest)
		var typed *Error
		if !errors.As(err, &typed) || typed.Code != "RUNNER_CAPACITY" || !typed.Retryable {
			t.Fatal(err)
		}
	}
	if _, err := readAll(t, r, req.Owner, small.digest); err != nil {
		t.Error(err)
	}
	if err := first.Close(); err != nil {
		t.Error(err)
	}
	// Read to its end, refused, or broken off: after that there is place for another.
	for range 2 {
		content, err := r.ReadArtifact(ctx, req.Owner, tree.digest)
		if err != nil {
			t.Fatal(err)
		}
		if n, err := io.Copy(io.Discard, content); err != nil || n < files*512 {
			t.Errorf("%d %v", n, err)
		}
		_ = content.Close()
	}
	f.mu.Lock()
	for _, stored := range f.trees {
		if len(stored.files) == files {
			stored.manifest = "x" + stored.manifest[1:]
		}
	}
	f.mu.Unlock()
	for range 2 {
		if _, err := r.ReadArtifact(ctx, req.Owner, tree.digest); code(err) != CodeArtifactInvalid {
			t.Error(err)
		}
	}
	if len(r.builds.large) > 0 {
		t.Error("it is still held")
	}
}

// What Docker did not remove when it was read is removed by a later look.
func TestReaderThatWasNotRemovedIsRemovedLater(t *testing.T) {
	r, f := newFakeBuilds(t, nil)
	tree := newTree()
	req := storeTree(t, r, f, tree)
	refuse := true
	f.mu.Lock()
	f.refuse = func(method, endpoint string) int {
		if refuse && method == "DELETE" && strings.Contains(endpoint, "-read-") {
			return 500
		}
		return 0
	}
	f.mu.Unlock()
	if entries, err := readAll(t, r, req.Owner, tree.digest); err != nil || len(entries) != len(tree.want) {
		t.Fatalf("%v %q", err, entries)
	}
	f.mu.Lock()
	refuse = false
	f.mu.Unlock()
	if containers, _ := f.present(); len(containers) != 1 {
		t.Fatalf("%v", containers)
	}
	if err := r.ReconcileBuilds(context.Background()); err != nil {
		t.Fatal(err)
	}
	if containers, _ := f.present(); len(containers) != 0 {
		t.Errorf("left %v", containers)
	}
}

// A runner that was killed leaves what it read through. The next one removes it,
// and nobody else's.
func TestReadersOfAnEarlierRunnerAreRemoved(t *testing.T) {
	r, f := newFakeBuilds(t, nil)
	tree := newTree()
	req := storeTree(t, r, f, tree)
	name, drop, err := r.openReader(context.Background(), r.buildName(req.BuildID)+"-out", map[string]string{managedLabel: "true", "pogo.web.installation": r.opts.Installation})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(drop)
	f.mu.Lock()
	for id, labels := range map[string]map[string]string{
		"foreign-read-1": {managedLabel: "true", "pogo.web.installation": "another", roleLabel: roleTreeRead},
		"odd-read-1":     {managedLabel: "true", "pogo.web.installation": "qa-install", roleLabel: "something else"},
	} {
		f.made[id] = &fakeBuildContainer{f: f, name: id, labels: labels, body: map[string]any{"HostConfig": map[string]any{}}, killed: make(chan struct{}), changed: make(chan struct{})}
		f.here[id] = true
	}
	f.mu.Unlock()
	if err := r.ReconcileBuilds(context.Background()); err != nil {
		t.Fatal(err)
	}
	if containers, _ := f.present(); !slices.Equal(containers, []string{"foreign-read-1", "odd-read-1", name}) {
		t.Fatalf("%v", containers)
	}
	if err := f.runner(left(t, r)).ReconcileBuilds(context.Background()); err != nil {
		t.Fatal(err)
	}
	if containers, _ := f.present(); !slices.Equal(containers, []string{"foreign-read-1", "odd-read-1"}) {
		t.Errorf("%v", containers)
	}
}

// slowReader is an ArtifactReader whose streams do not end before they are told to.
type slowReader struct {
	rpcBuilder
	content func() (io.ReadCloser, error)
}

func (s *slowReader) ReadArtifact(context.Context, string, string) (io.ReadCloser, error) {
	return s.content()
}

type failing struct {
	io.Reader
	err error
}

func (f failing) Read(p []byte) (int, error) {
	n, err := f.Reader.Read(p)
	if err == io.EOF {
		err = f.err
	}
	return n, err
}

func archiveOfTree(t *testing.T, tree aTree) []byte {
	t.Helper()
	parsed, err := parseManifest([]byte(tree.manifest))
	if err != nil {
		t.Fatal(err)
	}
	var archive bytes.Buffer
	if err := parsed.copyTo(&archive, bytes.NewReader(archiveOf(t, tree.files...)), storedResult); err != nil {
		t.Fatal(err)
	}
	return archive.Bytes()
}

// The client says how a stream ended, also when it looks whole, and what it was
// told before all of it was there.
func TestRunnerRPCStreamsEndAsTheyDo(t *testing.T) {
	tree := newTree()
	archive := archiveOfTree(t, tree)
	for name, tc := range map[string]struct {
		content []byte
		err     error
		code    string
	}{
		"whole":                    {archive, nil, ""},
		"refused":                  {archive[:700], Fail("ARTIFACT_INVALID", "damaged: é"), "ARTIFACT_INVALID"},
		"refused at its end":       {archive, Fail("ARTIFACT_INVALID", "damaged: é"), "ARTIFACT_INVALID"},
		"failed":                   {archive[:700], errors.New("a secret of the runner's"), "RUNNER_UNAVAILABLE"},
		"failed at its end":        {archive, errors.New("a secret of the runner's"), "RUNNER_UNAVAILABLE"},
		"failed at once":           {nil, errors.New("a secret of the runner's"), "RUNNER_UNAVAILABLE"},
		"refused at once":          {nil, Fail("ARTIFACT_INVALID", "damaged"), "ARTIFACT_INVALID"},
		"short":                    {archive[:len(archive)-1024-1024], nil, "ARTIFACT_INVALID"},
		"nothing":                  {nil, nil, "ARTIFACT_INVALID"},
		"no archive":               {bytes.Repeat([]byte("x"), 4096), nil, "ARTIFACT_INVALID"},
		"another one":              {bytes.Replace(archive, []byte("abc"), []byte("abd"), 2), nil, "ARTIFACT_INVALID"},
		"more than it":             {slices.Concat(archive, bytes.Repeat([]byte("x"), 2048)), nil, ""},
		"without the blocks after": {archive[:len(archive)-1024], nil, ""},
	} {
		t.Run(name, func(t *testing.T) {
			backend := &slowReader{content: func() (io.ReadCloser, error) {
				return io.NopCloser(failing{bytes.NewReader(tc.content), cmpErr(tc.err)}), nil
			}}
			client, server, _ := buildRPC(t, backend)
			entries, err := readAll(t, client, "owner", tree.digest)
			if tc.code == "" {
				if err != nil || !slices.Equal(entries, tree.want) {
					t.Errorf("%v %q", err, entries)
				}
			} else {
				requireCode(t, err, tc.code)
				var typed *Error
				if errors.As(err, &typed); typed.Retryable != (tc.code == "RUNNER_UNAVAILABLE") || strings.Contains(typed.Message, "secret") || strings.Contains(typed.Message, "damaged") != strings.Contains(fmt.Sprint(tc.err), "damaged") {
					t.Errorf("%+v", typed)
				}
			}
			// Who knows nothing of trailers takes it for whole only if there is
			// something to be said of it.
			res := postRunner(t, server, "artifact-content", map[string]string{"owner": "owner", "digest": tree.digest})
			defer res.Body.Close()
			_, err = io.ReadAll(res.Body)
			said := res.Trailer.Get(streamTrailer)
			if cut := tc.code == "RUNNER_UNAVAILABLE"; cut != (err != nil) || !cut && (said == streamWhole) != (tc.err == nil) || cut && said != "" {
				t.Errorf("%v: %q", err, said)
			}
		})
	}
}

func cmpErr(err error) error {
	if err == nil {
		return io.EOF
	}
	return err
}

func TestRunnerRPCStreamsHaveTheirOwnPlaces(t *testing.T) {
	release := make(chan struct{})
	backend := &slowReader{content: func() (io.ReadCloser, error) {
		return io.NopCloser(io.MultiReader(strings.NewReader("x"), waiting{release})), nil
	}}
	client, _, _ := buildRPC(t, backend)
	var contents []io.ReadCloser
	for range maxTreeStreams {
		content, err := client.ReadArtifact(context.Background(), "o", "d")
		if err != nil {
			t.Fatal(err)
		}
		contents = append(contents, content)
	}
	_, err := client.ReadArtifact(context.Background(), "o", "d")
	requireCode(t, err, "RUNNER_CAPACITY")
	var typed *Error
	if errors.As(err, &typed); !typed.Retryable {
		t.Error(typed)
	}
	// Everything else goes on.
	for range 10 {
		if _, err := client.BuildStatus(context.Background(), "bld_1"); err != nil {
			t.Fatal(err)
		}
	}
	for _, content := range contents {
		_ = content.Close()
	}
	close(release)
	soon(t, "free again", func() bool {
		content, err := client.ReadArtifact(context.Background(), "o", "d")
		if err == nil {
			_ = content.Close()
		}
		return err == nil
	})
}

type waiting struct{ until chan struct{} }

func (w waiting) Read([]byte) (int, error) { <-w.until; return 0, io.EOF }

// A runner from before is asked in vain, and so is one that only looks like it.
func TestRunnerRPCWithoutStreams(t *testing.T) {
	client, server, _ := buildRPC(t, &rpcBuilder{})
	_, err := client.ReadArtifact(context.Background(), "o", "d")
	requireCode(t, err, "NOT_FOUND")
	for name, body := range map[string]string{"not JSON": "artifact-content", "more": `{"owner":"o"}{}`, "unknown": `{"owners":"o"}`} {
		res, err := http.DefaultClient.Do(func() *http.Request {
			req, _ := http.NewRequest("POST", server.URL+"/v1/runner/artifact-content", strings.NewReader(body))
			req.Header.Set("Authorization", "Bearer "+strings.Repeat("f", 32))
			return req
		}())
		if err != nil {
			t.Fatal(err)
		}
		if res.StatusCode != 404 { // before it is read
			t.Errorf("%s: %d", name, res.StatusCode)
		}
		res.Body.Close()
	}
	odd := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"result": map[string]any{}})
	}))
	defer odd.Close()
	client, err = NewRunnerRPCClient(odd.URL, strings.Repeat("f", 32))
	if err != nil {
		t.Fatal(err)
	}
	_, err = client.ReadArtifact(context.Background(), "o", "d")
	requireCode(t, err, "RUNNER_UNAVAILABLE")
	// Nor is an archive whole that nobody says is.
	tree := newTree()
	silent := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/x-tar")
		_, _ = w.Write(archiveOfTree(t, tree))
	}))
	defer silent.Close()
	client, err = NewRunnerRPCClient(silent.URL, strings.Repeat("f", 32))
	if err != nil {
		t.Fatal(err)
	}
	entries, err := readAll(t, client, "o", tree.digest)
	var typed *Error
	if !errors.As(err, &typed) || typed.Code != "RUNNER_UNAVAILABLE" || !typed.Retryable {
		t.Errorf("%q %v", entries, err)
	}
}

type endlessTree struct{ closed chan struct{} }

func (e endlessTree) Read(p []byte) (int, error) { return len(p), nil }
func (e endlessTree) Close() error               { close(e.closed); return nil }

// Who stops reading does not keep its place for ever, and who reads slowly does.
func TestRunnerRPCStreamThatNobodyReadsEnds(t *testing.T) {
	stream := endlessTree{make(chan struct{})}
	backend := &slowReader{content: func() (io.ReadCloser, error) { return stream, nil }}
	server := httptest.NewServer(runnerRPCHandler(backend, strings.Repeat("f", 32), 300*time.Millisecond))
	defer server.Close()
	res := postRunner(t, server, "artifact-content", map[string]string{"owner": "o", "digest": "d"})
	defer res.Body.Close()
	for range 10 {
		if _, err := io.ReadFull(res.Body, make([]byte, 4<<20)); err != nil {
			t.Fatal(err)
		}
		time.Sleep(50 * time.Millisecond)
	}
	select {
	case <-stream.closed:
		t.Fatal("it was read all the time")
	default:
	}
	select {
	case <-stream.closed:
	case <-time.After(20 * time.Second):
		t.Fatal("it goes on")
	}
	if _, err := io.Copy(io.Discard, res.Body); err == nil {
		t.Error("it looks whole")
	}
}
