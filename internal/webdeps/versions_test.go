package webdeps

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	api "github.com/yosukeno/pogo/webdeps"
)

// keepEntry puts something into the proxy's cache as an import would.
func (g *rig) keepEntry(key, content string, base bool) entry {
	g.t.Helper()
	p, err := g.p.cache.create()
	if err != nil {
		g.t.Fatal(err)
	}
	defer p.drop()
	if _, err := io.WriteString(p, content); err != nil {
		g.t.Fatal(err)
	}
	e, err := g.p.cache.keep(p, entry{Key: key, Fixed: true, Fetched: g.clock.now(), Base: base})
	if err != nil {
		g.t.Fatal(err)
	}
	return e
}

func (g *rig) versionsOf(target api.Target, queries ...api.PackageQuery) []api.PackageVersions {
	g.t.Helper()
	var v api.Versions
	if err := g.call(http.MethodPost, "/v1/versions", api.VersionsRequest{Packages: queries, Target: target}, &v); err != nil {
		g.t.Fatalf("versions: %+v", err)
	}
	if len(v.Packages) != len(queries) {
		g.t.Fatalf("%d answers to %d queries", len(v.Packages), len(queries))
	}
	return v.Packages
}

// listed is versions as one line: "2.0 1.0(base) 0.9(elsewhere)".
func listed(p api.PackageVersions) string {
	var out []string
	for _, v := range p.Versions {
		text := v.Version
		if v.Base {
			text += "(base)"
		}
		if v.Elsewhere {
			text += "(elsewhere)"
		}
		out = append(out, text)
	}
	if p.More > 0 {
		out = append(out, fmt.Sprintf("+%d", p.More))
	}
	return strings.Join(out, " ")
}

func byName(kind api.Kind, name string) api.PackageQuery {
	return api.PackageQuery{Kind: kind, Name: name}
}
func byPath(kind api.Kind, path string) api.PackageQuery {
	return api.PackageQuery{Kind: kind, Path: path}
}

func TestVersionsOfMaven(t *testing.T) {
	g := newRig(t)
	for _, version := range []string{"1.0", "1.2", "1.10", "2.0-M1"} {
		base := version == "1.2"
		g.keepEntry("maven/org/foo/bar/"+version+"/bar-"+version+".pom", "pom "+version, base)
		g.keepEntry("maven/org/foo/bar/"+version+"/bar-"+version+".jar", "jar "+version, base)
	}
	g.keepEntry("maven/org/foo/bar/1.5/bar-1.5.pom", "pom 1.5", false) // no jar: a build would miss it
	g.keepEntry("maven/org/foo/bar/1.6/bar-1.6.jar", "jar 1.6", false) // no pom
	g.keepEntry("maven/org/foo/bar/1.0/bar-1.0-sources.jar", "sources", false)
	g.keepEntry("maven/org/foo/bar/3.0-SNAPSHOT/bar-3.0-20260101.120000-1.pom", "snapshot", false)
	g.keepEntry("maven/org/foo/bar/3.0-SNAPSHOT/bar-3.0-20260101.120000-1.jar", "snapshot", false)
	g.keepEntry("maven/org/foo/bar-extra/9.0/bar-extra-9.0.pom", "another artifact", false)
	g.keepEntry("maven/org/foo/bar-extra/9.0/bar-extra-9.0.jar", "another artifact", false)
	// A parent has no jar in any version.
	g.keepEntry("maven/org/foo/parent/3/parent-3.pom", "parent 3", true)
	g.keepEntry("maven/org/foo/parent/4/parent-4.pom", "parent 4", false)
	// Whose content has gone is not there.
	gone := g.keepEntry("maven/org/foo/bar/1.1/bar-1.1.pom", "pom 1.1", false)
	g.keepEntry("maven/org/foo/bar/1.1/bar-1.1.jar", "jar 1.1", false)
	if err := os.Remove(g.p.cache.blobPath(gone.Digest)); err != nil {
		t.Fatal(err)
	}

	got := g.versionsOf(api.Target{},
		byName(api.Maven, "org.foo:bar"),
		byPath(api.Maven, "/maven/org/foo/bar/9.9/bar-9.9.pom"),
		byPath(api.Maven, "/maven/org/foo/bar/9.9/bar-9.9.jar.sha1"),
		byPath(api.Maven, "/maven/org/foo/bar/maven-metadata.xml"),
		byName(api.Maven, "org.foo:parent"),
		byPath(api.Maven, "/maven/org/foo/parent/5/parent-5.pom"),
		byName(api.Maven, "org.foo:nothing"),
	)
	const bar = "1.10 1.2(base) 1.0 2.0-M1"
	for i, want := range []struct{ name, version, versions string }{
		{"org.foo:bar", "", bar},
		{"org.foo:bar", "9.9", bar},
		{"org.foo:bar", "9.9", bar},
		{"org.foo:bar", "", bar},
		{"org.foo:parent", "", "4 3(base)"},
		{"org.foo:parent", "5", "4 3(base)"},
		{"org.foo:nothing", "", ""},
	} {
		if p := got[i]; p.Kind != api.Maven || p.Name != want.name || p.Version != want.version || listed(p) != want.versions {
			t.Errorf("%d: %+v, versions %q; want %+v", i, p, listed(p), want)
		}
	}
}

func TestVersionsOfGo(t *testing.T) {
	g := newRig(t)
	module := "go/github.com/!burnt!sushi/toml/@v/"
	for _, version := range []string{"v1.2.0", "v1.10.0", "v2.0.0-rc.1"} {
		for _, file := range []string{".info", ".mod", ".zip"} {
			g.keepEntry(module+version+file, version+file, version == "v1.10.0")
		}
	}
	g.keepEntry(module+"v1.3.0.mod", "only the mod", false) // what is needed for the graph, not for a build
	g.keepEntry(module+"v1.4.0.zip", "only the zip", false)
	g.keepEntry(module+"list", "v1.2.0\nv1.3.0\nv9.0.0\n", false)
	g.keepEntry("go/github.com/!burnt!sushi/toml/v2/@v/v2.1.0.mod", "another module", false)
	g.keepEntry("go/github.com/!burnt!sushi/toml/v2/@v/v2.1.0.zip", "another module", false)

	got := g.versionsOf(api.Target{},
		byName(api.Go, "github.com/BurntSushi/toml"),
		byPath(api.Go, "/go/github.com/!burnt!sushi/toml/@v/v9.0.0.zip"),
		byPath(api.Go, "/go/github.com/!burnt!sushi/toml/@v/v9.0.0-!r!c1.info"),
		byPath(api.Go, "/go/github.com/!burnt!sushi/toml/@v/list"),
		byPath(api.Go, "/go/github.com/!burnt!sushi/toml/v2/@latest"),
		byPath(api.Go, "/go/sumdb/sum.golang.org/lookup/github.com/!burnt!sushi/toml@v1.2.0"),
		byName(api.Go, "github.com/Burnt!Sushi/toml"),
	)
	const toml = "v1.10.0(base) v1.2.0 v2.0.0-rc.1"
	for i, want := range []struct{ name, version, versions string }{
		{"github.com/BurntSushi/toml", "", toml},
		{"github.com/BurntSushi/toml", "v9.0.0", toml},
		{"github.com/BurntSushi/toml", "v9.0.0-RC1", toml},
		{"github.com/BurntSushi/toml", "", toml},
		{"github.com/BurntSushi/toml/v2", "", "v2.1.0"},
		{"", "", ""},
		{"", "", ""},
	} {
		if p := got[i]; p.Name != want.name || p.Version != want.version || listed(p) != want.versions {
			t.Errorf("%d: %+v, versions %q; want %+v", i, p, listed(p), want)
		}
	}
}

func TestVersionsOfNPM(t *testing.T) {
	g := newRig(t)
	archives := map[string]string{"1.0.0": "one", "2.0.0": "two", "3.0.0-rc.1": "three", "1.10.0": "ten"}
	doc := npmDoc("@s/a", archives, func(version string) string { return "https://registry.test/@s/a/-/a-" + version + ".tgz" })
	g.keepEntry("npm/short/@s/a", doc, true)
	for _, version := range []string{"1.0.0", "3.0.0-rc.1", "1.10.0"} {
		g.keepEntry("npm/file/@s/a/a-"+version+".tgz", archives[version], version == "1.0.0")
	}
	// A file without a document that names it is no use to npm.
	g.keepEntry("npm/file/lonely/lonely-1.0.0.tgz", "lonely", false)

	got := g.versionsOf(api.Target{},
		byName(api.NPM, "@s/a"),
		byPath(api.NPM, "/npm/@s/a/-/a-9.0.0.tgz"),
		byPath(api.NPM, "/npm/@s%2fa"),
		byPath(api.NPM, "/npm/@s/a/9.0.0"),
		byName(api.NPM, "lonely"),
		byName(api.NPM, "@s%2fa"),
	)
	const a = "1.10.0 1.0.0(base) 3.0.0-rc.1"
	for i, want := range []struct{ name, version, versions string }{
		{"@s/a", "", a},
		{"@s/a", "9.0.0", a},
		{"@s/a", "", a},
		{"@s/a", "9.0.0", a},
		{"lonely", "", ""},
		{"", "", ""},
	} {
		if p := got[i]; p.Name != want.name || p.Version != want.version || listed(p) != want.versions {
			t.Errorf("%d: %+v, versions %q; want %+v", i, p, listed(p), want)
		}
	}
}

func TestVersionsOfPyPI(t *testing.T) {
	g := newRig(t)
	files := []string{
		"flask-3.1.0-py3-none-any.whl", "flask-3.1.0.tar.gz",
		"flask-2.0.0-cp39-cp39-manylinux_2_17_x86_64.whl",
		"Flask-1.0.0.post1-py2.py3-none-any.whl",
		"flask-3.2.0rc1-py3-none-any.whl",
		"flask-4.0.0-py3-none-any.whl", // named by the page, not there
	}
	var page simplePage
	for _, name := range files {
		page.Files = append(page.Files, simpleFile{Name: name, URL: "https://pypi.test/files/" + name})
	}
	raw, _ := json.Marshal(page)
	g.keepEntry("pypi/page/flask", string(raw), false)
	for _, name := range files[:5] {
		g.keepEntry("pypi/file/flask/"+name, name, false)
	}

	got := g.versionsOf(api.Target{Arch: "arm64", Python: "3.11"},
		byName(api.PyPI, "Flask"),
		byPath(api.PyPI, "/pypi/simple/flask/"),
		byPath(api.PyPI, "/pypi/files/flask/flask-9.9.9.tar.gz"),
		byPath(api.PyPI, "/pypi/files/flask/flask-9.9.9-py3-none-any.whl.metadata"),
		byName(api.PyPI, "django"),
	)
	const flask = "3.1.0 2.0.0(elsewhere) 1.0.0.post1 3.2.0rc1"
	for i, want := range []struct{ name, version, versions string }{
		{"flask", "", flask},
		{"flask", "", flask},
		{"flask", "9.9.9", flask},
		{"flask", "9.9.9", flask},
		{"django", "", ""},
	} {
		if p := got[i]; p.Name != want.name || p.Version != want.version || listed(p) != want.versions {
			t.Errorf("%d: %+v, versions %q; want %+v", i, p, listed(p), want)
		}
	}
	// On the proxy's own machine by default: x86-64 or not, the wheel for it fits.
	if amd := g.versionsOf(api.Target{Arch: "amd64"}, byName(api.PyPI, "flask")); listed(amd[0]) != "3.1.0 2.0.0 1.0.0.post1 3.2.0rc1" {
		t.Errorf("for x86-64: %q", listed(amd[0]))
	}
}

// Only the versions that are asked about are told, and asking changes nothing:
// not what was last used, not the problems of builds.
func TestVersionsAreReadOnly(t *testing.T) {
	g := newRig(t)
	g.keepEntry("maven/org/foo/bar/1.0/bar-1.0.pom", "pom", false)
	g.keepEntry("maven/org/foo/bar/1.0/bar-1.0.jar", "jar", false)
	g.keepEntry("maven/org/secret/thing/1.0/thing-1.0.pom", "pom", false)
	g.keepEntry("maven/org/secret/thing/1.0/thing-1.0.jar", "jar", false)
	g.keepEntry("npm/short/x", npmDoc("x", map[string]string{"1.0.0": "x"}, func(v string) string { return "https://registry.test/x/-/x-" + v + ".tgz" }), false)
	g.keepEntry("npm/file/x/x-1.0.0.tgz", "x", false)
	times := map[string]time.Time{}
	for _, name := range filesUnder(t, filepath.Join(g.opts.StateDir, "cache", "entries")) {
		info, err := os.Stat(filepath.Join(g.opts.StateDir, "cache", "entries", name))
		if err != nil {
			t.Fatal(err)
		}
		times[name] = info.ModTime()
	}
	g.clock.advance(time.Hour)
	before := g.state().Cache
	got := g.versionsOf(api.Target{}, byName(api.Maven, "org.foo:bar"), byName(api.NPM, "x"))
	body, _ := json.Marshal(got)
	if strings.Contains(string(body), "secret") || strings.Contains(string(body), "registry.test") || listed(got[0]) != "1.0" || listed(got[1]) != "1.0.0" {
		t.Errorf("%s", body)
	}
	for name, at := range times {
		info, err := os.Stat(filepath.Join(g.opts.StateDir, "cache", "entries", name))
		if err != nil || !info.ModTime().Equal(at) {
			t.Errorf("%s: %v %v, was %v", name, err, info.ModTime(), at)
		}
	}
	if after := g.state().Cache; after.Entries != before.Entries || after.Bytes != before.Bytes {
		t.Errorf("%+v, was %+v", after, before)
	}
	if problems := g.problemList(); len(problems) != 0 {
		t.Errorf("%+v", problems)
	}
	if !slices.Contains(g.state().Features, api.FeatureVersions) {
		t.Errorf("%v", g.state().Features)
	}
}

func TestVersionsRequests(t *testing.T) {
	g := newRig(t)
	many := make([]api.PackageQuery, api.MaxVersionQueries+1)
	for i := range many {
		many[i] = byName(api.NPM, fmt.Sprintf("p%d", i))
	}
	for _, request := range []any{
		api.VersionsRequest{},
		api.VersionsRequest{Packages: many},
		api.VersionsRequest{Packages: []api.PackageQuery{{Kind: api.NPM}}},
		api.VersionsRequest{Packages: []api.PackageQuery{{Kind: api.NPM, Name: "a", Path: "/npm/a"}}},
		api.VersionsRequest{Packages: []api.PackageQuery{{Kind: "cargo", Name: "a"}}},
		api.VersionsRequest{Packages: []api.PackageQuery{{Kind: api.NPM, Name: strings.Repeat("a", maxPath+1)}}},
		map[string]any{"packages": []any{map[string]any{"kind": "npm", "name": "a", "registry": "https://elsewhere.test"}}},
	} {
		if err := g.call(http.MethodPost, "/v1/versions", request, nil); err == nil || err.Code != api.CodeInvalidRequest {
			t.Errorf("%+v: %+v", request, err)
		}
	}
	// What names nothing of the kind is answered with nothing.
	got := g.versionsOf(api.Target{}, byPath(api.NPM, "/maven/org/foo/bar/1.0/bar-1.0.pom"), byPath(api.Maven, "/maven/org/foo/1.0/bar.pom"), byPath(api.PyPI, "/pypi/simple/../x/"), byPath(api.NPM, "/npm/a/b/c/d"), byPath(api.Maven, "/maven/org/foo/bar/1.0/bar-1.0.jar..."))
	for i, p := range got {
		if p.Name != "" || p.Version != "" || len(p.Versions) != 0 {
			t.Errorf("%d: %+v", i, p)
		}
	}
	// More than are listed.
	for i := range api.MaxVersionsListed + 3 {
		version := fmt.Sprintf("1.%d", i)
		g.keepEntry("maven/org/many/m/"+version+"/m-"+version+".pom", version, false)
	}
	if p := g.versionsOf(api.Target{}, byName(api.Maven, "org.many:m"))[0]; len(p.Versions) != api.MaxVersionsListed || p.More != 3 || p.Versions[0].Version != fmt.Sprintf("1.%d", api.MaxVersionsListed+2) {
		t.Errorf("%d listed, %d more, the first %+v", len(p.Versions), p.More, p.Versions[0])
	}
}

func TestVersionCompare(t *testing.T) {
	for _, c := range []struct {
		kind  api.Kind
		older string
		newer string
	}{
		{api.Maven, "1.0", "1.0.1"},
		{api.Maven, "1.0-alpha", "1.0"},
		{api.Maven, "1.0-beta2", "1.0-rc1"},
		{api.Maven, "2.0.0-M1", "2.0.0"},
		{api.Maven, "1.9", "1.10"},
		{api.Maven, "6.6.53.Final", "6.6.54.Final"},
		{api.Maven, "1.0", "1.0-sp1"},
		{api.Maven, "4.0.0-RC1", "3.5.16"}, // a release is listed before what comes before one
		{api.PyPI, "3.2.0rc1", "3.1.0"},
		{api.PyPI, "1.2.3rc1", "1.2.3"},
		{api.PyPI, "1.2.3", "1.2.3.post1"},
		{api.PyPI, "1.2.3.dev0", "1.2.3a1"},
		{api.PyPI, "2.9", "2.10"},
		{api.Go, "v1.2.0", "v1.10.0"},
		{api.Go, "v0.0.0-20230101000000-abcdef", "v0.1.0"},
		{api.Go, "v2.0.0-rc.1", "v2.0.0"},
		{api.NPM, "1.0.0-beta.2", "1.0.0"},
	} {
		if versionCompare(c.kind, c.older, c.newer) >= 0 || versionCompare(c.kind, c.newer, c.older) <= 0 {
			t.Errorf("%s: %s is to be older than %s", c.kind, c.older, c.newer)
		}
	}
	for _, same := range [][2]string{{"1.0", "1.0.0"}, {"6.6.53", "6.6.53.Final"}} {
		if qualifiedCompare(same[0], same[1]) != 0 {
			t.Errorf("%s and %s are the same", same[0], same[1])
		}
	}
}
