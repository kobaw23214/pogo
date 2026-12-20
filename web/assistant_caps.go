package web

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/yosukeno/pogo/tools"
)

// What the Agent's conversations can do (docs/assistant-mode-p0.md), pinned to
// the Router's requests so it does not hand a conversation work that
// conversation has no tool for — a workflow run without the agent-workflows
// Skill, browsing without the browser tool — and can tell the user what is
// missing instead. It needs the Skill catalog, which the Manager lock guards,
// and the runtime prompt must not take that lock: the text is computed apart
// from the request (when the assistant's status is read, which the window does
// every few seconds, and in the background once stale) and the prompt reads
// the last one.

// assistantCapsTTL is how old the text may get before a refresh starts.
var assistantCapsTTL = 30 * time.Second

type assistantCapsEntry struct {
	at   time.Time
	text string
	// runWorkflows: the conversations can start this Agent's workflows; the
	// workflow list says so where the Router looks for them.
	runWorkflows bool
}

// cachedRunWorkflows reports what the last capability text found about
// running workflows; known is false before the first one.
func (m *Manager) cachedRunWorkflows(agentID string) (run, known bool) {
	v, ok := m.assistant.caps.Load(agentID)
	if !ok {
		return false, false
	}
	return v.(assistantCapsEntry).runWorkflows, true
}

// assistantCapabilities is the capability text the prompt reads, or "" before
// the first one; a stale one starts a background refresh.
func (m *Manager) assistantCapabilities(agentID string) string {
	v, ok := m.assistant.caps.Load(agentID)
	if ok && time.Since(v.(assistantCapsEntry).at) < assistantCapsTTL {
		return v.(assistantCapsEntry).text
	}
	if _, running := m.assistant.capsRefresh.LoadOrStore(agentID, true); !running {
		go func() {
			defer m.assistant.capsRefresh.Delete(agentID)
			m.refreshAssistantCapabilities(agentID)
		}()
	}
	if ok {
		return v.(assistantCapsEntry).text
	}
	return ""
}

// refreshAssistantCapabilities computes the text now. Callers hold no Manager
// or Session lock.
func (m *Manager) refreshAssistantCapabilities(agentID string) string {
	a, ok := m.studio.get(agentID)
	if !ok {
		return ""
	}
	selection := m.studioNativeSelection(a)
	capAgent := a
	capAgent.Tools = selection
	workflows := awCaps(capAgent, a.Status == "ready")
	var skillNames []string
	if a.Skills != nil {
		for _, sk := range m.resolveSkillIDs(*a.Skills) {
			skillNames = append(skillNames, sk.Name)
		}
	}
	var mcp []string
	if a.MCPServers != nil {
		mcp = append(mcp, *a.MCPServers...)
	}
	text := assistantCapsText(func(name string) bool { return tools.BuiltinSelected(selection, name) }, workflows.Run, workflows.Edit, skillNames, mcp, a.Skills == nil)
	m.assistant.caps.Store(agentID, assistantCapsEntry{at: time.Now(), text: text, runWorkflows: workflows.Run})
	return text
}

// assistantCapability is one thing a conversation may or may not be able to
// do, as the Router reads it, and why not when it cannot.
type assistantCapability struct {
	does, missing string
}

func assistantCapsText(selected func(string) bool, runWorkflows, editWorkflows bool, skillNames, mcp []string, allSkills bool) string {
	list := []struct {
		ok bool
		c  assistantCapability
	}{
		{selected("bash"), assistantCapability{"run commands, including background Bash tasks", "run commands or background Bash tasks (the Agent does not select the bash tool)"}},
		{selected("write") || selected("edit"), assistantCapability{"write and edit files", "write or edit files (the Agent selects neither write nor edit)"}},
		{selected("browser"), assistantCapability{"browse the web", "browse the web (the Agent does not select the browser tool)"}},
		{selected(tools.WebServiceName), assistantCapability{"run web services", "run web services (the Agent does not select the web_service tool)"}},
		{runWorkflows, assistantCapability{"run this Agent's workflows (agent_workflow_run)", "run workflows (the Agent does not select the agent-workflows Skill)"}},
		{editWorkflows, assistantCapability{"create and change workflows (agent_workflow_edit)", "create or change workflows (the Agent does not select the agent-workflows Skill)"}},
	}
	var can, cannot []string
	for _, item := range list {
		if item.ok {
			can = append(can, item.c.does)
		} else {
			cannot = append(cannot, item.c.missing)
		}
	}
	var b strings.Builder
	b.WriteString("# What this Agent's conversations can do\n")
	fmt.Fprintf(&b, "They can %s, besides reading files.", strings.Join(can, ", "))
	switch {
	case allSkills:
		b.WriteString(" Skills: every Skill on the server.")
	case len(skillNames) > 0:
		sort.Strings(skillNames)
		fmt.Fprintf(&b, " Skills: %s.", strings.Join(skillNames, ", "))
	default:
		b.WriteString(" Skills: none.")
	}
	if len(mcp) > 0 {
		sort.Strings(mcp)
		fmt.Fprintf(&b, " MCP servers: %s.", strings.Join(mcp, ", "))
	}
	if len(cannot) > 0 {
		fmt.Fprintf(&b, "\nThey cannot %s.", strings.Join(cannot, "; "))
	}
	return b.String()
}
