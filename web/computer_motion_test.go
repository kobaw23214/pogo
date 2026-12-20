package web

import (
	"bytes"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"os"
	"sync"
	"testing"
)

func motionCanvas(w, h int) *image.NRGBA {
	im := image.NewNRGBA(image.Rect(0, 0, w, h))
	draw.Draw(im, im.Rect, image.White, image.Point{}, draw.Src)
	return im
}

func motionEncode(t testing.TB, im image.Image, compression png.CompressionLevel) []byte {
	t.Helper()
	var buf bytes.Buffer
	enc := png.Encoder{CompressionLevel: compression}
	if err := enc.Encode(&buf, im); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func motionPaint(im *image.NRGBA, r image.Rectangle, offset int) {
	// Scroll a textured surface. Every pixel in the rectangle changes.
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			im.SetNRGBA(x, y, color.NRGBA{byte(x + offset), byte(y + offset), 0, 255})
		}
	}
}

func TestComputerMotionStaticDesktop(t *testing.T) {
	// Replay a real UI screenshot from the documentation at desktop size.
	file, err := os.Open("../docs/images/office-edit.png")
	if os.IsNotExist(err) {
		t.Skip("documentation images absent from source bundle")
	}
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	src, err := png.Decode(file)
	if err != nil {
		t.Fatal(err)
	}
	im := motionCanvas(1280, 720)
	draw.Draw(im, im.Rect, src, image.Point{}, draw.Src)
	p := motionEncode(t, im, png.BestSpeed)
	var tracker computerMotionTracker
	if m := tracker.observe(p, "desktop"); m.Kind != "baseline" {
		t.Fatal(m)
	}
	for _, data := range [][]byte{p, motionEncode(t, im, png.DefaultCompression)} {
		if m := tracker.observe(data, "desktop"); m != (computerMotion{Kind: "still"}) {
			t.Fatal("identical pixels", m)
		}
	}
	// A faint one-pixel stroke between probes must remain observable.
	im.Pix[4] ^= 1
	m := tracker.observe(motionEncode(t, im, png.BestSpeed), "desktop")
	if m.Kind != "minor" || !m.Minor || m.Streak != 0 || m.Ratio <= 0 ||
		m.X != 0 || m.Y != 0 || m.W != 16 || m.H != 16 {
		t.Fatal("small text evidence lost", m)
	}
}

func TestComputerMotionRegion(t *testing.T) {
	im := motionCanvas(768, 512)
	var tracker computerMotionTracker
	read := func() computerMotion {
		return tracker.observe(motionEncode(t, im, png.BestSpeed), "desktop")
	}
	read()
	main := image.Rect(96, 96, 544, 384)
	ratio := float64(motionArea(main)) / float64(motionArea(im.Rect))
	for i, kind := range []string{"large", "motion", "motion"} {
		motionPaint(im, main, i*37)
		if i > 0 {
			// A distant one-pixel notice must not stretch the motion box.
			im.Pix[len(im.Pix)-4] ^= 1
		}
		m := read()
		if m.Kind != kind || m.Streak != i+1 || m.Minor != (i > 0) ||
			m.X != main.Min.X || m.Y != main.Min.Y || m.W != main.Dx() || m.H != main.Dy() ||
			m.RegionRatio != ratio || m.Ratio < ratio || m.Ratio > ratio+0.001 {
			t.Fatalf("frame %d: %+v", i, m)
		}
	}
	if m := read(); m.Kind != "still" || m.Streak != 0 {
		t.Fatal("motion continued after stop", m)
	}
	motionPaint(im, main, 120)
	if m := read(); m.Kind != "large" || m.Streak != 1 {
		t.Fatal("stale streak", m)
	}
}

func TestComputerMotionLocalDisturbances(t *testing.T) {
	im := motionCanvas(803, 517)
	var tracker computerMotionTracker
	read := func() computerMotion {
		return tracker.observe(motionEncode(t, im, png.BestSpeed), "desktop")
	}
	read()
	for i := 0; i < 4; i++ {
		// A clock, caret, pointer, spinner, progress bar and tooltip all
		// change together, including tiles clipped by the right/bottom edge.
		for _, r := range []image.Rectangle{
			image.Rect(739, 497, 803, 517), image.Rect(20, 34, 21, 52),
			image.Rect(678, 128, 695, 149), image.Rect(368, 224, 416, 272),
			image.Rect(80, 440, 720, 448), image.Rect(52, 82, 244, 134),
		} {
			motionPaint(im, r, i*37)
		}
		m := read()
		if (m.Kind != "minor" && m.Kind != "local") || !m.Minor || m.Streak != 0 ||
			m.RegionRatio > 0.05 || m.Ratio <= 0 || m.Ratio > 0.07 {
			t.Fatalf("unrelated changes combined into motion: %+v", m)
		}
	}
}

func TestComputerMotionSpinner(t *testing.T) {
	// A large loading ring in a compact viewport can change as many
	// pixels as a small video, but the center of the ring stays empty.
	im := motionCanvas(640, 400)
	var tracker computerMotionTracker
	for i := range 4 {
		for y := -72; y < 72; y++ {
			for x := -72; x < 72; x++ {
				d := x*x + y*y
				if d >= 50*50 && d < 72*72 {
					im.SetNRGBA(320+x, 200+y, color.NRGBA{byte(x + 40*i), byte(y), 0, 255})
				}
			}
		}
		m := tracker.observe(motionEncode(t, im, png.BestSpeed), "desktop")
		if m.Kind == "motion" || m.Streak != 0 {
			t.Fatalf("spinner mistaken for regional motion: %+v", m)
		}
	}
}

func TestComputerMotionRequiresRegionalContinuity(t *testing.T) {
	im := motionCanvas(768, 512)
	var tracker computerMotionTracker
	tracker.observe(motionEncode(t, im, png.BestSpeed), "desktop")
	for i, x := range []int{64, 432, 448} {
		motionPaint(im, image.Rect(x, 64, x+160, 224), i*37)
		m := tracker.observe(motionEncode(t, im, png.BestSpeed), "desktop")
		if i < 2 && (m.Kind != "local" || m.Streak != 1) || i == 2 && (m.Kind != "motion" || m.Streak != 2) {
			t.Fatalf("frame %d: %+v", i, m)
		}
	}
}

func TestComputerMotionBoundary(t *testing.T) {
	im := motionCanvas(257, 129)
	valid := motionEncode(t, im, png.BestSpeed)
	var tracker computerMotionTracker
	for _, layout := range []string{"left", "right", "left", "another foreground"} {
		if m := tracker.observe(valid, layout); m.Kind != "baseline" {
			t.Fatal("reused another surface", m)
		}
	}
	other := motionEncode(t, motionCanvas(288, 160), png.BestSpeed)
	if m := tracker.observe(other, "another foreground"); m.Kind != "baseline" {
		t.Fatal("reused a different size", m)
	}
	tracker.reset()
	if m := tracker.observe(valid, "left"); m.Kind != "baseline" {
		t.Fatal(m)
	}
	im.SetNRGBA(0, 0, color.NRGBA{})
	for _, bad := range []struct {
		p   []byte
		key string
	}{
		{nil, "left"}, {valid, ""}, {valid[:len(valid)-20], "left"},
		{make([]byte, (2<<20)+1), "left"}, {motionEncode(t, im, png.BestSpeed), "left"},
		{motionEncode(t, motionCanvas(4097, 16), png.BestSpeed), "left"},
	} {
		held := tracker.tiles
		if m := tracker.observe(bad.p, bad.key); m.Kind != "unknown" || tracker.tiles != nil {
			t.Fatal("invalid observation accepted", m)
		}
		for _, tile := range held {
			if tile != (motionTile{}) {
				t.Fatal("descriptor retained after reset")
			}
		}
		if m := tracker.observe(valid, "left"); m.Kind != "baseline" {
			t.Fatal("compared through a gap", m)
		}
	}
}

func TestComputerMotionConcurrentReset(t *testing.T) {
	var tracker computerMotionTracker
	p := motionEncode(t, motionCanvas(160, 128), png.BestSpeed)
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			for range 5 {
				if m := tracker.observe(p, "desktop"); m.Kind != "baseline" && m.Kind != "still" {
					t.Error(m)
				}
				tracker.reset()
			}
		})
	}
	wg.Wait()
}

func BenchmarkComputerMotion(b *testing.B) {
	im := motionCanvas(1920, 1080)
	var frames [2][]byte
	for i := range frames {
		motionPaint(im, image.Rect(160, 144, 1440, 864), i*37)
		frames[i] = motionEncode(b, im, png.BestSpeed)
	}
	for _, scene := range []string{"baseline", "still", "motion"} {
		b.Run(scene, func(b *testing.B) {
			var tracker computerMotionTracker
			tracker.observe(frames[0], "desktop")
			i := 0
			b.ReportAllocs()
			for b.Loop() {
				switch scene {
				case "baseline":
					tracker.reset()
				case "motion":
					i ^= 1
				}
				m := tracker.observe(frames[i], "desktop")
				if m.Kind != scene && !(scene == "motion" && m.Kind == "large") {
					b.Fatal(m)
				}
			}
		})
	}
}
