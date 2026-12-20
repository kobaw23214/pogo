package web

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	cu "github.com/yosukeno/pogo/computeruse"
	"github.com/yosukeno/pogo/computeruse/protocol"
	"github.com/yosukeno/pogo/config"
	"github.com/yosukeno/pogo/llm"
)

func TestDiveInventoryIntent(t *testing.T) {
	for q, scope := range map[string]string{
		"帮我看一下打开的文件夹有哪些。": "folders", "当前打开的窗口和标签页有哪些": "tabs", "现在打开了多少文件夹": "folders", "列出已打开的所有窗口和标签页": "tabs", "有几个窗口开着": "windows", "现在开着哪些标签页": "tabs", "当前全部已开的文件夹有哪些": "folders", "请列出当前桌面所有打开的文件夹，包括最小化的": "folders", "Which folders are currently open?": "folders", "How many windows and tabs are open?": "tabs", "Please list all open windows and tabs.": "tabs", "What folders do I have open?": "folders", "List the titles of all open windows, including minimized windows.": "windows", "看看桌面有什么": "", "为什么打开了很多文件夹会卡": "", "请不要看已打开的文件夹": "", "左边那个窗口打开了吗": "", "文件夹里有什么": "", "打开所有文件夹": "", "关闭所有打开的窗口": "", "把打开的窗口都最小化": "", "请列出打开的文件夹里的文件": "", "what is an open folder?": "", "show only open tabs in this window": "",
	} {
		if got := requestedInventory(q, false); got != scope {
			t.Errorf("%q got %q want %q", q, got, scope)
		}
	}
	for _, q := range []string{"就是左下角的那个文件夹，它被折叠起来了，你帮我点一下，然后看一下打开了哪几个文件夹", "点一下那个图标，看看打开了哪几个文件夹。"} {
		if requestedInventory(q, true) != "folders" || requestedInventory(q, false) != "" {
			t.Error(q)
		}
	}
}

func inventoryNodes(header string, entries ...string) []protocol.Node {
	nodes := []protocol.Node{{Ref: "inventory", Role: "Text", Name: header}}
	for i, n := range entries {
		nodes = append(nodes, protocol.Node{Ref: fmt.Sprintf("inventory_%d", i+1), Role: "Text", Name: n})
	}
	return nodes
}
func TestDiveInventoryVerification(t *testing.T) {
	groups := inventoryNodes("folders:complete:2:3", "1:1:0:1:同名", "1:2:0:0:报告", "2:1:1:1:同名")
	inv := readInventory("folders", "f", groups)
	if !inv.complete || inv.groups != 2 || len(inv.rows) != 3 || strings.Count(inv.answer(true), "同名") != 2 || !strings.Contains(inv.answer(true), "当前") || !strings.Contains(inv.answer(true), "已最小化") {
		t.Fatal(inv)
	}
	for _, nodes := range [][]protocol.Node{
		groups[:3], append(slices.Clone(groups), groups[1]), inventoryNodes("folders:complete:0:1", "1:1:0:1:bad"),
		inventoryNodes("tabs:complete:1:1", "1:1:0:1:bad"), inventoryNodes("folders:complete:1:1", "1:1:0:0:bad"),
		inventoryNodes("folders:complete:1:1", "1:1:0:1:C:\\data"), inventoryNodes("folders:complete:1:1", "1:1:0:1:short…"),
		inventoryNodes("folders:complete:1:2", "1:1:0:1:a", "1:2:0:1:b"), inventoryNodes("folders:complete:1:2", "1:1:0:1:a", "1:2:1:0:b"),
		inventoryNodes("folders:complete:1:2", "1:1:0:1:a", "1:3:0:0:b"),
	} {
		if got := readInventory("folders", "f", nodes); got.complete || len(got.rows) > 0 {
			t.Fatal("malformed inventory", got)
		}
	}
	if got := readInventory("tabs", "f", inventoryNodes("tabs:complete:2:3", "1:0:0:0:Untabbed", "2:1:0:0:The [first]", "2:2:0:1:Second")); !got.complete || !strings.Contains(got.answer(true), "2 个标签页") || !strings.Contains(got.answer(false), "\\[first\\]") {
		t.Fatal(got)
	}
}

func TestDiveInventoryAttestedAnswer(t *testing.T) {
	for _, mode := range []string{"complete", "partial", "empty", "missing", "single", "rejected", "rejected-missing"} {
		t.Run(mode, func(t *testing.T) {
			t.Setenv("KIMI_API_KEY", "test-only")
			const version = "pogo-win/20"
			d := newComputerLab(t)
			model := &sceneRig{t: t, actor: make(chan []llm.Message, 2), release: make(chan llm.Response, 2)}
			cap := &studioCapture{}
			h := newHarness(t, nil, d.enable, enableRealtimeVision, func(c *Config) {
				c.NewClient = func(config.Resolved, func(llm.RetryInfo)) llm.Client { return &studioClient{cap: cap, next: model} }
			})
			d.connectVersion(h, version)
			_, sid := computerSession(t, h)
			var sel struct{ Ticket string }
			reject := strings.HasPrefix(mode, "rejected")
			one := mode == "single" || reject
			goal := "帮我看一下打开的文件夹有哪些。"
			if one {
				goal = "点一下那个图标，然后看一下打开了哪几个文件夹"
			}
			computerRead(t, h.do("POST", "/api/sessions/"+sid+"/computer-selection", studioBody(map[string]any{"device": d.device, "control": one, "visual": true, "realtime": true, "continuous": true, "desktop_fusion": true, "full_desktop": true, "snapshot_only": !one, "single_click": one, "display_id": strings.Repeat("b", 32)})), 200, &sel)
			computerPromptMessage(t, h, sid, sel.Ticket, 202, goal)
			d.channel(cu.ConnectPath, version, d.read("control.open").ID)
			q := d.read("lease.request")
			if q.ViewInventory != "folders" {
				t.Fatal("not scoped", q.ViewInventory)
			}
			g := computerReply(q, "lease.granted")
			g.Window, g.Capabilities, g.TTLMS, g.FullDesktop, g.DesktopFusion, g.ViewInventory = "screen", q.Capabilities, 10000, true, true, q.ViewInventory
			d.send(g)
			frame := func(seq int64, nodes []protocol.Node) {
				rtFrame(t, d, seq, protocol.NewID(), append([]protocol.Node{{Ref: "surface", Role: "Text", Name: "Desktop · Fixture"}}, nodes...)...)
				msgs := receiveScene(t, model.actor)
				if len(msgs) != 1 || strings.Contains(msgs[0].Text(), "仅本地") || !strings.Contains(msgs[0].Text(), goal) {
					t.Fatal("private inventory leaked to model or goal missing")
				}
			}
			if one && !reject {
				frame(1, inventoryNodes("folders:complete:1:1", "1:1:0:1:仅本地旧窗口"))
				model.release <- toolTurn("computer", `{"action":"act","op":{"kind":"click","x":4,"y":3}}`)
				act := d.read("act")
				d.send(computerReply(act, "accepted"))
				result := computerReply(act, "result")
				result.Status, result.Evidence = "verified", "ui_state"
				d.send(result)
			}
			nodes := inventoryNodes("folders:complete:2:2", "1:1:0:1:仅本地窗口", "2:1:1:1:仅本地窗口")
			switch mode {
			case "partial", "single":
				nodes[0].Name = "folders:partial:2:2"
			case "empty":
				nodes = inventoryNodes("folders:complete:0:0")
			case "missing", "rejected-missing":
				nodes = nil
			}
			seq := int64(1)
			if one && !reject {
				seq = 2
			}
			frame(seq, nodes)
			if reject {
				model.release <- toolTurn("computer", `{"action":"unknown"}`)
			} else if one {
				model.release <- textTurn(`{"action":"finish","text":"verified 99","outcome":"completed"}`)
			} else {
				model.release <- textTurn("verified 99")
			}
			d.send(computerReply(d.read("stop"), "stopped"))
			waitFor(t, 3*time.Second, func() bool { return !h.session(sid).Active() })
			snap := h.session(sid).Hub().Snapshot()
			body := studioBody(snap)
			if reject {
				if mode == "rejected-missing" {
					if snap.Run.EndReason != "computer_decision" || strings.Contains(body, "仅本地窗口") {
						t.Fatal("unverified fallback")
					}
				} else if snap.Run.EndReason != "completed" || !strings.Contains(body, "点击指令未通过校验") || !strings.Contains(body, "仅本地窗口") || !strings.Contains(body, `"outcome":"failed"`) {
					t.Fatal("missing verified inventory on rejected action", snap.Run.EndReason)
				}
				return
			}
			if strings.Contains(body, "verified 99") || strings.Contains(body, "仅本地旧窗口") {
				t.Fatal("unverified reply was substituted for evidence")
			}
			want := map[string]string{"empty": "0 个文件夹窗口", "partial": "只核实", "missing": "无法确认", "complete": "2 个文件夹窗口", "single": `"outcome":"needs_target"`}[mode]
			if !strings.Contains(body, want) {
				t.Fatal("missing receipt", want, snap.Run.EndReason)
			}
		})
	}
}
