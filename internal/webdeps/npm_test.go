package webdeps

import (
	"cmp"
	"crypto/sha1"
	"crypto/sha512"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	api "github.com/yosukeno/pogo/webdeps"
)

func integrity(content string) string {
	sum := sha512.Sum512([]byte(content))
	return "sha512-" + base64.StdEncoding.EncodeToString(sum[:])
}

// npmDoc is a package's document with one version for each archive.
func npmDoc(name string, archives map[string]string, dist func(version string) string) string {
	var versions []string
	for version, content := range archives {
		versions = append(versions, fmt.Sprintf(`%q: {"name": %q, "version": %q, "dist": {"integrity": %q, "shasum": "%x", "tarball": %q, "fileCount": 3}, "engines": {"node": ">=18"}}`,
			version, name, version, integrity(content), sha1.Sum([]byte(content)), dist(version)))
	}
	return fmt.Sprintf(`{"name": %q, "dist-tags": {"latest": "1.0.0"}, "versions": {%s}, "time": {"modified": "x"}}`, name, strings.Join(versions, ", "))
}

func jsonType(content string) func(http.ResponseWriter, *http.Request) {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		fmt.Fprint(w, content)
	}
}

func TestNPMGivesOutDocumentsAndArchives(t *testing.T) {
	g := newRig(t)
	r := newRepo(t, map[string]any{"/npm/a/-/a-1.0.0.tgz": "one", "/npm/@s/b/-/b-1.0.0.tgz": "scoped"})
	doc := npmDoc("a", map[string]string{"1.0.0": "one"}, func(v string) string { return r.at("repo.test") + "/npm/a/-/a-" + v + ".tgz" })
	scoped := npmDoc("@s/b", map[string]string{"1.0.0": "scoped"}, func(v string) string { return r.at("repo.test") + "/npm/@s/b/-/b-" + v + ".tgz" })
	r.put("/npm/a", jsonType(doc))
	r.put("/npm/@s%2fb", jsonType(scoped))
	g.set(api.NPM, r.inside("/npm"))

	// The address of the archive is here, and nothing else is changed.
	a := g.get("/npm/a", "Accept", "application/json")
	want := strings.ReplaceAll(doc, r.at("repo.test"), g.builds.URL)
	if a.status != http.StatusOK || a.body != want || a.header.Get("Content-Type") != "application/json" {
		t.Fatalf("%d %v\n%s\nwant\n%s", a.status, a.header, a.body, want)
	}
	for _, path := range []string{"/npm/@s%2fb", "/npm/@s%2Fb", "/npm/@s/b"} {
		if b := g.get(path); b.status != http.StatusOK || !strings.Contains(b.body, `"`+g.builds.URL+`/npm/@s/b/-/b-1.0.0.tgz"`) {
			t.Errorf("%s: %d %s", path, b.status, b.body)
		}
	}
	// It is where the tool asks for it, whatever that calls this.
	if b := g.get("/npm/a", "Host", "pogo-deps:8090"); !strings.Contains(b.body, `"http://pogo-deps:8090/npm/a/-/a-1.0.0.tgz"`) {
		t.Errorf("under another name: %s", b.body)
	}
	if b := g.get("/npm/a", "Host", "a;b&c"); !strings.Contains(b.body, `"http://pogo-deps/npm/a/-/a-1.0.0.tgz"`) {
		t.Errorf("under a name that is none: %s", b.body)
	}
	if b := g.get("/npm/a", "If-None-Match", a.header.Get("ETag")); b.status != http.StatusNotModified {
		t.Errorf("again: %d", b.status)
	}
	if b := g.get("/npm/a", "If-None-Match", a.header.Get("ETag"), "Host", "other"); b.status != http.StatusOK {
		t.Errorf("under another name, it is another document: %d", b.status)
	}
	if asked := strings.Join(r.asked(), " "); asked != "/npm/a /npm/@s%2fb" {
		t.Errorf("asked %s", asked)
	}
	g.want("/npm/a/-/a-1.0.0.tgz", "one")
	g.want("/npm/@s/b/-/b-1.0.0.tgz", "scoped")
	g.want("/npm/@s%2fb/-/b-1.0.0.tgz", "scoped")
	if asked := strings.Join(r.asked(), " "); asked != "/npm/a/-/a-1.0.0.tgz /npm/@s/b/-/b-1.0.0.tgz" {
		t.Errorf("asked %s", asked)
	}
	// One version, also by its tag.
	for _, path := range []string{"/npm/a/1.0.0", "/npm/a/latest", "/npm/@s/b/latest"} {
		b := g.get(path)
		var v struct {
			Version string
			Dist    struct{ Tarball string }
		}
		if err := json.Unmarshal([]byte(b.body), &v); err != nil || v.Version != "1.0.0" || !strings.HasPrefix(v.Dist.Tarball, g.builds.URL+"/npm/") {
			t.Errorf("%s: %v %s", path, err, b.body)
		}
	}
	g.refuse("/npm/a/2.0.0", http.StatusNotFound, "no such version")
	g.refuse("/npm/a/beta", http.StatusNotFound, "no such version")
	// What is known is known without the registry.
	g.unset(api.NPM)
	g.want("/npm/a/-/a-1.0.0.tgz", "one")
	if b := g.get("/npm/a"); b.status != http.StatusOK || !strings.Contains(b.body, `"`+g.builds.URL+`/npm/a/-/a-1.0.0.tgz"`) || !json.Valid([]byte(b.body)) {
		t.Errorf("without the registry: %s", b.body)
	}
	b := g.refuse("/npm/c", http.StatusFailedDependency, `{"error":"no npm repository is configured, and this is not in the cache"}`)
	if b.header.Get("Content-Type") != "application/json" {
		t.Errorf("npm shows what is in JSON: %v", b.header)
	}
	g.refuse("/npm/a/-/a-2.0.0.tgz", http.StatusFailedDependency, "no npm repository is configured")
	if b := g.get("/npm/-/ping"); b.status != http.StatusOK {
		t.Errorf("ping: %d", b.status)
	}
}

func TestNPMHasTwoFormsOfADocument(t *testing.T) {
	g := newRig(t)
	r := newRepo(t, map[string]any{"/a/-/a-1.0.0.tgz": "tgz"})
	versions := `"versions":{"1.0.0":{"dist":{"tarball":"` + r.at("repo.test") + `/a/-/a-1.0.0.tgz"}}}`
	r.put("/a", func(w http.ResponseWriter, req *http.Request) {
		if strings.Contains(req.Header.Get("Accept"), npmShort) {
			w.Header().Set("Content-Type", npmShort)
			fmt.Fprint(w, `{"name":"a",`+versions+`}`)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"name":"a",`+versions+`,"readme":"long"}`)
	})
	g.set(api.NPM, r.inside(""))
	g.want("/npm/a/-/a-1.0.0.tgz", "tgz")
	eventually(t, "it is kept", func() bool { return g.state().Cache.Entries == 1 })
	versions = strings.ReplaceAll(versions, r.at("repo.test"), g.builds.URL+"/npm")
	short, full := `{"name":"a",`+versions+`}`, `{"name":"a",`+versions+`,"readme":"long"}`
	const asNPM = "application/vnd.npm.install-v1+json; q=1.0, application/json; q=0.8, */*"
	if a := g.get("/npm/a", "Accept", asNPM); a.body != short || a.header.Get("Content-Type") != npmShort || a.header.Get("Vary") != "Accept" {
		t.Fatalf("%v %s", a.header, a.body)
	}
	if a := g.get("/npm/a/1.0.0", "Accept", asNPM); a.status != http.StatusOK || a.header.Get("Content-Type") != npmFull {
		t.Errorf("%v %s", a.header, a.body)
	}
	// Without the registry, whichever there is.
	g.unset(api.NPM)
	if a := g.get("/npm/a"); a.body != short || a.header.Get("Content-Type") != npmShort {
		t.Fatalf("%v %s", a.header, a.body)
	}
	g.set(api.NPM, r.inside(""))
	if a := g.get("/npm/a", "Accept", "application/json"); a.body != full || a.header.Get("Content-Type") != npmFull {
		t.Fatalf("%v %s", a.header, a.body)
	}
	g.unset(api.NPM)
	if a := g.get("/npm/a", "Accept", asNPM); a.body != short {
		t.Fatalf("%v %s", a.header, a.body)
	}
}

// Without a registry, what is not here is not offered: npm would take the
// newest, and not get it.
func TestNPMWithoutARegistryOffersWhatIsHere(t *testing.T) {
	g := newRig(t)
	r := newRepo(t, map[string]any{})
	doc := `{"name":"@s/a", "dist-tags" : {"latest":"2.0.0","beta":"3.0.0-rc.1","old":"1.2.0"},"versions": {`
	for i, version := range []string{"1.2.0", "1.10.0", "3.0.0-rc.1", "2.0.0", "1.9.0+build"} {
		if i > 0 {
			doc += " , "
		}
		doc += fmt.Sprintf(`"%s": {"version":"%s","dist":{"tarball":"%s/@s/a/-/a-%s.tgz"}}`, version, version, r.at("repo.test"), version)
		r.put("/@s/a/-/a-"+version+".tgz", version)
	}
	r.put("/@s%2fa", jsonType(doc+`, "none":{"version":"none"} }, "time":{}}`))
	g.set(api.NPM, r.inside(""))
	g.get("/npm/@s%2fa")
	for _, version := range []string{"1.2.0", "1.10.0", "3.0.0-rc.1", "1.9.0+build"} {
		g.want("/npm/@s/a/-/a-"+version+".tgz", version)
	}
	eventually(t, "they are kept", func() bool { return g.state().Cache.Entries == 5 })
	g.unset(api.NPM)
	var v struct {
		Name     string
		Tags     map[string]string `json:"dist-tags"`
		Versions map[string]struct{ Dist struct{ Tarball string } }
		Time     map[string]string
	}
	a := g.get("/npm/@s%2fa")
	if err := json.Unmarshal([]byte(a.body), &v); err != nil || v.Name != "@s/a" || v.Time == nil || len(v.Versions) != 4 || v.Versions["1.10.0"].Dist.Tarball != g.builds.URL+"/npm/@s/a/-/a-1.10.0.tgz" {
		t.Errorf("%v %s", err, a.body)
	}
	if fmt.Sprint(v.Tags) != "map[beta:3.0.0-rc.1 latest:1.10.0 old:1.2.0]" {
		t.Errorf("%v", v.Tags)
	}
	if b := g.get("/npm/@s/a/latest"); !strings.Contains(b.body, `"version":"1.10.0"`) {
		t.Errorf("%s", b.body)
	}
	g.refuse("/npm/@s/a/2.0.0", http.StatusNotFound, "no such version")
	if b := g.get("/npm/@s%2fa", "If-None-Match", a.header.Get("ETag")); b.status != http.StatusNotModified {
		t.Errorf("%d", b.status)
	}
	if _, err := g.p.cache.clean(t.Context(), nil, 0, ""); err != nil {
		t.Fatal(err)
	}
	g.set(api.NPM, r.inside(""))
	g.get("/npm/@s%2fa")
	g.unset(api.NPM)
	g.refuse("/npm/@s%2fa", http.StatusFailedDependency, "no npm repository is configured, and this is not in the cache")
}

func TestNPMVersionsHaveAnOrder(t *testing.T) {
	order := []string{"1.0.0-1", "1.0.0-2", "1.0.0-10", "1.0.0-alpha", "1.0.0-alpha.1", "1.0.0-alpha.beta", "1.0.0-rc.1", "2.0.0-rc.1", "0.1.0", "0.9.0", "0.10.0", "1.0.0", "1.0.1", "1.2.0", "1.10.0", "2.0.0", "10.0.0", "x.0.0"}
	for i, a := range order {
		for j, b := range order {
			if got := npmCompare(a, b); got != cmp.Compare(i, j) {
				t.Errorf("%s and %s: %d", a, b, got)
			}
		}
	}
	if npmCompare("1.0.0+a", "1.0.0+b") != 0 {
		t.Error("what it was built from counts")
	}
}

// A lock file has the addresses, so that npm ci asks for nothing else.
func TestNPMArchivesWithoutADocument(t *testing.T) {
	g := newRig(t)
	r := newRepo(t, map[string]any{"/a/-/a-1.0.0.tgz": "one"})
	g.set(api.NPM, r.inside(""))
	g.want("/npm/a/-/a-1.0.0.tgz", "one")
	if asked := strings.Join(r.asked(), " "); asked != "/a/-/a-1.0.0.tgz" {
		t.Errorf("asked %s", asked)
	}
	// A registry that has them somewhere else says so in the document.
	r.put("/download/a/2.0.0/abcdef", "two")
	r.put("/a", jsonType(npmDoc("a", map[string]string{"2.0.0": "two"}, func(v string) string { return r.at("repo.test") + "/download/a/" + v + "/abcdef" })))
	g.want("/npm/a/-/a-2.0.0.tgz", "two")
	if asked := strings.Join(r.asked(), " "); asked != "/a/-/a-2.0.0.tgz /a /download/a/2.0.0/abcdef" {
		t.Errorf("asked %s", asked)
	}
	g.refuse("/npm/a/-/a-3.0.0.tgz", http.StatusNotFound, "has no such thing")
	if a := g.get("/npm/a"); !strings.Contains(a.body, g.builds.URL+"/npm/a/-/a-2.0.0.tgz") {
		t.Errorf("a name that is none of an archive: %s", a.body)
	}
	// An odd name is kept: it is what lock files have.
	r.put("/odd/-/odd-v1.tgz", "odd")
	r.put("/odd", jsonType(npmDoc("odd", map[string]string{"1.0.0": "odd"}, func(string) string { return r.at("repo.test") + "/odd/-/odd-v1.tgz?x=1" })))
	if a := g.get("/npm/odd"); !strings.Contains(a.body, `"`+g.builds.URL+`/npm/odd/-/odd-v1.tgz"`) {
		t.Errorf("an odd name: %s", a.body)
	}
	g.want("/npm/odd/-/odd-v1.tgz", "odd")
	g.want("/npm/odd/-/odd-1.0.0.tgz", "odd") // which is the usual name of the same
}

// Old lock files have the addresses of registries that had other ways.
func TestNPMArchivesInOldLockFiles(t *testing.T) {
	g := newRig(t)
	r := newRepo(t, map[string]any{"/a/-/a-1.0.0.tgz": "one", "/@s/b/-/b-1.0.0.tgz": "scoped"})
	g.set(api.NPM, r.inside(""))
	g.want("/npm/a/download/a-1.0.0.tgz?cache=0&sync_timestamp=1", "one")
	g.want("/npm/@s/b/download/@s/b-1.0.0.tgz", "scoped")
	g.want("/npm/@s/b/-/@s/b-1.0.0.tgz", "scoped")
	g.want("/npm/@s%2fb/download/%40s/b-1.0.0.tgz", "scoped")
	if asked := strings.Join(r.asked(), " "); asked != "/a/-/a-1.0.0.tgz /@s/b/-/b-1.0.0.tgz" {
		t.Errorf("asked %s", asked)
	}
	for _, path := range []string{"a/download/@s/a-1.0.0.tgz", "@s/b/download/@t/b-1.0.0.tgz", "@s/b/other/@s/b-1.0.0.tgz", "a/upload/a-1.0.0.tgz", "@s/b/@s/b-1.0.0.tgz"} {
		if a := g.get("/npm/" + path); a.status != http.StatusNotFound {
			t.Errorf("%s: %d", path, a.status)
		}
	}
	if len(r.asked()) != 0 {
		t.Error("the registry was asked")
	}
}

func TestNPMArchivesAreWhatTheDocumentSays(t *testing.T) {
	g := newRig(t)
	r := newRepo(t, map[string]any{"/a/-/a-1.0.0.tgz": "something else", "/b/-/b-1.0.0.tgz": "something else", "/c/-/c-1.0.0.tgz": "right"})
	at := func(name string) func(string) string {
		return func(v string) string { return r.at("repo.test") + "/" + name + "/-/" + name + "-" + v + ".tgz" }
	}
	r.put("/a", jsonType(npmDoc("a", map[string]string{"1.0.0": "right"}, at("a"))))
	r.put("/b", jsonType(strings.ReplaceAll(npmDoc("b", map[string]string{"1.0.0": "right"}, at("b")), "integrity", "ignored"))) // has only a shasum
	r.put("/c", jsonType(npmDoc("c", map[string]string{"1.0.0": "right"}, at("c"))))
	g.set(api.NPM, r.inside(""))
	for _, name := range []string{"a", "b"} {
		g.get("/npm/" + name)
		// What is wrong is known only at its end, and then it is not given out.
		g.withhold("/npm/"+name+"/-/"+name+"-1.0.0.tgz", "something else")
		g.lastProblem(api.ProblemMismatch)
	}
	g.get("/npm/c")
	g.want("/npm/c/-/c-1.0.0.tgz", "right")
	eventually(t, "three documents and a file are kept", func() bool { return g.state().Cache.Entries == 4 })
}

func TestNPMFollowsTheDocumentOnlyToAllowedHosts(t *testing.T) {
	g := newRig(t)
	other := newRepo(t, map[string]any{"/files/a-1.0.0.tgz": "one"})
	r := newRepo(t, map[string]any{})
	r.put("/a", jsonType(npmDoc("a", map[string]string{"1.0.0": "one"}, func(string) string { return other.at("files.test") + "/files/a-1.0.0.tgz" })))
	s := r.inside("")
	g.set(api.NPM, s)
	g.get("/npm/a")
	g.refuse("/npm/a/-/a-1.0.0.tgz", http.StatusFailedDependency, "keeps this at a place that is not allowed in its settings")
	if p := g.lastProblem(api.ProblemFileHost); p.Host != other.host("files.test") || !strings.Contains(p.Message, "not among its file hosts") {
		t.Errorf("problem: %+v", p)
	}
	if asked := other.asked(); len(asked) != 0 {
		t.Fatalf("asked %v", asked)
	}
	s.FileHosts = []string{other.host("FILES.test")}
	g.set(api.NPM, s)
	g.want("/npm/a/-/a-1.0.0.tgz", "one")
}

func TestNPMTakesOnlyNamesOfPackages(t *testing.T) {
	g := newRig(t)
	r := newRepo(t, map[string]any{})
	g.set(api.NPM, r.inside("/registry"))
	for _, path := range []string{
		"", "-", "-/whoami", "-/all", "-/npm/v1/keys", "-/v1/search?text=x", "@s", "@s/", "@s%2f..", "@s%2f..%2fx", "@..%2fx", "@s%252fb", "a%2fb", "..", "../x", "a/..", "a/-/..", "a/-/../x.tgz",
		"a/-/x.zip", "a/-/a/b.tgz", "a/-", "a/b/c", "@s/b/c/d", "a/-/%2e%2e.tgz/x", ".a", "a b", "a%20b", "a/-/a%2f..%2fb.tgz", "@s/@t", "a/%2e%2e", "a//-/a.tgz", "@/b", "@s%2f", "_rewrite/../a",
	} {
		a := g.get("/npm/" + path)
		if a.status != http.StatusNotFound && a.status != http.StatusBadRequest || len(r.asked()) != 0 {
			t.Errorf("%q: %d", path, a.status)
		}
	}
	for path, want := range map[string]string{
		"a": "/registry/a", "JSONStream": "/registry/JSONStream", "@s/b": "/registry/@s%2fb", "a.b-c_d~e": "/registry/a.b-c_d~e", "_": "/registry/_",
		"maven": "/registry/maven", "npm": "/registry/npm", "a/-/a-1.0.0.tgz?write=true": "/registry/a/-/a-1.0.0.tgz",
	} {
		g.get("/npm/" + path)
		if asked := r.asked(); len(asked) == 0 || asked[0] != want {
			t.Errorf("%q: asked %v", path, asked)
		}
	}
}

func TestNPMTakesOnlyDocuments(t *testing.T) {
	g := newRig(t)
	r := newRepo(t, map[string]any{
		"/a": "<html>sign in</html>", "/b": jsonType(`[]`), "/c": jsonType(`{"versions": {"1.0.0": {"dist": {"tarball": "x"}}}`), "/d": jsonType(`"text"`), "/e": jsonType(``), "/f": jsonType(`{"a":1}{"b":2}`),
	})
	g.set(api.NPM, r.inside(""))
	for _, name := range []string{"a", "b", "c", "d", "e", "f"} {
		g.refuse("/npm/"+name, http.StatusBadGateway, "does not answer as one does")
	}
	if n := g.state().Cache.Entries; n != 0 {
		t.Errorf("%d entries", n)
	}
	// One without versions is one all the same.
	r.put("/g", jsonType(`{"name":"g","time":{"unpublished":{}}}`))
	g.want("/npm/g", `{"name":"g","time":{"unpublished":{}}}`)
}

func TestNPMArchivesAreFoundInDocuments(t *testing.T) {
	doc := ` {"versions" : { "1.0.0" :{"x":[1,{"dist":{"tarball":"no"}}],"dist":{"tarball":"https:\/\/r\/a-1.0.0.tgz","signatures":[{"sig":"\"}"}],"integrity":null}},"2.0.0":{"dist":[]},"3.0.0":{"dist":{"tarball":5}},
		"4.0.0":null,"5.0.0":{"dist":{"shasum":"x","tarball":"https://r/é.tgz"}}}, "other": {"versions":{"9":{"dist":{"tarball":"no"}}}} }
`
	d, err := readNPM([]byte(doc))
	if err != nil || len(d.archives) != 2 || d.tags != (span{}) || !json.Valid(d.versions.of([]byte(doc))) {
		t.Fatalf("%v %+v", err, d)
	}
	if a := d.archives[0]; a.version != "1.0.0" || a.url != "https://r/a-1.0.0.tgz" || string(a.address.of([]byte(doc))) != `"https:\/\/r\/a-1.0.0.tgz"` || !json.Valid(a.about.of([]byte(doc))) || !json.Valid([]byte("{"+string(a.member.of([]byte(doc)))+"}")) {
		t.Errorf("%+v", a)
	}
	if a := d.archives[1]; a.version != "5.0.0" || a.shasum != "x" || a.url != "https://r/é.tgz" {
		t.Errorf("%+v", a)
	}
	made := string(npmRewrite([]byte(doc), d, span{0, len(doc)}, "@s/a", "http://here"))
	want := strings.Replace(strings.Replace(doc, `"https:\/\/r\/a-1.0.0.tgz"`, `"http://here/npm/@s/a/-/a-1.0.0.tgz"`, 1), `"https://r/é.tgz"`, `"http://here/npm/@s/a/-/a-5.0.0.tgz"`, 1)
	if made != want {
		t.Errorf("%s\nwant\n%s", made, want)
	}
	// Of two, programs that read JSON take the last one.
	if d, err := readNPM([]byte(`{"versions":{"1.0.0":{"dist":{"tarball":"x"}}},"versions":{"2.0.0":{"dist":{"tarball":"y"}}}}`)); err != nil || len(d.archives) != 1 || d.archives[0].version != "2.0.0" {
		t.Errorf("%v %+v", err, d)
	}
	// Anything that is not whole.
	for cut := range len(strings.TrimSpace(doc)) {
		if found, err := readNPM([]byte(doc[:cut])); err == nil {
			t.Fatalf("%q: %+v", doc[:cut], found)
		}
	}
}

func FuzzNPMArchives(f *testing.F) {
	f.Add([]byte(`{"versions":{"1":{"dist":{"tarball":"x","integrity":"sha512-a"}}}}`))
	f.Add([]byte(`{"versions":{"1":{"dist":{"tarball":"A`))
	f.Add([]byte(`{"a":[[[{"b":"\\"}]]],"versions":{}}`))
	f.Add([]byte(`{}`))
	f.Add([]byte(`{"dist-tags":{"latest":"1"},"versions":{"1":{"dist":{"tarball":"x"}}}}`))
	f.Add([]byte(`{"versions":{"1":{"dist":{"tarball":"x"}}},"dist-tags":[],"versions":{"22":{"dist":{"tarball":"y"}}}}`))
	f.Fuzz(func(t *testing.T, doc []byte) {
		d, err := readNPM(doc)
		if err != nil {
			return
		}
		made := npmRewrite(doc, d, span{0, len(doc)}, "a", "http://here")
		present := npmPresent(doc, d, func(a npmArchive) bool { return len(a.version)%2 == 0 })
		if json.Valid(doc) && (!json.Valid(made) || !json.Valid(present)) {
			t.Errorf("%q became %q and %q", doc, made, present)
		}
	})
}

func TestNPMStrongestSum(t *testing.T) {
	good := sha512.Sum512([]byte("x"))
	for text, kind := range map[string]int{
		"sha512-" + base64.StdEncoding.EncodeToString(good[:]):                               sha512.Size,
		"sha1-" + base64.StdEncoding.EncodeToString(make([]byte, 20)) + " " + integrity("x"): sha512.Size,
		"sha256-" + base64.StdEncoding.EncodeToString(make([]byte, 32)) + "?opt sha1-AAAA":   32,
		"sha512-short sha384-" + base64.StdEncoding.EncodeToString(make([]byte, 48)):         48,
		"unknown-AAAA": 20,
		"":             20,
	} {
		a := npmArchive{integrity: text, shasum: strings.Repeat("0a", 20)}
		if s := a.sum(); s == nil || s.make().Size() != kind {
			t.Errorf("%q: %+v", text, s)
		}
	}
	if s := (npmArchive{integrity: "sha512-!", shasum: "zz"}).sum(); s != nil {
		t.Errorf("%+v", s)
	}
}

func TestNPMLargeDocumentsAreQuick(t *testing.T) {
	var b strings.Builder
	b.WriteString(`{"name":"a","versions":{`)
	for i := range 4000 {
		if i > 0 {
			b.WriteByte(',')
		}
		fmt.Fprintf(&b, `"1.0.%d":{"name":"a","readme":%q,"dist":{"tarball":"https://repo/a/-/a-1.0.%d.tgz"}}`, i, strings.Repeat("text ", 300), i)
	}
	b.WriteString(`}}`)
	started := time.Now()
	d, err := readNPM([]byte(b.String()))
	if err != nil || len(d.archives) != 4000 {
		t.Fatal(err, len(d.archives))
	}
	npmRewrite([]byte(b.String()), d, span{0, b.Len()}, "a", "http://here")
	if took := time.Since(started); took > 10*time.Second {
		t.Errorf("%d MiB took %v", b.Len()>>20, took)
	} else {
		t.Logf("%d MiB took %v", b.Len()>>20, took)
	}
}
