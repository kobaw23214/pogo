package web

import (
	"context"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	cu "github.com/yosukeno/pogo/computeruse"
	"github.com/yosukeno/pogo/computeruse/protocol"
	rt "github.com/yosukeno/pogo/computeruse/realtime"
	"github.com/yosukeno/pogo/config"
	"github.com/yosukeno/pogo/llm"
)

func TestComputerVisionPolicyAndContinuousInference(t *testing.T) {
	t.Setenv("ZHIPU_API_KEY", "test-key-vision")
	d := newComputerLab(t)
	yes, no := true, false
	h, cap := newStudioHarness(t, []llm.Response{
		toolTurn("computer", `{"action":"act","op":{"kind":"check","ref":"r1x1"}}`),
		toolTurn("computer", `{"action":"watch"}`),
		toolTurn("computer", `{"action":"finish","text":"observed change [p1]"}`),
	}, d.enable, func(c *Config) {
		c.MaxTurns = 15
		c.Citations = true
		config.SetCatalogForTest([]config.Model{
			{ID: "k3", Provider: "kimi", Vision: &no, ContextWindow: 200000},
			{ID: "vision", Provider: "zhipu", Vision: &yes, ContextWindow: 200000},
			{ID: "outside", Provider: "zhipu", Vision: &yes, ContextWindow: 200000},
		})
	})
	d.connectVersion(h, "pogo-win/7")
	a := postStudioAgent(t, h, studioAgentCapsBody("Vision", "ready", map[string]any{"tools": []string{"computer"}, "models": []string{"k3", "vision"}, "instructions": "preserved-role"}), 201)
	sid := startStudioConversation(t, h, a.ID)
	path := "/api/sessions/" + sid
	var list struct {
		Current string
		Models  []struct{ ID, Provider string }
	}
	computerRead(t, h.do("GET", path+"/computer-models", ""), 200, &list)
	if list.Current != "k3" || len(list.Models) != 1 || list.Models[0].ID != "vision" || list.Models[0].Provider != "zhipu" {
		t.Fatalf("leaked candidate %+v", list)
	}
	var sel struct{ Ticket string }
	choose := func(model string, live bool, status int) {
		computerRead(t, h.do("POST", path+"/computer-selection", studioBody(map[string]any{"device": d.device, "control": true, "realtime": live, "visual": true, "continuous": true, "vision_model": model})), status, &sel)
	}
	choose("outside", true, 403)
	choose("", true, 403)
	choose("k3", true, 403)
	choose("vision", false, 403)
	choose("vision", true, 200)
	computerMessage(t, h, sid, sel.Ticket, 202)
	x := &liveLab{d, h, sid, sel.Ticket}
	open := d.read("control.open")
	d.channel(cu.ConnectPath, "pogo-win/7", open.ID)
	q := d.read("lease.request")
	if q.Mode != "realtime" || !strings.HasPrefix(q.ModelRoute, "zhipu_vision_") {
		t.Fatal("wrong route", q.ModelRoute)
	}
	grant := computerReply(q, "lease.granted")
	grant.Window, grant.Capabilities, grant.TTLMS = "window", q.Capabilities, q.TTLMS
	d.send(grant)
	n := protocol.Node{Role: "CheckBox", Ref: "hidden", Name: "private-label", Actions: []string{"check", "uncheck"}, State: "unchecked", Bounds: []int{1, 1, 2, 2}}
	rtFrame(t, d, 1, "first", n)
	act := d.read("act")
	if act.Op.Kind != "check" || act.Op.Ref != "hidden" {
		t.Fatal("wrong control")
	}
	d.send(computerReply(act, "accepted"))
	done := computerReply(act, "result")
	done.Status, done.Evidence = "verified", "ui_state"
	d.send(done)
	n.State = "checked"
	n.Ref = "secret-second"
	transient := rtFrame(t, d, 2, "transient", n)
	changedView(d, transient, 3)
	changedView(d, transient, 4)
	frame := rtFrame(t, d, 4, "second", n)
	waitFor(t, time.Second*3, func() bool { return x.pulse().Realtime.Phase == "watching" })
	// A repaint burst returns to precisely the original pixels: the
	// fixture encodes the low byte of the sequence as a colour channel.
	// The observer should coalesce notices, skip the duplicate image,
	// then compare the eventual new view with the original baseline.
	for _, seq := range []int64{5, 6, 7, 260} {
		changedView(d, frame, seq)
	}
	n.Ref = "duplicate"
	repeated := rtFrame(t, d, 260, "duplicate", n)
	time.Sleep(65 * time.Millisecond)
	if p := x.pulse().Realtime; p.Phase != "watching" || p.Decisions != 2 {
		t.Fatalf("a repaint spent a model call: %+v", p)
	}
	changedView(d, repeated, 261)
	changedView(d, repeated, 262)
	n.Ref = "secret-last"
	rtFrame(t, d, 262, "third", n)
	d.send(computerReply(d.read("stop"), "stopped"))
	waitFor(t, time.Second*3, func() bool { return !h.session(sid).Active() })
	st := x.pulse().Realtime
	if st.Captures != 5 || st.Observations != 3 || st.WaitMS == 0 || st.Actions != 1 || st.Waits != 1 ||
		st.Decisions != 3 || st.Samples != 4 || st.Invalidated != 0 || st.VisionModel != "vision" {
		t.Fatalf("lost sample metrics %+v", st)
	}
	if h.session(sid).Model().Model != "k3" {
		t.Fatal("primary switched")
	}
	systems, _, histories, extras := cap.snapshot()
	if len(histories) != 3 || len(histories[2]) != 1 || !strings.Contains(systems[0], "preserved-role") || !strings.Contains(studioBody(extras), "disabled") {
		t.Fatal("missing dedicated decision")
	}
	for i, marker := range []string{"watch calls=0, frames supplied=1", "watch calls=0, frames supplied=1", "watch calls=1, frames supplied=2"} {
		if !slices.ContainsFunc(histories[i][0].Content, func(b llm.Block) bool { return strings.Contains(b.Text, marker) }) {
			t.Fatalf("missing observation context %q", marker)
		}
	}
	var pics []string
	for _, b := range histories[2][0].Content {
		if b.Type == llm.BlockImage {
			if b.ImageRef != "" {
				t.Fatal("wire ref sent to model")
			}
			pics = append(pics, b.DataURL)
		}
	}
	if len(pics) != 2 || pics[0] == pics[1] || pics[0] == "" || !slices.ContainsFunc(histories[1][0].Content, func(b llm.Block) bool { return b.DataURL == pics[0] }) {
		t.Fatal("previous and current images missing or reordered")
	}
	data, err := os.ReadFile(h.session(sid).store.Path())
	checkComputer(t, err)
	for _, v := range []string{string(data), studioBody(h.session(sid).Hub().Snapshot())} {
		if strings.Contains(v, "data:image/") || strings.Contains(v, "private-label") || strings.Contains(v, "secret-second") || strings.Contains(v, "test-key-vision") {
			t.Fatal("private data leaked")
		}
	}
}

func TestComputerVisionProfilePreservesConfiguration(t *testing.T) {
	for _, field := range []string{"enable_thinking", "reasoning_effort", "thinking"} {
		c := config.Resolved{Model: "vision", Provider: "kimi", MaxTokens: 333, ExtraBody: map[string]any{field: "custom"}}
		v := visionProfile(c)
		if v.MaxTokens != 333 || len(v.OptionalBody) != 0 || len(v.ExtraBody) != 1 || v.ExtraBody[field] != "custom" {
			t.Fatal(field)
		}
	}
	src := config.Resolved{Provider: "zhipu", Model: "v", ExtraBody: map[string]any{"temperature": 0}}
	v := visionProfile(src)
	if len(src.ExtraBody) != 1 || len(v.ExtraBody) != 2 || len(v.OptionalBody) != 1 || v.MaxTokens != 1024 {
		t.Fatal("profile mutation")
	}
}

func continuousGrant(t *testing.T, d *computerLab, h *harness, control bool) *liveLab {
	t.Helper()
	version := "pogo-win/6"
	if control {
		version = "pogo-win/7"
	}
	d.connectVersion(h, version)
	_, sid := computerSession(t, h)
	var sel struct{ Ticket string }
	computerRead(t, h.do("POST", "/api/sessions/"+sid+"/computer-selection", studioBody(map[string]any{"device": d.device, "control": control, "realtime": true, "visual": true, "continuous": true})), 200, &sel)
	x := &liveLab{d, h, sid, sel.Ticket}
	computerMessage(t, h, sid, sel.Ticket, 202)
	open := d.read("control.open")
	d.channel(cu.ConnectPath, version, open.ID)
	req := d.read("lease.request")
	grant := computerReply(req, "lease.granted")
	grant.Window, grant.Capabilities, grant.TTLMS = "window", req.Capabilities, req.TTLMS
	d.send(grant)
	return x
}

func TestComputerContinuousReadDuringRepaint(t *testing.T) {
	for _, tc := range []struct {
		name, first        string
		waits, invalidated int
	}{
		{"changes before watch", `{"action":"watch"}`, 1, 0},
		{"superseded single-frame answer", `{"action":"finish","text":"old only"}`, 0, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := newComputerLab(t)
			release := make(chan struct{}, 2)
			defer close(release)
			h := newHarness(t, func(n int) (llm.Response, error) {
				if n <= 2 {
					<-release
				}
				if n == 1 {
					return toolTurn("computer", tc.first), nil
				}
				return toolTurn("computer", `{"action":"finish","text":"ordered readings"}`), nil
			}, d.enable, enableRealtimeVision)
			x := continuousGrant(t, d, h, false)
			node := protocol.Node{Ref: "label", Name: "sample", Role: "Text"}
			initial := rtFrame(t, d, 1, "transient", node)
			changedView(d, initial, 2)
			changedView(d, initial, 3)
			frame := rtFrame(t, d, 3, "first", node)
			waitFor(t, 2*time.Second, func() bool { return h.calls() == 1 })
			// Changes arrive while the model is still choosing a watch
			// or trying to finish based on a single stale observation.
			changedView(d, frame, 4)
			changedView(d, frame, 5)
			waitFor(t, time.Second, func() bool { return x.pulse().Realtime.Latest == 5 })
			release <- struct{}{}
			frame = rtFrame(t, d, 5, "second", node)
			waitFor(t, 2*time.Second, func() bool { return h.calls() == 2 })
			changedView(d, frame, 6)
			changedView(d, frame, 7)
			waitFor(t, time.Second, func() bool { return x.pulse().Realtime.Latest == 7 })
			release <- struct{}{}
			d.send(computerReply(d.read("stop"), "stopped"))
			waitFor(t, time.Second*2, func() bool { return !h.session(x.sid).Active() })
			st := x.pulse().Realtime
			if st.Actions != 0 || st.Waits != tc.waits || st.Invalidated != tc.invalidated || st.Presented != 5 || st.Observations != 2 || st.Decisions != 2 || st.Samples != 3 {
				t.Fatalf("lost comparison or duplicate inference %+v", st)
			}
		})
	}
}

func TestComputerContinuousStaleControlNeverDispatched(t *testing.T) {
	d := newComputerLab(t)
	release := make(chan struct{}, 1)
	defer close(release)
	h := newHarness(t, func(n int) (llm.Response, error) {
		if n == 1 {
			<-release
			return toolTurn("computer", `{"action":"act","op":{"kind":"check","ref":"r1x1"}}`), nil
		}
		return toolTurn("computer", `{"action":"finish","text":"not dispatched"}`), nil
	}, d.enable, enableRealtimeVision)
	x := continuousGrant(t, d, h, true)
	node := protocol.Node{Role: "CheckBox", Ref: "hidden", Name: "checkbox", Actions: []string{"check", "uncheck"}, State: "unchecked", Bounds: []int{1, 1, 2, 2}}
	first := rtFrame(t, d, 1, "first", node)
	waitFor(t, 2*time.Second, func() bool { return h.calls() == 1 })
	changedView(d, first, 2)
	changedView(d, first, 3)
	waitFor(t, time.Second, func() bool { return x.pulse().Realtime.Latest == 3 })
	release <- struct{}{}
	// The only permitted next request is a fresh observation.
	node.Ref = "current"
	rtFrame(t, d, 3, "new", node)
	d.send(computerReply(d.read("stop"), "stopped"))
	waitFor(t, 2*time.Second, func() bool { return !h.session(x.sid).Active() })
	st := x.pulse().Realtime
	if st.Actions != 0 || st.Invalidated != 1 || st.Presented != 3 || st.Samples != 2 {
		t.Fatalf("stale write or incorrect refresh %+v", st)
	}
}

func TestComputerContinuousWaitDeadlineAndRevocation(t *testing.T) {
	lease := &cu.Lease{}
	task := &computerTask{lease: lease, realtime: rt.New()}
	task.vision.wake = make(chan struct{}, 1)
	task.realtime.Present(1)
	task.realtime.Watch()
	task.vision.signal() // A coalesced wake must not reset the deadline.
	if seq, err := task.waitForImage(t.Context(), lease, rt.Watching, 1, time.Now().Add(5*time.Millisecond)); seq != 0 || err != nil {
		t.Fatalf("wait deadline returned a revision %d %v", seq, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := task.waitForImage(ctx, lease, rt.Watching, 1, time.Now().Add(time.Second)); err != context.Canceled {
		t.Fatal("observer kept waiting after cancellation", err)
	}
	task.realtime.Pause()
	if _, err := task.waitForImage(t.Context(), lease, rt.Watching, 1, time.Now().Add(time.Second)); err != errObsoleteComputerCall {
		t.Fatal("old wait survived pause", err)
	}
}

func TestComputerWatchPauseDropsTemporalContext(t *testing.T) {
	d := newComputerLab(t)
	h, cap := newStudioHarness(t, []llm.Response{
		toolTurn("computer", `{"action":"watch"}`),
		toolTurn("computer", `{"action":"finish","text":"fresh only"}`),
	}, d.enable, enableRealtimeVision)
	x := continuousGrant(t, d, h, false)
	rtFrame(t, d, 1, "before", protocol.Node{Ref: "label", Name: "private-before", Role: "Text"})
	waitFor(t, time.Second*2, func() bool { return x.pulse().Realtime.Phase == "watching" })
	x.command(1, "pause", "", 200)
	x.ack("pause")
	x.wait("paused", 3)
	x.command(3, "steer", "only fresh", 200)
	x.command(4, "resume", "", 200)
	x.ack("resume")
	rtFrame(t, d, 2, "after", protocol.Node{Ref: "label", Name: "private-after", Role: "Text"})
	d.send(computerReply(d.read("stop"), "stopped"))
	waitFor(t, time.Second*2, func() bool { return !h.session(x.sid).Active() })
	_, _, views, _ := cap.snapshot()
	if len(views) != 2 {
		t.Fatal("extra inference", len(views))
	}
	last := views[1][len(views[1])-1].Content[0]
	if len(last.Images) != 1 || !strings.Contains(last.Text, "private-after") || strings.Contains(last.Text, "private-before") {
		t.Fatal("old frame survived")
	}
}
