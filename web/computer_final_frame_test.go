package web

import (
	"slices"
	"strings"
	"testing"
	"time"

	cu "github.com/yosukeno/pogo/computeruse"
	"github.com/yosukeno/pogo/computeruse/protocol"
	"github.com/yosukeno/pogo/llm"
)

// Start at the end of the budget. Exercise the complete gateway/agent path
// without spending 60+ turns replaying the earlier part of a conversation.
func TestDesktopFinalFrameBudget(t *testing.T) {
	for _, write := range []bool{true, false} {
		name := "read_only"
		if write {
			name = "last_click_then_read"
		}
		t.Run(name, func(t *testing.T) {
			t.Setenv("KIMI_API_KEY", "test-only")
			d := newComputerLab(t)
			turns := []llm.Response{textTurn("最后画面已核对。")}
			if write {
				turns = append([]llm.Response{toolTurn("computer", `{"action":"act","op":{"kind":"click","x":4,"y":3}}`)}, turns...)
			}
			h, c := newStudioHarness(t, turns, d.enable, enableRealtimeVision)
			const version = "pogo-win/19"
			d.connectVersion(h, version)
			_, sid := computerSession(t, h)
			var sel struct{ Ticket string }
			computerRead(t, h.do("POST", "/api/sessions/"+sid+"/computer-selection", studioBody(map[string]any{"device": d.device, "control": true, "visual": true, "full_desktop": true, "vision_model": "k3"})), 200, &sel)
			sess := h.session(sid)
			sess.mu.Lock()
			task := sess.pendingComputer
			sess.mu.Unlock()
			computerPromptMessage(t, h, sid, sel.Ticket, 202, "查看当前桌面上的变化")
			d.channel(cu.ConnectPath, version, d.read("control.open").ID)
			q := d.read("lease.request")
			task.mu.Lock()
			task.driver.steps = maxFullDesktopSteps - 1
			if write {
				task.driver.steps--
			}
			task.mu.Unlock()
			g := computerReply(q, "lease.granted")
			g.Window, g.Capabilities, g.TTLMS, g.FullDesktop, g.DesktopFusion = "screen", q.Capabilities, q.TTLMS, true, true
			d.send(g)
			show := func(n int64, caption string) {
				rtFrame(t, d, n, protocol.NewID(), protocol.Node{Ref: "surface", Role: "Text", Name: "Desktop · Example · " + caption})
			}
			if write {
				show(1, "before")
				op := d.read("act")
				if op.Op.Kind != "click" {
					t.Fatal("unexpected last action")
				}
				d.send(computerReply(op, "accepted"))
				result := computerReply(op, "result")
				result.Status, result.Evidence = "verified", "ui_state"
				d.send(result)
			}
			show(2, "after")
			d.send(computerReply(d.read("stop"), "stopped"))
			waitFor(t, 3*time.Second, func() bool { return !sess.Active() })
			_, counts, hist, _ := c.snapshot()
			if len(hist) != len(turns) || counts[len(counts)-1] != 0 {
				t.Fatalf("expected one tool-free final readback, got %v", counts)
			}
			final := hist[len(hist)-1][0]
			if !slices.ContainsFunc(final.Content, func(b llm.Block) bool { return b.Type == llm.BlockImage && b.DataURL != "" }) || !strings.Contains(final.Text(), "Final read-only observation") {
				t.Fatal("missing final frame")
			}
		})
	}
}
