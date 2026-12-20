package web

import (
	"image"

	cu "github.com/yosukeno/pogo/computeruse"
)

// A verified system shortcut can create a stable, titled window before
// the first content paint. Look only inside its verified same-frame box.
// A blank result may buy a bounded local resample, never an input, a
// success claim, or an inference from the contents of a different window.
func unpaintedForeground(o cu.Observation) bool {
	if o.MIME != "image/png" || o.Frame == nil || o.Truncated || len(o.Pixels) > 2<<20 {
		return false
	}
	app, b := readOnlyForeground(o.Nodes, o.Frame.Width, o.Frame.Height)
	if app == "" || b[2] < 96 || b[3] < 72 {
		return false
	}
	src := motionPNG(o.Pixels)
	if src == nil {
		return false
	}
	defer clear(src.Pix)
	r := image.Rect(b[0], b[1], b[0]+b[2], b[1]+b[3])
	if src.Bounds().Dx() != o.Frame.Width || src.Bounds().Dy() != o.Frame.Height || !r.In(src.Bounds()) {
		return false
	}
	// Exclude borders, shadows and title bar. Measure horizontal edges
	// across rows rather than a fixed background color, so both light
	// and dark surfaces work. A separator or a spinner alone is weak.
	r = r.Inset(max(3, min(r.Dx(), r.Dy())/32))
	r.Min.Y += min(42, r.Dy()/6)
	rows, first := 0, -1
	for y := r.Min.Y; y < r.Max.Y; y++ {
		i := src.PixOffset(r.Min.X, y)
		end := i + 4*r.Dx()
		edges := 0
		for i += 4; i < end; i += 4 {
			if paintEdge(src.Pix[i-4 : i+3]) {
				edges++
				if edges >= 4 {
					if first == -1 {
						first = y
					}
					rows++
					break
				}
			}
		}
		if rows >= 10 && y-first >= min(36, r.Dy()/5) && edges >= 4 {
			return false
		}
	}
	return true
}

func paintEdge(pair []byte) bool {
	for channel := 0; channel < 3; channel++ {
		d := int(pair[channel]) - int(pair[4+channel])
		if d > 24 || d < -24 {
			return true
		}
	}
	return false
}
