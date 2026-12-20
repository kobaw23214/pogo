package web

import (
	"context"
	"net/http"
	"testing"
	"time"

	cu "github.com/yosukeno/pogo/computeruse"
	"github.com/yosukeno/pogo/computeruse/protocol"
	rt "github.com/yosukeno/pogo/computeruse/realtime"
	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/tools"
)

// Synthetic transport on loopback. The scripted model deliberately answers
// before the quiet interval ends; a late repaint must discard even a reply
// that ignores cancellation. Neither a command nor finish can commit early.
func TestComputerFusionInferenceOverlap(t *testing.T) {
	t.Run("quiet", func(t *testing.T) { checkFusionOverlap(t, false) })
	t.Run("repaint", func(t *testing.T) { checkFusionOverlap(t, true) })
}

func TestComputerFusionSettlePause(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	task := &computerTask{ctx: ctx, realtime: rt.New(), live: computerLive{enabled: true, version: 1}}
	task.realtime.Present(1)
	task.vision.settlingUntil = time.Now().Add(time.Hour)
	req, _, finish := task.StartComputerTurn(ctx)
	done := make(chan bool, 1)
	go func() { done <- finish(true) }()
	task.mu.Lock()
	task.live.version++
	task.realtime.Pause()
	task.clearViewLocked()
	task.live.cancelModel()
	task.mu.Unlock()
	select {
	case ok := <-done:
		if ok || req.Err() == nil || !task.vision.settlingUntil.IsZero() {
			t.Fatal("provisional frame survived pause")
		}
	case <-time.After(time.Second):
		t.Fatal("pause blocked by settling")
	}
}

func checkFusionOverlap(t *testing.T, repaint bool) {
	t.Helper()
	d := newComputerLab(t)
	entered := make(chan int, 2)
	release := make(chan struct{})
	h := newHarness(t, func(n int) (llm.Response, error) {
		select {
		case entered <- n:
		case <-d.ctx.Done():
			return llm.Response{}, d.ctx.Err()
		}
		if n == 1 {
			select {
			case <-release:
			case <-d.ctx.Done():
				return llm.Response{}, d.ctx.Err()
			}
			return toolTurn("computer", `{"action":"switch_app","app":"Destination","text":"test"}`), nil
		}
		return toolTurn("computer", `{"action":"finish","text":"done"}`), nil
	}, d.enable, enableRealtimeVision)
	task, grant, sid, apps := fusionWorkspace(t, d, h)
	s := h.session(sid)
	// Age the actual matching notification as if uploading a full image.
	frame := func(seq int64, id string, active int) time.Time {
		t.Helper()
		changedView(d, grant, seq)
		waitFor(t, 2*time.Second, func() bool {
			task.mu.Lock()
			defer task.mu.Unlock()
			return task.vision.noticedRevision == seq
		})
		task.mu.Lock()
		task.vision.noticedAt = time.Now().Add(-fusionPreviewMin)
		due := task.vision.noticedAt.Add(visualSettle)
		task.mu.Unlock()
		rtFrame(t, d, seq, id,
			protocol.Node{Name: apps[active], Role: "ActiveApplication", Ref: "active"},
			protocol.Node{Name: apps[1-active], Role: "SwitchTarget", Actions: []string{"invoke"}, Ref: "switch" + id})
		select {
		case n := <-entered:
			if int64(n) != seq {
				t.Fatal("unexpected model decision", n)
			}
		case <-d.ctx.Done():
			t.Fatal("model did not start")
		}
		task.mu.Lock()
		pending := task.vision.settlingUntil
		task.mu.Unlock()
		if !pending.Equal(due) {
			t.Fatal("model did not overlap the exact notification interval")
		}
		t.Logf("revision %d, inference began with %v of settling left", seq, time.Until(due))
		return due
	}
	first := frame(1, "first", 0)
	if _, err := task.beginComputerCall(tools.ComputerRequest{Action: "switch_app"}); err != errObsoleteComputerCall {
		t.Fatal("provisional decision admitted")
	}
	if repaint {
		changedView(d, grant, 2)
		waitFor(t, time.Second, func() bool {
			task.mu.Lock()
			defer task.mu.Unlock()
			return task.realtime.Progress().Invalidated == 1
		})
	}
	close(release)
	if repaint {
		rtFrame(t, d, 2, "fresh",
			protocol.Node{Name: apps[0], Role: "ActiveApplication", Ref: "active"},
			protocol.Node{Name: apps[1], Role: "SwitchTarget", Actions: []string{"invoke"}, Ref: "switchfresh"})
	} else {
		act := d.read("act")
		if act.Op.Ref != "switchfirst" || time.Now().Before(first) {
			t.Fatal("unsafe early handoff")
		}
		d.send(computerReply(act, "accepted"))
		done := computerReply(act, "result")
		done.Status, done.Evidence = "verified", "ui_state"
		d.send(done)
		first = frame(2, "second", 1)
	}
	stop := d.read("stop")
	if !repaint && time.Now().Before(first) {
		t.Fatal("unsettled answer committed")
	}
	d.send(computerReply(stop, "stopped"))
	waitFor(t, 2*time.Second, func() bool { return !s.Active() })
	if h.calls() != 2 {
		t.Fatal("unexpected extra decisions", h.calls())
	}
}

func fusionWorkspace(t *testing.T, d *computerLab, h *harness) (*computerTask, protocol.Message, string, []string) {
	t.Helper()
	const version = "pogo-win/8"
	d.connectVersion(h, version)
	_, sid := computerSession(t, h)
	apps := []string{"Source", "Destination"}
	resp := make(chan *http.Response, 1)
	go func() {
		resp <- h.do("POST", "/api/sessions/"+sid+"/computer-selection", studioBody(map[string]any{
			"device": d.device, "realtime": true, "control": true, "visual": true, "continuous": true, "desktop_fusion": true, "apps": apps,
		}))
	}()
	query := d.read("desktop.query")
	snap := computerReply(query, "desktop.snapshot")
	snap.Apps = []protocol.DesktopApp{{Name: apps[0], Active: true}, {Name: apps[1]}}
	d.send(snap)
	var sel struct{ Ticket string }
	computerRead(t, <-resp, 200, &sel)
	s := h.session(sid)
	s.mu.Lock()
	task := s.pendingComputer
	s.mu.Unlock()
	computerMessage(t, h, sid, sel.Ticket, 202)
	open := d.read("control.open")
	d.channel(cu.ConnectPath, version, open.ID)
	q := d.read("lease.request")
	grant := computerReply(q, "lease.granted")
	grant.DesktopFusion = true
	grant.Window, grant.Capabilities, grant.TTLMS = "scope", q.Capabilities, q.TTLMS
	d.send(grant)

	return task, grant, sid, apps
}

// The last button is dispatched once, even when its first readback frame
// becomes stale. The inference clock excludes the discarded candidate, and
// never counts the host-only inter-step capture or the minimum preview age.
func TestComputerFusionTerminalOverlap(t *testing.T) {
	t.Run("fast upload", func(t *testing.T) { checkTerminalOverlap(t, false, false) })
	t.Run("repaint", func(t *testing.T) { checkTerminalOverlap(t, true, false) })
	t.Run("slow model", func(t *testing.T) { checkTerminalOverlap(t, false, true) })
	t.Run("late repaint", func(t *testing.T) { checkTerminalOverlap(t, true, true) })
}

func checkTerminalOverlap(t *testing.T, repaint, slow bool) {
	t.Helper()
	d := newComputerLab(t)
	started := make(chan time.Time, 1)
	release := make(chan struct{})
	h := newHarness(t, func(n int) (llm.Response, error) {
		if n == 1 {
			return toolTurn("computer", `{"action":"act","op":{"kind":"type","ref":"r1x1","text":"test"},"then":[{"kind":"click","ref":"r1x2"}],"report_after":true}`), nil
		}
		if n == 2 {
			started <- time.Now()
			select {
			case <-release:
			case <-d.ctx.Done():
				return llm.Response{}, d.ctx.Err()
			}
			return textTurn("first answer"), nil
		}
		return textTurn("fresh answer"), nil
	}, d.enable, enableRealtimeVision, func(c *Config) { c.MaxTurns = 12 })
	task, grant, sid, apps := fusionWorkspace(t, d, h)
	nodes := []protocol.Node{
		{Name: "Field", Role: "Edit", Ref: "edit", Actions: []string{"set_value"}, Bounds: []int{0, 0, 4, 3}},
		{Name: "Button", Role: "Button", Ref: "button", Actions: []string{"invoke"}, Bounds: []int{6, 0, 4, 4}},
		{Name: apps[0], Role: "ActiveApplication", Ref: "active"},
		{Name: apps[1], Role: "SwitchTarget", Actions: []string{"invoke"}, Ref: "other"},
	}
	// Without a matching notice, the initial frame must settle normally.
	for i, kind := range []string{"type", "click"} {
		rtFrame(t, d, int64(i+1), kind, nodes...)
		act := d.read("act")
		if act.Op.Kind != kind {
			t.Fatal("unexpected operation", act.Op.Kind)
		}
		d.send(computerReply(act, "accepted"))
		done := computerReply(act, "result")
		done.Status, done.Evidence = "verified", "ui_state"
		d.send(done)
	}
	changedView(d, grant, 3)
	waitFor(t, 2*time.Second, func() bool {
		task.mu.Lock()
		defer task.mu.Unlock()
		return task.vision.noticedRevision == 3 && task.workspace.reporting
	})
	task.mu.Lock()
	notice := task.vision.noticedAt
	task.mu.Unlock()
	rtFrame(t, d, 3, "readback", nodes...)
	var begin time.Time
	select {
	case begin = <-started:
	case <-d.ctx.Done():
		t.Fatal("no readback decision")
	}
	due := notice.Add(visualSettle)
	if begin.Before(notice.Add(fusionPreviewMin)) || !begin.Before(due) {
		t.Fatal("model started outside preview window", begin.Sub(notice))
	}
	state := task.ComputerState()
	if state.Phase != "result" || len(state.Actions) != 1 || state.Actions[0] != "finish" {
		t.Fatal("result not read-only")
	}
	// The same measured request is either shorter or longer than the
	// remaining window. Neither duration can count beyond that interval.
	if slow {
		time.Sleep(time.Until(due) + 90*time.Millisecond)
	} else {
		time.Sleep(30 * time.Millisecond)
	}
	if repaint {
		changedView(d, grant, 4)
		waitFor(t, time.Second, func() bool {
			task.mu.Lock()
			defer task.mu.Unlock()
			return task.realtime.Progress().Invalidated == 1
		})
	}
	close(release)
	if repaint {
		rtFrame(t, d, 4, "updated", nodes...)
	}
	stop := d.read("stop")
	if time.Now().Before(due) {
		t.Fatal("readback committed early")
	}
	d.send(computerReply(stop, "stopped"))
	s := h.session(sid)
	waitFor(t, 2*time.Second, func() bool { return !s.Active() })
	task.mu.Lock()
	st := task.stateLocked().Realtime
	task.mu.Unlock()
	if st.Actions != 2 || st.FastSteps != 1 || st.OverlapMS > st.DecisionMS {
		t.Fatalf("incorrect action or overlap totals %+v", st)
	}
	if repaint {
		if h.calls() != 3 || st.OverlapMS != 0 || st.Observations != 4 {
			t.Fatalf("stale candidate counted %+v", st)
		}
	} else if h.calls() != 2 || st.OverlapMS < 25 || st.OverlapMS > (visualSettle-fusionPreviewMin).Milliseconds() || st.Observations != 3 {
		t.Fatalf("missing measured overlap %+v", st)
	} else if slow && st.OverlapMS < due.Sub(begin).Milliseconds() {
		t.Fatalf("long request should overlap until the deadline %+v", st)
	}
	t.Logf("readback started %v after notice; overlap %dms, wait %dms", begin.Sub(notice), st.OverlapMS, st.WaitMS)
}
