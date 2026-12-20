package web

// The settings memory manager works without creating a chat. Its scopes are
// resolved from authenticated identity and trusted configuration; a client can
// select a catalog ID, never a filesystem root or another owner's workspace.
import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/yosukeno/pogo/memory"
	"github.com/yosukeno/pogo/tools"
)

type managedMemoryScope struct {
	ID        string        `json:"id"`
	Scope     string        `json:"scope"`
	AgentID   string        `json:"agent_id,omitempty"`
	Label     string        `json:"label,omitempty"`
	Directory string        `json:"directory"`
	Notes     []memory.Note `json:"notes"`
	Writable  bool          `json:"writable"`
}

type managedMemoryCatalog struct {
	Scopes               []managedMemoryScope `json:"scopes"`
	AutoGenerate         bool                 `json:"auto_generate"`
	AutoGenerateEditable bool                 `json:"auto_generate_editable"`
	// Consolidate is the automatic memory consolidation (memory_consolidate.go).
	Consolidate bool `json:"consolidate"`
}

func (s *Server) memoryManagementRoutes() {
	s.mux.HandleFunc("GET /api/memory/catalog", s.handleMemoryCatalog)
	s.mux.HandleFunc("PUT /api/memory/notes", s.handleManagedMemoryNote)
	s.mux.HandleFunc("DELETE /api/memory/notes", s.handleManagedMemoryNote)
	// The 记忆与偏好 page (memory_settings.go).
	s.mux.HandleFunc("GET /api/memory/overview", s.handleMemoryOverview)
	s.mux.HandleFunc("PUT /api/memory/paused", s.handlePutMemoryPaused)
	s.mux.HandleFunc("PUT /api/memory/global", s.handlePutMemoryGlobal)
	s.mux.HandleFunc("DELETE /api/memory/preferences", s.handleMemoryPreferenceDelete)
	s.mux.HandleFunc("POST /api/memory/clear", s.handleMemoryClear)
}

func (s *Server) managedMemoryScopes(w http.ResponseWriter, r *http.Request) ([]managedMemoryScope, bool) {
	w.Header().Set("Cache-Control", "no-store")
	owner, scoped := s.ownerScope(r)
	if s.multiuser() && (!scoped || !owner.Valid()) {
		writeErr(w, http.StatusUnauthorized, errors.New("authentication is required to manage memory"))
		return nil, false
	}
	base := s.mgr.Cwd()
	if scoped {
		base = s.mgr.UserRoot(owner)
	}
	result := []managedMemoryScope{}
	seen := map[string]bool{}
	add := func(id, kind, aid, label, root string) {
		if seen[root] {
			return
		}
		seen[root] = true
		result = append(result, managedMemoryScope{ID: id, Scope: kind, AgentID: aid, Label: label, Directory: root, Notes: []memory.Note{}, Writable: true})
	}
	if scoped {
		// Owned sessions use this root instead of the host's configured memory.
		// Resolve also rejects a memory-directory symlink into another user.
		if root, err := tools.Resolve(base, memory.ProjectDir(base)); err == nil {
			add("user", memory.ScopeUser, "", "", root)
		}
	} else if store := s.mgr.cfg.Memory; store != nil {
		userDir, _ := memory.UserDir()
		for _, root := range store.Roots() {
			kind := memory.ScopeProject
			if memorySamePath(root, userDir) {
				kind = memory.ScopeUser
			}
			id := kind
			for _, previous := range result {
				if previous.ID == id {
					hash := sha256.Sum256([]byte(root))
					id += ":" + hex.EncodeToString(hash[:8])
					break
				}
			}
			add(id, kind, "", "", root)
		}
	}

	// The caller's Agents are available before their first chat (memoryAgents).
	// An unpublished Agent previously used here remains manageable while the
	// definition exists and this owner's directory holds notes. Deleted and
	// unknown Agents never appear, even if startup could not back them up.
	agents := map[string]string{}
	for _, definition := range s.memoryAgents(r) {
		if validAgentDirName(definition.ID) {
			agents[definition.ID] = definition.Name
		}
	}
	if root, err := tools.Resolve(base, "agents"); err == nil {
		if entries, err := os.ReadDir(root); err == nil {
			for _, entry := range entries {
				if entry.IsDir() && validAgentDirName(entry.Name()) {
					if _, known := agents[entry.Name()]; !known {
						if a, exists := s.mgr.studio.get(entry.Name()); exists {
							if dir, err := tools.Resolve(base, memory.ProjectDir(filepath.Join(base, "agents", entry.Name()))); err == nil && memoryDirHolds(dir) {
								agents[entry.Name()] = a.Name
							}
						}
					}
				}
			}
		}
	}
	ids := make([]string, 0, len(agents))
	for id := range agents {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		root, err := tools.Resolve(base, memory.ProjectDir(filepath.Join(base, "agents", id)))
		if err == nil && tools.RealAt(base, root) {
			add("agent:"+id, memory.ScopeAgent, id, agents[id], root)
		}
	}
	return result, true
}

// memoryAgents is whose memory the caller's memory page lists by name.
//
// With accounts it is the caller's own Agents (the operators' older ones too
// for an administrator; a draft is the administrators' to see, as it always
// was), and the published Agents of other accounts that a conversation of the
// caller's is with: those were reached by their link, so the caller holds
// their id and may read their name already. It is never every Agent on the
// server. That is what this was, and it gave each account the id and the name
// of every other account's published Agents — an administrator their drafts
// too — when a published Agent is to be "in nobody else's list"
// (studio_owners.go) and its id is the link that opens it.
//
// Without accounts every Agent is the operator's, as before.
func (s *Server) memoryAgents(r *http.Request) []studioAgent {
	admin := s.adminRequest(r)
	viewer, scoped := s.ownerScope(r)
	if !scoped {
		return s.mgr.studio.list(admin)
	}
	out := []studioAgent{}
	listed := map[string]bool{}
	for _, a := range s.mgr.studio.listOwned(viewer, admin) {
		if admin || a.Status == "ready" {
			listed[a.ID] = true
			out = append(out, a)
		}
	}
	for _, ref := range s.mgr.studio.ownerConversations(&viewer) {
		if listed[ref.AgentID] || s.mgr.studio.isSuper(ref.AgentID) {
			continue
		}
		listed[ref.AgentID] = true
		if a, ok := s.mgr.studio.get(ref.AgentID); ok && a.Status == "ready" {
			out = append(out, a)
		}
	}
	return out
}

// memoryDirHolds reports whether a memory directory holds anything a person
// or a session left there: any entry that is not hidden (kept versions of
// deleted notes are, and are not reachable without their note).
func memoryDirHolds(dir string) bool {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), ".") {
			return true
		}
	}
	return false
}

func memorySamePath(a, b string) bool {
	if b == "" {
		return false
	}
	a, _ = filepath.Abs(a)
	b, _ = filepath.Abs(b)
	return filepath.Clean(a) == filepath.Clean(b)
}

func (s *Server) handleMemoryCatalog(w http.ResponseWriter, r *http.Request) {
	scopes, ok := s.managedMemoryScopes(w, r)
	if !ok {
		return
	}
	for i := range scopes {
		unlock := memory.LockNoteRoot(scopes[i].Directory)
		notes, err := memory.ListNotes(scopes[i].Directory)
		unlock()
		if err != nil {
			writeMemoryError(w, err)
			return
		}
		sort.SliceStable(notes, func(i, j int) bool {
			if !notes[i].Modified.Equal(notes[j].Modified) {
				return notes[i].Modified.After(notes[j].Modified)
			}
			return notes[i].Path < notes[j].Path
		})
		scopes[i].Notes = notes
	}
	writeJSON(w, http.StatusOK, managedMemoryCatalog{Scopes: scopes, AutoGenerate: s.mgr.MemoryAutoEnabled(), AutoGenerateEditable: s.adminRequest(r),
		Consolidate: s.mgr.MemoryConsolidateEnabled()})
}

func (s *Server) handleManagedMemoryNote(w http.ResponseWriter, r *http.Request) {
	scopes, ok := s.managedMemoryScopes(w, r)
	if !ok {
		return
	}
	var root string
	var agentID string
	for _, candidate := range scopes {
		if candidate.ID == r.URL.Query().Get("scope_id") && candidate.Writable {
			root = candidate.Directory
			agentID = candidate.AgentID
			break
		}
	}
	if root == "" {
		writeErr(w, http.StatusNotFound, errors.New("memory scope not found"))
		return
	}
	unlock := memory.LockNoteRoot(root)
	defer unlock()
	if agentID != "" {
		if _, exists := s.mgr.studio.get(agentID); !exists {
			writeErr(w, http.StatusNotFound, ErrNotFound)
			return
		}
	}
	switch r.Method {
	case http.MethodPut:
		var input struct {
			Path             string          `json:"path"`
			Type             memory.NoteType `json:"type"`
			Description      *string         `json:"description,omitempty"`
			Content          string          `json:"content"`
			ExpectedModified *string         `json:"expected_modified,omitempty"`
			CreateOnly       bool            `json:"create_only,omitempty"`
		}
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, memory.MaxManagedNoteBytes+16<<10))
		decoder.DisallowUnknownFields()
		var extra any
		if decoder.Decode(&input) != nil || decoder.Decode(&extra) != io.EOF {
			writeErr(w, http.StatusBadRequest, errors.New("invalid memory note request"))
			return
		}
		path := strings.TrimSpace(input.Path)
		if !managedMemoryVersionMatches(w, root, path, input.ExpectedModified, input.CreateOnly) {
			return
		}
		next := memory.Note{Path: path, Type: input.Type, Content: input.Content, Origin: "manual"}
		if input.Description != nil {
			// Sent means meant, an empty summary included.
			next.Description, next.ExactDescription = *input.Description, true
		}
		note, err := memory.SaveNoteWithinBudget(root, next, true)
		if err != nil {
			writeMemoryError(w, err)
			return
		}
		// Saved by a person on the memory page: reviewed.
		s.mgr.markReviewed(root, note)
		writeJSON(w, http.StatusOK, note)
	case http.MethodDelete:
		query := r.URL.Query()
		var expected *string
		if query.Has("expected_modified") {
			value := query.Get("expected_modified")
			expected = &value
		}
		if !managedMemoryVersionMatches(w, root, query.Get("path"), expected, false) {
			return
		}
		if err := memory.DeleteNote(root, query.Get("path")); err != nil {
			writeMemoryError(w, err)
			return
		}
		s.mgr.forgetReviewed(root, query.Get("path"))
		writeJSON(w, http.StatusOK, map[string]bool{"deleted": true})
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

// Called with the root lock held, so another managed or automatic write cannot
// replace a note between its version check and mutation. Optional preconditions
// preserve compatibility for existing callers of this new management API.
func managedMemoryVersionMatches(w http.ResponseWriter, root, path string, expected *string, createOnly bool) bool {
	if expected == nil && !createOnly {
		return true
	}
	var expectedTime time.Time
	if expected != nil {
		var err error
		expectedTime, err = time.Parse(time.RFC3339Nano, *expected)
		if err != nil {
			writeErr(w, http.StatusBadRequest, errors.New("invalid memory note version"))
			return false
		}
	}
	current, err := memory.ReadNote(root, path)
	if err != nil && !errors.Is(err, memory.ErrNoteNotFound) {
		writeMemoryError(w, err)
		return false
	}
	exists := err == nil
	if createOnly && exists || expected != nil && (!exists || current.Modified.UTC().Format(time.RFC3339Nano) != expectedTime.UTC().Format(time.RFC3339Nano)) {
		writeErr(w, http.StatusConflict, errors.New("memory note changed"))
		return false
	}
	return true
}
