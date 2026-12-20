package web

import (
	"image"
	"image/color"
	"image/draw"
	"slices"
	"strings"
	"testing"
	"time"

	cu "github.com/yosukeno/pogo/computeruse"
	"github.com/yosukeno/pogo/computeruse/protocol"
	"github.com/yosukeno/pogo/llm"
)

// A window can be in front before its client area is painted. The host
// should coalesce the first blank frame without another model or key call.
func TestComputerLaunchWaitsForPaint(t *testing.T) {
	const version = "pogo-win/16"
	const goal = "请打开示例查看器，查看里面的内容。只根据画面读出当前页面名称和两个可见的列标题。"
	t.Setenv("KIMI_API_KEY", "test-only")
	d := newComputerLab(t)
	h, capture := newStudioHarness(t, []llm.Response{
		toolTurn("computer", `{"action":"act","op":{"kind":"hotkey","key":"ctrl+shift+esc"}}`),
		textTurn("页面为概览，列标题为名称和状态。"),
	}, d.enable, enableRealtimeVision)
	d.connectVersion(h, version)
	_, sid := computerSession(t, h)
	var sel struct{ Ticket string }
	computerRead(t, h.do("POST", "/api/sessions/"+sid+"/computer-selection", studioBody(map[string]any{
		"device": d.device, "control": true, "visual": true, "full_desktop": true, "vision_model": "k3",
	})), 200, &sel)
	computerPromptMessage(t, h, sid, sel.Ticket, 202, goal)
	x := &liveLab{d, h, sid, sel.Ticket}
	d.channel(cu.ConnectPath, version, d.read("control.open").ID)
	req := d.read("lease.request")
	grant := computerReply(req, "lease.granted")
	grant.Window, grant.Capabilities, grant.TTLMS, grant.FullDesktop, grant.DesktopFusion = "screen", req.Capabilities, req.TTLMS, true, true
	d.send(grant)

	img := image.NewRGBA(image.Rect(0, 0, 800, 450))
	draw.Draw(img, img.Bounds(), image.White, image.Point{}, draw.Src)
	draw.Draw(img, image.Rect(0, 0, 800, 48), image.Black, image.Point{}, draw.Src)
	rtPixels(t, d, 1, "before", false, 10000, img,
		protocol.Node{Ref: "surface", Role: "Text", Name: "Desktop · InitialFixture · Home"},
		protocol.Node{Ref: "desktop_epoch", Role: "Text", Name: "300"},
		protocol.Node{Ref: "keyboard", Role: "Edit", Name: "Keyboard", Actions: []string{"set_value"}})
	cmd := d.read("act")
	if cmd.Observation != "before" || cmd.Op == nil || cmd.Op.Kind != "hotkey" || cmd.Op.Key != "ctrl+shift+escape" {
		t.Fatal("expected the launch shortcut on the original desktop")
	}
	d.send(computerReply(cmd, "accepted"))
	receipt := computerReply(cmd, "result")
	receipt.Status, receipt.Evidence = "verified", "ui_state"
	d.send(receipt)

	// Both destination samples have positive, identical foreground identity,
	// bounds and epoch. Only pixel evidence can distinguish the transition.
	nodes := append(readOnlyNodes(), protocol.Node{Ref: "other", Role: "Button", Name: "Open · AlternateFixture", Actions: []string{"invoke"}})
	draw.Draw(img, img.Bounds(), image.White, image.Point{}, draw.Src)
	img.SetRGBA(163, 118, color.RGBA{R: 15, G: 90, B: 160, A: 255})
	rtPixels(t, d, 2, "unpainted", false, 10000, img, nodes...)

	// Mock a header and two columns of differently sized text rows.
	header := color.NRGBA{R: 30, G: 116, B: 76, A: 255}
	draw.Draw(img, image.Rect(174, 129, 507, 158), image.NewUniform(header), image.Point{}, draw.Src)
	for i := range 6 {
		y := 170 + 21*i
		for _, x := range []int{183, 355} {
			draw.Draw(img, image.Rect(x, y, x+75+i*9, y+8), image.Black, image.Point{}, draw.Src)
		}
	}
	rtPixels(t, d, 3, "painted", false, 10000, img, nodes...)
	d.send(computerReply(d.read("stop"), "stopped"))
	waitFor(t, 3*time.Second, func() bool { return !h.session(sid).Active() })
	if b := h.session(sid).hub.runBrief(); b.EndReason != "completed" || b.Error != "" {
		t.Fatalf("unexpected launch outcome %q, %q", b.EndReason, b.Error)
	}
	if p := x.pulse().Realtime; p == nil || p.Actions != 1 || p.Decisions != 2 || p.Observations != 2 ||
		p.Captures != 3 || p.CoalescedReads != 1 || p.Waits != 0 || p.RepeatReads != 0 {
		t.Fatalf("unexpected launch work: %+v", p)
	}
	_, counts, history, _ := capture.snapshot()
	if !slices.Equal(counts, []int{1, 0}) || len(history) != 2 || len(history[1]) != 1 {
		t.Fatalf("expected one decision and one tool-free answer, tool counts %v", counts)
	}
	answer := history[1][0]
	if !strings.Contains(answer.Text(), "Same frame, 2x") || strings.Contains(answer.Text(), "Previous image") ||
		strings.Contains(answer.Text(), "AlternateFixture") {
		t.Fatal("expected only the painted foreground and a detail from that frame")
	}
	var sizes []image.Point
	for _, b := range answer.Content {
		if b.Type != llm.BlockImage {
			continue
		}
		pic := decodeDesktopPNG(b)
		if pic == nil || b.ImageRef != "" {
			t.Fatal("missing or unprojected model image")
		}
		pt := image.Pt(186, 145)
		if pic.Bounds().Size() != img.Bounds().Size() {
			// The readOnlyNodes foreground begins at (155,110). Allow
			// for the 24-pixel margin around the 2x foreground detail.
			pt = pt.Sub(image.Pt(155-24, 110-24)).Mul(2)
		}
		if got := pic.NRGBAAt(pt.X, pt.Y); got != header {
			t.Fatalf("unpainted or stale frame reached the model, header pixel %v", got)
		}
		sizes = append(sizes, pic.Bounds().Size())
	}
	if len(sizes) != 2 || !slices.Contains(sizes, img.Bounds().Size()) || !slices.Contains(sizes, image.Pt(852, 500)) {
		t.Fatalf("expected only the final overview and its detail, got %v", sizes)
	}
}
