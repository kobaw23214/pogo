package web

// The registry side of deleting an Agent (agent_purge.go): marking it
// deleted when the deletion starts, and at the end leaving only its shell —
// its id, its name, that it is deleted and when — with the bindings of its
// conversations, which are gone by then, removed. No field is added to
// agent-studio.json: it is decoded strictly, and an older version must still
// read it after a rollback.

import (
	"errors"
	"maps"
	"time"

	"github.com/yosukeno/pogo/identity"
)

// agentRecord is a definition, deleted or not.
func (s *studioStore) agentRecord(id string) (studioAgent, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	a, ok := s.data.Agents[id]
	return a, ok
}

// markDeleted is the first thing a deletion does: from this moment the Agent
// starts nothing (permit refuses it) and is in nobody's list. An Agent that
// is already deleted is left as it is, so a deletion can be asked again.
func (s *studioStore) markDeleted(id string) (studioAgent, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	a, ok := s.data.Agents[id]
	if !ok {
		return a, ErrNotFound
	}
	if a.Deleted {
		return a, nil
	}
	a.Deleted, a.Status, a.UpdatedAt = true, "draft", time.Now().UTC().Format(time.RFC3339Nano)
	next := s.data
	next.Agents = maps.Clone(s.data.Agents)
	next.Agents[id] = a
	if err := s.save(next); err != nil {
		return a, err
	}
	s.data = next
	return a, nil
}

// bindingOwners lists the owners of an Agent's conversations, without
// repeats; nil is the single-user owner.
func (s *studioStore) bindingOwners(agentID string) []*identity.Scope {
	s.mu.RLock()
	defer s.mu.RUnlock()
	seen := map[string]bool{}
	var out []*identity.Scope
	for _, b := range s.data.Bindings {
		if b.Agent.ID != agentID {
			continue
		}
		key := sessionResultOwnerKey(b.Owner)
		if seen[key] {
			continue
		}
		seen[key] = true
		if b.Owner == nil {
			out = append(out, nil)
			continue
		}
		owner := *b.Owner
		out = append(out, &owner)
	}
	return out
}

// shellAgent is the last step: the definition keeps its id, name, revision,
// that it is deleted and when; its instructions, Skills, MCP servers, tools
// and everything else go, and so do the bindings of its conversations.
func (s *studioStore) shellAgent(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	a, ok := s.data.Agents[id]
	if !ok {
		return nil
	}
	if !a.Deleted {
		return errors.New("only a deleted Agent is reduced to its shell")
	}
	emptySkills, emptyMCP, emptyTools := []string{}, []string{}, []string{}
	shell := studioAgent{ID: a.ID, Revision: a.Revision + 1, Deleted: true, UpdatedAt: time.Now().UTC().Format(time.RFC3339Nano)}
	shell.Name, shell.Status = a.Name, "draft"
	shell.Skills, shell.MCPServers, shell.Tools = &emptySkills, &emptyMCP, &emptyTools
	next := s.data
	next.Agents = maps.Clone(s.data.Agents)
	next.Agents[id] = shell
	next.Bindings = maps.Clone(s.data.Bindings)
	for sid, b := range next.Bindings {
		if b.Agent.ID == id {
			delete(next.Bindings, sid)
		}
	}
	if err := s.save(next); err != nil {
		return err
	}
	s.data = next
	return nil
}

// isShell reports whether an Agent's deletion has finished.
func (a studioAgent) isShell() bool {
	return a.Deleted && a.Instructions == "" && a.Description == "" && a.Model == "" && len(a.Starters) == 0 && a.SkillBinding == nil
}

// forgetOwner removes the Agent's entry in agent-owners.json.
func (s *studioStore) forgetOwner(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.owners[id]; !ok {
		return nil
	}
	owners := maps.Clone(s.owners)
	delete(owners, id)
	if s.ownersPath != "" {
		if err := s.saveOwnersLocked(owners); err != nil {
			return err
		}
	}
	s.owners = owners
	return nil
}

// withAgent lists the rooms an Agent is in: those it was created with
// (AgentID) and those it was added to.
func (s *roomStore) withAgent(agentID string) []roomRecord {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []roomRecord
	for _, rec := range s.rooms {
		in := rec.AgentID == agentID
		for _, a := range rec.Agents {
			in = in || a.AgentID == agentID
		}
		if in {
			out = append(out, rec.clone())
		}
	}
	return out
}

// all lists every room.
func (s *roomStore) all() []roomRecord {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]roomRecord, 0, len(s.rooms))
	for _, rec := range s.rooms {
		out = append(out, rec.clone())
	}
	return out
}
