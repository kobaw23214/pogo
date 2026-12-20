package web

import (
	"path/filepath"
	"slices"
	"strings"

	"github.com/yosukeno/pogo/memory"
	"github.com/yosukeno/pogo/tools"
)

// Describe where this session actually runs. The Agent's memory root is
// stable across a workspace change; cwd, its uploads and reports are not.
func (s *Session) newWorkspaceContext(workflow bool, roots []string) *tools.WorkspaceContext {
	w := &tools.WorkspaceContext{Type: "custom", Role: "conversation", Agent: s.studioName, AgentID: s.studioID}
	switch {
	case s.owner != nil && s.owner.IsRoom():
		w.Type = "room"
	case s.studioID != "" && s.cwd == filepath.Join(s.root, "agents", s.studioID):
		w.Type = "agent"
	case s.cwd == s.root:
		w.Type = "account"
	}
	switch {
	case workflow:
		w.Role = "workflow"
	case s.personalAssistant():
		w.Role = "personal_assistant"
	case s.router() || superRole(s.assistant):
		w.Role = "assistant"
	case s.studioID != "":
		w.Role = "agent"
	}
	w.ToolNames = func() []string { return strings.Split(s.currentWorkspaceTools(), ", ") }
	w.Memory = func(names []string) tools.WorkspaceMemory {
		m := tools.WorkspaceMemory{Access: "unavailable", ReadOthers: s.held == "" && s.readsGlobalMemory(), Paused: s.mgr.MemoryPaused(s.owner)}
		if m.Paused && !s.personalAssistant() {
			m.Access = "paused"
			return m
		}
		dir := s.memoryDir()
		if s.studioID == "" {
			dir = memory.ProjectDir(s.root)
			if s.owner == nil && !slices.Contains(roots, dir) && len(roots) > 0 {
				dir = roots[0]
			}
		}
		if dir == "" || !slices.Contains(roots, dir) || !s.heldTo(dir) {
			return m
		}
		m.Path = dir
		if rel, err := filepath.Rel(s.cwd, dir); err == nil && filepath.IsLocal(rel) {
			m.Path = filepath.ToSlash(rel)
		}
		m.Access = "read_only"
		if slices.Contains(names, "write") || slices.Contains(names, "edit") {
			m.Access = "read_write"
		} else if slices.Contains(names, tools.MemoryNoteName) && !m.Paused {
			m.Access = "memory_note"
		}
		return m
	}
	return w
}
