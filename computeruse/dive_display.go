package computeruse

import (
	"context"
	"slices"

	"github.com/yosukeno/pogo/computeruse/protocol"
)

// SupportsDiveDisplay identifies a management receiver that can render a
// short-lived conversation alongside the desktop. It confers no control.
func SupportsDiveDisplay(version string) bool {
	return version == "pogo-win/12" || version == "pogo-win-test/12" || supportsDiveHistory(version)
}

func supportsDiveHistory(version string) bool {
	return version == "pogo-win/13" || version == "pogo-win-test/13" || supportsDivePlayback(version)
}

func supportsDivePlayback(version string) bool {
	return version == "pogo-win/14" || version == "pogo-win-test/14" || SupportsSystemShortcuts(version)
}

func (d *DiveDisplay) SupportsHistory() bool {
	return d != nil && d.manager != nil && supportsDiveHistory(d.manager.version)
}

// DiveDisplay is a write-only view bound to a single manager connection.
// No transcript, audio or action is kept in this handle or the device ledger.
type DiveDisplay struct {
	manager  *peer
	id       string
	sequence int64 // serialized by manager.displayWrite
}

// OpenDiveDisplay replaces the previous dialogue on this device. The caller
// must bind it to an explicit, authenticated user selection. Do not retry on
// reconnect: a new manager must receive a fresh selection.
func (g *Gateway) OpenDiveDisplay(principal, device string) (*DiveDisplay, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	m := g.endpointLocked(principal, device)
	if m == nil {
		return nil, ErrOffline
	}
	if m != g.managers[device] || !m.liveControl || !SupportsDiveDisplay(m.version) {
		return nil, ErrUnsupported
	}
	if m.state != "ready" || !slices.Contains(m.caps, "image") {
		return nil, ErrDenied
	}
	d := &DiveDisplay{manager: m, id: protocol.NewID()}
	m.display = d
	return d, nil
}

// Show sends one complete snapshot and never waits for a reply. A successful
// "off" with empty text ends the dialogue. The next dialogue starts at 1.
func (d *DiveDisplay) Show(ctx context.Context, phase, userText, agentText string) error {
	return d.ShowEntry(ctx, phase, userText, agentText, nil)
}

// ShowEntry never forwards v13 history fragments to an older peer.
func (d *DiveDisplay) ShowEntry(ctx context.Context, phase, userText, agentText string, entry *protocol.DiveHistoryEntry) error {
	if entry != nil && !d.SupportsHistory() {
		return ErrUnsupported
	}
	if d == nil || d.manager == nil {
		return ErrExpired
	}
	m := d.manager
	if phase == "talking" && !supportsDivePlayback(m.version) {
		phase = "listening"
	}
	select {
	case m.displayWrite <- struct{}{}:
		defer func() { <-m.displayWrite }()
	case <-ctx.Done():
		return ctx.Err()
	case <-m.ctx.Done():
		return ErrOffline
	}

	m.g.mu.Lock()
	current := !m.g.closed && m.g.managers[m.device.ID] == m && m.ready && m.ctx.Err() == nil
	active := m.display == d && m.state == "ready"
	m.g.mu.Unlock()
	if !current {
		return ErrOffline
	}
	if !active {
		return ErrExpired
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	// Caller cancellation during a WebSocket write would tear down the
	// manager and its control child. Only the manager bounds the write.
	msg := protocol.Message{Type: "dive.display", ID: protocol.NewID(), Conn: m.conn,
		Dialogue: d.id, Sequence: d.sequence + 1, Phase: phase, UserText: userText, AgentText: agentText, HistoryEntry: entry}
	if err := m.send(msg); err != nil {
		return err
	}
	d.sequence++
	if phase == "off" {
		m.g.mu.Lock()
		if m.display == d {
			m.display = nil
		}
		m.g.mu.Unlock()
	}
	return nil
}
