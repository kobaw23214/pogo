package tools

import "slices"

const DSHPluginsName = "dsh_plugins"

// DSHPluginsSchedule is shared by the web host's private administration
// tool and transcript analysis. It carries no authority to run a plugin.
type DSHPluginsSchedule struct{}

func (DSHPluginsSchedule) Name() string                 { return DSHPluginsName }
func (DSHPluginsSchedule) ExecutionMode() ExecutionMode { return Sequential }

// The native tools as an admin-facing catalog: what the deployment has, what
// each one does, and which of them a per-Agent selection may withhold. The
// protected core is enforced in New, not only at the call sites that build an
// Options — a selection that names everything except read would otherwise be
// a session that cannot even read its own spill notes.
//
// The order here is the display order everywhere the catalog is served
// (/api/tools, the capabilities endpoint, the Agent editor's picker).

// BuiltinInfo is one native tool's catalog entry. ReadOnly says calling it
// cannot mutate the workspace or the outside world (browser fails that test:
// once its gate is armed, page operations change things). Protected marks
// the core a selection can never remove.
type BuiltinInfo struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	ReadOnly    bool   `json:"read_only"`
	Protected   bool   `json:"protected"`
	// SkillBinding identifies a host-defined native capability group. This is
	// catalog metadata, not a grant supplied by a Skill manifest or its name.
	SkillBinding string `json:"skill_binding,omitempty"`
	Legacy       bool   `json:"legacy,omitempty"`
	ContextOnly  bool   `json:"context_only,omitempty"`
	// OptIn: off unless a selection names it. An Agent that inherits every
	// tool (no selection) does not get it, and a new Agent's editor leaves it
	// unchecked.
	OptIn bool `json:"opt_in,omitempty"`
}

// BuiltinOptIn reports a native tool that is off unless a selection names it.
func BuiltinOptIn(name string) bool {
	return name == WebFetchName || name == WebSearchName || name == ComputerName
}

var nativeSkillBindings = []struct {
	name  string
	tools []string
}{
	{name: "agent-workflows", tools: []string{AgentWorkflowReadName, AgentWorkflowEditName, AgentWorkflowEnableName, AgentWorkflowRunName}},
	{name: "browser-use", tools: []string{"browser"}},
	{name: "skill-creator", tools: []string{SkillSaveName}},
}

// SkillBindingNames is the ordered, host-owned binding catalog. Callers must
// still verify that a selected Skill is the trusted embedded catalog entry.
func SkillBindingNames() []string {
	names := make([]string, 0, len(nativeSkillBindings))
	for _, binding := range nativeSkillBindings {
		names = append(names, binding.name)
	}
	return names
}

// SkillBindingTools returns the complete native grant for an explicitly
// selected binding. Generic file tools and protected readers stay independent.
func SkillBindingTools(name string) []string {
	for _, binding := range nativeSkillBindings {
		if binding.name == name {
			return slices.Clone(binding.tools)
		}
	}
	return nil
}

func SkillBindingForTool(name string) string {
	for _, binding := range nativeSkillBindings {
		if slices.Contains(binding.tools, name) {
			return binding.name
		}
	}
	return ""
}

// protectedBuiltin is the closable line drawn through the catalog: the
// read-only four are the ground every other feature stands on (skill reads,
// spill note recovery), todo and subagent are session coordination rather
// than capabilities, and analyze_image exists only where a vision model was
// configured — a deployment-level fact, not a per-Agent choice. What remains
// (write, edit, bash, browser, shortcut_manage) is the selectable half: verbs
// with real side effects an Agent definition may deliberately withhold.
// Shortcut reads, like information reads, still require a host-bound store.
var protectedBuiltin = map[string]bool{
	"read": true, "ls": true, WorkspaceInfoName: true, MemorySearchName: true, "find": true, "grep": true,
	ToolResultReadName: true,
	ShortcutQueryName:  true,
	ShortcutSearchName: true, ShortcutReadName: true, ShortcutListName: true,
	SkillSearchName: true, SkillReadName: true,
	WatchDecideName: true,
	"todo":          true, "subagent": true, "analyze_image": true,
}

// IsProtectedBuiltin reports whether a per-Agent tool selection may withhold
// the named built-in. Unknown names are not protected — they are simply not
// built-ins, which the catalog answers.
func IsProtectedBuiltin(name string) bool { return protectedBuiltin[name] }

// The host's shortcut verbs cannot be supplied by a Skill or MCP projection,
// including when creation was withheld by the Agent's native-tool selection.
func hostShortcutName(name string) bool {
	switch name {
	case ShortcutQueryName, ShortcutManageName, ShortcutSearchName, ShortcutReadName, ShortcutCreateName, ShortcutListName, ShortcutFolderCreateName, ShortcutUpdateName, ShortcutFolderRenameName, ShortcutMoveName, ShortcutDeleteName, ShortcutMergeName:
		return true
	}
	return false
}

// Scoped Skill lifecycle verbs are host capabilities, not manifest or MCP
// tool names. A selected runtime reader is admitted only as its trusted type.
func hostWatchName(name string) bool {
	return name == WatchName || name == WatchTestName || name == WatchDecideName || name == BackgroundTaskName
}

func hostSkillAuthorName(name string) bool {
	return name == SkillSearchName || name == SkillReadName || name == SkillSaveName
}

// hostPolicyName reports the rest of the names the approval policy lets
// through by name (web/policy.go: reviewsLocked, planReads) and no other list
// here keeps for the host: the vision helper, the list of delegated work, the
// information library, shell inventory, the document editor and the page fetcher. Each is
// registered by the host only where its backend exists (the fetcher: only for
// an Agent that ticks it), so a session without one had the name free;
// a manifest or an MCP server that took it would run under a name nobody is
// asked about, strict mode and plan mode included, and where the host's tool
// was there too, would replace it.
//
// mcp_describe is the one such name left out. The registry lets a session's
// own tool keep that name and has the directory helper yield
// (TestMCPDescribeNameConflictYields), which is a decision this list does not
// reverse; the policy still passes the name unreviewed.
func hostPolicyName(name string) bool {
	switch name {
	case "analyze_image", "subagent_tasks", InformationToolName, OfficeToolName, WebFetchName, WebSearchName, ShellDescribeName, WorkspaceInfoName, MemorySearchName:
		return true
	}
	return false
}

// hostReservedName reports a name no declared tool may enter a registry under:
// the host's own tools, apart from the skill-authoring names, which each
// caller handles beside this (a runtime projection may supply the trusted
// skill_read), and the hostPolicyName ones, where the host's own editor is let
// in by type. One list for the build (New) and for the refresh when a
// conversation's Skills change (WithSkillContext): they used to keep their
// own, and the refresh's had fallen behind by the workflow and assistant
// groups.
func hostReservedName(name string) bool {
	return name == ComputerName || name == DSHPluginsName || name == ToolResultReadName || name == ProjectGitName || name == WebServiceName || hostShellJobName(name) || hostShortcutName(name) ||
		hostWatchName(name) || hostWorkflowName(name) || hostUserInputName(name) || hostAssistantName(name)
}

// hostOwnTool reports the one tool under a hostPolicyName that the host
// itself hands in through the list declared tools arrive in: the document
// editor, added for the conversations whose Skills include it. It is told by
// its type, which no manifest and no MCP server can produce.
func hostOwnTool(t Tool) bool {
	_, office := t.(*Office)
	return office
}

func hostWorkflowName(name string) bool {
	if IsPlatformWorkflowTool(name) {
		return true
	}
	switch name {
	case AgentWorkflowReadName, AgentWorkflowEditName, AgentWorkflowEnableName, AgentWorkflowRunName:
		return true
	}
	return false
}

// IsPlatformWorkflowTool keeps retired platform verbs reserved so a Skill or
// MCP projection cannot reintroduce them into an Agent's tool registry.
func IsPlatformWorkflowTool(name string) bool {
	switch name {
	case WorkflowDiscoverName, WorkflowReadName, WorkflowValidateName, WorkflowEditName, WorkflowTestName, WorkflowRunName, WorkflowPublishName:
		return true
	}
	return false
}

// BuiltinCatalog lists the current visible native tool names in display
// order. BuiltinNameSet additionally accepts persisted legacy grant names. analyze_image closes the list: it is registered only when a
// vision model is configured, and its description says so rather than the
// catalog pretending the registration is unconditional.
func BuiltinCatalog() []BuiltinInfo {
	result := []BuiltinInfo{
		{Name: WebServiceName, Description: "启动和管理对话里的网站与常驻 Web 服务：地址、日志、重启、续期，常驻服务的构建测试、预览、提交新版本、数据备份和服务包；起停、换版本、改配置、填或删密钥、恢复数据、删除由主人确认，按已配置的运行环境提供"},
		{Name: "read", Description: "读取工作区文件内容", ReadOnly: true, Protected: true},
		{Name: "ls", Description: "列出目录内容", ReadOnly: true, Protected: true},
		{Name: "find", Description: "按名称模式查找文件", ReadOnly: true, Protected: true},
		{Name: "grep", Description: "在文件内容中搜索匹配行", ReadOnly: true, Protected: true},
		{Name: ToolResultReadName, Description: "按结果 ID 读取、筛选或统计已保存的工具输出；不会重复执行原操作", ReadOnly: true, Protected: true},
		{Name: ShortcutQueryName, Description: "查询快捷方式和可引用资料，读取混排快照或浏览目录", ReadOnly: true, Protected: true},
		{Name: ShortcutManageName, Description: "创建、修改、重命名和移动私有快捷方式及文件夹；删除、合并独立授权", ReadOnly: false, Protected: false},
		{Name: ShortcutDeleteName, Description: "删除选中的私有快捷方式或文件夹，不删除只读来源", ReadOnly: false, Protected: false},
		{Name: ShortcutMergeName, Description: "先预览完全相同的私有快捷方式，再按计划合并重复项", ReadOnly: false, Protected: false},
		{Name: SkillSearchName, Description: "查找当前 Agent 可读取的 Skill，查看版本、来源和启用状态", ReadOnly: true, Protected: true},
		{Name: SkillReadName, Description: "读取已授权的 Skill 文档与文件结构，不增加权限", ReadOnly: true, Protected: true},
		{Name: SkillSaveName, Description: "为当前 Agent 创建或更新文档型 Skill，保留版本并在安全时机生效", ReadOnly: false, Protected: false},
		{Name: AgentWorkflowReadName, Description: "读取当前 Agent 的私人内部流程、校验草稿、查看运行产物和历史版本、导出模板，以及事件触发的来源、绑定和记录", ReadOnly: true},
		{Name: AgentWorkflowEditName, Description: "为当前 Agent 创建、局部修改、归档或删除私人内部流程，恢复旧版本，导入模板", ReadOnly: false},
		{Name: AgentWorkflowEnableName, Description: "按精确草稿版本启用或停用当前 Agent 的内部流程，并配置启动它的 MCP 事件触发", ReadOnly: false},
		{Name: AgentWorkflowRunName, Description: "试跑、启动、取消或重试当前 Agent 的内部流程；人工确认由本人处理", ReadOnly: false},
		{Name: "write", Description: "创建或整体重写文件", ReadOnly: false, Protected: false},
		{Name: "edit", Description: "对已有文件做局部修改", ReadOnly: false, Protected: false},
		{Name: "bash", Description: "执行 shell 命令", ReadOnly: false, Protected: false},
		{Name: ComputerName, Description: "在本人私聊中查询已配对的电脑、选择在线设备并操作获准的 Windows 窗口。仅一台可用时可自动选择。默认关闭。"},
		{Name: "browser", Description: "驱动浏览器面板操作页面；授权随 browser-task 技能的调用打开", ReadOnly: false, Protected: false},
		{Name: "todo", Description: "维护会话的任务清单", ReadOnly: true, Protected: true},
		{Name: "subagent", Description: "派生子代理承接委托任务", ReadOnly: false, Protected: true},
		{Name: "analyze_image", Description: "就已附加的图片向视觉模型提问；仅在配置了视觉模型时注册", ReadOnly: true, Protected: true},
		{Name: WebFetchName, Description: "抓取公网网页的正文；部署允许命令联网时才可用；默认不开", ReadOnly: true},
		{Name: WebSearchName, Description: "用配置的搜索服务搜网页，返回标题、地址和摘要；仅在配置了搜索来源（search.json）时提供，部署允许命令联网时才可用；默认不开", ReadOnly: true},
	}
	for i := range result {
		result[i].SkillBinding = SkillBindingForTool(result[i].Name)
		result[i].OptIn = BuiltinOptIn(result[i].Name)
	}
	return result
}

// BuiltinRuntimeCatalog describes callable compatibility/context tools as well
// as selectable tools. It is for a real registry-filtered session view, never
// the Agent permission picker: merely listing an entry grants nothing.
func BuiltinRuntimeCatalog() []BuiltinInfo {
	return append(BuiltinCatalog(),
		BuiltinInfo{Name: MemorySearchName, Description: "按问题查找获准读取的长期记忆和来源", ReadOnly: true, ContextOnly: true, Protected: true},
		BuiltinInfo{Name: WorkspaceInfoName, Description: "查看当前工作区、会话附件、报告、记忆范围与文件工具", ReadOnly: true, ContextOnly: true, Protected: true},
		BuiltinInfo{Name: DSHPluginsName, Description: "查看 DSH 插件，向管理员提交配置变更供确认", ContextOnly: true},
		BuiltinInfo{Name: ProjectGitName, Description: "查看并提交本地项目的指定文件；随 Bash 权限提供，文件夹须启用 Git 管理", ContextOnly: true},
		BuiltinInfo{Name: ShellDescribeName, Description: "查询当前 Bash 环境中的命令和 Python 库；随 bash 权限提供", ReadOnly: true, ContextOnly: true},
		BuiltinInfo{Name: ShellTaskName, Description: "查看、读取或停止本会话受管 Shell 任务；随 bash 权限提供", ContextOnly: true},
		BuiltinInfo{Name: ShellTasksName, Description: "查看本会话受管 Shell 任务；随 bash 权限提供", ReadOnly: true, ContextOnly: true},
		BuiltinInfo{Name: ShellOutputName, Description: "分页读取本会话受管 Shell 输出；随 bash 权限提供", ReadOnly: true, ContextOnly: true},
		BuiltinInfo{Name: ShellStopName, Description: "停止本会话受管 Shell 任务；随 bash 权限提供", ContextOnly: true},
		BuiltinInfo{Name: WatchDecideName, Description: "仅在宿主交付的当前哨兵事件批次中记录处理决定，不能在普通对话调用", Protected: true, ContextOnly: true},
	)
}

// BuiltinNameSet is the catalog as a lookup set — the reference validation
// the web layer runs over a saved selection.
func BuiltinNameSet() map[string]bool {
	out := make(map[string]bool, len(BuiltinCatalog()))
	for _, info := range BuiltinCatalog() {
		out[info.Name] = true
	}
	// Accept persisted per-operation grants without showing them as separate
	// tools in the current catalog or escalating them into a full group grant.
	for _, name := range []string{ShortcutSearchName, ShortcutReadName, ShortcutListName, ShortcutCreateName, ShortcutFolderCreateName, ShortcutUpdateName, ShortcutFolderRenameName, ShortcutMoveName} {
		out[name] = true
	}
	// Old definitions may carry scheduler permissions. They authorize existing
	// host jobs only and never restore the retired conversation tools.
	for _, name := range LegacyBackgroundPermissions() {
		out[name] = true
	}
	out[WatchDecideName] = true
	// Historical Agent definitions remain loadable/editable without granting
	// platform access. These names are absent from the selectable catalog and
	// BuiltinSelected always denies them, including legacy nil inheritance.
	for _, name := range []string{WorkflowDiscoverName, WorkflowReadName, WorkflowValidateName, WorkflowEditName, WorkflowTestName, WorkflowRunName, WorkflowPublishName} {
		out[name] = true
	}
	return out
}

// keeps reports whether a non-nil Enabled selection retains the named
// built-in. The protected core is kept whatever the selection says: it is
// infrastructure, and a definition that omits it reads as "nothing optional"
// rather than "remove the ground under the session".
func (o Options) keeps(name string) bool {
	return (name != WatchDecideName || o.SentinelEvent) && BuiltinSelected(o.Enabled, name)
}

// runsCommands reports whether the conversation gets the command tool: the
// condition New registers bash on, for the tools whose declarations mention it.
func (o Options) runsCommands() bool {
	return !o.ReadOnly && o.keeps("bash") && !o.Scope.Refuses()
}

// LegacyBackgroundPermissions names the persisted, independently revocable
// grants consumed by the host for schedules and sentinels created before
// session background tasks became Bash-only.
func LegacyBackgroundPermissions() []string {
	return []string{BackgroundTaskName, WatchName, WatchTestName}
}

// BuiltinSelected resolves current catalog entries and persisted legacy grants.
// A partial legacy management selection stays partial at dispatch time.
func BuiltinSelected(enabled *[]string, name string) bool {
	if hostShellJobName(name) || name == ShellDescribeName || name == ProjectGitName {
		return BuiltinSelected(enabled, "bash")
	}
	if IsPlatformWorkflowTool(name) {
		return false
	}
	if BuiltinOptIn(name) {
		// Off unless chosen: "everything" from before it existed does not
		// include it.
		return enabled != nil && slices.Contains(*enabled, name)
	}
	if enabled == nil || protectedBuiltin[name] {
		return true
	}
	// edit does nothing write cannot (the same files, the same roots): an
	// Agent that may rewrite a file may patch it. A selection with write and
	// without edit left a model retyping a whole 400-line file to change three
	// lines, and a long retype is where a model garbles a file (11-28).
	if name == "edit" && slices.Contains(*enabled, "write") {
		return true
	}
	if name == ShortcutManageName {
		return len(ShortcutManageActions(enabled)) > 0
	}
	for _, verb := range shortcutManageVerbs {
		if verb.legacy == name && slices.Contains(*enabled, ShortcutManageName) {
			return true
		}
	}
	return slices.Contains(*enabled, name)
}
