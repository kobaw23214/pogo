package web

import (
	"net/http"
	"slices"
	"strings"

	"github.com/yosukeno/pogo/agent"
	"github.com/yosukeno/pogo/identity"
	"github.com/yosukeno/pogo/skills"
	"github.com/yosukeno/pogo/tools"
)

// mcpMethodsForRequest avoids creating empty conversations merely to complete
// a first-message draft. Once a conversation exists its actual registry is
// authoritative, including deferred schemas and old policy retained while busy.
func (s *Server) mcpMethodsForRequest(r *http.Request) ([]agent.MCPInvocationMethod, error) {
	if sid := r.URL.Query().Get("session_id"); sid != "" {
		if !validID(sid) || !s.ownsSession(r, sid) {
			return nil, ErrNotFound
		}
		if aid := r.URL.Query().Get("agent_id"); aid != "" {
			b, ok := s.mgr.studio.binding(sid)
			if !ok || b.Agent.ID != aid {
				return nil, ErrNotFound
			}
		}
		sess, err := s.mgr.Get(sid)
		if err != nil {
			return nil, ErrNotFound
		}
		return sess.availableMCPMethods(), nil
	}
	var owner *identity.Scope
	if scope, ok := s.ownerScope(r); ok {
		owner = &scope
	}
	var definition *studioAgent
	if aid := r.URL.Query().Get("agent_id"); aid != "" {
		// An Agent the caller reaches, as its page asks (reachableAgent):
		// published is not enough, another account's assistant is that too.
		a, ok := s.reachableAgent(r, aid)
		if !ok {
			return nil, ErrNotFound
		}
		if key, super := s.mgr.studio.superOwnerKey(a.ID); super && key == sessionResultOwnerKey(owner) {
			return s.mgr.superMCPInvocationMethods(owner), nil
		}
		definition = &a
	}
	return s.mgr.draftMCPInvocationMethods(owner, definition), nil
}

// A busy chat refreshes its plugins between steps. A grant revoked, disabled
// or replaced before that point must disappear from completion and typed
// selectors immediately. Routers carry only references their targets can receive.
func (s *Session) availableMCPMethods() []agent.MCPInvocationMethod {
	if s.isAssistantRouter() {
		return s.mgr.roleMCPInvocationMethods(s)
	}
	s.refreshMCPInputCatalog()
	methods := validMCPInvocationMethods(s.agent.MCPInvocationMethods())
	if !slices.ContainsFunc(methods, func(m agent.MCPInvocationMethod) bool { return m.PluginID != "" }) {
		return methods
	}
	current := map[string]int{}
	for _, e := range s.mgr.plugins.granted(s.studioID) {
		current[e.ID] = e.Revision
	}
	return slices.DeleteFunc(methods, func(m agent.MCPInvocationMethod) bool {
		return m.PluginID != "" && current[m.PluginID] != m.PluginRevision
	})
}

// A session can have been created before its MCP connections finished starting.
// Completion reconciles only the already cached catalog at an idle boundary;
// it never performs tools/list or mutates an executing/compacting snapshot.
func (s *Session) refreshMCPInputCatalog() {
	if s.agent == nil || s.studioID != "" && !s.studioWeb {
		return
	}
	// As refreshMCP: a conversation with a role is given no MCP tools.
	if s.isAssistantRouter() {
		return
	}
	pool := s.mgr.poolFor(s.owner)
	if pool == nil && (s.plugins == nil || s.mgr.plugins == nil) {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closing || s.active != nil || s.compacting || s.BgActive() || s.inboxStarting != "" {
		return
	}
	all, trusted := sessionMCPSnapshot(pool, s.mcpOnly)
	projected, trusted := dedupeMCP(all, trusted, s.mcpReserved)
	projected = s.plugins.project(s.mgr.plugins, projected, s.mcpReserved, trusted)
	wanted := []agent.MCPInvocationMethod{}
	for _, t := range projected {
		if mt, ok := t.(*tools.MCPTool); ok {
			wanted = append(wanted, agent.InvocationMethod(mt))
		}
	}
	if slices.Equal(s.agent.MCPInvocationMethods(), wanted) {
		return // keep already selected executable schemas when nothing changed
	}
	if err := s.agent.ReplaceMCP(projected); err != nil {
		return // a concurrent Agent reservation keeps its original snapshot
	}
	s.policy.ReplaceMCP(projected, trusted)
	s.hub.SetOverhead(s.agent.OverheadBreakdown())
}

// The draft projection is also used when validating a future scheduled input,
// which deliberately has no Agent loop or newly created workspace yet.
func (m *Manager) draftMCPInvocationMethods(owner *identity.Scope, definition *studioAgent) []agent.MCPInvocationMethod {
	var only map[string]bool
	v := m.skillViews()
	if definition != nil {
		subset, selection := m.studioSelection(*definition)
		only = selection
		if subset == nil {
			v = m.unregisterSynthTools(v)
		} else {
			v = m.filterSkillViews(v, subset)
		}
	}
	projected, trusted := m.mcpProjectionFor(v.synthTools, owner, only)
	if definition != nil && (owner == nil && !m.Isolation() || owner != nil && owner.Valid() && !owner.IsRoom()) {
		draft := &sessionPlugins{agentID: definition.ID}
		projected = draft.project(m.plugins, projected, v.synthTools, trusted)
	}
	// Build a metadata-only registry projection: it does not instantiate host
	// tools, bind a Skill runtime, write a workspace, or contact an MCP server.
	registry := tools.NewRegistry(v.synthTools...).WithMCP(projected)
	methods := []agent.MCPInvocationMethod{}
	for _, t := range registry.All() {
		if mt, ok := t.(*tools.MCPTool); ok {
			methods = append(methods, agent.InvocationMethod(mt))
		}
	}
	return validMCPInvocationMethods(methods)
}

// roleMCPInvocationMethods lists the references a role can carry with a hand-off.
func (m *Manager) roleMCPInvocationMethods(sess *Session) []agent.MCPInvocationMethod {
	if sess.isSuperAssistant() && !roomSuper(sess.assistant, sess.owner) {
		return m.superMCPInvocationMethods(sess.owner)
	}
	b, ok := m.studio.binding(sess.ID)
	if !ok {
		return []agent.MCPInvocationMethod{}
	}
	selection := b.effectiveSkillBinding().Agent
	selection.MCPServers = b.effectiveMCPServers()
	return m.draftMCPInvocationMethods(sess.owner, &selection)
}

// The account assistant can carry a method if one of its eligible Agents can
// take it. Each projection uses the account's pool and the target's selection.
func (m *Manager) superMCPInvocationMethods(owner *identity.Scope) []agent.MCPInvocationMethod {
	methods := []agent.MCPInvocationMethod{}
	seen := map[[3]string]bool{}
	for _, target := range m.superDirectory(owner) {
		for _, method := range m.draftMCPInvocationMethods(owner, &target) {
			key := [3]string{method.Server, method.Name, method.PluginID}
			if !seen[key] {
				seen[key] = true
				methods = append(methods, method)
			}
		}
	}
	slices.SortFunc(methods, func(a, b agent.MCPInvocationMethod) int {
		if server := strings.Compare(a.Server, b.Server); server != 0 {
			return server
		}
		if name := strings.Compare(a.Name, b.Name); name != 0 {
			return name
		}
		return strings.Compare(a.PluginID, b.PluginID)
	})
	return methods
}

func validMCPInvocationMethods(methods []agent.MCPInvocationMethod) []agent.MCPInvocationMethod {
	out := []agent.MCPInvocationMethod{}
	for _, method := range methods {
		if skills.ValidInputMCPReference(method.Server, method.Name) {
			out = append(out, method)
		}
	}
	return out
}
