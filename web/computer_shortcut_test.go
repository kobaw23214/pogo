package web

import (
	"strings"
	"testing"
	"time"

	cu "github.com/yosukeno/pogo/computeruse"
	"github.com/yosukeno/pogo/computeruse/protocol"
	"github.com/yosukeno/pogo/llm"
)

func TestComputerShortcutAlternatePath(t *testing.T) {
	for _, mode := range []string{"legacy", "unsupported", "refused", "supported", "ignored"} {
		t.Run(mode, func(t *testing.T) {
			t.Setenv("KIMI_API_KEY", "test-only")
			d := newComputerLab(t)
			version := "pogo-win/15"
			if mode == "legacy" {
				version = "pogo-win/14"
			}
			key := "Control + Shift + Esc"
			if mode == "unsupported" || mode == "ignored" {
				key = "unavailable-key"
			}
			proposal := toolTurn("computer", `{"action":"act","op":{"kind":"hotkey","key":"`+key+`"}}`)
			finish := toolTurn("computer", `{"action":"finish","text":"confirmed"}`)
			turns := []llm.Response{proposal, toolTurn("computer", `{"action":"act","op":{"kind":"click","x":4,"y":3}}`), finish}
			if mode == "supported" {
				turns = []llm.Response{proposal, finish}
			}
			if mode == "ignored" {
				turns = []llm.Response{proposal, proposal}
			}
			h, cap := newStudioHarness(t, turns, d.enable, enableRealtimeVision)
			d.connectVersion(h, version)
			_, sid := computerSession(t, h)
			a := admitComputer(t, h, sid, "打开应用并观察窗口")
			if a.Computer == nil || !a.Computer.FullDesktop {
				t.Fatal("desktop selection")
			}
			x := &liveLab{d, h, sid, a.Computer.Ticket}
			d.channel(cu.ConnectPath, version, d.read("control.open").ID)
			q := d.read("lease.request")
			grant := computerReply(q, "lease.granted")
			grant.Window, grant.Capabilities, grant.TTLMS, grant.FullDesktop, grant.DesktopFusion = "screen", q.Capabilities, q.TTLMS, true, true
			d.send(grant)
			show := func(i int64, id string) {
				rtImage(t, d, i, id, false, protocol.Node{Ref: "keyboard", Role: "Edit", Name: "Keyboard", Actions: []string{"set_value"}}, protocol.Node{Ref: "surface", Role: "Text", Name: "Desktop · Fixture"})
			}
			act := func(id, kind, key, status string) {
				op := d.read("act")
				if op.Observation != id || op.Op.Kind != kind || op.Op.Key != key {
					t.Fatalf("incorrect action %v", op.Op)
				}
				d.send(computerReply(op, "accepted"))
				r := computerReply(op, "result")
				r.Status = status
				if status == "verified" {
					r.Evidence = "ui_state"
				}
				d.send(r)
			}
			show(1, "original")
			if mode == "supported" || mode == "refused" {
				receipt := "verified"
				if mode == "refused" {
					receipt = "not_executed"
				}
				act("original", "hotkey", "ctrl+shift+escape", receipt)
			}
			show(2, "newer")
			if mode != "ignored" && mode != "supported" {
				act("newer", "click", "", "verified")
				show(3, "after")
			}
			d.send(computerReply(d.read("stop"), "stopped"))
			waitFor(t, 3*time.Second, func() bool { return !h.session(sid).Active() })
			_, _, hist, _ := cap.snapshot()
			if len(hist) != len(turns) {
				t.Fatal("wrong number of model turns", len(hist))
			}
			if mode != "supported" && !strings.Contains(studioBody(hist[1]), "Keyboard route unavailable") {
				t.Fatal("missing fallback instruction")
			}
			if mode == "refused" && !strings.Contains(studioBody(hist[2]), "Shortcuts refused on this application in this task: ctrl+shift+escape") {
				t.Fatal("pointer fallback lost the previous shortcut refusal")
			}
			if mode == "ignored" {
				if x.pulse().Realtime.Actions != 0 || h.session(sid).hub.runBrief().Error != "computer_decision/key_unavailable" {
					t.Fatal("replayed bad shortcut or lost outcome")
				}
			} else if h.session(sid).hub.runBrief().EndReason != "completed" {
				t.Fatal("not finished")
			}
		})
	}
}

// A transition between surveys must not become a negative answer from the
// previous window. Both frames are read-only and only the final one is sent.
func TestComputerShortcutTransientReadback(t *testing.T) {
	for _, scenario := range []string{"switch", "stable", "unresolved"} {
		t.Run(scenario, func(t *testing.T) {
			t.Setenv("KIMI_API_KEY", "test-only")
			d := newComputerLab(t)
			h, cap := newStudioHarness(t, []llm.Response{
				toolTurn("computer", `{"action":"act","op":{"kind":"hotkey","key":"ctrl+shift+esc"}}`),
				toolTurn("computer", `{"action":"finish","text":"checked"}`),
			}, d.enable, enableRealtimeVision)
			const v = "pogo-win/15"
			d.connectVersion(h, v)
			_, sid := computerSession(t, h)
			a := admitComputer(t, h, sid, "打开应用并观察窗口")
			x := &liveLab{d, h, sid, a.Computer.Ticket}
			d.channel(cu.ConnectPath, v, d.read("control.open").ID)
			req := d.read("lease.request")
			grant := computerReply(req, "lease.granted")
			grant.Window, grant.Capabilities, grant.TTLMS, grant.FullDesktop, grant.DesktopFusion = "screen", req.Capabilities, req.TTLMS, true, true
			d.send(grant)
			rtFrame(t, d, 1, "before", protocol.Node{Ref: "keyboard", Role: "Edit", Name: "Keyboard", Actions: []string{"set_value"}})
			cmd := d.read("act")
			if cmd.Op.Key != "ctrl+shift+escape" {
				t.Fatal("wrong key")
			}
			d.send(computerReply(cmd, "accepted"))
			receipt := computerReply(cmd, "result")
			receipt.Status, receipt.Evidence = "verified", "ui_state"
			d.send(receipt)
			marker := protocol.Node{Ref: "desktop_restricted", Role: "Text", Name: "Use Open or Focus only"}
			surface := protocol.Node{Ref: "surface", Role: "Text", Name: "Desktop · No stable foreground"}
			count := int64(2)
			if scenario != "stable" {
				rtFrame(t, d, 2, "changed", marker, surface, protocol.Node{Ref: "old", Role: "Button", Name: "Focus · DiscardMe", Actions: []string{"invoke"}})
				count++
			}
			nodes := []protocol.Node{marker, surface}
			if scenario != "unresolved" {
				nodes = append(nodes, protocol.Node{Ref: "elevated_foreground", Role: "Text", Name: "SampleViewer"})
			}
			rtFrame(t, d, count, "final", nodes...)
			d.send(computerReply(d.read("stop"), "stopped"))
			waitFor(t, 3*time.Second, func() bool { return !h.session(sid).Active() })
			p := x.pulse().Realtime
			_, _, history, _ := cap.snapshot()
			if len(history) != 2 || p.Captures != int(count) || p.Actions != 1 || p.Observations != 2 || p.CoalescedReads != int(count)-2 {
				t.Fatalf("unexpected work: %+v", p)
			}
			body := studioBody(history[1])
			if strings.Contains(body, "DiscardMe") || strings.Contains(body, "SampleViewer") != (scenario != "unresolved") {
				t.Fatal("stale or missing foreground")
			}
		})
	}
}

// Replay four rejected keyboard proposals interleaved with actual progress.
// No unsupported key or stale reference can be sent to the device.
func TestComputerShortcutMultipleWindows(t *testing.T) {
	t.Setenv("KIMI_API_KEY", "test-only")
	d := newComputerLab(t)
	const v = "pogo-win/17"
	var turns []llm.Response
	for range 4 {
		turns = append(turns, toolTurn("computer", `{"action":"act","op":{"kind":"hotkey","key":"unavailable-key"}}`),
			toolTurn("computer", `{"action":"act","op":{"kind":"click","x":4,"y":3}}`))
	}
	turns = append(turns, toolTurn("computer", `{"action":"finish","text":"verified the last view"}`))
	h, cap := newStudioHarness(t, turns, d.enable, enableRealtimeVision)
	d.connectVersion(h, v)
	_, sid := computerSession(t, h)
	var selected struct{ Ticket string }
	computerRead(t, h.do("POST", "/api/sessions/"+sid+"/computer-selection", studioBody(map[string]any{"device": d.device, "control": true, "visual": true, "full_desktop": true, "vision_model": "k3"})), 200, &selected)
	computerPromptMessage(t, h, sid, selected.Ticket, 202, "依次检查接下来的几个窗口")
	d.channel(cu.ConnectPath, v, d.read("control.open").ID)
	q := d.read("lease.request")
	grant := computerReply(q, "lease.granted")
	grant.Window, grant.Capabilities, grant.TTLMS, grant.FullDesktop, grant.DesktopFusion = "screen", q.Capabilities, q.TTLMS, true, true
	d.send(grant)
	var seq int64
	show := func(epoch string) string {
		seq++
		id := protocol.NewID()
		rtFrame(t, d, seq, id, protocol.Node{Ref: "surface", Role: "Text", Name: "Desktop · Example · Same caption"}, protocol.Node{Ref: "desktop_epoch", Role: "Text", Name: epoch}, protocol.Node{Ref: "keyboard", Role: "Edit", Name: "Keyboard", Actions: []string{"set_value"}})
		return id
	}
	for _, epoch := range []string{"1", "2", "3", "4"} {
		show(epoch)
		fresh := show(epoch)
		op := d.read("act")
		if op.Op.Kind != "click" || op.Observation != fresh {
			t.Fatal("unexpected dispatch")
		}
		d.send(computerReply(op, "accepted"))
		receipt := computerReply(op, "result")
		receipt.Status, receipt.Evidence = "verified", "ui_state"
		d.send(receipt)
	}
	show("5")
	d.send(computerReply(d.read("stop"), "stopped"))
	waitFor(t, 3*time.Second, func() bool { return !h.session(sid).Active() })
	_, _, hist, _ := cap.snapshot()
	if len(hist) != len(turns) || !strings.Contains(studioBody(hist[4]), "Keyboard route unavailable") || h.session(sid).hub.runBrief().EndReason != "completed" {
		t.Fatal("lost previous fallback or aborted after verified changes")
	}
}
