package web

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/tools"
	"github.com/yosukeno/pogo/webservice"
	"github.com/yosukeno/pogo/webunit"
)

// A platform that runs previews: the runner builds them as it builds anything,
// and the gateway publishes them, and says where the native browser reaches it.
type previewDeskRunner struct{ *webServiceBuildRunner }

func (r previewDeskRunner) Capabilities(ctx context.Context) (webservice.Capabilities, error) {
	c, err := r.webServiceBuildRunner.Capabilities(ctx)
	c.Features = append(c.Features, webservice.FeatureWorkspacePreview)
	return c, err
}
func (previewDeskRunner) ClearWorkspacePreviewCache(context.Context, string, string) error {
	return nil
}

type previewDeskGateway struct {
	webServiceBuildGateway
	origin string
}

func (g previewDeskGateway) Capabilities(context.Context) (webservice.GatewayCapabilities, error) {
	return webservice.GatewayCapabilities{WebsitePool: webServiceBuildPool, DropsWebsitePeers: true, WorkspacePreview: true, BrowserOrigin: g.origin}, nil
}
func (previewDeskGateway) PublishPreview(_ context.Context, id string, _ webservice.Record) (string, error) {
	return "/_pogo/workspace/" + id + "/", nil
}
func (previewDeskGateway) UnpublishPreview(context.Context, string) error { return nil }

// newPreviewDesk is a service desk on such a platform. origin is where the
// gateway says the native browser reaches it; empty where that is unverified.
func newPreviewDesk(t *testing.T, origin string) *serviceDesk {
	t.Helper()
	d := &serviceDesk{runner: &webServiceBuildRunner{webServiceHostRunner: &webServiceHostRunner{running: map[string]bool{}}, builds: map[string]*webservice.Build{}, requests: map[string]webservice.BuildRequest{}, output: map[string]string{}}}
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	store, err := webunit.Open(webunit.Options{Dir: filepath.Join(dir, "units"), KeyFile: filepath.Join(dir, "private", "unit-secrets.key")})
	if err != nil {
		t.Fatal(err)
	}
	d.managed, err = webservice.NewManager(webservice.Options{Root: filepath.Join(dir, "private"), Installation: "preview-desk", Runner: previewDeskRunner{d.runner}, Gateway: previewDeskGateway{origin: origin}, Secrets: store, PollInterval: 10 * time.Millisecond, HealthInterval: 20 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	d.host = webunit.Serve(d.managed, store)
	t.Cleanup(func() { _ = d.managed.Close(); _ = d.host.Close() })
	d.harness, d.capture = newStudioHarness(t, []llm.Response{textTurn("ready")}, func(c *Config) { c.WebServices = d.managed })
	d.agent = postStudioAgent(t, d.harness, studioAgentCapsBody("Web operator", "ready", map[string]any{"tools": []string{tools.WebServiceName}}), http.StatusCreated).ID
	d.unit = d.imported(d.agent, serviceDeskProject())
	d.wait("the service", func(v webunit.View) bool { return v.State == "ready" && v.Activation == nil })
	d.sid = startStudioConversation(t, d.harness, d.agent)
	if !d.managed.Capabilities().Has(webservice.FeatureWorkspacePreview) {
		t.Fatal("the platform does not run previews")
	}
	return d
}

// asBrowser is a request as a browser without an account makes it.
func (d *serviceDesk) asBrowser(method, path string, cookie *http.Cookie) *http.Response {
	d.t.Helper()
	req, err := http.NewRequest(method, d.srv.URL+path, nil)
	if err != nil {
		d.t.Fatal(err)
	}
	if cookie != nil {
		req.AddCookie(cookie)
	}
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		d.t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	return resp
}

func (d *serviceDesk) asOwner(method, path string) (int, map[string]any) {
	d.t.Helper()
	req, err := http.NewRequest(method, d.srv.URL+path, nil)
	if err != nil {
		d.t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+d.token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		d.t.Fatal(err)
	}
	defer resp.Body.Close()
	body := map[string]any{}
	_ = json.NewDecoder(resp.Body).Decode(&body)
	return resp.StatusCode, body
}

func TestAnAgentPreviewsItsCopyInItsNativeBrowser(t *testing.T) {
	const origin = "http://192.168.1.10:19770"
	d := newPreviewDesk(t, origin)
	d.changed("package main // previewed\n")
	started := d.answered(map[string]any{"action": "preview", "operation_id": "pv1", "project_root": "copy", "wait_seconds": 30})
	id, _ := started["preview_id"].(string)
	browser, _ := started["browser_url"].(string)
	entry := agentPreviewPath + id + "/enter?k=" + agentPreviewMark
	if !strings.HasPrefix(id, webunit.PreviewPrefix) || started["state"] != "ready" || started["ready"] != true || started["service_id"] != d.unit || started["project_root"] != "copy" || !strings.HasPrefix(browser, origin+entry) {
		t.Fatalf("%v", started)
	}
	// Reading it hands out no address; opening it hands out a new one.
	status := d.answered(map[string]any{"action": "status", "service_id": id})
	if _, told := status["browser_url"]; told || status["state"] != "ready" || status["preview_id"] != id {
		t.Fatalf("%v", status)
	}
	opened := d.answered(map[string]any{"action": "open", "service_id": id, "operation_id": "pv2"})
	if again, _ := opened["browser_url"].(string); !strings.HasPrefix(again, origin+entry) {
		t.Fatalf("%v", opened)
	}
	if logs := d.answered(map[string]any{"action": "logs", "service_id": id}); logs["service_id"] != id {
		t.Fatalf("%v", logs)
	}
	// The owner's page lists it as the Agent's.
	code, listed := d.asOwner(http.MethodGet, "/api/web-units/"+d.unit+"/previews")
	previews, _ := listed["previews"].([]any)
	if code != http.StatusOK || len(previews) != 1 || previews[0].(map[string]any)["agent"] != true || previews[0].(map[string]any)["session_id"] != d.sid {
		t.Fatalf("%d %v", code, listed)
	}

	// The native browser brings the address: it is given the cookie of that
	// one preview and sent to it.
	resp := d.asBrowser(http.MethodGet, strings.TrimPrefix(browser, origin), nil)
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != workspacePreviewPath+id+"/" || resp.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("%d %v", resp.StatusCode, resp.Header)
	}
	var cookie *http.Cookie
	for _, c := range resp.Cookies() {
		if c.Name == workspacePreviewCookie {
			cookie = c
		}
	}
	if cookie == nil || cookie.Path != workspacePreviewPath+id+"/" || !cookie.HttpOnly || cookie.SameSite != http.SameSiteStrictMode || cookie.MaxAge <= 0 || cookie.MaxAge > int(agentPreviewTTL.Seconds()) {
		t.Fatalf("%+v", cookie)
	}
	// The gateway asks with it, and is answered for that preview alone.
	authorize := agentPreviewPath + id + "/authorize"
	if got := d.asBrowser(http.MethodGet, authorize+"?touch=1", cookie); got.StatusCode != http.StatusNoContent || got.Header.Get("X-Pogo-Preview-Generation") == "" {
		t.Fatalf("%d", got.StatusCode)
	}
	if got := d.asBrowser(http.MethodGet, agentPreviewPath+"wp_00000000000000000000000000000000/authorize", cookie); got.StatusCode != http.StatusUnauthorized {
		t.Fatalf("another preview: %d", got.StatusCode)
	}
	for _, path := range []string{"/api/sessions", "/api/web-units", "/api/web-units/" + d.unit + "/previews", "/api/web-units/" + d.unit + "/workspace/preview"} {
		if got := d.asBrowser(http.MethodGet, path, cookie); got.StatusCode != http.StatusUnauthorized {
			t.Fatalf("the cookie signed into %s: %d", path, got.StatusCode)
		}
	}
	// An address that was changed, or comes without its ticket, leads nowhere.
	forged := strings.Replace(strings.TrimPrefix(browser, origin), "k=a.", "k=a.x", 1)
	for _, path := range []string{forged, agentPreviewPath + id + "/enter", agentPreviewPath + id + "/enter?k="} {
		if got := d.asBrowser(http.MethodGet, path, nil); got.StatusCode != http.StatusNotFound || len(got.Cookies()) != 0 {
			t.Fatalf("%s: %d %v", path, got.StatusCode, got.Cookies())
		}
	}
	// Stopped, it lets nobody in, and its address leads nowhere.
	stopped := d.answered(map[string]any{"action": "stop", "service_id": id, "operation_id": "pv3"})
	if stopped["state"] != "inactive" || stopped["preview_id"] != id {
		t.Fatalf("%v", stopped)
	}
	if got := d.asBrowser(http.MethodGet, authorize, cookie); got.StatusCode != http.StatusNotFound {
		t.Fatalf("a stopped preview: %d", got.StatusCode)
	}
	if got := d.asBrowser(http.MethodGet, strings.TrimPrefix(browser, origin), nil); got.StatusCode != http.StatusNotFound {
		t.Fatalf("the address of a stopped preview: %d", got.StatusCode)
	}
	if code, listed = d.asOwner(http.MethodGet, "/api/web-units/"+d.unit+"/previews"); code != http.StatusOK || len(listed["previews"].([]any)) != 0 {
		t.Fatalf("%d %v", code, listed)
	}
	// Restarted, the old cookie is for a start that is over.
	d.answered(map[string]any{"action": "preview", "operation_id": "pv4", "project_root": "copy", "wait_seconds": 30})
	if got := d.asBrowser(http.MethodGet, authorize, cookie); got.StatusCode != http.StatusNotFound {
		t.Fatalf("a cookie of an earlier start: %d", got.StatusCode)
	}
	// The owner stops it from the service's page.
	if code, _ := d.asOwner(http.MethodDelete, "/api/web-units/"+d.unit+"/previews/"+id); code != http.StatusNoContent {
		t.Fatalf("%d", code)
	}
	if status = d.answered(map[string]any{"action": "status", "service_id": id}); status["state"] != "inactive" {
		t.Fatalf("%v", status)
	}
	if code, _ := d.asOwner(http.MethodDelete, "/api/web-units/"+d.unit+"/previews/wp_00000000000000000000000000000000"); code != http.StatusNotFound {
		t.Fatalf("%d", code)
	}
}

// Where nobody verified that the native browser reaches the gateway, the Agent
// is given no address to guess from.
func TestAnAgentPreviewWithoutAVerifiedBrowserRoute(t *testing.T) {
	d := newPreviewDesk(t, "")
	d.changed("package main // previewed\n")
	started := d.answered(map[string]any{"action": "preview", "operation_id": "pv1", "project_root": "copy", "wait_seconds": 30})
	if browser, told := started["browser_url"]; !told || browser != nil || started["state"] != "ready" {
		t.Fatalf("%v", started)
	}
	if opened := d.answered(map[string]any{"action": "open", "service_id": started["preview_id"], "operation_id": "pv2"}); opened["browser_url"] != nil {
		t.Fatalf("%v", opened)
	}
}

// A share of a conversation never carries the way into a preview.
func TestSharedAnswersLeaveOutPreviewTickets(t *testing.T) {
	const id = "wp_0123456789abcdef0123456789abcdef"
	s := &Server{agentPreviewKey: []byte("0123456789abcdef0123456789abcdef")}
	url := "http://192.168.1.10:19770" + agentPreviewPath + id + "/enter?k=" + s.agentPreviewTicket(id, 2, "agent-1", time.Now())
	raw, _ := json.Marshal(map[string]any{"browser_url": url})
	for _, text := range []string{url, string(raw), "open " + url + " now"} {
		clean := redactAgentPreviewEntries(text)
		if strings.Contains(clean, "k=") || strings.Contains(clean, agentPreviewMark) || !strings.Contains(clean, agentPreviewPath+id+"/enter") {
			t.Fatalf("%q", clean)
		}
	}
}

func TestAgentPreviewTicketsLetInOnePreviewForAWhile(t *testing.T) {
	const id, other = "wp_11111111111111111111111111111111", "wp_22222222222222222222222222222222"
	s := &Server{agentPreviewKey: []byte("0123456789abcdef0123456789abcdef")}
	now := time.Now()
	ticket := s.agentPreviewTicket(id, 3, "agent-1", now)
	grant, ok := s.readAgentPreviewTicket(ticket, id, now.Add(time.Minute))
	if !ok || grant != (agentPreviewGrant{Preview: id, Epoch: 3, Agent: "agent-1", Expires: now.Add(agentPreviewTTL).UnixMilli()}) {
		t.Fatal(grant, ok)
	}
	restarted := &Server{agentPreviewKey: []byte("another key of the same length!!")}
	payload, sig, _ := strings.Cut(strings.TrimPrefix(ticket, agentPreviewMark), ".")
	data, _ := json.Marshal(agentPreviewGrant{Preview: id, Epoch: 4, Agent: "agent-1", Expires: grant.Expires})
	for name, try := range map[string]func() bool{
		"expired": func() bool { _, ok := s.readAgentPreviewTicket(ticket, id, now.Add(agentPreviewTTL)); return ok },
		"other":   func() bool { _, ok := s.readAgentPreviewTicket(ticket, other, now); return ok },
		"restart": func() bool { _, ok := restarted.readAgentPreviewTicket(ticket, id, now); return ok },
		"unmarked": func() bool {
			_, ok := s.readAgentPreviewTicket(strings.TrimPrefix(ticket, agentPreviewMark), id, now)
			return ok
		},
		"another body": func() bool {
			_, ok := s.readAgentPreviewTicket(agentPreviewMark+base64.RawURLEncoding.EncodeToString(data)+"."+sig, id, now)
			return ok
		},
		"unsigned": func() bool { _, ok := s.readAgentPreviewTicket(agentPreviewMark+payload, id, now); return ok },
		"long":     func() bool { _, ok := s.readAgentPreviewTicket(ticket+strings.Repeat("A", 1024), id, now); return ok },
		"empty":    func() bool { _, ok := s.readAgentPreviewTicket("", id, now); return ok },
		"from later": func() bool {
			late := s.agentPreviewTicket(id, 3, "agent-1", now.Add(time.Hour))
			_, ok := s.readAgentPreviewTicket(late, id, now)
			return ok
		},
	} {
		if try() {
			t.Errorf("%s: let in", name)
		}
	}
	for name, ticket := range map[string]string{"no agent": s.agentPreviewTicket(id, 3, "", now), "no preview": s.agentPreviewTicket("wp_x", 3, "agent-1", now), "no key": (&Server{}).agentPreviewTicket(id, 3, "agent-1", now)} {
		if ticket != "" {
			t.Errorf("%s: a ticket was made", name)
		}
	}
}
