package web

import (
	"context"
	"errors"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/yosukeno/pogo/computeruse/protocol"
	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/tools"
)

type liveLab struct {
	*computerLab
	h           *harness
	sid, ticket string
}

func (d *liveLab) command(revision int, action, text string, want int) computerState {
	d.t.Helper()
	req := map[string]any{"ticket": d.ticket, "revision": revision, "action": action}
	if text != "" {
		req["text"] = text
	}
	var r computerState
	var body any
	if want == 200 {
		body = &r
	}
	computerRead(d.t, d.h.do("POST", "/api/sessions/"+d.sid+"/computer-control", studioBody(req)), want, body)
	return r
}
func (d *liveLab) pulse() computerState {
	d.t.Helper()
	var r computerState
	computerRead(d.t, d.h.do("POST", "/api/sessions/"+d.sid+"/computer-presence", studioBody(map[string]string{"ticket": d.ticket})), 200, &r)
	return r
}
func (d *liveLab) ack(mode string) {
	d.t.Helper()
	q := d.read("lease.control")
	if q.Mode != mode || q.Window != "window" {
		d.t.Fatal("wrong lease control")
	}
	r := computerReply(q, "lease.controlled")
	r.Window, r.Mode = q.Window, q.Mode
	d.send(r)
}
func (d *liveLab) wait(state string, rev int) {
	d.t.Helper()
	waitFor(d.t, 2*time.Second, func() bool { r := d.pulse(); return r.State == state && r.Revision == rev })
}
func (d *liveLab) observed(id, label string) {
	d.t.Helper()
	q := d.read("observe")
	r := computerReply(q, "observed")
	r.Window, r.Observation, r.ValidMS = q.Window, id, 10000
	r.Nodes = []protocol.Node{{Ref: "r1", Name: label, Role: "Edit", Actions: []string{"set_value"}}}
	d.send(r)
}

func TestComputerLivePauseDuringInference(t *testing.T) {
	d := newComputerLab(t)
	thinking, oldAnswer := make(chan struct{}), make(chan struct{})
	h := newHarness(t, func(n int) (llm.Response, error) {
		switch n {
		case 1:
			return toolTurn("computer", `{"action":"observe"}`), nil
		case 2:
			close(thinking)
			// Even a provider that returns a late, actionable response must
			// not publish it or see stale window data again.
			select {
			case <-oldAnswer:
			case <-d.ctx.Done():
			}
			return toolTurn("computer", `{"action":"act","observation":"obs1","op":{"kind":"set_value","ref":"r1","text":"obsolete"}}`), nil
		case 3:
			r := toolTurn("computer", `{"action":"observe"}`)
			r.Message.Content[0].ID = "recheck"
			return r, nil
		case 4:
			r := toolTurn("computer", `{"action":"act","observation":"obs2","op":{"kind":"set_value","ref":"r1","text":"绿茶"}}`)
			r.Message.Content[0].ID = "new_edit"
			return r, nil
		}
		return textTurn("done"), nil
	}, d.enable)
	d.connectVersion(h, "pogo-win/2")
	a, sid := computerSession(t, h)
	_, other := computerSession(t, h)
	x := liveLab{d, h, sid, d.selectPC(h, sid, true)}
	x.command(1, "pause", "", 409)
	computerMessage(t, h, sid, x.ticket, 202)
	d.grant(a, sid, "tree", "set_value")
	x.observed("obs1", "old-private-label")
	select {
	case <-thinking:
	case <-d.ctx.Done():
		t.Fatal("never started")
	}
	x.wait("active", 1)
	wrong := x
	wrong.sid = other
	wrong.command(1, "pause", "", 404)
	wrong.sid = sid
	wrong.ticket = "bad"
	wrong.command(1, "pause", "", 404)
	x.command(1, "steer", "stale", 409)
	x.command(1, "pause", "forbidden", 400)
	if r := x.command(1, "pause", "", 200); r.State != "pausing" || r.Revision != 2 {
		t.Fatal(r)
	}
	x.command(2, "resume", "", 409)
	x.ack("pause")
	x.wait("paused", 3)
	x.command(3, "steer", "换\n行", 400)
	x.command(3, "steer", strings.Repeat("好", 513), 400)
	x.command(3, "steer", " ", 400)
	const edit = "只改成绿茶，别保存"
	if r := x.command(3, "steer", edit, 200); r.State != "paused" || r.Edits != 1 || r.Revision != 4 {
		t.Fatal(r)
	}
	x.command(3, "steer", "重复", 409)
	x.command(3, "resume", "", 409)
	if r := x.command(4, "resume", "", 200); r.State != "resuming" {
		t.Fatal(r)
	}
	x.ack("resume")
	x.wait("active", 6)
	close(oldAnswer)
	x.observed("obs2", "new-private-label")
	q := d.read("act")
	if q.Op.Text != "绿茶" || q.Observation != "obs2" || q.Seq != 1 {
		t.Fatal("superseded action reached Windows")
	}
	d.send(computerReply(q, "accepted"))
	if r := x.command(6, "pause", "", 200); r.State != "pausing" {
		t.Fatal(r)
	}
	x.command(7, "resume", "", 409)
	done := computerReply(q, "result")
	done.Status, done.Evidence = "verified", "ui_state"
	d.send(done)
	x.ack("pause")
	x.wait("paused", 8)
	if r := x.pulse(); r.LastAction != "verified" {
		t.Fatal("lost in-flight receipt")
	}
	x.command(8, "resume", "", 200)
	x.ack("resume")
	d.send(computerReply(d.read("stop"), "stopped"))
	s := h.session(sid)
	waitFor(t, 3*time.Second, func() bool { return !s.Active() })
	raw, err := os.ReadFile(s.store.Path())
	checkComputer(t, err)
	if !strings.Contains(string(raw), edit) {
		t.Fatal("operator correction absent from conversation")
	}
	for _, v := range []string{"old-private-label", "new-private-label", "obsolete", x.ticket} {
		if strings.Contains(string(raw), v) {
			t.Fatal("private content escaped")
		}
	}
	x.command(10, "resume", "", 403)
}

func TestComputerLivePauseWhileConnectingAndStop(t *testing.T) {
	d := newComputerLab(t)
	h, _ := newStudioHarness(t, []llm.Response{toolTurn("computer", `{"action":"observe"}`), textTurn("stopped")}, d.enable)
	d.connectVersion(h, "pogo-win/2")
	_, sid := computerSession(t, h)
	x := liveLab{d, h, sid, d.selectPC(h, sid, true)}
	computerMessage(t, h, sid, x.ticket, 202)
	q := d.read("lease.request")
	x.wait("connecting", 1)
	x.command(1, "pause", "", 200)
	r := computerReply(q, "lease.granted")
	r.Capabilities, r.TTLMS, r.Window = q.Capabilities, q.TTLMS, "window"
	d.send(r)
	x.ack("pause")
	x.wait("paused", 3)
	x.command(3, "steer", "should not run", 200)
	d.presence(h, sid, x.ticket, "stop")
	d.send(computerReply(d.read("stop"), "stopped"))
	s := h.session(sid)
	waitFor(t, 2*time.Second, func() bool { return !s.Active() && x.pulse().State == "stopped" })
	x.command(4, "resume", "", http.StatusForbidden)
	if strings.Contains(studioBody(s.Hub().Snapshot()), "should not run") {
		t.Fatal("discarded edit survived stop")
	}
}

func TestComputerLiveBlocksUncommittedCalls(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	task := &computerTask{ctx: ctx, cancel: cancel, live: computerLive{enabled: true, version: 1}}
	model, _, finish := task.StartComputerTurn(ctx)
	task.mu.Lock()
	task.live.cancelModel()
	task.live.version++
	task.mu.Unlock()
	if model.Err() == nil || finish(false) {
		t.Fatal("inference was not superseded")
	}
	for _, action := range []string{"release", "act", "observe", "fill"} {
		if _, err := task.beginComputerCall(tools.ComputerRequest{Action: action}); !errors.Is(err, errObsoleteComputerCall) {
			t.Fatal(action)
		}
	}
}
