package computeruse

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yosukeno/pogo/computeruse/protocol"
	"nhooyr.io/websocket"
)

func TestAwesomeDiveDiscovery(t *testing.T) {
	h := newServiceLab(t)
	want := `{"protocol":"awesomedive","versions":["awesomedive.v1"],"server":"Pogo","capabilities":["pairing","management","control","frames","preview","dive_display"]}`
	check := func(h *serviceLab, body string) {
		t.Helper()
		resp, err := h.web.Get(h.Endpoint + "/.well-known/awesomedive")
		checkLab(t, err)
		defer resp.Body.Close()
		data, err := io.ReadAll(resp.Body)
		checkLab(t, err)
		if resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "application/json" ||
			resp.Header.Get("Cache-Control") != "no-store" || string(data) != body {
			t.Fatalf("bad manifest %d: %s", resp.StatusCode, data)
		}
	}
	check(h, want)
	// Enrollment and discovery belong to the device listener only. Mounting a
	// bare WSS Gateway must not expose any new unauthenticated endpoint.
	w := httptest.NewRecorder()
	h.Gateway.ServeHTTP(w, httptest.NewRequest(http.MethodGet, h.Endpoint+DiscoveryPath, nil))
	if w.Code != http.StatusNotFound {
		t.Fatal("bare gateway exposed discovery")
	}
	for _, tc := range []struct {
		path, method, header string
		want                 int
	}{
		{DiscoveryPath, "POST", "", 405},
		{DiscoveryPath + "?redirect=example.org", "GET", "", 400},
		{DiscoveryPath, "GET", "Origin", 400},
		{DiscoveryPath, "GET", "Cookie", 400},
		{DiscoveryPath, "GET", "Authorization", 400},
		{DiscoveryPath, "GET", "X-Forwarded-Client-Cert", 400},
	} {
		req, err := http.NewRequestWithContext(h.ctx, tc.method, h.Endpoint+tc.path, nil)
		checkLab(t, err)
		if tc.header != "" {
			req.Header.Set(tc.header, "untrusted")
		}
		res, err := h.web.Do(req)
		checkLab(t, err)
		res.Body.Close()
		if res.StatusCode != tc.want {
			t.Fatalf("discovery %v got %d", tc, res.StatusCode)
		}
	}
	for _, name := range []string{"", " ", " user", "user ", "a\x00", "a\u202eb", "\xff", strings.Repeat("名", 65)} {
		if _, err := DiscoveryHandler(name); err == nil {
			t.Errorf("accepted name %q", name)
		}
	}
	const name = "测试服务"
	s, err := ListenWithServerName("127.0.0.1:0", "", filepath.Join(t.TempDir(), "standalone"), name)
	checkLab(t, err)
	t.Cleanup(func() { checkLab(t, s.Close()) })
	other := &serviceLab{Service: s, t: t, ctx: h.ctx}
	other.web = other.client()
	check(other, strings.Replace(want, "Pogo", name, 1))
}

func TestAwesomeDiveUpgradeRestrictions(t *testing.T) {
	h := newServiceLab(t)
	id, client := h.issue()
	forbidden := func(c *http.Client, path string, tokens ...string) {
		t.Helper()
		ws, response, err := websocket.Dial(h.ctx, "wss://"+strings.TrimPrefix(h.Endpoint, "https://")+path,
			&websocket.DialOptions{HTTPClient: c, Subprotocols: tokens})
		if err == nil {
			_ = ws.CloseNow()
			t.Fatal("unexpected upgrade", path, tokens)
		}
		if response == nil || response.StatusCode != http.StatusForbidden {
			t.Fatal("expected denial at authentication", path, tokens, err)
		}
	}
	for _, path := range []string{ManagementPath, ConnectPath, PreviewPath} {
		forbidden(h.web, path, AwesomeDiveSubprotocol)
		forbidden(client, path)
		forbidden(client, path, "awesomedive.v2")
		forbidden(client, path, "AwesomeDive.v1")
		forbidden(client, path, AwesomeDiveSubprotocol, protocol.Subprotocol)
	}
	// A duplicate header is distinct from a comma-separated token list.
	hdr := make(http.Header)
	hdr.Add("Sec-WebSocket-Protocol", AwesomeDiveSubprotocol)
	hdr.Add("Sec-WebSocket-Protocol", AwesomeDiveSubprotocol)
	if deviceSubprotocol(hdr) != "" {
		t.Fatal("accepted duplicate offer")
	}
	checkLab(t, h.Revoke("owner", id))
	forbidden(client, ManagementPath, AwesomeDiveSubprotocol)
}

// A challenge is bound to the management socket's certificate AND wire
// selection. Rejection on either side must leave it available to the owner.
func TestAwesomeDiveWireCompatibility(t *testing.T) {
	for _, wire := range []string{AwesomeDiveSubprotocol, protocol.Subprotocol} {
		t.Run(wire, func(t *testing.T) {
			r := newRealtimeLabOnWire(t, "pogo-win/20", wire)
			other := *r
			other.wire = AwesomeDiveSubprotocol
			if wire == AwesomeDiveSubprotocol {
				other.wire = protocol.Subprotocol
			}
			challenge, preview := r.previewChallenge(r.ctx, 1, 3)
			other.previewSocket(r.client, challenge, false)
			stream := r.previewSocket(r.client, challenge, true)
			res := <-preview
			checkLab(t, res.err)
			checkLab(t, stream.Write(r.ctx, websocket.MessageBinary, previewImage(t, 32, 24)))
			select {
			case frame := <-res.p.Frames():
				if len(frame) == 0 {
					t.Fatal("missing preview")
				}
			case <-r.ctx.Done():
				t.Fatal("preview timeout")
			}
			res.p.Close()

			done := make(chan error, 1)
			go func() { l, err := r.Acquire(r.ctx, r.binding); r.lease = l; done <- err }()
			open := r.read(r.manager, "control.open")
			wrong := other.dial(r.client, ConnectPath)
			r.send(wrong, protocol.Message{Type: "hello", ID: protocol.NewID(), Login: open.ID, Device: r.binding.Device,
				ClientVersion: r.version, State: "ready", Capabilities: r.binding.Capabilities})
			if _, _, err := wrong.Read(r.ctx); err == nil || r.ctx.Err() != nil {
				t.Fatal("mismatched control accepted or timed out")
			}
			r.grant(open, r.binding.Capabilities)
			checkLab(t, <-done)
			view, err := r.observe(1, nil)
			checkLab(t, err)
			op := protocol.Operation{Kind: "invoke", Ref: "button"}
			go func() {
				rec, err := r.lease.Act(r.ctx, view.ID, op)
				if err == nil && rec.Status != "verified" {
					err = errors.New("expected verified receipt")
				}
				done <- err
			}()
			act := r.read(r.control, "act")
			if act.Seq != 1 || act.Op == nil || *act.Op != op {
				t.Fatal("action changed")
			}
			r.send(r.control, rtReply(act, "accepted"))
			receipt := rtReply(act, "result")
			receipt.Status, receipt.Evidence = "verified", "ui_state"
			r.send(r.control, receipt)
			checkLab(t, <-done)
			if _, err = r.lease.Act(r.ctx, view.ID, op); !errors.Is(err, ErrStale) {
				t.Fatal("replayed a consumed observation")
			}
			r.stop()
		})
	}
}
