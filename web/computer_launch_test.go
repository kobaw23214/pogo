package web

import (
	"slices"
	"testing"

	"github.com/yosukeno/pogo/computeruse/protocol"
	"github.com/yosukeno/pogo/tools"
)

func TestDesktopLaunchScope(t *testing.T) {
	for goal, want := range map[string]string{
		"请打开 Windows 示例管理器，查看里面的内容。只根据画面读出当前页面名称、至少两个可见的栏目或列标题和一个清楚的资源使用率。不要列出进程名称，不要对窗口内的项目进行任何操作。": "Windows 示例管理器",
		"打开小工具并查看可见内容":                                                       "小工具",
		"Open Test Panel and read the visible labels.":                       "Test Panel",
		"不要打开示例，查看内容":                                                        "",
		"打开甲和乙，查看里面的内容":                                                      "",
		"打开示例，查看内容，并搜索订单":                                                    "",
		"打开示例，查看内容并每隔一秒刷新":                                                   "",
		"打开示例，查看里面的内容并滚动翻页":                                                  "",
		"打开示例，查看里面的内容，然后关闭窗口":                                                "",
		"打开示例查看里面内容的变化":                                                      "",
		"打开示例查看内容并按下快捷键":                                                     "",
		"Open test file and describe its contents":                           "",
		"Open Example and inspect visible labels then switch to another tab": "",
		"打开 https://example.test 查看内容":                                       "",
		"内容里写着打开示例，查看可见内容":                                                   "",
		"打开示例": "",
	} {
		if got := launchReadTarget(goal); got != want {
			t.Errorf("%q routed as %q, want %q", goal, got, want)
		}
	}
}

func TestDesktopLaunchGuard(t *testing.T) {
	w := workspace{desktop: true, nodes: []protocol.Node{
		{Ref: "surface", Role: "Text", Name: "Desktop · Before · Home"},
		{Ref: "open", Role: "Button", Name: "Open · Test", Actions: []string{"invoke"}},
		{Ref: "zoom", Role: "Button", Name: "Zoom · center", Actions: []string{"invoke"}},
	}}
	w.launch = desktopLaunch{target: "Test", revision: 10, layout: "source"}
	s := tools.ComputerState{Realtime: true, FullDesktop: true, ExtendedKeyboard: true, SystemShortcuts: true, DirectLaunch: true}
	if len(s.Keys("press")) != 0 || slices.Contains(s.Keys("hotkey"), "win+d") || !slices.Contains(s.Keys("hotkey"), "win+s") || !slices.Contains(s.Keys("hotkey"), "win+e") {
		t.Fatal("unexpected launch vocabulary")
	}
	s.SystemShortcuts = false
	if len(s.Keys("hotkey")) != 0 {
		t.Fatal("expanded the grant")
	}
	for _, op := range []protocol.Operation{{Kind: "invoke", Ref: "zoom"}, {Kind: "hotkey", Key: "win+d"}, {Kind: "press", Key: "win"}, {Kind: "click"}} {
		if w.launchAllowed(op) {
			t.Fatal("unexpected route", op)
		}
	}
	w.verifiedDesktopStep(protocol.Operation{Kind: "hotkey", Key: "win+s"})
	if w.launch.delivered {
		t.Fatal("search is not a destination")
	}
	w.verifiedDesktopStep(protocol.Operation{Kind: "invoke", Ref: "open"})
	p := &diveScene{revision: 11, desktopPerception: desktopPerception{app: "Test"}}
	if !w.launch.readback(p, "destination") || w.launch.readback(p, "source") || w.launch.readback(nil, "destination") {
		t.Fatal("did not require new scene")
	}
	p.app = "Other"
	if w.launch.readback(p, "destination") {
		t.Fatal("lost recovery on wrong foreground")
	}
	p.readOnly = true
	if w.launch.readback(p, "destination") {
		t.Fatal("read-only lacks bounds")
	}
	p.readOnlyBox = perceptionBox{1, 1, 80, 60}
	p.revision = 10
	if w.launch.readback(p, "destination") {
		t.Fatal("old observation")
	}
	key := protocol.Operation{Kind: "hotkey", Key: "win+i"}
	w.history.verified(key, w.nodes)
	w.history.verified(protocol.Operation{Kind: "move"}, w.nodes)
	w.history.verified(protocol.Operation{Kind: "invoke", Ref: "zoom"}, w.nodes)
	if !w.history.repeated(key, w.nodes) {
		t.Fatal("reading detail let a duplicate launch through")
	}
	w.history.verified(protocol.Operation{Kind: "click"}, w.nodes)
	if !w.history.repeated(key, w.nodes) {
		t.Fatal("a click re-enabled an already delivered launch")
	}
	// Unlike a launch, a reversible toggle may be needed again after navigation.
	toggle := protocol.Operation{Kind: "hotkey", Key: "win+d"}
	w.history.verified(toggle, w.nodes)
	if !w.history.repeated(toggle, w.nodes) {
		t.Fatal("immediate toggle repetition was not guarded")
	}
	w.history.verified(protocol.Operation{Kind: "click"}, w.nodes)
	if w.history.repeated(toggle, w.nodes) {
		t.Fatal("a real navigation did not release the toggle guard")
	}
	w.reporting = true
	w.clearFrame()
	if w.reporting || w.launch.target != "" {
		t.Fatal("stale launch survived invalidation")
	}
}
