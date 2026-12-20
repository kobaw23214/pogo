package web

import (
	"fmt"
	"net/http"

	"github.com/yosukeno/pogo/prefs"
)

func (m *Manager) assistantMaxRunning() int {
	return int(m.assistant.maxRunning.Load())
}

// Serialize the change with starts in both assistant modes. Lowering the
// limit never stops existing conversations. Raising it wakes each queue
// immediately, including queues with no completion event due soon.
func (m *Manager) setAssistantMaxRunning(n int) {
	if n == 0 {
		n = prefs.DefaultAssistantMaxRunning
	}
	m.assistant.create.Lock()
	defer m.assistant.create.Unlock()
	if old := m.assistant.maxRunning.Swap(int64(n)); old >= int64(n) {
		return
	}
	m.assistant.watchers.Range(func(_, value any) bool {
		select {
		case value.(chan struct{}) <- struct{}{}:
		default:
		}
		return true
	})
}

type assistantSettingsView struct {
	MaxRunning        int `json:"max_running"`
	DefaultMaxRunning int `json:"default_max_running"`
	MaxAllowed        int `json:"max_allowed"`
}

func (s *Server) handleGetAssistantSettings(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, assistantSettingsView{
		MaxRunning:        s.mgr.assistantMaxRunning(),
		DefaultMaxRunning: prefs.DefaultAssistantMaxRunning,
		MaxAllowed:        prefs.AssistantMaxRunningBound,
	})
}

func (s *Server) handlePutAssistantSettings(w http.ResponseWriter, r *http.Request) {
	var body struct {
		MaxRunning int `json:"max_running"`
	}
	if err := decodeBody(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if body.MaxRunning < 1 || body.MaxRunning > prefs.AssistantMaxRunningBound {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("max_running must be 1..%d", prefs.AssistantMaxRunningBound))
		return
	}
	s.prefsMu.Lock()
	defer s.prefsMu.Unlock()
	p, err := prefs.Load(s.prefsPath())
	if err != nil {
		writeErr(w, http.StatusConflict, fmt.Errorf("cannot update assistant settings: %w", err))
		return
	}
	p.AssistantMaxRunning = body.MaxRunning
	if err := prefs.Save(s.prefsPath(), p); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	s.mgr.setAssistantMaxRunning(p.AssistantMaxRunning)
	s.handleGetAssistantSettings(w, r)
}
