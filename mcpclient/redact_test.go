package mcpclient

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"testing"
)

func TestEntrySecrets(t *testing.T) {
	getenv := func(name string) string {
		return map[string]string{"REMOTE_TOKEN": "env-token-1", "TEAM_TOKEN": "team-token-2", "GH": "gh-token-3"}[name]
	}
	cfg := &ServerConfig{
		URL:            "https://user:p%40ss-4@mcp.example/sse?token=query-5&page=2&sig=sig%2F6&x",
		BearerTokenEnv: "REMOTE_TOKEN",
		Headers:        map[string]string{"X-Auth": "Bearer $TEAM_TOKEN", "X-Team": "operations", "Cookie": "sid=cookie-7"},
		Env:            map[string]string{"GITHUB_TOKEN": "${GH}", "DEBUG": "verbose", "API_KEY": "abc"},
	}
	got := cfg.secrets(getenv).List()
	sort.Strings(got)
	want := []string{
		"Bearer team-token-2", "team-token-2", // the header, and the token alone
		"env-token-1",        // behind bearer_token_env
		"gh-token-3",         // an environment reference, expanded
		"p%40ss-4", "p@ss-4", // the password, as written and as decoded
		"query-5",          // a credential-named query parameter
		"sid=cookie-7",     // a cookie
		"sig%2F6", "sig/6", // a signature, both spellings
	}
	sort.Strings(want)
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("secrets =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	// Not credentials: a header and a variable not named for one, a plain
	// query parameter; and a value too short to replace without making noise.
	for _, v := range got {
		if v == "operations" || v == "verbose" || v == "2" || v == "abc" {
			t.Errorf("secrets lists %q", v)
		}
	}

	inline := (&ServerConfig{BearerToken: "inline-token-8"}).secrets(getenv).List()
	if len(inline) != 1 || inline[0] != "inline-token-8" {
		t.Errorf("an inlined token: %v", inline)
	}
	if got := (&ServerConfig{Command: "npx", Args: []string{"-y", "pkg"}}).secrets(getenv).List(); len(got) != 0 {
		t.Errorf("an entry with no credentials: %v", got)
	}
}

// A server that cannot be reached leaves a status that says why — and the
// address in that message carries neither the token of its query nor the
// password of its userinfo.
func TestStatusErrorCarriesNoCredential(t *testing.T) {
	p := newPool(t)
	p.Reconcile(context.Background(), Config{Servers: map[string]*ServerConfig{
		"down": {URL: "http://user:url-pass-1@127.0.0.1:1/mcp?token=query-secret-2&page=3", StartupTimeoutMs: 1000, Required: true},
	}})
	err := p.WaitReady(context.Background())
	if err == nil {
		t.Fatal("WaitReady succeeded against a closed port")
	}
	_, _, status := p.Snapshot()
	if len(status) != 1 || status[0].State != StateDisconnected {
		t.Fatalf("status = %#v", status)
	}
	for what, text := range map[string]string{"the status": status[0].LastError, "the startup error": err.Error()} {
		if strings.Contains(text, "query-secret-2") || strings.Contains(text, "url-pass-1") {
			t.Errorf("%s quotes a credential: %s", what, text)
		}
		// Still a diagnosis: where it dialed, and what was not a secret.
		if !strings.Contains(text, "127.0.0.1:1") {
			t.Errorf("%s no longer says what was dialed: %s", what, text)
		}
	}
	if !strings.Contains(status[0].LastError, "page=3") {
		t.Errorf("the status lost what was not a secret: %s", status[0].LastError)
	}
}

// The same for a probe, and for what the other side says: a server that
// answers 401 by quoting the token it was sent does not get it into the
// browser.
func TestProbeErrorCarriesNoCredential(t *testing.T) {
	res := Probe(context.Background(), "down", &ServerConfig{
		URL: "http://127.0.0.1:1/mcp?api_key=query-secret-3", StartupTimeoutMs: 1000,
	}, testLogger())
	if res.OK || res.Error == "" {
		t.Fatalf("probe of a closed port: %+v", res)
	}
	if strings.Contains(res.Error, "query-secret-3") || !strings.Contains(res.Error, "127.0.0.1:1") {
		t.Errorf("probe error = %s", res.Error)
	}

	echo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "invalid credential: "+r.Header.Get("Authorization"), http.StatusUnauthorized)
	}))
	t.Cleanup(echo.Close)
	res = Probe(context.Background(), "echo", &ServerConfig{
		URL: echo.URL, BearerToken: "bearer-secret-4", StartupTimeoutMs: 2000,
	}, testLogger())
	if res.OK || res.Error == "" {
		t.Fatalf("probe of a server that refuses: %+v", res)
	}
	if strings.Contains(res.Error, "bearer-secret-4") {
		t.Errorf("probe error quotes the token: %s", res.Error)
	}
}
