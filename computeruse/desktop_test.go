package computeruse_test

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	cu "github.com/yosukeno/pogo/computeruse"
	"github.com/yosukeno/pogo/computeruse/protocol"
	"nhooyr.io/websocket"
)

const desktopVersion = "pogo-win/4"

func (n *faultNode) manageDesktop() *faultNode {
	n.t.Helper()
	m := n.incoming(cu.ManagementPath, desktopVersion, protocol.NewID(), "ready", n.b.Capabilities, true)
	m.awaitStatus("ready", false, false)
	return m
}

type desktopResult struct {
	data protocol.DesktopSnapshot
	err  error
}

func (m *faultNode) requestDesktop(ctx context.Context) (protocol.Message, <-chan desktopResult) {
	m.t.Helper()
	done := make(chan desktopResult, 1)
	go func() {
		s, err := m.g.Desktop(ctx, m.b.Principal, m.b.Device)
		done <- desktopResult{s, err}
	}()
	return m.read("desktop.query"), done
}

func (m *faultNode) desktopResult(done <-chan desktopResult, want error) protocol.DesktopSnapshot {
	m.t.Helper()
	select {
	case r := <-done:
		if !errors.Is(r.err, want) || want != nil && (len(r.data.Apps) != 0 || r.data.Truncated) {
			m.t.Fatalf("desktop response=%+v, expected %v", r, want)
		}
		return r.data
	case <-m.ctx.Done():
		m.t.Fatal("desktop request not settled")
	}
	panic("unreachable")
}

func inventoryReply(q protocol.Message, name string) protocol.Message {
	r := faultReply(q, "desktop.snapshot")
	r.Apps = []protocol.DesktopApp{{Name: name, Active: true}, {Name: name}}
	r.Truncated = true
	return r
}

func TestDesktopConcurrentQueryAndDenial(t *testing.T) {
	m := splitSetup(t).manageDesktop()
	for _, b := range []cu.Binding{{Principal: "other", Device: m.b.Device}, {Principal: m.b.Principal, Device: "other"}} {
		if _, err := m.g.Desktop(m.ctx, b.Principal, b.Device); !errors.Is(err, cu.ErrOffline) {
			t.Fatalf("foreign query: %v", err)
		}
	}
	q1, x1 := m.requestDesktop(m.ctx)
	q2, x2 := m.requestDesktop(m.ctx)
	if q1.ID == q2.ID || q1.Conn != m.conn || q2.Conn != m.conn {
		t.Fatal("query correlation")
	}
	m.awaitStatus("ready", false, false)
	m.presence("ready")
	m.send(faultReply(q2, "desktop.denied"))
	m.desktopResult(x2, cu.ErrDenied)
	m.send(inventoryReply(q2, "late"))
	reply := inventoryReply(q1, "Excel")
	m.send(reply)
	got := m.desktopResult(x1, nil)
	if !slices.Equal(got.Apps, reply.Apps) || !got.Truncated {
		t.Fatal("responses crossed")
	}
	m.awaitStatus("ready", false, false)
	next, x := m.requestDesktop(m.ctx)
	m.send(faultReply(next, "desktop.snapshot"))
	if data := m.desktopResult(x, nil); data.Truncated || len(data.Apps) != 0 {
		t.Fatal("cached previous snapshot")
	}
	_ = m.ws.CloseNow()
	m.waitDetached()
}

func TestDesktopCancellationTimeoutAndLock(t *testing.T) {
	m := splitSetup(t).manageDesktop()
	ctx, cancel := context.WithCancel(m.ctx)
	q1, x1 := m.requestDesktop(ctx)
	cancel()
	m.desktopResult(x1, context.Canceled)
	ctx2, stop := context.WithTimeout(m.ctx, 200*time.Millisecond)
	defer stop()
	q2, x2 := m.requestDesktop(ctx2)
	m.desktopResult(x2, context.DeadlineExceeded)
	q3, x3 := m.requestDesktop(m.ctx)
	m.presence("locked")
	m.awaitStatus("locked", false, false)
	m.desktopResult(x3, cu.ErrDenied)
	if _, err := m.g.Desktop(m.ctx, m.b.Principal, m.b.Device); !errors.Is(err, cu.ErrDenied) {
		t.Fatalf("locked: %v", err)
	}
	m.presence("ready")
	m.awaitStatus("ready", false, false)
	next, x := m.requestDesktop(m.ctx)
	for _, q := range []protocol.Message{q1, q2, q3} {
		m.send(inventoryReply(q, "stale"))
	}
	m.send(inventoryReply(next, "Notepad"))
	if got := m.desktopResult(x, nil); len(got.Apps) != 2 || got.Apps[0].Name != "Notepad" {
		t.Fatal("stale reply escaped")
	}
	_ = m.ws.CloseNow()
	m.waitDetached()
}

func TestDesktopReconnectAndRevocation(t *testing.T) {
	m := splitSetup(t).manageDesktop()
	old, lost := m.requestDesktop(m.ctx)
	_ = m.ws.CloseNow()
	m.waitDetached()
	m.desktopResult(lost, cu.ErrOffline)
	m = m.manageDesktop()
	current, next := m.requestDesktop(m.ctx)
	if old.Conn == current.Conn {
		t.Fatal("reused manager")
	}
	old.Conn = current.Conn
	m.send(inventoryReply(old, "stale"))
	m.send(inventoryReply(current, "fresh"))
	if got := m.desktopResult(next, nil); len(got.Apps) != 2 || got.Apps[0].Name != "fresh" {
		t.Fatal("cross-session reply")
	}
	_, revoked := m.requestDesktop(m.ctx)
	faultCheck(t, m.g.Revoke(m.b.Principal, m.b.Device))
	m.desktopResult(revoked, cu.ErrOffline)
	m.expectClosed(websocket.StatusPolicyViolation)
}

func TestDesktopRejectsOldVersionsAndWrongChannel(t *testing.T) {
	n := faultSetupVersion(t, "pogo-win/2")
	for _, v := range []string{"pogo-win/2", "pogo-win/3"} {
		if v == managedVersion {
			_ = n.ws.CloseNow()
			n.waitDetached()
			n = n.manage()
		}
		if _, err := n.g.Desktop(n.ctx, n.b.Principal, n.b.Device); !errors.Is(err, cu.ErrUnsupported) {
			t.Fatalf("desktop %s: %v", v, err)
		}
		b := n.b
		b.Applications = true
		if _, err := n.g.Acquire(n.ctx, b); !errors.Is(err, cu.ErrUnsupported) {
			t.Fatalf("control %s: %v", v, err)
		}
	}
	// An old manager must not send the unnegotiated response either.
	n.send(inventoryReply(protocol.Message{Conn: n.conn, ID: "q"}, "app"))
	n.expectClosed(0)
	m := n.manageDesktop()
	q, done := m.requestDesktop(m.ctx)
	q.Conn = protocol.NewID()
	m.send(inventoryReply(q, "app"))
	m.expectClosed(0)
	m.desktopResult(done, cu.ErrOffline)
}

func TestDesktopApplicationsSingleInvoke(t *testing.T) {
	m := splitSetup(t).manageDesktop()
	b := m.b
	b.Applications = true
	b.Slot = "stale"
	if _, err := m.g.Acquire(m.ctx, b); !errors.Is(err, cu.ErrDenied) {
		t.Fatal(err)
	}
	b.Slot = ""
	b.Capabilities = []string{"tree", "invoke", "image"}
	if _, err := m.g.Acquire(m.ctx, b); !errors.Is(err, cu.ErrDenied) {
		t.Fatal(err)
	}
	b.Capabilities = []string{"tree", "invoke"}
	var p *faultNode
	lease, err := faultRPC(m, "control.open", func() (*cu.Lease, error) {
		return m.g.Acquire(m.ctx, b)
	}, func(q protocol.Message) {
		p = m.incoming(cu.ConnectPath, desktopVersion, q.ID, "ready", b.Capabilities, true)
		req := p.read("lease.request")
		if req.Mode != "applications" || req.Slot != "" || !slices.Equal(req.Capabilities, b.Capabilities) {
			t.Fatalf("unexpected application scope: %v", req)
		}
		got := faultReply(req, "lease.granted")
		got.Window, got.Capabilities, got.TTLMS = "app-picker", req.Capabilities, req.TTLMS
		p.send(got)
	})
	faultCheck(t, err)
	m.awaitStatus("ready", true, true)
	// Query replies share neither the actor nor the lease's sequence.
	q, done := m.requestDesktop(m.ctx)
	m.send(inventoryReply(q, "Notepad"))
	m.desktopResult(done, nil)
	receipt, err := p.act(lease, func(a protocol.Message) {
		if a.Window != "app-picker" || a.Op.Kind != "invoke" || a.Seq != 1 {
			t.Fatal("invalid invoke")
		}
		p.send(faultReply(a, "accepted"))
		response := faultReply(a, "result")
		response.Status, response.Evidence = "verified", "ui_state"
		p.send(response)
	})
	faultCheck(t, err)
	if receipt.Status != "verified" {
		t.Fatal("lost verified result")
	}
	stop := p.read("stop")
	if stop.Reason != "RUN_END" {
		t.Fatal(stop.Reason)
	}
	p.send(faultReply(stop, "stopped"))
	p.expectClosed(websocket.StatusNormalClosure)
	if !lease.StopConfirmed() {
		t.Fatal("did not retire app chooser")
	}
	if _, err := lease.Observe(m.ctx); err == nil {
		t.Fatal("app chosen but picker still available")
	}
	m.awaitStatus("ready", false, false)
	_ = m.ws.CloseNow()
	m.waitDetached()
}

func TestDesktopBoundedWaiters(t *testing.T) {
	m := splitSetup(t).manageDesktop()
	var replies []<-chan desktopResult
	for range 8 {
		_, done := m.requestDesktop(m.ctx)
		replies = append(replies, done)
	}
	if _, err := m.g.Desktop(m.ctx, m.b.Principal, m.b.Device); !errors.Is(err, cu.ErrBusy) {
		t.Fatal("queue not bounded", err)
	}
	m.presence("locked")
	m.presence("ready")
	for _, done := range replies {
		m.desktopResult(done, cu.ErrDenied)
	}
	m.awaitStatus("ready", false, false)
	q, done := m.requestDesktop(m.ctx)
	m.send(faultReply(q, "desktop.snapshot"))
	m.desktopResult(done, nil)
	_ = m.ws.CloseNow()
	m.waitDetached()
}
