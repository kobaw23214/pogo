package webdeps

import (
	"crypto/md5"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"

	api "github.com/yosukeno/pogo/webdeps"
)

func sha(content string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(content))) }

func typed(media, content string) func(http.ResponseWriter, *http.Request) {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", media)
		fmt.Fprint(w, content)
	}
}

const pipAccept = "application/vnd.pypi.simple.v1+json, application/vnd.pypi.simple.v1+html; q=0.1, text/html; q=0.01"

// simpleAnswer is a page in JSON.
type simpleAnswer struct {
	Meta struct {
		Version string `json:"api-version"`
	}
	Name     string
	Versions []string
	Files    []struct {
		Filename string
		URL      string
		Hashes   map[string]string
		Python   string          `json:"requires-python"`
		Metadata json.RawMessage `json:"core-metadata"`
		Old      json.RawMessage `json:"dist-info-metadata"`
		Yanked   json.RawMessage
		Size     int64
		Uploaded string `json:"upload-time"`
	}
}

func readAnswer(t *testing.T, a answered) simpleAnswer {
	t.Helper()
	var v simpleAnswer
	if err := json.Unmarshal([]byte(a.body), &v); err != nil || a.status != http.StatusOK {
		t.Fatalf("%d %v %s", a.status, err, a.body)
	}
	return v
}

func TestPyPIReadsJSONAndGivesOutBothForms(t *testing.T) {
	g := newRig(t)
	files := newRepo(t, map[string]any{"/p/six-1.0-py3-none-any.whl": "wheel", "/p/six-1.0-py3-none-any.whl.metadata": "Name: six", "/p/six-1.0.tar.gz": "source"})
	at := files.at("files.test") + "/p/"
	r := newRepo(t, map[string]any{"/simple/six/": typed(simpleJSON, fmt.Sprintf(`{"meta":{"api-version":"1.3","_last-serial":5},"name":"six","versions":["1.0"],"project-status":{"status":"active"},"files":[
		{"filename":"six-1.0-py3-none-any.whl","url":"%ssix-1.0-py3-none-any.whl","hashes":{"sha256":"%s"},"requires-python":">=2.7, <3","core-metadata":{"sha256":"%s"},"yanked":false,"size":5,"upload-time":"2026-01-01T00:00:00Z","provenance":"https://pypi.org/x"},
		{"filename":"six-1.0.tar.gz","url":"%ssix-1.0.tar.gz","hashes":{},"requires-python":null,"core-metadata":false,"yanked":"it is <broken>"}]}`, at, sha("wheel"), sha("Name: six"), at))})
	s := r.inside("/simple")
	s.FileHosts = []string{files.host("files.test")}
	g.set(api.PyPI, s)

	a := g.get("/pypi/simple/six/", "Accept", pipAccept)
	if a.header.Get("Content-Type") != simpleJSON || a.header.Get("Vary") != "Accept" || a.header.Get("Cache-Control") != "no-cache" {
		t.Errorf("headers: %v", a.header)
	}
	if strings.Contains(a.body, "files.test") || strings.Contains(a.body, "pypi.org") {
		t.Errorf("it says where files are: %s", a.body)
	}
	if again := g.get("/pypi/simple/six/", "Accept", pipAccept, "If-None-Match", a.header.Get("ETag")); again.status != http.StatusNotModified {
		t.Errorf("again: %d", again.status)
	}
	if other := g.get("/pypi/simple/six/", "Accept", simpleHTML, "If-None-Match", a.header.Get("ETag")); other.status != http.StatusOK {
		t.Errorf("in another form: %d", other.status)
	}
	v := readAnswer(t, a)
	if v.Meta.Version != "1.1" || v.Name != "six" || len(v.Versions) != 1 || len(v.Files) != 2 {
		t.Fatalf("%+v", v)
	}
	wheel, source := v.Files[0], v.Files[1]
	if wheel.Filename != "six-1.0-py3-none-any.whl" || wheel.URL != "../../files/six/six-1.0-py3-none-any.whl" || wheel.Hashes["sha256"] != sha("wheel") || wheel.Python != ">=2.7, <3" ||
		string(wheel.Metadata) != `{"sha256":"`+sha("Name: six")+`"}` || string(wheel.Old) != string(wheel.Metadata) || wheel.Yanked != nil || wheel.Size != 5 || wheel.Uploaded != "2026-01-01T00:00:00Z" {
		t.Errorf("%+v", wheel)
	}
	var reason string
	if source.Metadata != nil || json.Unmarshal(source.Yanked, &reason) != nil || reason != "it is <broken>" || source.Hashes == nil || source.Python != "" {
		t.Errorf("%+v", source)
	}
	// Somebody else wants HTML.
	b := g.get("/pypi/simple/six/", "Accept", "text/html")
	if b.header.Get("Content-Type") != "text/html; charset=utf-8" {
		t.Errorf("headers: %v", b.header)
	}
	for _, want := range []string{
		`<meta name="pypi:repository-version" content="1.0">`,
		`<a href="../../files/six/six-1.0-py3-none-any.whl#sha256=` + sha("wheel") + `" data-requires-python="&gt;=2.7, &lt;3" data-dist-info-metadata="sha256=` + sha("Name: six") + `" data-core-metadata="sha256=` + sha("Name: six") + `">six-1.0-py3-none-any.whl</a>`,
		`<a href="../../files/six/six-1.0.tar.gz" data-yanked="it is &lt;broken&gt;">six-1.0.tar.gz</a>`,
	} {
		if !strings.Contains(b.body, want) {
			t.Errorf("no %s in\n%s", want, b.body)
		}
	}
	// And this can be read again.
	page, err := readSimple([]byte(b.body), "text/html", mustParse(t, "http://here/pypi/simple/six/"))
	if err != nil || len(page.Files) != 2 || page.Files[0].URL != "http://here/pypi/files/six/six-1.0-py3-none-any.whl" || page.Files[0].Hashes["sha256"] != sha("wheel") || page.Files[0].Python != ">=2.7, <3" || page.Files[1].YankedReason != "it is <broken>" {
		t.Errorf("%v %+v", err, page)
	}
	if asked := strings.Join(r.asked(), " "); asked != "/simple/six/" {
		t.Errorf("asked %s", asked)
	}
	// The files.
	g.want("/pypi/files/six/six-1.0-py3-none-any.whl", "wheel")
	g.want("/pypi/files/six/six-1.0-py3-none-any.whl.metadata", "Name: six")
	g.want("/pypi/files/six/six-1.0.tar.gz", "source")
	g.refuse("/pypi/files/six/six-1.0.tar.gz.metadata", http.StatusNotFound, "no such file")
	g.refuse("/pypi/files/six/six-2.0.tar.gz", http.StatusNotFound, "no such file")
	if asked := strings.Join(files.asked(), " "); asked != "/p/six-1.0-py3-none-any.whl /p/six-1.0-py3-none-any.whl.metadata /p/six-1.0.tar.gz" {
		t.Errorf("asked %s", asked)
	}
	// Without the index, there is what there is.
	g.unset(api.PyPI)
	g.want("/pypi/files/six/six-1.0-py3-none-any.whl", "wheel")
	without := readAnswer(t, g.get("/pypi/simple/six/", "Accept", pipAccept))
	if len(without.Files) != 2 || !reflect.DeepEqual(without.Files, v.Files) {
		t.Errorf("%+v\nwant %+v", without.Files, v.Files)
	}
	g.p.cache.mu.Lock()
	g.p.cache.removeLocked(entryName("pypi/file/six/six-1.0.tar.gz"))
	g.p.cache.removeLocked(entryName("pypi/file/six/six-1.0-py3-none-any.whl.metadata"))
	g.p.cache.mu.Unlock()
	without = readAnswer(t, g.get("/pypi/simple/six/", "Accept", pipAccept))
	if len(without.Files) != 1 || without.Files[0].Filename != "six-1.0-py3-none-any.whl" || without.Files[0].Metadata != nil {
		t.Errorf("%+v", without.Files)
	}
	g.p.cache.mu.Lock()
	g.p.cache.removeLocked(entryName("pypi/file/six/six-1.0-py3-none-any.whl"))
	g.p.cache.mu.Unlock()
	g.refuse("/pypi/simple/six/", http.StatusFailedDependency, "no PyPI repository is configured, and this is not in the cache")
	g.refuse("/pypi/simple/other/", http.StatusFailedDependency, "no PyPI repository is configured, and this is not in the cache")
	g.refuse("/pypi/files/other/x.whl", http.StatusFailedDependency, "no PyPI repository is configured")
}

func mustParse(t *testing.T, text string) *url.URL {
	t.Helper()
	u, err := url.Parse(text)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func TestPyPIReadsHTML(t *testing.T) {
	g := newRig(t)
	r := newRepo(t, map[string]any{"/pypi/packages/aa/ruamel_yaml-1.0%2Bcu118.whl": "one", "/pypi/packages/bb/old.tar.gz": "two"})
	r.put("/pypi/simple/ruamel-yaml/", typed("text/html; charset=utf-8", `<!DOCTYPE html><html><head><title>Links</title><meta name="pypi:repository-version" content="1.0"><script>var a = "<a href='no'>";</script></head>
<body><h1>Links for ruamel-yaml</h1><!-- <a href="../../packages/commented.whl">x</a> -->
<form action="refresh" method="post"><input type="submit" value="Refresh"></form>
<a HREF='../../packages/aa/ruamel_yaml-1.0%2Bcu118.whl#sha256=`+strings.ToUpper(sha("one"))+`' data-requires-python="&gt;=3.8" data-core-metadata=true>ruamel_yaml-1.0+cu118.whl</a><br/>
<a rel="internal" href="../../packages/bb/old.tar.gz#md5=`+fmt.Sprintf("%x", md5.Sum([]byte("two")))+`" data-yanked>old.tar.gz</a>
<a href="https://elsewhere.test/x.whl#sha256=short">x.whl</a><a name="top">no link</a><a href="javascript:alert(1)">js</a><a href="ftp://a/b.whl">ftp</a><a href="../../packages/">up</a><a href="../../packages/%2e%2e">up</a><a href="../../packages/LICENSE">no file of a kind</a><a href="http://u:p@h/y.whl">y</a>
</body></html>`))
	g.set(api.PyPI, r.inside("/pypi/simple/"))
	v := readAnswer(t, g.get("/pypi/simple/ruamel-yaml/", "Accept", pipAccept))
	if v.Meta.Version != "1.0" || len(v.Files) != 3 {
		t.Fatalf("%+v", v)
	}
	if f := v.Files[0]; f.Filename != "ruamel_yaml-1.0+cu118.whl" || f.Hashes["sha256"] != sha("one") || f.Python != ">=3.8" || string(f.Metadata) != "true" || f.Yanked != nil {
		t.Errorf("%+v", f)
	}
	if f := v.Files[1]; f.Filename != "old.tar.gz" || f.Hashes["md5"] == "" || string(f.Yanked) != "true" {
		t.Errorf("%+v", f)
	}
	if f := v.Files[2]; f.Filename != "x.whl" || len(f.Hashes) != 0 {
		t.Errorf("%+v", f)
	}
	g.want("/pypi/files/ruamel-yaml/ruamel_yaml-1.0+cu118.whl", "one")
	g.want("/pypi/files/ruamel-yaml/ruamel_yaml-1.0%2Bcu118.whl", "one")
	g.want("/pypi/files/ruamel-yaml/old.tar.gz", "two")
	g.refuse("/pypi/files/ruamel-yaml/x.whl", http.StatusFailedDependency, "not allowed in its settings")
}

func TestPyPINamesHaveOneWayOfWritingThem(t *testing.T) {
	g := newRig(t)
	r := newRepo(t, map[string]any{"/simple/ruamel-yaml/": typed(simpleJSON, `{"meta":{"api-version":"1.0"},"name":"x","files":[]}`)})
	g.set(api.PyPI, r.inside("/simple"))
	for _, path := range []string{"Ruamel.YAML/", "ruamel__yaml/", "ruamel-yaml", "ruamel.yaml"} {
		if a := g.get("/pypi/simple/" + path); a.status != http.StatusMovedPermanently || a.header.Get("Location") != "/pypi/simple/ruamel-yaml/" {
			t.Errorf("%s: %d %v", path, a.status, a.header)
		}
	}
	if v := readAnswer(t, g.get("/pypi/simple/ruamel-yaml/", "Accept", pipAccept)); len(v.Files) != 0 || v.Files == nil {
		t.Errorf("%+v", v)
	}
}

func TestPyPITakesOnlyNames(t *testing.T) {
	g := newRig(t)
	r := newRepo(t, map[string]any{})
	g.set(api.PyPI, r.inside("/simple"))
	for _, path := range []string{
		"", "simple", "simple/", "simple/../x/", "simple/%2e%2e/", "simple/a%2fb/", "simple/a/b/", "simple/-a/", "simple/a-/", "simple/.a/", "files/six", "files/six/", "files/six/../x", "files/six/%2e%2e",
		"files/six/a/b", "files/six/.whl", "files/..%2fx/a.whl", "files/six/a%252f", "simple/a%20b/", "packages/x", "simple//six/", "files/six/a.whl/",
	} {
		if a := g.get("/pypi/" + path); a.status != http.StatusNotFound || len(r.asked()) != 0 {
			t.Errorf("%q: %d", path, a.status)
		}
	}
}

func TestPyPIFilesAreWhatThePageSays(t *testing.T) {
	g := newRig(t)
	r := newRepo(t, map[string]any{"/f/a.whl": "something else", "/f/b.whl": "something else"})
	r.put("/simple/a/", typed("text/html", `<a href="/f/a.whl#sha256=`+sha("right")+`">a</a><a href="/f/b.whl#md5=`+fmt.Sprintf("%x", md5.Sum([]byte("right")))+`">b</a>`))
	g.set(api.PyPI, r.inside("/simple"))
	for _, name := range []string{"a.whl", "b.whl"} {
		g.withhold("/pypi/files/a/"+name, "something else")
		g.lastProblem(api.ProblemMismatch)
	}
	r.put("/simple/m/", typed("text/html", `<a href="/f/m.whl" data-core-metadata="sha256=`+sha("right")+`">m</a>`))
	r.put("/f/m.whl.metadata", "something else")
	g.withhold("/pypi/files/m/m.whl.metadata", "something else")
	g.lastProblem(api.ProblemMismatch)
	r.put("/f/m.whl.metadata", "right")
	g.want("/pypi/files/m/m.whl.metadata", "right")
	// Another file under the name of one that is in the cache: the page counts.
	r.put("/f/a.whl", "right")
	g.want("/pypi/files/a/a.whl", "right")
	r.put("/simple/a/", typed("text/html", `<a href="/f/a.whl#sha256=`+sha("newer")+`">a</a>`))
	r.put("/f/a.whl", "newer")
	g.want("/pypi/files/a/a.whl", "right")
	g.clock.advance(time.Hour)
	g.want("/pypi/files/a/a.whl", "newer")
}

func TestPyPITakesOnlyPages(t *testing.T) {
	g := newRig(t)
	r := newRepo(t, map[string]any{
		"/simple/a/": typed("application/json", `{"files":[]}`), "/simple/b/": typed(simpleJSON, `{"files":[]}`), "/simple/c/": typed(simpleJSON, `<html>`), "/simple/d/": typed("text/html", ``),
		"/simple/e/": typed("text/html", `<html><form><input name="user"><input type="PASSWORD" name="p"></form></html>`), "/simple/f/": typed(simpleJSON, `{"meta":{"api-version":"2.0"},"files":[]}`),
		"/simple/g/": typed("text/plain", `<a href="x.whl">`), "/simple/h/": typed("text/html", `just text`),
	})
	g.set(api.PyPI, r.inside("/simple"))
	for _, name := range []string{"a", "b", "c", "d", "e", "f", "g", "h"} {
		g.refuse("/pypi/simple/"+name+"/", http.StatusBadGateway, "does not answer as one does")
	}
}

func TestPyPIGivesOutTheFormThatIsLikedBest(t *testing.T) {
	for accept, want := range map[string]string{
		"":                                     "text/html",
		"*/*":                                  "text/html",
		pipAccept:                              simpleJSON,
		"text/html":                            "text/html",
		simpleHTML:                             simpleHTML,
		simpleJSON + ";q=0.1, text/html;q=0.9": "text/html",
		"application/vnd.pypi.simple.latest+json":                    simpleJSON,
		"application/vnd.pypi.simple.latest+html, image/png":         simpleHTML,
		"application/vnd.pypi.simple.v1+json;q=nonsense, text/html;": "text/html",
		simpleJSON + ";q=0": "text/html",
	} {
		if got := simpleForm([]string{accept}); got != want {
			t.Errorf("%q: %s, want %s", accept, got, want)
		}
	}
}

// A file that is here is given out even when the page it was on is not.
func TestPyPIFileWithoutItsPage(t *testing.T) {
	g := newRig(t)
	r := newRepo(t, map[string]any{"/f/a.whl": "one", "/simple/a/": typed("text/html", `<a href="/f/a.whl">a</a>`)})
	g.set(api.PyPI, r.inside("/simple"))
	g.want("/pypi/files/a/a.whl", "one")
	eventually(t, "both are kept", func() bool { return g.state().Cache.Entries == 2 })
	g.p.cache.mu.Lock()
	g.p.cache.removeLocked(entryName("pypi/page/a"))
	g.p.cache.mu.Unlock()
	r.put("/simple/a/", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusServiceUnavailable) })
	g.want("/pypi/files/a/a.whl", "one")
	g.refuse("/pypi/files/a/b.whl", http.StatusBadGateway, "503")
	r.Close()
	g.want("/pypi/files/a/a.whl", "one")
	g.unset(api.PyPI)
	g.want("/pypi/files/a/a.whl", "one")
}

func FuzzSimplePages(f *testing.F) {
	f.Add([]byte(`<a href="x.whl#sha256=0">x</a>`), true)
	f.Add([]byte(`{"meta":{"api-version":"1.0"},"files":[{"url":"x.whl","yanked":true}]}`), false)
	from := &url.URL{Scheme: "https", Host: "repo.test", Path: "/simple/a/"}
	f.Fuzz(func(t *testing.T, raw []byte, isHTML bool) {
		media := simpleJSON
		if isHTML {
			media = "text/html"
		}
		page, err := readSimple(raw, media, from)
		if err != nil {
			return
		}
		for _, file := range page.Files {
			if !plain(file.Name) || !pypiFile.MatchString(file.Name) {
				t.Errorf("a file called %q", file.Name)
			}
			if u, err := url.Parse(file.URL); err != nil || u.Host == "" || u.User != nil {
				t.Errorf("a file at %q", file.URL)
			}
		}
		again, err := readSimple(page.html("a"), "text/html", from)
		if err != nil || len(again.Files) != len(page.Files) {
			t.Errorf("%v: %d files became %d", err, len(page.Files), len(again.Files))
		}
	})
}
