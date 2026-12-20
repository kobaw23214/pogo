package web

import (
	"slices"
	"strings"
	"testing"
	"time"

	cu "github.com/yosukeno/pogo/computeruse"
	"github.com/yosukeno/pogo/computeruse/protocol"
	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/tools"
)

// Reuse the management channel and conversation, never a control socket,
// permission, device fence, image ticket, model proposal or operation.
func TestComputerDesktopInterruptedThenFreshTasks(t *testing.T) {
	t.Setenv("KIMI_API_KEY", "test-only")
	d := newComputerLab(t)
	h, capture := newStudioHarness(t, []llm.Response{
		toolTurn("computer", `{"action":"act","op":{"kind":"invoke","ref":"r1x2"}}`),
		toolTurn("computer", `{"action":"finish","text":"新任务已核对"}`),
		toolTurn("computer", `{"action":"finish","text":"下一条任务已核对"}`),
	}, d.enable, enableRealtimeVision)
	const version = "pogo-win/11"
	d.connectVersion(h, version)
	manager, conn := d.ws, d.conn
	_, sid := computerSession(t, h)
	sess := h.session(sid)
	var last protocol.Message
	var ticket string
	start := func(goal string) *liveLab {
		t.Helper()
		d.ws, d.conn = manager, conn
		a := admitComputer(t, h, sid, goal)
		if a.Computer == nil || !a.Computer.FullDesktop || a.Computer.Ticket == "" || a.Computer.Ticket == ticket {
			t.Fatal("missing fresh task")
		}
		ticket = a.Computer.Ticket
		d.channel(cu.ConnectPath, version, d.read("control.open").ID)
		q := d.read("lease.request")
		if !q.FullDesktop || q.Session != sid || q.Run == last.Run || q.Fence <= last.Fence || q.Lease == last.Lease {
			t.Fatal("stale grant or cross-session lease")
		}
		last = q
		grant := computerReply(q, "lease.granted")
		grant.Window, grant.Capabilities, grant.TTLMS = "screen", q.Capabilities, q.TTLMS
		grant.FullDesktop, grant.DesktopFusion = true, true
		d.send(grant)
		return &liveLab{d, h, sid, ticket}
	}
	seen := map[string]bool{}
	reject := func(code string) {
		t.Helper()
		q := d.read("observe")
		if q.Lease != last.Lease || q.Fence != last.Fence || q.Mode != "visual" || q.UploadTicket == "" || seen[q.UploadTicket] || seen[q.ID] {
			t.Fatal("reused or invalid read request")
		}
		seen[q.UploadTicket], seen[q.ID] = true, true
		d.send(protocol.Message{Type: "error", Conn: q.Conn, ID: protocol.NewID(), ReplyTo: q.ID, Code: code})
	}
	stop := func() {
		t.Helper()
		d.send(computerReply(d.read("stop"), "stopped"))
	}
	done := func(x *liveLab, reason string, calls int) computerState {
		t.Helper()
		waitFor(t, 3*time.Second, func() bool { return !sess.Active() && x.pulse().State == "stopped" })
		r := sess.hub.runBrief()
		_, _, histories, _ := capture.snapshot()
		end := "computer_control"
		if reason == "" {
			end = "completed"
		}
		if len(histories) != calls || r.Error != reason || r.EndReason != end {
			t.Fatalf("got %s/%q and %d model calls, want %s/%q and %d", r.EndReason, r.Error, len(histories), end, reason, calls)
		}
		return x.pulse()
	}

	for _, tc := range []struct {
		code, text string
		attempts   int
	}{
		{"TARGET_CHANGED", "桌面目标发生变化", 1},
		{"LOCKED", "电脑已锁定", 1},
		{"USER_STOP", "用户已停止电脑控制", 1},
		{"DESKTOP_PROTECTED", "当前桌面受保护", 1},
		{"DESKTOP_UNAVAILABLE", "未能获取当前桌面画面", 3},
		{"STALE_OBSERVATION", "桌面画面已失效", 3},
	} {
		x := start("打开上次私有应用")
		switch tc.code {
		case "USER_STOP":
			reject("DESKTOP_UNAVAILABLE")
			waitFor(t, time.Second, func() bool { return x.pulse().Realtime.Captures == 1 })
			d.presence(h, sid, ticket, "stop")
			stop()
		case "TARGET_CHANGED", "LOCKED":
			q := d.read("observe")
			d.send(protocol.Message{Type: "stop", ID: protocol.NewID(), Conn: q.Conn, Lease: q.Lease, Fence: q.Fence, Reason: tc.code})
			d.read("stopped")
		default:
			for range tc.attempts {
				reject(tc.code)
			}
			stop()
		}
		st := done(x, tc.code, 0)
		transcript := studioBody(sess.Hub().Snapshot())
		if st.Reason != tc.code || st.Realtime.Captures != tc.attempts || !strings.Contains(transcript, tc.text) || strings.Contains(transcript, "computer lease expired") {
			t.Fatalf("incorrect interruption %s: %+v", tc.code, st)
		}
	}

	x := start("打开目标应用")
	reject("DESKTOP_UNAVAILABLE")
	reject("STALE_OBSERVATION")
	rtFrame(t, d, 1, "restricted",
		protocol.Node{Ref: "surface", Role: "Text", Name: "Desktop · Protected view"},
		protocol.Node{Ref: "desktop_restricted", Role: "Text", Name: "Use Open or Focus only"},
		protocol.Node{Ref: "app_scan", Role: "Text", Name: "App list loading · observe again for more entries"},
		protocol.Node{Ref: "keyboard", Role: "Edit", Name: "private-field", Actions: []string{"set_value"}},
		protocol.Node{Ref: "unsafe", Role: "Button", Name: "private-button", Actions: []string{"invoke"}},
		protocol.Node{Ref: "safe", Role: "Button", Name: "Open · Fixture", Actions: []string{"invoke"}})
	op := d.read("act")
	if op.Op == nil || op.Op.Kind != "invoke" || op.Op.Ref != "safe" || op.Seq != 1 || op.Observation != "restricted" {
		t.Fatal("wrong operation on restricted desktop")
	}
	d.send(computerReply(op, "accepted"))
	reply := computerReply(op, "result")
	reply.Status, reply.Evidence = "verified", "ui_state"
	d.send(reply)
	reject("DESKTOP_UNAVAILABLE")
	rtFrame(t, d, 2, "after")
	stop()
	st := done(x, "", 2)
	if st.LastAction != "verified" || st.Realtime.Actions != 1 || st.Realtime.Captures != 5 || st.Realtime.Observations != 2 {
		t.Fatalf("unexpected recovery totals: %+v", st.Realtime)
	}
	x = start("打开下一条任务")
	rtFrame(t, d, 1, "new")
	stop()
	st = done(x, "", 3)
	if st.LastAction != "" || st.Realtime.Actions != 0 || st.Realtime.Captures != 1 {
		t.Fatal("inherited a previous action or observation")
	}
	_, _, histories, _ := capture.snapshot()
	modelView := studioBody(histories)
	if !strings.Contains(studioBody(histories[0]), "App list loading") || len(histories[0]) != 1 ||
		slices.ContainsFunc(histories[0][0].Content, func(b llm.Block) bool {
			return b.Type == llm.BlockImage || len(b.Images) != 0
		}) {
		t.Fatal("legacy surface exposed synthetic pixels or lost app loading hint")
	}
	if strings.Contains(modelView, "上次私有应用") || strings.Contains(modelView, "private-field") || strings.Contains(modelView, "private-button") ||
		strings.Contains(studioBody(histories[2]), "Open · Fixture") {
		t.Fatal("missing restriction or leaked private view across goals")
	}
}

func TestComputerDesktopRestrictedBindings(t *testing.T) {
	for _, marker := range []protocol.Node{
		{Ref: "desktop_restricted", Role: "Text", Name: "Use Open or Focus only"},
		{Ref: "surface", Role: "Text", Name: "Desktop · Protected view"},
		{Ref: "surface", Role: "Text", Name: "Desktop · No stable foreground"},
	} {
		w := workspace{desktop: true, enabled: true}
		o := cu.Observation{ID: "fresh", Frame: &protocol.Frame{FrameID: "frame", Width: 10, Height: 10}, Nodes: []protocol.Node{
			{Ref: "keyboard", Role: "Edit", Name: "Confirmed focused input", Actions: []string{"set_value"}},
			{Ref: "bad", Role: "Button", Name: "Open · Spoof", Bounds: []int{1, 1, 3, 3}, Actions: []string{"invoke"}},
			{Ref: "safe", Role: "Button", Name: "Focus · Fixture", Actions: []string{"invoke"}}, marker,
		}}
		data, err := w.present(o)
		checkComputer(t, err)
		task := computerTask{workspace: w}
		s := tools.ComputerState{View: w.view, Actions: []string{"act", "finish"}}
		task.desktopOperations(&s, []string{"point", "invoke", "set_value", "scroll"})
		if !s.View.DesktopRestricted || s.View.DesktopProtected != (marker.Name != "Desktop · No stable foreground") ||
			s.View.DesktopField || !slices.Equal(s.Operations, []string{"invoke"}) || strings.Contains(string(data), "Spoof") || strings.Contains(string(data), "Confirmed") {
			t.Fatal("unsafe operations or labels escaped the restricted view")
		}
		for _, op := range []protocol.Operation{{Kind: "click", X: 2, Y: 2}, {Kind: "press", Key: "enter", Ref: "keyboard"}, {Kind: "invoke", Ref: "bad"}, {Kind: "invoke", Ref: "safe"}} {
			if ok := w.admit(tools.ComputerRequest{Action: "act", Observation: o.ID, Op: &op}); ok != (op.Ref == "safe") {
				t.Fatalf("wrong admission %s/%s", op.Kind, op.Ref)
			}
		}
	}
}

func TestExpiredApplicationEntryIsOnlyAReport(t *testing.T) {
	task := computerTask{vision: computerVision{fullDesktop: true}, workspace: workspace{nodes: []protocol.Node{
		{Name: "Open · Suite 158.0", Ref: "launch", Role: "Button", Actions: []string{"invoke"}},
		{Name: "Focus · Suite", Ref: "focus", Role: "Button", Actions: []string{"invoke"}},
		{Name: "ordinary button", Ref: "other", Role: "Button", Actions: []string{"invoke"}},
	}}}
	for _, tc := range []struct {
		ref     string
		isEntry bool
	}{{"launch", true}, {"focus", true}, {"other", false}, {"missing", false}} {
		task.noteExpiredActionLocked(protocol.Operation{Kind: "invoke", Ref: tc.ref})
		if task.workspace.appEntryExpired != tc.isEntry || task.workspace.next != nil {
			t.Fatalf("unexpected binding for %q", tc.ref)
		}
	}
}

func TestComputerDesktopElevatedIdentityIsReadOnly(t *testing.T) {
	surface := protocol.Node{Ref: "surface", Role: "Text", Name: "Desktop · No stable foreground"}
	marker := protocol.Node{Ref: "desktop_restricted", Role: "Text", Name: "Use Open or Focus only"}
	label := protocol.Node{Ref: "elevated_foreground", Role: "Text", Name: "SampleApp"}
	w := workspace{desktop: true, enabled: true}
	obs := cu.Observation{ID: "fresh", Frame: &protocol.Frame{FrameID: "frame", Revision: 1, Width: 100, Height: 90}, Nodes: []protocol.Node{surface, marker, label}}
	data, err := w.present(obs)
	checkComputer(t, err)
	if !w.view.DesktopRestricted || w.view.ElevatedForeground != "SampleApp" || len(w.view.Refs) != 0 || strings.Contains(string(data), "SampleApp") || strings.Contains(string(data), "No stable foreground") {
		t.Fatalf("unexpected view %s %+v", data, w.view)
	}
	if w.admit(tools.ComputerRequest{Action: "act", Observation: obs.ID, Op: &protocol.Operation{Kind: "invoke", Ref: label.Ref}}) {
		t.Fatal("identity authorized an action")
	}
	for _, nodes := range [][]protocol.Node{{label}, {marker, label}, {surface, label}, {surface, marker, label, label}, {surface, marker, {Ref: label.Ref, Role: "Text", Name: "C:\\docs\\name"}}, {surface, marker, {Ref: label.Ref, Role: "Text", Name: "app", Actions: []string{"invoke"}}}, {surface, marker, {Ref: label.Ref, Role: "Text", Name: "secret_token"}}} {
		if elevatedApp(nodes) != "" {
			t.Fatal("untrusted name")
		}
	}
	obs.Nodes = []protocol.Node{surface, marker}
	_, err = w.present(obs)
	checkComputer(t, err)
	if w.view.ElevatedForeground != "" {
		t.Fatal("retained stale identity")
	}
}
