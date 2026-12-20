package web

import (
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yosukeno/pogo/computeruse/protocol"
	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/tools"
)

func TestComputerAppIntent(t *testing.T) {
	for text, action := range map[string]string{
		"这台电脑现在开着什么软件": "list_apps", "这台电脑开了哪些软件": "list_apps", "这台电脑现在开着什么软件，不要截图": "list_apps", "这台电脑正在运行哪些应用": "list_apps", "这台电脑开着哪些窗口": "list_windows", "what apps are open?": "list_apps",
		"当前前台是什么软件": "active_window", "请打开记事本": "launch_app", "在 ABC 这台电脑上打开记事本": "launch_app", "/computer 切换到 Excel": "focus_window", "请在这台电脑上切换到 Excel": "focus_window",
		"如何打开记事本": "", "打不开记事本": "", "我不想打开记事本": "", "无法打开记事本": "", "请问能不能切换到 Excel": "",
		"请不要切换到 Excel": "", "请帮我分析为什么无法切换到 Excel": "", "怎么查看我的电脑开着什么软件": "", "启动记事本 /s": "", "解释 open notepad": "", "电脑有哪些": "", "帮我看一下电脑的前台 Excel 控件": "",
	} {
		if got := desktopIntent(text); got.Action != action {
			t.Errorf("%q got %q want %q", text, got.Action, action)
		}
	}
}

func TestComputerAppQuestionUsesOnlyManager(t *testing.T) {
	for _, p := range []struct {
		prompt, action string
		count          int
	}{
		{"这台电脑现在开着什么软件", "list_apps", 1},
		{"电脑开着哪些窗口", "list_windows", 2},
		{"当前前台是什么软件", "active_window", 1},
	} {
		t.Run(p.action, func(t *testing.T) {
			d := newComputerLab(t)
			h, cap := newStudioHarness(t, []llm.Response{toolTurn("computer", `{"action":"finish","text":"已核对"}`)}, d.enable)
			d.connectV4(h)
			_, sid := computerSession(t, h)
			x := admitComputer(t, h, sid, p.prompt)
			if x.Computer != nil {
				t.Fatal("application query armed the desktop")
			}
			q := d.read("desktop.query")
			r := computerReply(q, "desktop.snapshot")
			r.Apps = []protocol.DesktopApp{{Name: "PrivateEditor", Active: true}, {Name: "PrivateEditor"}}
			d.send(r)
			sess := h.session(sid)
			waitFor(t, 3*time.Second, func() bool { return !sess.Active() })
			_, _, views, _ := cap.snapshot()
			if len(views) != 1 || strings.Count(studioBody(views[0]), "PrivateEditor") != p.count || !strings.Contains(studioBody(views[0]), p.action) {
				t.Fatalf("incorrect private snapshot (%d model calls): %s", len(views), studioBody(views))
			}
			raw, err := os.ReadFile(sess.store.Path())
			checkComputer(t, err)
			if strings.Contains(string(raw), "PrivateEditor") || !strings.Contains(string(raw), "已核对") {
				t.Fatal("app data persisted or no final result")
			}
			rows, err := d.cu.List(d.principal)
			checkComputer(t, err)
			if len(rows) != 1 || !rows[0].Managed || rows[0].Busy || rows[0].ControlConnected || rows[0].Pending != 0 {
				t.Fatal("unexpected control session")
			}
		})
	}
}

func TestComputerApplicationInvokeOnce(t *testing.T) {
	for _, tc := range []struct{ prompt, node string }{{"请打开记事本", "launch:notepad"}, {"切换到 Excel", "focus:EXCEL"}} {
		t.Run(tc.node, func(t *testing.T) {
			d := newComputerLab(t)
			h, cap := newStudioHarness(t, []llm.Response{textTurn("已验证")}, d.enable)
			d.connectV4(h)
			_, sid := computerSession(t, h)
			x := admitComputer(t, h, sid, tc.prompt)
			if x.Computer == nil || !x.Computer.Control || x.Computer.Visual {
				t.Fatal("wrong application admission")
			}
			d.openControl()
			q := d.read("lease.request")
			if q.Mode != "applications" || !slices.Equal(q.Capabilities, []string{"tree", "invoke"}) {
				t.Fatal("wrong scope")
			}
			grant := computerReply(q, "lease.granted")
			grant.Capabilities, grant.TTLMS, grant.Window = q.Capabilities, q.TTLMS, "applications"
			d.send(grant)
			o := d.read("observe")
			view := computerReply(o, "observed")
			view.Window, view.Observation, view.ValidMS = o.Window, "first", 10000
			view.Nodes = []protocol.Node{{Name: tc.node, Role: "Button", Ref: "unique", Actions: []string{"invoke"}}}
			d.send(view)
			act := d.read("act")
			if act.Op.Kind != "invoke" || act.Op.Ref != "unique" || act.Seq != 1 {
				t.Fatal("unexpected operation")
			}
			d.send(computerReply(act, "accepted"))
			done := computerReply(act, "result")
			done.Status, done.Evidence = "verified", "ui_state"
			d.send(done)
			d.send(computerReply(d.read("stop"), "stopped"))
			waitFor(t, 3*time.Second, func() bool { return !h.session(sid).Active() })
			_, _, views, _ := cap.snapshot()
			if len(views) != 1 || !strings.Contains(studioBody(views), tc.prompt) || !strings.Contains(studioBody(views), "verified") {
				t.Fatalf("missing original goal or receipt: %s", studioBody(views))
			}
		})
	}
}
func TestComputerCellGoalLiteral(t *testing.T) {
	for _, tc := range []struct {
		prompt, text string
		save, ok     bool
	}{
		{"B2=12.75", "12", false, false}, {"B2=New York", "New", false, false}, {"B2=New York", "New York", false, true},
		{"B2=12.75，保存", "12.75", true, true}, {"B2=3，不保存", "3", true, false}, {"B2=3，保存为副本", "3", true, false}, {"B2=3", "3", true, false}, {"B2=3", "8", false, false},
	} {
		task := &computerTask{control: true, prompt: tc.prompt, driver: computerDriver{enabled: true}}
		if task.allowsCells(&tools.ComputerSheet{Cells: []tools.ComputerCell{{Address: "B2", Text: tc.text}}, Save: tc.save}) != tc.ok {
			t.Errorf("literal %s %s", tc.prompt, tc.text)
		}
	}
}

func TestComputerWaitUsesMatchedView(t *testing.T) {
	d := newComputerLab(t)
	h, cap := newStudioHarness(t, []llm.Response{
		toolTurn("computer", `{"action":"wait_for","field":"Exact Label"}`),
		toolTurn("computer", `{"action":"finish","text":"已出现"}`),
	}, d.enable)
	d.connectV4(h)
	a, sid := computerSession(t, h)
	x := admitComputer(t, h, sid, "/computer 等待窗口出现 Exact Label")
	if x.Computer == nil || x.Computer.Control {
		t.Fatal("explicit read-only task not admitted")
	}
	d.openControl()
	d.grant(a, sid, "tree")
	for i, name := range []string{"Exact Label suffix", "Exact Label"} {
		q := d.read("observe")
		view := computerReply(q, "observed")
		view.Window, view.Observation, view.ValidMS = q.Window, []string{"stale", "fresh"}[i], 10000
		view.Nodes = []protocol.Node{{Name: name, Role: "Text", Ref: "opaque", Actions: []string{}}}
		d.send(view)
	}
	d.send(computerReply(d.read("stop"), "stopped"))
	waitFor(t, 3*time.Second, func() bool { return !h.session(sid).Active() })
	_, _, views, _ := cap.snapshot()
	if len(views) != 2 || !strings.Contains(studioBody(views[1]), "fresh") || strings.Contains(studioBody(views[1]), "Exact Label suffix") {
		t.Fatal("wait returned an old view or polled through model")
	}
}

func TestComputerAppTargetDoesNotFallback(t *testing.T) {
	for _, prompt := range []string{"在 DEF 切换到 Excel", "DEF 这台电脑打开记事本", "用 DEF 电脑查看当前打开的应用"} {
		d := newComputerLab(t)
		h, _ := newStudioHarness(t, []llm.Response{toolTurn("computer", `{"action":"finish","text":"找不到目标"}`)}, d.enable)
		d.connectV4(h)
		_, sid := computerSession(t, h)
		x := admitComputer(t, h, sid, prompt)
		if x.Computer != nil {
			t.Fatalf("unexpected computer selected: %s", prompt)
		}
		waitFor(t, 3*time.Second, func() bool { return !h.session(sid).Active() })
		rows, err := d.cu.List(d.principal)
		checkComputer(t, err)
		if rows[0].ControlConnected || rows[0].Busy || !rows[0].Managed {
			t.Fatal("target substitution")
		}
	}
}
