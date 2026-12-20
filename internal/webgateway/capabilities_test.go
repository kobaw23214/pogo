package webgateway

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yosukeno/pogo/webservice"
)

// Unix socket paths must be short, and this one may not pass through a symlink.
func adminSocketPath(t *testing.T) string {
	t.Helper()
	if err := socketManagementSupported(); err != nil {
		t.Skip("private Unix management is unsupported on this platform")
	}
	dir, err := os.MkdirTemp("", "gw")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	if dir, err = filepath.EvalSymlinks(dir); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(dir, "admin", "c.sock")
}

// controlState is everything a control request could change.
type controlState struct {
	Controller             string
	LastControl            time.Time
	Suspended              bool
	Routes, Grants, Access int
	Operations, GrantIDs   int
	Confirmed              bool
}

func snapshotControl(s *AdminServer, service string) controlState {
	s.mu.Lock()
	defer s.mu.Unlock()
	r := s.router
	r.mu.Lock()
	defer r.mu.Unlock()
	state := controlState{Controller: s.controller, LastControl: r.lastControl, Suspended: r.suspended, Routes: len(r.routes), Grants: len(r.grants), Access: len(r.leaseAccess), Operations: len(r.openOperations), GrantIDs: len(r.grantIDs)}
	if current := r.routes[service]; current != nil {
		state.Confirmed = current.confirmed && !current.revoked
	}
	return state
}

// stopHeartbeat keeps the management session but not its background refresh of
// the state that a test compares.
func stopHeartbeat(c *AdminClient) {
	c.mu.Lock()
	c.closed = true
	close(c.done)
	c.mu.Unlock()
	c.wg.Wait()
}

// control sends one raw request, as any version of the client would.
func control(t *testing.T, s *AdminServer, body string) string {
	t.Helper()
	w := httptest.NewRecorder()
	s.serveHTTP(w, httptest.NewRequest(http.MethodPost, "http://unix/control", strings.NewReader(body)))
	if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "application/json" {
		t.Fatalf("control reply: %d %v", w.Code, w.Header())
	}
	return strings.TrimSpace(w.Body.String())
}

func TestGatewayCapabilities(t *testing.T) {
	for _, tc := range []struct {
		name, pool string
		guard      bool
		want       webservice.GatewayCapabilities
		wire       string
	}{
		{"no pool", "", true, webservice.GatewayCapabilities{WorkspacePreview: true}, `{"result":{"workspace_preview":true,"drops_website_peers":false}}`},
		{"guarded pool", "10.213.0.0/16", true, webservice.GatewayCapabilities{WorkspacePreview: true, WebsitePool: "10.213.0.0/16", DropsWebsitePeers: true}, `{"result":{"workspace_preview":true,"website_pool":"10.213.0.0/16","drops_website_peers":true}}`},
		// Configured is not the same as enforced: the promise is only made once
		// a listener refuses these peers.
		{"pool that guards nothing", "10.213.0.0/16", false, webservice.GatewayCapabilities{WorkspacePreview: true, WebsitePool: "10.213.0.0/16"}, `{"result":{"workspace_preview":true,"website_pool":"10.213.0.0/16","drops_website_peers":false}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var pool *WebsitePool
			if tc.pool != "" {
				pool = testPool(t, tc.pool)
			}
			if tc.guard {
				pool.Guard(newPeerListener(t))
			}
			f := testRouter(t, nil, nil, func(o *RouterOptions) { o.WebsitePool = pool }, false)
			if got, err := f.router.Capabilities(context.Background()); err != nil || got != tc.want {
				t.Fatalf("router: %+v %v", got, err)
			}
			cancelled, cancel := context.WithCancel(context.Background())
			cancel()
			if got, err := f.router.Capabilities(cancelled); err == nil || got != (webservice.GatewayCapabilities{}) {
				t.Fatalf("cancelled: %+v %v", got, err)
			}
			socket := adminSocketPath(t)
			server, err := ListenAdmin(socket, f.router)
			if err != nil {
				t.Fatal(err)
			}
			defer server.Close()
			client := NewAdminClient(socket)
			defer client.Close()
			var gateway webservice.CapabilityGateway = client
			if got, err := gateway.Capabilities(context.Background()); err != nil || got != tc.want {
				t.Fatalf("management client: %+v %v", got, err)
			}
			if got := control(t, server, `{"action":"capabilities","client_id":"`+client.id+`","record":{}}`); got != tc.wire {
				t.Fatalf("wire form: %s", got)
			}
		})
	}
}

// The main origin is told only on the administrator's assertion that the native
// browser reaches it, as a grant's browser_url is; an older Pogo ignores it.
func TestGatewayCapabilitiesNameTheVerifiedBrowserOrigin(t *testing.T) {
	for _, verified := range []bool{false, true} {
		f := testRouter(t, nil, nil, func(o *RouterOptions) { o.BrowserURLVerified = verified }, false)
		got, err := f.router.Capabilities(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		want := ""
		if verified {
			want = f.router.origin.String()
			if !strings.HasPrefix(want, "http://pogo.example.test:") || strings.HasSuffix(want, "/") {
				t.Fatalf("origin form: %q", want)
			}
		}
		if got.BrowserOrigin != want {
			t.Fatalf("verified=%v: browser origin %q, want %q", verified, got.BrowserOrigin, want)
		}
		socket := adminSocketPath(t)
		server, err := ListenAdmin(socket, f.router)
		if err != nil {
			t.Fatal(err)
		}
		client := NewAdminClient(socket)
		if told, err := client.Capabilities(context.Background()); err != nil || told != got {
			t.Fatalf("management client: %+v %v", told, err)
		}
		wire := control(t, server, `{"action":"capabilities","client_id":"`+client.id+`","record":{}}`)
		if strings.Contains(wire, "browser_origin") != verified {
			t.Fatalf("verified=%v: wire form %s", verified, wire)
		}
		var old struct {
			Result map[string]any `json:"result"`
		}
		if err := json.Unmarshal([]byte(wire), &old); err != nil || old.Result["workspace_preview"] != true {
			t.Fatalf("wire form %s: %v", wire, err)
		}
		client.Close()
		server.Close()
	}
}

// The question is read-only: it neither takes control nor keeps it alive, and
// only the management session may ask it.
func TestAskingForCapabilitiesChangesNothing(t *testing.T) {
	f := testRouter(t, nil, nil, func(o *RouterOptions) { o.WebsitePool = testPool(t, "10.213.0.0/16") }, false)
	socket := adminSocketPath(t)
	server, err := ListenAdmin(socket, f.router)
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	client := NewAdminClient(socket)
	defer client.Close()
	ctx := context.Background()
	rec := f.record()
	if err := client.Apply(ctx, rec); err != nil {
		t.Fatal(err)
	}
	grant, err := client.Open(ctx, rec)
	if err != nil {
		t.Fatal(err)
	}
	stopHeartbeat(client)
	before := snapshotControl(server, rec.ServiceID)
	ask := func(id string) string {
		return control(t, server, `{"action":"capabilities","client_id":"`+id+`","record":{}}`)
	}
	if got := ask(client.id); !strings.Contains(got, `"website_pool":"10.213.0.0/16"`) {
		t.Fatalf("the management session was not answered: %s", got)
	}
	if got := ask("someone-else"); !strings.Contains(got, `"code":"CONTROL_SUPERSEDED"`) || strings.Contains(got, "10.213") {
		t.Fatalf("another client was answered: %s", got)
	}
	if after := snapshotControl(server, rec.ServiceID); after != before {
		t.Fatalf("asking changed the gateway:\n%+v\n%+v", before, after)
	}
	if resp, _ := response(t, f.client, http.MethodGet, grant.PreviewURL, nil, nil); resp.StatusCode != http.StatusOK {
		t.Fatalf("asking disturbed an open website: %d", resp.StatusCode)
	}
	if err := server.Close(); err != nil {
		t.Fatal(err)
	}
	if got := ask(client.id); !strings.Contains(got, `"code":"GATEWAY_UNAVAILABLE"`) {
		t.Fatalf("a closed management server answered: %s", got)
	}
}

// A new host tells an older gateway apart by this reply to an action it does
// not know: a typed refusal, and nothing else happens.
func TestUnknownControlActionChangesNothing(t *testing.T) {
	f := testRouter(t, nil, nil, nil, false)
	socket := adminSocketPath(t)
	server, err := ListenAdmin(socket, f.router)
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	client := NewAdminClient(socket)
	ctx := context.Background()
	rec := f.record()
	if err := client.Apply(ctx, rec); err != nil {
		t.Fatal(err)
	}
	grant, err := client.Open(ctx, rec)
	if err != nil {
		t.Fatal(err)
	}
	stopHeartbeat(client)
	before := snapshotControl(server, rec.ServiceID)
	body, err := json.Marshal(adminRequest{Action: "a-future-action", ClientID: client.id, Record: rec, GrantID: grant.GrantID})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := control(t, server, string(body)), `{"error":{"code":"INVALID_REQUEST","message":"unknown control action","retryable":false}}`; got != want {
		t.Fatalf("unknown action reply: %s", got)
	}
	if err := client.raw(ctx, "a-future-action", rec, grant.GrantID, nil); errorCode(err) != "INVALID_REQUEST" || !strings.Contains(err.Error(), "unknown control action") {
		t.Fatalf("unknown action through the client: %v", err)
	}
	if after := snapshotControl(server, rec.ServiceID); after != before {
		t.Fatalf("an unknown action changed the gateway:\n%+v\n%+v", before, after)
	}
	if resp, _ := response(t, f.client, http.MethodGet, grant.PreviewURL, nil, nil); resp.StatusCode != http.StatusOK {
		t.Fatalf("an unknown action disturbed an open website: %d", resp.StatusCode)
	}
}

// AdminClient must not turn a broken or incomplete reply into a capability.
func TestCapabilitiesFailClosed(t *testing.T) {
	for _, reply := range []string{``, `{}`, `{"result":null}`, `{"result":[]}`, `{"result":{"website_pool":"10.213.0.0/16","drops_website_peers":"yes"}}`, `{"error":{"code":"INVALID_REQUEST","message":"unknown control action","retryable":false}}`} {
		t.Run(reply, func(t *testing.T) {
			socket := adminSocketPath(t)
			if err := os.MkdirAll(filepath.Dir(socket), 0700); err != nil {
				t.Fatal(err)
			}
			listener, err := net.Listen("unix", socket)
			if err != nil {
				t.Fatal(err)
			}
			server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				request, _ := io.ReadAll(r.Body)
				if bytes.Contains(request, []byte(`"capabilities"`)) {
					_, _ = io.WriteString(w, reply)
					return
				}
				_, _ = io.WriteString(w, `{}`)
			})}
			go func() { _ = server.Serve(listener) }()
			defer server.Close()
			client := NewAdminClient(socket)
			defer client.Close()
			got, err := client.Capabilities(context.Background())
			if got != (webservice.GatewayCapabilities{}) {
				t.Fatalf("reply %q became %+v", reply, got)
			}
			if err == nil && reply != `{"result":null}` {
				t.Fatalf("reply %q was accepted", reply)
			}
		})
	}
}
