package web

import (
	"context"
	"fmt"
	"path/filepath"
	"time"

	"github.com/yosukeno/pogo/identity"
	"github.com/yosukeno/pogo/memory"
	"github.com/yosukeno/pogo/tools"
)

func agentMemoryFull(dir string) (bool, error) {
	if dir == "" {
		return false, errMemoryOutside
	}
	bytes, notes, err := memory.Usage(dir)
	return bytes >= memory.AgentBudgetBytes || notes >= memory.AgentMaxNotes, err
}

func agentMemoryOverBudget(dir string) (bool, error) {
	if dir == "" {
		return false, errMemoryOutside
	}
	bytes, notes, err := memory.Usage(dir)
	return bytes > memory.AgentBudgetBytes || notes > memory.AgentMaxNotes, err
}

func (m *Manager) markConsolidationDue(owner *identity.Scope, agentID string) {
	_, err := m.updateConsolidation(owner, agentID, func(st *memoryConsolidation) error {
		st.BudgetDueAt = time.Now().UnixNano()
		return nil
	})
	if err != nil {
		memoryLog("", fmt.Sprintf("cannot make Agent %s consolidation due: %v", agentID, err))
	}
}

func (m *Manager) trimAgentMemory(agentID, dir string) {
	if dir == "" {
		return
	}
	result, err := memory.Trim(dir, func() error {
		if _, exists := m.studio.get(agentID); !exists {
			return ErrNotFound
		}
		if !tools.RealAt(m.cfg.Cwd, dir) {
			return errMemoryOutside
		}
		return nil
	})
	if err != nil {
		memoryLog("", fmt.Sprintf("cannot trim Agent %s memory %s: %v", agentID, dir, err))
	} else if result.Reason != "" {
		memoryLog("", fmt.Sprintf("Agent %s memory %s: %s", agentID, dir, result.Reason))
	} else if len(result.Removed) > 0 {
		memoryLog("", fmt.Sprintf("trimmed %d note(s) from Agent %s memory %s", len(result.Removed), agentID, dir))
	}
}

// With model consolidation disabled the periodic check still bounds memory,
// including directories with no surviving conversation binding.
func (m *Manager) trimOverBudgetMemories(ctx context.Context) {
	pausedRoots := map[string]bool{m.cfg.Cwd: m.MemoryPaused(nil)}
	for _, c := range m.consolidationCandidates() {
		if c.owner != nil {
			pausedRoots[m.UserRoot(*c.owner)] = m.MemoryPaused(c.owner)
		}
	}
	for _, root := range m.memoryAccountRoots() {
		if pausedRoots[root] {
			continue
		}
		base := filepath.Join(root, "agents")
		handle, err := tools.OpenDirIn(base, m.cfg.Cwd, true)
		if err != nil {
			continue
		}
		entries, _ := memoryEntries(handle)
		handle.Close()
		for _, e := range entries {
			if ctx.Err() != nil {
				return
			}
			if !e.IsDir() || !validAgentDirName(e.Name()) {
				continue
			}
			if _, exists := m.studio.get(e.Name()); !exists {
				continue
			}
			dir := memory.ProjectDir(filepath.Join(base, e.Name()))
			if !tools.RealAt(m.cfg.Cwd, dir) {
				continue
			}
			bytes, count, err := memory.Usage(dir)
			if err == nil && (bytes > memory.AgentBudgetBytes || count > memory.AgentMaxNotes) {
				m.trimAgentMemory(e.Name(), dir)
			}
		}
	}
}
