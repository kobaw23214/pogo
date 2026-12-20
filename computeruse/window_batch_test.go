package computeruse

import (
	"errors"
	"slices"
	"testing"

	"github.com/yosukeno/pogo/computeruse/protocol"
)

func TestWindowBatchAuthorization(t *testing.T) {
	for _, v := range []string{"pogo-win/18", "pogo-win-test/18", "pogo-win/19", "pogo-win-test/19", "pogo-win/20", "pogo-win-test/20"} {
		if !SupportsWindowBatch(v) || !SupportsPreview(v) || !SupportsIndependentVision(v) || !SupportsSystemShortcuts(v) || !SupportsFullDesktop(v) {
			t.Fatal("missing v18 support", v)
		}
	}
	for _, v := range []string{"pogo-win/17", "pogo-win-test/17", "pogo-win/018", "pogo-win/18.0", "pogo-win-test/18 ", "pogo-win/21"} {
		if SupportsWindowBatch(v) {
			t.Fatal("unexpected version", v)
		}
	}
	r := newRealtimeLab(t, "pogo-win/17")
	b := r.binding
	b.CloseVisible, b.FullDesktop, b.DesktopFusion = true, true, true
	if _, err := r.Acquire(r.ctx, b); !errors.Is(err, ErrUnsupported) {
		t.Fatal("v17 accepted batch", err)
	}
	for _, change := range []func(*Binding){
		func(b *Binding) { b.FullDesktop = false },
		func(b *Binding) { b.DesktopFusion = false },
		func(b *Binding) { b.Realtime = false },
		func(b *Binding) { b.DesktopOverview = true },
		func(b *Binding) { b.Workspace = []string{"X", "Y"} },
		func(b *Binding) { b.Capabilities = []string{"tree", "image"} },
		func(b *Binding) { b.Capabilities = []string{"tree", "invoke"} },
		func(b *Binding) { b.Capabilities = []string{"image", "invoke"} },
	} {
		candidate := b
		change(&candidate)
		if _, err := r.Acquire(r.ctx, candidate); !errors.Is(err, ErrDenied) {
			t.Fatal("invalid scope", err)
		}
	}
	// Refusals must leave no control challenge. A normal v17 desktop run
	// still works, but cannot invoke a forged batch helper.
	r.binding.FullDesktop, r.binding.DesktopFusion = true, true
	checkLab(t, r.acquire(r.binding.Capabilities))
	if r.lease.CloseVisible() {
		t.Fatal("ordinary grant gained batch access")
	}
	for i, nodes := range [][]protocol.Node{
		{{Ref: "opaque", Role: "Button", Name: "Close visible window", Actions: []string{"invoke"}}},
		{{Ref: "window_batch", Role: "Text", Name: "ready:1"}, {Ref: "opaque", Role: "Button", Name: "Other", Actions: []string{"invoke"}}},
	} {
		view, err := r.observe(int64(i+1), nil, nodes...)
		checkLab(t, err)
		if rec, err := r.lease.Act(r.ctx, view.ID, protocol.Operation{Kind: "invoke", Ref: "opaque"}); !errors.Is(err, ErrDenied) || rec.ActionID != "" {
			t.Fatal("unauthorized button dispatched", err)
		}
	}
	r.stop()
}

func TestWindowBatchExactEcho(t *testing.T) {
	for _, request := range []bool{false, true} {
		r := newRealtimeLab(t, "pogo-win/18")
		b := r.binding
		b.DesktopFusion, b.FullDesktop, b.CloseVisible = true, true, request
		done := make(chan error, 1)
		go func() { l, err := r.Acquire(r.ctx, b); r.lease = l; done <- err }()
		open := r.read(r.manager, "control.open")
		r.control = r.connect(ConnectPath, open.ID)
		q := r.read(r.control, "lease.request")
		if q.CloseVisible != request || !q.FullDesktop || !q.DesktopFusion || q.Mode != "realtime" ||
			request && !slices.Equal(q.Capabilities, []string{"tree", "image", "invoke"}) {
			t.Fatal("batch request did not match host selection")
		}
		m := rtReply(q, "lease.granted")
		m.DesktopFusion, m.FullDesktop, m.CloseVisible = true, true, !request
		m.Capabilities, m.Window, m.TTLMS = []string{"tree", "image", "invoke"}, "window", q.TTLMS
		r.send(r.control, m)
		if err := <-done; !errors.Is(err, ErrProtocol) || r.lease != nil {
			t.Fatal("scope mismatch was accepted", err)
		}
	}
}

func windowBatchLab(t *testing.T) *realtimeLab {
	t.Helper()
	return windowActionLab(t, "pogo-win/18", "")
}

func windowActionLab(t *testing.T, version, action string) *realtimeLab {
	t.Helper()
	r := newRealtimeLab(t, version)
	r.binding.FullDesktop, r.binding.DesktopFusion = true, true
	r.binding.CloseVisible, r.binding.WindowAction = action == "", action
	checkLab(t, r.acquire([]string{"tree", "image", "invoke"}))
	if r.lease.CloseVisible() != (action == "") || r.lease.WindowAction() != action || !r.lease.SupportsControl() {
		t.Fatal("missing dedicated scope or controls")
	}
	return r
}

func batchNodes(name, ref string) []protocol.Node {
	nodes := []protocol.Node{{Ref: "surface", Role: "Text", Name: "Desktop · Window batch"}, {Ref: "window_batch", Role: "Text", Name: name}}
	if ref != "" {
		nodes = append(nodes, protocol.Node{Ref: ref, Role: "Button", Name: "Close visible window", Actions: []string{"invoke"}})
	}
	return nodes
}

func TestWindowBatchIndividualReceipts(t *testing.T) {
	for _, tc := range []struct{ version, action, label string }{
		{"pogo-win/18", "", "Close visible window"},
		{"pogo-win/19", "", "Close visible window"},
		{"pogo-win/19", "close_folders", "Close folder window"},
		{"pogo-win/19", "minimize_folders", "Minimize folder window"},
		{"pogo-win/19", "minimize_visible", "Minimize visible window"},
	} {
		t.Run(tc.version+"/"+tc.label, func(t *testing.T) {
			testWindowBatchReceipts(t, windowActionLab(t, tc.version, tc.action), tc.label)
		})
	}
}

func testWindowBatchReceipts(t *testing.T, r *realtimeLab, label string) {
	nodesFor := func(marker, ref string) []protocol.Node {
		nodes := batchNodes(marker, ref)
		nodes[len(nodes)-1].Name = label
		return nodes
	}
	l := r.lease
	denied := func(id string, op protocol.Operation, want error) {
		t.Helper()
		if rc, err := l.Act(r.ctx, id, op); !errors.Is(err, want) || rc.ActionID != "" {
			t.Fatalf("unexpected dispatch %+v: %+v %v", op, rc, err)
		}
	}
	if _, err := l.Observe(r.ctx); !errors.Is(err, ErrDenied) {
		t.Fatal("semantic observation accepted", err)
	}
	view, err := r.observe(1, nil, nodesFor("ready:2", "old")...)
	checkLab(t, err)
	old := protocol.Operation{Kind: "invoke", Ref: "old"}
	for _, op := range []protocol.Operation{
		{Kind: "invoke", Ref: "window_batch"}, {Kind: "invoke", Ref: "other"}, {Kind: "invoke", Ref: "old", Text: "other"},
		{Kind: "click", FrameID: view.Frame.FrameID, X: 1, Y: 1}, {Kind: "hotkey", Ref: "keyboard", Key: "alt+tab"},
		{Kind: "type", Ref: "keyboard", Text: "input"}, {Kind: "press", Ref: "keyboard", Key: "escape"},
	} {
		denied(view.ID, op, ErrDenied)
	}
	r.send(r.control, r.notice(2))
	select {
	case <-l.Changes():
	case <-r.ctx.Done():
		t.Fatal("missing invalidation")
	}
	denied(view.ID, old, ErrStale)
	view, err = r.observe(2, nil, nodesFor("ready:2", "old")...)
	checkLab(t, err)
	r.pause(true, 3)
	denied(view.ID, old, ErrDenied)
	r.pause(false, 4)
	denied(view.ID, old, ErrStale)
	var actions []string
	for i, step := range []struct{ marker, ref string }{{"ready:2", "first"}, {"ready:1", "second"}} {
		view, err := r.observe(int64(5+i), nil, nodesFor(step.marker, step.ref)...)
		checkLab(t, err)
		denied(view.ID, old, ErrDenied)
		op := protocol.Operation{Kind: "invoke", Ref: step.ref}
		result := make(chan outcome, 1)
		go func() { rc, err := l.Act(r.ctx, view.ID, op); result <- outcome{receipt: rc, err: err} }()
		q := r.read(r.control, "act")
		if q.Seq != int64(i+1) || q.Observation != view.ID || q.Op == nil || *q.Op != op || slices.Contains(actions, q.ActionID) {
			t.Fatal("wrong single-window dispatch")
		}
		r.send(r.control, rtReply(q, "accepted"))
		ack := rtReply(q, "result")
		ack.Status, ack.Evidence = "verified", "ui_state"
		r.send(r.control, ack)
		if rc := <-result; rc.err != nil || rc.receipt.Status != "verified" || rc.receipt.ActionID != q.ActionID {
			t.Fatal("missing individual receipt", rc)
		}
		actions = append(actions, q.ActionID)
		denied(view.ID, op, ErrStale)
		// A new observation and new button alone do not prove progress.
		repeated, err := r.observe(int64(5+i), nil, nodesFor(step.marker, "reissued")...)
		checkLab(t, err)
		denied(repeated.ID, protocol.Operation{Kind: "invoke", Ref: "reissued"}, ErrDenied)
		old = op
	}
	for i, marker := range []string{"blocked:1", "done:0", "ready:0", "ready:17"} {
		view, err := r.observe(int64(7+i), nil, nodesFor(marker, "spoof")...)
		checkLab(t, err)
		denied(view.ID, protocol.Operation{Kind: "invoke", Ref: "spoof"}, ErrDenied)
	}
	r.stop()
	for _, id := range actions {
		rc, err := r.Reconcile(r.ctx, r.binding.Principal, r.binding.Device, id)
		checkLab(t, err)
		if rc.Status != "verified" || rc.ActionID != id {
			t.Fatal("receipt did not survive stop", rc)
		}
	}
}

func TestWindowBatchLockRetiresTarget(t *testing.T) {
	r := windowBatchLab(t)
	view, err := r.observe(1, nil, batchNodes("ready:1", "only")...)
	checkLab(t, err)
	r.send(r.control, protocol.Message{Type: "presence", ID: protocol.NewID(), Conn: r.lease.p.conn, State: "locked"})
	stop := r.read(r.control, "stop")
	if stop.Reason != "LOCKED" {
		t.Fatal("unexpected stop", stop.Reason)
	}
	// The stop barrier must hold before the node even acknowledges it.
	if rc, err := r.lease.Act(r.ctx, view.ID, protocol.Operation{Kind: "invoke", Ref: "only"}); !errors.Is(err, ErrExpired) || rc.ActionID != "" {
		t.Fatal("retired target reused", err)
	}
	r.send(r.control, rtReply(stop, "stopped"))
	select {
	case <-r.lease.Done():
	case <-r.ctx.Done():
		t.Fatal("lease not retired")
	}
}

func TestWindowBatchRequiresCompleteObservation(t *testing.T) {
	a := &reservation{lease: &Lease{closeVisible: true}, fullDesktop: true, caps: []string{"tree", "image", "invoke"},
		observed: protocol.Message{Frame: &protocol.Frame{Revision: 1}, Nodes: batchNodes("ready:1", "ok"), Truncated: true}}
	if a.permits(protocol.Operation{Kind: "invoke", Ref: "ok"}) {
		t.Fatal("truncated observation accepted")
	}
}

func TestWindowBatchNoRetryAfterUnconfirmedClose(t *testing.T) {
	for _, status := range []string{"not_executed", "verified", "stopped"} {
		t.Run(status, func(t *testing.T) {
			r := windowBatchLab(t)
			v, err := r.observe(1, nil, batchNodes("ready:2", "first")...)
			checkLab(t, err)
			done := make(chan outcome, 1)
			go func() {
				rc, err := r.lease.Act(r.ctx, v.ID, protocol.Operation{Kind: "invoke", Ref: "first"})
				done <- outcome{receipt: rc, err: err}
			}()
			q := r.read(r.control, "act")
			r.send(r.control, rtReply(q, "accepted"))
			if status == "stopped" {
				r.stop()
				if out := <-done; !errors.Is(out.err, ErrUnknown) || out.receipt.Status != "unknown" || out.receipt.ActionID != q.ActionID {
					t.Fatal("lost interrupted receipt", out)
				}
				return
			}
			ack := rtReply(q, "result")
			ack.Status = status
			if status == "verified" {
				ack.Evidence = "application_receipt"
			}
			r.send(r.control, ack)
			if out := <-done; out.err != nil || out.receipt.Status != status || out.receipt.ActionID != q.ActionID {
				t.Fatal("lost device result", out)
			}
			next, err := r.observe(2, nil, batchNodes("ready:1", "next")...)
			checkLab(t, err)
			if rc, err := r.lease.Act(r.ctx, next.ID, protocol.Operation{Kind: "invoke", Ref: "next"}); !errors.Is(err, ErrDenied) || rc.ActionID != "" {
				t.Fatal("advanced without a verified window close", rc, err)
			}
			r.stop()
		})
	}
}

func TestWindowActionVersionAndAdmission(t *testing.T) {
	for _, version := range []string{"pogo-win/19", "pogo-win-test/19", "pogo-win/20", "pogo-win-test/20"} {
		if !SupportsWindowActions(version) || !SupportsWindowBatch(version) || !SupportsPreview(version) {
			t.Fatal(version)
		}
	}
	for _, version := range []string{"pogo-win/18", "pogo-win-test/18", "pogo-win/019", "pogo-win/19.0", "pogo-win-test/19 ", "pogo-win/21"} {
		if SupportsWindowActions(version) {
			t.Fatal("unsupported", version)
		}
	}
	r := newRealtimeLab(t, "pogo-win/18")
	b := r.binding
	b.WindowAction = "close_folders"
	b.FullDesktop, b.DesktopFusion = true, true
	if _, err := r.Acquire(r.ctx, b); !errors.Is(err, ErrUnsupported) {
		t.Fatal("downgraded scoped action", err)
	}
	for _, change := range []func(*Binding){
		func(b *Binding) { b.WindowAction = "close_visible" },
		func(b *Binding) { b.WindowAction = "minimize_visible " },
		func(b *Binding) { b.CloseVisible = true },
		func(b *Binding) { b.FullDesktop = false },
		func(b *Binding) { b.DesktopFusion = false },
		func(b *Binding) { b.Realtime = false },
		func(b *Binding) { b.Capabilities = []string{"tree", "image"} },
		func(b *Binding) { b.Capabilities = []string{"tree", "invoke"} },
	} {
		candidate := b
		change(&candidate)
		if _, err := r.Acquire(r.ctx, candidate); !errors.Is(err, ErrDenied) {
			t.Fatal("invalid scope was not rejected at admission", err)
		}
	}
	r.binding.DesktopFusion, r.binding.FullDesktop = true, true
	checkLab(t, r.acquire(r.binding.Capabilities))
	if r.lease.CloseVisible() || r.lease.WindowAction() != "" {
		t.Fatal("ordinary grant widened")
	}
	for i, label := range []string{"Close folder window", "Minimize folder window", "Minimize visible window"} {
		node := protocol.Node{Role: "Button", Ref: "opaque", Name: label, Actions: []string{"invoke"}}
		obs, err := r.observe(int64(i+1), nil, node)
		checkLab(t, err)
		if rc, err := r.lease.Act(r.ctx, obs.ID, protocol.Operation{Kind: "invoke", Ref: node.Ref}); !errors.Is(err, ErrDenied) || rc.ActionID != "" {
			t.Fatal("unauthorized action", label, err)
		}
	}
	r.stop()
}

func TestWindowActionExactEcho(t *testing.T) {
	for _, tc := range []struct {
		version        string
		legacy         bool
		request, reply string
		replyLegacy    bool
	}{
		{"pogo-win/18", true, "", "close_folders", false},
		{"pogo-win/19", false, "", "minimize_visible", false},
		{"pogo-win/19", false, "close_folders", "", false},
		{"pogo-win/19", false, "close_folders", "", true},
		{"pogo-win/19", false, "minimize_folders", "close_folders", false},
		{"pogo-win/19", false, "minimize_folders", "minimize_visible", false},
	} {
		r := newRealtimeLab(t, tc.version)
		b := r.binding
		b.FullDesktop, b.DesktopFusion, b.CloseVisible, b.WindowAction = true, true, tc.legacy, tc.request
		done := make(chan error, 1)
		go func() { l, err := r.Acquire(r.ctx, b); r.lease = l; done <- err }()
		o := r.read(r.manager, "control.open")
		r.control = r.connect(ConnectPath, o.ID)
		q := r.read(r.control, "lease.request")
		if q.WindowAction != tc.request || q.CloseVisible != tc.legacy || tc.request != "" && !slices.Equal(q.Capabilities, []string{"tree", "image", "invoke"}) {
			t.Fatal("request drift", tc)
		}
		m := rtReply(q, "lease.granted")
		m.FullDesktop, m.DesktopFusion, m.CloseVisible, m.WindowAction = true, true, tc.replyLegacy, tc.reply
		m.Capabilities, m.Window, m.TTLMS = []string{"tree", "image", "invoke"}, "window", q.TTLMS
		r.send(r.control, m)
		if err := <-done; !errors.Is(err, ErrProtocol) || r.lease != nil {
			t.Fatalf("accepted mismatched grant: %+v %v", tc, err)
		}
	}
}
