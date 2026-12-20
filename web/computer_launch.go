package web

import (
	"encoding/json"
	"regexp"
	"slices"
	"strings"

	"github.com/yosukeno/pogo/computeruse/protocol"
)

// Only the user's explicit one-target launch followed by a static visual
// question qualifies. No names, bindings, or shortcuts survive the run.
// This narrows choices; it never issues an input on behalf of the model.
var launchAndRead = regexp.MustCompile(`(?i)^(?:请(?:帮我)?|帮我|please\s+)?\s*(?:打开|启动|(?:open|launch|start)\s+)\s*([\p{L}\p{N}_ -]{1,64}?)\s*(?:[，。,.、]\s*)?(?:然后|并且?|再|and\s+(?:then\s+)?|then\s+)?\s*(?:查看|看一下|看看|读出|描述|显示|(?:read|describe|show|inspect|check|look at)\b)(.+)$`)
var extraDesktopWork = regexp.MustCompile(`(?i)打开|启动|运行|切换|切到|进入|登录|下载|安装|写入|保存|删除|发送|输入|键入|按下|按键|快捷键|搜索|查找|筛选|排序|点击|双击|单击|选择|选中|滚动|翻页|拖动|播放|暂停|等待|刷新|监控|持续|连续|变化|每隔|放大|缩小|最大化|全屏|关闭|退出|文件夹|目录|网站|网页|地址|另一个|新建|设置为|之后|然后|\b(?:open|launch|start|switch|go to|sign in|download|install|save|delete|send|type|press|shortcut|search|find|filter|sort|click|select|scroll|drag|play|pause|wait|refresh|monitoring|continuously|changes|zoom|maximize|full.?screen|close|exit|folder|file|website|new|then)\b|[\\/:+]`)
var multipleTargets = regexp.MustCompile(`(?i)和|以及|还有|或者|同时|\b(?:or|and|both)\b`)

func launchReadTarget(goal string) string {
	if len(goal) > 1024 {
		return ""
	}
	m := launchAndRead.FindStringSubmatch(strings.TrimSpace(goal))
	if m == nil || multipleTargets.MatchString(m[1]) || extraDesktopWork.MatchString(m[1]+","+m[2]) || !readContents.MatchString(m[2]) {
		return ""
	}
	return strings.TrimSpace(m[1])
}

type desktopLaunch struct {
	target, layout string
	revision       int64
	delivered      bool
}

func (w *workspace) launchAllowed(op protocol.Operation) bool {
	switch op.Kind {
	case "hotkey":
		return protocol.IsLaunchKey(op.Key) || op.Key == "win+s"
	case "invoke":
		return slices.ContainsFunc(w.nodes, func(n protocol.Node) bool {
			return n.Ref == op.Ref && protocol.DesktopRecoveryButton(n)
		})
	}
	return false
}

// Consume the launch on the immediately following observation only. An
// unmatched ordinary window still permits recovery. A newly bound read-only
// foreground can only be inspected; the model must check the actual target.
func (l desktopLaunch) readback(p *diveScene, layout string) bool {
	if !l.delivered || p == nil || l.revision >= p.revision || layout == "" || layout == l.layout || p.app == "" {
		return false
	}
	if p.readOnly {
		return p.readOnlyBox != (perceptionBox{})
	}
	return strings.EqualFold(l.target, p.app)
}

func (t *computerTask) launchViewLocked(revision int64) {
	w, p := &t.workspace, t.vision.scene
	prior := w.launch
	w.launch = desktopLaunch{}
	w.reporting = false
	if w.navigation.root != "" || p == nil || p.revision != revision || t.lease == nil || t.lease.ViewRevision() != revision ||
		t.live.editCount != 0 || len(t.driver.edits) != 0 || t.live.hold != nil || t.vision.previous != nil ||
		w.next != nil || w.view == nil || w.view.ForegroundDetail || w.replans != 0 || w.pointerFallback {
		return
	}
	if w.round == 2 && t.live.lastAction == "verified" && prior.readback(p, t.vision.currentLayout) {
		// Keep pixels, the same-frame detail and verified semantic evidence.
		// Action aliases and unrelated launch entries are useless in result.
		w.reporting = true
		t.data = p.report()
		return
	}
	if w.round != 1 || !t.control || t.live.lastAction != "" || w.view.DesktopRestricted ||
		!t.lease.SystemShortcuts() || !t.lease.ExtendedKeyboard() || !slices.Contains(t.lease.Capabilities(), "set_value") ||
		!slices.ContainsFunc(w.nodes, func(n protocol.Node) bool {
			return n.Ref == protocol.KeyboardRef && n.Role == "Edit" && slices.Contains(n.Actions, "set_value")
		}) {
		return
	}
	target := launchReadTarget(t.prompt)
	if target == "" {
		return
	}
	// An exact foreground match already satisfies the launch part of a
	// static inspect request. No input is needed for the visual readback.
	if strings.EqualFold(target, p.app) {
		w.reporting = true
		t.data = p.report()
		return
	}
	// Restrict both the projection and host admission to the same real
	// entry points. Always retain the overview for target verification.
	refs := make(map[string]string)
	if slices.Contains(t.lease.Capabilities(), "invoke") {
		for _, n := range w.nodes {
			if protocol.DesktopRecoveryButton(n) {
				refs[n.Ref] = n.Name
			}
		}
	}
	buttons := make(map[string]string)
	for alias, ref := range w.view.Refs {
		if name, ok := refs[ref]; ok {
			buttons[alias] = name
		} else if ref != protocol.KeyboardRef {
			delete(w.view.Refs, alias)
		}
	}
	data, _ := json.Marshal(struct {
		Foreground string            `json:"foreground,omitempty"`
		Buttons    map[string]string `json:"invoke_buttons,omitempty"`
	}{p.app, buttons})
	t.data = string(data)
	w.launch = desktopLaunch{target: target, layout: t.vision.currentLayout, revision: revision}
}
