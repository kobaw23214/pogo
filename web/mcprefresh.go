package web

import (
	"context"
	"fmt"
	"maps"
	"os"
	"slices"

	"github.com/yosukeno/pogo/mcpclient"
	"github.com/yosukeno/pogo/tools"
)

// An Agent may have a plugin grant even when no external MCP pool exists.
func sessionMCPSnapshot(pool *mcpclient.Pool, only map[string]bool) ([]tools.Tool, []string) {
	if pool == nil {
		return nil, nil
	}
	all, trusted, _ := pool.SnapshotServers(only)
	return all, trusted
}

// refreshMCP runs after Start reserves the session, before RunMessage starts
// its model loop. No session/manager lock is held during network requests.
func (s *Session) refreshMCP(ctx context.Context) context.Context {
	if s.studioID != "" && !s.studioWeb {
		return ctx
	}
	// A conversation with a role is built without MCP tools (keepsRoleTools).
	// This put its Agent's back before every run, the first one included.
	// What it gets here instead is the lists it reads of its Agents'
	// conversations' tools and MCP servers, as they stand when the run begins
	// (assistant_tool_refs.go): read from the pool's last catalog, no network.
	if s.isAssistantRouter() {
		s.mgr.refreshRoleToolRefs(s)
		return ctx
	}
	pool := s.mgr.poolFor(s.owner)
	if pool == nil && (s.plugins == nil || s.mgr.plugins == nil) {
		return ctx // MCP is disabled for this manager; leave its registry untouched.
	}
	var projected []tools.Tool
	var trusted []string
	var lent *lentTools
	if pool != nil {
		if err := pool.Refresh(ctx); err != nil {
			// The last valid catalog remains available while the transport is
			// connected; Status exposes that it is stale and why. Do not discard
			// the user's message or abort unrelated local work over a list failure.
			fmt.Fprintf(os.Stderr, "session %s: MCP catalog refresh: %v\n", s.ID, err)
		}
		// A group conversation's run a member lent their own credentials to
		// reaches those servers as them (room_lend.go).
		lent = s.lentProjection(ctx, pool)
	}
	var settings *dshAdminTool
	if s.plugins != nil {
		settings = s.plugins.settings
	}
	// A delegated run or retry may reuse a private session. Check the
	// actual run before advertising any administrator operations.
	manage := settings.allowed(ctx)
	s.mu.Lock()
	defer s.mu.Unlock()
	// The current run reservation pins the effective idle-applied selection.
	// Keep the projection and its Skill collision set under the same lock.
	all, grants := sessionMCPSnapshot(pool, s.mcpOnly)
	all, grants = withLentTools(all, grants, lent)
	projected, trusted = dedupeMCP(all, grants, s.mcpReserved)
	store := s.mgr.plugins
	// Pin the non-plugin tools, including the original identities used by
	// Policy. No reconnect or new external grants during this run.
	external := slices.Clip(projected)
	revision := store.currentRevision()
	projected = s.plugins.project(store, external, s.mcpReserved, trusted)
	settings.setView(manage)
	if err := s.agent.ReplaceMCP(projected); err != nil {
		s.hub.Publish(Event{Type: EvError, Error: err.Error()})
		return ctx
	}
	s.policy.ReplaceMCP(projected, trusted)
	s.hub.SetOverhead(s.agent.OverheadBreakdown())
	run := s.active
	if store == nil || s.plugins == nil || run == nil || run.pluginInput == nil || (run.pageText == nil && settings == nil) {
		return ctx
	}
	return s.agent.WithMCPRefresh(ctx, func(apply func([]tools.Tool)) {
		// Read the version before projecting. A concurrent commit will be
		// observed again at the next boundary. Dispatch still checks the
		// exact revision, even after a long wait for tool approval.
		now := store.currentRevision()
		allowed := settings.allowed(ctx)
		if now == revision && allowed == manage {
			return
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.closing || s.active != run {
			return
		}
		manage, revision = allowed, now
		old := s.plugins.cache
		next := s.plugins.project(store, external, s.mcpReserved, trusted)
		if !settings.setView(manage) && maps.Equal(old, s.plugins.cache) {
			return
		}
		apply(next)
		s.policy.ReplaceMCP(next, trusted)
		s.hub.SetOverhead(s.agent.OverheadBreakdown())
		s.hub.Publish(Event{Type: EvCapabilitiesChanged})
	})
}
