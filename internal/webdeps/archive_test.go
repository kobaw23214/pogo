package webdeps

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	api "github.com/yosukeno/pogo/webdeps"
)

// member is a file of an archive.
type member struct {
	name    string
	content string
	header  func(*tar.Header)
}

func archiveOf(t *testing.T, members ...member) []byte {
	t.Helper()
	var b bytes.Buffer
	w := tar.NewWriter(&b)
	for _, m := range members {
		h := &tar.Header{Typeflag: tar.TypeReg, Name: m.name, Size: int64(len(m.content)), Mode: 0o644}
		if m.header != nil {
			m.header(h)
		}
		must(t, w.WriteHeader(h))
		if h.Size > 0 {
			_, err := io.WriteString(w, m.content)
			must(t, err)
		}
	}
	must(t, w.Close())
	return b.Bytes()
}

func aboutMember(blobs int, size int64) member {
	data, _ := json.Marshal(manifest{Format: exportFormat, Version: exportVersion, Blobs: blobs, Bytes: size})
	return member{name: exportManifest, content: string(data)}
}

func blobMember(content string) member {
	return member{name: exportBlobs + sha(content), content: content}
}

func line(key, content string, fixed bool, more string) string {
	return fmt.Sprintf(`{"key":%q,"sha256":%q,"size":%d,"fixed":%v,"fetched":"2026-11-25T10:00:00Z"%s}`+"\n", key, sha(content), len(content), fixed, more)
}

func (g *cacheRig) exported(kinds ...api.Kind) []byte {
	g.t.Helper()
	if len(kinds) == 0 {
		kinds = api.Kinds
	}
	plan, err := g.planExport(context.Background(), kinds, "")
	must(g.t, err)
	var b bytes.Buffer
	must(g.t, g.export(context.Background(), &b, plan))
	return b.Bytes()
}

func (g *cacheRig) imported(data []byte) (api.ImportResult, error) {
	return g.takeIn(context.Background(), bytes.NewReader(data), api.ImportOptions{})
}

func filledRig(t *testing.T) *cacheRig {
	g := newCacheRig(t, t.TempDir(), 1<<20)
	g.add("maven/org/x/a/1.0/a-1.0.jar", "shared", true)
	g.add("maven/org/x/b/1.0/b-1.0.jar", "shared", true)
	g.add("maven/org/x/a/maven-metadata.xml", metadataXML, false)
	g.add("go/example.com/a/@v/v1.0.0.zip", "zip", true)
	g.add("go/sumdb/sum.golang.org/tile/8/0/000", "tile", true)
	p, err := g.create()
	must(t, err)
	_, _ = io.WriteString(p, `{"versions":{}}`)
	_, err = g.keep(p, entry{Key: "npm/short/@s/a", Media: npmShort, Fetched: g.clock.now(), Origin: "https://inside.example/npm", ETag: `"secret"`, Modified: "yesterday"})
	must(t, err)
	p.drop()
	g.add("npm/file/@s/a/a-1.0.0.tgz", "tgz", true)
	g.add("pypi/page/six", `{"files":[]}`, false)
	g.add("pypi/file/six/six-1.0.whl", "", true)
	return g
}

func TestExportIsImported(t *testing.T) {
	from := filledRig(t)
	data := from.exported()
	if strings.Contains(string(data), "inside.example") || strings.Contains(string(data), "secret") || strings.Contains(string(data), "yesterday") {
		t.Error("an export says where things are from")
	}
	again := from.exported()
	if !bytes.Equal(data, again) {
		t.Error("the same cache makes another export")
	}
	to := newCacheRig(t, t.TempDir(), 1<<20)
	result, err := to.imported(data)
	size := from.usage().Bytes
	if err != nil || result != (api.ImportResult{Added: 9, Bytes: size}) {
		t.Fatalf("%+v %v", result, err)
	}
	to.wantSize(9, size)
	for _, g := range []*cacheRig{from, to} {
		g.want("maven/org/x/a/1.0/a-1.0.jar", "shared")
		g.want("maven/org/x/b/1.0/b-1.0.jar", "shared")
		g.want("npm/short/@s/a", `{"versions":{}}`)
		g.want("pypi/file/six/six-1.0.whl", "")
	}
	f, e, ok := to.open("npm/short/@s/a")
	if !ok || e.Media != npmShort || e.Origin != "" || e.Fixed {
		t.Errorf("%+v", e)
	}
	f.Close()
	// A second time, and after a restart.
	if result, err = to.imported(data); err != nil || result != (api.ImportResult{Present: 9}) {
		t.Errorf("%+v %v", result, err)
	}
	to.reopen()
	to.wantSize(9, size)
	// Only some kinds.
	some := newCacheRig(t, t.TempDir(), 1<<20)
	if result, err = some.imported(from.exported(api.Go, api.NPM)); err != nil || result.Added != 4 {
		t.Errorf("%+v %v", result, err)
	}
	some.wantNone("maven/org/x/a/1.0/a-1.0.jar")
	some.want("go/example.com/a/@v/v1.0.0.zip", "zip")
}

func TestImportKeepsWhatIsBetter(t *testing.T) {
	from := filledRig(t)
	data := from.exported()
	to := newCacheRig(t, t.TempDir(), 1<<20)
	to.add("maven/org/x/a/1.0/a-1.0.jar", "different", true) // should be the same: stays
	to.clock.advance(time.Hour)
	to.add("maven/org/x/a/maven-metadata.xml", "newer", false) // stays
	to.clock.advance(-48 * time.Hour)
	to.add("pypi/page/six", "older", false) // is replaced
	to.clock.advance(48 * time.Hour)
	result, err := to.imported(data)
	if err != nil || result.Kept != 1 || result.Present != 1 || result.Added != 7 {
		t.Fatalf("%+v %v", result, err)
	}
	to.want("maven/org/x/a/1.0/a-1.0.jar", "different")
	to.want("maven/org/x/a/maven-metadata.xml", "newer")
	to.want("pypi/page/six", `{"files":[]}`)
	// What has come in is not from a time that is still to come.
	from.clock.advance(1000 * time.Hour)
	from.add("pypi/page/six", "from the future", false)
	if _, err := to.imported(from.exported()); err != nil {
		t.Fatal(err)
	}
	f, e, ok := to.open("pypi/page/six")
	if !ok || e.Fetched.After(to.clock.now()) {
		t.Errorf("%+v", e)
	}
	f.Close()
}

func TestImportTakesNothingThatIsNotSound(t *testing.T) {
	const jar = "maven/org/x/a/1.0/a-1.0.jar"
	entries := func(lines ...string) member { return member{name: exportEntries, content: strings.Join(lines, "")} }
	good := []member{aboutMember(1, 3), blobMember("jar"), entries(line(jar, "jar", true, ""))}
	with := func(i int, m member) []member {
		out := append([]member{}, good...)
		out[i] = m
		return out
	}
	typed := func(kind byte, to string) member {
		return member{name: exportBlobs + sha("jar"), header: func(h *tar.Header) { h.Typeflag, h.Linkname = kind, to }}
	}
	for name, data := range map[string][]byte{
		"nothing":                       {},
		"text":                          []byte("this is no archive, but it is longer than a header of one: " + strings.Repeat("x", 600)),
		"zeros":                         make([]byte, 4096),
		"another tar":                   archiveOf(t, member{name: "README", content: "x"}),
		"another format":                archiveOf(t, with(0, member{name: exportManifest, content: `{"format":"x","version":1,"blobs":1,"bytes":3}`})...),
		"another version":               archiveOf(t, with(0, member{name: exportManifest, content: `{"format":"pogo-web-deps-cache","version":2,"blobs":1,"bytes":3}`})...),
		"a manifest that is none":       archiveOf(t, with(0, member{name: exportManifest, content: `[`})...),
		"a manifest that is a link":     archiveOf(t, with(0, member{name: exportManifest, header: func(h *tar.Header) { h.Typeflag, h.Linkname = tar.TypeSymlink, "/etc/passwd" }})...),
		"no entries":                    archiveOf(t, good[0], good[1]),
		"entries before content":        archiveOf(t, good[0], good[2], good[1]),
		"something after the entries":   archiveOf(t, append(append([]member{}, good...), member{name: "blobs/x"})...),
		"content that is another":       archiveOf(t, with(1, member{name: exportBlobs + sha("jar"), content: "war"})...),
		"content of another length":     archiveOf(t, aboutMember(1, 9), member{name: exportBlobs + sha("jar"), content: "jar and more"}, good[2]),
		"more content than it says":     archiveOf(t, with(0, aboutMember(1, 2))...),
		"more blobs than it says":       archiveOf(t, aboutMember(0, 3), good[1], good[2]),
		"content twice":                 archiveOf(t, aboutMember(2, 6), good[1], good[1], good[2]),
		"a symbolic link":               archiveOf(t, with(1, typed(tar.TypeSymlink, "/etc/passwd"))...),
		"a hard link":                   archiveOf(t, with(1, typed(tar.TypeLink, "../../repositories.json"))...),
		"a directory":                   archiveOf(t, with(1, typed(tar.TypeDir, ""))...),
		"a device":                      archiveOf(t, with(1, typed(tar.TypeChar, ""))...),
		"a path that leads out":         archiveOf(t, with(1, member{name: "../../../../tmp/x", content: "jar"})...),
		"an absolute path":              archiveOf(t, with(1, member{name: "/etc/cron.d/x", content: "jar"})...),
		"a path below content":          archiveOf(t, with(1, member{name: exportBlobs + sha("jar") + "/../x", content: "jar"})...),
		"a name in upper case":          archiveOf(t, with(1, member{name: exportBlobs + strings.ToUpper(sha("jar")), content: "jar"})...),
		"another file":                  archiveOf(t, with(1, member{name: "repositories.json", content: "{}"})...),
		"an entry that is no JSON":      archiveOf(t, with(2, entries("{\n"))...),
		"an entry with more":            archiveOf(t, with(2, entries(line(jar, "jar", true, `,"path":"/etc/passwd"`)))...),
		"an entry without an end":       archiveOf(t, with(2, entries(strings.TrimSpace(line(jar, "jar", true, ""))))...),
		"a very long entry":             archiveOf(t, with(2, entries(line(jar, "jar", true, `,"etag":"`+strings.Repeat("x", 100000)+`"`)))...),
		"content that is not there":     archiveOf(t, with(2, entries(line(jar, "war", true, "")))...),
		"another size":                  archiveOf(t, with(2, entries(strings.Replace(line(jar, "jar", true, ""), `"size":3`, `"size":4`, 1)))...),
		"an unknown kind":               archiveOf(t, with(2, entries(line("rust/a", "jar", true, "")))...),
		"no kind":                       archiveOf(t, with(2, entries(line("a", "jar", true, "")))...),
		"a name that is very long":      archiveOf(t, with(2, entries(line("maven/"+strings.Repeat("a/", 1100)+"a", "jar", false, "")))...),
		"a name that leads out":         archiveOf(t, with(2, entries(line("maven/../a", "jar", false, "")))...),
		"a release that may change":     archiveOf(t, with(2, entries(line(jar, "jar", false, "")))...),
		"metadata that never changes":   archiveOf(t, with(2, entries(line("maven/org/x/a/maven-metadata.xml", "jar", true, "")))...),
		"a page that never changes":     archiveOf(t, with(2, entries(line("pypi/page/six", "jar", true, "")))...),
		"a project's other name":        archiveOf(t, with(2, entries(line("pypi/page/Six", "jar", false, "")))...),
		"a file outside its project":    archiveOf(t, with(2, entries(line("pypi/file/six/../x.whl", "jar", true, "")))...),
		"a document of another type":    archiveOf(t, with(2, entries(line("npm/short/a", "jar", false, `,"media":"text/html"`)))...),
		"a document without a type":     archiveOf(t, with(2, entries(line("npm/short/a", "jar", false, "")))...),
		"a package that leads out":      archiveOf(t, with(2, entries(line("npm/short/../a", "jar", false, `,"media":"application/json"`)))...),
		"a package in another writing":  archiveOf(t, with(2, entries(line("npm/short/@s%2fa", "jar", false, `,"media":"application/json"`)))...),
		"a version's document":          archiveOf(t, with(2, entries(line("npm/short/a/1.0.0", "jar", false, `,"media":"application/json"`)))...),
		"an archive that is none":       archiveOf(t, with(2, entries(line("npm/file/a/a.exe", "jar", true, "")))...),
		"a module that leads out":       archiveOf(t, with(2, entries(line("go/example.com/../@v/list", "jar", false, "")))...),
		"a type where there is none":    archiveOf(t, with(2, entries(line(jar, "jar", true, `,"media":"text/html"`)))...),
		"where it is from":              archiveOf(t, with(2, entries(line(jar, "jar", true, `,"origin":"https://x"`)))...),
		"one good and one bad":          archiveOf(t, with(2, entries(line(jar, "jar", true, ""), line("maven/../a", "jar", false, "")))...),
		"cut off in content":            archiveOf(t, good...)[:1700],
		"cut off in entries":            archiveOf(t, good...)[:3*512+512+600],
		"a size that is very large":     archiveOf(t, with(0, aboutMember(1, 1<<62))...),
		"a size that is negative":       archiveOf(t, with(0, aboutMember(1, -1))...),
		"a number that is negative":     archiveOf(t, with(0, aboutMember(-1, 3))...),
		"a manifest that is very large": archiveOf(t, with(0, member{name: exportManifest, content: good[0].content + strings.Repeat(" ", 100<<10)})...),
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			g := newCacheRig(t, filepath.Join(root, "cache"), 1<<20)
			g.add("go/example.com/a/@v/v1.0.0.zip", "here", true)
			result, err := g.imported(data)
			var refusal *api.Error
			if !errors.As(err, &refusal) || (refusal.Code != api.CodeInvalidArchive && refusal.Code != api.CodeCacheLimit) || result.Added != 0 {
				t.Fatalf("%+v %v", result, err)
			}
			if (refusal.Code == api.CodeCacheLimit) != (name == "a size that is very large") {
				t.Errorf("%+v", refusal)
			}
			g.wantSize(1, 4)
			for _, file := range filesUnder(t, root) {
				if !strings.HasPrefix(file, "cache/blobs/") && !strings.HasPrefix(file, "cache/entries/go/") {
					t.Errorf("a file at %s", file)
				}
			}
			// It is no obstacle to one that is sound.
			if result, err := g.imported(archiveOf(t, good...)); err != nil || result != (api.ImportResult{Added: 1, Bytes: 3}) {
				t.Errorf("afterwards: %+v %v", result, err)
			}
		})
	}
}

func TestImportThatDoesNotFit(t *testing.T) {
	from := newCacheRig(t, t.TempDir(), 1<<20)
	for i := range 10 {
		from.add(fmt.Sprintf("maven/org/x/a/%d/a-%d.jar", i, i), strings.Repeat(fmt.Sprint(i), 100), true)
	}
	data := from.exported()
	to := newCacheRig(t, t.TempDir(), 999)
	var refusal *api.Error
	if _, err := to.imported(data); !errors.As(err, &refusal) || refusal.Code != api.CodeCacheLimit || refusal.Details["archive_bytes"] != "1000" || refusal.Details["limit_bytes"] != "999" {
		t.Errorf("%+v", err)
	}
	to.wantSize(0, 0)
	// What just fits makes room for itself.
	to.stop()
	to.close()
	to.openAt(to.dir, 1000)
	to.add("go/example.com/a/@v/v1.0.0.zip", "old", true)
	to.clock.advance(time.Hour)
	if result, err := to.imported(data); err != nil || result.Added != 10 {
		t.Errorf("%+v %v", result, err)
	}
	eventually(t, "there is room again", func() bool { return to.usage().Bytes <= 1000 })
	to.wantNone("go/example.com/a/@v/v1.0.0.zip")
	// One that is being read does not go away under another's need for room.
	to.minFree = 1 << 60
	if _, err := to.imported(data); !errors.As(err, &refusal) || refusal.Code != api.CodeCacheLimit {
		t.Errorf("%+v", err)
	}
	// Nor does one fit that has too many things.
	many := newCacheRig(t, t.TempDir(), 1<<20)
	many.mu.Lock()
	many.most = 9
	many.mu.Unlock()
	if _, err := many.imported(data); !errors.As(err, &refusal) || refusal.Code != api.CodeCacheLimit {
		t.Errorf("%+v", err)
	}
	many.wantSize(0, 0)
	// Nor any while as much is coming as there may be.
	busy := newCacheRig(t, t.TempDir(), 1000)
	p, err := busy.create()
	must(t, err)
	_, err = p.Write(make([]byte, 950))
	must(t, err)
	if _, err := busy.imported(data); !errors.As(err, &refusal) || refusal.Code != api.CodeCacheLimit {
		t.Errorf("%+v", err)
	}
	p.drop()
	busy.wantSize(0, 0)
}

func TestAnImportThatIsGivenUpSaysNothingOfTheArchive(t *testing.T) {
	g := newCacheRig(t, t.TempDir(), 1<<20)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for _, data := range [][]byte{nil, archiveOf(t, aboutMember(0, 0), member{name: exportEntries})} {
		if result, err := g.takeIn(ctx, bytes.NewReader(data), api.ImportOptions{}); !errors.Is(err, context.Canceled) {
			t.Errorf("%+v %v", result, err)
		}
	}
}

func TestOneImportAtATime(t *testing.T) {
	g := newCacheRig(t, t.TempDir(), 1<<20)
	data := filledRig(t).exported()
	in, out := io.Pipe()
	done := make(chan error)
	go func() { _, err := g.takeIn(context.Background(), in, api.ImportOptions{}); done <- err }()
	if _, err := out.Write(data[:len(data)/2]); err != nil {
		t.Fatal(err)
	}
	var refusal *api.Error
	if _, err := g.imported(data); !errors.As(err, &refusal) || refusal.Code != api.CodeBusy {
		t.Errorf("%v", err)
	}
	// Content that has come in, but has no entry yet, is not cleaned away.
	if r, err := g.clean(context.Background(), nil, 0, ""); err != nil || r.Entries != 0 {
		t.Errorf("%+v %v", r, err)
	}
	_, _ = out.Write(data[len(data)/2:])
	out.Close()
	if err := <-done; err != nil {
		t.Error(err)
	}
	g.want("maven/org/x/a/1.0/a-1.0.jar", "shared")
	// One that breaks off leaves nothing.
	other := newCacheRig(t, t.TempDir(), 1<<20)
	in, out = io.Pipe()
	go func() { _, err := other.takeIn(context.Background(), in, api.ImportOptions{}); done <- err }()
	_, _ = out.Write(data[:len(data)-2000])
	out.CloseWithError(errors.New("the sender has gone"))
	if err := <-done; err == nil {
		t.Error("it was taken in")
	}
	other.wantSize(0, 0)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := other.takeIn(ctx, bytes.NewReader(data), api.ImportOptions{}); !errors.Is(err, context.Canceled) {
		t.Errorf("%v", err)
	}
	other.wantSize(0, 0)
}

func TestExportLeavesOutWhatIsGone(t *testing.T) {
	g := filledRig(t)
	plan, err := g.planExport(context.Background(), api.Kinds, "")
	must(t, err)
	if _, err := g.clean(context.Background(), []api.Kind{api.Maven}, 0, ""); err != nil {
		t.Fatal(err)
	}
	var b bytes.Buffer
	must(t, g.export(context.Background(), &b, plan))
	to := newCacheRig(t, t.TempDir(), 1<<20)
	if result, err := to.imported(b.Bytes()); err != nil || result.Added != 6 {
		t.Errorf("%+v %v", result, err)
	}
	// And does not pass on what is damaged.
	write(t, g.blobPath(sha("zip")), "zap")
	if plan, err = g.planExport(context.Background(), api.Kinds, ""); err != nil {
		t.Fatal(err)
	}
	if err := g.export(context.Background(), io.Discard, plan); err == nil || !strings.Contains(err.Error(), "damaged") {
		t.Errorf("%v", err)
	}
	g.wantNone("go/example.com/a/@v/v1.0.0.zip")
	if result, err := to.imported(g.exported()); err != nil || result.Present != 5 {
		t.Errorf("%+v %v", result, err)
	}
	if left := filesUnder(t, filepath.Join(g.dir, "new")); len(left) != 0 {
		t.Errorf("left over: %v", left)
	}
}

// From a machine that has the network to one that has not.
func TestACacheIsMovedToAMachineWithoutANetwork(t *testing.T) {
	online := newRig(t)
	r := newRepo(t, map[string]any{
		"/maven/org/x/a/1.0/a-1.0.jar": "jar", "/maven/org/x/a/maven-metadata.xml": metadataXML, "/go/example.com/a/@v/v1.0.0.zip": "zip", "/go/example.com/a/@v/list": "v1.0.0\n",
		"/npm/a/-/a-1.0.0.tgz": "tgz", "/files/six-1.0.whl": "wheel",
	})
	r.put("/npm/a", jsonType(npmDoc("a", map[string]string{"1.0.0": "tgz"}, func(string) string { return r.at("repo.test") + "/npm/a/-/a-1.0.0.tgz" })))
	r.put("/simple/six/", typed("text/html", `<a href="/files/six-1.0.whl#sha256=`+sha("wheel")+`">six</a>`))
	online.set(api.Maven, r.inside("/maven"))
	online.set(api.Go, r.inside("/go"))
	online.set(api.NPM, r.inside("/npm"))
	online.set(api.PyPI, r.inside("/simple"))
	paths := []string{
		"/maven/org/x/a/1.0/a-1.0.jar", "/maven/org/x/a/maven-metadata.xml", "/maven/org/x/a/maven-metadata.xml.sha1", "/go/example.com/a/@v/v1.0.0.zip", "/go/example.com/a/@v/list",
		"/npm/a", "/npm/a/-/a-1.0.0.tgz", "/pypi/simple/six/", "/pypi/files/six/six-1.0.whl",
	}
	had := map[string]string{}
	for _, path := range paths {
		a := online.get(path, "Host", "pogo-deps:8090")
		if a.status != http.StatusOK {
			t.Fatalf("%s: %d %s", path, a.status, a.body)
		}
		had[path] = a.body
	}
	eventually(t, "all is kept", func() bool { return online.state().Cache.Entries == 8 })
	req, err := http.NewRequest(http.MethodGet, online.admin.URL+"/v1/cache/export", nil)
	must(t, err)
	req.Header.Set("Authorization", "Bearer "+testToken)
	res, err := plainClient.Do(req)
	must(t, err)
	archive, err := io.ReadAll(res.Body)
	res.Body.Close()
	if err != nil || res.StatusCode != http.StatusOK || res.Header.Get("Content-Type") != "application/x-tar" {
		t.Fatalf("%v %s", err, res.Status)
	}
	r.Close()

	offline := newRig(t, func(o *Options) {
		o.resolve = func(context.Context, string) ([]netip.Addr, error) {
			t.Error("it looks for a repository")
			return nil, errors.New("no network")
		}
	})
	offline.refuse("/npm/a", http.StatusFailedDependency, "no npm repository is configured")
	req, err = http.NewRequest(http.MethodPost, offline.admin.URL+"/v1/cache/import", bytes.NewReader(archive))
	must(t, err)
	req.Header.Set("Authorization", "Bearer "+testToken)
	req.Header.Set("Content-Type", "application/x-tar")
	res, err = plainClient.Do(req)
	must(t, err)
	var result api.ImportResult
	must(t, json.NewDecoder(res.Body).Decode(&result))
	res.Body.Close()
	if res.StatusCode != http.StatusOK || result.Added != 8 {
		t.Fatalf("%s %+v", res.Status, result)
	}
	for _, again := range []bool{false, true} {
		for _, path := range paths {
			a := offline.get(path, "Host", "pogo-deps:8090")
			// Of these, what is not there is left out, and they are put together anew.
			if path == "/npm/a" && strings.Contains(a.body, `"http://pogo-deps:8090/npm/a/-/a-1.0.0.tgz"`) {
				continue
			}
			if a.status != http.StatusOK || a.body != had[path] && path != "/go/example.com/a/@v/list" {
				t.Errorf("%s: %d %s", path, a.status, a.body)
			}
		}
		if !again {
			offline.reopen()
		}
	}
	// With a repository of its own, what may change is asked for.
	o2 := newRepo(t, map[string]any{"/org/x/a/maven-metadata.xml": "<metadata/>"})
	offline.opts.resolve = online.opts.resolve
	offline.reopen()
	offline.set(api.Maven, o2.inside(""))
	offline.want("/maven/org/x/a/maven-metadata.xml", "<metadata/>")
	if asked := o2.taken(); len(asked) != 1 || asked[0].Header.Get("If-None-Match") != "" {
		t.Errorf("%v", asked)
	}
	offline.want("/maven/org/x/a/1.0/a-1.0.jar", "jar")
	if asked := o2.asked(); len(asked) != 0 {
		t.Errorf("asked %v", asked)
	}
	if _, err := os.Stat(filepath.Join(offline.opts.StateDir, "repositories.json")); err != nil {
		t.Error(err)
	}
}
