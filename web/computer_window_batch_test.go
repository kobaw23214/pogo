package web

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	cu "github.com/yosukeno/pogo/computeruse"
	"github.com/yosukeno/pogo/computeruse/protocol"
	"github.com/yosukeno/pogo/llm"
)

func TestDesktopWindowBatchIntent(t *testing.T) {
	for _, s := range []string{"啊，把桌面上所有的窗口都给关上吧。", "关闭所有窗口", "请帮我关闭当前桌面上的全部窗口", "把所有窗口都关掉", "Close all windows on this desktop.", "Please close all open windows"} {
		if all, action := requestedWindowAction(s); !all || action != "" {
			t.Error("missed command", s)
		}
	}
	for _, s := range []string{"窗口都关闭了", "所有窗口都关上了。", "关闭窗口", "窗口都关上了吗", "啊，你关完了吗？", "请不要关掉所有窗口", "如何关闭所有窗口", "把所有的浏览器窗口关掉吧", "关闭所有窗口，别关这个", "只关两扇窗口", "“关闭所有窗口”", "如果关闭所有窗口", "输入 关闭所有窗口", "close all windows?", "close all windows except this one", "close all tabs", "关闭所有窗口并丢弃修改", "呃，帮我把所有的文件都最小化吧。", "关闭所有文件", "最小化这个窗口", "除了项目窗口其他窗口全部最小化", "你把所有窗口最小化了吗", "不要关闭所有文件夹窗口", "是否应该关闭所有窗口", "关闭所有文件夹里的文件", "关闭所有文件夹，但是保留当前的", "帮我把打开的文件夹都给关闭吧，然后关机", "最小化所有文件夹并删除", "把其他桌面的所有窗口关上"} {
		if all, action := requestedWindowAction(s); all || action != "" {
			t.Error("expanded scope", s)
		}
	}
}

func TestDesktopWindowScope(t *testing.T) {
	for text, want := range map[string]string{
		"呃，帮我把打开的文件夹都给关闭吧。": "close_folders", "关闭所有文件夹窗口": "close_folders", "把所有文件夹都关上": "close_folders", "关闭所有打开的文件夹": "close_folders",
		"最小化所有文件夹窗口": "minimize_folders", "帮我把打开的文件夹都最小化": "minimize_folders",
		"最小化所有窗口": "minimize_visible", "把打开的窗口都最小化": "minimize_visible", "Please minimize all windows": "minimize_visible",
		"Close all open folder windows": "close_folders", "Minimise all visible folder windows.": "minimize_folders",
	} {
		if all, action := requestedWindowAction(text); all || action != want {
			t.Errorf("%q: got %v,%q want %q", text, all, action, want)
		}
	}
}

func TestComputerWindowBatch(t *testing.T) {
	for _, mode := range []string{"multiple", "blocked", "empty", "stale-set", "refused", "initial-block", "unexpected-drop", "close_folders", "minimize_folders", "minimize_visible", "folder_blocked"} {
		t.Run(mode, func(t *testing.T) {
			t.Setenv("KIMI_API_KEY", "test-only")
			d := newComputerLab(t)
			v, goal, action, label, verb, subject, policy := "pogo-win/18", "啊，把桌面上所有的窗口都给关上吧。", "", "Close visible window", "关闭", "普通窗口", "window-closing task"
			switch mode {
			case "close_folders", "folder_blocked":
				v, goal, action, label, subject, policy = "pogo-win/19", "呃，帮我把打开的文件夹都给关闭吧。", "close_folders", "Close folder window", "文件夹窗口", "close all eligible folder windows"
			case "minimize_folders":
				v, goal, action, label, verb, subject, policy = "pogo-win/19", "最小化所有文件夹窗口", mode, "Minimize folder window", "最小化", "文件夹窗口", "minimize all eligible folder windows"
			case "minimize_visible":
				v, goal, action, label, verb, policy = "pogo-win/19", "最小化所有窗口", mode, "Minimize visible window", "最小化", "minimize all eligible normal windows"
			}
			turns := []llm.Response{toolTurn("computer", `{"action":"act","op":{"kind":"invoke","ref":"r1x3"}}`)}
			if mode == "empty" || mode == "initial-block" {
				turns = nil
			}
			h, cap := newStudioHarness(t, turns, d.enable, enableRealtimeVision)
			d.connectVersion(h, v)
			_, sid := computerSession(t, h)
			var selected struct{ Ticket string }
			computerRead(t, h.do("POST", "/api/sessions/"+sid+"/computer-selection", studioBody(map[string]any{"device": d.device, "control": true, "visual": true, "full_desktop": true, "vision_model": "k3"})), 200, &selected)
			computerPromptMessage(t, h, sid, selected.Ticket, 202, goal)
			d.channel(cu.ConnectPath, v, d.read("control.open").ID)
			q := d.read("lease.request")
			if q.CloseVisible != (action == "") || q.WindowAction != action || len(q.Capabilities) != 3 || !slices.Contains(q.Capabilities, "invoke") || slices.Contains(q.Capabilities, "point") {
				t.Fatal("wrong grant", q.Capabilities)
			}
			grant := computerReply(q, "lease.granted")
			grant.Window, grant.Capabilities, grant.TTLMS, grant.FullDesktop, grant.DesktopFusion, grant.CloseVisible = "screen", q.Capabilities, q.TTLMS, true, true, q.CloseVisible
			grant.WindowAction = action
			d.send(grant)
			i := 0
			show := func(state string) (string, string) {
				i++
				id, ref := protocol.NewID(), protocol.NewID()
				nodes := []protocol.Node{{Ref: "surface", Role: "Text", Name: "Desktop · Window batch"}, {Ref: "window_batch", Role: "Text", Name: state}}
				if strings.HasPrefix(state, "ready:") {
					nodes = append(nodes, protocol.Node{Ref: ref, Role: "Button", Name: label, Actions: []string{"invoke"}})
				}
				rtFrame(t, d, int64(i), id, nodes...)
				return id, ref
			}
			act := func(n int, allowed bool) {
				id, ref := show(fmt.Sprintf("ready:%d", n))
				op := d.read("act")
				if op.Observation != id || *op.Op != (protocol.Operation{Kind: "invoke", Ref: ref}) {
					t.Fatal("not bound to current frame")
				}
				d.send(computerReply(op, "accepted"))
				r := computerReply(op, "result")
				r.Status, r.Evidence = "verified", "ui_state"
				if !allowed {
					r.Status, r.Evidence = "not_executed", ""
				}
				d.send(r)
			}
			want := "已核实关闭 1 个"
			switch mode {
			case "empty":
				show("done:0")
				want = "没有符合条件"
			case "initial-block":
				show("blocked:16")
				want = "已核实关闭 0 个"
			case "refused":
				act(3, false)
				show("ready:3")
				want = "已核实关闭 0 个"
			case "blocked", "folder_blocked":
				act(3, true)
				show("blocked:2")
			case "stale-set":
				act(3, true)
				show("ready:3")
			case "unexpected-drop":
				act(3, true)
				show("ready:1")
			default:
				for n := 6; n > 0; n-- {
					act(n, true)
				}
				show("done:0")
				want = "已核实" + verb + "当前桌面的 6 个" + subject
			}
			d.send(computerReply(d.read("stop"), "stopped"))
			waitFor(t, 3*time.Second, func() bool { return !h.session(sid).Active() })
			sys, _, hist, _ := cap.snapshot()
			msgs := agentMessages(h.session(sid))
			if len(msgs) == 0 {
				t.Fatal("missing reply")
			}
			if !strings.Contains(msgs[len(msgs)-1].Text(), want) {
				t.Fatalf("wrong report: %s", msgs[len(msgs)-1].Text())
			}
			if len(hist) != len(turns) || len(hist) > 0 && !strings.Contains(sys[0], policy) {
				t.Fatal("unexpected model requests", len(hist))
			}
		})
	}
}
