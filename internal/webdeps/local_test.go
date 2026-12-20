package webdeps

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	api "github.com/yosukeno/pogo/webdeps"
)

// A tarMember is what a test puts in an archive: a file unless it says what
// else.
type tarMember struct {
	name, body string
	kind       byte
	link       string
}

func file(name, body string) tarMember { return tarMember{name: name, body: body} }

func tarOf(t *testing.T, members ...tarMember) []byte {
	t.Helper()
	var b bytes.Buffer
	out := tar.NewWriter(&b)
	for _, m := range members {
		h := &tar.Header{Name: m.name, Mode: 0o644, Typeflag: m.kind, Linkname: m.link, ModTime: time.Date(2026, 9, 1, 8, 0, 0, 0, time.UTC), Format: tar.FormatPAX}
		if h.Typeflag == 0 {
			h.Typeflag = tar.TypeReg
		}
		if h.Typeflag == tar.TypeReg {
			h.Size = int64(len(m.body))
		}
		must(t, out.WriteHeader(h))
		if h.Typeflag == tar.TypeReg {
			_, err := io.WriteString(out, m.body)
			must(t, err)
		}
	}
	must(t, out.Close())
	return b.Bytes()
}

func gzipped(t *testing.T, data []byte) []byte {
	t.Helper()
	var b bytes.Buffer
	z := gzip.NewWriter(&b)
	_, err := z.Write(data)
	must(t, err)
	must(t, z.Close())
	return b.Bytes()
}

func localPOM(group, artifact, version string) string { return pomOf(group, artifact, version, "") }

func sha256Of(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// mavenRepository is ~/.m2/repository as Maven leaves it, below a folder.
func mavenRepository(root string) []tarMember {
	at := func(name string) string { return root + name }
	return []tarMember{
		{name: at(""), kind: tar.TypeDir},
		{name: at("org/"), kind: tar.TypeDir},
		file(at("org/example/lib/1.0/lib-1.0.pom"), localPOM("org.example", "lib", "1.0")),
		file(at("org/example/lib/1.0/lib-1.0.pom.sha1"), "aaaa"),
		file(at("org/example/lib/1.0/lib-1.0.jar"), "jar of lib 1.0"),
		file(at("org/example/lib/1.0/lib-1.0.jar.sha1"), "bbbb"),
		file(at("org/example/lib/1.0/lib-1.0-sources.jar"), "sources of lib 1.0"),
		file(at("org/example/lib/1.0/_remote.repositories"), "lib-1.0.jar>central=\n"),
		file(at("org/example/lib/1.0/lib-1.0.jar.part"), "half a jar"),
		file(at("org/example/lib/maven-metadata-central.xml"), "<metadata/>"),
		file(at("org/example/lib/maven-metadata-central.xml.sha1"), "cccc"),
		file(at("org/example/lib/resolver-status.properties"), "x=1"),
		file(at("org/example/lib/2.0-SNAPSHOT/lib-2.0-SNAPSHOT.jar"), "snapshot"),
		file(at("org/example/lib/2.0-SNAPSHOT/lib-2.0-20261101.101010-1.pom"), localPOM("org.example", "lib", "2.0-SNAPSHOT")),
		file(at("org/example/gone/1.0/gone-1.0.jar.lastUpdated"), "#NOTE: This is a Maven Resolver internal implementation file"),
		// The group of this one is its parent's.
		file(at("org/example/child/1.0/child-1.0.pom"), "<project><parent><groupId>org.example</groupId><artifactId>parent</artifactId><version>3</version></parent><artifactId>child</artifactId><version>1.0</version></project>"),
		file(at("org/example/child/1.0/child-1.0.jar"), "jar of child"),
		file(at(".locks/artifact~org.example~lib~1.0.lock"), ""),
	}
}

// goCache is $GOMODCACHE/cache/download, below a folder.
func goCache(root string) []tarMember {
	at := func(name string) string { return root + name }
	return []tarMember{
		file(at("golang.org/x/text/@v/list"), "v0.14.0\n"),
		file(at("golang.org/x/text/@v/v0.14.0.info"), `{"Version":"v0.14.0","Time":"2023-10-11T00:00:00Z"}`),
		file(at("golang.org/x/text/@v/v0.14.0.mod"), "module golang.org/x/text\n\ngo 1.18\n"),
		file(at("golang.org/x/text/@v/v0.14.0.zip"), "PK zip of text"),
		file(at("golang.org/x/text/@v/v0.14.0.ziphash"), "h1:abc="),
		file(at("golang.org/x/text/@v/v0.14.0.lock"), ""),
		file(at("golang.org/x/text/@v/v0.15.0.zip.partial"), "half"),
		// Upper case letters are escaped, in its path and in its versions.
		file(at("github.com/!burnt!sushi/toml/@v/v1.3.2.mod"), "// the module\nmodule github.com/BurntSushi/toml\n"),
		file(at("github.com/!burnt!sushi/toml/@v/v1.3.2.zip"), "PK zip of toml"),
		file(at("github.com/!burnt!sushi/toml/@v/v1.4.0-!r!c1.mod"), "module github.com/BurntSushi/toml\n"),
		file(at("sumdb/sum.golang.org/lookup/golang.org/x/text@v0.14.0"), "lookup"),
		file(at("sumdb/sum.golang.org/tile/8/0/001"), "tile"),
	}
}

// pythonPackages is what pip download -d leaves, with what a Mac adds.
func pythonPackages(root string) []tarMember {
	at := func(name string) string { return root + name }
	return []tarMember{
		file(at("requests-2.32.3-py3-none-any.whl"), "requests wheel"),
		file(at("python_dateutil-2.9.0.post0-py2.py3-none-any.whl"), "dateutil wheel"),
		file(at("python-dateutil-2.8.2.tar.gz"), "dateutil sdist"),
		file(at("Six-1.16.0.tar.gz"), "six sdist"),
		file(at("README.txt"), "what these are"),
		file(at(".DS_Store"), "finder"),
		file(at("._requests-2.32.3-py3-none-any.whl"), "resource fork"),
	}
}

func skippedOf(local *api.LocalSummary) map[string]int {
	out := map[string]int{}
	for _, s := range local.Skipped {
		out[s.Why] = s.Count
		if len(s.Examples) == 0 || len(s.Examples) > api.MaxLocalExamples {
			out[s.Why+" examples"] = len(s.Examples)
		}
	}
	return out
}

func formsOf(local *api.LocalSummary) string {
	var out []string
	for _, f := range local.Forms {
		out = append(out, fmt.Sprintf("%s %s %d %d %q", f.Kind, f.Form, f.Files, f.Bytes, f.Root))
	}
	return strings.Join(out, "; ")
}

// A local Maven repository, below the folders that it was packed with, goes
// where its poms say: releases with their checksums; not Maven's own records,
// what was not downloaded in full, nor snapshots.
func TestLocalMavenRepository(t *testing.T) {
	g := newCacheRig(t, t.TempDir(), 1<<20)
	data := tarOf(t, mavenRepository("home/me/.m2/repository/")...)
	result, err := g.importWith(data, api.ImportOptions{})
	if err != nil {
		t.Fatal(err)
	}
	local := result.Local
	if local == nil || result.Review != nil || result.Added != 7 {
		t.Fatalf("%+v", result)
	}
	var taken int64
	for _, m := range mavenRepository("") {
		if slices.Contains([]string{"lib-1.0.pom", "lib-1.0.pom.sha1", "lib-1.0.jar", "lib-1.0.jar.sha1", "lib-1.0-sources.jar", "child-1.0.pom", "child-1.0.jar"}, m.name[strings.LastIndex(m.name, "/")+1:]) {
			taken += int64(len(m.body))
		}
	}
	if got, want := formsOf(local), fmt.Sprintf(`maven maven-repository 7 %d "home/me/.m2/repository"`, taken); got != want {
		t.Errorf("forms: %s, want %s", got, want)
	}
	if got := skippedOf(local); !countsAre(got, map[string]int{api.LocalSkipSnapshot: 2, api.LocalSkipRecords: 5, api.LocalSkipPartial: 2}) {
		t.Errorf("skipped: %v", got)
	}
	g.want("maven/org/example/lib/1.0/lib-1.0.jar", "jar of lib 1.0")
	g.want("maven/org/example/lib/1.0/lib-1.0.jar.sha1", "bbbb")
	g.want("maven/org/example/lib/1.0/lib-1.0-sources.jar", "sources of lib 1.0")
	g.want("maven/org/example/child/1.0/child-1.0.jar", "jar of child")
	g.wantNone("maven/org/example/lib/maven-metadata.xml")
	g.wantNone("maven/home/me/.m2/repository/org/example/lib/1.0/lib-1.0.jar")
	if e, _, err := g.readEntry(entryName("maven/org/example/lib/1.0/lib-1.0.jar")); err != nil || !e.Fixed || !e.Fetched.Equal(time.Date(2026, 9, 1, 8, 0, 0, 0, time.UTC)) || e.Base {
		t.Errorf("%+v %v", e, err)
	}
	// Nothing else is kept of it.
	g.wantSize(7, local.Forms[0].Bytes)
	// Gzipped, and packed from inside the folder, it is the same.
	g2 := newCacheRig(t, t.TempDir(), 1<<20)
	result, err = g2.importWith(gzipped(t, tarOf(t, mavenRepository("./")...)), api.ImportOptions{})
	if err != nil || result.Added != 7 || result.Local.Forms[0].Root != "" {
		t.Fatalf("%+v %v", result, err)
	}
	g2.want("maven/org/example/lib/1.0/lib-1.0.pom", localPOM("org.example", "lib", "1.0"))
}

func countsAre(got, want map[string]int) bool {
	if len(got) != len(want) {
		return false
	}
	for key, n := range want {
		if got[key] != n {
			return false
		}
	}
	return true
}

// Go's download cache: of each version its .info, .mod and .zip, the list of a
// module's versions made of those that have a .mod, merged with the list here.
func TestLocalGoDownloadCache(t *testing.T) {
	g := newCacheRig(t, t.TempDir(), 1<<20)
	g.add("go/golang.org/x/text/@v/v0.13.0.mod", "module golang.org/x/text\n", true)
	g.add("go/golang.org/x/text/@v/list", "v0.13.0\n", false)
	data := tarOf(t, goCache("home/me/go/pkg/mod/cache/download/")...)
	result, err := g.importWith(data, api.ImportOptions{})
	if err != nil {
		t.Fatal(err)
	}
	local := result.Local
	if local == nil || local.Made != 2 || len(local.Forms) != 1 || local.Forms[0].Form != api.LocalGo || local.Forms[0].Files != 7 || local.Forms[0].Root != "home/me/go/pkg/mod/cache/download" {
		t.Fatalf("%+v %s", local, formsOf(local))
	}
	if got := skippedOf(local); !countsAre(got, map[string]int{api.LocalSkipRecords: 1, api.LocalSkipPartial: 2, api.LocalSkipSumDB: 2}) {
		t.Errorf("skipped: %v", got)
	}
	// Six files, and a list that is new; one list merged.
	if result.Added != 7 || result.Merged != 1 {
		t.Errorf("%+v", result)
	}
	g.want("go/golang.org/x/text/@v/v0.14.0.zip", "PK zip of text")
	g.want("go/golang.org/x/text/@v/list", "v0.13.0\nv0.14.0\n")
	g.want("go/github.com/!burnt!sushi/toml/@v/list", "v1.3.2\nv1.4.0-RC1\n")
	g.want("go/github.com/!burnt!sushi/toml/@v/v1.4.0-!r!c1.mod", "module github.com/BurntSushi/toml\n")
	g.wantNone("go/golang.org/x/text/@v/v0.14.0.ziphash")
}

// Python's packages, in any folder: a project's page is made of its files with
// their sha256, under the project's name as PyPI writes it.
func TestLocalPythonPackages(t *testing.T) {
	g := newCacheRig(t, t.TempDir(), 1<<20)
	data := tarOf(t, pythonPackages("pkgs/")...)
	result, err := g.importWith(data, api.ImportOptions{})
	if err != nil {
		t.Fatal(err)
	}
	local := result.Local
	if got := formsOf(local); got != `pypi python-packages 4 51 "pkgs"` || local.Made != 3 {
		t.Fatalf("%s %+v", got, local)
	}
	if got := skippedOf(local); !countsAre(got, map[string]int{api.LocalSkipSystem: 2, api.LocalSkipUnknown: 1}) {
		t.Errorf("skipped: %v", got)
	}
	g.want("pypi/file/python-dateutil/python-dateutil-2.8.2.tar.gz", "dateutil sdist")
	g.want("pypi/file/six/Six-1.16.0.tar.gz", "six sdist")
	raw, ok := g.read("pypi/page/python-dateutil")
	var page simplePage
	if !ok || json.Unmarshal([]byte(raw), &page) != nil || len(page.Files) != 2 {
		t.Fatalf("%s", raw)
	}
	if f := page.Files[0]; f.Name != "python-dateutil-2.8.2.tar.gz" || f.Hashes["sha256"] != sha256Of("dateutil sdist") || f.Size != 14 {
		t.Errorf("%+v", f)
	}
	if f := page.Files[1]; f.Name != "python_dateutil-2.9.0.post0-py2.py3-none-any.whl" || f.Hashes["sha256"] != sha256Of("dateutil wheel") {
		t.Errorf("%+v", f)
	}
}

// What builds get of it, without a repository: Maven's files, Go's list and
// files, PyPI's pages and files.
func TestBuildsGetALocalRepository(t *testing.T) {
	g := newRig(t)
	members := append(mavenRepository(".m2/repository/"), goCache("cache/download/")...)
	members = append(members, pythonPackages("wheels/")...)
	result, refusal := g.importArchive(gzipped(t, tarOf(t, members...)), "")
	if refusal != nil || result.Local == nil || len(result.Local.Forms) != 3 {
		t.Fatalf("%+v %+v", result, refusal)
	}
	g.want("/maven/org/example/lib/1.0/lib-1.0.jar", "jar of lib 1.0")
	g.want("/maven/org/example/lib/1.0/lib-1.0.jar.sha1", "bbbb")
	g.want("/go/golang.org/x/text/@v/list", "v0.14.0\n")
	g.want("/go/golang.org/x/text/@v/v0.14.0.mod", "module golang.org/x/text\n\ngo 1.18\n")
	g.want("/go/github.com/!burnt!sushi/toml/@v/v1.3.2.zip", "PK zip of toml")
	a := g.get("/pypi/simple/python-dateutil/", "Accept", simpleJSON)
	if a.status != http.StatusOK || !strings.Contains(a.body, `"filename":"python-dateutil-2.8.2.tar.gz"`) || !strings.Contains(a.body, sha256Of("dateutil sdist")) {
		t.Fatalf("%d %s", a.status, a.body)
	}
	g.want("/pypi/files/python-dateutil/python-dateutil-2.8.2.tar.gz", "dateutil sdist")
	a = g.get("/pypi/simple/requests/")
	if a.status != http.StatusOK || !strings.Contains(a.body, `href="../../files/requests/requests-2.32.3-py3-none-any.whl#sha256=`+sha256Of("requests wheel")+`"`) {
		t.Fatalf("%d %s", a.status, a.body)
	}
	if state := g.state(); !slices.Contains(state.Features, api.FeatureLocalRepositories) {
		t.Errorf("%v", state.Features)
	}
	if !strings.Contains(g.log.String(), "cache: imported a local repository (maven-repository: 7 files, go-download-cache: 7 files, python-packages: 4 files, 17 left out)") {
		t.Errorf("%s", g.log)
	}
}

// importArchive sends an archive to the management interface as the app does.
func (g *rig) importArchive(data []byte, query string) (api.ImportResult, *api.Error) {
	g.t.Helper()
	path := "/v1/cache/import"
	if query != "" {
		path += "?" + query
	}
	req, err := http.NewRequest(http.MethodPost, g.admin.URL+path, bytes.NewReader(data))
	must(g.t, err)
	req.Header.Set("Authorization", "Bearer "+testToken)
	req.Header.Set("Content-Type", "application/x-tar")
	res, err := plainClient.Do(req)
	must(g.t, err)
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	must(g.t, err)
	if res.StatusCode != http.StatusOK {
		var refusal struct {
			Error *api.Error `json:"error"`
		}
		if json.Unmarshal(body, &refusal) != nil || refusal.Error == nil {
			g.t.Fatalf("%s: %s", res.Status, body)
		}
		return api.ImportResult{}, refusal.Error
	}
	var result api.ImportResult
	must(g.t, json.Unmarshal(body, &result))
	return result, nil
}

// With a summary it waits, held where it is within no limit of bytes, until an
// administrator has seen what was made of it and has chosen where it goes.
func TestLocalRepositoryWaitsForItsSummary(t *testing.T) {
	// Each file fits, all of them do not (no file is larger than the limit, not
	// even of the base library: it is what is written at a time).
	g := newCacheRig(t, t.TempDir(), 350)
	data := tarOf(t, pythonPackages("")...)
	result, err := g.importWith(data, api.ImportOptions{Summary: true, Conflicts: api.ConflictsTake})
	if err != nil || result.Review == nil || result.Local == nil {
		t.Fatalf("%+v %v", result, err)
	}
	review := result.Review
	if review.Local == nil || review.Base || review.Default != api.ConflictsTake || review.Entries != 7 || review.New != 7 || review.Conflicts != 0 {
		t.Fatalf("%+v", review)
	}
	// 51 bytes and the pages do not fit in 350; there is room in the base library.
	if review.Fits == nil || !review.Fits.Base || review.Fits.Cache {
		t.Errorf("%+v", review.Fits)
	}
	// Held as the base library's, and not said to be here before it is taken.
	g.mu.Lock()
	held := g.baseBytes
	g.mu.Unlock()
	if u := g.usage(); held != review.Bytes || u.Entries != 0 || u.BaseBytes != 0 || u.Bytes != 0 {
		t.Errorf("held as the base library's: %d %+v", held, u)
	}
	// It cannot go into the cache, and waits on.
	no, yes := false, true
	if _, err := g.commit(api.ReviewChoices{ID: review.ID, Default: api.ConflictsKeep, Base: &no}); errorCode(err) != api.CodeCacheLimit {
		t.Fatalf("into the cache: %v", err)
	}
	if g.reviewSummary() == nil {
		t.Fatal("it does not wait any more")
	}
	done, err := g.commit(api.ReviewChoices{ID: review.ID, Default: api.ConflictsKeep, Base: &yes})
	if err != nil || done.Added != 7 || done.Base != 7 || done.Local == nil || done.Bytes != review.Bytes {
		t.Fatalf("%+v %v", done, err)
	}
	g.wantBase(7, review.Bytes)
	if !g.isBase("pypi/page/requests") {
		t.Error("the page is not in the base library")
	}
}

// Where it goes can be the cache, after all: what was held as the base
// library's is the cache's then.
func TestLocalRepositoryGoesIntoTheCacheAfterItsSummary(t *testing.T) {
	g := newCacheRig(t, t.TempDir(), 1<<20)
	result, err := g.importWith(tarOf(t, mavenRepository("")...), api.ImportOptions{Summary: true, Base: true})
	if err != nil || result.Review == nil || !result.Review.Base || result.Review.Fits == nil || !result.Review.Fits.Base || !result.Review.Fits.Cache {
		t.Fatalf("%+v %v", result, err)
	}
	no := false
	done, err := g.commit(api.ReviewChoices{ID: result.Review.ID, Default: api.ConflictsKeep, Base: &no})
	if err != nil || done.Added != 7 || done.Base != 0 || done.Bytes != result.Review.Bytes {
		t.Fatalf("%+v %v", done, err)
	}
	g.wantBase(0, 0)
	g.wantSize(7, result.Review.Bytes)
	// Discarded, nothing of it stays.
	g2 := newCacheRig(t, t.TempDir(), 1<<20)
	result, err = g2.importWith(tarOf(t, mavenRepository("")...), api.ImportOptions{Summary: true})
	if err != nil {
		t.Fatal(err)
	}
	must(t, g2.dropReview(result.Review.ID))
	g2.wantSize(0, 0)
	g2.wantBase(0, 0)
}

// Of a file that is here with other content, the one here stays unless the
// import's is taken; a page then says what the file that is here is.
func TestLocalRepositoryConflicts(t *testing.T) {
	g := newCacheRig(t, t.TempDir(), 1<<20)
	g.add("maven/org/example/lib/1.0/lib-1.0.jar", "another jar", true)
	g.add("pypi/file/requests/requests-2.32.3-py3-none-any.whl", "another wheel", true)
	upstream, _ := json.Marshal(simplePage{Versions: []string{"2.32.3"}, Files: []simpleFile{
		{Name: "requests-2.32.3-py3-none-any.whl", URL: "https://files.example/requests-2.32.3-py3-none-any.whl", Hashes: map[string]string{"sha256": sha256Of("another wheel")}, Python: ">=3.8"},
		{Name: "requests-2.31.0-py3-none-any.whl", URL: "https://files.example/requests-2.31.0-py3-none-any.whl", Hashes: map[string]string{"sha256": "00"}},
	}})
	g.add("pypi/page/requests", string(upstream), false)
	data := tarOf(t, append(mavenRepository(""), pythonPackages("")...)...)
	result, err := g.importWith(data, api.ImportOptions{Summary: true})
	if err != nil || result.Review.Conflicts != 2 || result.Review.Documents != 1 || result.Review.Default != api.ConflictsKeep {
		t.Fatalf("%+v %v", result.Review, err)
	}
	done, err := g.commit(api.ReviewChoices{ID: result.Review.ID, Default: api.ConflictsKeep, Take: []string{"pypi/file/requests/requests-2.32.3-py3-none-any.whl"}})
	if err != nil || done.Took != 1 || done.Kept != 1 || done.Merged != 1 {
		t.Fatalf("%+v %v", done, err)
	}
	g.want("maven/org/example/lib/1.0/lib-1.0.jar", "another jar")
	g.want("pypi/file/requests/requests-2.32.3-py3-none-any.whl", "requests wheel")
	raw, _ := g.read("pypi/page/requests")
	var page simplePage
	must(t, json.Unmarshal([]byte(raw), &page))
	if len(page.Files) != 2 || page.Files[0].Hashes["sha256"] != sha256Of("requests wheel") || page.Files[1].Name != "requests-2.31.0-py3-none-any.whl" || !slices.Equal(page.Versions, []string{"2.32.3"}) {
		t.Errorf("%s", raw)
	}
	// Where the file is the same, what the page here says of it stays.
	g2 := newCacheRig(t, t.TempDir(), 1<<20)
	same, _ := json.Marshal(simplePage{Files: []simpleFile{{Name: "requests-2.32.3-py3-none-any.whl", URL: "https://files.example/r.whl", Hashes: map[string]string{"sha256": sha256Of("requests wheel")}, Python: ">=3.8"}}})
	g2.add("pypi/page/requests", string(same), false)
	g2.add("pypi/file/requests/requests-2.32.3-py3-none-any.whl", "requests wheel", true)
	if _, err := g2.importWith(tarOf(t, pythonPackages("")...), api.ImportOptions{}); err != nil {
		t.Fatal(err)
	}
	g2.want("pypi/page/requests", string(same))
}

// A file that the archive has twice is taken once; two repositories in one
// archive each go where their poms say.
func TestLocalRepositoryRoots(t *testing.T) {
	g := newCacheRig(t, t.TempDir(), 1<<20)
	data := tarOf(t,
		file("a/m2/org/x/one/1.0/one-1.0.pom", localPOM("org.x", "one", "1.0")),
		file("a/m2/org/x/one/1.0/one-1.0.jar", "one"),
		file("b/other/com/y/two/2.0/two-2.0.pom", localPOM("com.y", "two", "2.0")),
		file("b/other/com/y/two/2.0/two-2.0.jar", "two"),
		// Its pom does not say where it is; most say a/m2.
		file("a/m2/org/x/three/3.0/three-3.0.pom", "<project><artifactId>three</artifactId><groupId>${g}</groupId></project>"),
		file("a/m2/org/x/three/3.0/three-3.0.jar", "three"),
		file("a/m2/org/x/four/4.0/four-4.0.pom", localPOM("org.x", "four", "4.0")),
		file("c/four/4.0/four-4.0.jar", "not below a/m2"),
		file("pkgs/requests-2.32.3-py3-none-any.whl", "wheel"),
		file("again/requests-2.32.3-py3-none-any.whl", "wheel, again"),
	)
	result, err := g.importWith(data, api.ImportOptions{})
	if err != nil {
		t.Fatal(err)
	}
	g.want("maven/org/x/one/1.0/one-1.0.jar", "one")
	g.want("maven/com/y/two/2.0/two-2.0.jar", "two")
	g.want("maven/org/x/three/3.0/three-3.0.jar", "three")
	g.want("pypi/file/requests/requests-2.32.3-py3-none-any.whl", "wheel")
	if got := skippedOf(result.Local); !countsAre(got, map[string]int{api.LocalSkipOutside: 1, api.LocalSkipTwice: 1}) {
		t.Errorf("%v", got)
	}
	if got := formsOf(result.Local); !strings.HasPrefix(got, `maven maven-repository 7 `) || !strings.HasSuffix(got, `"a/m2"; pypi python-packages 1 5 "pkgs"`) {
		t.Errorf("%s", got)
	}
	// Without any pom, what is where Maven would put it is Python's, if it is.
	g2 := newCacheRig(t, t.TempDir(), 1<<20)
	result, err = g2.importWith(tarOf(t, file("pkgs/requests/2.32.3/requests-2.32.3.tar.gz", "sdist"), file("pkgs/x/1.0/x-1.0.jar", "jar")), api.ImportOptions{})
	if err != nil || formsOf(result.Local) != `pypi python-packages 1 5 "pkgs/requests/2.32.3"` || skippedOf(result.Local)[api.LocalSkipUnknown] != 1 {
		t.Fatalf("%+v %v", result.Local, err)
	}
	g2.want("pypi/file/requests/requests-2.32.3.tar.gz", "sdist")
}

// What is not a plain copy of a folder is refused, and nothing changes.
func TestLocalArchivesThatAreRefused(t *testing.T) {
	g := newCacheRig(t, t.TempDir(), 1<<20)
	repo := mavenRepository("")
	for _, c := range []struct {
		name string
		data []byte
		why  string
	}{
		{"a symbolic link", tarOf(t, append(slices.Clone(repo), tarMember{name: "org/example/link.jar", kind: tar.TypeSymlink, link: "/etc/passwd"})...), api.ArchiveLink},
		{"a hard link", tarOf(t, append(slices.Clone(repo), tarMember{name: "org/example/lib/1.0/lib-1.0.jar2", kind: tar.TypeLink, link: "org/example/lib/1.0/lib-1.0.jar"})...), api.ArchiveLink},
		{"a device", tarOf(t, tarMember{name: "dev/null", kind: tar.TypeChar}), api.ArchiveLink},
		{"a pipe", tarOf(t, append(slices.Clone(repo), tarMember{name: "fifo", kind: tar.TypeFifo})...), api.ArchiveLink},
		{"a path out of it", tarOf(t, append(slices.Clone(repo), file("../../etc/cron.d/x", "x"))...), api.ArchivePath},
		{"a path out of it, later", tarOf(t, append(slices.Clone(repo), file("org/../../x-1.0.jar", "x"))...), api.ArchivePath},
		{"an absolute path", tarOf(t, file("/etc/passwd", "root")), api.ArchivePath},
		{"nothing that is known", tarOf(t, file("notes.txt", "x"), file("photo.jpg", "x")), api.ArchiveUnknown},
		{"an empty archive", tarOf(t), api.ArchiveUnknown},
		{"not an archive", []byte(strings.Repeat("not a tar file ", 100)), api.ArchiveUnknown},
		{"npm's cache", tarOf(t, file(".npm/_cacache/index-v5/aa/bb/cc", "{}"), file(".npm/_cacache/content-v2/sha512/aa/bb", "x")), api.ArchiveNPMCache},
	} {
		_, err := g.importWith(c.data, api.ImportOptions{Summary: true})
		var refusal *api.Error
		if !asError(err, &refusal) || refusal.Code != api.CodeInvalidArchive || refusal.Details["why"] != c.why {
			t.Errorf("%s: %v", c.name, err)
		}
		g.wantSize(0, 0)
		g.wantBase(0, 0)
	}
	// A gzipped archive that is damaged, or cut off.
	whole := gzipped(t, tarOf(t, repo...))
	damaged := slices.Clone(whole)
	damaged[len(damaged)/2] ^= 0xff
	// Stored as it is, a changed byte is known by gzip's checksum at its end
	// only, after the archive's last member.
	var stored bytes.Buffer
	z, err := gzip.NewWriterLevel(&stored, gzip.NoCompression)
	must(t, err)
	_, err = z.Write(tarOf(t, repo...))
	must(t, err)
	must(t, z.Close())
	changed := slices.Clone(stored.Bytes())
	at := bytes.Index(changed, []byte("jar of lib 1.0"))
	changed[at] = 'J'
	for _, data := range [][]byte{damaged, whole[:len(whole)/2], changed} {
		if _, err := g.importWith(data, api.ImportOptions{}); errorCode(err) != api.CodeInvalidArchive {
			t.Errorf("%v", err)
		}
		g.wantSize(0, 0)
	}
	if _, err := g.importWith(stored.Bytes(), api.ImportOptions{}); err != nil {
		t.Errorf("as it was: %v", err)
	}
}

// setMost changes the number of entries that there may be, as the cache's own
// work reads it.
func (g *cacheRig) setMost(n int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.most = n
}

func asError(err error, target **api.Error) bool {
	known, ok := err.(*api.Error)
	*target = known
	return ok
}

// Within the limits of the cache and of the base library, as an export is.
func TestLocalRepositoryWithinLimits(t *testing.T) {
	data := tarOf(t, mavenRepository("")...)
	g := newCacheRig(t, t.TempDir(), 200)
	_, err := g.importWith(data, api.ImportOptions{})
	var refusal *api.Error
	if !asError(err, &refusal) || refusal.Code != api.CodeCacheLimit || refusal.Details["limit_bytes"] != "200" {
		t.Errorf("more bytes than the cache takes: %v", err)
	}
	g.wantSize(0, 0)
	g = newCacheRig(t, t.TempDir(), 1<<20)
	g.setMost(5)
	for _, options := range []api.ImportOptions{{Base: true}, {Summary: true}} {
		_, err := g.importWith(data, options)
		var refusal *api.Error
		if !asError(err, &refusal) || refusal.Code != api.CodeCacheLimit || refusal.Details["most_entries"] != "5" {
			t.Errorf("%+v: more entries than there may be: %v", options, err)
		}
		g.wantSize(0, 0)
		g.wantBase(0, 0)
	}
	// Files and folders that are read.
	g.setMost(1)
	many := make([]tarMember, 0, 100_001)
	for i := range 100_001 {
		many = append(many, tarMember{name: fmt.Sprintf("d%d/", i), kind: tar.TypeDir})
	}
	_, err = g.importWith(tarOf(t, many...), api.ImportOptions{})
	if !asError(err, &refusal) || refusal.Details["why"] != api.ArchiveMembers {
		t.Errorf("%v", err)
	}
}

// The names of files, as they are read.
func TestLocalNames(t *testing.T) {
	for name, want := range map[string]string{
		"requests-2.32.3-py3-none-any.whl":               "requests",
		"Django-5.1-py3-none-any.whl":                    "django",
		"zope.interface-6.4-cp312-cp312-linux.whl":       "zope-interface",
		"numpy-2.1.0-1-cp312-cp312-manylinux_x86_64.whl": "numpy",
		"python-dateutil-2.8.2.tar.gz":                   "python-dateutil",
		"backports.zoneinfo-0.2.1.zip":                   "backports-zoneinfo",
		"pip-24.0.tar.bz2":                               "pip",
		"notes.tar.gz":                                   "",
		"x-y.tar.gz":                                     "",
		"bad-1.0.whl":                                    "",
		"requests-2.32.3-py3-none-any.whl.metadata":      "",
	} {
		if got := pythonProject(name); got != want {
			t.Errorf("%s: %q, want %q", name, got, want)
		}
	}
	for text, want := range map[string]string{
		"module golang.org/x/text\n":                "golang.org/x/text",
		"// x\nmodule \"example.com/m\" // y\n":     "example.com/m",
		"go 1.22\nmodulex y\nmodule\texample.com/n": "example.com/n",
		"nothing": "",
	} {
		if got := goModulePath([]byte(text)); got != want {
			t.Errorf("%q: %q, want %q", text, got, want)
		}
	}
	for escaped, want := range map[string]string{"v1.0.0-!r!c1": "v1.0.0-RC1", "v1.2.3": "v1.2.3", "v1!": "", "v!1": ""} {
		if got, ok := goUnescape(escaped); got != want && ok {
			t.Errorf("%s: %q", escaped, got)
		}
	}
	for name, want := range map[string]bool{"a/b": true, "./a": true, "a/../b": false, "../a": false, "/a": false, "a\x00b": false, "./": true} {
		if _, ok := localPath(name); ok != want {
			t.Errorf("%q: %v", name, ok)
		}
	}
}

// An installation may come with a local repository as well as with an export.
func TestSeedsMayBeLocalRepositories(t *testing.T) {
	dir := t.TempDir()
	write(t, dir+"/m2.tar.gz", string(gzipped(t, tarOf(t, mavenRepository("repository/")...))))
	g := newRig(t, func(o *Options) { o.SeedDir = dir })
	seeds := g.seedsDone()
	eventually(t, "the seed is imported", func() bool {
		seeds = g.state().Seeds
		return len(seeds) == 0 || seeds[0].State == api.SeedDone || seeds[0].State == api.SeedFailed
	})
	// Only *.tar is a seed.
	if len(seeds) != 0 {
		t.Fatalf("%+v", seeds)
	}
	write(t, dir+"/m2.tar", string(tarOf(t, mavenRepository("repository/")...)))
	g.reopen()
	seed := seedNamed(g.seedsDone("m2.tar"), "m2.tar")
	if seed.State != api.SeedDone || seed.Result == nil || seed.Result.Added != 7 || seed.Result.Base != 7 || seed.Result.Local == nil {
		t.Fatalf("%+v", seed)
	}
	g.want("/maven/org/example/child/1.0/child-1.0.jar", "jar of child")
}

var _ = context.Background
