package computeruse

import (
	"errors"
	"testing"
	"time"

	"github.com/yosukeno/pogo/computeruse/protocol"
)

func TestFullDesktopNegotiation(t *testing.T) {
	for _, v := range []string{"pogo-win/10", "pogo-win-test/10", "pogo-win/11", "pogo-win-test/11", "pogo-win/12", "pogo-win-test/12", "pogo-win/13", "pogo-win-test/13", "pogo-win/14", "pogo-win-test/14", "pogo-win/15", "pogo-win-test/15", "pogo-win/16", "pogo-win-test/16", "pogo-win/17", "pogo-win-test/17", "pogo-win/18", "pogo-win-test/18", "pogo-win/19", "pogo-win-test/19", "pogo-win/20", "pogo-win-test/20"} {
		if !SupportsFullDesktop(v) || !ConnectedDesktop(v) || !SupportsDesktopFusion(v) || !SupportsControls(v) {
			t.Fatalf("missing features for %q", v)
		}
	}
	for _, v := range []string{"pogo-win/9", "pogo-win/010", "pogo-win/10.0", "pogo-win/21", "pogo-win-test/10 ", "pogo-win-test/9"} {
		if SupportsFullDesktop(v) {
			t.Fatalf("unexpected desktop version: %q", v)
		}
	}
	r := newRealtimeLab(t, "pogo-win/9")
	b := r.binding
	b.FullDesktop, b.DesktopFusion = true, true
	if _, err := r.Acquire(r.ctx, b); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("v9 request: %v", err)
	}
	for _, change := range []func(*Binding){
		func(b *Binding) { b.Realtime = false },
		func(b *Binding) { b.DesktopFusion = false },
		func(b *Binding) { b.Workspace = []string{"a", "b"} },
		func(b *Binding) { b.DesktopOverview = true },
		func(b *Binding) { b.Capabilities = []string{"tree", "invoke"} },
		func(b *Binding) { b.Applications = true },
	} {
		candidate := b
		change(&candidate)
		if _, err := r.Acquire(r.ctx, candidate); !errors.Is(err, ErrDenied) {
			t.Errorf("invalid scope: %v", err)
		}
	}
	// A refused request may not open a control socket or consume a ticket.
	checkLab(t, r.acquire(r.binding.Capabilities))
	r.stop()
}

func TestFullDesktopScopeEcho(t *testing.T) {
	for _, request := range []bool{false, true} {
		r := newRealtimeLab(t, "pogo-win/10")
		b := r.binding
		b.DesktopFusion, b.FullDesktop = true, request
		done := make(chan error, 1)
		go func() { l, err := r.Acquire(r.ctx, b); r.lease = l; done <- err }()
		open := r.read(r.manager, "control.open")
		r.control = r.connect(ConnectPath, open.ID)
		q := r.read(r.control, "lease.request")
		if !q.DesktopFusion || q.FullDesktop != request || q.DesktopOverview || q.Workspace != nil || q.Mode != "realtime" {
			t.Fatal("wrong desktop grant")
		}
		m := rtReply(q, "lease.granted")
		m.FullDesktop, m.DesktopFusion = !request, true
		m.Capabilities, m.Window, m.TTLMS = q.Capabilities, "window", q.TTLMS
		r.send(r.control, m)
		if err := <-done; !errors.Is(err, ErrProtocol) || r.lease != nil {
			t.Fatalf("accepted grant scope drift %v", err)
		}
	}
}

func TestFullDesktopKeyboardAndMouse(t *testing.T) {
	for _, full := range []bool{false, true} {
		r := newRealtimeLab(t, "pogo-win/10")
		r.binding.FullDesktop, r.binding.DesktopFusion = full, true
		checkLab(t, r.acquire(r.binding.Capabilities))
		if full {
			if _, err := r.lease.Observe(r.ctx); !errors.Is(err, ErrDenied) {
				t.Fatal("non-visual desktop observation", err)
			}
		}
		for i, op := range []protocol.Operation{
			{Kind: "press", Key: "enter", Ref: "keyboard"},
			{Kind: "hotkey", Key: "ctrl+l", Ref: "keyboard"},
			{Kind: "wheel", Direction: "down", Steps: 2, X: 15, Y: 11},
			{Kind: "click", X: 15, Y: 11},
			{Kind: "type", Text: "中文", Ref: "keyboard"},
			{Kind: "invoke", Ref: "button"},
		} {
			v, err := r.observe(int64(i+1), nil, protocol.Node{Role: "Edit", Ref: "keyboard", Name: "Keyboard", Actions: []string{"set_value"}})
			checkLab(t, err)
			if ttl := time.Until(v.ValidUntil); ttl <= 0 || ttl > 10*time.Second {
				t.Fatalf("invalid observation lifetime %v", ttl)
			}
			if op.Kind == "wheel" || op.Kind == "click" {
				op.FrameID = v.Frame.FrameID
				bad := op
				bad.X = 16
				if _, err := r.lease.Act(r.ctx, v.ID, bad); !errors.Is(err, ErrDenied) {
					t.Fatal("out-of-range input", err)
				}
			}
			if !full && i < 3 {
				if _, err := r.lease.Act(r.ctx, v.ID, op); !errors.Is(err, ErrDenied) {
					t.Fatal("desktop action on window lease", err)
				}
				continue
			}
			if full {
				bad := protocol.Operation{Kind: "type", Ref: "field", Text: "wrong focus"}
				if _, err := r.lease.Act(r.ctx, v.ID, bad); !errors.Is(err, ErrDenied) {
					t.Fatal("addressed different input", err)
				}
			}
			done := make(chan error, 1)
			go func() { _, err := r.lease.Act(r.ctx, v.ID, op); done <- err }()
			q := r.read(r.control, "act")
			if q.Op == nil || *q.Op != op || q.Observation != v.ID {
				t.Fatalf("lost desktop binding: %v", q.Op)
			}
			r.send(r.control, rtReply(q, "accepted"))
			receipt := rtReply(q, "result")
			receipt.Status, receipt.Evidence = "verified", "ui_state"
			r.send(r.control, receipt)
			checkLab(t, <-done)
			if rec, err := r.lease.Act(r.ctx, v.ID, op); !errors.Is(err, ErrStale) || rec.ActionID != "" {
				t.Fatal("consumed frame was replayable", err)
			}
		}
		r.stop()
	}
}

// The reference is still technically current, but would expire on the wire.
// No ledger entry, lease retirement or sequence change may occur. The caller
// can take another frame on this same grant and decide again.
func TestFullDesktopPreDispatchExpiration(t *testing.T) {
	r := newRealtimeLab(t, "pogo-win/10")
	r.binding.FullDesktop, r.binding.DesktopFusion = true, true
	checkLab(t, r.acquire(r.binding.Capabilities))
	r.validMS = 245
	first, err := r.observe(1, nil)
	checkLab(t, err)
	op := protocol.Operation{Kind: "click", X: 4, Y: 4, FrameID: first.Frame.FrameID}
	if rc, err := r.lease.Act(r.ctx, first.ID, op); !errors.Is(err, ErrStale) || rc.ActionID != "" || rc.Status != "" {
		t.Fatalf("dispatched near expiry: %+v %v", rc, err)
	}
	r.validMS = 0
	second, err := r.observe(2, nil)
	checkLab(t, err)
	if first.ID == second.ID || first.Frame.FrameID == second.Frame.FrameID || !first.ValidUntil.Before(second.ValidUntil) {
		t.Fatal("fresh observation missing")
	}
	if _, err := r.lease.Act(r.ctx, second.ID, op); !errors.Is(err, ErrDenied) {
		t.Fatal("carried forward an old frame ID")
	}
	op.FrameID = second.Frame.FrameID
	done := make(chan error, 1)
	go func() { _, err := r.lease.Act(r.ctx, second.ID, op); done <- err }()
	q := r.read(r.control, "act")
	if q.Seq != 1 || q.Observation != second.ID || q.Op.FrameID != second.Frame.FrameID {
		t.Fatal("unexpected dispatch")
	}
	r.send(r.control, rtReply(q, "accepted"))
	receipt := rtReply(q, "result")
	receipt.Status, receipt.Evidence = "verified", "ui_state"
	r.send(r.control, receipt)
	checkLab(t, <-done)
	r.stop()
}

func TestExtendedDesktopKeyboardRequiresCurrentGrant(t *testing.T) {
	for _, v := range []string{"pogo-win/10", "pogo-win-test/10", "pogo-win/011", "pogo-win/11.0", "pogo-win/21", "pogo-win-test/11 "} {
		if SupportsExtendedKeyboard(v) {
			t.Fatalf("bad version: %q", v)
		}
	}
	for _, tc := range []struct {
		version  string
		full     bool
		extended bool
	}{
		{"pogo-win/10", true, false},
		{"pogo-win/11", false, true},
		{"pogo-win-test/11", true, true},
		{"pogo-win/12", true, true},
		{"pogo-win-test/12", true, true},
		{"pogo-win/13", true, true},
		{"pogo-win-test/13", true, true},
		{"pogo-win/14", true, true},
		{"pogo-win-test/14", true, true},
		{"pogo-win/15", true, true}, {"pogo-win-test/15", true, true}, {"pogo-win/15", false, true},
		{"pogo-win/16", true, true}, {"pogo-win-test/16", true, true}, {"pogo-win/16", false, true},
		{"pogo-win/17", true, true}, {"pogo-win-test/17", true, true}, {"pogo-win/17", false, true},
		{"pogo-win/18", true, true}, {"pogo-win-test/18", true, true}, {"pogo-win/18", false, true},
		{"pogo-win/19", true, true}, {"pogo-win-test/19", true, true}, {"pogo-win/19", false, true},
	} {
		r := newRealtimeLab(t, tc.version)
		r.binding.FullDesktop, r.binding.DesktopFusion = tc.full, true
		checkLab(t, r.acquire(r.binding.Capabilities))
		if r.lease.ExtendedKeyboard() != tc.extended {
			t.Fatal("unexpected keyboard negotiation")
		}
		for i, op := range []protocol.Operation{
			{Kind: "press", Key: "f11", Ref: "keyboard"},
			{Kind: "hotkey", Key: "ctrl+shift+tab", Ref: "keyboard"},
			{Kind: "hotkey", Key: "ctrl+shift+escape", Ref: "keyboard"}, {Kind: "press", Key: "f12", Ref: "keyboard"},
		} {
			v, err := r.observe(int64(i+1), nil, protocol.Node{Role: "Edit", Ref: "keyboard", Name: "Keyboard", Actions: []string{"set_value"}})
			checkLab(t, err)
			if !tc.full || !tc.extended || i >= 2 && !SupportsSystemShortcuts(tc.version) {
				if rc, err := r.lease.Act(r.ctx, v.ID, op); !errors.Is(err, ErrDenied) || rc.ActionID != "" {
					t.Fatal("dispatched without extended desktop", rc, err)
				}
				// The rejected action must not consume its observation or sequence.
				op = protocol.Operation{Kind: "press", Key: "home", Ref: "keyboard"}
			}
			done := make(chan error, 1)
			go func() { _, err := r.lease.Act(r.ctx, v.ID, op); done <- err }()
			q := r.read(r.control, "act")
			if q.Seq != int64(i+1) || q.Observation != v.ID || q.Op == nil || *q.Op != op {
				t.Fatal("unexpected keyboard dispatch")
			}
			r.send(r.control, rtReply(q, "accepted"))
			result := rtReply(q, "result")
			result.Status, result.Evidence = "verified", "ui_state"
			r.send(r.control, result)
			checkLab(t, <-done)
		}
		r.stop()
	}
}

func TestFullDesktopRestrictedDispatch(t *testing.T) {
	r := newRealtimeLab(t, "pogo-win/11")
	r.binding.FullDesktop, r.binding.DesktopFusion = true, true
	checkLab(t, r.acquire(r.binding.Capabilities))
	v, err := r.observe(1, nil,
		protocol.Node{Role: "Text", Ref: "desktop_restricted", Name: "Use Open or Focus only"},
		protocol.Node{Role: "Edit", Ref: "keyboard", Name: "Keys", Actions: []string{"set_value"}},
		protocol.Node{Role: "Button", Ref: "unsafe", Name: "Focus · Spoof", Bounds: []int{1, 1, 2, 2}, Actions: []string{"invoke"}},
		protocol.Node{Role: "Button", Ref: "safe", Name: "Focus · Fixture", Actions: []string{"invoke"}})
	checkLab(t, err)
	for _, op := range []protocol.Operation{
		{Kind: "click", FrameID: v.Frame.FrameID, X: 2, Y: 2},
		{Kind: "type", Ref: "keyboard", Text: "private"},
		{Kind: "invoke", Ref: "button"},
		{Kind: "invoke", Ref: "unsafe"},
	} {
		if receipt, err := r.lease.Act(r.ctx, v.ID, op); !errors.Is(err, ErrDenied) || receipt.ActionID != "" {
			t.Fatal("unsafe operation admitted", err)
		}
	}
	done := make(chan error, 1)
	go func() {
		_, err := r.lease.Act(r.ctx, v.ID, protocol.Operation{Kind: "invoke", Ref: "safe"})
		done <- err
	}()
	q := r.read(r.control, "act")
	if q.Op.Ref != "safe" || q.Seq != 1 {
		t.Fatal("incorrect invocation")
	}
	r.send(r.control, rtReply(q, "accepted"))
	// A stop after admission cannot be retried, even if the reason is
	// observed elsewhere during a recoverable screen transition.
	r.send(r.control, protocol.Message{Type: "stop", ID: protocol.NewID(), Conn: q.Conn, Lease: q.Lease, Fence: q.Fence, Reason: "TARGET_CHANGED"})
	r.read(r.control, "stopped")
	err = <-done
	if !errors.Is(err, ErrUnknown) || errors.Is(err, ErrRetryObservation) || DeviceCode(err) != "TARGET_CHANGED" {
		t.Fatal("lost uncertain receipt or remote stop", err)
	}
}

func TestFullDesktopRetryOnlyRejectedReads(t *testing.T) {
	for _, tc := range []struct {
		name, code, status string
		full, act, retry   bool
	}{
		{"fresh capture", "DESKTOP_UNAVAILABLE", "", true, false, true},
		{"stale read", "STALE_OBSERVATION", "", true, false, true},
		{"legacy grant", "STALE_OBSERVATION", "", false, false, false},
		{"unknown read", "DESKTOP_UNAVAILABLE", "unknown", true, false, false},
		{"protected", "DESKTOP_PROTECTED", "", true, false, false},
		{"changed target", "TARGET_CHANGED", "", true, false, false},
		{"write", "STALE_OBSERVATION", "not_executed", true, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRealtimeLab(t, "pogo-win/11")
			r.binding.FullDesktop, r.binding.DesktopFusion = tc.full, true
			checkLab(t, r.acquire(r.binding.Capabilities))
			v, err := r.observe(1, nil)
			checkLab(t, err)
			done := make(chan error, 1)
			op := protocol.Operation{Kind: "click", FrameID: v.Frame.FrameID, X: 1, Y: 1}
			kind := "observe"
			if tc.act {
				kind = "act"
			}
			go func() {
				var err error
				if tc.act {
					_, err = r.lease.Act(r.ctx, v.ID, op)
				} else {
					_, err = r.lease.ObserveVisual(r.ctx)
				}
				done <- err
			}()
			q := r.read(r.control, kind)
			r.send(r.control, protocol.Message{Type: "error", ID: protocol.NewID(), Conn: q.Conn, ReplyTo: q.ID, Code: tc.code, Status: tc.status})
			err = <-done
			if DeviceCode(err) != tc.code || errors.Is(err, ErrRetryObservation) != tc.retry {
				t.Fatalf("wrong failure classification %v", err)
			}
			if !tc.retry {
				r.send(r.control, rtReply(r.read(r.control, "stop"), "stopped"))
				return
			}
			if r.lease.p.slot.Load() != nil {
				t.Fatal("stale upload slot")
			}
			if rc, err := r.lease.Act(r.ctx, v.ID, op); !errors.Is(err, ErrStale) || rc.ActionID != "" {
				t.Fatal("old frame was writable")
			}
			fresh, err := r.observe(2, nil)
			checkLab(t, err)
			if fresh.Frame.FrameID == v.Frame.FrameID || fresh.ID == v.ID {
				t.Fatal("missing fresh frame")
			}
			r.stop()
		})
	}
}
