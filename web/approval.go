package web

// Approval modes that stay chosen (docs/assistant-mode-p0.md, "审批模式、完成
// 通知与实时性"). A conversation's mode used to live on its Policy alone: an
// idle eviction (15 minutes) or a restart rebuilt it at the default, so a user
// who picked Full Access found Approve for Me again. Now:
//
//   - every mode set on a conversation is appended to its transcript as a meta
//     record, and a rebuilt conversation starts from the last one;
//   - the mode the user last chose in any conversation of a Studio Agent is
//     that Agent's default for them: a new conversation, or one that never
//     chose, starts from it;
//   - a mode the user chooses in the assistant conversation is synced at that
//     moment to every conversation of the Agent they own: the loaded ones
//     switch at once, the others when they load (the newer of their own last
//     choice and the sync wins).
//
// Background executions (schedules, workflows, sentinels) keep the modes their
// definitions set, and a group room keeps reviewing everything: neither takes
// part.

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/yosukeno/pogo/identity"
	"github.com/yosukeno/pogo/session"
)

// agentApproval is one user's approval memory for one Agent.
type agentApproval struct {
	// Default is the mode the user last chose in any conversation of the Agent.
	Default string `json:"default,omitempty"`
	// Sync and SyncAt are the last mode chosen in the assistant conversation and
	// when: every conversation that existed then follows it until it chooses
	// again.
	Sync   string `json:"sync,omitempty"`
	SyncAt int64  `json:"sync_at,omitempty"`
	// View is where the user last chose to work with the Agent: "assistant"
	// or "session" (handleAssistantView). It is not an approval mode; it is
	// kept here because it is the same kind of thing, one user's standing
	// choice for one Agent, in the same file.
	View string `json:"view,omitempty"`
}

type approvalFile struct {
	Version int                      `json:"version"`
	Agents  map[string]agentApproval `json:"agents"`
}

func (m *Manager) approvalPath(owner *identity.Scope) string {
	return filepath.Join(m.assistantDir(owner), "approval-modes.json")
}

// loadApprovalLocked reads the owner's file once and keeps it: this server is
// its only writer. Callers hold m.assistant.approvalMu.
func (m *Manager) loadApprovalLocked(owner *identity.Scope) *approvalFile {
	p := m.approvalPath(owner)
	if v, ok := m.assistant.approval.Load(p); ok {
		return v.(*approvalFile)
	}
	f := &approvalFile{Version: 1, Agents: map[string]agentApproval{}}
	if raw, err := os.ReadFile(p); err == nil {
		var read approvalFile
		if json.Unmarshal(raw, &read) == nil && read.Agents != nil {
			f.Agents = read.Agents
		}
	}
	m.assistant.approval.Store(p, f)
	return f
}

// agentApprovalOf is the user's approval memory for the Agent.
func (m *Manager) agentApprovalOf(owner *identity.Scope, agentID string) agentApproval {
	m.assistant.approvalMu.Lock()
	defer m.assistant.approvalMu.Unlock()
	return m.loadApprovalLocked(owner).Agents[agentID]
}

// rememberApproval records a mode the user chose for the Agent: always as its
// default, and as the sync when it was chosen in the assistant conversation.
func (m *Manager) rememberApproval(owner *identity.Scope, agentID string, mode Mode, sync bool, at int64) error {
	m.assistant.approvalMu.Lock()
	defer m.assistant.approvalMu.Unlock()
	f := m.loadApprovalLocked(owner)
	rec := f.Agents[agentID]
	rec.Default = string(mode)
	if sync {
		rec.Sync, rec.SyncAt = string(mode), at
	}
	f.Agents[agentID] = rec
	return m.saveApprovalLocked(owner, f)
}

// saveApprovalLocked writes the owner's file. Callers hold m.assistant.approvalMu.
func (m *Manager) saveApprovalLocked(owner *identity.Scope, f *approvalFile) error {
	p := m.approvalPath(owner)
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return err
	}
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}

// The two ways to work with a managed Agent (docs/assistant-mode-p0.md): its
// assistant conversation, or its conversations one by one.
const (
	agentViewAssistant = "assistant"
	agentViewSession   = "session"
)

// rememberView records where the user chose to work with the Agent.
func (m *Manager) rememberView(owner *identity.Scope, agentID, view string) error {
	m.assistant.approvalMu.Lock()
	defer m.assistant.approvalMu.Unlock()
	f := m.loadApprovalLocked(owner)
	rec := f.Agents[agentID]
	if rec.View == view {
		return nil
	}
	rec.View = view
	f.Agents[agentID] = rec
	return m.saveApprovalLocked(owner, f)
}

// handleAssistantView records which of the two the user switched to. The
// Agent's page opens there the next time its address names no conversation,
// on any device: the assistant used to be where every visit began, so someone
// who works in the conversations switched over each time. With nothing on
// record the assistant is still where a visit begins.
func (s *Server) handleAssistantView(w http.ResponseWriter, r *http.Request) {
	a, ok := s.studioApp(w, r)
	if !ok {
		return
	}
	var q struct {
		View string `json:"view"`
	}
	if err := decodeBody(r, &q); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if q.View != agentViewAssistant && q.View != agentViewSession {
		writeErr(w, http.StatusBadRequest, errors.New("view must be assistant or session"))
		return
	}
	if err := s.mgr.rememberView(s.assistantOwner(r), a.ID, q.View); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"view": q.View})
}

// handleApprovalDefault records the mode the user picked on a draft — a
// conversation of the Agent that does not exist yet — as the Agent's default
// for them. A mode chosen in a conversation gets there through ChoosePolicy;
// a draft has no conversation to choose it in, and a choice kept only by the
// page was lost when the page was left before the first message: the next
// draft, on any device, opened on the old mode again.
//
// It only moves the default. Existing conversations keep their own modes;
// switching all of them at once is what choosing in the assistant
// conversation does.
func (s *Server) handleApprovalDefault(w http.ResponseWriter, r *http.Request) {
	a, ok := s.studioApp(w, r)
	if !ok {
		return
	}
	var q struct {
		Mode string `json:"mode"`
	}
	if err := decodeBody(r, &q); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	mode, ok := ParseMode(q.Mode)
	if !ok || mode == ModePlan {
		writeErr(w, http.StatusBadRequest, errors.New("mode must be strict, standard or auto; plan mode is chosen in a conversation"))
		return
	}
	if err := s.mgr.rememberApproval(s.assistantOwner(r), a.ID, mode, false, time.Now().UnixMilli()); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"approval_mode": string(mode)})
}

// restoredApprovalMode is the mode a conversation starts from when it is
// built: the assistant's sync when it is newer than the conversation's own
// last choice and the conversation already existed then; else that choice;
// else, for a conversation that never chose, the Agent's default. ok is false
// when there is nothing to restore (the built-in default stands).
func (m *Manager) restoredApprovalMode(store *session.Store, owner *identity.Scope, agentID string, background bool) (Mode, bool) {
	own, ownAt := store.LastApprovalMode()
	if background || agentID == "" {
		return ParseMode(own)
	}
	rec := m.agentApprovalOf(owner, agentID)
	if rec.Sync != "" && rec.SyncAt > ownAt && rec.SyncAt >= store.CreatedAt() {
		if mode, ok := ParseMode(rec.Sync); ok {
			return mode, true
		}
	}
	if own != "" {
		return ParseMode(own)
	}
	return ParseMode(rec.Default)
}

// backgroundExecution reports a conversation the host runs for a schedule, a
// workflow or a sentinel: its definition sets its approval mode.
func (s *Session) backgroundExecution() bool {
	meta := s.store.Meta()
	return meta != nil && (meta.BackgroundTask != nil || meta.Sentinel != nil || meta.AgentWorkflow != nil)
}

func (s *Session) router() bool {
	return s.assistant != nil && s.assistant.Role == assistantRoleRouter
}

// persistApprovalMode appends the mode to the transcript. A turn-limited Full
// Access lapses by itself and is not a standing choice; nothing is written for
// it.
func (s *Session) persistApprovalMode(mode Mode, turns int) {
	if turns > 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closing || s.compacting || s.store == nil {
		return
	}
	if err := s.store.AppendMeta(&session.Meta{ApprovalMode: string(mode)}); err != nil {
		s.hub.Publish(Event{Type: EvError, Error: "the approval mode was set but not saved: " + err.Error()})
	}
}

// ChoosePolicy is a mode the user picked in this conversation (the control
// API's set_policy). Besides setting it, it becomes the Agent's default for
// the user, and, picked in the assistant conversation, it is synced to every
// conversation of the Agent they own.
func (s *Session) ChoosePolicy(mode Mode, turns int) PolicyState {
	state := s.SetPolicy(mode, turns)
	// Plan mode belongs to this conversation's current task: it is never the
	// Agent's default for new conversations, nor synced to others.
	if mode == ModePlan || s.mgr == nil || s.studioID == "" || turns > 0 || s.backgroundExecution() || (s.owner != nil && s.owner.IsRoom()) {
		return state
	}
	router := s.router()
	if err := s.mgr.rememberApproval(s.owner, s.studioID, mode, router, time.Now().UnixMilli()); err != nil {
		s.hub.Publish(Event{Type: EvError, Error: "the approval mode was set but not remembered: " + err.Error()})
	}
	if router {
		s.mgr.syncApprovalMode(s.owner, s.studioID, mode, s.ID)
	}
	return state
}

// syncApprovalMode switches the loaded conversations of the Agent the owner
// has to the mode; the others pick the sync up when they load.
func (m *Manager) syncApprovalMode(owner *identity.Scope, agentID string, mode Mode, except string) {
	key := sessionResultOwnerKey(owner)
	m.mu.Lock()
	var targets []*Session
	for id, s := range m.sessions {
		if id == except || s.studioID != agentID || s.router() || sessionResultOwnerKey(s.owner) != key {
			continue
		}
		targets = append(targets, s)
	}
	m.mu.Unlock()
	for _, s := range targets {
		if s.backgroundExecution() || (s.owner != nil && s.owner.IsRoom()) {
			continue
		}
		s.setPolicyBy(mode, 0, "assistant")
	}
}
