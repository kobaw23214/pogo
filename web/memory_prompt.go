package web

import (
	"path/filepath"
	"strings"

	"github.com/yosukeno/pogo/memory"
	"github.com/yosukeno/pogo/tools"
)

// Snapshot only this Agent's files and verified preferences under its lock.
// Release it before WithGlobal takes any other root's lock: two Agents may
// be building their prompts concurrently and reading each other's memory.
func (s *Session) agentPromptStore() *memory.Store {
	dir := s.memoryDir()
	if dir == "" {
		return nil
	}
	unlock := memory.LockNoteRoot(dir)
	defer unlock()
	if _, exists := s.mgr.studio.get(s.studioID); !exists || s.memoryDir() != dir {
		return nil
	}
	store, _ := memory.LoadAgent(filepath.Join(s.root, "agents", s.studioID))
	preferences := map[string]bool{}
	for _, p := range s.mgr.activePrefs(s.owner, s.studioID, dir) {
		preferences[prefNotePath(p.ID)] = true
	}
	return store.WithPreferences(func(root, rel string) bool {
		return root == dir && preferences[rel]
	})
}

// liveMemoryPrompt takes a new listing of the same scope this conversation
// received at construction. An unavailable Agent directory never falls back to
// account-wide notes, and each refresh repeats the account/Agent path checks.
// Where the owner lets conversations read each other's memory, the others'
// directories follow its own, read-only (memory_fence.go).
func (s *Session) liveMemoryPrompt(base *memory.Store, agentBound bool) string {
	// Paused, a conversation is not told about memory; the personal assistant
	// reads it all the same (memory_fence.go, personalAssistant).
	if s.mgr == nil || (s.mgr.MemoryPaused(s.owner) && !s.personalAssistant()) {
		return ""
	}
	var store *memory.Store
	if agentBound {
		store = s.agentPromptStore()
		if store == nil {
			return ""
		}
	} else {
		store, _ = s.heldStore(base).Refresh()
	}
	if global := s.globalMemory(); len(global) > 0 {
		store, _ = store.WithGlobal(global)
	}
	store = s.heldStore(store).WithDescriptions(func(root, rel string) string {
		return retiredToolNote(root, rel, s.mgr.reviewedDescription(root, rel))
	}).WithOutside(writtenAfterOutside)
	section := store.PromptSection()
	if section != "" && s.mgr.cfg.Experiments.MemoryProvenance {
		section = memoryProvenanceLead + section
	}
	return section
}

// refreshMemoryPromptLocked is called while Session.mu holds an idle Agent,
// immediately before a run or an idle context inspection. During a run, callers
// keep the last snapshot: changing its prompt would race with the model loop.
// Only memory is replaced; tool policies, Skills and project instructions stay
// with the independently committed projections that own them.
func (s *Session) refreshMemoryPromptLocked() error {
	if s.agent == nil || s.buildMemoryPrompt == nil {
		return nil
	}
	if err := s.agent.ReplaceMemoryContext(s.buildMemoryPrompt()); err != nil {
		return err
	}
	s.hub.SetOverhead(s.agent.OverheadBreakdown())
	return nil
}

// retiredToolNote adds to a note's summary in the listing that the note names
// a retired tool (tools/retired_notice.go). The note itself is not changed:
// what an Agent wrote stays as written, and consolidation rewrites or retires
// such notes by its own rule (memory_consolidate.go). Until then the listing
// says it, so a session does not take "background_task is enabled" from an
// old note for a fact, as the one on 11-19 did.
func retiredToolNote(root, rel, description string) string {
	if strings.Contains(rel, "/") || !memory.ValidNoteName(rel) {
		return description
	}
	note, err := memory.ReadNote(root, rel)
	if err != nil {
		return description
	}
	text := note.Description + "\n" + note.Content
	var named []string
	for _, name := range tools.RetiredToolNames() {
		if strings.Contains(text, name) {
			named = append(named, name)
		}
	}
	if len(named) == 0 {
		return description
	}
	mark := "[names a retired tool that no longer exists: " + strings.Join(named, ", ") + "]"
	if description == "" {
		return mark
	}
	return description + " " + mark
}

// writtenAfterOutside reports a note that a run wrote down after reading
// content from outside the conversation, and that consolidation has not
// checked since (memory.Note.ExternalInput, "inputs: external" in its
// frontmatter). The listing marks it, so that a conversation does not trust
// it as it trusts the rest before it is checked. The mark is read where the
// distiller and consolidation read it, from the note itself.
func writtenAfterOutside(root, rel string) bool {
	if strings.Contains(rel, "/") || !memory.ValidNoteName(rel) {
		return false
	}
	note, err := memory.ReadNote(root, rel)
	return err == nil && note.ExternalInput
}
