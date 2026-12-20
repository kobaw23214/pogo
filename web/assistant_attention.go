package web

import (
	"net/http"
	"os"
	"sort"
	"strings"

	"github.com/yosukeno/pogo/identity"
)

// What waits on the user across their assistants (docs/assistant-mode-p0.md).
// Include live decisions and conversations the user can resume after a stop at
// confirmation. The latter have no outstanding gate or question to count.

type attentionItem struct {
	WorkflowActions []assistantWorkflowAction `json:"workflow_actions,omitempty"`
	AgentID         string                    `json:"agent_id"`
	AgentName       string                    `json:"agent_name"`
	WorkID          string                    `json:"work_id"`
	Title           string                    `json:"title"`
	SessionID       string                    `json:"worker_session_id"`
	Reason          string                    `json:"reason"` // approval | question | workflow | unconfirmed
	GateIDs         []string                  `json:"gate_ids,omitempty"`
	QuestionIDs     []string                  `json:"question_ids,omitempty"`
	RunID           string                    `json:"run_id,omitempty"`
	// Detail is one line for a notification: the first question, or the
	// report's summary, clipped.
	Detail string `json:"detail,omitempty"`
	Since  string `json:"since,omitempty"`
}

// assistantAttention lists what waits on the owner across the Agents they use
// in assistant mode, newest first. It reads each ledger and the live state of
// open items. Only workflows with a live confirmation need their source receipt.
func (m *Manager) assistantAttention(owner *identity.Scope) ([]attentionItem, error) {
	entries, err := os.ReadDir(m.assistantDir(owner))
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []attentionItem
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".json") {
			continue
		}
		agentID := strings.TrimSuffix(name, ".json")
		if !validAgentDirName(agentID) {
			continue
		}
		a, ok := m.studio.get(agentID)
		if !ok || a.Status != "ready" {
			continue
		}
		m.assistant.mu.Lock()
		l, err := m.loadLedgerLocked(owner, agentID)
		m.assistant.mu.Unlock()
		if err != nil {
			return nil, err
		}
		items := make([]workStatus, 0, len(l.Items))
		for _, it := range l.Items {
			items = append(items, m.workStatus(it, false))
		}
		items, err = m.assistantWorkflowActions(owner, a, items, false, l.Archived > 0)
		if err != nil {
			return nil, err
		}
		for _, it := range items {
			if at, waiting := attentionForWorkStatus(it); waiting {
				at.AgentID, at.AgentName = a.ID, a.Name
				out = append(out, at)
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return unixMilliOf(out[i].Since) > unixMilliOf(out[j].Since) })
	return out, nil
}

// workAttention reports whether an open item waits on the user, and on what.
// Callers hold no lock.
func (m *Manager) workAttention(it workItem) (attentionItem, bool) {
	return attentionForWorkStatus(m.workStatus(it, false))
}

func attentionForWorkStatus(st workStatus) (attentionItem, bool) {
	at := attentionItem{WorkID: st.ID, Title: st.Title, SessionID: st.WorkerSessionID, Since: st.UpdatedAt, WorkflowActions: st.WorkflowActions}
	if st.State != "waiting_human" {
		switch {
		case len(st.WorkflowActions) > 0:
			at.Reason = "workflow"
		case st.State == "idle" && st.EndReason == endUnconfirmed:
			at.Reason = endUnconfirmed
		default:
			return attentionItem{}, false
		}
		return at, true
	}
	for _, g := range st.Gates {
		at.GateIDs = append(at.GateIDs, g.GateID)
	}
	for _, q := range st.Questions {
		if q.Async {
			continue
		}
		at.QuestionIDs = append(at.QuestionIDs, q.RequestID)
		if at.Detail == "" && len(q.Questions) > 0 {
			at.Detail = clipText(oneLine(q.Questions[0].Question), 140)
		}
	}
	at.Reason = "approval"
	if len(at.GateIDs) == 0 {
		at.Reason = "question"
	}
	return at, true
}

// handleAssistantAttention answers GET /api/assistant/attention.
func (s *Server) handleAssistantAttention(w http.ResponseWriter, r *http.Request) {
	items, err := s.mgr.assistantAttention(s.assistantOwner(r))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	if items == nil {
		items = []attentionItem{}
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}
