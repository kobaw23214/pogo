package web

import (
	"bytes"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	cu "github.com/yosukeno/pogo/computeruse"
	"github.com/yosukeno/pogo/computeruse/protocol"
	rt "github.com/yosukeno/pogo/computeruse/realtime"
	"github.com/yosukeno/pogo/llm"
)

func desktopPNG(t testing.TB, im image.Image) llm.Block {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, im); err != nil {
		t.Fatal(err)
	}
	return llm.Block{Type: llm.BlockImage, ImageMime: "image/png", DataURL: computerDataURL("image/png", b.Bytes()), ImageW: im.Bounds().Dx(), ImageH: im.Bounds().Dy()}
}

func TestComputerDesktopChangedExtent(t *testing.T) {
	random := rand.New(rand.NewPCG(33, 73))
	a, b := image.NewNRGBA(image.Rect(0, 0, 103, 97)), image.NewNRGBA(image.Rect(0, 0, 103, 97))
	for i := 0; i < 300; i++ {
		clear(b.Pix)
		want := image.Rectangle{}
		for j := 0; j < i%37; j++ {
			x, y := random.IntN(103), random.IntN(97)
			b.SetNRGBA(x, y, color.NRGBA{G: 1})
			want = want.Union(image.Rect(x, y, x+1, y+1))
		}
		if got := desktopExtent(a, b); got != want {
			t.Fatalf("missed changes %v %v", got, want)
		}
	}
}

func TestComputerDesktopComparisonKeepsLatest(t *testing.T) {
	task := &computerTask{realtime: rt.New(), workspace: workspace{enabled: true, desktop: true},
		vision: computerVision{continuous: true, desktopFusion: true, fullDesktop: true}}
	feed := func(i int) {
		t.Helper()
		o := replayScene(i, true)
		if !task.realtime.Present(o.Frame.Revision) {
			t.Fatal("stale")
		}
		checkComputer(t, task.storeObservationLocked(o, nil, "obs"))
	}
	feed(5)
	task.rememberViewLocked()
	feed(6)
	var b llm.Block
	task.modelFramesLocked(&b)
	ok := task.canProjectHistoryLocked(b.Images)
	if !ok || len(b.Images) != 2 {
		t.Fatal("comparison missing")
	}
	original, newest := b.Images[0].DataURL, b.Images[1].DataURL
	out, note, ok := projectHistory(b.Images)
	if !ok || !strings.Contains(note, "Previous crop at") || out.ImageW >= b.Images[0].ImageW || out.ImageH >= b.Images[0].ImageH ||
		task.vision.previous.DataURL != original || task.image.DataURL != newest {
		t.Fatal("wrong image changed")
	}
	task.workspace.nodes[0].Name = "Foreground detail · Demo"
	if task.canProjectHistoryLocked(b.Images) {
		t.Fatal("surface changed")
	}
	task.workspace.nodes[0].Name = "Desktop · Demo"
	b.Images[0].ImageW--
	if task.canProjectHistoryLocked(b.Images) {
		t.Fatal("geometry changed")
	}
	b.Images[0].ImageW++
	task.live.refresh = true
	if task.canProjectHistoryLocked(b.Images) {
		t.Fatal("freshness lost")
	}
	task.live.refresh = false
	b.Images[0].DataURL = "data:image/png;base64,eA=="
	if _, _, ok := projectHistory(b.Images); ok {
		t.Fatal("corrupt input")
	}
}

func TestComputerDesktopFlatMarginAndControlBounds(t *testing.T) {
	task := &computerTask{realtime: rt.New(), workspace: workspace{enabled: true, desktop: true}, vision: computerVision{continuous: true, fullDesktop: true}}
	o := replayFrame(9)
	task.realtime.Present(o.Frame.Revision)
	checkComputer(t, task.storeObservationLocked(o, nil, "obs"))
	frames := []llm.Block{*task.image}
	if task.canProjectHistoryLocked(frames) {
		t.Fatal("single image cannot be cropped")
	}
	var data struct {
		Invoke []protocol.Node `json:"invoke_buttons"`
	}
	checkComputer(t, json.Unmarshal([]byte(task.data), &data))
	if len(data.Invoke) != 23 || task.workspace.view.Refs[data.Invoke[2].Ref] != "link1" ||
		!strings.Contains(task.data, "Link · Item 01") || strings.Contains(task.data, "frame1") {
		t.Fatal("lost or leaked aliases")
	}
	im := decodeDesktopPNG(frames[0])
	im.SetNRGBA(1918, 1078, color.NRGBA{255, 255, 255, 253})
	if decodeDesktopPNG(desktopPNG(t, im)) != nil {
		t.Fatal("accepted transparency")
	}
	bad := frames[0]
	bad.ImageW = 32
	if decodeDesktopPNG(bad) != nil {
		t.Fatal("wrong size")
	}
	bad.ImageMime = "image/jpeg"
	if decodeDesktopPNG(bad) != nil {
		t.Fatal("unexpected codec")
	}
	if cu.InspectDesktopEdges(im).SpansFrame(cu.DesktopEdges{}) {
		t.Fatal("missing edge data")
	}
}

// This opt-in companion consumes only generated images from the local study.
func TestComputerDesktopOCRProjection(t *testing.T) {
	dir := os.Getenv("POGO_SYNTHETIC_DETAIL")
	if dir == "" {
		t.Skip("offline OCR study")
	}
	for i := 0; i < 120; i++ {
		path := filepath.Join(dir, strconv.Itoa(i)+".png")
		raw, err := os.ReadFile(path)
		checkComputer(t, err)
		cfg, err := png.DecodeConfig(bytes.NewReader(raw))
		checkComputer(t, err)
		o := cu.Observation{Frame: &protocol.Frame{FrameID: "synthetic", Revision: 1, Width: cfg.Width, Height: cfg.Height}, MIME: "image/png", Pixels: raw}
		task := &computerTask{realtime: rt.New(), workspace: workspace{enabled: true, desktop: true}, vision: computerVision{continuous: true, fullDesktop: true}}
		task.realtime.Present(1)
		checkComputer(t, task.storeObservationLocked(o, nil, "obs"))
		frames := []llm.Block{*task.image}
		src := decodeDesktopPNG(frames[0])
		current := image.NewNRGBA(src.Bounds())
		for j := 0; j < len(current.Pix); j += 4 {
			copy(current.Pix[j:j+4], src.Pix[:4])
		}
		out, note, ok := projectHistory(append(frames, desktopPNG(t, current)))
		if ok || out.DataURL != frames[0].DataURL || note != "" {
			t.Fatal("text-bearing previous frame changed", i)
		}
		checkComputer(t, os.WriteFile(path+".xy", []byte("0,0"), 0600))
		im := decodeDesktopPNG(out)
		for row := 0; row < im.Rect.Dy(); row++ {
			si := row * src.Stride
			if !bytes.Equal(im.Pix[row*im.Stride:(row+1)*im.Stride], src.Pix[si:si+im.Stride]) {
				t.Fatal("glyph shifted", i)
			}
		}
		f, err := os.Create(path + ".projected")
		checkComputer(t, err)
		checkComputer(t, png.Encode(f, im))
		checkComputer(t, f.Close())
	}
}

func TestComputerHistoryFillRejectsText(t *testing.T) {
	im := image.NewNRGBA(image.Rect(0, 0, 64, 64))
	c := color.NRGBA{R: 1}
	for y := 0; y < 64; y++ {
		for x := 0; x < 32; x++ {
			im.SetNRGBA(x, y, c)
		}
	}
	if !simpleHistoryFill(im, im.Bounds()) {
		t.Fatal("straight boundary rejected")
	}
	im.SetNRGBA(42, 50, c)
	if simpleHistoryFill(im, im.Bounds()) {
		t.Fatal("one-pixel indicator lost")
	}
	a, b := replayFrame(5), replayFrame(6)
	pair := []llm.Block{}
	for _, f := range []cu.Observation{a, b} {
		pair = append(pair, llm.Block{ImageW: f.Frame.Width, ImageH: f.Frame.Height, DataURL: computerDataURL(f.MIME, f.Pixels), ImageMime: f.MIME})
	}
	if _, _, ok := projectHistory(pair); ok {
		t.Fatal("digit transition must retain both full frames")
	}
}
