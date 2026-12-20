package computeruse

import (
	"context"
	"time"

	"github.com/yosukeno/pogo/computeruse/protocol"
)

const (
	desktopTimeout    = 4 * time.Second
	maxDesktopQueries = 8
)

// SupportsDesktop reports v4+ wire support, not local consent. The desktop
// can deny a query even with an authenticated, ready management channel.
func SupportsDesktop(version string) bool {
	return version == "pogo-win/4" || version == "pogo-win-test/4" || SupportsRealtime(version)
}

// Desktop takes a fresh, read-only snapshot. No desktop data is cached,
// entered in the ledger, or passed to a subsequent management connection.
func (g *Gateway) Desktop(ctx context.Context, principal, device string) (protocol.DesktopSnapshot, error) {
	var empty protocol.DesktopSnapshot
	ctx, cancel := context.WithTimeout(ctx, desktopTimeout)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return empty, err
	}

	g.mu.Lock()
	m := g.endpointLocked(principal, device)
	if m == nil {
		g.mu.Unlock()
		return empty, ErrOffline
	}
	if !SupportsDesktop(m.version) {
		g.mu.Unlock()
		return empty, ErrUnsupported
	}
	if m.state != "ready" {
		g.mu.Unlock()
		return empty, ErrDenied
	}
	if len(m.queries) >= maxDesktopQueries {
		g.mu.Unlock()
		return empty, ErrBusy
	}
	if m.queries == nil {
		m.queries = make(map[string]chan *protocol.DesktopSnapshot)
	}
	id := protocol.NewID()
	reply := make(chan *protocol.DesktopSnapshot, 1)
	m.queries[id] = reply
	g.mu.Unlock()

	var snapshot *protocol.DesktopSnapshot
	// The caller can abandon its response without canceling the manager's
	// bounded WebSocket write, which would tear down other requests.
	sent := ctx.Err() == nil && m.send(protocol.Message{Type: "desktop.query", ID: id, Conn: m.conn}) == nil
	if sent {
		select {
		case snapshot = <-reply:
		case <-ctx.Done():
		case <-m.ctx.Done():
		}
	}

	g.mu.Lock()
	defer g.mu.Unlock()
	current := m.queries[id] == reply
	delete(m.queries, id)
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	if !sent || g.closed || g.managers[device] != m || !m.ready || m.ctx.Err() != nil {
		return empty, ErrOffline
	}
	// Even an already buffered answer is invalid after a lock/unlock.
	if !current || m.state != "ready" || snapshot == nil {
		return empty, ErrDenied
	}
	return *snapshot, nil
}

func (m *peer) deliverDesktop(msg protocol.Message) {
	m.g.mu.Lock()
	defer m.g.mu.Unlock()
	reply := m.queries[msg.ReplyTo]
	if reply == nil {
		return // abandoned, unknown, or answered on another connection
	}
	var result *protocol.DesktopSnapshot
	if msg.Type == "desktop.snapshot" {
		result = &protocol.DesktopSnapshot{Apps: msg.Apps, Truncated: msg.Truncated}
	}
	select {
	case reply <- result:
	default: // never block presence on a duplicate reply
	}
}

// Loss of an interactive desktop also retires its dialogue. A subsequent
// unlock on this manager must not revive the old display handle.
func (m *peer) invalidateDesktopLocked() {
	m.cancelPreviewLocked()
	m.display = nil
	for id, reply := range m.queries {
		delete(m.queries, id)
		close(reply)
	}
}
