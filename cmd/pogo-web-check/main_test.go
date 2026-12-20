package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/yosukeno/pogo/webservice"
)

// plainGateway is a gateway from before the capabilities action.
type plainGateway struct{ webservice.Gateway }

func (plainGateway) Revoke(context.Context, webservice.Record) error { return nil }

type poolGateway struct{ plainGateway }

func (poolGateway) Capabilities(context.Context) (webservice.GatewayCapabilities, error) {
	return webservice.GatewayCapabilities{WebsitePool: "10.214.0.0/16", DropsWebsitePeers: true}, nil
}

func newHost(t *testing.T, gateway webservice.Gateway, runner http.HandlerFunc) *qaHost {
	t.Helper()
	server := httptest.NewServer(runner)
	t.Cleanup(server.Close)
	return &qaHost{gateway: gateway, workspace: t.TempDir(), qaToken: strings.Repeat("q", 32), runnerURL: server.URL, runnerToken: "runner-token", client: server.Client()}
}

func ask(h http.Handler, method, path, body string, header map[string]string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("Authorization", "Bearer "+strings.Repeat("q", 32))
	for k, v := range header {
		r.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestEveryQARequestNeedsTheToken(t *testing.T) {
	h := newHost(t, plainGateway{}, func(w http.ResponseWriter, r *http.Request) { t.Error("reached the runner") })
	for _, path := range []string{"/qa/execute", "/qa/runner/capabilities", "/qa/gateway/capabilities", "/qa/settings"} {
		if w := ask(h, "POST", path, "{}", map[string]string{"Authorization": "Bearer wrong"}); w.Code != 401 {
			t.Errorf("%s without the token = %d", path, w.Code)
		}
	}
	if w := ask(h, "GET", "/health", "", map[string]string{"Authorization": ""}); w.Code != 200 {
		t.Errorf("health = %d", w.Code)
	}
}

func TestRunnerRequestsAreForwardedUnchangedWithTheRunnersToken(t *testing.T) {
	var method, path, token, kind, body string
	h := newHost(t, plainGateway{}, func(w http.ResponseWriter, r *http.Request) {
		data, _ := io.ReadAll(r.Body)
		method, path, token, kind, body = r.Method, r.URL.Path, r.Header.Get("Authorization"), r.Header.Get("Content-Type"), string(data)
		w.WriteHeader(http.StatusConflict)
		_, _ = io.WriteString(w, `{"error":{"code":"X"}}`)
	})
	w := ask(h, "PUT", "/qa/runner/build-source/bld_1", "tar", map[string]string{"Content-Type": "application/x-tar"})
	if method != "PUT" || path != "/v1/runner/build-source/bld_1" || kind != "application/x-tar" || body != "tar" {
		t.Fatalf("forwarded %s %s %s %q", method, path, kind, body)
	}
	if token != "Bearer runner-token" {
		t.Fatal("the runner's own token was not used")
	}
	if w.Code != http.StatusConflict || w.Body.String() != `{"error":{"code":"X"}}` {
		t.Fatalf("answer = %d %s", w.Code, w.Body)
	}
	for _, bad := range []string{"/qa/runner/../other", "/qa/runner/http://elsewhere/"} {
		r := httptest.NewRequest("POST", "/qa/runner/x", nil)
		r.URL.Path = bad
		r.Header.Set("Authorization", "Bearer "+strings.Repeat("q", 32))
		w := httptest.NewRecorder()
		path = ""
		h.ServeHTTP(w, r)
		if w.Code != 400 || path != "" {
			t.Errorf("%s = %d, forwarded to %q", bad, w.Code, path)
		}
	}
}

func TestIdentitiesAreCheckedAndKeptApart(t *testing.T) {
	h := newHost(t, plainGateway{}, nil)
	request := func(owner, session, unit string) *http.Request {
		r := httptest.NewRequest("POST", "/qa/execute", nil)
		for k, v := range map[string]string{"X-QA-Owner": owner, "X-QA-Session": session, "X-QA-Unit": unit} {
			if v != "" {
				r.Header.Set(k, v)
			}
		}
		return r
	}
	one, err := h.scope(request("alice", "s1", ""))
	if err != nil {
		t.Fatal(err)
	}
	two, err := h.scope(request("bob", "s1", ""))
	if err != nil || one.Workspace == two.Workspace {
		t.Fatalf("workspaces %q and %q, %v", one.Workspace, two.Workspace, err)
	}
	if info, err := os.Stat(one.Workspace); err != nil || !info.IsDir() {
		t.Fatal(err)
	}
	unit, err := h.scope(request("alice", "s1", "u1"))
	if err != nil || unit.Session != "unit:u1" || unit.Unit != "u1" {
		t.Fatalf("unit scope %+v, %v", unit, err)
	}
	for _, bad := range []string{"../x", "a/b", "A", "a b", "-a"} {
		if _, err := h.scope(request(bad, "", "")); err == nil {
			t.Errorf("owner %q was accepted", bad)
		}
	}
}

func TestGatewayActions(t *testing.T) {
	old := newHost(t, plainGateway{}, nil)
	if w := ask(old, "POST", "/qa/gateway/capabilities", "", nil); w.Code != 400 || !strings.Contains(w.Body.String(), "NOT_FOUND") {
		t.Fatalf("a gateway without capabilities = %d %s", w.Code, w.Body)
	}
	if w := ask(old, "POST", "/qa/gateway/revoke", `{"record":{"service_id":"ws_1"}}`, nil); w.Code != 200 {
		t.Fatalf("revoke = %d %s", w.Code, w.Body)
	}
	if w := ask(old, "POST", "/qa/gateway/unknown", "{}", nil); w.Code != 404 {
		t.Fatalf("unknown action = %d", w.Code)
	}
	current := newHost(t, poolGateway{}, nil)
	if w := ask(current, "POST", "/qa/gateway/capabilities", "", nil); w.Code != 200 || !strings.Contains(w.Body.String(), `"drops_website_peers":true`) {
		t.Fatalf("capabilities = %d %s", w.Code, w.Body)
	}
}
