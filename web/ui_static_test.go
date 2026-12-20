package web

import (
	"bufio"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/fstest"
	"time"
)

func TestPreferredEncoding(t *testing.T) {
	both := []string{"br", "gzip"}
	for _, tc := range []struct {
		name    string
		header  string
		offered []string
		want    string
	}{
		{"no header means no coding", "", both, ""},
		{"plain HTTP browser", "gzip, deflate", both, "gzip"},
		{"HTTPS browser", "gzip, deflate, br, zstd", both, "br"},
		{"brotli refused", "br;q=0, gzip", both, "gzip"},
		{"client ranks gzip first", "gzip;q=1.0, br;q=0.5", both, "gzip"},
		{"equal weights go to the better coding", "gzip;q=0.8, br;q=0.8", both, "br"},
		{"wildcard", "*", both, "br"},
		{"wildcard refused", "*;q=0", both, ""},
		{"wildcard covers what is not named", "br;q=0, *;q=0.5", both, "gzip"},
		{"identity only", "identity", both, ""},
		{"case and spacing", " GZIP ; Q=0.9 ", both, "gzip"},
		{"legacy alias", "x-gzip", both, "gzip"},
		{"unreadable weight is a no", "gzip;q=lots", both, ""},
		{"weight out of range is a no", "gzip;q=7", both, ""},
		{"only what the build wrote", "br", []string{"gzip"}, ""},
		{"nothing on offer", "gzip, br", nil, ""},
	} {
		if got := preferredEncoding(tc.header, tc.offered); got != tc.want {
			t.Errorf("%s: preferredEncoding(%q, %v) = %q, want %q", tc.name, tc.header, tc.offered, got, tc.want)
		}
	}
}

// builtTree is a front-end build in miniature: an entry page, a hashed
// script with both compressed siblings, a file from a build that wrote none,
// and a font that must never be answered with a content coding.
func builtTree() *staticFiles {
	return newStaticFiles(fstest.MapFS{
		"index.html":            {Data: []byte("<!doctype html><title>pogo</title>")},
		"index.html.br":         {Data: []byte("BR:index")},
		"index.html.gz":         {Data: []byte("GZ:index")},
		"assets/app-1a2b.js":    {Data: []byte("export const answer = 42; // the plain file")},
		"assets/app-1a2b.js.br": {Data: []byte("BR:app")},
		"assets/app-1a2b.js.gz": {Data: []byte("GZ:app")},
		"assets/old-9z.js":      {Data: []byte("export {};")},
		"assets/f-77.woff2":     {Data: []byte("wOF2 font bytes")},
		"assets/f-77.woff2.br":  {Data: []byte("BR:font")},
		"assets/data-5.txt":     {Data: []byte("plain text")},
		"assets/data-5.txt.gz":  {Data: []byte("GZ:text")},
	})
}

func serveStatic(u *staticFiles, method, name string, headers map[string]string) *http.Response {
	req := httptest.NewRequest(method, "/"+name, nil)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	u.serve(rec, req, name)
	return rec.Result()
}

func bodyOf(t *testing.T, res *http.Response) string {
	t.Helper()
	b, err := io.ReadAll(res.Body)
	res.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestStaticFilesAnswerWithThePrecompressedSibling(t *testing.T) {
	u := builtTree()
	for _, tc := range []struct {
		name, file, accept             string
		wantCoding, wantBody, wantType string
	}{
		{"brotli when offered", "assets/app-1a2b.js", "gzip, deflate, br", "br", "BR:app", "text/javascript; charset=utf-8"},
		{"gzip for a plain-HTTP browser", "assets/app-1a2b.js", "gzip, deflate", "gzip", "GZ:app", "text/javascript; charset=utf-8"},
		{"the file itself when nothing is accepted", "assets/app-1a2b.js", "", "", "export const answer = 42; // the plain file", "text/javascript; charset=utf-8"},
		{"the entry page too", "index.html", "br", "br", "BR:index", "text/html; charset=utf-8"},
		// The platform's MIME table may not know .txt; a compressed body must
		// not be left to content sniffing.
		{"a type the handler declares itself", "assets/data-5.txt", "gzip", "gzip", "GZ:text", "text/plain; charset=utf-8"},
	} {
		res := serveStatic(u, http.MethodGet, tc.file, map[string]string{"Accept-Encoding": tc.accept})
		body := bodyOf(t, res)
		if res.StatusCode != http.StatusOK {
			t.Errorf("%s: status %d", tc.name, res.StatusCode)
		}
		if got := res.Header.Get("Content-Encoding"); got != tc.wantCoding {
			t.Errorf("%s: Content-Encoding %q, want %q", tc.name, got, tc.wantCoding)
		}
		if body != tc.wantBody {
			t.Errorf("%s: body %q, want %q", tc.name, body, tc.wantBody)
		}
		if got := res.Header.Get("Content-Type"); got != tc.wantType {
			t.Errorf("%s: Content-Type %q, want %q", tc.name, got, tc.wantType)
		}
		if got := res.ContentLength; got != int64(len(tc.wantBody)) {
			t.Errorf("%s: Content-Length %d, want %d", tc.name, got, len(tc.wantBody))
		}
		// Compressed or not, a cache must know the answer depended on the header.
		if got := res.Header.Get("Vary"); got != "Accept-Encoding" {
			t.Errorf("%s: Vary %q, want Accept-Encoding", tc.name, got)
		}
	}
}

func TestStaticFilesWithoutSiblingsGoOutAsTheyAre(t *testing.T) {
	u := builtTree()
	res := serveStatic(u, http.MethodGet, "assets/old-9z.js", map[string]string{"Accept-Encoding": "gzip, br"})
	if body := bodyOf(t, res); body != "export {};" || res.Header.Get("Content-Encoding") != "" {
		t.Errorf("no siblings: body %q, Content-Encoding %q", body, res.Header.Get("Content-Encoding"))
	}
	if got := res.Header.Get("Vary"); got != "" {
		t.Errorf("no siblings: Vary %q, want none — the answer does not depend on the header", got)
	}

	// A font is already compressed. Whatever a build leaves next to it, the
	// handler only compresses the types it lists.
	res = serveStatic(u, http.MethodGet, "assets/f-77.woff2", map[string]string{"Accept-Encoding": "br"})
	if body := bodyOf(t, res); body != "wOF2 font bytes" || res.Header.Get("Content-Encoding") != "" {
		t.Errorf("font: body %q, Content-Encoding %q", body, res.Header.Get("Content-Encoding"))
	}
}

func TestStaticFilesCacheHeaders(t *testing.T) {
	u := builtTree()
	asset := serveStatic(u, http.MethodGet, "assets/app-1a2b.js", nil)
	asset.Body.Close()
	if got := asset.Header.Get("Cache-Control"); got != "public, max-age=31536000, immutable" {
		t.Errorf("hashed asset: Cache-Control %q", got)
	}
	page := serveStatic(u, http.MethodGet, "index.html", nil)
	page.Body.Close()
	if got := page.Header.Get("Cache-Control"); got != "no-cache" {
		t.Errorf("index.html: Cache-Control %q, want no-cache", got)
	}
	if page.Header.Get("Last-Modified") != "" {
		t.Errorf("index.html: Last-Modified %q — embedded files have no meaningful time", page.Header.Get("Last-Modified"))
	}
}

func TestStaticFilesRevalidateByETag(t *testing.T) {
	u := builtTree()
	tagOf := func(accept string) string {
		res := serveStatic(u, http.MethodGet, "index.html", map[string]string{"Accept-Encoding": accept})
		res.Body.Close()
		tag := res.Header.Get("ETag")
		if len(tag) < 4 || tag[0] != '"' || tag[len(tag)-1] != '"' {
			t.Fatalf("Accept-Encoding %q: ETag %q is not a strong validator", accept, tag)
		}
		return tag
	}
	plain, br, gz := tagOf(""), tagOf("br"), tagOf("gzip")
	// Different bytes on the wire must not share a strong validator.
	if plain == br || plain == gz || br == gz {
		t.Fatalf("ETags must differ per coding: plain %s, br %s, gzip %s", plain, br, gz)
	}
	if again := tagOf("br"); again != br {
		t.Errorf("ETag changed between two requests for the same bytes: %s then %s", br, again)
	}

	// "no-cache" makes the browser ask every time; the ETag makes the answer cheap.
	res := serveStatic(u, http.MethodGet, "index.html", map[string]string{"Accept-Encoding": "br", "If-None-Match": br})
	if body := bodyOf(t, res); res.StatusCode != http.StatusNotModified || body != "" {
		t.Errorf("matching ETag: status %d, body %q; want 304 and no body", res.StatusCode, body)
	}
	// The copy the browser holds is the gzip one; it now asks for brotli.
	res = serveStatic(u, http.MethodGet, "index.html", map[string]string{"Accept-Encoding": "br", "If-None-Match": gz})
	if body := bodyOf(t, res); res.StatusCode != http.StatusOK || body != "BR:index" {
		t.Errorf("another coding's ETag: status %d, body %q; want 200 and the brotli body", res.StatusCode, body)
	}
}

func TestStaticFilesRangeAndHead(t *testing.T) {
	u := builtTree()
	// A range is counted in bytes of the file the client knows about.
	res := serveStatic(u, http.MethodGet, "assets/app-1a2b.js", map[string]string{"Accept-Encoding": "br, gzip", "Range": "bytes=0-5"})
	if body := bodyOf(t, res); res.StatusCode != http.StatusPartialContent || body != "export" || res.Header.Get("Content-Encoding") != "" {
		t.Errorf("range: status %d, body %q, Content-Encoding %q; want 206, %q and none", res.StatusCode, body, res.Header.Get("Content-Encoding"), "export")
	}

	res = serveStatic(u, http.MethodHead, "assets/app-1a2b.js", map[string]string{"Accept-Encoding": "br"})
	if body := bodyOf(t, res); body != "" || res.Header.Get("Content-Encoding") != "br" || res.Header.Get("Content-Length") != "6" {
		t.Errorf("HEAD: body %q, Content-Encoding %q, Content-Length %q", body, res.Header.Get("Content-Encoding"), res.Header.Get("Content-Length"))
	}
}

// The embedded build, through the whole handler chain. The committed dist may
// be the placeholder, in which case there is no page to check.
func TestUIPageIsRevalidatedNotRefetched(t *testing.T) {
	h := newHarness(t, scriptedTurns(textTurn("hi")))
	if embeddedUI() == nil {
		t.Skip("front end not built into this binary; nothing to serve")
	}
	page := h.get("/manage")
	page.Body.Close()
	if page.StatusCode != http.StatusOK {
		t.Fatalf("GET /manage: %d", page.StatusCode)
	}
	if got := page.Header.Get("Cache-Control"); got != "no-cache" {
		t.Errorf("app shell: Cache-Control %q, want no-cache", got)
	}
	tag := page.Header.Get("ETag")
	if tag == "" {
		t.Fatal("app shell: no ETag")
	}
	req, _ := http.NewRequest(http.MethodGet, h.srv.URL+"/", nil)
	req.Header.Set("If-None-Match", tag)
	res, err := h.srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	// "/" and "/manage" are the same shell, so the validator carries over.
	if res.StatusCode != http.StatusNotModified {
		t.Errorf("conditional GET /: %d, want 304", res.StatusCode)
	}
	// A hashed name that is not in the build is a 404, never the shell.
	missing := h.get("/assets/gone-00000000.js")
	missing.Body.Close()
	if missing.StatusCode != http.StatusNotFound {
		t.Errorf("missing asset: %d, want 404", missing.StatusCode)
	}
}

// Compression is a property of the static files alone. The API and the event
// stream must reach the client as the handlers wrote them: no content coding,
// and — for the stream — each event as soon as it is written. A compressing
// layer in front of everything would hold the first event in its buffer, and
// this test would time out waiting for it.
func TestAPIAndEventStreamAreNeverCompressed(t *testing.T) {
	h := newHarness(t, scriptedTurns(textTurn("hi")))
	sid := h.createSession()

	get := func(path string) *http.Response {
		t.Helper()
		req, err := http.NewRequest(http.MethodGet, h.srv.URL+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+h.token)
		// Set by hand: the transport then leaves the response exactly as sent.
		req.Header.Set("Accept-Encoding", "gzip, deflate, br")
		res, err := h.srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return res
	}

	list := get("/api/sessions")
	listBody := bodyOf(t, list)
	if list.StatusCode != http.StatusOK || list.Header.Get("Content-Encoding") != "" {
		t.Errorf("GET /api/sessions: status %d, Content-Encoding %q; want 200 and none", list.StatusCode, list.Header.Get("Content-Encoding"))
	}
	if len(listBody) == 0 || listBody[0] != '{' && listBody[0] != '[' {
		t.Errorf("GET /api/sessions: body is not plain JSON: %.40q", listBody)
	}

	stream := get("/api/sessions/" + sid + "/stream")
	t.Cleanup(func() { stream.Body.Close() })
	if stream.StatusCode != http.StatusOK {
		t.Fatalf("stream: %d", stream.StatusCode)
	}
	if got := stream.Header.Get("Content-Encoding"); got != "" {
		t.Errorf("stream: Content-Encoding %q, want none", got)
	}
	if got := stream.Header.Get("Content-Type"); got != "text/event-stream" {
		t.Errorf("stream: Content-Type %q", got)
	}
	first := make(chan Event, 1)
	go func() {
		r := bufio.NewReader(stream.Body)
		for {
			e, ok, err := readFrame(r)
			if err != nil {
				return
			}
			if ok {
				first <- e
				return
			}
		}
	}()
	select {
	case e := <-first:
		if e.Type != EvSnapshot {
			t.Errorf("first frame is %s, want the snapshot", e.Type)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the first event did not arrive while the stream was still open: something buffers it")
	}
}
