package web

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	cu "github.com/yosukeno/pogo/computeruse"
	"github.com/yosukeno/pogo/computeruse/protocol"
	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/tools"
	"nhooyr.io/websocket"
)

// A real gateway on an ephemeral loopback listener. Only the model and the
// Windows-side UI are simulated. All prompts, identities and controls are fake.
type computerLab struct {
	t                       *testing.T
	ctx                     context.Context
	cu                      *cu.Service
	roots                   *x509.CertPool
	ws                      *websocket.Conn
	transport               *http.Client
	principal, device, conn string
}

func checkComputer(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func newComputerLab(t *testing.T) *computerLab {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "gateway")
	s, err := cu.Listen("127.0.0.1:0", "", dir)
	checkComputer(t, err)
	t.Cleanup(func() { checkComputer(t, s.Close()) })
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	t.Cleanup(cancel)
	// Pin only this temporary listener. No production certificate store.
	var material struct{ Server []byte }
	raw, err := os.ReadFile(filepath.Join(dir, "identity.json"))
	checkComputer(t, err)
	checkComputer(t, json.Unmarshal(raw, &material))
	cert, err := x509.ParseCertificate(material.Server)
	checkComputer(t, err)
	if s.Pin != cu.Fingerprint(cert) {
		t.Fatal("unexpected gateway fingerprint")
	}
	roots := x509.NewCertPool()
	roots.AddCert(cert)
	return &computerLab{t: t, ctx: ctx, cu: s, roots: roots}
}

func (d *computerLab) enable(c *Config) { c.Computers = d.cu }

func (d *computerLab) client(cert ...tls.Certificate) *http.Client {
	c := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: d.roots, Certificates: cert, MinVersion: tls.VersionTLS13}}}
	d.t.Cleanup(c.CloseIdleConnections)
	return c
}

func computerRead(t *testing.T, resp *http.Response, want int, out any) {
	t.Helper()
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	checkComputer(t, err)
	if resp.StatusCode != want {
		t.Fatalf("%s %s: got %d, want %d (%s)", resp.Request.Method, resp.Request.URL.Path, resp.StatusCode, want, raw)
	}
	if out != nil {
		checkComputer(t, json.Unmarshal(raw, out))
	}
}

func (d *computerLab) connect(h *harness) { d.connectVersion(h, "fixture") }

func (d *computerLab) connectVersion(h *harness, version string) {
	d.t.Helper()
	t := d.t
	var catalog struct {
		Enabled  bool
		Endpoint string
		Pin      string `json:"server_fingerprint"`
	}
	computerRead(t, h.do("GET", "/api/computers", ""), 200, &catalog)
	if !catalog.Enabled || catalog.Pin != d.cu.Pin || catalog.Endpoint != d.cu.Endpoint {
		t.Fatal("incomplete device catalog")
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	checkComputer(t, err)
	csr, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{Subject: pkix.Name{CommonName: "Pogo Windows"}}, key)
	checkComputer(t, err)
	setup := d.client()
	post := func(route, secret string, data any, out any) {
		t.Helper()
		req, e := http.NewRequestWithContext(d.ctx, "POST", catalog.Endpoint+"/device-enroll/v1/"+route, strings.NewReader(studioBody(data)))
		checkComputer(t, e)
		if secret != "" {
			req.Header.Set("Authorization", "Bearer "+secret)
		}
		req.Header.Set("Content-Type", "application/json")
		res, e := setup.Do(req)
		checkComputer(t, e)
		computerRead(t, res, 200, out)
	}
	var p struct {
		ID          string `json:"request_id"`
		Code        string `json:"user_code"`
		Secret      string `json:"poll_secret"`
		Fingerprint string
	}
	post("requests", "", map[string]any{"name": "Pogo Windows", "csr": csr}, &p)
	approval := studioBody(map[string]any{"alias": "Lab PC", "user_code": p.Code, "fingerprint": p.Fingerprint})
	h.post("/api/computers/pairings/approve", approval, 200)
	h.post("/api/computers/pairings/approve", approval, 400)
	var owner struct{ State, Account, Principal, Challenge string }
	post("poll", p.Secret, map[string]string{"request_id": p.ID}, &owner)
	if owner.State != "approved" || owner.Principal == "" || owner.Account == "" {
		t.Fatal("Windows client requires both a display account and an account instance")
	}
	digest := sha256.Sum256([]byte(owner.Challenge))
	signature, err := ecdsa.SignASN1(rand.Reader, key, digest[:])
	checkComputer(t, err)
	var registration struct {
		Device, Principal string
		Certificate       []byte
	}
	post("confirm", p.Secret, map[string]any{"request_id": p.ID, "signature": signature}, &registration)
	if registration.Principal != owner.Principal {
		t.Fatal("identity changed during enrollment")
	}
	d.device, d.principal = registration.Device, owner.Principal
	peer := d.client(tls.Certificate{Certificate: [][]byte{registration.Certificate}, PrivateKey: key})
	d.transport = peer
	route := cu.ConnectPath
	if cu.SupportsDesktop(version) {
		route = cu.ManagementPath
	}
	d.channel(route, version, protocol.NewID())
	waitFor(t, 3*time.Second, func() bool {
		list, e := d.cu.List(d.principal)
		return e == nil && len(list) == 1 && list[0].State == "ready"
	})
}

func (d *computerLab) connectV4(h *harness) { d.connectVersion(h, "pogo-win/4") }
func (d *computerLab) openControl() {
	d.t.Helper()
	q := d.read("control.open")
	d.channel(cu.ConnectPath, "pogo-win/4", q.ID)
}
func (d *computerLab) channel(route, version, login string) {
	t := d.t
	t.Helper()
	d.conn = ""
	caps := []string{"tree", "set_value", "image", "point"}
	if cu.SupportsDesktop(version) {
		caps = []string{"tree", "invoke", "set_value", "image", "point"}
	}
	ws, _, err := websocket.Dial(d.ctx, "wss://"+strings.TrimPrefix(d.cu.Endpoint, "https://")+route, &websocket.DialOptions{HTTPClient: d.transport, Subprotocols: []string{protocol.Subprotocol}})
	checkComputer(t, err)
	d.ws = ws
	t.Cleanup(func() { ws.CloseNow() })
	hello := protocol.Message{Type: "hello", ID: protocol.NewID(), Device: d.device, Login: login, ClientVersion: version, Capabilities: caps, State: "ready"}
	d.send(hello)
	welcome := d.read("welcome")
	if welcome.ReplyTo != hello.ID {
		t.Fatal("invalid handshake")
	}
	d.conn = welcome.Conn
}

func (d *computerLab) send(m protocol.Message) {
	d.t.Helper()
	wire, err := protocol.Encode(m)
	checkComputer(d.t, err)
	checkComputer(d.t, d.ws.Write(d.ctx, websocket.MessageText, wire))
}
func computerReply(m protocol.Message, kind string) protocol.Message {
	return protocol.Message{Type: kind, ID: protocol.NewID(), Conn: m.Conn, ReplyTo: m.ID, Lease: m.Lease, Fence: m.Fence, ActionID: m.ActionID}
}

func (d *computerLab) read(kind string) protocol.Message {
	d.t.Helper()
	for {
		frame, raw, err := d.ws.Read(d.ctx)
		checkComputer(d.t, err)
		m, err := protocol.Decode(raw)
		checkComputer(d.t, err)
		if frame != websocket.MessageText || d.conn != "" && m.Conn != d.conn {
			d.t.Fatal("misbound frame")
		}
		if m.Type == "lease.renew" {
			d.send(computerReply(m, "lease.renewed"))
			continue
		}
		if m.Type != kind {
			d.t.Fatalf("expected %s, got %s", kind, m.Type)
		}
		return m
	}
}

func computerSession(t *testing.T, h *harness) (studioAgent, string) {
	t.Helper()
	a := postStudioAgent(t, h, studioAgentCapsBody("Windows PC", "ready", map[string]any{"tools": []string{tools.ComputerName}}), 201)
	return a, startStudioConversation(t, h, a.ID)
}

func (d *computerLab) selectPC(h *harness, sid string, control bool) string {
	d.t.Helper()
	var out struct {
		Ticket  string
		Expires int `json:"expires_in"`
	}
	computerRead(d.t, h.do("POST", "/api/sessions/"+sid+"/computer-selection", studioBody(map[string]any{"device": d.device, "control": control, "visual": false})), 200, &out)
	if out.Ticket == "" || out.Expires != 120 {
		d.t.Fatal("selection missing one-use ticket or expiry")
	}
	return out.Ticket
}

func computerMessage(t *testing.T, h *harness, sid, ticket string, status int) string {
	t.Helper()
	return computerPromptMessage(t, h, sid, ticket, status, "Check the fixture")
}
func computerPromptMessage(t *testing.T, h *harness, sid, ticket string, status int, prompt string) string {
	t.Helper()
	req, err := http.NewRequest("POST", h.srv.URL+"/api/sessions/"+sid+"/messages", strings.NewReader(studioBody(map[string]string{"prompt": prompt})))
	checkComputer(t, err)
	req.Header.Set("Authorization", "Bearer "+h.token)
	req.Header.Set("Content-Type", "application/json")
	if ticket != "" {
		req.Header.Set("X-Pogo-Computer", ticket)
	}
	resp, err := h.srv.Client().Do(req)
	checkComputer(t, err)
	if status != 202 {
		computerRead(t, resp, status, nil)
		return ""
	}
	var run struct {
		ID string `json:"run_id"`
	}
	computerRead(t, resp, status, &run)
	if run.ID == "" {
		t.Fatal("missing run ID")
	}
	return run.ID
}

func (d *computerLab) presence(h *harness, sid, ticket, endpoint string) string {
	d.t.Helper()
	var state struct{ State, Device string }
	computerRead(d.t, h.do("POST", "/api/sessions/"+sid+"/computer-"+endpoint, studioBody(map[string]any{"ticket": ticket})), 200, &state)
	if state.Device != d.device {
		d.t.Fatal("presence routed to a different machine")
	}
	return state.State
}

func (d *computerLab) grant(a studioAgent, sid string, capabilities ...string) {
	d.t.Helper()
	q := d.read("lease.request")
	if q.Principal != d.principal || q.Agent != a.ID || q.Session != sid || q.Mode != "local_confirm" || !slices.Equal(q.Capabilities, capabilities) {
		d.t.Fatalf("incorrect lease scope or permissions: %+v", q.Capabilities)
	}
	r := computerReply(q, "lease.granted")
	r.Capabilities, r.TTLMS, r.Window = q.Capabilities, q.TTLMS, "window"
	d.send(r)
}

func TestComputerOneRunAndPrivacy(t *testing.T) {
	d := newComputerLab(t)
	observe := toolTurn("computer", `{"action":"observe"}`)
	act := toolTurn("computer", `{"action":"act","observation":"obs1","op":{"kind":"set_value","ref":"r1","text":"private-edit-123"}}`)
	act.Message.Content[0].ID = "call_edit"
	h, cap := newStudioHarness(t, []llm.Response{observe, act, textTurn("done"), textTurn("next")}, d.enable)
	d.connect(h)
	a, sid := computerSession(t, h)
	ticket := d.selectPC(h, sid, true)
	if d.presence(h, sid, ticket, "presence") != "pending" {
		t.Fatal("selection started a lease without a message")
	}
	computerMessage(t, h, sid, ticket, 202)
	d.grant(a, sid, "tree", "set_value")
	q := d.read("observe")
	if q.Mode != "semantic" || q.Window != "window" {
		t.Fatal("unexpected visual or cross-window request")
	}
	if d.presence(h, sid, ticket, "presence") != "active" {
		t.Fatal("grant was not reflected in presence")
	}
	computerMessage(t, h, sid, ticket, 403)
	r := computerReply(q, "observed")
	r.Window, r.Observation, r.ValidMS = q.Window, "obs1", 10000
	r.Nodes = []protocol.Node{{Ref: "r1", Name: "private-window-123", Role: "Edit", Actions: []string{"set_value"}}}
	d.send(r)
	call := d.read("act")
	if call.Observation != "obs1" || call.Op == nil || call.Op.Text != "private-edit-123" {
		t.Fatal("private input not delivered to the selected window")
	}
	d.send(computerReply(call, "accepted"))
	done := computerReply(call, "result")
	done.Status, done.Evidence = "verified", "ui_state"
	d.send(done)
	d.send(computerReply(d.read("stop"), "stopped"))
	s := h.session(sid)
	waitFor(t, 3*time.Second, func() bool { return !s.Active() && d.presence(h, sid, ticket, "presence") == "stopped" })
	computerMessage(t, h, sid, ticket, 403)
	computerMessage(t, h, sid, "", 202)
	waitFor(t, 3*time.Second, func() bool { return !s.Active() })
	all := cap.toolSchemas()
	_, _, history, _ := cap.snapshot()
	if len(all) != 4 || !strings.Contains(studioBody(history[1]), "private-window-123") {
		t.Fatal("model did not receive scoped observation")
	}
	for _, names := range all[:3] {
		if !slices.Equal(names, []string{tools.ComputerName}) {
			t.Fatalf("computer run schema not isolated: %v", names)
		}
	}
	if slices.Contains(all[3], tools.ComputerName) {
		t.Fatal("next ordinary run inherited computer tool")
	}
	raw, err := os.ReadFile(s.store.Path())
	checkComputer(t, err)
	for _, v := range []string{string(raw), studioBody(s.Hub().Snapshot()), studioBody(history[3])} {
		for _, forbidden := range []string{"private-window-123", "private-edit-123", ticket} {
			if strings.Contains(v, forbidden) {
				t.Fatalf("private data persisted or reached a later run: %s", forbidden)
			}
		}
	}
}

func TestComputerNoTicketCannotInvoke(t *testing.T) {
	d := newComputerLab(t)
	h, cap := newStudioHarness(t, []llm.Response{
		toolTurn("computer", `{"action":"observe"}`), textTurn("done"),
	}, d.enable)
	d.connect(h)
	_, sid := computerSession(t, h)
	ticket := d.selectPC(h, sid, false)
	computerMessage(t, h, sid, "wrong_ticket", 404)
	computerMessage(t, h, sid, "", 202)
	s := h.session(sid)
	waitFor(t, 3*time.Second, func() bool { return !s.Active() })
	_, _, history, _ := cap.snapshot()
	if len(history) != 2 || !strings.Contains(studioBody(history[1]), "unavailable") {
		t.Fatal("forced computer tool call did not reach the denial boundary")
	}
	for _, names := range cap.toolSchemas() {
		if slices.Contains(names, tools.ComputerName) {
			t.Fatal("unselected tool exposed to model")
		}
	}
	if d.presence(h, sid, ticket, "presence") != "stopped" {
		t.Fatal("ordinary message left a reusable pending selection")
	}
	computerMessage(t, h, sid, ticket, 403)
}

func TestComputerLatestSelectionWins(t *testing.T) {
	d := newComputerLab(t)
	h, _ := newStudioHarness(t, []llm.Response{textTurn("done")}, d.enable)
	d.connect(h)
	a, sid := computerSession(t, h)
	other := startStudioConversation(t, h, a.ID)
	separate := d.selectPC(h, other, false)
	first := d.selectPC(h, sid, true)
	sess := h.session(sid)
	sess.mu.Lock()
	stale := sess.pendingComputer
	sess.mu.Unlock()
	if stale == nil || stale.ticket != first {
		t.Fatal("selection was not bound to the session")
	}

	// Simulate several tabs changing the selected scope. Every successful
	// response has a different ticket, but only one may still be redeemable.
	const tabs = 12
	responses := make(chan *http.Response, tabs)
	for range tabs {
		req, err := http.NewRequestWithContext(d.ctx, "POST", h.srv.URL+"/api/sessions/"+sid+"/computer-selection",
			strings.NewReader(studioBody(map[string]any{"device": d.device, "control": false})))
		checkComputer(t, err)
		req.Header.Set("Authorization", "Bearer "+h.token)
		go func() {
			resp, err := h.srv.Client().Do(req)
			if err != nil {
				t.Errorf("concurrent selection: %v", err)
			}
			responses <- resp
		}()
	}
	tickets := make(map[string]bool)
	for range tabs {
		res := <-responses
		if res == nil {
			continue
		}
		var v struct{ Ticket string }
		computerRead(t, res, 200, &v)
		tickets[v.Ticket] = true
	}
	if len(tickets) != tabs || stale.ctx.Err() == nil || stale.consume(sess) {
		t.Fatal("superseded selection survived concurrent replacement")
	}
	sess.mu.Lock()
	last := sess.pendingComputer
	sess.mu.Unlock()
	if last == nil || !tickets[last.ticket] || last.control {
		t.Fatal("latest selection not retained or old permissions reused")
	}
	count := 0
	last.server.computerTasks.Range(func(_, v any) bool {
		if v.(*computerTask).sess == sess {
			count++
		}
		return true
	})
	if count != 1 {
		t.Fatalf("kept %d pending tickets in one session", count)
	}
	computerMessage(t, h, sid, first, 404)
	h.post("/api/sessions/"+sid+"/messages", `{"prompt":""}`, 400)
	if d.presence(h, sid, last.ticket, "presence") != "pending" {
		t.Fatal("rejected message changed the latest selection")
	}
	computerMessage(t, h, sid, last.ticket, 202)
	waitFor(t, 3*time.Second, func() bool { return !sess.Active() })
	computerMessage(t, h, sid, last.ticket, 403)
	if d.presence(h, other, separate, "presence") != "pending" {
		t.Fatal("selection in a different session was invalidated")
	}
}

func TestComputerSelectionBoundary(t *testing.T) {
	d := newComputerLab(t)
	h, _ := newStudioHarness(t, []llm.Response{textTurn("ordinary")}, d.enable)
	d.connect(h)
	a, sid := computerSession(t, h)
	another := startStudioConversation(t, h, a.ID)
	ordinary := createStudioAgent(t, h, "Unselected", "", "ready")
	disabled := startStudioConversation(t, h, ordinary.ID)
	selectBody := studioBody(map[string]any{"device": d.device})
	choose := func(id string) string { return "/api/sessions/" + id + "/computer-selection" }
	h.post(choose(disabled), selectBody, 403)
	h.post(choose(sid), studioBody(map[string]any{"device": d.device, "visual": true}), 403) // text-only model
	h.post(choose(sid), `{"device":"unknown"}`, 409)
	h.post(choose(sid), `{}`, 400)
	ticket := d.selectPC(h, sid, false)
	computerMessage(t, h, another, ticket, 404)
	h.post("/api/sessions/"+another+"/computer-stop", studioBody(map[string]string{"ticket": ticket}), 404)
	if d.presence(h, sid, ticket, "presence") != "pending" {
		t.Fatal("foreign session changed ticket")
	}
	h.session(sid).SetPolicy(ModePlan, 0)
	h.post(choose(sid), selectBody, 403)
	computerMessage(t, h, sid, ticket, 403)
	if d.presence(h, sid, ticket, "presence") != "stopped" {
		t.Fatal("withdrawn grant not stopped")
	}
	h.session(sid).SetPolicy(ModeStandard, 0)
	expired := d.selectPC(h, sid, false)
	h.post("/api/logout", "", 200)
	if d.presence(h, sid, expired, "presence") != "stopped" {
		t.Fatal("logout retained selection")
	}
	computerMessage(t, h, sid, expired, 403)
}

func TestComputerMultiuserIsolationAndRevocation(t *testing.T) {
	d := newComputerLab(t)
	mu := newMultiuserHarness(t, scriptedTurns(textTurn("ordinary")), d.enable)
	mu.psrv.auth.mu.Lock()
	mu.psrv.auth.path = filepath.Join(t.TempDir(), "users.json")
	mu.psrv.auth.mu.Unlock()
	as := func(token string) *harness { return &harness{t: t, token: token, mgr: mu.mgr, srv: mu.srv} }
	alice, bob := as(aliceToken), as(bobToken)
	d.connect(alice)
	a, sid := computerSession(t, alice)
	_, otherSID := computerSession(t, bob)
	foreignAgentSID := startStudioConversation(t, bob, a.ID)
	var other struct{ Devices []cu.Item }
	computerRead(t, bob.do("GET", "/api/computers", ""), 200, &other)
	if len(other.Devices) != 0 {
		t.Fatal("another account can enumerate the PC")
	}
	body := studioBody(map[string]string{"device": d.device})
	bob.post("/api/sessions/"+otherSID+"/computer-selection", body, 409)
	bob.post("/api/sessions/"+foreignAgentSID+"/computer-selection", body, 403)
	ticket := d.selectPC(alice, sid, false)
	computerMessage(t, bob, otherSID, ticket, 404)
	bob.post("/api/sessions/"+sid+"/computer-presence", studioBody(map[string]string{"ticket": ticket}), 404)
	computerRead(t, bob.do("DELETE", "/api/computers/"+d.device, ""), 404, nil)
	if d.presence(alice, sid, ticket, "presence") != "pending" {
		t.Fatal("other account revoked selection")
	}
	computerRead(t, alice.do("DELETE", "/api/computers/"+d.device, ""), 200, nil)
	computerMessage(t, alice, sid, ticket, 403)
	if d.presence(alice, sid, ticket, "presence") != "stopped" {
		t.Fatal("device removal retained ticket")
	}
	alice.post("/api/sessions/"+sid+"/computer-selection", body, 409)
}

func TestComputerStopConfirmsOnlyAfterNodeAck(t *testing.T) {
	d := newComputerLab(t)
	unblock := make(chan struct{})
	waiting := make(chan struct{})
	h := newHarness(t, func(n int) (llm.Response, error) {
		if n == 1 {
			return toolTurn("computer", `{"action":"observe"}`), nil
		}
		if n == 2 {
			close(waiting)
			select {
			case <-unblock:
			case <-d.ctx.Done():
			}
		}
		return textTurn("done"), nil
	}, d.enable)
	defer close(unblock)
	d.connect(h)
	a, sid := computerSession(t, h)
	ticket := d.selectPC(h, sid, false)
	computerMessage(t, h, sid, ticket, 202)
	d.grant(a, sid, "tree")
	q := d.read("observe")
	r := computerReply(q, "observed")
	r.Window, r.Observation, r.ValidMS = q.Window, "readonly", 10000
	d.send(r)
	select {
	case <-waiting:
	case <-d.ctx.Done():
		t.Fatal("model not resumed after observe")
	}
	if d.presence(h, sid, ticket, "stop") != "stopping" {
		t.Fatal("stop reported completion before PC response")
	}
	stop := d.read("stop")
	if stop.Lease != q.Lease || stop.Fence != q.Fence || d.presence(h, sid, ticket, "stop") != "stopping" {
		t.Fatal("stop did not target the active lease")
	}
	d.send(computerReply(stop, "stopped"))
	waitFor(t, 3*time.Second, func() bool { return d.presence(h, sid, ticket, "presence") == "stopped" })
}

func TestComputerDisabledAndLocalGate(t *testing.T) {
	h, _ := newStudioHarness(t, nil)
	var listing struct {
		Enabled bool
		Devices []cu.Item
	}
	computerRead(t, h.do("GET", "/api/computers", ""), 200, &listing)
	if listing.Enabled || listing.Devices == nil || len(listing.Devices) != 0 {
		t.Fatal("disabled service exposed device UI")
	}
	h.post("/api/computers/pairings/approve", `{}`, 404)
	d := newComputerLab(t)
	h, _ = newStudioHarness(t, nil, d.enable)
	computerRead(t, h.get("/api/computers"), 401, nil)
	computerRead(t, h.do("GET", "/api/computers?token="+h.token, ""), 404, nil)
	req, err := http.NewRequestWithContext(d.ctx, "GET", h.srv.URL+"/api/computers", nil)
	checkComputer(t, err)
	req.Host = "untrusted.invalid"
	req.Header.Set("Authorization", "Bearer "+h.token)
	req.Header.Set("X-Forwarded-Proto", "https")
	res, err := h.srv.Client().Do(req)
	checkComputer(t, err)
	computerRead(t, res, 200, &listing)
	if listing.Enabled {
		t.Fatal("plain HTTP accepted forged forwarding metadata")
	}
}

func TestComputerPrivateRequestRevokedBeforeRetry(t *testing.T) {
	d := newComputerLab(t)
	h, _ := newStudioHarness(t, nil, d.enable)
	d.connect(h)
	_, sid := computerSession(t, h)
	ticket := d.selectPC(h, sid, false)
	s := h.session(sid)
	s.mu.Lock()
	task := s.pendingComputer
	s.mu.Unlock()
	task.mu.Lock()
	task.data, task.marker, task.callID = "untrusted-private", "safe-marker", "tool-id"
	task.mu.Unlock()
	msgs := []llm.Message{{Role: llm.RoleUser, Content: []llm.Block{{Type: llm.BlockToolResult, ToolUseID: "tool-id", Text: "safe-marker"}}}}
	ctx, sent, done := task.ComputerPrompt(t.Context(), msgs)
	defer done()
	if !strings.Contains(sent[0].Content[0].Text, "untrusted-private") || msgs[0].Content[0].Text != "safe-marker" {
		t.Fatal("private expansion must be scoped to model request")
	}
	d.presence(h, sid, ticket, "stop")
	select {
	case <-ctx.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("stop left private request active")
	}
	next, after, cancel := task.ComputerPrompt(t.Context(), msgs)
	defer cancel()
	if next.Err() != nil || after[0].Content[0].Text != "safe-marker" {
		t.Fatal("release must only allow a safe summary")
	}
}

func TestComputerHostLoopbackNAT(t *testing.T) {
	const host = "127.0.0.1:19771"
	const peer = "172.21.0.1"
	for _, tc := range []struct {
		host, addr, key, value string
		want                   bool
	}{
		{host, peer, "Origin", "http://" + host, true},
		{host, "172.21.0.2", "", "", false},
		{"127.0.0.1:19770", peer, "", "", false},
		{host, peer, "X-Forwarded-For", "127.0.0.1", false},
		{host, peer, "Sec-Fetch-Site", "cross-site", false},
		{host, peer, "Origin", "http://example.invalid", false},
	} {
		r, _ := http.NewRequest("GET", "http://"+tc.host+"/api/computers", nil)
		if tc.key != "" {
			r.Header.Set(tc.key, tc.value)
		}
		if localComputerMapping(r, tc.addr, peer, host) != tc.want {
			t.Fatal(tc)
		}
		if localComputerMapping(r, tc.addr, "", "") {
			t.Fatal("implicit forwarding is not allowed")
		}
	}
}

func TestComputerSingleFill(t *testing.T) {
	d := newComputerLab(t)
	first := toolTurn("computer", `{"action":"fill","anchor":"Check","field":"the","text":"fixture"}`)
	again := toolTurn("computer", `{"action":"fill","anchor":"Check","field":"the","text":"fixture"}`)
	again.Message.Content[0].ID = "another"
	h, cap := newStudioHarness(t, []llm.Response{first, again, textTurn("ok")}, d.enable)
	d.connect(h)
	a, sid := computerSession(t, h)
	ticket := d.selectPC(h, sid, true)
	computerMessage(t, h, sid, ticket, 202)
	d.grant(a, sid, "tree", "set_value")
	q := d.read("observe")
	if q.Mode != "semantic" {
		t.Fatal("fill requested image")
	}
	r := computerReply(q, "observed")
	r.Window, r.Observation, r.ValidMS = q.Window, "o1", 10000
	r.Nodes = []protocol.Node{{Ref: "heading", Role: "Text", Name: "Check", Actions: []string{}}, {Ref: "r", Role: "Edit", Name: "the", Actions: []string{"set_value"}}}
	d.send(r)
	c := d.read("act")
	if c.Op == nil || c.Op.Kind != "set_value" || c.Op.Ref != "r" || c.Op.Text != "fixture" || c.Observation != "o1" {
		t.Fatal("wrong operation")
	}
	d.send(computerReply(c, "accepted"))
	ans := computerReply(c, "result")
	ans.Status, ans.Evidence = "verified", "ui_state"
	d.send(ans)
	d.send(computerReply(d.read("stop"), "stopped"))
	waitFor(t, 3*time.Second, func() bool { return !h.session(sid).Active() && d.presence(h, sid, ticket, "presence") == "stopped" })
	_, _, hists, _ := cap.snapshot()
	if len(hists) != 3 || !strings.Contains(studioBody(hists[1]), "Fill verified") || strings.Contains(studioBody(hists[1]), "heading") {
		t.Fatal("expected verified readback without controls")
	}
}

func TestComputerFillRequiresExactMatch(t *testing.T) {
	req := tools.ComputerRequest{Action: "fill", Anchor: "标题表单", Field: "主题", Text: "新值"}
	label := protocol.Node{Role: "Text", Ref: "a", Name: req.Anchor}
	field := protocol.Node{Role: "Edit", Ref: "e", Name: req.Field, Actions: []string{"set_value"}}
	for _, test := range []struct {
		nodes []protocol.Node
		ok    bool
	}{
		{[]protocol.Node{label, field}, true}, {[]protocol.Node{field}, false}, {[]protocol.Node{label, field, field}, false},
		{[]protocol.Node{label, label, field}, false}, {[]protocol.Node{label, {Role: "Edit", Name: req.Field, Ref: "e"}}, false},
		{[]protocol.Node{label, {Role: "Edit", Name: req.Field + " ", Ref: "e", Actions: field.Actions}}, false},
		{[]protocol.Node{label, {Role: "Button", Name: req.Field, Ref: "e", Actions: field.Actions}}, false},
	} {
		o := cu.Observation{ID: "o", Nodes: test.nodes}
		if _, ok := fillRef(o, req); ok != test.ok {
			t.Fatalf("wrong match: %+v", test)
		}
		o.Truncated = true
		if _, ok := fillRef(o, req); ok {
			t.Fatal("truncated form")
		}
	}
	if explicitFill("标题表单 主题", req) || !explicitFill("标题表单 主题 新值", req) {
		t.Fatal("explicit parameters required")
	}
}
