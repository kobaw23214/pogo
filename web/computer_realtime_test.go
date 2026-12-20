package web

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	cu "github.com/yosukeno/pogo/computeruse"
	"github.com/yosukeno/pogo/computeruse/protocol"
	rt "github.com/yosukeno/pogo/computeruse/realtime"
	"github.com/yosukeno/pogo/config"
	"github.com/yosukeno/pogo/llm"
)

func TestComputerPendingFusionStep(t *testing.T) {
	l := new(cu.Lease)
	task := &computerTask{lease: l, realtime: rt.New()}
	task.vision.continuous, task.vision.desktopFusion = true, true
	task.workspace.enabled = true
	task.workspace.remaining = []proposal{{role: "Edit", label: "Title"}}
	if !task.realtime.Present(1) || !task.realtime.BeginAction(1) {
		t.Fatal("expected admitted edit")
	}
	task.realtime.Receipt("verified")
	task.live.lastAction = "verified"
	if task.pendingFusionStep(l) || !task.realtime.Claim() || !task.pendingFusionStep(l) {
		t.Fatal("only a host-claimed follow-up may use an immediate capture")
	}
	if task.pendingFusionStep(new(cu.Lease)) {
		t.Fatal("changed lease accepted")
	}
	task.vision.desktopFusion = false
	if task.pendingFusionStep(l) {
		t.Fatal("ordinary continuous sessions must settle")
	}
	task.vision.desktopFusion = true
	task.live.lastAction = "not_executed"
	if task.pendingFusionStep(l) {
		t.Fatal("unverified edit accepted")
	}
	task.live.lastAction = "verified"
	task.workspace.discard()
	if task.pendingFusionStep(l) {
		t.Fatal("final capture must settle")
	}
}

func enableRealtimeVision(c *Config) {
	yes := true
	config.SetCatalogForTest([]config.Model{{ID: "k3", Provider: "kimi", ContextWindow: 200000, Vision: &yes}})
}

func testRTGrant(t *testing.T, d *computerLab, h *harness, sid string, write bool) *liveLab {
	t.Helper()

	var sel struct{ Ticket string }
	computerRead(t, h.do("POST", "/api/sessions/"+sid+"/computer-selection", studioBody(map[string]any{"device": d.device, "control": write, "visual": true, "realtime": true})), 200, &sel)
	computerMessage(t, h, sid, sel.Ticket, 202)
	open := d.read("control.open")
	d.channel(cu.ConnectPath, "pogo-win/5", open.ID)
	q := d.read("lease.request")
	if q.Mode != "realtime" || !strings.Contains(studioBody(q.Capabilities), "image") {
		t.Fatalf("wrong grant %+v", q.Capabilities)
	}
	r := computerReply(q, "lease.granted")
	r.Window, r.Capabilities, r.TTLMS = "surface", q.Capabilities, q.TTLMS
	d.send(r)
	return &liveLab{d, h, sid, sel.Ticket}
}

func rtFrame(t *testing.T, d *computerLab, seq int64, obs string, nodes ...protocol.Node) protocol.Message {
	return rtImage(t, d, seq, obs, false, nodes...)
}
func rtImage(t *testing.T, d *computerLab, seq int64, obs string, overview bool, nodes ...protocol.Node) protocol.Message {
	t.Helper()
	return rtImageTTL(t, d, seq, obs, overview, 10000, nodes...)
}
func rtImageTTL(t *testing.T, d *computerLab, seq int64, obs string, overview bool, valid int64, nodes ...protocol.Node) protocol.Message {
	t.Helper()
	w, h := 10, 8
	if overview {
		w, h = 16, 12
	}
	data := image.NewRGBA(image.Rect(0, 0, w, h))
	if overview {
		for i := 3; i < len(data.Pix); i += 4 {
			data.Pix[i] = 255
		}
		data.SetRGBA(15, 11, color.RGBA{G: 200, A: 255})
	}
	data.SetRGBA(0, 0, color.RGBA{R: byte(seq), A: 255})
	return rtPixels(t, d, seq, obs, overview, valid, data, nodes...)
}

func rtPixels(t *testing.T, d *computerLab, seq int64, obs string, overview bool, valid int64, data image.Image, nodes ...protocol.Node) protocol.Message {
	t.Helper()
	q := d.read("observe")
	if q.Mode != "visual" || q.UploadTicket == "" {
		t.Fatal("missing visual ticket")
	}
	var buf bytes.Buffer
	checkComputer(t, png.Encode(&buf, data))
	req, err := http.NewRequestWithContext(d.ctx, "POST", d.cu.Endpoint+"/node/v1/frames/"+q.ID, &buf)
	checkComputer(t, err)
	req.Header.Set("Content-Type", "image/png")
	req.Header.Set("Authorization", "Bearer "+q.UploadTicket)
	resp, err := d.transport.Do(req)
	checkComputer(t, err)
	var f protocol.Frame
	computerRead(t, resp, 200, &f)
	f.Revision = seq
	if overview {
		f.TargetWidth, f.TargetHeight = 10, 8
	}
	x := computerReply(q, "observed")
	x.Frame, x.Observation, x.Window, x.ValidMS = &f, obs, q.Window, valid
	x.Nodes = []protocol.Node{{Name: "private-" + obs, Role: "Edit", Ref: "field", Actions: []string{"set_value"}, Bounds: []int{1, 1, 5, 3}}}
	if nodes != nil {
		x.Nodes = nodes
	}
	d.send(x)
	return q
}

func changedView(d *computerLab, q protocol.Message, seq int64) {
	d.send(protocol.Message{Type: "view.changed", ID: protocol.NewID(), Conn: q.Conn, Lease: q.Lease, Window: q.Window, Fence: q.Fence, Seq: seq})
}
func TestRealtimePrivateSessionAndReadback(t *testing.T) {
	d := newComputerLab(t)
	h, cap := newStudioHarness(t, []llm.Response{
		toolTurn("computer", `{"action":"act","observation":"first","op":{"kind":"type","ref":"field","text":"private-input"}}`),
		toolTurn("computer", `{"action":"finish","text":"Applied"}`)}, d.enable, enableRealtimeVision)
	d.connectVersion(h, "pogo-win/5")
	_, sid := computerSession(t, h)
	x := testRTGrant(t, d, h, sid, true)
	rtFrame(t, d, 1, "first")
	op := d.read("act")
	if op.Op.Kind != "type" || op.Op.Text != "private-input" {
		t.Fatal("wrong operation")
	}
	d.send(computerReply(op, "accepted"))
	changedView(d, op, 2)
	done := computerReply(op, "result")
	done.Status, done.Evidence = "verified", "ui_state"
	d.send(done)
	rtFrame(t, d, 2, "second")
	d.send(computerReply(d.read("stop"), "stopped"))
	sess := h.session(sid)
	waitFor(t, 3*time.Second, func() bool { return !sess.Active() && x.pulse().State == "stopped" })
	s := x.pulse()
	if s.Realtime == nil || s.Realtime.Observations != 2 || s.Realtime.Actions != 1 || s.Realtime.Presented != 2 {
		t.Fatalf("lost state %+v", s)
	}
	systems, _, views, _ := cap.snapshot()
	if len(views) != 2 || !strings.Contains(studioBody(views[0]), "private-first") || !strings.Contains(studioBody(views[1]), "private-second") || strings.Contains(studioBody(views[1]), "private-first") || strings.Contains(studioBody(systems), "fill_cells") {
		t.Fatal("stale, missing or unrelated observation")
	}
	if len(views[0][len(views[0])-1].Content[0].Images) != 1 {
		t.Fatal("visual input was not presented")
	}
	raw, err := os.ReadFile(sess.store.Path())
	checkComputer(t, err)
	for _, v := range []string{string(raw), studioBody(sess.Hub().Snapshot())} {
		if strings.Contains(v, "private-") || strings.Contains(v, "data:image/") || strings.Contains(v, x.ticket) {
			t.Fatal("private data leaked")
		}
	}
}

func TestRealtimeChangeDiscardsLateModelAction(t *testing.T) {
	d := newComputerLab(t)
	thinking, release := make(chan struct{}), make(chan struct{})
	h := newHarness(t, func(n int) (llm.Response, error) {
		if n == 1 {
			close(thinking)
			select {
			case <-release:
			case <-d.ctx.Done():
			}
			return toolTurn("computer", `{"action":"act","observation":"old","op":{"kind":"type","ref":"field","text":"obsolete"}}`), nil
		}
		return toolTurn("computer", `{"action":"finish","text":"Fresh"}`), nil
	}, d.enable, enableRealtimeVision)
	d.connectVersion(h, "pogo-win/5")
	_, sid := computerSession(t, h)
	x := testRTGrant(t, d, h, sid, true)
	q := rtFrame(t, d, 1, "old")
	select {
	case <-thinking:
	case <-d.ctx.Done():
		t.Fatal("no inference")
	}
	changedView(d, q, 2)
	waitFor(t, 2*time.Second, func() bool { return x.pulse().Realtime.Invalidated == 1 })
	close(release)
	rtFrame(t, d, 2, "current")
	d.send(computerReply(d.read("stop"), "stopped"))
	waitFor(t, 3*time.Second, func() bool { return !h.session(sid).Active() })
	if x.pulse().Realtime.Actions != 0 {
		t.Fatal("stale action reached desktop")
	}
}
func TestRealtimeSelectionRequiresExplicitVisionAndVersion(t *testing.T) {
	d := newComputerLab(t)
	h, _ := newStudioHarness(t, nil, d.enable)
	d.connectV4(h)
	_, sid := computerSession(t, h)
	sel := func(visual bool, status int) {
		computerRead(t, h.do("POST", "/api/sessions/"+sid+"/computer-selection", studioBody(map[string]any{"device": d.device, "visual": visual, "realtime": true})), status, nil)
	}
	sel(false, 403)
	s := h.session(sid)
	s.mu.Lock()
	s.cfg.SeesImages = true
	s.mu.Unlock()
	sel(true, 409)
}

func TestRealtimeChurnRetainsVerifiedOutcomeAndFinalSnapshot(t *testing.T) {
	d := newComputerLab(t)
	started := make(chan int, 2)
	release := make(chan bool)
	h := newHarness(t, func(n int) (llm.Response, error) {
		switch n {
		case 1:
			return toolTurn("computer", `{"action":"act","observation":"edit","op":{"kind":"type","ref":"field","text":"hello"}}`), nil
		case 2, 3:
			started <- n
			select {
			case <-release:
			case <-d.ctx.Done():
			}
			return toolTurn("computer", `{"action":"finish","text":"stale"}`), nil
		}
		return toolTurn("computer", `{"action":"finish","text":"last sample"}`), nil
	}, d.enable, enableRealtimeVision, func(c *Config) { c.MaxTurns = 12 })
	d.connectVersion(h, "pogo-win/5")
	_, sid := computerSession(t, h)
	x := testRTGrant(t, d, h, sid, true)
	rtFrame(t, d, 1, "edit")
	op := d.read("act")
	d.send(computerReply(op, "accepted"))
	done := computerReply(op, "result")
	done.Status, done.Evidence = "verified", "ui_state"
	d.send(done)
	for i := 2; i <= 3; i++ {
		q := rtFrame(t, d, int64(i), []string{"", "", "changing1", "changing2"}[i])
		select {
		case <-started:
		case <-d.ctx.Done():
			t.Fatal("model not started")
		}
		changedView(d, q, int64(i+1))
		waitFor(t, 2*time.Second, func() bool { return x.pulse().Realtime.Invalidated == i-1 })
		release <- true
	}
	rtFrame(t, d, 4, "last")
	d.send(computerReply(d.read("stop"), "stopped"))
	waitFor(t, 3*time.Second, func() bool { return !h.session(sid).Active() })
	st := x.pulse()
	if st.LastAction != "verified" || st.Realtime.Actions != 1 || st.Realtime.Observations != 4 {
		t.Fatal(st)
	}
	if !strings.Contains(studioBody(h.session(sid).Hub().Snapshot()), "last sample") {
		t.Fatal("missing readback")
	}
}

// A remote takeover may arrive between accepted and result. This used to
// issue one more model request on the ordinary route with the task goal.
func TestRealtimeTakeoverDuringDispatchEndsLocally(t *testing.T) {
	d := newComputerLab(t)
	h, cap := newStudioHarness(t, []llm.Response{
		toolTurn("computer", `{"action":"act","observation":"first","op":{"kind":"type","ref":"field","text":"private-input"}}`),
		toolTurn("computer", `{"action":"finish","text":"unexpected fallback"}`),
	}, d.enable, enableRealtimeVision)
	d.connectVersion(h, "pogo-win/5")
	_, sid := computerSession(t, h)
	x := testRTGrant(t, d, h, sid, true)
	rtFrame(t, d, 1, "first")
	op := d.read("act")
	d.send(computerReply(op, "accepted"))
	d.send(protocol.Message{Type: "stop", ID: protocol.NewID(), Conn: op.Conn, Lease: op.Lease, Fence: op.Fence, Reason: "USER_TAKEOVER"})
	d.read("stopped")
	sess := h.session(sid)
	waitFor(t, 3*time.Second, func() bool { return !sess.Active() && x.pulse().State == "stopped" })
	_, _, views, _ := cap.snapshot()
	snapshot := studioBody(sess.Hub().Snapshot())
	if len(views) != 1 || strings.Contains(snapshot, "unexpected fallback") || strings.Contains(snapshot, "private-input") ||
		!strings.Contains(snapshot, "unconfirmed") {
		t.Fatalf("model calls %d; unconfirmed report present %v", len(views), strings.Contains(snapshot, "unconfirmed"))
	}
}
