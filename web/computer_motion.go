package web

import (
	"bytes"
	"crypto/sha256"
	"hash/maphash"
	"image"
	"image/color"
	"image/png"
	"sync"
)

// Motion is a hint about two authorized samples. It cannot establish
// playback, task completion, a valid target or permission to dispatch.
type computerMotion struct {
	Kind        string  // unknown, baseline, still, minor, local, large or motion
	X, Y, W, H  int     // dominant component in current frame pixels, tile aligned
	Ratio       float64 // estimated fraction of changed pixels across the frame
	RegionRatio float64 // fraction covered by the dominant bounding box
	Streak      int     // consecutive substantial changes in the same region
	Minor       bool    // also preserve evidence of small, separate changes
}

// One tracker per observation stream. The caller provides a nonempty key
// binding both foreground and layout, and resets on loss of access. Keep
// neither the PNG nor the foreground name. The zero value is ready to use.
type computerMotionTracker struct {
	mu             sync.Mutex
	layout, digest [32]byte
	size           image.Point
	tiles          []motionTile
	region         image.Rectangle
	streak         int
}

const motionTileSize = 16

var motionHashSeed = maphash.MakeSeed()

// Even at the gateway's four megapixel limit these descriptors use about
// one MiB. The hash covers every pixel including any unsampled glyph.
type motionTile struct {
	hash   uint64
	rgb    [motionTileSize][3]byte
	weight int16 // temporary component weight, negative for faint/sparse changes
}

func (t *computerMotionTracker) reset() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.clearLocked()
}

func (t *computerMotionTracker) clearLocked() {
	clear(t.tiles)
	t.tiles = nil
	t.layout, t.digest = [32]byte{}, [32]byte{}
	t.size, t.region, t.streak = image.Point{}, image.Rectangle{}, 0
}

func (t *computerMotionTracker) observe(data []byte, layoutKey string) computerMotion {
	t.mu.Lock()
	defer t.mu.Unlock()
	if layoutKey == "" || len(data) == 0 || len(data) > 2<<20 {
		t.clearLocked()
		return computerMotion{Kind: "unknown"}
	}
	layout, digest := sha256.Sum256([]byte(layoutKey)), sha256.Sum256(data)
	if t.tiles != nil && layout == t.layout && digest == t.digest {
		t.region, t.streak = image.Rectangle{}, 0
		return computerMotion{Kind: "still"}
	}
	im := motionPNG(data)
	if im == nil {
		t.clearLocked()
		return computerMotion{Kind: "unknown"}
	}
	defer clear(im.Pix)
	size := im.Bounds().Size()
	cols := (size.X + motionTileSize - 1) / motionTileSize
	rows := (size.Y + motionTileSize - 1) / motionTileSize
	first := t.size != size || t.layout != layout
	if first {
		t.clearLocked()
		t.tiles = make([]motionTile, cols*rows)
		t.size, t.layout = size, layout
	}
	t.digest = digest
	changed := 0
	for i := range t.tiles {
		changed += t.tiles[i].sample(im, i%cols, i/cols, first)
	}
	if first {
		return computerMotion{Kind: "baseline"}
	}
	if changed == 0 { // identical pixels with different PNG encoding
		t.region, t.streak = image.Rectangle{}, 0
		return computerMotion{Kind: "still"}
	}
	return t.classify(cols, rows, changed)
}

// Match the desktop gateway bounds before decoding. As with the desktop
// projection, only opaque RGB(A) frames are comparable.
func motionPNG(data []byte) *image.NRGBA {
	cfg, err := png.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width < 1 || cfg.Height < 1 || cfg.Width > 4096 ||
		cfg.Height > 4096 || cfg.Width*cfg.Height > 4_000_000 ||
		cfg.ColorModel != color.RGBAModel && cfg.ColorModel != color.NRGBAModel {
		return nil
	}
	src, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		return nil
	}
	var im *image.NRGBA
	switch v := src.(type) {
	case *image.RGBA:
		im = &image.NRGBA{Pix: v.Pix, Stride: v.Stride, Rect: v.Rect}
	case *image.NRGBA:
		im = v
	default:
		return nil
	}
	if !im.Opaque() {
		clear(im.Pix)
		return nil
	}
	return im
}

func (tile *motionTile) sample(im *image.NRGBA, col, row int, first bool) int {
	x, y := col*motionTileSize, row*motionTileSize
	w, h := min(motionTileSize, im.Rect.Max.X-x), min(motionTileSize, im.Rect.Max.Y-y)
	var pixels [motionTileSize * motionTileSize * 4]byte
	for j := range h {
		i := (y+j)*im.Stride + x*4
		copy(pixels[j*w*4:], im.Pix[i:i+w*4])
	}
	hash := maphash.Bytes(motionHashSeed, pixels[:w*h*4])
	tile.weight = 0
	if !first && tile.hash == hash {
		return 0
	}
	tile.hash = hash
	// One sample per row and per column of a full tile. Vary the phase
	// between tiles to avoid systematically missing periodic lines.
	changed, strong := 0, 0
	for j := range h {
		k := ((5*j + 3*col + 7*row) & (motionTileSize - 1)) % w
		p := [3]byte(pixels[(j*w+k)*4:][:3])
		q := tile.rgb[j]
		tile.rgb[j] = p
		if first || p == q {
			continue
		}
		changed += w
		for c := range p {
			if max(p[c], q[c])-min(p[c], q[c]) >= 8 {
				strong += w
				break
			}
		}
	}
	if first {
		return 0
	}
	// A weak tile cannot bridge distant moving objects. Still account
	// for a one-pixel change even when no RGB probe landed on it.
	changed = max(1, changed)
	tile.weight = int16(strong)
	if strong < 2*w {
		tile.weight = -int16(changed)
	}
	return changed
}

func motionArea(r image.Rectangle) int { return r.Dx() * r.Dy() }

// A changing outline can occupy a large box (e.g. a loading ring or
// focus border). Look for changing tiles inside the component as well.
func motionInterior(indices []int, cols int, r image.Rectangle) bool {
	core := r.Inset(min(r.Dx(), r.Dy()) / 3)
	for _, k := range indices {
		center := image.Pt((k%cols)*motionTileSize+motionTileSize/2, (k/cols)*motionTileSize+motionTileSize/2)
		if center.In(core) {
			return true
		}
	}
	return false
}

// Flood-fill adjacent tiles of the same strength. Score by support, not
// the outer extent: a clock and a distant cursor cannot span a desktop.
func (t *computerMotionTracker) classify(cols, rows, changed int) computerMotion {
	total := t.size.X * t.size.Y
	frame := image.Rectangle{Max: t.size}
	queue := make([]int, 0, len(t.tiles))
	var primary, small image.Rectangle
	best, threshold := 0, max(512, total/800)
	var bestWeak, interior bool
	for i := range t.tiles {
		if t.tiles[i].weight == 0 {
			continue
		}
		weak := t.tiles[i].weight < 0
		score := int(t.tiles[i].weight)
		t.tiles[i].weight = 0
		queue = append(queue[:0], i)
		var r image.Rectangle
		for head := 0; head < len(queue); head++ {
			k := queue[head]
			x, y := k%cols, k/cols
			r = r.Union(image.Rect(x*motionTileSize, y*motionTileSize, (x+1)*motionTileSize, (y+1)*motionTileSize))
			for yy := max(0, y-1); yy <= min(rows-1, y+1); yy++ {
				for xx := max(0, x-1); xx <= min(cols-1, x+1); xx++ {
					j := yy*cols + xx
					v := t.tiles[j].weight
					if v != 0 && (v < 0) == weak {
						score += int(v)
						t.tiles[j].weight = 0
						queue = append(queue, j)
					}
				}
			}
		}
		r = r.Intersect(frame)
		if weak {
			score = -score
		}
		if weak || score < threshold || min(r.Dx(), r.Dy()) < 48 {
			small = small.Union(r)
		}
		if primary.Empty() || bestWeak && !weak || bestWeak == weak && score > best {
			best, primary, bestWeak = score, r, weak
			interior = !weak && motionInterior(queue, cols, r)
		}
	}
	area := motionArea(primary)
	m := computerMotion{
		Kind: "minor", X: primary.Min.X, Y: primary.Min.Y, W: primary.Dx(), H: primary.Dy(),
		Ratio: float64(changed) / float64(total), RegionRatio: float64(area) / float64(total),
		Minor: true,
	}
	if !bestWeak && best >= threshold && min(m.W, m.H) >= 48 {
		m.Kind, m.Minor = "local", !small.In(primary.Inset(-motionTileSize))
		if area >= total/5 && best >= total/25 {
			m.Kind = "large"
		}
	}
	// Require repeated changes with substantial two-dimensional support.
	// Carets, small spinners, progress bars and isolated popups may change
	// indefinitely without ever becoming sustained regional motion.
	if interior && min(m.W, m.H) >= 96 && area >= total/32 && best >= max(total/160, area/8) {
		m.Streak = 1
		if motionArea(primary.Intersect(t.region))*2 >= max(area, motionArea(t.region)) {
			m.Streak = t.streak + 1
			m.Kind = "motion"
		}
	}
	t.region, t.streak = primary, m.Streak
	if t.streak == 0 {
		t.region = image.Rectangle{}
	}
	return m
}
