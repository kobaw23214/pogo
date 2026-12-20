package web

import (
	cu "github.com/yosukeno/pogo/computeruse"
	"github.com/yosukeno/pogo/computeruse/protocol"
	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/tools"
	"image"
	"image/color"
	"image/draw"
	"slices"
	"strings"
	"testing"
	"time"
)

func readOnlyNodes() []protocol.Node {
	return []protocol.Node{
		{Ref: "desktop_restricted", Role: "Text", Name: "Use Open or Focus only"},
		{Ref: "surface", Role: "Text", Name: "Desktop · No stable foreground"},
		{Ref: "elevated_foreground", Role: "Text", Name: "SampleViewer", Bounds: []int{155, 110, 378, 202}},
		{Ref: "desktop_epoch", Role: "Text", Name: "301"},
		{Ref: "keyboard", Role: "Edit", Name: "private-keyboard", Actions: []string{"set_value"}},
		{Ref: "unsafe", Role: "Button", Name: "Button · private-label", Actions: []string{"invoke"}, Bounds: []int{30, 40, 40, 30}},
	}
}

func TestDesktopReadOnlyViewSeparation(t *testing.T) {
	nodes := readOnlyNodes()
	obs := cu.Observation{ID: "fresh", Frame: &protocol.Frame{FrameID: "frame", Revision: 1, Width: 800, Height: 450}, Nodes: nodes}
	var task computerTask
	w := &task.workspace
	w.desktop, w.enabled = true, true
	data, err := w.presentFrame(obs, true)
	checkComputer(t, err)
	v := w.view
	if !v.ReadOnlyPixels || !v.DesktopRestricted || v.DesktopProtected || v.ElevatedForeground != "SampleViewer" || len(v.Refs) != 0 || v.DesktopField || strings.Contains(string(data), "private-") || strings.Contains(string(data), "masked") {
		t.Fatal("invalid read-only view", string(data))
	}
	state := tools.ComputerState{View: v, Actions: []string{"act", "finish"}}
	task.desktopOperations(&state, []string{"point", "set_value", "invoke", "scroll"})
	if len(state.Operations) != 0 || slices.Contains(state.Actions, "act") {
		t.Fatal("reading granted control")
	}
	for _, kind := range []string{"click", "invoke", "press", "type", "wheel"} {
		if w.admit(tools.ComputerRequest{Action: "act", Observation: obs.ID, Op: &protocol.Operation{Kind: kind, Ref: "elevated_foreground"}}) {
			t.Fatal("writable view", kind)
		}
	}
	p := currentDesktopPerception(v, nodes, desktopChange{})
	if p.report() == "" || strings.Contains(p.report(), "private-") || !strings.Contains(p.report(), `"read_only":true`) {
		t.Fatal("incorrect view", p.report())
	}
	key := frameLayout(nodes, 800, 450, true)
	if key == "" || frameLayout(nodes, 800, 450, false) != "" || frameLayout(nodes[:3], 800, 450, true) != "" {
		t.Fatal("missing epoch guard")
	}
	nodes[3].Name = "302"
	if key == frameLayout(nodes, 800, 450, true) {
		t.Fatal("crossed foreground epochs")
	}
	nodes[2].Bounds = nil
	data, err = w.presentFrame(obs, false)
	checkComputer(t, err)
	if w.view.ReadOnlyPixels || !strings.Contains(string(data), "masked") || currentDesktopPerception(w.view, nodes, desktopChange{}).report() != "" {
		t.Fatal("legacy grant upgraded")
	}
	nodes[1].Name = "Desktop · Protected view"
	_, err = w.presentFrame(obs, true)
	checkComputer(t, err)
	if !w.view.DesktopProtected || w.view.ReadOnlyPixels || w.view.ElevatedForeground != "" {
		t.Fatal("explicit protected surface")
	}
}

// Exercise selection, v16 gateway, real PNG upload, model preparation and
// vision aside. Neither request may be given an input reference.
func TestDiveReadOnlyVisualRoundTrip(t *testing.T) {
	x, rig := setupSceneVersion(t, false, "pogo-win/16", "查看当前窗口里面的内容，读出栏目")
	img := image.NewRGBA(image.Rect(0, 0, 800, 450))
	draw.Draw(img, img.Bounds(), image.White, image.Point{}, draw.Src)
	img.Set(186, 145, color.RGBA{42, 80, 130, 255})
	nodes := readOnlyNodes()
	rtPixels(t, x.computerLab, 1, "read1", false, 10000, img, nodes...)
	verify := func(m []llm.Message) {
		t.Helper()
		text := m[0].Text()
		for _, bad := range []string{"private-", "masked", "Previous image", "elevated_foreground", "no desktop image"} {
			if strings.Contains(text, bad) {
				t.Fatal("incorrect scope", bad)
			}
		}
		if !strings.Contains(text, "SampleViewer") || !strings.Contains(text, "Same frame, 2x") {
			t.Fatal("missing visual evidence", text)
		}
		sizes := []int{}
		for _, b := range m[0].Content {
			if b.Type != llm.BlockImage {
				continue
			}
			if b.ImageRef != "" {
				t.Fatal("private ref")
			}
			pic := decodeDesktopPNG(b)
			if pic == nil {
				t.Fatal("missing image")
			}
			x, y := 186, 145
			if b.ImageW != 800 {
				x, y = (x-155+24)*2, (y-110+24)*2
			}
			if got := pic.NRGBAAt(x, y); got.R != 42 || got.G != 80 || got.B != 130 {
				t.Fatal("foreground pixel lost", got)
			}
			sizes = append(sizes, b.ImageW)
		}
		if len(sizes) != 2 || !slices.Contains(sizes, 800) {
			t.Fatal("expected view and same-frame detail", sizes)
		}
	}
	verify(receiveScene(t, rig.actor))
	rig.answer <- textTurn("可见栏目")
	if code, _ := sceneAsk(t, x, `{"dive":true,"desktop_view":true,"question":"读出里面的栏目"}`, x.ticket); code != 200 {
		t.Fatal(code)
	}
	verify(receiveScene(t, rig.observer))
	rig.release <- toolTurn("computer", `{"action":"finish","text":"完成"}`)
	x.send(computerReply(x.read("stop"), "stopped"))
	waitFor(t, 3*time.Second, func() bool { return !x.h.session(x.sid).Active() })
	if p := x.pulse().Realtime; p.Actions != 0 || p.Captures != 1 {
		t.Fatal("extra input or capture")
	}
}
