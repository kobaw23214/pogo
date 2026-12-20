package computeruse_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	cu "github.com/yosukeno/pogo/computeruse"
	"github.com/yosukeno/pogo/computeruse/ledger"
	"github.com/yosukeno/pogo/computeruse/protocol"
	"nhooyr.io/websocket"
)

const managedVersion = "pogo-win/3"

func splitSetup(t *testing.T) *faultNode {
	t.Helper()
	n := faultSetup(t)
	_ = n.ws.CloseNow()
	n.waitDetached()
	return n
}

func (n *faultNode) incoming(path, version, login, state string, caps []string, accepted bool) *faultNode {
	n.t.Helper()
	ws, _, err := websocket.Dial(n.ctx, strings.TrimSuffix(n.url, cu.ConnectPath)+path, &websocket.DialOptions{HTTPClient: n.client, Subprotocols: []string{protocol.Subprotocol}})
	faultCheck(n.t, err)
	n.t.Cleanup(func() { _ = ws.CloseNow() })
	c := *n
	c.ws = ws
	h := protocol.Message{Type: "hello", ID: protocol.NewID(), Device: n.b.Device, Login: login, ClientVersion: version, Capabilities: caps, State: state}
	c.send(h)
	if !accepted {
		if _, _, err := ws.Read(n.ctx); err == nil || n.ctx.Err() != nil {
			n.t.Fatalf("unexpected acceptance or timeout: %v", err)
		}
		n.waitDetached()
		return nil
	}
	w := c.read("welcome")
	if w.Conn == n.conn || w.ReplyTo != h.ID {
		n.t.Fatal("cross-channel welcome")
	}
	c.conn = w.Conn
	return &c
}

func (n *faultNode) awaitStatus(state string, busy, connected bool) {
	n.t.Helper()
	for {
		devices, err := n.g.Devices(n.b.Principal)
		faultCheck(n.t, err)
		if len(devices) == 1 {
			d := devices[0]
			if d.State == state && d.Managed && d.Busy == busy && d.ControlConnected == connected && d.LiveControl && slices.Equal(d.Capabilities, n.b.Capabilities) {
				return
			}
		}
		select {
		case <-n.ctx.Done():
			n.t.Fatalf("wrong management status: %+v", devices)
		case <-time.After(time.Millisecond):
		}
	}
}

func (n *faultNode) manage() *faultNode {
	n.t.Helper()
	m := n.incoming(cu.ManagementPath, managedVersion, protocol.NewID(), "ready", n.b.Capabilities, true)
	m.awaitStatus("ready", false, false)
	return m
}

func (m *faultNode) presence(state string) {
	m.send(protocol.Message{Type: "presence", ID: protocol.NewID(), Conn: m.conn, State: state})
}
func (m *faultNode) attachControl(id string) *faultNode {
	m.t.Helper()
	return m.incoming(cu.ConnectPath, managedVersion, id, "ready", m.b.Capabilities, true)
}

func (n *faultNode) expectClosed(code websocket.StatusCode) {
	n.t.Helper()
	_, _, err := n.ws.Read(n.ctx)
	if err == nil || n.ctx.Err() != nil || (code > 0 && websocket.CloseStatus(err) != code) {
		n.t.Fatalf("control close=%v, want %v", err, code)
	}
	n.waitDetached()
}

func (m *faultNode) splitAcquire(run string, check func(protocol.Message)) (*faultNode, *cu.Lease) {
	m.t.Helper()
	b := m.b
	b.Run = run
	var p *faultNode
	l, err := faultRPC(m, "control.open", func() (*cu.Lease, error) { return m.g.Acquire(m.ctx, b) }, func(q protocol.Message) {
		m.awaitStatus("ready", true, false)
		if check != nil {
			check(q)
		}
		p = m.attachControl(q.ID)
		req := p.read("lease.request")
		if req.Run != run || req.Conn == m.conn || req.Agent != m.b.Agent || req.Principal != m.b.Principal {
			m.t.Fatal("binding drift")
		}
		r := faultReply(req, "lease.granted")
		r.Window, r.Capabilities, r.TTLMS = "window", req.Capabilities, req.TTLMS
		p.send(r)
	})
	faultCheck(m.t, err)
	m.awaitStatus("ready", true, true)
	return p, l
}

func (p *faultNode) splitStop(l *cu.Lease) {
	p.t.Helper()
	_, err := faultRPC(p, "stop", func() (int, error) { return 0, l.Stop(p.ctx) }, func(q protocol.Message) { p.send(faultReply(q, "stopped")) })
	faultCheck(p.t, err)
	p.expectClosed(websocket.StatusNormalClosure)
	p.awaitStatus("ready", false, false)
}

func TestManagedTakeoverAndFreshControl(t *testing.T) {
	m := splitSetup(t).manage()
	p, l := m.splitAcquire("first", nil)
	p.control(l, "pause")
	p.control(l, "resume")
	stop := protocol.Message{Type: "stop", ID: protocol.NewID(), Conn: p.conn, Reason: "USER_TAKEOVER"}
	_, err := faultRPC(p, "observe", func() (cu.Observation, error) { return l.Observe(m.ctx) }, func(q protocol.Message) {
		stop.Lease, stop.Fence = q.Lease, q.Fence
		p.send(stop)
		r := p.read("stopped")
		if r.ReplyTo != stop.ID || r.Fence != stop.Fence {
			t.Fatal("missing local stop acknowledgment")
		}
	})
	if !errors.Is(err, cu.ErrExpired) {
		t.Fatalf("observe=%v", err)
	}
	p.expectClosed(websocket.StatusNormalClosure)
	if !l.StopConfirmed() || l.RemoteStopReason() != "USER_TAKEOVER" {
		t.Fatal("lost takeover")
	}
	m.awaitStatus("ready", false, false)
	m.presence("ready")
	next, b := m.splitAcquire("second", nil)
	if next.conn == p.conn || b.Fence() <= l.Fence() {
		t.Fatal("control reused")
	}
	if _, err := l.Observe(m.ctx); err == nil {
		t.Fatal("stale handle usable")
	}
	next.splitStop(b)
	_ = m.ws.CloseNow()
	m.waitDetached()
}

func TestManagedControlBoundToOpen(t *testing.T) {
	n := splitSetup(t)
	n.incoming(cu.ManagementPath, "pogo-win/2", "test", "ready", n.b.Capabilities, false)
	n.incoming(cu.ConnectPath, managedVersion, protocol.NewID(), "ready", n.b.Capabilities, false)
	m := n.manage()
	m.incoming(cu.ManagementPath, managedVersion, protocol.NewID(), "ready", n.b.Capabilities, false)
	m.incoming(cu.ConnectPath, "pogo-win/2", "test", "ready", n.b.Capabilities, false)
	b := m.b
	b.Principal = "another"
	if _, err := m.g.Acquire(m.ctx, b); !errors.Is(err, cu.ErrOffline) {
		t.Fatal("foreign open")
	}
	var used string
	p, l := m.splitAcquire("one", func(q protocol.Message) {
		used = q.ID
		if _, err := m.g.Acquire(m.ctx, m.b); !errors.Is(err, cu.ErrBusy) {
			t.Fatal("concurrent demand")
		}
		m.incoming(cu.ConnectPath, managedVersion, protocol.NewID(), "ready", m.b.Capabilities, false)
		m.incoming(cu.ConnectPath, "pogo-win-test/3", q.ID, "ready", m.b.Capabilities, false)
		m.incoming(cu.ConnectPath, managedVersion, q.ID, "ready", []string{"tree"}, false)
		m.incoming(cu.ConnectPath, managedVersion, q.ID, "locked", m.b.Capabilities, false)
	})
	m.incoming(cu.ConnectPath, managedVersion, used, "ready", m.b.Capabilities, false)
	if _, err := m.g.Acquire(m.ctx, m.b); !errors.Is(err, cu.ErrBusy) {
		t.Fatal("overlapping lease")
	}
	p.splitStop(l)
	p, l = m.splitAcquire("two", func(q protocol.Message) {
		if q.ID == used {
			t.Fatal("nonce reused")
		}
		m.incoming(cu.ConnectPath, managedVersion, used, "ready", m.b.Capabilities, false)
	})
	p.splitStop(l)
	_ = m.ws.CloseNow()
	m.waitDetached()
}

func TestManagedLockAndReconnect(t *testing.T) {
	m := splitSetup(t).manage()
	p, l := m.splitAcquire("one", nil)
	m.presence("locked")
	p.expectClosed(0)
	m.awaitStatus("locked", false, false)
	if _, err := m.g.Acquire(m.ctx, m.b); !errors.Is(err, cu.ErrDenied) {
		t.Fatal("locked client accepted")
	}
	m.presence("ready")
	m.awaitStatus("ready", false, false)
	if _, err := l.Observe(m.ctx); err == nil {
		t.Fatal("unlock revived old lease")
	}
	p, l = m.splitAcquire("two", nil)
	_ = m.ws.CloseNow()
	m.waitDetached()
	p.expectClosed(0)
	if _, err := m.g.Acquire(m.ctx, m.b); !errors.Is(err, cu.ErrOffline) {
		t.Fatal("lost manager accepted")
	}
	m = m.manage()
	if _, err := l.Observe(m.ctx); err == nil {
		t.Fatal("reconnect revived old lease")
	}
	p, next := m.splitAcquire("three", nil)
	p.splitStop(next)
	faultCheck(t, m.g.Revoke(m.b.Principal, m.b.Device))
	m.expectClosed(websocket.StatusPolicyViolation)
}

func TestManagedCancelledOpening(t *testing.T) {
	m := splitSetup(t).manage()
	ctx, cancel := context.WithCancel(m.ctx)
	defer cancel()
	var login string
	_, err := faultRPC(m, "control.open", func() (*cu.Lease, error) { return m.g.Acquire(ctx, m.b) }, func(q protocol.Message) { login = q.ID; cancel() })
	if !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	m.awaitStatus("ready", false, false)
	m.incoming(cu.ConnectPath, managedVersion, login, "ready", m.b.Capabilities, false)
	_, err = faultRPC(m, "control.open", func() (*cu.Lease, error) { return m.g.Acquire(m.ctx, m.b) }, func(q protocol.Message) { m.presence("locked") })
	if err == nil {
		t.Fatal("accepted stale request")
	}
	m.awaitStatus("locked", false, false)
	m.presence("ready")
	m.awaitStatus("ready", false, false)
	_ = m.ws.CloseNow()
	m.waitDetached()
}

func TestManagedControlLossOnlyReconcilesReceipt(t *testing.T) {
	m := splitSetup(t).manage()
	p, l := m.splitAcquire(m.b.Run, nil)
	var action string
	_, err := p.act(l, func(q protocol.Message) {
		action = q.ActionID
		p.send(faultReply(q, "accepted"))
		_ = p.ws.CloseNow()
	})
	if !errors.Is(err, cu.ErrUnknown) {
		t.Fatalf("failed act = %v", err)
	}
	p.waitDetached()
	m.awaitStatus("ready", false, false)
	// The ledger refuses a new writable lease before issuing a fence.
	// This must close that control too, leaving the manager free to reconcile.
	_, err = faultRPC(m, "control.open", func() (*cu.Lease, error) { return m.g.Acquire(m.ctx, m.b) }, func(q protocol.Message) {
		p = m.attachControl(q.ID)
	})
	if !errors.Is(err, ledger.ErrUnresolved) {
		t.Fatal(err)
	}
	p.expectClosed(websocket.StatusNormalClosure)
	m.awaitStatus("ready", false, false)
	r, err := faultRPC(m, "control.open", func() (ledger.Receipt, error) { return m.g.Reconcile(m.ctx, m.b.Principal, m.b.Device, action) }, func(q protocol.Message) {
		p = m.attachControl(q.ID)
		get := p.read("receipt.get")
		if get.ActionID != action {
			t.Fatal("queried wrong receipt")
		}
		ans := faultReply(get, "receipt")
		ans.Status, ans.Evidence = "verified", "ui_state"
		p.send(ans)
	})
	faultCheck(t, err)
	if r.Status != "verified" {
		t.Fatal(r.Status)
	}
	p.expectClosed(websocket.StatusNormalClosure)
	m.awaitStatus("ready", false, false)
	_ = m.ws.CloseNow()
	m.waitDetached()
}

func TestManagedRefusal(t *testing.T) {
	m := splitSetup(t).manage()
	var p *faultNode
	_, err := faultRPC(m, "control.open", func() (*cu.Lease, error) { return m.g.Acquire(m.ctx, m.b) }, func(q protocol.Message) {
		p = m.attachControl(q.ID)
		req := p.read("lease.request")
		p.send(protocol.Message{Type: "error", ID: protocol.NewID(), Conn: p.conn, ReplyTo: req.ID, Code: "DENIED"})
	})
	if !errors.Is(err, cu.ErrDenied) {
		t.Fatal(err)
	}
	p.expectClosed(websocket.StatusNormalClosure)
	m.awaitStatus("ready", false, false)
	_ = m.ws.CloseNow()
	m.waitDetached()
}

func TestManagedNoDataPlane(t *testing.T) {
	m := splitSetup(t).manage()
	m.send(protocol.Message{Type: "stop", ID: protocol.NewID(), Conn: m.conn, Lease: "old", Fence: 1, Reason: "USER_TAKEOVER"})
	m.expectClosed(0)
}

func TestManagedCrossingStops(t *testing.T) {
	m := splitSetup(t).manage()
	p, l := m.splitAcquire("one", nil)
	_, err := faultRPC(p, "stop", func() (int, error) { return 0, l.Stop(p.ctx) }, func(q protocol.Message) {
		stop := protocol.Message{Type: "stop", ID: protocol.NewID(), Conn: p.conn, Lease: q.Lease, Fence: q.Fence, Reason: "USER_TAKEOVER"}
		p.send(stop)
		ack := p.read("stopped")
		if ack.ReplyTo != stop.ID || ack.Fence != stop.Fence {
			t.Fatal("crossed stop lost")
		}
		p.send(faultReply(q, "stopped"))
	})
	faultCheck(t, err)
	p.expectClosed(websocket.StatusNormalClosure)
	if !l.StopConfirmed() || l.RemoteStopReason() != "USER_TAKEOVER" {
		t.Fatal("crossed local stop lost")
	}
	m.awaitStatus("ready", false, false)
	_ = m.ws.CloseNow()
	m.waitDetached()
}

func TestManagedConnectedDesktopFreshRunAfterLostReceipt(t *testing.T) {
	const version = "pogo-win/9"
	n := splitSetup(t)
	m := n.incoming(cu.ManagementPath, version, protocol.NewID(), "ready", n.b.Capabilities, true)
	m.awaitStatus("ready", false, false)
	acquire := func(run string, want error) (*faultNode, *cu.Lease) {
		t.Helper()
		b := m.b
		b.Run = run
		var p *faultNode
		l, err := faultRPC(m, "control.open", func() (*cu.Lease, error) { return m.g.Acquire(m.ctx, b) }, func(open protocol.Message) {
			p = m.incoming(cu.ConnectPath, version, open.ID, "ready", m.b.Capabilities, true)
			if want != nil {
				return
			}
			q := p.read("lease.request")
			if q.Run != run {
				t.Fatal("unexpected run")
			}
			r := faultReply(q, "lease.granted")
			r.Window, r.Capabilities, r.TTLMS = "window", q.Capabilities, q.TTLMS
			p.send(r)
		})
		if !errors.Is(err, want) {
			t.Fatalf("acquire %s: %v", run, err)
		}
		return p, l
	}
	p, l := acquire(m.b.Run, nil)
	r, err := p.act(l, func(q protocol.Message) {
		p.send(faultReply(q, "accepted"))
		_ = p.ws.CloseNow()
	})
	if !errors.Is(err, cu.ErrUnknown) || r.Status != "unknown" {
		t.Fatalf("lost receipt %v %v", r, err)
	}
	p.waitDetached()
	m.awaitStatus("ready", false, false)
	p, _ = acquire(m.b.Run, ledger.ErrUnresolved)
	p.expectClosed(websocket.StatusNormalClosure)
	m.awaitStatus("ready", false, false)
	p, next := acquire("new-user-message", nil)
	p.b.Run = "new-user-message"
	r2, err := p.act(next, func(q protocol.Message) {
		p.send(faultReply(q, "accepted"))
		reply := faultReply(q, "result")
		reply.Status, reply.Evidence = "verified", "ui_state"
		p.send(reply)
	})
	faultCheck(t, err)
	if r2.ActionID == r.ActionID || r2.Status != "verified" {
		t.Fatalf("new action not distinct: %+v", r2)
	}
	p.splitStop(next)
	m.awaitStatus("ready", false, false)
	original, err := m.db.Lookup(m.b.Principal, m.b.Device, r.ActionID)
	faultCheck(t, err)
	if original.Status != "unknown" || original.Evidence != "" {
		t.Fatalf("changed original: %+v", original)
	}
}

func TestPreviewRequiresImage(t *testing.T) {
	n := splitSetup(t)
	n.b.Capabilities = []string{"tree"}
	m := n.incoming(cu.ManagementPath, "pogo-win/17", protocol.NewID(), "ready", n.b.Capabilities, true)
	m.awaitStatus("ready", false, false)
	if p, err := m.g.OpenPreview(m.ctx, m.b.Principal, m.b.Device, 1, 5); p != nil || !errors.Is(err, cu.ErrDenied) {
		t.Fatal("preview granted without image capability", err)
	}
}
