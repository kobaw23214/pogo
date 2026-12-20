package computeruse

import (
	"crypto/sha256"
	"image"
)

// DesktopEdges is an early rejection hint, never evidence of equality or
// authority to crop. No screen bytes leave the upload decoder. The two
// strips contain the outer 32 pixels of each end of the first/last row.
type DesktopEdges struct {
	top, bottom [32]byte
}

// InspectDesktopEdges reuses the upload validation decode. Only a change
// at both opposing edges prevents a local comparison. A missed difference
// still goes through the exact full-image comparison.
func InspectDesktopEdges(src image.Image) DesktopEdges {
	var pix []byte
	var stride int
	switch im := src.(type) {
	case *image.RGBA:
		pix, stride = im.Pix, im.Stride
	case *image.NRGBA:
		pix, stride = im.Pix, im.Stride
	default:
		return DesktopEdges{}
	}
	w, h := src.Bounds().Dx(), src.Bounds().Dy()
	if w < 64 || h < 2 {
		return DesktopEdges{}
	}
	row := func(y int) [32]byte {
		var ends [256]byte
		i := y * stride
		copy(ends[:128], pix[i:i+128])
		copy(ends[128:], pix[i+w*4-128:i+w*4])
		return sha256.Sum256(ends[:])
	}
	return DesktopEdges{top: row(0), bottom: row(h - 1)}
}

func (e DesktopEdges) SpansFrame(old DesktopEdges) bool {
	return e.top != [32]byte{} && old.top != [32]byte{} && e.top != old.top && e.bottom != old.bottom
}
