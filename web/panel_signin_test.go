package web

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// The panel proxy forwards to backends on the server's network. Where
// accounts exist it is for people signed in, and whoever is signed in, Pogo's
// own credentials stay on Pogo's side of it.

// panelGrantCookieName is the panel-only cookie an access-key sign-in gets
// from GET /api/panels (spelled out here so the test reads without the code).
const panelGrantCookieName = "pogo_panel_grant"

// panelRecorder is a panel backend that keeps what the last request carried.
// On a path ending in /set-cookies it answers with cookies named like Pogo's
// sign-in and the grant, beside one of its own.
type panelRecorder struct {
	mu   sync.Mutex
	hits int
	last *http.Request
}

func newPanelRecorder(t *testing.T) (*panelRecorder, *httptest.Server) {
	t.Helper()
	rec := &panelRecorder{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec.mu.Lock()
		rec.hits++
		rec.last = r.Clone(context.Background())
		rec.mu.Unlock()
		if strings.HasSuffix(r.URL.Path, "/set-cookies") {
			for _, name := range []string{sessionCookie, panelGrantCookieName, "theirs"} {
				http.SetCookie(w, &http.Cookie{Name: name, Value: "from-the-panel", Path: "/"})
			}
		}
		w.Header().Set("Content-Type", "text/plain")
		io.WriteString(w, "panel")
	}))
	t.Cleanup(srv.Close)
	return rec, srv
}

func (p *panelRecorder) seen() (int, *http.Request) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.hits, p.last
}

// panelGet asks the front server for path without following redirects;
// prepare sets the request's credentials.
func panelGet(t *testing.T, front string, path string, prepare func(*http.Request)) (*http.Response, string) {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, front+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	if prepare != nil {
		prepare(req)
	}
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp, string(body)
}

func responseCookie(resp *http.Response, name string) *http.Cookie {
	for _, c := range resp.Cookies() {
		if c.Name == name {
			return c
		}
	}
	return nil
}

func TestThePanelProxyAsksForASignInWhereAccountsExist(t *testing.T) {
	ts, srv, operator := authHarnessWithServer(t)
	rec, backend := newPanelRecorder(t)
	const carolKey = "carol-access-key-0123456789abcdef"
	srv.auth.mu.Lock()
	srv.auth.users["carol"] = userRecord{Username: "carol", Token: carolKey}
	srv.auth.mu.Unlock()
	bearer := func(key string) func(*http.Request) {
		return func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+key) }
	}
	cookies := func(raw string) func(*http.Request) {
		return func(r *http.Request) { r.Header.Set("Cookie", raw) }
	}

	// The operator adds a panel, as the add-shortcut dialog does.
	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/panels", strings.NewReader(`{"name":"desk","url":"`+backend.URL+`/"}`))
	req.Header.Set("Authorization", "Bearer "+operator)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("register a panel: %d", resp.StatusCode)
	}

	// Nobody signed in: one answer for a panel that exists, one that does
	// not, and the bare name, and the backend is never asked.
	anon, anonBody := panelGet(t, ts.URL, "/panels/desk/", nil)
	if anon.StatusCode != http.StatusUnauthorized {
		t.Fatalf("a panel with nobody signed in: %d (%s)", anon.StatusCode, anonBody)
	}
	for _, path := range []string{"/panels/nothing-here/", "/panels/desk", "/panels/desk/deeper/page?x=1"} {
		if got, body := panelGet(t, ts.URL, path, nil); got.StatusCode != anon.StatusCode || body != anonBody {
			t.Errorf("%s with nobody signed in: %d (%s), want what /panels/desk/ got", path, got.StatusCode, body)
		}
	}
	if hits, _ := rec.seen(); hits != 0 {
		t.Fatalf("the backend was asked %d times for nobody", hits)
	}
	// A key that is no account's opens nothing either.
	if got, _ := panelGet(t, ts.URL, "/panels/desk/", bearer("not-anyones-key-0123456789")); got.StatusCode != http.StatusUnauthorized {
		t.Errorf("a key that is no account's: %d", got.StatusCode)
	}

	// Signed in with a password: the panel opens, the backend gets the
	// request without Pogo's sign-in cookie and with everything else.
	login, err := http.Post(ts.URL+"/api/login", "application/json", strings.NewReader(`{"username":"alice","password":"pw-test-1"}`))
	if err != nil {
		t.Fatal(err)
	}
	login.Body.Close()
	session := responseCookie(login, sessionCookie)
	if login.StatusCode != http.StatusOK || session == nil {
		t.Fatalf("password sign-in: %d", login.StatusCode)
	}
	got, body := panelGet(t, ts.URL, "/panels/desk/page?token=the-panels-own-token&keep=1", cookies(sessionCookie+"="+session.Value+"; theirs=kept"))
	if got.StatusCode != http.StatusOK || body != "panel" {
		t.Fatalf("a panel for a password sign-in: %d (%s)", got.StatusCode, body)
	}
	_, last := rec.seen()
	if _, err := last.Cookie(sessionCookie); err == nil {
		t.Errorf("the backend got Pogo's sign-in cookie: %q", last.Header.Get("Cookie"))
	}
	if c, err := last.Cookie("theirs"); err != nil || c.Value != "kept" {
		t.Errorf("the backend's own cookie did not arrive: %q", last.Header.Get("Cookie"))
	}
	if q := last.URL.Query(); q.Get("token") != "the-panels-own-token" || q.Get("keep") != "1" {
		t.Errorf("the backend's own query was changed: %q", last.URL.RawQuery)
	}

	// Signed in with an access key, the way scripts and the key sign-in send
	// it: the key opens the panel and stops at the proxy.
	if got, body := panelGet(t, ts.URL, "/panels/desk/", bearer(carolKey)); got.StatusCode != http.StatusOK {
		t.Fatalf("a panel for an access key: %d (%s)", got.StatusCode, body)
	}
	if _, last := rec.seen(); last.Header.Get("Authorization") != "" {
		t.Errorf("the backend got the access key: %q", last.Header.Get("Authorization"))
	}
	for _, key := range []string{carolKey, operator} {
		if got, body := panelGet(t, ts.URL, "/panels/desk/?keep=1&token="+key, nil); got.StatusCode != http.StatusOK {
			t.Fatalf("a panel for a key in the link: %d (%s)", got.StatusCode, body)
		}
		if _, last := rec.seen(); last.URL.RawQuery != "keep=1" {
			t.Errorf("the backend got a Pogo key in its query: %q", last.URL.RawQuery)
		}
	}
	// The panel's own Authorization is its business.
	if got, _ := panelGet(t, ts.URL, "/panels/desk/", func(r *http.Request) {
		r.Header.Set("Cookie", sessionCookie+"="+session.Value)
		r.Header.Set("Authorization", "Bearer the-panels-own-bearer")
	}); got.StatusCode != http.StatusOK {
		t.Fatalf("a panel with its own Authorization: %d", got.StatusCode)
	}
	if _, last := rec.seen(); last.Header.Get("Authorization") != "Bearer the-panels-own-bearer" {
		t.Errorf("the panel's own Authorization was dropped: %q", last.Header.Get("Authorization"))
	}

	// A page signed in with a key has no cookie for the panel's frame to
	// carry: the panel list it loads at boot gives it one, for panels only.
	list, _ := panelGet(t, ts.URL, "/api/panels", bearer(carolKey))
	grant := responseCookie(list, panelGrantCookieName)
	if list.StatusCode != http.StatusOK || grant == nil || grant.Value == "" {
		t.Fatalf("the panel list for an access key gave no panel cookie: %d %v", list.StatusCode, list.Header.Values("Set-Cookie"))
	}
	if grant.Path != "/panels/" || !grant.HttpOnly || grant.SameSite != http.SameSiteStrictMode {
		t.Errorf("the panel cookie: path %q, HttpOnly %v, SameSite %v", grant.Path, grant.HttpOnly, grant.SameSite)
	}
	if got, body := panelGet(t, ts.URL, "/panels/desk/", cookies(panelGrantCookieName+"="+grant.Value+"; theirs=kept")); got.StatusCode != http.StatusOK {
		t.Fatalf("a panel on the panel cookie: %d (%s)", got.StatusCode, body)
	}
	if _, last := rec.seen(); last.Header.Get("Cookie") != "theirs=kept" {
		t.Errorf("the backend got the panel cookie: %q", last.Header.Get("Cookie"))
	}
	// It opens panels and nothing else: not the API, not as a sign-in.
	for _, raw := range []string{panelGrantCookieName + "=" + grant.Value, sessionCookie + "=" + grant.Value} {
		if got, _ := panelGet(t, ts.URL, "/api/models", cookies(raw)); got.StatusCode != http.StatusUnauthorized {
			t.Errorf("the panel cookie as %q on the API: %d", strings.SplitN(raw, "=", 2)[0], got.StatusCode)
		}
	}
	// Changed by a byte, it opens nothing.
	tampered := "x" + grant.Value[1:]
	if grant.Value[0] == 'x' {
		tampered = "y" + grant.Value[1:]
	}
	if got, _ := panelGet(t, ts.URL, "/panels/desk/", cookies(panelGrantCookieName+"="+tampered)); got.StatusCode != http.StatusUnauthorized {
		t.Errorf("an altered panel cookie: %d", got.StatusCode)
	}
	// What a panel answers cannot set Pogo's sign-in or the panel cookie.
	setter, _ := panelGet(t, ts.URL, "/panels/desk/set-cookies", cookies(panelGrantCookieName+"="+grant.Value))
	if responseCookie(setter, sessionCookie) != nil || responseCookie(setter, panelGrantCookieName) != nil || responseCookie(setter, "theirs") == nil {
		t.Errorf("cookies a panel set through the proxy: %v", setter.Header.Values("Set-Cookie"))
	}
	// Signing out ends it; so does the account going.
	out, err := http.Post(ts.URL+"/api/logout", "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	out.Body.Close()
	if c := responseCookie(out, panelGrantCookieName); c == nil || c.MaxAge >= 0 || c.Path != "/panels/" {
		t.Errorf("signing out left the panel cookie: %v", out.Header.Values("Set-Cookie"))
	}
	del, _ := http.NewRequest(http.MethodDelete, ts.URL+"/api/accounts/carol", nil)
	del.Header.Set("Authorization", "Bearer "+operator)
	gone, err := http.DefaultClient.Do(del)
	if err != nil {
		t.Fatal(err)
	}
	gone.Body.Close()
	if gone.StatusCode != http.StatusOK {
		t.Fatalf("delete carol: %d", gone.StatusCode)
	}
	if got, _ := panelGet(t, ts.URL, "/panels/desk/", cookies(panelGrantCookieName+"="+grant.Value)); got.StatusCode != http.StatusUnauthorized {
		t.Errorf("a deleted account's panel cookie: %d", got.StatusCode)
	}
}

// Without accounts the panel proxy stays open, as it was; Pogo's credentials
// still stop at it, in both forwarding modes.
func TestThePanelProxyKeepsPogosCredentialsFromItsBackend(t *testing.T) {
	rec, backend := newPanelRecorder(t)
	front, _ := panelHarness(t, []Panel{{Name: "plain", URL: backend.URL + "/"}, {Name: "compat", URL: backend.URL + "/", ProxyMode: "compat"}})
	for _, name := range []string{"plain", "compat"} {
		if got, body := panelGet(t, front.URL, "/panels/"+name+"/", nil); got.StatusCode != http.StatusOK {
			t.Fatalf("%s with nobody signed in and no accounts: %d (%s)", name, got.StatusCode, body)
		}
		got, body := panelGet(t, front.URL, "/panels/"+name+"/page?token=test-token&keep=1", func(r *http.Request) {
			r.Header.Set("Authorization", "Bearer test-token")
			r.Header.Set("Cookie", sessionCookie+"=x; theirs=1; "+panelGrantCookieName+"=y")
		})
		if got.StatusCode != http.StatusOK {
			t.Fatalf("%s: %d (%s)", name, got.StatusCode, body)
		}
		_, last := rec.seen()
		if last.Header.Get("Authorization") != "" {
			t.Errorf("%s: the backend got the web token: %q", name, last.Header.Get("Authorization"))
		}
		if last.URL.RawQuery != "keep=1" {
			t.Errorf("%s: the backend got the web token in its query: %q", name, last.URL.RawQuery)
		}
		if raw := last.Header.Get("Cookie"); raw != "theirs=1" {
			t.Errorf("%s: the backend got cookies %q, want only its own", name, raw)
		}
		// The backend's own bearer passes.
		panelGet(t, front.URL, "/panels/"+name+"/", func(r *http.Request) { r.Header.Set("Authorization", "Bearer the-panels-own") })
		if _, last := rec.seen(); last.Header.Get("Authorization") != "Bearer the-panels-own" {
			t.Errorf("%s: the panel's own Authorization was dropped: %q", name, last.Header.Get("Authorization"))
		}
	}
	setter, _ := panelGet(t, front.URL, "/panels/plain/set-cookies", nil)
	if responseCookie(setter, sessionCookie) != nil || responseCookie(setter, panelGrantCookieName) != nil || responseCookie(setter, "theirs") == nil {
		t.Errorf("cookies a passthrough panel set: %v", setter.Header.Values("Set-Cookie"))
	}
}
