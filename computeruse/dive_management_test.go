package computeruse_test

import (
	"errors"
	"testing"

	cu "github.com/yosukeno/pogo/computeruse"
	"github.com/yosukeno/pogo/computeruse/protocol"
)

func (n *faultNode) displayManager(version string) *faultNode {
	n.t.Helper()
	m := n.incoming(cu.ManagementPath, version, protocol.NewID(), "ready", n.b.Capabilities, true)
	m.awaitStatus("ready", false, false)
	return m
}

func TestDiveDisplayOnlyManagedDesktop(t *testing.T) {
	n := splitSetup(t)
	m := n.displayManager("pogo-win/12")
	if _, err := m.g.OpenDiveDisplay(m.b.Principal, m.b.Device); !errors.Is(err, cu.ErrDenied) {
		t.Fatal("client has no visual access")
	}
	_ = m.ws.CloseNow()
	m.waitDetached()
	n.b.Capabilities = []string{"tree", "image"}
	m = n.displayManager("pogo-win/11")
	if _, err := m.g.OpenDiveDisplay(m.b.Principal, m.b.Device); !errors.Is(err, cu.ErrUnsupported) {
		t.Fatal("offered display to v11")
	}
	// A rejected display request must not send an unsolicited packet to a v11 client.
	q, done := m.requestDesktop(m.ctx)
	m.send(faultReply(q, "desktop.denied"))
	m.desktopResult(done, cu.ErrDenied)
	_ = m.ws.CloseNow()
	m.waitDetached()
}

func TestDiveDisplayLockReconnectAndRevocation(t *testing.T) {
	n := splitSetup(t)
	n.b.Capabilities = []string{"tree", "image"}
	m := n.displayManager("pogo-win/12")
	if _, err := m.g.OpenDiveDisplay("other", m.b.Device); !errors.Is(err, cu.ErrOffline) {
		t.Fatal("cross-account display")
	}
	if _, err := m.g.OpenDiveDisplay(m.b.Principal, "different"); !errors.Is(err, cu.ErrOffline) {
		t.Fatal("cross-device display")
	}
	open := func() *cu.DiveDisplay {
		d, err := m.g.OpenDiveDisplay(m.b.Principal, m.b.Device)
		faultCheck(t, err)
		return d
	}
	old := open()
	m.presence("locked")
	m.awaitStatus("locked", false, false)
	if _, err := m.g.OpenDiveDisplay(m.b.Principal, m.b.Device); !errors.Is(err, cu.ErrDenied) {
		t.Fatal("opened on a locked desktop")
	}
	m.presence("ready")
	m.awaitStatus("ready", false, false)
	if err := old.Show(m.ctx, "working", "old", ""); !errors.Is(err, cu.ErrExpired) {
		t.Fatal("unlock revived old dialogue")
	}
	current := open()
	faultCheck(t, current.Show(m.ctx, "listening", "fresh", ""))
	if q := m.read("dive.display"); q.UserText != "fresh" || q.Sequence != 1 {
		t.Fatal("old dialogue retained")
	}
	_ = m.ws.CloseNow()
	m.waitDetached()
	m = n.displayManager("pogo-win/12")
	if err := current.Show(m.ctx, "working", "", "old"); !errors.Is(err, cu.ErrOffline) {
		t.Fatal("crossed management reconnect")
	}
	d := open()
	faultCheck(t, m.g.Revoke(m.b.Principal, m.b.Device))
	if err := d.Show(m.ctx, "listening", "", ""); !errors.Is(err, cu.ErrOffline) {
		t.Fatal("retained revoked display")
	}
	m.expectClosed(0)
}

func TestDiveDisplayIsServerToClientOnly(t *testing.T) {
	n := splitSetup(t)
	n.b.Capabilities = []string{"tree", "image"}
	m := n.displayManager("pogo-win/12")
	m.send(protocol.Message{Type: "dive.display", ID: protocol.NewID(), Conn: m.conn, Dialogue: protocol.NewID(), Sequence: 1, Phase: "working"})
	m.expectClosed(0)
}
