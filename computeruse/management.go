package computeruse

import (
	"context"
	"slices"
	"time"

	"github.com/yosukeno/pogo/computeruse/protocol"
	"nhooyr.io/websocket"
)

const (
	controlOpenTimeout = 8 * time.Second
	presenceTimeout    = 18 * time.Second // allow three missed 5 s heartbeats
)

// A manager can have one outstanding challenge OR one connected control.
// Requests have an independent deadline. Management carries no grants or
// actions. v12 display snapshots are unidirectional and never grant control.
type controlOpening struct {
	id     string
	ctx    context.Context
	cancel context.CancelFunc
	ready  chan *peer
	child  *peer // consumed exactly once under Gateway.mu
}

func (g *Gateway) attach(p *peer, isManager, split bool) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	d := p.device
	registered, err := g.store.Authenticate(d.Fingerprint)
	if err != nil || registered != d || g.closed || g.peers[d.ID] != nil {
		return false
	}
	m := g.managers[d.ID]
	switch {
	case isManager:
		if !split || m != nil {
			return false
		}
		if SupportsDiveDisplay(p.version) {
			p.displayWrite = make(chan struct{}, 1)
		}
		g.managers[d.ID] = p
		return true
	case split:
		if m == nil || !m.ready || m.ctx.Err() != nil || m.device != d || m.state != "ready" || p.state != "ready" ||
			m.ws.Subprotocol() != p.ws.Subprotocol() || m.version != p.version || !slices.Equal(m.caps, p.caps) {
			return false
		}
		o := m.opening
		if o == nil || o.child != nil || o.ctx.Err() != nil || p.login != o.id {
			return false
		}
		o.child = p
		// Same certificate, hence the manager's deadline also enforces
		// the expiry of this control socket. Loss of its parent aborts it.
		p.ctx, p.cancel = context.WithCancel(m.ctx)
		p.parent = m
	case m != nil:
		return false // a combined socket may not replace an active manager
	}
	g.peers[d.ID] = p
	return true
}

// Called under Gateway.mu before dropping an opening or changing state.
// Once published, the lease is derived from the manager context rather
// than from the short-lived challenge.
func (m *peer) cancelOpeningLocked() {
	if o := m.opening; o != nil {
		m.opening = nil
		o.cancel()
		if o.child != nil {
			o.child.cancel()
		}
	}
}

func (p *peer) detachControlLocked() {
	if p.g.peers[p.device.ID] == p {
		delete(p.g.peers, p.device.ID)
	}
	p.ready = false
}

func (g *Gateway) detach(p *peer, manager bool) {
	p.cancel()
	g.mu.Lock()
	defer g.mu.Unlock()
	if manager {
		p.cancelOpeningLocked()
		p.invalidateDesktopLocked()
		if g.managers[p.device.ID] == p {
			delete(g.managers, p.device.ID)
		}
	} else {
		p.detachControlLocked()
		if m := p.parent; m != nil && m.opening != nil && m.opening.child == p {
			m.cancelOpeningLocked()
		}
	}
	close(p.done)
}

// A canceled open before a lease request, a refused setup, or a receipt
// transaction has no Lease.Done barrier to tear down this one-use socket.
func (p *peer) finishUnleased() {
	p.g.mu.Lock()
	current := p.g.peers[p.device.ID] == p
	if current {
		p.detachControlLocked()
	}
	p.g.mu.Unlock()
	if current {
		go func() {
			_ = p.ws.Close(websocket.StatusNormalClosure, "control ended")
			p.cancel()
		}()
	}
}

func (m *peer) serveManagement(helloID string) {
	// Only presence refreshes the heartbeat. A stream of query responses
	// must not keep a stale desktop ready. Bound the duplicate cache.
	deadline := time.Now().Add(presenceTimeout)
	var previous map[string]bool
	seen := make(map[string]bool)
	for {
		ctx, cancel := context.WithDeadline(m.ctx, deadline)
		msg, err := readMessage(ctx, m.ws)
		cancel()
		if err != nil || msg.Conn != m.conn || msg.ID == helloID || seen[msg.ID] || previous[msg.ID] {
			return
		}
		if len(seen) >= 1024 {
			previous, seen = seen, make(map[string]bool)
		}
		seen[msg.ID] = true
		switch msg.Type {
		case "presence":
			deadline = time.Now().Add(presenceTimeout)
		case "desktop.snapshot", "desktop.denied":
			if !SupportsDesktop(m.version) {
				return
			}
			m.deliverDesktop(msg)
			continue
		default:
			return
		}
		m.g.mu.Lock()
		m.state = msg.State
		if m.state != "ready" {
			m.cancelOpeningLocked()
			m.invalidateDesktopLocked()
			if child := m.g.peers[m.device.ID]; child != nil && child.parent == m {
				child.cancel()
			}
		}
		m.g.mu.Unlock()
	}
}

// endpointLocked selects only a caller-owned manager or a legacy combined
// socket. A control child cannot outlive or masquerade as a manager.
func (g *Gateway) endpointLocked(principal, device string) *peer {
	p := g.managers[device]
	if p == nil {
		p = g.peers[device]
	}
	if g.closed || p == nil || p.parent != nil || !p.ready || p.ctx.Err() != nil || p.device.Principal != principal {
		return nil
	}
	return p
}

// Called only for a new host-authorized run or an explicitly requested
// receipt check. Never re-dial on Lease.Act, Observe, pause/resume or stop.
func (g *Gateway) openControl(ctx context.Context, b Binding) (*peer, error) {
	principal, device := b.Principal, b.Device
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	g.mu.Lock()
	m := g.endpointLocked(principal, device)
	if m == nil {
		g.mu.Unlock()
		return nil, ErrOffline
	}
	if b.Applications && !SupportsDesktop(m.version) ||
		b.Realtime && !SupportsRealtime(m.version) ||
		b.CloseVisible && !SupportsWindowBatch(m.version) ||
		b.WindowAction != "" && !SupportsWindowActions(m.version) ||
		b.ViewInventory != "" && !SupportsViewInventory(m.version) ||
		b.FullDesktop && (!SupportsFullDesktop(m.version) || !m.liveControl || g.managers[device] == nil) ||
		b.DesktopFusion && (!SupportsDesktopFusion(m.version) || g.managers[device] == nil) ||
		b.Workspace != nil && (!SupportsWorkspace(m.version) || g.managers[device] == nil) {
		g.mu.Unlock()
		return nil, ErrUnsupported
	}
	if g.managers[device] == nil {
		g.mu.Unlock()
		return m, nil // legacy combined connection
	}
	if m.state != "ready" || ((b.Applications || b.CloseVisible || b.WindowAction != "") && !slices.Contains(m.caps, "invoke")) || (b.Realtime && !slices.Contains(m.caps, "image")) {
		g.mu.Unlock()
		return nil, ErrDenied
	}
	if m.opening != nil || g.peers[device] != nil {
		g.mu.Unlock()
		return nil, ErrBusy
	}
	openCtx, cancel := context.WithTimeout(ctx, controlOpenTimeout)
	defer cancel()
	o := &controlOpening{id: protocol.NewID(), ctx: openCtx, cancel: cancel, ready: make(chan *peer, 1)}
	m.opening = o
	g.mu.Unlock()

	var p *peer
	// A canceled WebSocket write closes the transport. Bound the write by
	// the manager lifetime and writeTimeout, independent of a run cancel.
	if openCtx.Err() == nil && m.send(protocol.Message{Type: "control.open", ID: o.id, Conn: m.conn}) == nil {
		select {
		case p = <-o.ready:
		case <-openCtx.Done():
		case <-m.ctx.Done():
		}
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if m.opening == o {
		if p != nil && g.peers[device] == p && openCtx.Err() == nil && p.ctx.Err() == nil && m.state == "ready" && m.ready && !g.closed {
			m.opening = nil
			return p, nil
		}
		m.cancelOpeningLocked()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if openCtx.Err() == context.DeadlineExceeded {
		return nil, context.DeadlineExceeded
	}
	return nil, ErrOffline
}
