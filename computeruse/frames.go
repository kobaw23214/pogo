package computeruse

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/yosukeno/pogo/computeruse/protocol"
)

// A request has one upload slot and one consumer. It is deleted on every
// completion path, including stop and timeout. No screenshots go to SQLite.
type frameSlot struct {
	edges                 DesktopEdges
	base                  *pngReference
	fusion, delta, retain bool
	wireSize              int
	mu                    sync.Mutex
	request               string
	digest                [32]byte
	until                 time.Time
	consumed              bool
	frame                 protocol.Frame
	bytes                 []byte
	mime                  string
}

func (l *Lease) ObserveVisual(ctx context.Context) (Observation, error) {
	r := l.p.do(ctx, &call{kind: "observe", lease: l, visual: true})
	return r.observation, r.err
}

func (g *Gateway) uploadFrame(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	refuse := func() { http.Error(w, "frame refused", http.StatusForbidden) }
	if r.TLS == nil || len(r.TLS.VerifiedChains) == 0 || len(r.TLS.PeerCertificates) == 0 || r.URL.RawQuery != "" || r.Header.Get("Origin") != "" || r.Header.Get("Cookie") != "" {
		refuse()
		return
	}
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok {
		refuse()
		return
	}
	d, err := g.store.Authenticate(Fingerprint(r.TLS.PeerCertificates[0]))
	if err != nil {
		refuse()
		return
	}
	p, err := g.lookup(d.Principal, d.ID)
	if err != nil || p.device != d {
		refuse()
		return
	}
	slot := p.slot.Load()
	if slot == nil || slot.request != r.PathValue("id") {
		refuse()
		return
	}
	digest := sha256.Sum256([]byte(token))
	slot.mu.Lock()
	if slot.consumed || !time.Now().Before(slot.until) || subtle.ConstantTimeCompare(slot.digest[:], digest[:]) != 1 {
		slot.mu.Unlock()
		refuse()
		return
	}
	slot.consumed = true
	slot.mu.Unlock()
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxFrameBytes))
	wireSize := len(data)
	retain := slot.fusion && r.Header.Get("Pogo-Frame-Codec") == frameCodec
	delta := r.Header.Get("Content-Encoding") == frameCodec
	if delta {
		var ok bool
		if err == nil && retain && r.Header.Get("Content-Type") == "image/png" {
			data, ok = slot.base.restore(data)
		}
		if !ok {
			http.Error(w, "invalid frame delta", 400)
			return
		}
	} else if r.Header.Get("Content-Encoding") != "" {
		http.Error(w, "unsupported encoding", 400)
		return
	}
	mime := http.DetectContentType(data)
	if err != nil || (mime != "image/png" && mime != "image/jpeg") || mime != r.Header.Get("Content-Type") {
		http.Error(w, "invalid image", 400)
		return
	}
	dims, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || dims.Width <= 0 || dims.Height <= 0 || dims.Width > 4096 || dims.Height > 4096 || dims.Width*dims.Height > 4000000 {
		http.Error(w, "invalid dimensions", 400)
		return
	}
	decoded, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		http.Error(w, "invalid image", 400)
		return
	}
	slot.mu.Lock()
	if p.ctx.Err() != nil || p.slot.Load() != slot || !time.Now().Before(slot.until) {
		slot.mu.Unlock()
		refuse()
		return
	}
	h := sha256.Sum256(data)
	frame := protocol.Frame{FrameID: protocol.NewID(), Width: dims.Width, Height: dims.Height, SHA256: hex.EncodeToString(h[:])}
	slot.frame, slot.bytes, slot.mime = frame, data, mime
	if slot.fusion && mime == "image/png" {
		slot.edges = InspectDesktopEdges(decoded)
	}
	slot.wireSize, slot.delta, slot.retain = wireSize, delta, retain && mime == "image/png"
	slot.mu.Unlock()
	respond(w, frame)
}

func (p *peer) takeFrame(m protocol.Message, o *Observation) bool {
	slot := p.slot.Swap(nil)
	if slot == nil || m.Frame == nil || slot.request != m.ReplyTo {
		return false
	}
	slot.mu.Lock()
	defer slot.mu.Unlock()
	// The upload handler knows the image identity and dimensions. Only
	// the authenticated control reply supplies its revision and, on
	// explicitly negotiated composite frames, the actionable subrectangle.
	f := slot.frame
	f.Revision = m.Frame.Revision
	f.TargetWidth, f.TargetHeight = m.Frame.TargetWidth, m.Frame.TargetHeight
	if !time.Now().Before(slot.until) || len(slot.bytes) == 0 || *m.Frame != f {
		return false
	}
	if slot.fusion && (p.active == nil || !p.active.commitFrame(slot, f, m.Truncated)) {
		return false
	}
	o.WireBytes = slot.wireSize
	o.Edges = slot.edges
	o.Pixels, o.MIME = slot.bytes, slot.mime
	o.Frame = &f
	return true
}
