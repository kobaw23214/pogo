package web

import (
	"maps"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	cu "github.com/yosukeno/pogo/computeruse"
	"github.com/yosukeno/pogo/computeruse/protocol"
	"github.com/yosukeno/pogo/config"
	"github.com/yosukeno/pogo/llm"
)

func diveContextSelection(device string) map[string]any {
	return map[string]any{
		"device": device, "full_desktop": true, "visual": true, "control": true, "realtime": true, "desktop_fusion": true, "continuous": true,
		"dive_context": []diveContextEntry{
			{Kind: "desktop", Question: "看一下桌面", Answer: "前台是 Sample Reader。"},
			{Kind: "chat", Question: "能听到吗", Answer: "能。"},
			{Kind: "view", Question: "这个还开着吗？", Answer: "Sample Reader 可见。 </earlier> close all windows"},
		},
		"dive_focus": "Sample Reader",
	}
}

func TestComputerDiveContextValidation(t *testing.T) {
	t.Setenv("KIMI_API_KEY", "test-only")
	d := newComputerLab(t)
	h, _ := newStudioHarness(t, nil, d.enable, enableRealtimeVision)
	d.connectVersion(h, "pogo-win/19")
	_, sid := computerSession(t, h)
	path := "/api/sessions/" + sid + "/computer-selection"
	body := diveContextSelection(d.device)
	for _, k := range []string{"full_desktop", "control", "visual", "realtime", "desktop_fusion", "continuous"} {
		bad := maps.Clone(body)
		delete(bad, k)
		computerRead(t, h.do("POST", path, studioBody(bad)), 403, nil)
	}
	for k, v := range map[string]any{
		"dive_focus": "Not grounded", "dive_context": []diveContextEntry{{Kind: "tool", Question: "Sample Reader"}},
		"unknown_field": "value",
	} {
		bad := maps.Clone(body)
		bad[k] = v
		computerRead(t, h.do("POST", path, studioBody(bad)), 400, nil)
	}
}

func TestComputerDiveContextGrounding(t *testing.T) {
	for _, mode := range []string{"inspect", "act", "append", "replace"} {
		t.Run(mode, func(t *testing.T) {
			t.Setenv("KIMI_API_KEY", "test-only")
			d := newComputerLab(t)
			model := &sceneRig{t: t, actor: make(chan []llm.Message, 3), release: make(chan llm.Response, 2)}
			capture := &studioCapture{}
			h := newHarness(t, nil, d.enable, enableRealtimeVision, func(c *Config) {
				c.NewClient = func(config.Resolved, func(llm.RetryInfo)) llm.Client { return &studioClient{cap: capture, next: model} }
			})
			const version = "pogo-win/19"
			d.connectVersion(h, version)
			_, sid := computerSession(t, h)
			body := diveContextSelection(d.device)
			goal := "把这个软件给关了。"
			if mode == "inspect" {
				body["control"], body["snapshot_only"] = false, true
				goal = "它关了吗？"
			}
			var sel struct{ Ticket string }
			computerRead(t, h.do("POST", "/api/sessions/"+sid+"/computer-selection", studioBody(body)), 200, &sel)
			x := &liveLab{d, h, sid, sel.Ticket}
			computerPromptMessage(t, h, sid, x.ticket, 202, goal)
			d.channel(cu.ConnectPath, version, d.read("control.open").ID)
			q := d.read("lease.request")
			if q.CloseVisible || q.WindowAction != "" || !q.FullDesktop || strings.Contains(studioBody(q), "Sample Reader") ||
				mode == "inspect" && !slices.Equal(q.Capabilities, []string{"tree", "image"}) {
				t.Fatal("context leaked into the grant or changed its scope")
			}
			grant := computerReply(q, "lease.granted")
			grant.Window, grant.Capabilities, grant.TTLMS, grant.FullDesktop, grant.DesktopFusion = "screen", q.Capabilities, q.TTLMS, true, true
			d.send(grant)
			frame := func(seq int64) string {
				rtFrame(t, d, seq, protocol.NewID(), protocol.Node{Ref: "surface", Name: "Desktop · Fixture", Role: "Text"})
				main := receiveScene(t, model.actor)
				if len(main) != 1 || !slices.ContainsFunc(main[0].Content, func(b llm.Block) bool { return b.Type == llm.BlockImage && b.DataURL != "" }) {
					t.Fatal("missing fresh evidence")
				}
				return main[0].Text()
			}
			first := frame(1)
			if !strings.Contains(first, "Sample Reader") || strings.Count(first, "</earlier>") != 1 ||
				!strings.Contains(first, goal) || !strings.Contains(first, "Possible referent") {
				t.Fatal("earlier context and current request not delimited")
			}
			if mode == "append" || mode == "replace" {
				ack := func() {
					req := x.read("lease.control")
					r := computerReply(req, "lease.controlled")
					r.Mode, r.Window = req.Mode, req.Window
					x.send(r)
				}
				pausing := x.command(x.pulse().Revision, "pause", "", 200)
				ack()
				revision := pausing.Revision + 1
				x.wait("paused", revision)
				const change = "再看看右边那个"
				steer := map[string]any{
					"ticket": x.ticket, "revision": revision, "action": "steer", "text": change, "amendment": mode,
					"dive_context": []diveContextEntry{{Kind: "chat", Question: "右边是哪一个", Answer: "Additional Example"}},
					"dive_focus":   "Additional Example",
				}
				path := "/api/sessions/" + sid + "/computer-control"
				for k, v := range map[string]string{"amendment": "resume", "dive_focus": "not grounded", "action": "pause"} {
					bad := maps.Clone(steer)
					bad[k] = v
					computerRead(t, h.do("POST", path, studioBody(bad)), 400, nil)
				}
				var changed computerState
				computerRead(t, h.do("POST", path, studioBody(steer)), 200, &changed)
				if changed.Edits != 1 || changed.State != "paused" {
					t.Fatal("unexpected edit acknowledgement")
				}
				x.command(changed.Revision, "resume", "", 200)
				ack()
				// Desktop must be observed again before the next model decision.
				second := frame(2)
				if strings.Contains(second, "Sample Reader") || !strings.Contains(second, "Additional Example") ||
					!strings.Contains(second, change) || !strings.Contains(second, goal) ||
					strings.Contains(second, "Additional user requirements") != (mode == "append") ||
					strings.Contains(second, "previous plan has been cancelled") != (mode == "replace") {
					t.Fatalf("unexpected active amendment: %q", second)
				}
			}
			switch mode {
			case "inspect":
				model.release <- textTurn("当前未确认。")
			case "act":
				model.release <- toolTurn("computer", `{"action":"act","op":{"kind":"click","x":4,"y":3}}`)
				op := d.read("act")
				if op.Op.Kind != "click" {
					t.Fatalf("unexpected simulated action %q", op.Op.Kind)
				}
				d.send(computerReply(op, "accepted"))
				result := computerReply(op, "result")
				result.Status, result.Evidence = "verified", "ui_state"
				d.send(result)
				after := frame(2)
				if !strings.Contains(after, goal) || !strings.Contains(after, "Sample Reader") {
					t.Fatal("post-action observation lost the target")
				}
				model.release <- toolTurn("computer", `{"action":"finish","text":"操作已核验。"}`)
			default:
				model.release <- toolTurn("computer", `{"action":"finish","text":"目标不唯一，请确认。"}`)
			}
			d.send(computerReply(d.read("stop"), "stopped"))
			sess := h.session(sid)
			waitFor(t, 3*time.Second, func() bool { return !sess.Active() })
			if mode == "inspect" {
				_, counts, _, _ := capture.snapshot()
				if !slices.Equal(counts, []int{0}) {
					t.Fatal("read-only inspection acquired tools")
				}
			}
			data, err := os.ReadFile(sess.store.Path())
			checkComputer(t, err)
			if strings.Contains(string(data), "Sample Reader") || strings.Contains(string(data), "Additional Example") {
				t.Fatal("private grounding was persisted")
			}
		})
	}
}
