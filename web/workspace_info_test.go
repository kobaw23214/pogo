package web

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/yosukeno/pogo/identity"
	"github.com/yosukeno/pogo/tools"
)

type testWorkspaceOverview struct {
	Type    string                `json:"workspace_type"`
	Role    string                `json:"role"`
	AgentID string                `json:"agent_id"`
	Memory  tools.WorkspaceMemory `json:"memory"`
	Tools   []string              `json:"tools"`
}

func inspectWorkspace(t *testing.T, s *Session) testWorkspaceOverview {
	t.Helper()
	tool, ok := s.agent.Tool(tools.WorkspaceInfoName)
	if !ok {
		t.Fatal("workspace_info missing")
	}
	out, err := tool.Execute(t.Context(), json.RawMessage(`{}`))
	var result testWorkspaceOverview
	if err != nil || json.Unmarshal([]byte(out.Text), &result) != nil || !slices.Contains(result.Tools, tools.WorkspaceInfoName) {
		t.Fatal(err, out.Text)
	}
	return result
}

func TestWorkspaceInfoFreshAndCustomAgent(t *testing.T) {
	m, _ := agentMemoryTestManager(t, nil)
	owner := identity.LocalScope("example")
	a := agentMemoryTestAgent(t, m, "test")
	s, err := m.createStudioConversation(a, &owner)
	if err != nil {
		t.Fatal(err)
	}
	prompt := s.fileAccessPrompt()
	if !strings.Contains(prompt, "workspace_info({})") || !strings.Contains(prompt, "memory/ holds notes") {
		t.Fatal(prompt)
	}
	info := inspectWorkspace(t, s)
	if info.Type != "agent" || info.Role != "agent" || info.AgentID != a.ID || info.Memory.Path != ".pogo/memory" || info.Memory.ReadOthers {
		t.Fatalf("%+v", info)
	}
	if err := m.setMemoryReadGlobal(&owner, true); err != nil {
		t.Fatal(err)
	}
	if !inspectWorkspace(t, s).Memory.ReadOthers {
		t.Fatal("memory scope stayed stale")
	}
	if err := s.agent.ReplaceNativeSelection(&[]string{"read"}, nil, func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	info = inspectWorkspace(t, s)
	if slices.Contains(info.Tools, "write") || info.Memory.Access != "read_only" {
		t.Fatalf("%+v", info)
	}
	if err := m.setMemoryPaused(&owner, true); err != nil {
		t.Fatal(err)
	}
	if got := inspectWorkspace(t, s).Memory; got.Access != "paused" || got.Path != "" {
		t.Fatalf("paused memory advertised: %+v", got)
	}
	if err := m.setMemoryPaused(&owner, false); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(m.UserRoot(owner), "project"), 0700); err != nil {
		t.Fatal(err)
	}
	custom, err := m.createStudioConversation(a, &owner, "project")
	if err != nil {
		t.Fatal(err)
	}
	info = inspectWorkspace(t, custom)
	if info.Type != "custom" || info.Memory.Path != m.agentMemoryDir(&owner, a.ID) {
		t.Fatalf("custom workspace retargeted memory: %+v", info)
	}
	if got := custom.newWorkspaceContext(true, nil); got.Role != "workflow" {
		t.Fatal(got.Role)
	}
}

func TestWorkspaceInfoAssistantRoles(t *testing.T) {
	h, _ := newAssistantHarness(t)
	a := createStudioAgent(t, h, "Agent", "", "ready")
	router := h.session(ensureRouter(t, h, a.ID))
	info := inspectWorkspace(t, router)
	if info.Role != "assistant" || info.AgentID != a.ID || !slices.Contains(info.Tools, tools.ReportPageName) || slices.Contains(info.Tools, "write") {
		t.Fatalf("%+v", info)
	}
	super, _ := newSuperHarness(t)
	person := super.session(ensureSuper(t, super).SessionID)
	info = inspectWorkspace(t, person)
	if info.Role != "personal_assistant" || info.Type != "account" || !info.Memory.ReadOthers || strings.Contains(superRolePrompt(assistantRoleSuper), "memory every Agent shares") {
		t.Fatalf("%+v", info)
	}
}
