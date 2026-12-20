package web

import (
	"strings"
	"testing"
	"time"

	cu "github.com/yosukeno/pogo/computeruse"
	"github.com/yosukeno/pogo/computeruse/protocol"
	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/session"
)

// Exercise publication by the run lifecycle, including a verified input whose
// readback still left the intended target unclear. No prior reference is seeded.
func TestDiveContinuityAfterVerifiedInput(t *testing.T) {
	t.Setenv("KIMI_API_KEY", "test-only")
	const version = "pogo-win/19"
	const goal = "就是左下角的那个文件夹，它被折叠起来了，你帮我看一下，它点一下，然后看一下打开了哪几个文件夹"
	const clarification = "能告诉我它的名称，或指出具体位置吗？"
	d := newComputerLab(t)
	h, _ := newStudioHarness(t, []llm.Response{
		toolTurn("computer", `{"action":"act","op":{"kind":"click","x":4,"y":3}}`),
		textTurn(`{"action":"finish","text":"` + clarification + `","outcome":"needs_target"}`),
	}, d.enable, enableRealtimeVision)
	d.connectVersion(h, version)
	_, sid := computerSession(t, h)
	sess := h.session(sid)
	path := "/api/sessions/" + sid + "/computer-selection"
	display := strings.Repeat("a", 32)
	request := map[string]any{
		"device": d.device, "control": true, "visual": true, "realtime": true, "continuous": true,
		"full_desktop": true, "desktop_fusion": true, "vision_model": "k3", "display_id": display, "single_click": true,
	}
	var first, next struct{ Ticket string }
	computerRead(t, h.do("POST", path, studioBody(request)), 200, &first)
	run := computerPromptMessage(t, h, sid, first.Ticket, 202, goal)
	d.channel(cu.ConnectPath, version, d.read("control.open").ID)
	lease := d.read("lease.request")
	grant := computerReply(lease, "lease.granted")
	grant.Window, grant.Capabilities, grant.TTLMS, grant.FullDesktop, grant.DesktopFusion = "screen", lease.Capabilities, 10000, true, true
	d.send(grant)
	frame := func(seq int64) {
		rtFrame(t, d, seq, protocol.NewID(), protocol.Node{Ref: "surface", Role: "Text", Name: "Desktop · Fixture"})
	}
	frame(1)
	action := d.read("act")
	if action.Op.Kind != "click" {
		t.Fatal("expected a single click before the clarification")
	}
	d.send(computerReply(action, "accepted"))
	receipt := computerReply(action, "result")
	receipt.Status, receipt.Evidence = "verified", "ui_state"
	d.send(receipt)
	frame(2)
	d.send(computerReply(d.read("stop"), "stopped"))
	waitFor(t, 3*time.Second, func() bool { return !sess.Active() })
	snapshot := sess.Hub().Snapshot()
	if snapshot.Run.EndReason != "completed" || !strings.Contains(studioBody(snapshot), clarification) {
		t.Fatalf("expected a completed request for clarification, got %q", snapshot.Run.EndReason)
	}
	sess.mu.Lock()
	ref := sess.diveReference
	sess.mu.Unlock()
	if ref == nil || ref.run != run || ref.display != display || ref.goal != goal || !ref.click {
		t.Fatal("verified input and readback did not yield a fresh target reference")
	}
	delete(request, "single_click")
	request["clarified_click"], request["reference_run"] = true, run
	request["display_id"] = strings.Repeat("b", 32)
	computerRead(t, h.do("POST", path, studioBody(request)), 409, nil)
	request["display_id"] = display
	request["reference_run"] = "unrelated"
	computerRead(t, h.do("POST", path, studioBody(request)), 409, nil)
	request["reference_run"] = run
	computerRead(t, h.do("POST", path, studioBody(request)), 200, &next)
	sess.mu.Lock()
	task := sess.pendingComputer
	sess.mu.Unlock()
	if next.Ticket == "" || next.Ticket == first.Ticket || task == nil || task.ticket != next.Ticket ||
		!task.clarifiedClick || task.referenceRun != run || task.referenceGoal != goal {
		t.Fatal("fresh selection must retain only the user's goal under the clarified click scope")
	}
}

func TestDiveReferenceLifetime(t *testing.T) {
	key := activityKey{"owner", "pc"}
	r := &diveDisplays{active: map[activityKey]*diveConversation{}}
	d := &diveConversation{registry: r, key: key, session: "chat", id: "dive", agent: "a", run: "run", expires: time.Now().Add(time.Minute), timer: time.NewTimer(time.Minute), wake: make(chan struct{}, 1)}
	r.active[key] = d
	task := &computerTask{device: "pc", diveID: d.id, display: d, singleClick: true, run: d.run, route: "model", visual: true, control: true, vision: computerVision{fullDesktop: true, model: "vision"}}
	timing := &session.DiveTiming{RunID: "run", Outcome: "needs_target", Steps: []session.DiveStep{{Kind: "observe"}}}
	s := &Session{ID: "chat"}
	const goal = "请点一下那个菜单，看看有哪些选项"
	s.diveReference = task.completedReference("run", goal, timing)
	d.end("run", false)
	check := func(pc, route, vision string, click, expected bool) {
		t.Helper()
		value, ok := s.diveReferenceLocked("run", "dive", pc, route, vision, click, !click)
		if ok != expected || expected && value != goal || !expected && value != "" {
			t.Fatalf("wrong scope %v %v", ok, expected)
		}
	}
	check("pc", "model", "vision", true, true)
	check("pc", "model", "vision", false, true)
	check("other", "model", "vision", true, false)
	check("pc", "changed", "vision", true, false)
	check("pc", "model", "different", true, false)
	r.revoke("owner", "pc")
	if d.referenceGoal != "" {
		t.Fatal("cleared display retained a goal")
	}
	check("pc", "model", "vision", true, false)
}

func TestDiveReferenceUnconfirmed(t *testing.T) {
	tsk := &computerTask{device: "pc", diveID: "test", run: "r", visual: true, control: true, vision: computerVision{fullDesktop: true}}
	const goal = "点一下图标再看"
	for _, steps := range [][]session.DiveStep{
		{{Kind: "act"}, {Kind: "observe"}}, {{Kind: "observe"}, {Kind: "pause"}}, {{Kind: "observe", Status: "failed"}}, {{Kind: "act", Status: "failed"}, {Kind: "observe"}},
	} {
		if tsk.completedReference("r", goal, &session.DiveTiming{RunID: "r", Steps: steps}) != nil {
			t.Fatal("continued after uncertain or interrupted input")
		}
	}
	for _, text := range []string{"不要点击这个窗口", "点击删除", "双击图标", "按一下按钮", "点击图标再点一下按钮", "what is a folder?"} {
		ref := tsk.completedReference("r", text, &session.DiveTiming{RunID: "r", Steps: []session.DiveStep{{Kind: "observe"}}})
		if ref == nil || ref.click {
			t.Fatalf("unexpected input scope for %q", text)
		}
	}
}

// A failed decision is not an unverified input. A subsequent position
// correction is allowed only when the earlier delivery is accounted for.
func TestDiveRecoverDecisionFailure(t *testing.T) {
	t.Setenv("KIMI_API_KEY", "test-only")
	const goal = "帮我点一下左下角的图标，然后看看打开了哪几个文件夹"
	d := newComputerLab(t)
	h, _ := newStudioHarness(t, []llm.Response{toolTurn("computer", `{"action":"unknown"}`)}, d.enable, enableRealtimeVision)
	d.connectVersion(h, "pogo-win/19")
	_, sid := computerSession(t, h)
	sess := h.session(sid)
	request := clarifiedSelection(d.device)
	delete(request, "reference_run")
	delete(request, "clarified_click")
	request["single_click"] = true
	path := "/api/sessions/" + sid + "/computer-selection"
	var selected struct{ Ticket string }
	computerRead(t, h.do("POST", path, studioBody(request)), 200, &selected)
	run := computerPromptMessage(t, h, sid, selected.Ticket, 202, goal)
	d.channel(cu.ConnectPath, "pogo-win/19", d.read("control.open").ID)
	q := d.read("lease.request")
	g := computerReply(q, "lease.granted")
	g.Window, g.Capabilities, g.TTLMS, g.FullDesktop, g.DesktopFusion = "screen", q.Capabilities, 10000, true, true
	d.send(g)
	rtFrame(t, d, 1, protocol.NewID(), protocol.Node{Ref: "surface", Role: "Text", Name: "Desktop · Demo"})
	d.send(computerReply(d.read("stop"), "stopped"))
	waitFor(t, 3*time.Second, func() bool { return !sess.Active() })
	snap := sess.Hub().Snapshot()
	if snap.Run.EndReason != "computer_decision" || !strings.Contains(studioBody(snap), `"outcome":"failed"`) {
		t.Fatal("decision failure state missing", snap.Run.EndReason)
	}
	delete(request, "single_click")
	request["reference_run"] = run
	request["clarified_click"] = true
	computerRead(t, h.do("POST", path, studioBody(request)), 200, &selected)
}
