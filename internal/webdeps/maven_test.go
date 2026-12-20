package webdeps

import (
	"crypto/md5"
	"crypto/sha1"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	api "github.com/yosukeno/pogo/webdeps"
)

const metadataXML = `<?xml version="1.0" encoding="UTF-8"?><metadata><groupId>g</groupId><artifactId>a</artifactId></metadata>`

func TestMavenGivesOutWhatTheRepositoryHas(t *testing.T) {
	g := newRig(t)
	r := newRepo(t, map[string]any{
		"/maven2/org/x/a/1.0/a-1.0.jar":                 "jar",
		"/maven2/org/x/a/1.0/a-1.0.pom":                 "<project/>",
		"/maven2/org/x/a/1.0/a-1.0.jar.sha1":            "a7a8",
		"/maven2/org/x/a/1.0/a-1.0.jar.asc":             "signed",
		"/maven2/org/x/a/1.0+b~2/a-1.0+b~2-tests_1.jar": "other",
	})
	g.set(api.Maven, r.inside("/maven2/"))
	a := g.want("/maven/org/x/a/1.0/a-1.0.jar", "jar")
	if a.header.Get("Content-Length") != "3" || a.header.Get("Cache-Control") != "public, max-age=31536000, immutable" {
		t.Errorf("headers: %v", a.header)
	}
	g.want("/maven/org/x/a/1.0/a-1.0.pom", "<project/>")
	g.want("/maven/org/x/a/1.0/a-1.0.jar.sha1", "a7a8")
	g.want("/maven/org/x/a/1.0/a-1.0.jar.asc", "signed")
	g.want("/maven/org/x/a/1.0+b~2/a-1.0+b~2-tests_1.jar", "other")
	g.want("/maven/org/x/a/1.0%2Bb%7E2/a-1.0%2bb~2-tests_1.jar", "other")
	if asked := r.asked(); len(asked) != 5 {
		t.Errorf("asked %v", asked)
	}
	// Again, and after the repository has gone.
	g.want("/maven/org/x/a/1.0/a-1.0.jar", "jar")
	r.Close()
	g.reopen()
	a = g.want("/maven/org/x/a/1.0/a-1.0.jar", "jar")
	if a.header.Get("ETag") == "" || a.header.Get("Last-Modified") != "" {
		t.Errorf("headers: %v", a.header)
	}
	if b := g.get("/maven/org/x/a/1.0/a-1.0.jar", "If-None-Match", a.header.Get("ETag")); b.status != http.StatusNotModified {
		t.Errorf("asked again with its tag: %d", b.status)
	}
	if b := g.get("/maven/org/x/a/1.0/a-1.0.jar", "Range", "bytes=1-"); b.status != http.StatusPartialContent || b.body != "ar" {
		t.Errorf("a part: %d %q", b.status, b.body)
	}
}

func TestMavenSaysWhatThereIsNot(t *testing.T) {
	g := newRig(t)
	a := g.refuse("/maven/org/x/a/1.0/a-1.0.jar", http.StatusFailedDependency, "no Maven repository is configured, and this is not in the cache")
	if a.reason != "no Maven repository is configured, and this is not in the cache" || a.header.Get("Cache-Control") != "no-store" {
		t.Errorf("the reason is not what Maven shows: %q %v", a.reason, a.header)
	}
	g.lastProblem(api.ProblemNotConfigured)
	r := newRepo(t, map[string]any{})
	g.set(api.Maven, r.inside(""))
	g.refuse("/maven/org/x/a/1.0/a-1.0.jar", http.StatusNotFound, "has no such thing")
	if n := len(g.problemList()); n != 1 {
		t.Errorf("what does not exist is no problem: %+v", g.problemList())
	}
	// It is asked for each time: it may have been released.
	r.put("/org/x/a/1.0/a-1.0.jar", "jar")
	g.want("/maven/org/x/a/1.0/a-1.0.jar", "jar")
}

func TestMavenKnowsWhatChanges(t *testing.T) {
	for path, fixed := range map[string]bool{
		"org/x/a/1.0/a-1.0.jar":                                  true,
		"org/x/a/1.0/a-1.0-sources.jar.sha512":                   true,
		"a/a/1/a-1.pom":                                          true,
		"org/x/a-b/1.0-rc.1/a-b-1.0-rc.1.jar":                    true,
		"org/x/a/1.0-SNAPSHOT/a-1.0-20240101.120000-3.jar":       true,
		"org/x/a/1.0-SNAPSHOT/a-1.0-20240101.120000-3-tests.jar": true,
		"org/x/a/1.0-SNAPSHOT/a-1.0-SNAPSHOT.jar":                false,
		"org/x/a/1.0-SNAPSHOT/a-1.0-SNAPSHOT.jar.sha1":           false,
		"org/x/a/1.0-SNAPSHOT/maven-metadata.xml":                false,
		"org/x/a/maven-metadata.xml":                             false,
		"org/x/a/maven-metadata.xml.sha1":                        false,
		"org/x/a/1.0/a-1.00.jar":                                 false, // not of this version
		"org/x/a/1.0/b-1.0.jar":                                  false,
		"org/x/a/1.0/a-1.0":                                      false,
		"archetype-catalog.xml":                                  false,
		"org/x/a/SNAPSHOT/a-SNAPSHOT.jar":                        true,  // is no snapshot
		"org/x/a/1.0-SNAPSHOT/a-1.0-20240101.120000.jar":         false, // has no number
		"org/x/maven-metadata/1/maven-metadata-1.jar":            true,
	} {
		if got := mavenFixed(strings.Split(path, "/")); got != fixed {
			t.Errorf("%s: %v", path, got)
		}
	}
}

func TestMavenMetadataIsAskedForAgainAfterAWhile(t *testing.T) {
	g := newRig(t)
	r := newRepo(t, map[string]any{})
	version := func(n int) string { return fmt.Sprintf("<metadata><v>%d</v></metadata>", n) }
	etag, modified := `"one"`, "Wed, 25 Nov 2026 10:00:00 GMT"
	r.put("/org/x/a/maven-metadata.xml", func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("ETag", etag)
		w.Header().Set("Last-Modified", modified)
		w.Header().Set("Content-Type", "text/xml")
		if req.Header.Get("If-None-Match") == etag {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		fmt.Fprint(w, version(len(etag)-4))
	})
	g.set(api.Maven, r.inside(""))
	const path = "/maven/org/x/a/maven-metadata.xml"
	g.want(path, version(1))
	g.want(path, version(1))
	if asked := r.taken(); len(asked) != 1 || asked[0].Header.Get("If-None-Match") != "" {
		t.Fatalf("asked %d times", len(asked))
	}
	g.clock.advance(defaultFresh + time.Second)
	g.want(path, version(1))
	asked := r.taken()
	if len(asked) != 1 || asked[0].Header.Get("If-None-Match") != `"one"` || asked[0].Header.Get("If-Modified-Since") != modified {
		t.Fatalf("asked again: %d times, %v", len(asked), asked[0].Header)
	}
	// That nothing has changed counts from then.
	g.clock.advance(defaultFresh - time.Second)
	g.want(path, version(1))
	if asked := r.taken(); len(asked) != 0 {
		t.Fatalf("asked %d times", len(asked))
	}
	etag = `"two_"`
	g.clock.advance(2 * time.Second)
	g.want(path, version(2))
	// A restart remembers when it came, and not when it was looked at last.
	g.clock.advance(time.Second)
	g.reopen()
	r.taken()
	g.want(path, version(2))
	if asked := r.taken(); len(asked) != 0 {
		t.Fatalf("asked %d times after a restart", len(asked))
	}
	// One from a time that is still to come, after the clock was put right.
	g.clock.advance(-24 * time.Hour)
	g.want(path, version(2))
	if asked := r.taken(); len(asked) != 1 {
		t.Fatalf("asked %d times", len(asked))
	}
	g.clock.advance(24 * time.Hour)
	// When it cannot be asked, an old one is better than none.
	g.clock.advance(time.Hour)
	r.put("/org/x/a/maven-metadata.xml", func(w http.ResponseWriter, req *http.Request) { w.WriteHeader(http.StatusServiceUnavailable) })
	g.want(path, version(2))
	if p := g.lastProblem(api.ProblemStale); p.Status != http.StatusOK || !strings.Contains(p.Message, "it answered 503") {
		t.Errorf("problem: %+v", p)
	}
	// But when it says that there is none, there is none.
	r.remove("/org/x/a/maven-metadata.xml")
	g.refuse(path, http.StatusNotFound, "has no such thing")
	// Without a repository there is what there was.
	g.unset(api.Maven)
	g.want(path, version(2))
}

func TestAVersionThatIsVeryLongIsNotKept(t *testing.T) {
	g := newRig(t)
	long := `"` + strings.Repeat("x", 600) + `"`
	r := newRepo(t, map[string]any{"/org/x/a/maven-metadata.xml": func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("ETag", long)
		w.Header().Set("Last-Modified", long)
		fmt.Fprint(w, metadataXML)
	}})
	g.set(api.Maven, r.inside(""))
	for range 2 {
		g.want("/maven/org/x/a/maven-metadata.xml", metadataXML)
		g.clock.advance(defaultFresh + time.Second)
	}
	for _, req := range r.taken() {
		if req.Header.Get("If-None-Match") != "" || req.Header.Get("If-Modified-Since") != "" {
			t.Errorf("%v", req.Header)
		}
	}
}

func TestMavenChecksumsOfWhatChangesAreMadeHere(t *testing.T) {
	g := newRig(t)
	r := newRepo(t, map[string]any{
		"/org/x/a/maven-metadata.xml":      func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, metadataXML) },
		"/org/x/a/maven-metadata.xml.sha1": "of another one",
	})
	g.set(api.Maven, r.inside(""))
	g.want("/maven/org/x/a/maven-metadata.xml.sha1", fmt.Sprintf("%x", sha1.Sum([]byte(metadataXML))))
	g.want("/maven/org/x/a/maven-metadata.xml.md5", fmt.Sprintf("%x", md5.Sum([]byte(metadataXML))))
	g.refuse("/maven/org/x/b/maven-metadata.xml.sha256", http.StatusNotFound, "has no such thing")
	if asked := r.asked(); strings.Join(asked, " ") != "/org/x/a/maven-metadata.xml /org/x/b/maven-metadata.xml" {
		t.Errorf("asked %v", asked)
	}
}

// A place to sign in, or to pay, answers 200 to everything.
func TestMavenTakesNoWebPageForAFile(t *testing.T) {
	g := newRig(t)
	page := func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, "<html>sign in</html>")
	}
	r := newRepo(t, map[string]any{
		"/org/x/a/1.0/a-1.0.jar": page, "/org/x/a/maven-metadata.xml": page, "/archetype-catalog.xml": page,
		"/org/x/b/maven-metadata.xml": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/xml")
			fmt.Fprint(w, "<html>sign in</html>")
		},
		"/org/x/c/maven-metadata.xml": `<?xml version="1.0" encoding="GBK"?><metadata/>`,
	})
	g.set(api.Maven, r.inside(""))
	for _, path := range []string{"org/x/a/1.0/a-1.0.jar", "org/x/a/maven-metadata.xml", "archetype-catalog.xml", "org/x/b/maven-metadata.xml"} {
		g.refuse("/maven/"+path, http.StatusBadGateway, "does not answer as one does")
		g.lastProblem(api.ProblemBadAnswer)
	}
	g.want("/maven/org/x/c/maven-metadata.xml", `<?xml version="1.0" encoding="GBK"?><metadata/>`)
	if n := g.state().Cache.Entries; n != 1 {
		t.Errorf("%d entries in the cache", n)
	}
}

func TestMavenTakesOnlyPathsOfFiles(t *testing.T) {
	g := newRig(t)
	r := newRepo(t, map[string]any{})
	g.set(api.Maven, r.inside("/repository/public"))
	for _, path := range []string{
		"", "org/x/", "org//x", "../admin", "org/../../admin", "org/%2e%2e/%2e%2e/admin", "org/%2E%2e/x", "org/..%2f..%2fadmin", "org%2fx%2fa",
		"org/%252e%252e/x", "org/%252fx", "org/x%5c..%5cadmin", "org/x;y=1/a", "org/x/a%00b", "org/x/a%0ab", "org/x/a%20b", "org/.git/config", "./org", "org/./x",
		"org/x/$a", "org/x/a:b", "@x/a", "-x/a", "org/" + strings.Repeat("a", 300),
	} {
		a := g.get("/maven/" + path)
		if a.status != http.StatusNotFound || len(r.asked()) != 0 {
			t.Errorf("%q: %d", path, a.status)
		}
	}
	for _, path := range []string{"org/%zz", "org/x/a%", "org/x/a%2"} {
		if a := g.get("/maven/" + path); a.status != http.StatusBadRequest || len(r.asked()) != 0 {
			t.Errorf("%q: %d", path, a.status)
		}
	}
	if a := g.get("/maven/" + strings.Repeat("a/", 1200)); a.status != http.StatusRequestURITooLong {
		t.Errorf("a long path: %d", a.status)
	}
	// The query is not part of what is asked for.
	g.get("/maven/org/x/a/1.0/a-1.0.jar?x=1&y=%2e%2e")
	if taken := r.taken(); len(taken) != 1 || taken[0].URL.String() != "/repository/public/org/x/a/1.0/a-1.0.jar" {
		t.Errorf("asked for %v", taken)
	}
}
