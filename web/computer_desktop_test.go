package web

import (
	"os"
	"strings"
	"testing"
	"time"

	cu "github.com/yosukeno/pogo/computeruse"
	"github.com/yosukeno/pogo/computeruse/protocol"
	"github.com/yosukeno/pogo/llm"
)

const desktopVersion = "pogo-win/10"

func TestComputerDesktopDefaultsAndScope(t *testing.T) {
	t.Setenv("KIMI_API_KEY", "test-only")
	d := newComputerLab(t)
	h, _ := newStudioHarness(t, nil, d.enable, enableRealtimeVision)
	d.connectVersion(h, desktopVersion)
	_, sid := computerSession(t, h)
	var cat struct{ Devices []computerRow }
	computerRead(t, h.do("GET", "/api/computers", ""), 200, &cat)
	if len(cat.Devices) != 1 || !cat.Devices[0].FullDesktop {
		t.Fatal("missing device capability")
	}
	selectPC := func(extra string, status int) computerState {
		var v struct{ Ticket string }
		computerRead(t, h.do("POST", "/api/sessions/"+sid+"/computer-selection", `{"device":"`+d.device+`",`+extra+`}`), status, &v)
		if status != 200 {
			return computerState{}
		}
		return (&liveLab{d, h, sid, v.Ticket}).pulse()
	}
	selectPC(`"full_desktop":true,"visual":false`, 403)
	selectPC(`"full_desktop":true,"visual":true,"vision_disable_thinking_via":"custom"`, 403)
	selectPC(`"full_desktop":false,"visual":true,"vision_disable_thinking_via":"enable_thinking"`, 403)
	selectPC(`"visual":true,"full_desktop":true,"vision_model":"k3","vision_disable_thinking_via":"enable_thinking"`, 200)
	selectPC(`"visual":true,"full_desktop":true,"apps":["A","B"]`, 403)
	selectPC(`"visual":true,"full_desktop":true,"desktop_overview":true`, 403)
	selectPC(`"visual":true,"full_desktop":true,"vision_model":"other-account"`, 403)
	if rt := selectPC(`"visual":true,"control":true`, 200).Realtime; rt == nil || !rt.FullDesktop || !rt.DesktopFusion || rt.DesktopOverview || rt.VisionModel != "k3" {
		t.Fatalf("stale page fell back to a normal observation %+v", rt)
	}
	if rt := selectPC(`"visual":true,"realtime":true,"full_desktop":false`, 200).Realtime; rt == nil || rt.FullDesktop {
		t.Fatal("window scope lost")
	}
}

func TestComputerDesktopNaturalGoalFreshDecision(t *testing.T) {
	t.Setenv("KIMI_API_KEY", "test-only")
	d := newComputerLab(t)
	unblock := make(chan struct{}, 1)
	defer close(unblock)
	h := newHarness(t, func(n int) (llm.Response, error) {
		switch n {
		case 1:
			<-unblock
			return toolTurn("computer", `{"action":"act","op":{"kind":"click","x":1,"y":2}}`), nil
		case 2:
			return toolTurn("computer", `{"action":"act","op":{"kind":"invoke","ref":"r2x2"}}`), nil
		case 3:
			return toolTurn("computer", `{"action":"act","op":{"kind":"hotkey","key":"ctrl+l"}}`), nil
		case 4:
			return toolTurn("computer", `{"action":"act","op":{"kind":"type","text":"test-private-input"}}`), nil
		case 5:
			return toolTurn("computer", `{"action":"act","op":{"kind":"press","key":"enter"}}`), nil
		case 6:
			return toolTurn("computer", `{"action":"act","op":{"kind":"click","x":9,"y":7}}`), nil
		}
		return toolTurn("computer", `{"action":"finish","text":"done"}`), nil
	}, d.enable, enableRealtimeVision, func(c *Config) { c.MaxTurns = 25 })
	d.connectVersion(h, desktopVersion)
	_, sid := computerSession(t, h)
	a := admitComputer(t, h, sid, "打开一个浏览器，搜索一个主题然后播放第一个视频")
	if a.Computer == nil || !a.Computer.FullDesktop || !a.Computer.Visual || !a.Computer.Control || a.Computer.VisionModel != "k3" {
		t.Fatalf("missing desktop admission: %+v", a.Computer)
	}
	x := &liveLab{d, h, sid, a.Computer.Ticket}
	open := d.read("control.open")
	d.channel(cu.ConnectPath, desktopVersion, open.ID)
	q := d.read("lease.request")
	if !q.FullDesktop || !q.DesktopFusion || q.DesktopOverview || q.Mode != "realtime" || q.Workspace != nil {
		t.Fatal("invalid desktop lease")
	}
	grant := computerReply(q, "lease.granted")
	grant.Window, grant.Capabilities, grant.TTLMS, grant.FullDesktop, grant.DesktopFusion = "screen", q.Capabilities, q.TTLMS, true, true
	d.send(grant)
	capture := func(seq int64, obs string) {
		valid := int64(10000)
		if seq == 1 {
			valid = 850
		}
		rtImageTTL(t, d, seq, obs, false, valid, protocol.Node{Ref: "keyboard", Role: "Edit", Name: "Keys", Actions: []string{"set_value"}}, protocol.Node{Ref: "program" + obs, Role: "Button", Name: "Open · Fixture", Actions: []string{"invoke"}})
	}
	capture(1, "old")
	waitFor(t, 2*time.Second, func() bool { return h.calls() == 1 })
	// Expire the current observation while the model is deciding. No call
	// using the first frame may be sent. The next model chooses a new verb.
	time.Sleep(600 * time.Millisecond)
	unblock <- struct{}{}
	for i, kind := range []string{"invoke", "hotkey", "type", "press", "click"} {
		obs := string(rune('a'+i)) + "fresh"
		capture(int64(i+2), obs)
		op := d.read("act")
		if op.Observation != obs || op.Op.Kind != kind || op.Seq != int64(i+1) {
			t.Fatalf("replayed or stale action %+v", op.Op)
		}
		if i == 0 && op.Op.Ref != "program"+obs || i == 4 && (op.Op.X != 9 || op.Op.Y != 7) {
			t.Fatal("incorrect desktop hit")
		}
		d.send(computerReply(op, "accepted"))
		reply := computerReply(op, "result")
		reply.Status, reply.Evidence = "verified", "ui_state"
		d.send(reply)
	}
	capture(7, "last")
	d.send(computerReply(d.read("stop"), "stopped"))
	waitFor(t, 3*time.Second, func() bool { return !h.session(sid).Active() })
	p := x.pulse().Realtime
	if p == nil || p.Actions != 5 || p.Invalidated != 1 || p.Observations != 7 || p.Decisions != 7 || !p.FullDesktop {
		t.Fatalf("unexpected progress %+v", p)
	}
	raw, err := os.ReadFile(h.session(sid).store.Path())
	checkComputer(t, err)
	for _, marker := range []string{"test-private-input", "data:image/", "Open · Fixture", "programafresh"} {
		if strings.Contains(string(raw), marker) {
			t.Fatal("leaked private desktop data")
		}
	}
}

func TestComputerDesktopSuppressOnlyVerifiedLaunch(t *testing.T) {
	w := workspace{enabled: true, desktop: true}
	shot := cu.Observation{ID: "obs", Frame: &protocol.Frame{Width: 1330, Height: 650, FrameID: "view"}, Nodes: []protocol.Node{
		{Ref: "launch", Name: "Open · Alpha", Role: "Button", Actions: []string{"invoke"}},
		{Ref: "other", Name: "Open · Beta", Role: "Button", Actions: []string{"invoke"}},
		{Ref: "window", Name: "Focus · Alpha", Role: "Button", Actions: []string{"invoke"}},
	}}
	for i := 0; i < 2; i++ {
		if _, err := w.present(shot); err != nil || len(w.nodes) != 3 {
			t.Fatal("launch hidden without receipt")
		}
	}
	w.verifiedDesktopStep(protocol.Operation{Kind: "invoke", Ref: "launch"})
	w.clearFrame()
	shot.Nodes[0].Ref = "new-wire-id"
	if _, err := w.present(shot); err != nil || len(w.nodes) != 2 || w.nodes[0].Name != "Open · Beta" || w.nodes[1].Ref != "window" {
		t.Fatalf("launch suppression failed %+v", w.nodes)
	}
}
