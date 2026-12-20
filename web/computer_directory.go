package web

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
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

// Both explicit and natural-language selections go through the same owner,
// current Agent definition, and effective session policy.
func (s *Server) computerAgent(r *http.Request, sess *Session, owner mcpEventOwner) (studioAgent, bool) {
	b, a, err := s.mgr.studio.modelPolicyState(sess.ID)
	if err != nil || !sess.computerEligible || !s.authorsStudioAgent(r, a.ID) || b.Assistant != nil || b.MCPExport || b.DelegatedBy != "" || b.ScheduleContinuation ||
		a.Deleted || a.Status != "ready" || !toolSelected(a.Tools, tools.ComputerName) || !toolSelected(b.effectiveTools(), tools.ComputerName) {
		return studioAgent{}, false
	}
	if s.multiuser() {
		creator, owned := s.mgr.studio.ownerOf(a.ID)
		if !owned || owner.Scope == nil || creator != *owner.Scope || b.Owner == nil || *b.Owner != *owner.Scope {
			return studioAgent{}, false
		}
	}
	return a, true
}

// Display handles are derived from the random registration ID, not the
// account, pairing code, public key or the ordering of a changing list.
func computerAlias(id string) string {
	sum := sha256.Sum256([]byte(id))
	return fmt.Sprintf("pc-%x", sum[:5])
}

type autoComputer struct {
	FullDesktop bool   `json:"full_desktop,omitempty"`
	VisionModel string `json:"vision_model,omitempty"`
	Ticket      string `json:"ticket"`
	Device      string `json:"device"`
	Name        string `json:"name"`
	Fingerprint string `json:"fingerprint"`
	Control     bool   `json:"control"`
	Visual      bool   `json:"visual"`
}

type computerSelection struct {
	reason    string // constant diagnostic, never a window or a user-provided name
	named     bool
	confirmed bool
	connect   bool
}

var (
	screenGoal              = regexp.MustCompile(`(?i)屏幕|螢幕|桌面画面|桌面感知|实时画面|实时窗口|截[图屏]|\b(?:screen|screenshot)\b`)
	noScreen                = regexp.MustCompile(`(?i)(?:不要|不许|无需|别|不准|勿|禁止|不用|不必|不需要|不能|不想|不允许|不发|不截|避免).{0,16}(?:截|图|拍|屏|画面|概览|视觉)|不截[图屏]|仅(?:使用)?控件|\b(?:no|without|never|don't|do not)\b`)
	computerNoun            = regexp.MustCompile(`(?i)电脑|電腦|计算机|工作站|客户端|客戶端|设备|裝置|主机|桌面|屏幕|螢幕|前台窗口|当前窗口|远程窗口|\b(?:windows|computers?|laptops?|desktops?|devices?|clients?|pcs?|screen|window)\b|pc-[0-9a-f]{10}`)
	inventoryQuestion       = regexp.MustCompile(`(?i)哪些|哪几台|几台|几部|列出|清单|列表|多少台|配对情况|在线情况|能操作的|能控制的|\b(?:list|which devices|which clients|inventory|how many)\b`)
	computerDirectoryIntent = regexp.MustCompile(`(?i)哪些|列[出一下表]|列表|哪几|多少|几台|几部|在线|上線|离线|连接|連接|配对|綁定|可用|状态|详情|信息|清单|占用|空闲|能用|\b(?:list|which|connected|online|offline|available|paired|status|details?|inventory|how many)\b`)
	computerWindowIntent    = regexp.MustCompile(`(?i)窗口|视窗|屏幕|前台|截[图屏]|桌面|记事本|記事本|excel|notepad|界面|控件|表单|单元格|文本框|\b(?:screen|window|foreground|spreadsheet|form|cell|screenshot)\b`)
	namedConnectIntent      = regexp.MustCompile(`(?i)^(?:请|帮我|请帮我)?(?:重连|重新连接|连接|连接到|连上)\s*[^状态情况信息]`)
	computerConnectIntent   = regexp.MustCompile(`(?i)(?:重连|重新连接|连接到|再连上|重新连上|重新接入)(?:这台|那台|我的|唯一在线的?)?(?:电脑|设备|客户端|主机|windows|pc)|^(?:请|帮我|请帮我)?(?:重连|重新连接|连接|重新连上|连接到|连上|重新接入)\s*(?:这台|那台|我的|唯一在线的?)?(?:电脑|设备|客户端|主机|windows|pc)|\b(?:reconnect|connect to)\b`)
	controlSessionIntent    = regexp.MustCompile(`(?i)(?:建立|打开|开启|创建|请求|启动|拉起|恢复)(?:一次|新的?)?(?:电脑|桌面|远程)?控制(?:会话|连接|通道)|\bopen (?:a )?(?:new )?control session\b`)
	controlSessionNoun      = regexp.MustCompile(`(?i)控制(?:会话|连接|通道)|\bcontrol (?:session|connection|channel)\b`)
	computerReadIntent      = regexp.MustCompile(`(?i)看|查|读|讀|显示|展示|识别|检查|确认|观察|截[图屏]|描述|告诉|选择|选中|切到|切换|打开|使用|帮我用|\b(?:show|check|look|see|inspect|observe|describe|select|choose|switch|use|read|open|screenshot)\b`)
	computerWriteIntent     = regexp.MustCompile(`(?i)操[作控]|控制|输入|輸入|写入|填|替换|编辑|修改|改[成为到下]|粘贴|点击|点一下|滚动|向[上下]滚|保存|\b(?:control|operate|type|write|edit|enter|fill|change|update|save|click|scroll|replace)\b`)
	computerReadOnly        = regexp.MustCompile(`(?i)只读|只需[查观读看]|仅[查观读看]|只[查观读看]|(?:请勿|不要|不许|勿|禁止|别)(?:进行)?(?:操作|写|填|编辑|修改|点击|控制)|\bread.only\b|do not (?:edit|write|change)`)
	computerNoAccess        = regexp.MustCompile(`(?i)(?:不要|别|禁止|无需)(?:访问|读取|连接|查看|重连|重新连接|(?:重新)?(?:建立|开启|打开|恢复)控制)|(?:do not|don't) (?:reconnect|connect|open)|如何|怎么(?:操作|使用|连接|实现)|解释|什么意思|示例代码|帮我分析|调研|\b(?:how (?:to|do|can)|explain|example code|don't access|do not access)\b`)
	addressMention          = regexp.MustCompile(`\b(?:[0-9]{1,3}\.){3}[0-9]{1,3}\b`)
	aliasMention            = regexp.MustCompile(`(?i)\bpc-[0-9a-f]{10}\b`)
	explicitTarget          = regexp.MustCompile(`(?i)(?:在|使用|连接|切换到|选中|用|操作|控制|查看)\s*["“「『《]|(?:使用|操作|控制|连接|选中|用|在)\s*[a-z][a-z0-9_.-]*\s*(?:电脑|设备|主机|客户端)|\b(?:on|use|select)\s+["']`)
)

func mentionsLabel(prompt, label string) bool {
	if label == "" {
		return false
	}
	// Do not match "PC-1" within "PC-10", or ABC inside another host.
	for start := 0; start < len(prompt); {
		i := strings.Index(prompt[start:], label)
		if i < 0 {
			return false
		}
		i += start
		j := i + len(label)
		token := func(c byte) bool { return c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_' || c == '-' }
		if (i == 0 || !token(label[0]) || !token(prompt[i-1])) && (j == len(prompt) || !token(label[len(label)-1]) || !token(prompt[j])) {
			return true
		}
		start = i + 1
	}
	return false
}

func namedComputers(text string, items []cu.Item) []cu.Item {
	var matches []cu.Item
	for _, d := range items {
		name := strings.ToLower(strings.TrimSpace(d.Name))
		short, _, _ := strings.Cut(name, " · ")
		if mentionsLabel(text, computerAlias(d.ID)) || mentionsLabel(text, name) ||
			(len(short) >= 2 && mentionsLabel(text, short)) || (d.Address != "" && slices.Contains(addressMention.FindAllString(text, -1), d.Address)) {
			matches = append(matches, d)
		}
	}
	return matches
}

// Resolve within the caller's current directory only. An unavailable
// explicit target must never fall through to another healthy computer.
func routeDevice(text string, items []cu.Item, named []cu.Item) (cu.Item, computerSelection) {
	var candidates []cu.Item
	match := len(named) > 0
	if match {
		candidates = named
	} else if addressMention.MatchString(text) || aliasMention.MatchString(text) || explicitTarget.MatchString(strings.ReplaceAll(text, "windows", "")) {
		return cu.Item{}, computerSelection{reason: "No matching named target. Do not substitute another computer."}
	} else {
		for _, d := range items {
			if d.State == "ready" {
				candidates = append(candidates, d)
			}
		}
	}
	if len(candidates) == 0 {
		return cu.Item{}, computerSelection{reason: "No online computer is available."}
	}
	if len(candidates) != 1 {
		return cu.Item{}, computerSelection{reason: "Ambiguous computer. Ask the user to specify a name or alias in the next request."}
	}
	d := candidates[0]
	if d.State != "ready" || d.Busy || !slices.Contains(d.Capabilities, "tree") {
		return cu.Item{}, computerSelection{reason: "Target offline, locked or busy. Never operate a different computer."}
	}
	return d, computerSelection{named: match}
}

// Route only a direct, plain user message in an eligible personal chat.
// An inventory question cannot acquire any desktop lease even if the model
// emits observe. Other chats retain their normal set of tools.
func (s *Server) routeComputerMessage(r *http.Request, sess *Session, text string, parts []MessageInputPart) (*computerTask, *autoComputer) {
	if !sess.computerEligible || !s.computersEnabled(r) || r.URL.Query().Has("token") || r.Header.Get("Sec-Fetch-Site") == "cross-site" ||
		(strings.HasPrefix(strings.TrimSpace(text), "/") && !strings.HasPrefix(strings.TrimSpace(text), "/computer ")) || sess.Policy().State().Mode == string(ModePlan) {
		return nil, nil
	}
	for _, p := range parts {
		if p.Type != "text" {
			return nil, nil
		}
	}
	if _, ok := identityFrom(r); !ok {
		return nil, nil
	}
	owner, err := s.eventOwner(r)
	if err != nil || owner.AccountID == "" {
		return nil, nil
	}
	a, ok := s.computerAgent(r, sess, owner)
	if !ok {
		return nil, nil
	}
	text = strings.ToLower(strings.TrimSpace(text))
	explicit := strings.HasPrefix(text, "/computer ")
	text = strings.TrimSpace(strings.TrimPrefix(text, "/computer "))
	if computerNoAccess.MatchString(text) {
		return nil, nil
	}
	items, err := s.mgr.cfg.Computers.List(owner.AccountID)
	if err != nil {
		return nil, nil
	}
	named := namedComputers(text, items)
	command := desktopIntent(text)
	app := command.Action != ""
	sessionRequest := controlSessionIntent.MatchString(text)
	target := explicit || app || sessionRequest || computerNoun.MatchString(text) || len(named) > 0 || addressMention.MatchString(text)
	window := explicit || app || computerWindowIntent.MatchString(text)
	connect := sessionRequest || (target && computerConnectIntent.MatchString(text)) || (len(named) > 0 && namedConnectIntent.MatchString(text))
	write := computerWriteIntent.MatchString(controlSessionNoun.ReplaceAllString(text, "")) && !computerReadOnly.MatchString(text)
	if connect && !window {
		write = false
	}
	if app {
		write = appControl(command.Action)
	}
	read := explicit || app || connect || computerReadIntent.MatchString(text)
	dedicated := a.Tools != nil && len(*a.Tools) == 1 && (*a.Tools)[0] == tools.ComputerName
	// In a computer-only chat an imperative can name an application
	// directly, without spelling out a computer or a special command.
	gesture := desktopGesture.MatchString(text) && !desktopNegative.MatchString(text)
	if (dedicated || target) && gesture && !appQuery(command.Action) && !connect && slices.ContainsFunc(items, desktopCapable) {
		target, window, read = true, true, true
	}
	query := !app && target && (inventoryQuestion.MatchString(text) || (!connect && computerDirectoryIntent.MatchString(text) && !window && !write))
	if !query && (!(target || dedicated && window) || (!read && !write)) {
		return nil, nil
	}
	if !query && !connect && !window && !write && len(named) == 0 && !addressMention.MatchString(text) {
		query = true
	}
	var d cu.Item
	var selection computerSelection
	if query {
		selection.reason = "The user is asking about their device directory, not about a window."
	} else {
		d, selection = routeDevice(text, items, named)
		selection.connect = connect
		if app && d.ID != "" {
			if applicationTargetMatches(text, d) {
				selection.confirmed = true
			} else {
				d = cu.Item{}
				selection = computerSelection{reason: "Named computer unavailable. Never substitute a different device."}
			}
		}
		if write && d.Pending > 0 && !(d.Managed && cu.ConnectedDesktop(d.Version)) {
			d = cu.Item{}
			selection = computerSelection{reason: "The target has an unresolved operation. Ask the operator to verify it locally first."}
		}
	}
	cfg := sess.Model()
	ctx, cancel := context.WithCancel(context.Background())
	ttl := 15 * time.Second
	if d.ID == "" || appQuery(command.Action) {
		ttl = 2 * time.Minute
	}
	t := &computerTask{server: s, ticket: protocol.NewID(), owner: owner, sess: sess, agent: a.ID, agentName: a.Name, revision: a.Revision,
		route: modelRoute(cfg), device: d.ID, selection: selection, control: write && d.ID != "", state: "connecting", ctx: ctx, cancel: cancel, expires: time.Now().Add(ttl),
		driver: computerDriver{enabled: cu.SupportsDesktop(d.Version) || explicit || app, command: command},
		live:   computerLive{enabled: d.LiveControl && !appQuery(command.Action), version: 1}}
	if d.ID != "" && desktopCapable(d) && !connect && !appQuery(command.Action) && !noScreen.MatchString(text) && !desktopNegative.MatchString(text) {
		v, ok := desktopVision(sess, a, cfg, "")
		if !ok {
			t.device = ""
			t.control = false
			t.selection = computerSelection{reason: "No permitted image-capable model is selected. Select a vision model in the computer picker. No desktop operation was initiated."}
			d = cu.Item{}
		} else {
			t.selection.confirmed = true
			t.control = (write || gesture) && !computerReadOnly.MatchString(text)
			t.driver.command = tools.ComputerRequest{}
			t.visual, t.vision, t.realtime = true, v, rt.New()
			t.workspace.desktop = true
			t.workspace.enabled = true
		}
	}
	// A direct screen request may use the connected desktop. Plain app
	// inventory, directory queries and control-only requests remain image-free.
	if t.realtime == nil && d.ID != "" && d.Managed && d.LiveControl && cu.ConnectedDesktop(d.Version) &&
		cfg.SeesImages && slices.Contains(d.Capabilities, "image") && !app && !connect &&
		screenGoal.MatchString(text) && !noScreen.MatchString(text) {
		t.selection.confirmed = true // routeDevice already resolved exactly one device
		t.visual = true
		t.realtime = rt.New()
		t.workspace.enabled = true
		t.vision = computerVision{continuous: true, controls: true, desktopFusion: true, desktopOverview: true, wake: make(chan struct{}, 1)}
	}
	t.timer = time.AfterFunc(ttl, t.expire)
	s.trackComputer(t)
	if d.ID == "" || appQuery(command.Action) {
		return t, nil
	}
	return t, &autoComputer{Ticket: t.ticket, Device: d.ID, Name: d.Name, Fingerprint: d.Fingerprint, Control: t.control, Visual: t.visual, FullDesktop: t.vision.fullDesktop, VisionModel: t.vision.model}
}

func (t *computerTask) ComputerGuidance() string {
	if t.ctx.Err() != nil {
		return "Computer access for this run has ended. Make no further tool calls. Report only the verified result or interruption. A new session needs a fresh user request."
	}
	if t.device == "" {
		return "This is a directory-only run. First call computer with action=list_devices. Do not call observe, act or fill. Report current device names and states, distinguishing paired from online. A managed device can be online with no control session. If offline, wait for the client to report online before a new request. Never claim you can remotely start a disconnected client. " + t.selection.reason
	}
	t.mu.Lock()
	confirmed, opened := t.selection.confirmed, t.lease != nil
	observed := opened && t.data != "" && strings.HasPrefix(t.marker, "Computer observation ")
	t.mu.Unlock()
	// Only the next model request has the private view. Finishing the run
	// closes its lease in runner.go even when no release tool call is made.
	if observed && !t.control {
		return "Read-only observation received. Answer the user's question now from the current nodes or image. Give only the requested findings. Do not call any tool, including release. Your final answer automatically releases control, including when the user asked to release at the end. An explicit release would erase the observation before you can answer."
	}
	if observed {
		return "Use only the current observation. If the task is complete, answer now with verified findings. The host releases control automatically on the final answer. Do not release first, because doing so clears the private view."
	}
	if t.selection.connect {
		if opened {
			return "This task already has a control session. Never repeat connect or select_device. If the user only asked to connect, report the successful connection now. Otherwise observe the requested window. The final answer releases control automatically."
		}
		if !t.selection.named || confirmed {
			return "Call computer with action=connect now to establish a fresh task-scoped control session. Do not replay previous tasks. Only observe if the current user message asks about the window."
		}
		return "Call list_devices, then select_device once for the named match, then connect to open a new control session."
	}
	if confirmed {
		if !opened {
			return "SUCCESS: select_device already completed. The target is bound. For this window task your next call is computer with action=observe. Never call list_devices or select_device again."
		}
		return "Already selected. Do not repeat directory or selection calls. Observe for a fresh view if needed. The final answer releases control automatically."
	}
	if t.selection.named {
		return "The host identified one named computer from the user's words. Call list_devices, then select_device using the selected match's alias, then observe before acting. Do not change devices."
	}
	return "This run targets one selected or automatically resolved computer. For a directory question use list_devices. For a window task start directly with observe unless the single-field rule applies."
}

// Model-visible directory data is scoped to this owner and expanded on the
// next private request only, just like a window observation. No addresses,
// device keys, IDs, tickets or fingerprints are published to the transcript.
type modelComputer struct {
	Alias            string   `json:"alias"`
	Name             string   `json:"name"`
	State            string   `json:"state"`
	Busy             bool     `json:"busy"`
	Selected         bool     `json:"selected,omitempty"`
	Pending          int      `json:"pending_actions,omitempty"`
	Capabilities     []string `json:"capabilities,omitempty"`
	Managed          bool     `json:"managed"`
	ControlConnected bool     `json:"control_connected"`
}

func (t *computerTask) directory(ctx context.Context, req tools.ComputerRequest) (tools.Result, error) {
	if !t.authorized() {
		t.stop()
		return tools.Result{}, cu.ErrDenied
	}
	meta := mcpobserve.MetadataFrom(ctx)
	t.mu.Lock()
	valid := t.run != "" && meta.RunID == t.run && time.Now().Before(t.expires) && !t.obsoleteLocked()
	t.mu.Unlock()
	if !valid {
		return tools.Result{}, cu.ErrExpired
	}
	items, err := t.server.mgr.cfg.Computers.List(t.owner.AccountID)
	if err != nil {
		return tools.Result{}, cu.ErrOffline
	}
	result := make([]modelComputer, 0, len(items))
	for _, d := range items {
		alias := computerAlias(d.ID)
		if req.Action != "list_devices" && req.Device != alias && !strings.EqualFold(req.Device, d.Name) {
			continue
		}
		entry := modelComputer{Alias: alias, Name: d.Name, State: d.State, Busy: d.Busy, Selected: d.ID == t.device, Pending: d.Pending, Managed: d.Managed, ControlConnected: d.ControlConnected}
		if req.Action == "device_info" {
			entry.Capabilities = d.Capabilities
		}
		result = append(result, entry)
	}
	if req.Action != "list_devices" && len(result) != 1 {
		return tools.Result{}, errors.New("No unique device match. Check list_devices and ask the user.")
	}
	if req.Action == "select_device" && (!result[0].Selected || result[0].State != "ready" || result[0].Busy) {
		return tools.Result{}, errors.New("That device is not the available target of this request. Ask the user for an explicit computer name. Do not substitute another device.")
	}
	raw, _ := json.Marshal(map[string]any{"devices": result, "directory_only": t.device == ""})
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.ctx.Err() != nil || ctx.Err() != nil || t.obsoleteLocked() {
		return tools.Result{}, cu.ErrExpired
	}
	if req.Action == "select_device" {
		if t.selection.confirmed || t.lease != nil {
			return tools.Result{}, errors.New("Device already selected. Do not repeat selection. Use observe for a fresh view.")
		}
		t.selection.confirmed = true
		t.data, t.image, t.callID, t.marker = "", nil, "", ""
		next := "observe"
		if t.selection.connect {
			next = "connect"
		}
		return tools.Result{
			Text:    "Selection successful. This computer is bound to the current task. Call " + next + " next. Do not repeat select_device.",
			Details: map[string]any{"action": req.Action, "status": "selected"},
		}, nil
	}
	t.marker = "Computer directory " + protocol.NewID()
	t.data, t.image, t.callID = string(raw), nil, meta.ToolCallID
	return tools.Result{Text: t.marker + fmt.Sprintf(" (%d devices, private)", len(result)), Details: map[string]any{"action": req.Action, "count": len(result)}}, nil
}
