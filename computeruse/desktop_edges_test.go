package computeruse

import (
	"encoding/json"
	"image"
	"image/color"
	"testing"
)

func TestDesktopEdgeHintsOnlyReject(t *testing.T) {
	im := image.NewRGBA(image.Rect(0, 0, 1440, 810))
	base := InspectDesktopEdges(im)
	im.SetRGBA(0, 0, color.RGBA{R: 1})
	one := InspectDesktopEdges(im)
	if one.SpansFrame(base) {
		t.Fatal("one corner disables all comparisons")
	}
	im.SetRGBA(1439, 809, color.RGBA{B: 1})
	both := InspectDesktopEdges(im)
	if !both.SpansFrame(base) || both.SpansFrame(DesktopEdges{}) {
		t.Fatal("bad early rejection")
	}
	raw, _ := json.Marshal(Observation{Edges: both})
	blank, _ := json.Marshal(Observation{})
	if string(raw) != string(blank) {
		t.Fatal("persisted private hints")
	}
}

func BenchmarkDesktopEdges(b *testing.B) {
	im := image.NewRGBA(image.Rect(0, 0, 1920, 1080))
	b.ReportAllocs()
	for b.Loop() {
		_ = InspectDesktopEdges(im)
	}
}
