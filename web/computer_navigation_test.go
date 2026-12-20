package web

import (
	"slices"
	"strings"
	"testing"
	"time"

	cu "github.com/yosukeno/pogo/computeruse"
	"github.com/yosukeno/pogo/computeruse/protocol"
	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/tools"
)

func TestDesktopLocationIntent(t *testing.T) {
	for input, expected := range map[string]string{
		"看一下C盘有什么": "C:", "看一下。Q 盘有什么？": "Q:", "你帮我看看f盘里面有哪些文件夹": "F:",
		"打开 B 盘根目录": "B:", "What's in drive Z?": "Z:", "open E:": "E:", "open a": "", "drive C": "",
		"看一下U盘": "", "打开U:": "U:", "Q:": "", "C盘": "", "Q盤裡有什麼？": "Q:",
		"别打开Q盘": "", "看看 A 盘和 B 盘": "", "C盘有什么用？": "", "请解释文件夹里有哪些内容": "",
		"帮我打开 C 盘，删除项目": "", "输入看一下D盘有什么": "", "看一下Q盘有什么，然后打开应用": "",
		"打开 X:\\Sub": "", "open E:/sample": "", "open E: and run this": "", "Q:..": "", "电脑上有个按钮叫 Location · X:": "",
	} {
		if got := requestedRoot(input); got != expected {
			t.Errorf("%q: got %q want %q", input, got, expected)
		}
	}
}

func TestDesktopLocationBindings(t *testing.T) {
	b := protocol.Node{Ref: "entry", Role: "Button", Name: "Location · Q:", Actions: []string{"invoke"}}
	f := &protocol.Frame{FrameID: "f", Revision: 1, Width: 96, Height: 96}
	surface := protocol.Node{Ref: "surface", Role: "Text", Name: "Desktop · Example · Caption"}
	for _, mode := range []string{"ok", "no-target", "different", "duplicate", "malformed", "stale", "arrived", "unguarded", "ambiguous-state", "restricted"} {
		t.Run(mode, func(t *testing.T) {
			w := workspace{enabled: true, desktop: true, navigation: desktopNavigation{root: "Q:"}}
			nodes := []protocol.Node{surface, b, {Ref: "window_state", Role: "Text", Name: "Maximized"}}
			switch mode {
			case "no-target":
				w.navigation.root = ""
			case "different":
				w.navigation.root = "D:"
			case "duplicate":
				other := b
				other.Ref = "entry2"
				nodes = append(nodes, other)
			case "malformed":
				nodes[1].Bounds = []int{1, 1, 25, 25}
			case "stale":
				w.navigation.attempted = true
			case "arrived":
				nodes = append(nodes, protocol.Node{Ref: "location_current", Role: "Text", Name: b.Name})
			case "ambiguous-state":
				nodes = append(nodes, protocol.Node{Ref: "window_state", Role: "Text", Name: "Normal"})
			case "restricted":
				nodes = append(readOnlyNodes(), b)
			}
			blob, err := w.presentFrame(cu.Observation{ID: "test", Frame: f, Nodes: nodes}, mode != "unguarded")
			if err != nil {
				t.Fatal(err)
			}
			allow := mode == "ok" || mode == "ambiguous-state"
			if (w.navigation.ref != "") != allow || strings.Contains(string(blob), "Location · Q:") != allow {
				t.Fatalf("location leak or missing entry: %q", blob)
			}
			if mode == "arrived" && w.view.CurrentLocation != "Q:" || mode != "arrived" && w.view.CurrentLocation != "" {
				t.Fatal("false current location")
			}
			if mode == "ambiguous-state" && w.view.WindowState != "" || mode == "ok" && w.view.WindowState != "Maximized" {
				t.Fatal("incorrect placement")
			}
			req := tools.ComputerRequest{Action: "act", Observation: "test", Op: &protocol.Operation{Kind: "invoke", Ref: b.Ref}}
			if w.admit(req) != allow {
				t.Fatal("wrong admission")
			}
			req.Observation = "old"
			if w.admit(req) {
				t.Fatal("stale ref")
			}
		})
	}
}

func TestDesktopNavigationDoesNotReplayLaunch(t *testing.T) {
	var h desktopHistory
	key := protocol.Operation{Kind: "hotkey", Key: "win+e"}
	h.verified(key, nil)
	other := []protocol.Node{{Ref: "surface", Role: "Text", Name: "Desktop · Other · Caption"}}
	h.verified(protocol.Operation{Kind: "click"}, other)
	h.verified(protocol.Operation{Kind: "press", Key: "down"}, other)
	st := tools.ComputerState{FullDesktop: true, ExtendedKeyboard: true, SystemShortcuts: true, UsedLaunchKeys: h.usedLaunchKeys}
	if !h.repeated(key, other) || slices.Contains(st.Keys("hotkey"), "win+e") || !slices.Contains(st.Keys("hotkey"), "win+i") || h.repeated(protocol.Operation{Kind: "press", Key: "down"}, other) {
		t.Fatal("invalid repeat gate")
	}
	if new(desktopHistory).repeated(key, other) {
		t.Fatal("guard crossed user runs")
	}
}

func TestComputerLocationDecision(t *testing.T) {
	for _, scenario := range []string{"accepted", "refused", "already", "delayed"} {
		t.Run(scenario, func(t *testing.T) {
			t.Setenv("KIMI_API_KEY", "test-only")
			d := newComputerLab(t)
			turns := []llm.Response{toolTurn("computer", `{"action":"act","op":{"kind":"invoke","ref":"r1x2"}}`)}
			if scenario == "already" {
				turns = nil
			}
			if scenario == "refused" {
				turns = append(turns, toolTurn("computer", `{"action":"act","op":{"kind":"click","x":4,"y":3}}`))
			}
			turns = append(turns, textTurn("核对完成。"))
			h, capture := newStudioHarness(t, turns, d.enable, enableRealtimeVision)
			const v = "pogo-win/16"
			d.connectVersion(h, v)
			_, sid := computerSession(t, h)
			var selected struct{ Ticket string }
			computerRead(t, h.do("POST", "/api/sessions/"+sid+"/computer-selection", studioBody(map[string]any{"device": d.device, "control": true, "visual": true, "full_desktop": true, "vision_model": "k3"})), 200, &selected)
			computerPromptMessage(t, h, sid, selected.Ticket, 202, "看一下Q盘有什么")
			d.channel(cu.ConnectPath, v, d.read("control.open").ID)
			q := d.read("lease.request")
			grant := computerReply(q, "lease.granted")
			grant.Window, grant.Capabilities, grant.TTLMS, grant.FullDesktop, grant.DesktopFusion = "screen", q.Capabilities, q.TTLMS, true, true
			d.send(grant)
			show := func(i int64, id string, arrived bool) {
				nodes := []protocol.Node{{Ref: "surface", Role: "Text", Name: "Desktop · Example · Caption"},
					{Ref: id + "x", Role: "Button", Name: "Location · Q:", Actions: []string{"invoke"}},
					{Ref: "else", Role: "Button", Name: "Location · R:", Actions: []string{"invoke"}},
					{Ref: "unknown", Role: "Button", Name: "Open · Unrelated", Actions: []string{"invoke"}},
					{Ref: "window_state", Role: "Text", Name: "Normal"}}
				if arrived {
					nodes = append(nodes, protocol.Node{Ref: "location_current", Role: "Text", Name: "Location · Q:"})
				}
				rtFrame(t, d, i, id, nodes...)
			}
			show(1, "first", scenario == "already")
			if scenario != "already" {
				op := d.read("act")
				if op.Op.Kind != "invoke" || op.Op.Ref != "firstx" {
					t.Fatal("unbound choice")
				}
				d.send(computerReply(op, "accepted"))
				result := computerReply(op, "result")
				result.Status, result.Evidence = "verified", "application_receipt"
				if scenario == "refused" {
					result.Status, result.Evidence = "not_executed", ""
				}
				d.send(result)
				show(2, "next", scenario != "refused" && scenario != "delayed")
				if scenario == "delayed" {
					show(3, "arrival", true)
				}
				if scenario == "refused" {
					op = d.read("act")
					if op.Op.Kind != "click" || op.Observation != "next" {
						t.Fatal("wrong fallback")
					}
					d.send(computerReply(op, "accepted"))
					result = computerReply(op, "result")
					result.Status, result.Evidence = "verified", "ui_state"
					d.send(result)
					show(3, "third", true)
				}
			}
			d.send(computerReply(d.read("stop"), "stopped"))
			waitFor(t, 3*time.Second, func() bool { return !h.session(sid).Active() })
			systems, counts, hist, _ := capture.snapshot()
			if len(hist) != len(turns) || !strings.Contains(hist[len(hist)-1][0].Text(), "requested root Q:") || !strings.Contains(systems[len(systems)-1], "verified the foreground root") {
				t.Fatal("readback missing verified identity")
			}
			if counts[len(counts)-1] != 0 || !strings.Contains(hist[len(hist)-1][0].Text(), "current_root") {
				t.Fatal("wrong final evidence", counts)
			}
			if scenario != "already" && (strings.Contains(hist[0][0].Text(), "Unrelated") || !strings.Contains(hist[0][0].Text(), "Location · Q:") || strings.Contains(hist[0][0].Text(), "Location · R:")) {
				t.Fatal("scoping error")
			}
			if scenario == "refused" && strings.Contains(hist[1][0].Text(), "Location · Q:") {
				t.Fatal("reoffered rejected route")
			}
		})
	}
}

func TestDesktopLocationAnonymousReceipts(t *testing.T) {
	w := workspace{desktop: true, navigation: desktopNavigation{root: "Q:", ref: "private"}, view: &tools.DecisionView{}}
	check := func(want string) {
		t.Helper()
		details := map[string]any{}
		w.diagnostics(details)
		if len(details) != 1 || details["location_state"] != want {
			t.Fatal("location must be a state only", details)
		}
	}
	check("available")
	w.navigation.ref = ""
	w.navigation.attempted = true
	check("alternate")
	w.reporting = true
	w.view.CurrentLocation = "Q:"
	check("confirmed")
	w.view.CurrentLocation = "R:"
	check("alternate")
}
