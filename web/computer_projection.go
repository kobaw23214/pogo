package web

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"image"
	"image/png"
	"io"
	"strings"

	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/tools"
)

// Only the two decisions that read a foreground value without accepting
// coordinates can omit the read-only desktop strip. General spatial actions,
// watches and comparisons always keep their original coordinate system.
func (t *computerTask) valueOnlyLocked() bool {
	if !t.vision.desktopFusion || !t.workspace.enabled || t.vision.previous != nil ||
		len(t.driver.edits) != 0 || t.live.hold != nil || t.live.refresh {
		return false
	}
	if t.workspace.reporting {
		return t.workspace.structured && t.live.lastAction == "verified" && t.decisionLocked().Phase == "result"
	}
	if t.workspace.round != 1 || t.lease == nil {
		return false
	}
	_, _, ok := tools.LiteralTransferPlan(t.decisionLocked())
	return ok
}

// Tighten only a demonstrably flat outer margin. No threshold, OCR guess,
// glyph filtering, resampling or user-supplied coordinates. Retain a halo
// and the entire target if a small change anywhere makes the crop doubtful.
func contentRect(img *image.NRGBA) image.Rectangle {
	b := img.Bounds()
	if b.Dx()*b.Dy() < 640*480 {
		return b
	}
	bg := img.NRGBAAt(b.Min.X, b.Min.Y)
	if bg.A != 255 {
		return b
	}
	x0, y0, x1, y1 := b.Max.X, b.Max.Y, b.Min.X, b.Min.Y
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			if img.NRGBAAt(x, y) != bg {
				x0, y0, x1, y1 = min(x0, x), min(y0, y), max(x1, x+1), max(y1, y+1)
			}
		}
	}
	if x0 >= x1 || y0 >= y1 {
		return b
	}
	r := image.Rect(x0, y0, x1, y1).Inset(-32).Intersect(b)
	if r.Dx() < 256 || r.Dy() < 128 || r.Dx()*r.Dy()*4 > b.Dx()*b.Dy()*3 {
		return b
	}
	return r
}

// The checked wire frame, digest, revision and UIA bindings are immutable.
// This projection is private to the model. Fall back intact on any mismatch.
func projectValue(f llm.Block, w, h int) (llm.Block, bool) {
	if w == 0 && h == 0 {
		w, h = f.ImageW, f.ImageH
	}
	if f.ImageMime != "image/png" || w < 1 || h < 1 || w > f.ImageW || h > f.ImageH ||
		f.ImageW > 4096 || f.ImageH > 4096 || f.ImageW*f.ImageH > 4_000_000 ||
		(w == f.ImageW && h == f.ImageH && w*h < 640*480) {
		return f, false
	}
	im := decodeDesktopPNG(f)
	if im == nil {
		return f, false
	}
	defer clear(im.Pix)
	target := im.SubImage(image.Rect(0, 0, w, h)).(*image.NRGBA)
	return encodeDesktopRegion(f, im, contentRect(target))
}

// Read the header before allocating. The gateway has validated the frame,
// but the private projection should also be safe on a malformed test block.
func decodeDesktopPNG(f llm.Block) *image.NRGBA {
	if f.ImageMime != "image/png" || f.ImageW < 1 || f.ImageH < 1 || f.ImageW > 4096 ||
		f.ImageH > 4096 || f.ImageW*f.ImageH > 4_000_000 {
		return nil
	}
	body, ok := strings.CutPrefix(f.DataURL, "data:image/png;base64,")
	if !ok || len(body) > base64.StdEncoding.EncodedLen(2<<20) {
		return nil
	}
	reader := func() io.Reader { return base64.NewDecoder(base64.StdEncoding, strings.NewReader(body)) }
	cfg, err := png.DecodeConfig(reader())
	if err != nil || cfg.Width != f.ImageW || cfg.Height != f.ImageH {
		return nil
	}
	src, err := png.Decode(reader())
	if err != nil {
		return nil
	}
	var im *image.NRGBA
	switch rgb := src.(type) {
	case *image.RGBA:
		im = &image.NRGBA{Pix: rgb.Pix, Stride: rgb.Stride, Rect: rgb.Rect}
	case *image.NRGBA:
		im = rgb
	default:
		return nil
	}
	if !im.Opaque() {
		clear(im.Pix)
		return nil
	}
	return im
}

func encodeDesktopRegion(f llm.Block, im *image.NRGBA, r image.Rectangle) (llm.Block, bool) {
	if r.Empty() || !r.In(im.Bounds()) || r == im.Bounds() {
		return f, false
	}
	var out bytes.Buffer
	enc := png.Encoder{CompressionLevel: png.BestSpeed}
	if enc.Encode(&out, im.SubImage(r)) != nil || out.Len() > 2<<20 {
		clear(out.Bytes())
		return f, false
	}
	f.ImageW, f.ImageH = r.Dx(), r.Dy()
	f.DataURL = computerDataURL(f.ImageMime, out.Bytes())
	clear(out.Bytes())
	return f, true
}

// Preserve the action image exactly, including blank margins. A different
// canvas can change downstream OCR even if every glyph survives unchanged.
// Comparison requires the same view mode, geometry and foreground label.
func (t *computerTask) canProjectHistoryLocked(images []llm.Block) bool {
	v, w := &t.vision, &t.workspace
	if !v.fullDesktop || !w.desktop || w.view == nil || len(images) != 2 ||
		t.live.refresh || t.live.hold != nil || len(t.driver.edits) > 0 || w.next != nil {
		return false
	}
	prev, f := images[0], images[1]
	return f.ImageW == w.view.TargetWidth && f.ImageH == w.view.TargetHeight && f.ImageRef == w.view.Frame &&
		f.ImageW*f.ImageH >= 640*480 && prev.ImageW == f.ImageW && prev.ImageH == f.ImageH &&
		prev.ImageMime == "image/png" && f.ImageMime == "image/png" &&
		v.previousSurface != [32]byte{} && v.previousSurface == desktopSurface(w.nodes) &&
		!v.currentEdges.SpansFrame(v.previousEdges)
}

// Unite every changed span, including both ends of motion and unrelated
// one-pixel indicators. No threshold, sampled grid or region count cap.
func desktopExtent(im, current *image.NRGBA) image.Rectangle {
	b := im.Bounds()
	x0, y0, x1, y1 := b.Dx(), b.Dy(), 0, 0
	for y := 0; y < b.Dy(); y++ {
		a := im.Pix[y*im.Stride : y*im.Stride+b.Dx()*4]
		row := current.Pix[y*current.Stride : y*current.Stride+len(a)]
		if bytes.Equal(a, row) {
			continue
		}
		y0, y1 = min(y0, y), y+1
		for x := 0; x < x0; x++ {
			i := x * 4
			if !bytes.Equal(a[i:i+4], row[i:i+4]) {
				x0 = x
				break
			}
		}
		for x := b.Dx() - 1; x >= x1; x-- {
			i := x * 4
			if !bytes.Equal(a[i:i+4], row[i:i+4]) {
				x1 = x + 1
				break
			}
		}
	}
	if x0 >= x1 || y0 >= y1 {
		return image.Rectangle{}
	}
	return image.Rect(x0, y0, x1, y1)
}

// Return a lossless historical crop only. Its location is expressed in
// current pixels. The previous picture can never authorize an operation.
func projectHistory(images []llm.Block) (llm.Block, string, bool) {
	f := images[0]
	// Both inputs are bounded. Join even on failure, so neither decoder
	// outlives this request or keeps screen pixels across another turn.
	previous := make(chan *image.NRGBA, 1)
	go func() { previous <- decodeDesktopPNG(f) }()
	now := decodeDesktopPNG(images[1])
	im := <-previous
	if now != nil {
		defer clear(now.Pix)
	}
	if im == nil {
		return f, "", false
	}
	defer clear(im.Pix)
	if now == nil || now.Bounds() != im.Bounds() {
		return f, "", false
	}
	r := desktopExtent(im, now)
	if r.Empty() {
		return f, "", false
	}
	// Even an exact crop can make small text harder to recognize.
	// Inspect the entire replaced region plus a guard along the fill
	// axis. For a growing bar the adjacent rows may be unrelated UI.
	// Small strokes and multi-edge regions keep both full frames.
	horizontal := image.Rect(r.Min.X-12, r.Min.Y, r.Max.X+12, r.Max.Y).Intersect(im.Bounds())
	vertical := image.Rect(r.Min.X, r.Min.Y-12, r.Max.X, r.Max.Y+12).Intersect(im.Bounds())
	if r.Dx() < 16 || r.Dy() < 16 || !simpleHistoryFill(im, horizontal) && !simpleHistoryFill(im, vertical) {
		return f, "", false
	}
	r = r.Inset(-128).Intersect(im.Bounds())
	if r.Dx()*r.Dy()*4 > f.ImageW*f.ImageH*3 || r.Dx() > 8*r.Dy() || r.Dy() > 8*r.Dx() {
		return f, "", false
	}
	out, ok := encodeDesktopRegion(f, im, r)
	if !ok {
		return f, "", false
	}
	return out, fmt.Sprintf("\nPrevious crop at [%d,%d,%d,%d] in latest pixels. Outside identical. Compare only this area. A change alone does not prove playback.", r.Min.X, r.Min.Y, r.Dx(), r.Dy()), true
}

// Accept uniform rows or columns separated by at most one color change.
// The test is exact, with no threshold for low contrast or small strokes.
func simpleHistoryFill(im *image.NRGBA, r image.Rectangle) bool {
	row := func(y int) []byte {
		i := im.PixOffset(r.Min.X, y)
		return im.Pix[i : i+r.Dx()*4]
	}
	first := row(r.Min.Y)
	vertical := !bytes.Equal(first[4:], first[:len(first)-4])
	if vertical {
		changes := 0
		for i := 4; i < len(first); i += 4 {
			if !bytes.Equal(first[i-4:i], first[i:i+4]) {
				changes++
				if changes > 1 {
					return false
				}
			}
		}
	}
	last := first
	for y := r.Min.Y + 1; y < r.Max.Y; y++ {
		next := row(y)
		if bytes.Equal(last, next) {
			continue
		}
		if vertical || !bytes.Equal(last, first) || !bytes.Equal(next[4:], next[:len(next)-4]) {
			return false
		}
		last = next
	}
	return true
}
