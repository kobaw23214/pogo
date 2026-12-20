package web

// What a person gets of memory (docs/memory-consolidation.md, "第二步"): one
// switch of their own, the preferences they stated, and a way to clear what an
// Agent kept. The notes are the Agent's; the page can read them through the
// owner-scoped catalog. The notes manager stays for administrator troubleshooting.
//
//   - The switch pauses memory for its owner: sessions built while it is off
//     get no memory listing (so they neither read nor are asked to write
//     notes), nothing is distilled when they end, and the schedule passes the
//     owner's Agents by. Preferences keep applying: they are the user's own
//     words, not something an Agent gathered.
//   - Clearing removes everything in one memory directory but the preferences
//     in force, the kept versions included, and what the host recorded about
//     those notes. Conversations a consolidation already read are not read
//     again, so what was cleared does not come back from them.
//   - A second switch, off by default, lets the owner's conversations read
//     each other's memory (memory_fence.go). Off, each reads only its own: an
//     Agent's conversation its Agent's notes, a conversation without an Agent
//     the account's. On, an Agent's listing carries the others' after its own,
//     and they can be read, never changed. It applies from the next run.

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/yosukeno/pogo/identity"
	"github.com/yosukeno/pogo/memory"
)

type memorySettings struct {
	Version int  `json:"version"`
	Paused  bool `json:"paused,omitempty"`
	// ReadGlobal lets the owner's conversations read each other's memory
	// (memory_fence.go). Off when absent: each reads only its own.
	ReadGlobal bool `json:"read_global,omitempty"`
}

var errMemoryPaused = errors.New("memory is turned off for this user")

// memorySettingsPath is owner-private, beside the assistant's records.
func (m *Manager) memorySettingsPath(owner *identity.Scope) string {
	return filepath.Join(m.assistantDir(owner), "memory-settings.json")
}

// memorySettingsFor is the owner's memory settings. Read once, then kept:
// this server is the file's only writer.
func (m *Manager) memorySettingsFor(owner *identity.Scope) memorySettings {
	p := m.memorySettingsPath(owner)
	if v, ok := m.consolidation.paused.Load(p); ok {
		return v.(memorySettings)
	}
	var st memorySettings
	if raw, err := os.ReadFile(p); err == nil {
		_ = json.Unmarshal(raw, &st)
	}
	m.consolidation.paused.Store(p, st)
	return st
}

// MemoryPaused reports whether the owner turned their memory off.
func (m *Manager) MemoryPaused(owner *identity.Scope) bool {
	return m.memorySettingsFor(owner).Paused
}

// MemoryReadGlobal reports whether the owner lets their conversations read
// each other's memory (memory_fence.go).
func (m *Manager) MemoryReadGlobal(owner *identity.Scope) bool {
	return m.memorySettingsFor(owner).ReadGlobal
}

func (m *Manager) setMemoryPaused(owner *identity.Scope, paused bool) error {
	return m.updateMemorySettings(owner, func(st *memorySettings) { st.Paused = paused })
}

func (m *Manager) setMemoryReadGlobal(owner *identity.Scope, on bool) error {
	return m.updateMemorySettings(owner, func(st *memorySettings) { st.ReadGlobal = on })
}

// updateMemorySettings changes one setting and keeps the others: the file is
// read again under the lock, so two switches changed at once both stay.
func (m *Manager) updateMemorySettings(owner *identity.Scope, change func(*memorySettings)) error {
	p := m.memorySettingsPath(owner)
	m.consolidation.file.Lock()
	defer m.consolidation.file.Unlock()
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	var st memorySettings
	if raw, err := os.ReadFile(p); err == nil {
		_ = json.Unmarshal(raw, &st)
	}
	change(&st)
	st.Version = 1
	raw, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, p); err != nil {
		return err
	}
	m.consolidation.paused.Store(p, st)
	return nil
}

// activePrefs are an Agent's preferences in force: recorded by the host and
// with their notes as saved.
func (m *Manager) activePrefs(owner *identity.Scope, agentID, dir string) []assistantPrefRecord {
	m.assistant.mu.Lock()
	f, err := m.loadPrefsLocked(owner, agentID)
	m.assistant.mu.Unlock()
	if err != nil {
		return nil
	}
	active, _ := verifiedPrefs(f.Prefs, dir)
	return active
}

type memoryOverviewPref struct {
	ID      string `json:"id"`
	Title   string `json:"title"`
	Text    string `json:"text"`
	Quote   string `json:"quote"`
	SavedAt string `json:"saved_at"`
}

// memoryOverviewScope summarizes how much a memory holds and when it last
// changed. Notes are read separately through the owner-scoped catalog. The
// preferences are the user's own and are shown whole.
type memoryOverviewScope struct {
	ID       string               `json:"id"`
	Scope    string               `json:"scope"`
	AgentID  string               `json:"agent_id,omitempty"`
	Label    string               `json:"label,omitempty"`
	Notes    int                  `json:"notes"`
	Modified string               `json:"modified,omitempty"`
	Prefs    []memoryOverviewPref `json:"prefs"`
}

// handleMemoryOverview answers GET /api/memory/overview.
func (s *Server) handleMemoryOverview(w http.ResponseWriter, r *http.Request) {
	scopes, ok := s.managedMemoryScopes(w, r)
	if !ok {
		return
	}
	owner := s.assistantOwner(r)
	out := make([]memoryOverviewScope, 0, len(scopes))
	for _, sc := range scopes {
		row := memoryOverviewScope{ID: sc.ID, Scope: sc.Scope, AgentID: sc.AgentID, Label: sc.Label, Prefs: []memoryOverviewPref{}}
		keep := map[string]bool{}
		if sc.Scope == memory.ScopeAgent {
			for _, p := range s.mgr.activePrefs(owner, sc.AgentID, sc.Directory) {
				keep[prefNotePath(p.ID)] = true
				row.Prefs = append(row.Prefs, memoryOverviewPref{ID: p.ID, Title: p.Title, Text: p.Text, Quote: p.Quote, SavedAt: p.SavedAt})
			}
		}
		unlock := memory.LockNoteRoot(sc.Directory)
		notes, err := memory.ListNotes(sc.Directory)
		unlock()
		if err != nil {
			writeMemoryError(w, err)
			return
		}
		var latest time.Time
		for _, n := range notes {
			if keep[n.Path] {
				continue
			}
			row.Notes++
			if n.Modified.After(latest) {
				latest = n.Modified
			}
		}
		if !latest.IsZero() {
			row.Modified = latest.UTC().Format(time.RFC3339)
		}
		out = append(out, row)
	}
	writeJSON(w, http.StatusOK, map[string]any{"paused": s.mgr.MemoryPaused(owner), "read_global": s.mgr.MemoryReadGlobal(owner), "inspect": s.adminRequest(r), "scopes": out})
}

// handlePutMemoryPaused answers PUT /api/memory/paused: the owner's switch.
func (s *Server) handlePutMemoryPaused(w http.ResponseWriter, r *http.Request) {
	if scope, scoped := s.ownerScope(r); s.multiuser() && (!scoped || !scope.Valid()) {
		writeErr(w, http.StatusUnauthorized, errors.New("authentication is required to change memory"))
		return
	}
	var body struct {
		Paused *bool `json:"paused"`
	}
	if err := decodeBody(r, &body); err != nil || body.Paused == nil {
		writeErr(w, http.StatusBadRequest, errors.New(`the body is {"paused": true|false}`))
		return
	}
	owner := s.assistantOwner(r)
	if err := s.mgr.setMemoryPaused(owner, *body.Paused); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"paused": s.mgr.MemoryPaused(owner)})
}

// handlePutMemoryGlobal answers PUT /api/memory/global: whether the owner's
// conversations may read each other's memory (memory_fence.go).
func (s *Server) handlePutMemoryGlobal(w http.ResponseWriter, r *http.Request) {
	if scope, scoped := s.ownerScope(r); s.multiuser() && (!scoped || !scope.Valid()) {
		writeErr(w, http.StatusUnauthorized, errors.New("authentication is required to change memory"))
		return
	}
	var body struct {
		ReadGlobal *bool `json:"read_global"`
	}
	if err := decodeBody(r, &body); err != nil || body.ReadGlobal == nil {
		writeErr(w, http.StatusBadRequest, errors.New(`the body is {"read_global": true|false}`))
		return
	}
	owner := s.assistantOwner(r)
	if err := s.mgr.setMemoryReadGlobal(owner, *body.ReadGlobal); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"read_global": s.mgr.MemoryReadGlobal(owner)})
}

var prefIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,40}$`)

// handleMemoryPreferenceDelete answers DELETE
// /api/memory/preferences?scope_id=agent:<id>&id=<preference>.
func (s *Server) handleMemoryPreferenceDelete(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.memoryScope(w, r, true)
	if !ok {
		return
	}
	id := r.URL.Query().Get("id")
	if !prefIDPattern.MatchString(id) {
		writeErr(w, http.StatusBadRequest, errors.New("invalid preference id"))
		return
	}
	owner := s.assistantOwner(r)
	unlock := memory.LockNoteRoot(sc.Directory)
	found, err := s.mgr.deletePrefLocked(owner, sc.AgentID, sc.Directory, id)
	unlock()
	if err != nil {
		writeMemoryError(w, err)
		return
	}
	if !found {
		writeErr(w, http.StatusNotFound, errors.New("no such preference"))
		return
	}
	s.mgr.assistantEvent(owner, sc.AgentID, "preference_deleted", map[string]any{"id": id, "by": "page"})
	w.WriteHeader(http.StatusNoContent)
}

// handleMemoryClear answers POST /api/memory/clear?scope_id=.
func (s *Server) handleMemoryClear(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.memoryScope(w, r, false)
	if !ok {
		return
	}
	removed, err := s.mgr.clearMemory(s.assistantOwner(r), sc)
	if errors.Is(err, errConsolidationRunning) {
		writeErr(w, http.StatusConflict, err)
		return
	}
	if err != nil {
		writeMemoryError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]int{"removed": removed})
}

// clearMemory empties one memory directory but for an Agent's preferences in
// force, and forgets what the host recorded about the notes: their vouched-for
// summaries and the last consolidation's record, which quotes them. removed
// counts the notes; other files and kept versions go too. Refused while a
// consolidation of the Agent runs, which would write its findings back.
func (m *Manager) clearMemory(owner *identity.Scope, sc managedMemoryScope) (int, error) {
	if sc.Scope == memory.ScopeAgent {
		if p, err := m.consolidationPath(owner, sc.AgentID); err == nil {
			if _, busy := m.consolidation.running.Load(p); busy {
				return 0, errConsolidationRunning
			}
		}
	}
	unlock := memory.LockNoteRoot(sc.Directory)
	defer unlock()
	keep := map[string]bool{}
	if sc.Scope == memory.ScopeAgent {
		m.distillQueue(sc.Directory).generation.Add(1)
		for _, p := range m.activePrefs(owner, sc.AgentID, sc.Directory) {
			keep[prefNotePath(p.ID)] = true
		}
	}
	root, err := memory.OpenDir(sc.Directory)
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	defer root.Close()
	entries, err := memoryEntries(root)
	if err != nil {
		return 0, err
	}
	removed := 0
	for _, e := range entries {
		name := e.Name()
		if keep[name] {
			continue
		}
		// RemoveAll inside the root: a link is removed, never followed.
		if err := root.RemoveAll(name); err != nil {
			return removed, err
		}
		if !e.IsDir() && !strings.HasPrefix(name, ".") && memory.ValidNoteName(name) {
			removed++
		}
	}
	m.saveReviewed(sc.Directory, func(notes map[string]reviewedNote) {
		for path := range notes {
			if !keep[path] {
				delete(notes, path)
			}
		}
	})
	if sc.Scope == memory.ScopeAgent {
		_, _ = m.updateConsolidation(owner, sc.AgentID, func(st *memoryConsolidation) error {
			st.Proposal = nil
			return nil
		})
		m.assistantEvent(owner, sc.AgentID, "memory_cleared", map[string]any{"notes": removed})
	}
	return removed, nil
}
