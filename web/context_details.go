package web

import (
	"errors"
	"net/http"
	"path/filepath"

	"github.com/yosukeno/pogo/agent"
	"github.com/yosukeno/pogo/memory"
	"github.com/yosukeno/pogo/skills"
)

// contextDetail resolves an opaque ID only against the session's last panel
// snapshot. No caller-provided path is ever opened. Cached details also remain
// readable during a run without racing its history or tool selection.
func (s *Session) contextDetail(id string) (agent.ContextDetail, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.lastContextUsage == nil {
		return agent.ContextDetail{}, false
	}
	detail, ok := s.lastContextUsage.Details[id]
	return detail, ok
}

// A preview is selected from the host's captured Skill objects, including
// their private-package readers, rather than opening a path from the URL or
// treating an opaque runtime location as a filesystem path.
func (s *Session) contextSkill(detail agent.ContextDetail) (skills.Skill, bool) {
	s.mu.Lock()
	available := append([]skills.Skill(nil), s.invocationSkills...)
	bound := s.studioID != ""
	s.mu.Unlock()
	if !bound {
		available = s.mgr.Skills()
	}
	for _, skill := range available {
		if skill.Name == detail.Title && skill.Path == detail.Path {
			return skill, true
		}
	}
	return skills.Skill{}, false
}

func (s *Server) handleSessionContextDetail(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	sess, ok := s.session(w, r)
	if !ok {
		return
	}
	id := r.URL.Query().Get("id")
	if id == "" || len(id) > 256 {
		writeErr(w, http.StatusBadRequest, errors.New("a context detail ID is required"))
		return
	}
	detail, ok := sess.contextDetail(id)
	if !ok {
		writeErr(w, http.StatusNotFound, errors.New("this context detail is no longer available; reopen the context panel"))
		return
	}
	if detail.Kind == "memory" {
		// Available memory is a live disk note, unlike memory_read, whose
		// content is the exact retained tool result from the panel snapshot.
		// Recheck the held directory on every click, including after a clear,
		// Agent removal or a symlink replacement since that snapshot.
		root, _, err := sessionMemoryRoot(sess)
		name := filepath.Base(detail.Path)
		if err != nil || !memory.ValidNoteName(name) || !memorySamePath(filepath.Dir(detail.Path), root) {
			writeErr(w, http.StatusNotFound, errors.New("this memory file is no longer available"))
			return
		}
		unlock := memory.LockNoteRoot(root)
		note, err := memory.ReadNote(root, name)
		unlock()
		if err != nil {
			writeErr(w, http.StatusNotFound, errors.New("this memory file is no longer available"))
			return
		}
		detail.Content, detail.Description = note.Content, note.Description
	} else if detail.Kind == "skill_available" {
		skill, found := sess.contextSkill(detail)
		if !found {
			writeErr(w, http.StatusNotFound, errors.New("this Skill is no longer available in the conversation"))
			return
		}
		content, err := skills.ReadContent(skill)
		if err != nil {
			writeErr(w, http.StatusNotFound, errors.New("this Skill document is no longer available"))
			return
		}
		if len(content) > 256<<10 {
			writeErr(w, http.StatusRequestEntityTooLarge, errors.New("this Skill document is too large to preview"))
			return
		}
		detail.Content, detail.Description = string(content), skill.Description
	}
	writeJSON(w, http.StatusOK, detail)
}
