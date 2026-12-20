package web

// Per-account Agents. Every account keeps its own Agents: the Agents page
// lists only the viewer's, and only the owner may change or delete one. A
// published Agent stays reachable by its link and in the rooms it serves —
// publishing is how an Agent is shared — but it is in nobody else's list.
//
// Ownership lives in its own file, agent-owners.json beside the registry, for
// the reason the templates do (see studioTemplates): agent-studio.json is
// decoded strictly, so a field an older binary does not know would stop it
// from starting after a rollback. An Agent with no entry predates per-account
// ownership; it stays the operators' — every account with the admin grant
// sees and manages it, as all of them did then. On a single-user deployment
// (no accounts) there is no owner to compare: the operator sees and manages
// every Agent, as before.

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"

	"github.com/yosukeno/pogo/identity"
)

type studioOwners struct {
	Version int                       `json:"version"`
	Owners  map[string]identity.Scope `json:"owners"`
}

// loadOwners reads agent-owners.json; a missing file means no Agent has an
// owner yet (all are the default admin's). A corrupt or future-version file
// fails closed, like the registry.
func (s *studioStore) loadOwners() error {
	if err := s.loadSupers(); err != nil {
		return err
	}
	s.owners = map[string]identity.Scope{}
	raw, err := os.ReadFile(s.ownersPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var f studioOwners
	if err := json.Unmarshal(raw, &f); err != nil {
		return fmt.Errorf("agent owners: %w", err)
	}
	if f.Version != 1 {
		return errors.New("agent owners: unsupported version")
	}
	for id, owner := range f.Owners {
		if !validID(id) || !owner.Valid() {
			return errors.New("agent owners: invalid entry")
		}
		s.owners[id] = owner
	}
	return nil
}

// saveOwnersLocked writes next atomically; the caller holds s.mu.
func (s *studioStore) saveOwnersLocked(next map[string]identity.Scope) error {
	if err := os.MkdirAll(filepath.Dir(s.ownersPath), 0700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(studioOwners{Version: 1, Owners: next}, "", "  ")
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(s.ownersPath), ".agent-owners-*.tmp")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if err = f.Chmod(0600); err == nil {
		_, err = f.Write(b)
	}
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp, s.ownersPath)
}

// ownerOf is the account that owns Agent id; false for an Agent from before
// per-account ownership, which belongs to the operators.
func (s *studioStore) ownerOf(id string) (identity.Scope, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	owner, ok := s.owners[id]
	return owner, ok
}

// listOwned is the Agents page for one account: its own Agents, plus the
// operators' older ones when it holds the admin grant — drafts included and
// instructions intact, since they are the viewer's to edit. The conversation
// count is the viewer's own conversations with each: another account's
// conversations with a published Agent are that account's, and how much
// others use an Agent is not this number.
func (s *studioStore) listOwned(viewer identity.Scope, operator bool) []studioAgent {
	s.mu.RLock()
	defer s.mu.RUnlock()
	counts := map[string]int{}
	for _, b := range s.data.Bindings {
		if b.Owner != nil && *b.Owner == viewer {
			counts[b.Agent.ID]++
		}
	}
	out := []studioAgent{}
	for id, a := range s.data.Agents {
		if _, super := s.supers[id]; super || a.Deleted {
			continue
		}
		if owner, ok := s.owners[id]; ok && owner != viewer || !ok && !operator {
			continue
		}
		a.ConversationCount = counts[a.ID]
		out = append(out, a)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].UpdatedAt == out[j].UpdatedAt {
			return out[i].ID < out[j].ID
		}
		return out[i].UpdatedAt > out[j].UpdatedAt
	})
	return out
}

// agentAuthorScope is the owner a new Agent gets: the requesting account on
// a multi-user deployment, none on a single-user one.
func (s *Server) agentAuthorScope(r *http.Request) *identity.Scope {
	if viewer, ok := s.ownerScope(r); ok {
		return &viewer
	}
	return nil
}

// ownsStudioAgent reports whether the request may change Agent id: its owner
// on a multi-user deployment, the operators for an Agent from before
// ownership, and the operator on a single-user deployment.
func (s *Server) ownsStudioAgent(r *http.Request, id string) bool {
	if viewer, ok := s.ownerScope(r); ok {
		if owner, owned := s.mgr.studio.ownerOf(id); owned {
			return owner == viewer
		}
	}
	return s.adminRequest(r)
}

// authorsStudioAgent reports whether the request may save or delete Agent id
// through the Agents routes: its owner (ownsStudioAgent), unless it is an
// account's own assistant. That definition is the host's — in no Agents list,
// its page no editor, made without tools, Skills or MCP servers
// (super_assistant.go) — and its account owning it is how its page and its
// room conversations are reached, not a leave to rewrite it: saved through
// these routes it could be given instructions, taken out of service or
// deleted by its id. It answers as an Agent that is not the caller's.
func (s *Server) authorsStudioAgent(r *http.Request, id string) bool {
	return s.ownsStudioAgent(r, id) && !s.mgr.studio.isSuper(id)
}

// canAuthorAgents reports whether the request may create Agents and manage
// its own: every account on a multi-user deployment, the operator otherwise.
func (s *Server) canAuthorAgents(r *http.Request) bool {
	_, account := s.ownerScope(r)
	return account || s.adminRequest(r)
}

// agentAuthor gates the Agent-authoring endpoints (create, edit, delete, the
// capability catalog, reading templates, generating starters). The edit and
// delete handlers then check ownership of the Agent itself.
func (s *Server) agentAuthor(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.canAuthorAgents(r) {
			http.Error(w, "operator endpoints require the admin grant", http.StatusForbidden)
			return
		}
		next(w, r)
	}
}

// studioAgentsFor is the Agents page's list: the viewer's own Agents on a
// multi-user deployment, every Agent for the single-user operator.
func (s *Server) studioAgentsFor(r *http.Request, admin bool) []studioAgent {
	if viewer, ok := s.ownerScope(r); ok {
		return s.mgr.studio.listOwned(viewer, admin)
	}
	return s.mgr.studio.list(admin)
}
