package web

import (
	"errors"
	"net/http"
	"time"

	"github.com/yosukeno/pogo/agent"
)

// The context panel's data (GET /api/sessions/{sid}/context): how the next
// request divides into the conversation, the system prompt, each kind of
// declaration, Skills and memory, and how far it is from compaction
// (agent.ContextBreakdown has the definitions).
//
// It is computed from the conversation's own history, which a run, a
// compaction or a queued start holds; so it is computed only while none
// does. Asked during a run, the last breakdown is returned marked stale (the
// panel keeps showing it and asks again after run_end); with none yet, 409.

// ContextUsage is the breakdown with the session's model and the moment it
// describes.
type ContextUsage struct {
	agent.ContextBreakdown
	Model string    `json:"model,omitempty"`
	At    time.Time `json:"at"`
	// Stale: a run holds the conversation; this is the breakdown from before.
	Stale bool `json:"stale,omitempty"`
}

// ContextUsage is the breakdown of the session's next request.
func (s *Session) ContextUsage() (ContextUsage, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.active != nil || s.compacting || s.inboxStarting != "" {
		if s.lastContextUsage == nil {
			return ContextUsage{}, ErrRunActive
		}
		c := *s.lastContextUsage
		c.Stale = true
		return c, nil
	}
	if err := s.refreshMemoryPromptLocked(); err != nil {
		return ContextUsage{}, err
	}
	working := int64(agent.WorkingWindow(s.cfg.ContextWindow, s.cfg.WorkingWindow))
	c := ContextUsage{
		ContextBreakdown: s.agent.ContextBreakdown(int64(s.cfg.ContextWindow), working),
		Model:            s.cfg.Model, At: time.Now().UTC(),
	}
	s.lastContextUsage = &c
	return c, nil
}

func (s *Server) handleSessionContext(w http.ResponseWriter, r *http.Request) {
	sess, ok := s.session(w, r)
	if !ok {
		return
	}
	c, err := sess.ContextUsage()
	if errors.Is(err, ErrRunActive) {
		writeErr(w, http.StatusConflict, errors.New("the conversation is busy; ask again when the run ends"))
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, c)
}
