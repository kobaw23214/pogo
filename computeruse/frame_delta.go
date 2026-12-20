package computeruse

import (
	"bytes"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/binary"
	"sync"
	"time"

	"github.com/yosukeno/pogo/computeruse/protocol"
)

// One authenticated, short-lived reference per foreground grant. Keep a
// private copy because callers wipe the observation as soon as they use it.
// The peer actor owns the reference; only restore can overlap retirement.
const (
	frameCodec        = "png-splice-1"
	maxFrameBytes     = 2 << 20
	maxDeltaDepth     = 7
	referenceLifetime = 5 * time.Second
)

type pngReference struct {
	mu    sync.Mutex
	frame protocol.Frame
	data  []byte
	depth int
	at    time.Time
}

func (a *reservation) forgetFrame() {
	if b := a.reference; b != nil {
		a.reference = nil
		b.mu.Lock()
		clear(b.data)
		b.data = nil
		b.mu.Unlock()
	}
}

// Offer the exact frame ID only on the next ticket on this socket. Old
// clients always treat tickets as opaque strings and may send a full PNG.
// Neither the original entropy nor the one-use binding changes.
func (a *reservation) offerFrame(slot *frameSlot, secret string, now time.Time) string {
	if !a.fusion {
		return secret
	}
	slot.fusion = true
	if b := a.reference; b != nil && b.depth < maxDeltaDepth && now.Sub(b.at) < referenceLifetime {
		slot.base = b
		return "pd1_" + b.frame.FrameID + "_" + secret
	}
	a.forgetFrame()
	return "pk1_" + secret
}

// Wire body: little-endian prefix and suffix lengths, SHA-256 of the
// original PNG, then literal middle bytes. No code paths accept a decoded
// bitmap or a prior receipt as proof of a new observation.
func (b *pngReference) restore(body []byte) ([]byte, bool) {
	if b == nil || len(body) < 40 || len(body) > maxFrameBytes {
		return nil, false
	}
	head, tail := binary.LittleEndian.Uint32(body), binary.LittleEndian.Uint32(body[4:])
	reused := uint64(head) + uint64(tail)
	if reused <= 40 || reused+uint64(len(body)-40) > maxFrameBytes {
		return nil, false
	}
	b.mu.Lock()
	if reused > uint64(len(b.data)) {
		b.mu.Unlock()
		return nil, false
	}
	result := make([]byte, 0, int(reused)+len(body)-40)
	result = append(result, b.data[:int(head)]...)
	result = append(result, body[40:]...)
	result = append(result, b.data[len(b.data)-int(tail):]...)
	b.mu.Unlock()
	digest := sha256.Sum256(result)
	if subtle.ConstantTimeCompare(digest[:], body[8:40]) != 1 {
		clear(result)
		return nil, false
	}
	return result, true
}

func (a *reservation) commitFrame(slot *frameSlot, f protocol.Frame, truncated bool) bool {
	// The upload has finished. Only the metadata is needed to validate
	// the control reply, even if it turns out to be invalid.
	old := a.reference
	a.forgetFrame()
	depth := 0
	if slot.delta {
		if slot.base == nil || old != slot.base {
			return false
		}
		prev := slot.base.frame
		if prev.Width != f.Width || prev.Height != f.Height || prev.TargetWidth != f.TargetWidth ||
			prev.TargetHeight != f.TargetHeight || f.Revision < prev.Revision {
			return false
		}
		depth = slot.base.depth + 1
	}
	if slot.retain && !truncated && f.Revision > 0 && len(slot.bytes) >= 1024 && depth < maxDeltaDepth {
		a.reference = &pngReference{frame: f, data: bytes.Clone(slot.bytes), depth: depth, at: time.Now()}
	}
	return true
}
