package webdeps

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	api "github.com/yosukeno/pogo/webdeps"
)

func TestGoGivesOutModules(t *testing.T) {
	g := newRig(t)
	r := newRepo(t, map[string]any{
		"/go/github.com/!burnt!sushi/toml/@v/list":                    "v1.3.2\n",
		"/go/github.com/!burnt!sushi/toml/@v/v1.3.2.info":             `{"Version":"v1.3.2"}`,
		"/go/github.com/!burnt!sushi/toml/@v/v1.3.2.mod":              "module github.com/BurntSushi/toml\n",
		"/go/github.com/!burnt!sushi/toml/@v/v1.3.2.zip":              "PK",
		"/go/github.com/!burnt!sushi/toml/@latest":                    `{"Version":"v1.3.2"}`,
		"/go/github.com/!burnt!sushi/toml/@v/master.info":             `{"Version":"v1.3.3-0.20260101000000-abcdefabcdef"}`,
		"/go/gopkg.in/yaml.v2/@v/v2.4.0+incompatible.mod":             "module x\n",
		"/go/example.com/a/v2/@v/v2.0.0-!r!c.1.info":                  "{}",
		"/go/golang.org/toolchain/@v/v0.0.1-go1.26.0.linux-amd64.zip": "PK2",
	})
	g.set(api.Go, r.inside("/go"))
	const base = "/go/github.com/!burnt!sushi/toml/"
	g.want(base+"@v/list", "v1.3.2\n")
	g.want(base+"@v/v1.3.2.info", `{"Version":"v1.3.2"}`)
	g.want(base+"@v/v1.3.2.mod", "module github.com/BurntSushi/toml\n")
	g.want(base+"@v/v1.3.2.zip", "PK")
	g.want(base+"@latest", `{"Version":"v1.3.2"}`)
	g.want(base+"@v/master.info", `{"Version":"v1.3.3-0.20260101000000-abcdefabcdef"}`)
	g.want("/go/gopkg.in/yaml.v2/@v/v2.4.0+incompatible.mod", "module x\n")
	g.want("/go/example.com/a/v2/@v/v2.0.0-!r!c.1.info", "{}")
	g.want("/go/golang.org/toolchain/@v/v0.0.1-go1.26.0.linux-amd64.zip", "PK2")
	if n := len(r.asked()); n != 9 {
		t.Errorf("asked %d times", n)
	}
	// What may change is asked for again, what is at a version is not.
	g.clock.advance(time.Hour)
	for _, path := range []string{"@v/list", "@v/v1.3.2.info", "@v/v1.3.2.mod", "@v/v1.3.2.zip", "@latest", "@v/master.info"} {
		g.get(base + path)
	}
	if asked := strings.Join(r.asked(), " "); asked != "/go/github.com/!burnt!sushi/toml/@v/list /go/github.com/!burnt!sushi/toml/@latest /go/github.com/!burnt!sushi/toml/@v/master.info" {
		t.Errorf("asked %s", asked)
	}
	if a := g.get(base + "@v/v1.3.2.zip"); a.header.Get("Content-Type") != "application/zip" {
		t.Errorf("type: %v", a.header)
	}
	g.refuse(base+"@v/v9.9.9.info", http.StatusNotFound, "the Go repository has no such thing")
	r.put("/go/github.com/!burnt!sushi/toml/@v/v9.9.9.info", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusGone) })
	g.refuse(base+"@v/v9.9.9.info", http.StatusNotFound, "has no such thing")
	// Without the repository, there is what there is.
	const list = "v1.3.2 2026-01-01T00:00:00Z\n\nv1.3.3\n v1.4.0-RC.1\r\n"
	r.put("/go/github.com/!burnt!sushi/toml/@v/list", list)
	r.put("/go/github.com/!burnt!sushi/toml/@v/v1.4.0-!r!c.1.mod", "module github.com/BurntSushi/toml\n")
	g.clock.advance(time.Hour)
	g.want(base+"@v/list", list)
	g.want(base+"@v/v1.4.0-!r!c.1.mod", "module github.com/BurntSushi/toml\n")
	eventually(t, "it is kept", func() bool { return g.p.cache.has("go/github.com/!burnt!sushi/toml/@v/v1.4.0-!r!c.1.mod") })
	g.unset(api.Go)
	g.want(base+"@v/list", "v1.3.2\nv1.4.0-RC.1\n")
	for _, path := range []string{"@v/list", "@v/v1.3.2.info", "@v/v1.3.2.zip", "@latest"} {
		if a := g.get(base + path); a.status != http.StatusOK {
			t.Errorf("%s: %d", path, a.status)
		}
	}
	a := g.refuse(base+"@v/v1.4.0.zip", http.StatusFailedDependency, "no Go repository is configured, and this is not in the cache")
	if a.header.Get("Content-Type") != "text/plain; charset=utf-8" {
		t.Errorf("the go command shows only plain text: %v", a.header) // which it does
	}
	// A list is whole, or is none.
	g.set(api.Go, r.inside("/go"))
	r.put("/go/github.com/!burnt!sushi/toml/@v/list", "v1.3.2\n"+strings.Repeat("x", 100_000))
	g.clock.advance(time.Hour)
	g.get(base + "@v/list")
	g.unset(api.Go)
	g.refuse(base+"@v/list", http.StatusInternalServerError, "the dependency proxy failed")
}

func TestGoTakesOnlyPathsOfModules(t *testing.T) {
	g := newRig(t)
	r := newRepo(t, map[string]any{})
	s := r.inside("/goproxy")
	s.SumDB = r.at("sum.test")
	g.set(api.Go, s)
	for _, path := range []string{
		"", "@v/list", "example.com", "example.com/@v/", "example.com/@v/v1.0.0.exe", "example.com/@v/.zip", "example.com/../@v/list", "example.com/@v/..%2flist",
		"example.com/a/@v/../../b", "Example.com/@v/list", "example.com/!A/@v/list", "example.com/a!/@v/list", "example.com/@v/v1.0.0.zip/x", "example.com/.git/@v/list",
		"example.com/a@b/@v/list", "example.com/@v/@latest", "sumdb/sum.golang.org/../x", "sumdb/sum.golang.org/tile/8/0/../../x", "sumdb/sum.golang.org/tile/8/0/x1/234",
		"sumdb/sum.golang.org/lookup/../x@v1.0.0", "sumdb/sum.golang.org/lookup/x", "sumdb/sum.golang.org/lookup/example.com@master", "sumdb/sum.golang.org/x", "sumdb/sum.golang.org",
		"sumdb/sum.example.com/latest", "sumdb//latest",
	} {
		if a := g.get("/go/" + path); a.status != http.StatusNotFound || len(r.asked()) != 0 {
			t.Errorf("%q: %d", path, a.status)
		}
	}
}

func TestGoChecksumDatabase(t *testing.T) {
	g := newRig(t)
	r := newRepo(t, map[string]any{
		"/sums/latest": "go.sum database tree\n1\n", "/sums/tile/8/0/x001/234": "tile", "/sums/tile/8/1/000.p/7": "part", "/sums/tile/8/data/x001/234": "data",
		"/sums/lookup/github.com/!burnt!sushi/toml@v1.3.2": "known", "/sums/lookup/gopkg.in/yaml.v2@v2.4.0+incompatible": "known too",
	})
	const base = "/go/sumdb/sum.golang.org/"
	// Nothing configured, or a repository without one: the go command is told
	// so, in the only way that it takes for that.
	g.refuse(base+"supported", http.StatusNotFound, "no checksum database is configured")
	g.refuse(base+"latest", http.StatusFailedDependency, "no Go repository is configured")
	g.set(api.Go, r.inside("/go"))
	g.refuse(base+"supported", http.StatusNotFound, "no checksum database is configured")
	g.refuse(base+"lookup/example.com@v1.0.0", http.StatusNotFound, "no checksum database is configured")
	s := r.inside("/go")
	s.SumDB = r.at("sum.test") + "/sums"
	g.set(api.Go, s)
	if a := g.get(base + "supported"); a.status != http.StatusOK || a.body != "" {
		t.Fatalf("supported: %d %q", a.status, a.body)
	}
	if asked := r.asked(); len(asked) != 0 {
		t.Errorf("asked %v", asked)
	}
	g.want(base+"latest", "go.sum database tree\n1\n")
	g.want(base+"tile/8/0/x001/234", "tile")
	g.want(base+"tile/8/1/000.p/7", "part")
	g.want(base+"tile/8/data/x001/234", "data")
	g.want(base+"lookup/github.com/!burnt!sushi/toml@v1.3.2", "known")
	g.want(base+"lookup/gopkg.in/yaml.v2@v2.4.0+incompatible", "known too")
	g.refuse(base+"lookup/example.com@v1.0.0", http.StatusNotFound, "has no such thing")
	r.asked()
	g.clock.advance(time.Hour)
	g.want(base+"latest", "go.sum database tree\n1\n")
	g.want(base+"tile/8/0/x001/234", "tile")
	g.want(base+"lookup/github.com/!burnt!sushi/toml@v1.3.2", "known")
	if asked := strings.Join(r.asked(), " "); asked != "/sums/latest" {
		t.Errorf("asked %s", asked)
	}
	g.unset(api.Go)
	g.refuse(base+"supported", http.StatusNotFound, "no checksum database is configured")
}

func TestGoTakesNoWebPage(t *testing.T) {
	g := newRig(t)
	page := func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, "<html>")
	}
	r := newRepo(t, map[string]any{
		"/example.com/a/@v/list": page, "/example.com/a/@v/v1.0.0.zip": page, "/example.com/a/@latest": "not JSON", "/example.com/a/@v/main.info": page,
	})
	g.set(api.Go, r.inside(""))
	for _, path := range []string{"@v/list", "@v/v1.0.0.zip", "@latest", "@v/main.info"} {
		g.refuse("/go/example.com/a/"+path, http.StatusBadGateway, "does not answer as one does")
	}
}
