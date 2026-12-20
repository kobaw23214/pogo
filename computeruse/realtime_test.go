package computeruse

import (
	"bytes"
	"errors"
	"image"
	"image/png"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yosukeno/pogo/computeruse/protocol"
	"nhooyr.io/websocket"
)

// Both real sockets and the HTTPS frame channel share a throwaway client
// certificate. A simulated desktop drives just the device end of the wire.
type realtimeLab struct {
	*serviceLab
	client           *http.Client
	manager, control *websocket.Conn
	binding          Binding
	lease            *Lease
	version          string
	wire             string
	validMS          int64
}

func newRealtimeLab(t *testing.T, version string) *realtimeLab {
	t.Helper()
	return newRealtimeLabOnWire(t, version, protocol.Subprotocol)
}

func newRealtimeLabOnWire(t *testing.T, version, wire string) *realtimeLab {
	t.Helper()
	h := newServiceLab(t)
	id, c := h.issue()
	r := &realtimeLab{serviceLab: h, client: c, version: version, wire: wire, binding: Binding{Principal: "owner", Device: id, Agent: "test", Revision: "r1", Session: "chat", Run: "live", ModelRoute: "local", Capabilities: []string{"tree", "image", "invoke", "set_value", "scroll", "point"}, TTL: time.Minute, Realtime: true}}
	r.manager = r.connect(ManagementPath, protocol.NewID())
	for {
		devices, err := h.Devices("owner")
		checkLab(t, err)
		if len(devices) == 1 && devices[0].Managed && devices[0].State == "ready" {
			return r
		}
		select {
		case <-h.ctx.Done():
			t.Fatal("management session unavailable")
		case <-time.After(time.Millisecond):
		}
	}
}

func (r *realtimeLab) dial(client *http.Client, path string) *websocket.Conn {
	r.t.Helper()
	ws, response, err := websocket.Dial(r.ctx, "wss://"+strings.TrimPrefix(r.Endpoint, "https://")+path, &websocket.DialOptions{HTTPClient: client, Subprotocols: []string{r.wire}})
	checkLab(r.t, err)
	r.t.Cleanup(func() { _ = ws.CloseNow() })
	if ws.Subprotocol() != r.wire || len(response.Header.Values("Sec-WebSocket-Protocol")) != 1 {
		r.t.Fatalf("unexpected protocol on %s: %q", path, ws.Subprotocol())
	}
	return ws
}

func (r *realtimeLab) connect(path, login string) *websocket.Conn {
	r.t.Helper()
	ws := r.dial(r.client, path)
	m := protocol.Message{Type: "hello", ID: protocol.NewID(), Login: login, Device: r.binding.Device, ClientVersion: r.version, State: "ready", Capabilities: r.binding.Capabilities}
	r.send(ws, m)
	if w := r.read(ws, "welcome"); w.ReplyTo != m.ID {
		r.t.Fatal("welcome mismatch")
	}
	return ws
}

func (r *realtimeLab) read(ws *websocket.Conn, kind string) protocol.Message {
	r.t.Helper()
	for {
		q, err := readMessage(r.ctx, ws)
		checkLab(r.t, err)
		if q.Type == "lease.renew" {
			r.send(ws, rtReply(q, "lease.renewed"))
			continue
		}
		if q.Type != kind {
			r.t.Fatalf("got %s, expected %s", q.Type, kind)
		}
		return q
	}
}

func rtReply(q protocol.Message, kind string) protocol.Message {
	return protocol.Message{Type: kind, ID: protocol.NewID(), ReplyTo: q.ID, Conn: q.Conn, Lease: q.Lease, Fence: q.Fence, ActionID: q.ActionID}
}

func (r *realtimeLab) acquire(grant []string) error {
	r.t.Helper()
	done := make(chan error, 1)
	go func() { l, err := r.Acquire(r.ctx, r.binding); r.lease = l; done <- err }()
	open := r.read(r.manager, "control.open")
	r.grant(open, grant)
	return <-done
}

func (r *realtimeLab) grant(open protocol.Message, grant []string) {
	r.t.Helper()
	r.control = r.connect(ConnectPath, open.ID)
	q := r.read(r.control, "lease.request")
	expected := "realtime"
	if !r.binding.Realtime {
		expected = "local_confirm"
	}
	if q.Mode != expected || q.Conn == open.Conn || q.Slot != "" {
		r.t.Fatal("unexpected lease")
	}
	m := rtReply(q, "lease.granted")
	m.DesktopFusion = q.DesktopFusion
	m.FullDesktop = q.FullDesktop
	m.CloseVisible = q.CloseVisible
	m.WindowAction = q.WindowAction
	m.ViewInventory = q.ViewInventory
	m.Capabilities, m.Window, m.TTLMS = grant, "window", q.TTLMS
	r.send(r.control, m)
}

func (r *realtimeLab) notice(n int64) protocol.Message {
	return protocol.Message{Type: "view.changed", ID: protocol.NewID(), Conn: r.lease.p.conn, Lease: r.lease.id, Fence: r.lease.fence, Window: "window", Seq: n}
}

func (r *realtimeLab) observe(rev int64, bounds []int, extra ...protocol.Node) (Observation, error) {
	return r.observeTarget(rev, 0, 0, bounds, extra...)
}
func (r *realtimeLab) observeTarget(rev int64, width, height int, bounds []int, extra ...protocol.Node) (Observation, error) {
	r.t.Helper()
	type result struct {
		o   Observation
		err error
	}
	done := make(chan result, 1)
	go func() { o, err := r.lease.ObserveVisual(r.ctx); done <- result{o, err} }()
	q := r.read(r.control, "observe")
	if q.Mode != "visual" || q.UploadTicket == "" {
		r.t.Fatal("not a visual observation")
	}
	var buf bytes.Buffer
	checkLab(r.t, png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 16, 12))))
	var f protocol.Frame
	r.post(r.client, "/node/v1/frames/"+q.ID, "image/png", q.UploadTicket, buf.Bytes(), 200, &f)
	if f.Revision != 0 {
		r.t.Fatal("gateway minted a client revision")
	}
	f.Revision = rev
	f.TargetWidth, f.TargetHeight = width, height
	m := rtReply(q, "observed")
	m.Window, m.Observation, m.ValidMS, m.Frame = q.Window, protocol.NewID(), 10000, &f
	if r.validMS != 0 {
		m.ValidMS = r.validMS
	}
	m.Nodes = []protocol.Node{{Role: "Edit", Ref: "field", Name: "Name", Actions: []string{"set_value"}, Bounds: bounds}, {Role: "Button", Ref: "button", Name: "Next", Actions: []string{"invoke"}}}
	if rev > 0 {
		m.Nodes = append(m.Nodes, protocol.Node{Role: "List", Ref: "list", Actions: []string{"scroll"}, Bounds: []int{1, 2, 8, 6}})
	}
	for i := range m.Nodes {
		if !slices.Contains(r.lease.Capabilities(), m.Nodes[i].Actions[0]) {
			m.Nodes[i].Actions = nil
		}
	}
	if r.lease.windowBatch() {
		m.Nodes = nil // dedicated grants expose no general UIA controls
	}
	m.Nodes = append(m.Nodes, extra...)
	r.send(r.control, m)
	out := <-done
	return out.o, out.err
}

func (r *realtimeLab) pause(on bool, seq int64) {
	r.t.Helper()
	done := make(chan error, 1)
	go func() { done <- r.lease.SetPaused(r.ctx, on) }()
	q := r.read(r.control, "lease.control")
	if (q.Mode == "pause") != on {
		r.t.Fatal("wrong control")
	}
	m := rtReply(q, "lease.controlled")
	m.Mode, m.Window = q.Mode, q.Window
	r.send(r.control, r.notice(seq))
	r.send(r.control, m)
	checkLab(r.t, <-done)
}

func (r *realtimeLab) stop() {
	r.t.Helper()
	done := make(chan error, 1)
	go func() { done <- r.lease.Stop(r.ctx) }()
	m := r.read(r.control, "stop")
	r.send(r.control, rtReply(m, "stopped"))
	checkLab(r.t, <-done)
	if !r.lease.StopConfirmed() {
		r.t.Fatal("unconfirmed stop")
	}
	if len(r.lease.Changes()) != 0 {
		r.t.Fatal("retired grant retained pending changes")
	}
}

func TestRealtimeLatestOnlyAndReceiptBarrier(t *testing.T) {
	r := newRealtimeLab(t, "pogo-win/5")
	checkLab(t, r.acquire(r.binding.Capabilities))
	l := r.lease
	if cap(l.Changes()) != 1 || l.ViewRevision() != 0 {
		t.Fatal("unexpected initial view state")
	}
	// The notification stream must not block a frame upload even when
	// no one drains the channel. Notifications carry no usable frame ID.
	for i := int64(1); i <= 60; i++ {
		r.send(r.control, r.notice(i))
	}
	r.send(r.control, r.notice(12)) // delayed event
	stale := r.notice(70)
	stale.Fence++
	r.send(r.control, stale)
	view, err := r.observe(59, []int{0, 0, 16, 12})
	checkLab(t, err)
	if view.Frame.Revision != 59 || l.ViewRevision() != 60 || len(l.Changes()) != 1 || <-l.Changes() != 60 {
		t.Fatal("change replaced the in-flight observation")
	}
	_, err = l.Act(r.ctx, view.ID, protocol.Operation{Kind: "click", FrameID: view.Frame.FrameID})
	if !errors.Is(err, ErrStale) {
		t.Fatal("out-of-date screen click admitted", err)
	}
	if _, err := l.Act(r.ctx, view.ID, protocol.Operation{Kind: "type", Ref: "field", Text: "stale"}); !errors.Is(err, ErrStale) {
		t.Fatal("stale visual context reused through a semantic ref", err)
	}
	view, err = r.observe(60, []int{1, 2, 15, 10})
	checkLab(t, err)
	if !slices.Equal(view.Nodes[0].Bounds, []int{1, 2, 15, 10}) {
		t.Fatal("missing control bounds")
	}
	for _, op := range []protocol.Operation{{Kind: "move", FrameID: "other"}, {Kind: "click", FrameID: view.Frame.FrameID, X: 16}, {Kind: "drag", FrameID: view.Frame.FrameID, ToY: 12}, {Kind: "type", Ref: "button", Text: "text"}, {Kind: "press", Ref: "missing", Key: "left"}} {
		if _, err := l.Act(r.ctx, view.ID, op); !errors.Is(err, ErrDenied) {
			t.Fatal("unbound operation admitted", err)
		}
	}
	action := protocol.Operation{Kind: "drag", FrameID: view.Frame.FrameID, ToX: 15, ToY: 11}
	done := make(chan error, 1)
	go func() {
		rec, err := l.Act(r.ctx, view.ID, action)
		if err == nil && rec.Status != "verified" {
			err = errors.New("not verified")
		}
		done <- err
	}()
	m := r.read(r.control, "act")
	if m.Seq != 1 || *m.Op != action {
		t.Fatal("write sequence or gesture changed")
	}
	r.send(r.control, rtReply(m, "accepted"))
	for _, seq := range []int64{61, 63, 62} {
		r.send(r.control, r.notice(seq))
	}
	receipt := rtReply(m, "result")
	receipt.Status, receipt.Evidence = "verified", "ui_state"
	r.send(r.control, receipt)
	checkLab(t, <-done)
	if l.ViewRevision() != 63 || len(l.Changes()) != 1 || <-l.Changes() != 63 {
		t.Fatal("missing notice during action")
	}
	if _, err := l.Act(r.ctx, view.ID, action); !errors.Is(err, ErrStale) {
		t.Fatal("reused a write observation", err)
	}
	r.send(r.control, r.notice(64))
	// Ensure the event has been received before the pause races it.
	for l.ViewRevision() != 64 {
		select {
		case <-r.ctx.Done():
			t.Fatal("missing view change")
		case <-time.After(time.Millisecond):
		}
	}
	r.pause(true, 65)
	if len(l.Changes()) != 0 || l.ViewRevision() != 64 {
		t.Fatal("pause did not drain pending changes")
	}
	r.send(r.control, r.notice(66))
	r.pause(false, 67)
	r.send(r.control, r.notice(66))
	view, err = r.observe(68, nil)
	checkLab(t, err)
	if l.ViewRevision() != 68 || len(l.Changes()) != 0 {
		t.Fatal("resumed with stale revisions")
	}
	if view.Frame.Revision != 68 {
		t.Fatal("missing new revision")
	}
	r.send(r.control, r.notice(69))
	r.stop()
}

func TestRealtimeAdmissionAndIsolation(t *testing.T) {
	for _, v := range []string{"pogo-win/4", "pogo-win-test/4", "pogo-win/50", "pogo-win/5.0", "pogo-win-test/05"} {
		if SupportsRealtime(v) {
			t.Fatalf("unexpected upgrade: %s", v)
		}
	}
	old := newRealtimeLab(t, "pogo-win/4")
	if _, err := old.Acquire(old.ctx, old.binding); !errors.Is(err, ErrUnsupported) {
		t.Fatal(err)
	}
	r := newRealtimeLab(t, "pogo-win-test/5")
	for _, mutate := range []func(*Binding){
		func(b *Binding) { b.Applications = true }, func(b *Binding) { b.Slot = "slot" }, func(b *Binding) { b.Capabilities = []string{"tree"} }, func(b *Binding) { b.Capabilities = []string{"image"} },
	} {
		b := r.binding
		mutate(&b)
		if _, err := r.Acquire(r.ctx, b); !errors.Is(err, ErrDenied) {
			t.Fatal(err)
		}
	}
	if err := r.acquire([]string{"tree"}); !errors.Is(err, ErrProtocol) {
		t.Fatal("allowed downgrade", err)
	}
}

func TestRealtimeVisualGuards(t *testing.T) {
	for _, tc := range []struct {
		name   string
		live   bool
		rev    int64
		bounds []int
	}{
		{"missing revision", true, 0, nil}, {"ordinary revision", false, 1, nil}, {"ordinary bounds", false, 0, []int{0, 0, 1, 1}}, {"wide", true, 3, []int{1, 0, 16, 1}}, {"tall", true, 4, []int{0, 8, 1, 5}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRealtimeLab(t, "pogo-win/5")
			r.binding.Realtime = tc.live
			checkLab(t, r.acquire(r.binding.Capabilities))
			if !tc.live && r.lease.Changes() != nil {
				t.Fatal("ordinary lease received changes")
			}
			if o, err := r.observe(tc.rev, tc.bounds); !errors.Is(err, ErrProtocol) || o.Frame != nil || len(o.Pixels) != 0 {
				t.Fatal("invalid metadata reached host", err)
			}
		})
	}
}
func TestRealtimeGesturePermissions(t *testing.T) {
	for _, tc := range []struct {
		name string
		live bool
		caps []string
	}{
		{"realtime", true, []string{"tree", "image", "point", "set_value"}},
		{"ordinary", false, []string{"tree", "image", "point", "set_value"}},
		{"read_only", true, []string{"tree", "image"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRealtimeLab(t, "pogo-win/5")
			r.binding.Realtime = tc.live
			checkLab(t, r.acquire(tc.caps))
			allowed := tc.live && slices.Contains(tc.caps, "point")
			var rev int64
			for _, op := range []protocol.Operation{
				{Kind: "click"}, {Kind: "double_click"}, {Kind: "right_click"}, {Kind: "move"}, {Kind: "drag", X: 1, Y: 1},
				{Kind: "type", Ref: "field", Text: "中文"}, {Kind: "press", Ref: "field", Key: "right"}, {Kind: "hotkey", Ref: "field", Key: "ctrl+a"},
			} {
				if tc.live {
					rev++
				}
				view, err := r.observe(rev, nil)
				checkLab(t, err)
				if op.Ref == "" {
					op.FrameID = view.Frame.FrameID
				}
				if !allowed {
					if _, err := r.lease.Act(r.ctx, view.ID, op); !errors.Is(err, ErrDenied) {
						t.Fatal("action escaped authorization", op.Kind, err)
					}
					continue
				}
				done := make(chan error, 1)
				go func() { _, err := r.lease.Act(r.ctx, view.ID, op); done <- err }()
				q := r.read(r.control, "act")
				if *q.Op != op {
					t.Fatal("operation payload changed")
				}
				r.send(r.control, rtReply(q, "accepted"))
				receipt := rtReply(q, "result")
				receipt.Status, receipt.Evidence = "verified", "ui_state"
				r.send(r.control, receipt)
				checkLab(t, <-done)
			}
			r.stop()
		})
	}
}

func TestRealtimeExtendedInputPermissions(t *testing.T) {
	for _, tc := range []struct {
		name    string
		version string
		caps    []string
		edit    bool
		wheel   bool
	}{
		{"legacy", "pogo-win/5", []string{"tree", "image", "point", "set_value", "scroll"}, false, false},
		{"edit", "pogo-win/6", []string{"tree", "image", "point", "set_value"}, true, false},
		{"scroll", "pogo-win/6", []string{"tree", "image", "scroll"}, false, false},
		{"wheel", "pogo-win-test/6", []string{"tree", "image", "point", "scroll"}, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRealtimeLab(t, tc.version)
			checkLab(t, r.acquire(tc.caps))
			for i, op := range []protocol.Operation{
				{Kind: "press", Ref: "field", Key: "delete"},
				{Kind: "press", Ref: "field", Key: "backspace"},
				{Kind: "hotkey", Ref: "field", Key: "shift+end"},
				{Kind: "insert", Ref: "field", Text: "你好"},
				{Kind: "wheel", Direction: "down", Steps: 2, X: 1, Y: 2},
			} {
				view, err := r.observe(int64(i+1), nil)
				checkLab(t, err)
				allowed := tc.edit
				if op.Kind == "wheel" {
					op.FrameID = view.Frame.FrameID
					allowed = tc.wheel
					bad := op
					bad.X = 9 // in the image but outside the scrollable control
					if _, err := r.lease.Act(r.ctx, view.ID, bad); !errors.Is(err, ErrDenied) {
						t.Fatal("unbound wheel", err)
					}
				}
				if !allowed {
					if _, err := r.lease.Act(r.ctx, view.ID, op); !errors.Is(err, ErrDenied) {
						t.Fatal("operation unsupported by grant or version", op.Kind, err)
					}
					continue
				}
				done := make(chan error, 1)
				go func() { _, err := r.lease.Act(r.ctx, view.ID, op); done <- err }()
				q := r.read(r.control, "act")
				if *q.Op != op {
					t.Fatal("operation payload changed")
				}
				r.send(r.control, rtReply(q, "accepted"))
				receipt := rtReply(q, "result")
				receipt.Status, receipt.Evidence = "verified", "ui_state"
				r.send(r.control, receipt)
				checkLab(t, <-done)
			}
			r.stop()
		})
	}
}
