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

// The destination is input-restricted but it still advertises another Open
// entry. Only the user's remaining goal may narrow this turn to narration.
func TestComputerLaunchReadbackFlow(t *testing.T) {
	const version = "pogo-win/16"
	const otherApp = "Open · AlternateFixture"
	const answer = "当前页面是概览，两个可见列标题为名称、状态。"
	for _, tc := range []struct {
		name, goal string
		readback   bool
	}{
		{"inspect", "请打开示例查看器，查看里面的内容。只根据画面读出当前页面名称和两个可见的列标题。", true},
		{"more-work", "请打开示例查看器，查看里面的内容，然后切换到另一个应用搜索项目。", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("KIMI_API_KEY", "test-only")
			d := newComputerLab(t)
			last := textTurn(answer)
			if !tc.readback {
				last = toolTurn("computer", `{"action":"finish","text":"需要确认另一个应用的名称。"}`)
			}
			h, capture := newStudioHarness(t, []llm.Response{
				toolTurn("computer", `{"action":"act","op":{"kind":"hotkey","key":"ctrl+shift+esc"}}`),
				last,
			}, d.enable, enableRealtimeVision)
			d.connectVersion(h, version)
			_, sid := computerSession(t, h)
			var sel struct{ Ticket string }
			computerRead(t, h.do("POST", "/api/sessions/"+sid+"/computer-selection", studioBody(map[string]any{
				"device": d.device, "control": true, "visual": true, "full_desktop": true, "vision_model": "k3",
			})), 200, &sel)
			computerPromptMessage(t, h, sid, sel.Ticket, 202, tc.goal)
			x := &liveLab{d, h, sid, sel.Ticket}
			d.channel(cu.ConnectPath, version, d.read("control.open").ID)
			q := d.read("lease.request")
			grant := computerReply(q, "lease.granted")
			grant.Window, grant.Capabilities, grant.TTLMS, grant.FullDesktop, grant.DesktopFusion = "screen", q.Capabilities, q.TTLMS, true, true
			d.send(grant)

			img := image.NewRGBA(image.Rect(0, 0, 800, 450))
			draw.Draw(img, img.Bounds(), image.White, image.Point{}, draw.Src)
			rtPixels(t, d, 1, "before", false, 10000, img,
				protocol.Node{Ref: "surface", Role: "Text", Name: "Desktop · InitialFixture · Home"},
				protocol.Node{Ref: "desktop_epoch", Role: "Text", Name: "300"},
				protocol.Node{Ref: "keyboard", Role: "Edit", Name: "Keyboard", Actions: []string{"set_value"}})
			cmd := d.read("act")
			if cmd.Observation != "before" || cmd.Op == nil || cmd.Op.Kind != "hotkey" || cmd.Op.Key != "ctrl+shift+escape" {
				t.Fatal("expected a single shortcut bound to the original observation")
			}
			d.send(computerReply(cmd, "accepted"))
			receipt := computerReply(cmd, "result")
			receipt.Status, receipt.Evidence = "verified", "ui_state"
			d.send(receipt)

			// This marker only exists after the switch. Both the overview
			// and the crop must contain it, in their own coordinate systems.
			for y := 178; y < 274; y += 16 {
				for x := 180; x < 498; x += 16 {
					draw.Draw(img, image.Rect(x, y, x+9, y+8), image.Black, image.Point{}, draw.Src)
				}
			}
			img.SetRGBA(186, 145, color.RGBA{R: 42, G: 80, B: 130, A: 255})
			nodes := append(readOnlyNodes(), protocol.Node{Ref: "other", Role: "Button", Name: otherApp, Actions: []string{"invoke"}})
			rtPixels(t, d, 2, "after", false, 10000, img, nodes...)
			d.send(computerReply(d.read("stop"), "stopped"))
			waitFor(t, 3*time.Second, func() bool { return !h.session(sid).Active() })
			if b := h.session(sid).hub.runBrief(); b.EndReason != "completed" || b.Error != "" {
				t.Fatalf("unexpected run outcome %q, %q", b.EndReason, b.Error)
			}
			if p := x.pulse().Realtime; p == nil || p.Actions != 1 || p.Observations != 2 || p.Captures != 2 ||
				p.Decisions != 2 || p.RepeatReads != 0 || p.Waits != 0 {
				t.Fatalf("expected one action, two observations and two model calls: %+v", p)
			}
			_, counts, history, _ := capture.snapshot()
			if len(history) != 2 || len(history[1]) != 1 || len(counts) != 2 || counts[0] != 1 {
				t.Fatalf("unexpected model requests, tool counts %v", counts)
			}
			reply := history[1][0]
			if !tc.readback {
				if counts[1] != 1 || !strings.Contains(reply.Text(), otherApp) {
					t.Fatal("multi-step request lost its next operation")
				}
				return
			}
			if counts[1] != 0 || !strings.Contains(studioBody(h.session(sid).Hub().Snapshot()), answer) {
				t.Fatal("expected a plain-text answer without any tools")
			}
			for _, bad := range []string{"Open ·", "AlternateFixture", "private-", "InitialFixture", "Previous image"} {
				if strings.Contains(reply.Text(), bad) {
					t.Fatalf("unexpected action or historical context: %s", bad)
				}
			}
			if !strings.Contains(reply.Text(), "Same frame, 2x") || !strings.Contains(reply.Text(), "SampleViewer") {
				t.Fatal("missing foreground evidence or same-frame detail")
			}
			var sizes []image.Point
			for _, b := range reply.Content {
				if b.Type != llm.BlockImage {
					continue
				}
				pic := decodeDesktopPNG(b)
				if b.ImageRef != "" || pic == nil {
					t.Fatal("private image handle or invalid PNG")
				}
				pt := image.Pt(186, 145)
				if b.ImageW != 800 {
					// The foreground starts at (155,110) with 24 px padding.
					pt = pt.Sub(image.Pt(155-24, 110-24)).Mul(2)
				}
				if pixel := pic.NRGBAAt(pt.X, pt.Y); pixel != (color.NRGBA{R: 42, G: 80, B: 130, A: 255}) {
					t.Fatal("the crop and overview must both come from the destination")
				}
				sizes = append(sizes, pic.Bounds().Size())
			}
			if len(sizes) != 2 || !slices.Contains(sizes, image.Pt(800, 450)) || !slices.Contains(sizes, image.Pt(852, 500)) {
				t.Fatalf("unexpected detail and overview sizes %v", sizes)
			}
		})
	}
}
