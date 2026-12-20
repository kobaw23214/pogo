package web

import (
	"net/http"
	"strings"
	"testing"
)

// The app's pages are framed only by the app itself: another site cannot put
// a signed-in page under its own and steer clicks into it. These pages exist to
// be put inside other sites and stay that way: a published Agent's embed
// (chat or workflows, with ?embed=1) and the /embed/ mount.
func TestAppPagesAreFramedOnlyByTheApp(t *testing.T) {
	if embeddedUI() == nil {
		t.Skip("the UI build is not in this tree")
	}
	h := newHarness(t, idleRespond)
	headers := func(path string) http.Header {
		t.Helper()
		resp, err := http.Get(h.srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("%s: %d", path, resp.StatusCode)
		}
		return resp.Header
	}
	for _, path := range []string{"/", "/manage", "/manage/agents/ag_x/chat", "/a/ag_x", "/a/ag_x?embed=0",
		"/a/ag_x/workflows", "/a/ag_x/workflows/w1?embed=0", "/a/ag_x/workflows/w1/extra?embed=1",
		"/a/ag_x/workflows/w.1?embed=1", "/manage?embed=1", "/share/abc", "/somewhere/else"} {
		got := headers(path)
		if got.Get("X-Frame-Options") != "SAMEORIGIN" || !strings.Contains(got.Get("Content-Security-Policy"), "frame-ancestors 'self'") {
			t.Errorf("%s: X-Frame-Options %q, Content-Security-Policy %q", path, got.Get("X-Frame-Options"), got.Get("Content-Security-Policy"))
		}
	}
	for _, path := range []string{"/a/ag_x?embed=1", "/a/ag_x/?embed=1", "/a/ag_x/workflows?embed=1",
		"/a/ag_x/workflows/w1?embed=1", "/a/ag_x/workflows/w_1-2/?embed=1", "/embed/"} {
		got := headers(path)
		if got.Get("X-Frame-Options") != "" || strings.Contains(got.Get("Content-Security-Policy"), "frame-ancestors") {
			t.Errorf("%s is for other sites to frame: X-Frame-Options %q, Content-Security-Policy %q", path, got.Get("X-Frame-Options"), got.Get("Content-Security-Policy"))
		}
	}
}
