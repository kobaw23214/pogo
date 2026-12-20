package web

import (
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"strings"
	"testing"

	"github.com/yosukeno/pogo/computeruse/protocol"
	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/tools"
)

func perceptionFixture() (*tools.DecisionView, []protocol.Node, desktopChange) {
	v := &tools.DecisionView{Frame: "private-frame", Observation: "private-observation", TargetWidth: 800, TargetHeight: 450, ScreenMode: "Windowed", StatusItems: "48"}
	nodes := []protocol.Node{
		{Ref: "surface", Role: "Text", Name: "Desktop · Demo · private-title"},
		{Ref: "status_count", Role: "Text", Name: "Status bar · 48 items", Bounds: []int{0, 430, 68, 20}},
		{Ref: "private-action", Role: "Button", Name: "Zoom · top left", Actions: []string{"invoke"}},
		{Ref: "private-button", Role: "Button", Name: "Button · 结果", Actions: []string{"invoke"}, Bounds: []int{350, 260, 90, 20}},
	}
	change := desktopChange{last: computerMotion{Kind: "local", X: 620, Y: 120, W: 128, H: 60}}
	return v, nodes, change
}

func TestDesktopPerceptionVisibleUIAOnly(t *testing.T) {
	v, nodes, change := perceptionFixture()
	for _, name := range []string{
		"Open · private-app", "Focus · private-background", "Edit · private-typed",
		"ComboBox · private-choice", "Button · Token", "MenuItem · 密码",
		"Hyperlink · https://private-link", "TabItem · C:\\private-folder", "Zoom · private-position",
		"Button · private\u202econtrol", "Button · private\nreply",
	} {
		nodes = append(nodes, protocol.Node{Ref: "private-id", Role: "Button", Name: name, Actions: []string{"invoke"}, Bounds: []int{620, 120, 30, 16}})
	}
	nodes = append(nodes, protocol.Node{Role: "Text", Name: "TabItem · private-offscreen", Bounds: []int{791, 120, 20, 10}},
		protocol.Node{Role: "Text", Name: "Button · private-zero", Bounds: []int{10, 10, 0, 4}})
	for i := 0; i < 24; i++ {
		nodes = append(nodes, protocol.Node{Role: "Text", Name: fmt.Sprintf("MenuItem · choice %d", i), Bounds: []int{10, i * 10, 100, 10}})
	}
	nodes = append(nodes, protocol.Node{Role: "Text", Name: "Hyperlink · 最新", Bounds: []int{630, 120, 80, 20}})
	p := currentDesktopPerception(v, nodes, change)
	report := p.report()
	if !json.Valid([]byte(report)) || p.hintCount != len(p.hints) || p.hints[0].Label != "最新" || !p.hints[0].Overlap || p.hints[1].Label != "结果" || p.hints[1].Overlap {
		t.Fatalf("bad UIA prioritization %s", report)
	}
	for _, want := range []string{`"foreground":"Demo"`, `"mode":"Windowed"`, `"status_items":"48"`, `"status_xywh":[0,430,68,20]`, `"change_xywh":[620,120,128,60]`, `"foreground_regions":["top left"]`} {
		if !strings.Contains(report, want) {
			t.Fatal("missing", want, report)
		}
	}
	for _, bad := range []string{"private", "invoke", "密码", "Token", "choice 23", "status_count", "\"ref\""} {
		if strings.Contains(report, bad) {
			t.Fatal("unexpected field", bad)
		}
	}
	nodes[3].Bounds[0] = 999
	v.StatusItems = "2"
	if p.report() != report {
		t.Fatal("snapshot aliases a mutable view")
	}
}

func TestDesktopPerceptionRejectsUnstableAndRestrictedViews(t *testing.T) {
	v, nodes, change := perceptionFixture()
	for _, bad := range [][]protocol.Node{nil, nodes[1:], append(nodes, nodes[0]), append(nodes, protocol.Node{Ref: "desktop_restricted"}), {{Ref: "surface", Name: "Desktop · Protected view", Role: "Text"}}} {
		if currentDesktopPerception(v, bad, change).report() != "" {
			t.Fatal("unstable surface")
		}
	}
	for _, bad := range []*tools.DecisionView{nil, {Frame: "", TargetWidth: 800, TargetHeight: 450}, {Frame: "x", TargetWidth: 4096, TargetHeight: 4096}, {DesktopRestricted: true, Frame: "x", TargetWidth: 800, TargetHeight: 450}, {DesktopProtected: true, Frame: "x", TargetWidth: 800, TargetHeight: 450}} {
		if currentDesktopPerception(bad, nodes, change).report() != "" {
			t.Fatal("unavailable view")
		}
	}
	v.StatusItems = ""
	change.last.W = 400
	p := currentDesktopPerception(v, nodes, change)
	if strings.Contains(p.report(), "status_") || strings.Contains(p.report(), "change_xywh") {
		t.Fatal("invalid evidence", p.report())
	}
}

func TestDesktopPerceptionDetail(t *testing.T) {
	v, nodes, change := perceptionFixture()
	p := currentDesktopPerception(v, nodes, change)
	im := motionCanvas(v.TargetWidth, v.TargetHeight)
	motionPaint(im, im.Bounds(), 7)
	f := llm.Block{Type: llm.BlockImage, ImageRef: v.Frame, ImageW: v.TargetWidth, ImageH: v.TargetHeight, ImageMime: "image/png", DataURL: computerDataURL("image/png", motionEncode(t, im, png.BestSpeed)), Text: "private-label"}
	for question, r := range map[string]image.Rectangle{
		"状态栏写了几项？":   image.Rect(0, 406, 92, 450),
		"有什么变化？":     image.Rect(596, 96, 772, 204),
		"读出结果旁边的小字":  image.Rect(326, 236, 464, 304),
		"放大屏幕右下角的小字": image.Rect(510, 276, 800, 450),
	} {
		d, note, ok := p.detail(f, question)
		if !ok || d.ImageRef != "" || d.Text != "" || d.Type != llm.BlockImage || d.ImageW != r.Dx()*2 || d.ImageH != r.Dy()*2 || !strings.Contains(note, "Same frame") {
			t.Fatal("missing bounded view", question, d.ImageW, d.ImageH, note)
		}
		out := decodeDesktopPNG(d)
		if out == nil {
			t.Fatal("invalid png")
		}
		for y := 0; y < out.Bounds().Dy(); y++ {
			for x := 0; x < out.Bounds().Dx(); x++ {
				if im.NRGBAAt(r.Min.X+x/2, r.Min.Y+y/2) != out.NRGBAAt(x, y) {
					t.Fatal("pixel mismatch", x, y, question)
				}
			}
		}
	}
	assertNo := func(p desktopPerception, f llm.Block, q string) {
		t.Helper()
		if d, note, ok := p.detail(f, q); ok || note != "" || d.DataURL != "" {
			t.Fatal("unnecessary detail", q)
		}
	}
	assertNo(p, f, "怎么用？")
	assertNo(p, f, "看看小字")
	assertNo(p, f, "放大窗口左上角的小字")
	assertNo(p, f, "放大屏幕左上角和右下角的小字")
	v.ForegroundDetail = true
	detail := currentDesktopPerception(v, nodes, change)
	if detail.detailBox("窗口左上角写的是什么") != (perceptionBox{0, 0, 266, 150}) {
		t.Fatal("foreground corner not localized")
	}
	assertNo(detail, f, "屏幕左上角的文字呢")
	bad := f
	bad.ImageRef = "previous"
	assertNo(p, bad, "总数")
	bad = f
	bad.ImageH++
	assertNo(p, bad, "总数")
	bad = f
	bad.DataURL = "data:image/png;base64,not-png"
	assertNo(p, bad, "总数")
	change.last.W = 600
	change.last.X = 100
	assertNo(currentDesktopPerception(v, nodes, change), f, "变化")
	v.ZoomedView = true
	v.ForegroundDetail = true
	assertNo(currentDesktopPerception(v, nodes, change), f, "总数")
}
