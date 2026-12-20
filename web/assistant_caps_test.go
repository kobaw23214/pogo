package web

import (
	"strings"
	"testing"
)

func TestAssistantCapabilitiesSayWhatConversationsCannotDo(t *testing.T) {
	selected := map[string]bool{"bash": true, "write": true}
	text := assistantCapsText(func(name string) bool { return selected[name] }, false, false, []string{"pdf", "docs"}, []string{"github"}, false)
	for _, want := range []string{
		"# What this Agent's conversations can do",
		"They can run commands, including background Bash tasks, write and edit files, besides reading files.",
		"Skills: docs, pdf.",
		"MCP servers: github.",
		"They cannot browse the web (the Agent does not select the browser tool)",
		"run workflows (the Agent does not select the agent-workflows Skill)",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("capabilities lack %q:\n%s", want, text)
		}
	}
	all := assistantCapsText(func(string) bool { return true }, true, true, nil, nil, true)
	if strings.Contains(all, "scheduled tasks") || strings.Contains(all, "background_task") || strings.Contains(all, "They cannot") || !strings.Contains(all, "Skills: every Skill on the server.") || !strings.Contains(all, "run this Agent's workflows (agent_workflow_run)") {
		t.Errorf("an Agent with everything:\n%s", all)
	}
}

func TestRouterPromptSaysWhatItsConversationsCanDo(t *testing.T) {
	h, _ := newAssistantHarness(t)
	a := createStudioAgent(t, h, "Assistant", "", "ready")
	router := ensureRouter(t, h, a.ID) // creating the Router computes the line
	prompt := h.mgr.assistantRuntimePrompt(h.session(router), &studioAssistantRole{Role: assistantRoleRouter}, nil)()
	for _, want := range []string{"# What this Agent's conversations can do", "They can run commands"} {
		if !strings.Contains(prompt, want) {
			t.Errorf("runtime prompt lacks %q:\n%s", want, prompt)
		}
	}
	if !strings.Contains(assistantRouterPrompt, "When a request needs something they cannot do, do not start a work item") {
		t.Error("the Router prompt does not say what to do about missing capabilities")
	}
}
