package computeruse

import (
	"bytes"
	"context"
	"image/jpeg"
	"slices"
	"time"

	"github.com/yosukeno/pogo/computeruse/ledger"
	"github.com/yosukeno/pogo/computeruse/protocol"
	"nhooyr.io/websocket"
)

const (
	previewTimeout  = 6 * time.Second
	maxPreviewBytes = 2 << 20
)

// SupportsPreview indicates support for the separate, display-only JPEG stream.
func SupportsPreview(version string) bool {
	return version == "pogo-win/17" || version == "pogo-win-test/17" || SupportsWindowBatch(version)
}

// Preview is scoped to one viewer and one management connection. It neither
// reserves a control socket nor creates observations usable by a lease.
type Preview struct {
	manager   *peer
	ctx       context.Context
	cancel    context.CancelFunc
	challenge string
	expires   time.Time
	maxEdge   int
	claimed   bool // guarded by Gateway.mu
	ready     chan struct{}
	done      chan struct{}
	frames    chan []byte
}

// Frames delivers only the most recent pending JPEG. Check Done again before
// forwarding a frame, since a concurrent replacement may retire the stream.
func (p *Preview) Frames() <-chan []byte { return p.frames }
func (p *Preview) Done() <-chan struct{} { return p.done }

func (p *Preview) Close() {
	m := p.manager
	m.g.mu.Lock()
	defer m.g.mu.Unlock()
	if m.preview == p {
		m.cancelPreviewLocked()
	}
}

func (m *peer) cancelPreviewLocked() {
	if p := m.preview; p != nil {
		m.preview = nil
		p.cancel()
		select {
		case <-p.frames:
		default:
		}
		close(p.frames)
		close(p.done)
	}
}

func (p *Preview) currentLocked() bool {
	m := p.manager
	return m.preview == p && p.ctx.Err() == nil && !m.g.closed && m.g.managers[m.device.ID] == m &&
		m.ready && m.state == "ready" && m.ctx.Err() == nil
}

// OpenPreview replaces the previous viewer only after verifying the request.
// ctx must remain live for the entire stream, not just the handshake.
func (g *Gateway) OpenPreview(ctx context.Context, principal, device string, quality, fps int) (*Preview, error) {
	edges := [...]int{0, 960, 1440, 2160}
	if quality < 1 || quality >= len(edges) || !slices.Contains([]int{1, 3, 5, 10, 15}, fps) {
		return nil, ErrDenied
	}
	g.mu.Lock()
	m := g.endpointLocked(principal, device)
	switch {
	case ctx.Err() != nil:
		g.mu.Unlock()
		return nil, ctx.Err()
	case m == nil:
		g.mu.Unlock()
		return nil, ErrOffline
	case !SupportsPreview(m.version):
		g.mu.Unlock()
		return nil, ErrUnsupported
	case m != g.managers[device] || !m.liveControl || m.state != "ready" || !SupportsFullDesktop(m.version) ||
		!slices.Contains(m.caps, "image") || !slices.Contains(m.caps, "tree"):
		g.mu.Unlock()
		return nil, ErrDenied
	}
	m.cancelPreviewLocked()
	stream, cancel := context.WithCancel(ctx)
	p := &Preview{
		manager: m, ctx: stream, cancel: cancel,
		challenge: protocol.NewID(), expires: time.Now().Add(previewTimeout),
		maxEdge: edges[quality], frames: make(chan []byte, 1),
		ready: make(chan struct{}), done: make(chan struct{}),
	}
	m.preview = p
	context.AfterFunc(stream, p.Close)
	g.mu.Unlock()

	// Order rapid changes of viewing options without holding the gateway
	// lock during I/O. A viewer cancellation must not cancel a manager write.
	open, finish := context.WithDeadline(stream, p.expires)
	defer finish()
	m.previewWrite.Lock()
	err := open.Err()
	if err == nil {
		err = m.send(protocol.Message{Type: "preview.open", ID: p.challenge, Conn: m.conn, Quality: quality, FPS: fps})
	}
	m.previewWrite.Unlock()
	if err == nil {
		select {
		case <-p.ready:
			g.mu.Lock()
			valid := p.currentLocked()
			g.mu.Unlock()
			if valid {
				return p, nil
			}
		case <-open.Done():
		case <-m.ctx.Done():
		}
	}
	p.Close()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if !time.Now().Before(p.expires) {
		return nil, context.DeadlineExceeded
	}
	return nil, ErrOffline
}

// The same mTLS certificate as the manager is required, so its expiry also
// bounds this connection. Only a matching socket consumes the challenge.
func (g *Gateway) servePreview(ws *websocket.Conn, device ledger.Device, hello protocol.Message) {
	g.mu.Lock()
	m := g.managers[device.ID]
	if m == nil || m.device != device || m.conn != hello.Conn || m.preview == nil || m.ws.Subprotocol() != ws.Subprotocol() {
		g.mu.Unlock()
		return
	}
	p := m.preview
	if p.claimed || p.challenge != hello.ID || !time.Now().Before(p.expires) || !p.currentLocked() {
		g.mu.Unlock()
		return
	}
	p.claimed = true
	g.mu.Unlock()
	defer p.Close()

	data, err := protocol.Encode(protocol.Message{Type: "preview.ready", ID: p.challenge, Conn: m.conn})
	if err != nil {
		return
	}
	ack, finish := context.WithDeadline(p.ctx, p.expires)
	err = ws.Write(ack, websocket.MessageText, data)
	finish()
	g.mu.Lock()
	if err != nil || !p.currentLocked() || !time.Now().Before(p.expires) {
		g.mu.Unlock()
		return
	}
	close(p.ready)
	g.mu.Unlock()

	ws.SetReadLimit(maxPreviewBytes)
	for {
		ctx, stop := context.WithTimeout(p.ctx, previewTimeout)
		kind, frame, err := ws.Read(ctx)
		stop()
		if err != nil || kind != websocket.MessageBinary || !validPreviewJPEG(frame, p.maxEdge) {
			return
		}
		g.mu.Lock()
		if !p.currentLocked() {
			g.mu.Unlock()
			return
		}
		// Only this socket publishes. Drain instead of ever waiting for a
		// slow viewer; closure and replacement take the same short lock.
		select {
		case <-p.frames:
		default:
		}
		p.frames <- frame
		g.mu.Unlock()
	}
}

func validPreviewJPEG(frame []byte, edge int) bool {
	if len(frame) < 4 || len(frame) > maxPreviewBytes ||
		bytes.Index(frame, []byte{0xff, 0xd9}) != len(frame)-2 {
		return false
	}
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(frame))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 || max(cfg.Width, cfg.Height) > edge {
		return false
	}
	// Bound dimensions before allocating a decoder. A header alone can
	// describe a plausible image even if the scan data was truncated.
	_, err = jpeg.Decode(bytes.NewReader(frame))
	return err == nil
}
