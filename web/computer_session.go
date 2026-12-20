package web

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strings"
	"time"

	cu "github.com/yosukeno/pogo/computeruse"
	"github.com/yosukeno/pogo/computeruse/protocol"
	rt "github.com/yosukeno/pogo/computeruse/realtime"
	"github.com/yosukeno/pogo/mcpobserve"
	"github.com/yosukeno/pogo/tools"
)

// A command is derived exclusively from the current direct user message,
// never from an app name returned by Windows, previous turns or a tool.
// Plain application queries deliberately have a different scope from UIA.
const appDirective = `(?i)^\s*(?:/computer\s+)?(?:请|请帮我|帮我|please\s+)?\s*(?:(?:在|用|使用)?\s*(?:(?:[a-z0-9._-]+\s*)?(?:这台|我的|唯一在线的?)?(?:电脑|设备|主机|客户端)|(?:在|用)\s*[a-z0-9._-]+)\s*(?:上)?[，,]?\s*)?`

var (
	appDeviceName = regexp.MustCompile(`(?i)(?:(?:在|使用|用)\s*([a-z0-9._-]+)\s*(?:上)?[，,]?\s*(?:打开|启动|运行|切换?到|切回|聚焦|激活)|([a-z0-9._-]+)\s*(?:这台|那台)?(?:电脑|设备|客户端|主机))`)
	runningApp    = regexp.MustCompile(`(?i)(?:开着|开了|在运行|运行着|打开了|打开着|在用|开启了|正在运行|启动了).{0,12}(?:软件|应用|程序|窗口)|(?:什么|哪些|哪个|所有|列出|列一下|查看).{0,8}(?:软件|应用|程序|窗口).{0,6}(?:开着|正在运行|在运行|已打开|打开的)|(?:所有|当前打开的|正在用的|运行中的)(?:应用|窗口|软件|程序)|(?:有哪些|有什么|列出|查看)(?:打开的|正在运行的|活动的)(?:应用|窗口|软件|程序)|(?:what|which|list|show).{0,24}\b(?:apps?|applications?|programs?|windows)\b.{0,14}\b(?:open|running)\b|\b(?:open|running) (?:apps|applications|programs|windows)\b`)
	activeApp     = regexp.MustCompile(`(?i)(?:当前|现在|前台|正在使用).{0,9}(?:什么|哪个|哪款|哪一个)(?:软件|应用|程序|窗口)|(?:哪个|什么)(?:软件|应用|程序|窗口).{0,6}前台|\b(?:active|foreground) (?:app|application|program|window)\b`)
	switchApp     = regexp.MustCompile(appDirective + `(?:切换?到|切回|聚焦|激活|\bswitch to |\bfocus )\s*(?:已打开的)?([a-z0-9][a-z0-9._-]{0,63}|记事本|記事本)(?:\s*(?:窗口|应用))?[。！!\s]*$`)
	launchApp     = regexp.MustCompile(appDirective + `(?:打开|启动|运行|\bopen |\blaunch |\bstart )\s*(?:一个)?(?:新的?)?(?:记事本|記事本|notepad)[。！!\s]*$`)
	passiveApp    = regexp.MustCompile(`(?i)不要(?:查看|读取|打开|查询|连接|列|启动|切换)|不许|禁止|别(?:查看|查询|打开|启动|切换)|请勿|无需|不想|无法|不能|为什么|如何|怎么|能否教|翻译|示例|代码|\b(?:never|without|don't|do not|explain|how to|example)\b`)
)

func desktopIntent(text string) tools.ComputerRequest {
	text = strings.TrimSpace(text)
	if passiveApp.MatchString(text) {
		return tools.ComputerRequest{}
	}
	switch {
	case runningApp.MatchString(text):
		if strings.Contains(text, "窗口") || strings.Contains(strings.ToLower(text), "windows") && !strings.Contains(text, "软件") && !strings.Contains(text, "应用") {
			return tools.ComputerRequest{Action: "list_windows"}
		}
		return tools.ComputerRequest{Action: "list_apps"}
	case activeApp.MatchString(text):
		return tools.ComputerRequest{Action: "active_window"}
	case computerReadOnly.MatchString(text) || strings.Contains(text, "不要"):
		return tools.ComputerRequest{}
	case launchApp.MatchString(text):
		return tools.ComputerRequest{Action: "launch_app", App: "notepad"}
	}
	if m := switchApp.FindStringSubmatch(text); m != nil {
		app := strings.ToLower(m[1])
		if app == "记事本" || app == "記事本" {
			app = "notepad"
		}
		return tools.ComputerRequest{Action: "focus_window", App: app}
	}
	return tools.ComputerRequest{}
}

// Explicit device names in a one-step command must resolve independently.
// A single healthy computer cannot stand in for a misspelled target.
func applicationTargetMatches(text string, device cu.Item) bool {
	for _, m := range appDeviceName.FindAllStringSubmatch(strings.ToLower(text), -1) {
		name := m[1] + m[2]
		if name != "windows" && len(namedComputers(name, []cu.Item{device})) != 1 {
			return false
		}
	}
	return true
}

func (t *computerTask) manualApplication(text string) bool {
	if t.oneClick() {
		// Never reinterpret a position clarification as an application command.
		return t.vision.fullDesktop && t.realtime != nil
	}
	cmd := desktopIntent(text)
	if t.vision.fullDesktop {
		return true
	}
	if t.realtime != nil && len(t.workspace.apps) > 0 {
		return true
	}
	if cmd.Action == "" {
		return true
	}
	if appControl(cmd.Action) && !t.control {
		return false
	}
	items, err := t.server.mgr.cfg.Computers.List(t.owner.AccountID)
	if err != nil {
		return false
	}
	text = strings.ToLower(text)
	named := namedComputers(text, items)
	if len(named) > 1 || len(named) == 1 && named[0].ID != t.device || len(named) == 0 && (aliasMention.MatchString(text) || addressMention.MatchString(text) || explicitTarget.MatchString(text)) {
		return false
	}
	for _, d := range items {
		if d.ID == t.device && applicationTargetMatches(text, d) {
			t.mu.Lock()
			defer t.mu.Unlock()
			if t.ctx.Err() != nil {
				return false
			}
			// With automatic visual mode, a one-step app query or switch
			// still uses only the inventory or the dedicated application lease.
			// This transition is only possible before the user run starts.
			if t.realtime != nil {
				if !cu.ConnectedDesktop(d.Version) || !d.Managed || t.run != "" || t.lease != nil {
					return false
				}
				t.realtime.Close()
				t.realtime, t.visual = nil, false
				t.vision, t.workspace = computerVision{}, workspace{}
			}
			t.driver.enabled, t.driver.command = true, cmd
			return true
		}
	}
	return false
}

func appControl(action string) bool { return action == "focus_window" || action == "launch_app" }
func appQuery(action string) bool {
	return action == "list_apps" || action == "list_windows" || action == "active_window"
}

// All fields are run-local under computerTask.mu. Public history contains
// action kinds and receipts only. No second scheduler or immortal agent.
type computerDriver struct {
	claimed, report bool
	progress        []string
	enabled         bool
	command         tools.ComputerRequest
	steps           int
	last, result    string
	edits           []string
	additions       int // Trailing edits that extend the most recent replacement (or original goal).
}

const (
	maxDesktopSteps     = 32
	maxFullDesktopSteps = 64
)

func (t *computerTask) ClaimComputerCommand() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.realtime != nil {
		if t.ctx.Err() != nil || t.obsoleteLocked() {
			return false
		}
		if t.workspace.next != nil && !t.workspace.claimed && t.realtime.Phase() == rt.Deciding {
			t.workspace.claimed = true
			return true
		}
		return t.realtime.Claim()
	}
	if t.driver.claimed || t.driver.steps != 0 || t.ctx.Err() != nil || t.obsoleteLocked() {
		return false
	}
	t.driver.claimed = true
	return true
}

func (t *computerTask) ComputerState() tools.ComputerState {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.decisionLocked()
}

func (t *computerTask) decisionLocked() tools.ComputerState {
	d := &t.driver
	if !d.enabled {
		return tools.ComputerState{}
	}
	st := tools.ComputerState{Phase: "report", Actions: []string{"finish"}, Goal: t.prompt, Corrections: slices.Clone(d.edits), Remaining: maxDesktopSteps - d.steps, Visual: t.visual, LastCall: d.last, Receipt: d.result}
	st.Realtime = t.realtime != nil
	st.FullDesktop = t.vision.fullDesktop
	st.SnapshotOnly = t.snapshotOnly
	st.SingleClick = t.singleClick
	st.ClarifiedClick = t.clarifiedClick
	st.ReferenceGoal = t.referenceGoal
	if st.FullDesktop && st.Realtime {
		st.DiveContext = t.diveContext
		st.Additions = d.additions
	}
	st.InventoryScope = t.inventory.scope
	if st.FullDesktop {
		st.Remaining = maxFullDesktopSteps - d.steps
	}
	st.Reason = t.selection.reason
	st.Progress = strings.Join(d.progress, ", ")
	if st.FullDesktop {
		st.Progress = desktopProgress(d.progress)
	}
	st.Refresh = t.live.refresh
	st.Connect = t.selection.connect && t.lease == nil
	if t.ctx.Err() != nil || !time.Now().Before(t.expires) || t.live.final {
		st.Phase = "ended"
		if st.Realtime {
			st.VisionModel = t.vision.model
			st.Reason = t.stateLocked().Reason
		}
		return st
	}
	if t.live.hold != nil {
		st.Phase = "paused"
		st.Actions = nil
		return st
	}
	if t.realtime != nil {
		st = t.realtimeStateLocked(st)
		if t.workspace.reporting {
			if st.Phase == "react" || st.Phase == "watch" || st.Phase == "sequence" {
				st.Phase, st.Actions, st.Operations, st.Initial = "result", []string{"finish"}, nil, nil
			}
			return st
		}
		if st.FullDesktop {
			return st
		}
		st.AllowReportAfter = t.vision.desktopFusion && st.Phase == "react" && t.workspace.next == nil
		st.AllowTransfer = st.AllowReportAfter && len(t.workspace.apps) == 2 && t.workspace.round == 1 &&
			len(t.driver.edits) == 0 && t.workspace.view != nil && len(t.workspace.view.Apps) == 1 &&
			slices.Contains(st.Actions, "switch_app") && st.Remaining >= 10 &&
			slices.Contains(t.lease.Capabilities(), "set_value") && slices.Contains(t.lease.Capabilities(), "point") &&
			tools.TransferCandidate(st.Goal, t.workspace.active, t.workspace.view.Apps[0])
		return st
	}
	if d.report && !t.live.refresh || st.Remaining <= 0 || d.result == "unknown" || d.result == "dispatched" || d.result == "not_executed" {
		return st
	}
	if t.device == "" {
		st.Phase = "directory"
		st.Actions = append(st.Actions, "list_devices", "device_info")
		return st
	}
	if d.command.Action != "" {
		if d.steps == 0 && !t.live.refresh && (!appControl(d.command.Action) || t.control) {
			st.Phase = "application"
			cmd := d.command
			if !d.claimed {
				st.Initial = &cmd
			}
			st.Actions = append(st.Actions, cmd.Action)
		}
		return st
	}
	if t.selection.named && !t.selection.confirmed {
		st.Phase = "selection"
		st.Actions = append(st.Actions, "list_devices", "select_device")
		return st
	}
	observed := t.data != "" && strings.HasPrefix(t.marker, "Computer observation ")
	if observed && !t.control {
		return st
	}
	st.Phase = "observe"
	st.Actions = append(st.Actions, "observe", "status", "release", "wait_for")
	if t.live.refresh {
		return st
	}
	if t.lease == nil {
		st.Actions = append(st.Actions, "connect")
	}
	if t.control {
		if observed {
			st.Phase = "operate"
			st.Actions = append(st.Actions, "act")
		}
		if t.lease == nil {
			st.Actions = append(st.Actions, "fill")
		}
		st.Actions = append(st.Actions, "fill_cells")
	}
	return st
}

func (t *computerTask) applicationList(ctx context.Context, action string) (tools.Result, error) {
	snap, err := t.server.mgr.cfg.Computers.Desktop(ctx, t.owner.AccountID, t.device)
	if errors.Is(err, cu.ErrUnsupported) {
		return tools.Result{}, errors.New("This computer needs Pogo Dive 0.5.0 or later for application queries. No window was read.")
	}
	if err != nil {
		return tools.Result{}, errors.New("Application list unavailable. The computer must be online, unlocked and locally connected in foreground access mode.")
	}
	if !t.authorized() {
		return tools.Result{}, cu.ErrDenied
	}
	entries := make([]protocol.DesktopApp, 0, len(snap.Apps))
	seen := map[string]int{}
	for _, a := range snap.Apps {
		if action == "active_window" && !a.Active {
			continue
		}
		if action == "list_apps" {
			key := strings.ToLower(a.Name)
			if i, ok := seen[key]; ok {
				entries[i].Active = entries[i].Active || a.Active
				continue
			}
			seen[key] = len(entries)
		}
		entries = append(entries, a)
	}
	raw, err := json.Marshal(protocol.DesktopSnapshot{Apps: entries, Truncated: snap.Truncated})
	if err != nil {
		return tools.Result{}, cu.ErrDenied
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if ctx.Err() != nil || t.ctx.Err() != nil || t.obsoleteLocked() || !time.Now().Before(t.expires) {
		return tools.Result{}, cu.ErrExpired
	}
	t.marker = "Computer applications " + protocol.NewID()
	t.callID, t.data, t.image = mcpobserve.MetadataFrom(ctx).ToolCallID, string(raw), nil
	return tools.Result{Text: t.marker + " (eligible applications only, private)", Details: map[string]any{"action": action, "count": len(entries), "truncated": snap.Truncated}}, nil
}

func (t *computerTask) applicationAction(ctx context.Context, lease *cu.Lease, cmd tools.ComputerRequest) (tools.Result, error) {
	defer t.stop()
	view, err := lease.Observe(ctx)
	if err != nil {
		return tools.Result{}, err
	}
	prefix := "focus:"
	if cmd.Action == "launch_app" {
		prefix = "launch:"
	}
	ref, err := uniqueControl(view, prefix+cmd.App, "Button", "invoke")
	if err != nil {
		return tools.Result{}, err
	}
	return t.checkedAction(ctx, lease, view.ID, protocol.Operation{Kind: "invoke", Ref: ref})
}

func uniqueControl(view cu.Observation, label, role, action string) (string, error) {
	ref := ""
	if !view.Truncated && view.ID != "" {
		for _, n := range view.Nodes {
			if !strings.EqualFold(n.Name, label) || n.Role != role {
				continue
			}
			if ref != "" || !slices.Contains(n.Actions, action) {
				return "", cu.ErrDenied
			}
			ref = n.Ref
		}
	}
	if ref == "" {
		return "", errors.New("No unique authorized match in a complete view. No action was sent.")
	}
	return ref, nil
}
