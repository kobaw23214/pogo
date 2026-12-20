package web

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yosukeno/pogo/identity"
	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/memory"
	"github.com/yosukeno/pogo/tools"
)

// Use an identical query across permission changes. An earlier, wider answer
// must not be reused after the owner has withdrawn access.
func checkMemorySearchScope(t *testing.T, s *Session, want, absent []string) memorySearchReply {
	t.Helper()
	tool, ok := s.agent.Tool(tools.MemorySearchName)
	if !ok {
		t.Fatal("memory_search missing from session")
	}
	res, err := tool.Execute(t.Context(), json.RawMessage(`{"query":"发布核验","limit":10}`))
	text := res.Text
	var reply memorySearchReply
	if err != nil {
		if len(want) > 0 {
			t.Fatalf("permitted memory lookup failed: %v", err)
		}
		// Either an empty response or an explicit refusal is appropriate for
		// an unavailable scope. Neither may disclose the protected notes.
		text += err.Error()
	} else if err := json.Unmarshal([]byte(text), &reply); err != nil || reply.Matches == nil {
		t.Fatalf("expected a JSON search result, got %q", text)
	}
	for _, marker := range want {
		if !strings.Contains(text, marker) {
			t.Errorf("missing %q in %s", marker, text)
		}
	}
	for _, marker := range absent {
		if strings.Contains(text, marker) {
			t.Errorf("search exposed %q in %s", marker, text)
		}
	}
	return reply
}

func TestMemorySearchScopeChangesOnOpenSession(t *testing.T) {
	m, _ := agentMemoryTestManager(t, nil)
	alice, bob := identity.LocalScope("search-alice"), identity.LocalScope("search-bob")
	a, b := agentMemoryTestAgent(t, m, "First"), agentMemoryTestAgent(t, m, "Second")
	seedNote(t, m.agentMemoryDir(&alice, a.ID), "mine.md", memory.OriginManual, "", "发布核验 own-marker")
	seedNote(t, m.agentMemoryDir(&alice, b.ID), "shared.md", memory.OriginManual, "", "发布核验 shared-marker")
	seedNote(t, memory.ProjectDir(m.UserRoot(alice)), "account.md", memory.OriginManual, "", "发布核验 account-marker")
	// The same Agent and note name in another account test both identity
	// boundaries and the key of any shared search cache.
	seedNote(t, m.agentMemoryDir(&bob, a.ID), "mine.md", memory.OriginManual, "", "发布核验 foreign-marker")
	s, err := m.createStudioConversation(a, &alice)
	if err != nil {
		t.Fatal(err)
	}
	own := []string{"mine.md", "own-marker"}
	hidden := []string{"shared.md", "shared-marker", "account.md", "account-marker", "foreign-marker"}
	checkMemorySearchScope(t, s, own, hidden)
	if err := m.setMemoryReadGlobal(&alice, true); err != nil {
		t.Fatal(err)
	}
	shared := checkMemorySearchScope(t, s, []string{"own-marker", "shared-marker", "account-marker"}, []string{"foreign-marker"})
	if len(shared.Matches) != 3 {
		t.Fatalf("expected exactly three accessible notes, got %d", len(shared.Matches))
	}
	for _, hit := range shared.Matches {
		ownNote := strings.Contains(hit.Snippet, "own-marker")
		if hit.ReadOnly == ownNote || (!ownNote && hit.From == "") {
			t.Errorf("wrong scope for %q", hit.Path)
		}
		text, err := runSessionTool(t, s, "read", map[string]string{"path": hit.Path})
		if err != nil || hit.Snippet == "" || !strings.Contains(text, hit.Snippet) {
			t.Errorf("result path did not resolve to the quoted note: %q, %v", hit.Path, err)
		}
	}
	if err := m.setMemoryReadGlobal(&alice, false); err != nil {
		t.Fatal(err)
	}
	checkMemorySearchScope(t, s, own, hidden)
	for _, hit := range shared.Matches {
		if hit.ReadOnly {
			if _, err := runSessionTool(t, s, "read", map[string]string{"path": hit.Path}); err == nil {
				t.Errorf("read retained a revoked search path %q", hit.Path)
			}
		}
	}
	if err := m.setMemoryPaused(&alice, true); err != nil {
		t.Fatal(err)
	}
	checkMemorySearchScope(t, s, nil, append(own, hidden...))
	if err := m.setMemoryPaused(&alice, false); err != nil {
		t.Fatal(err)
	}
	checkMemorySearchScope(t, s, own, hidden)
}

func TestMemorySearchScopeRevokedDuringLookup(t *testing.T) {
	m, _ := agentMemoryTestManager(t, nil)
	owner := identity.LocalScope("search-in-flight")
	a, b := agentMemoryTestAgent(t, m, "Reader"), agentMemoryTestAgent(t, m, "Source")
	dir := m.agentMemoryDir(&owner, b.ID)
	seedNote(t, dir, "before.md", memory.OriginSession, "", "发布核验 before-marker")
	s, err := m.createStudioConversation(a, &owner)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.setMemoryReadGlobal(&owner, true); err != nil {
		t.Fatal(err)
	}
	// Withdraw sharing after the initial scope decision, precisely when the
	// scan opens the shared directory. No scheduling or timer assumptions.
	original := memory.OpenDir
	defer func() { memory.OpenDir = original }()
	revoked := false
	memory.OpenDir = func(path string) (*os.Root, error) {
		if path == dir && !revoked {
			revoked = true
			if err := m.setMemoryReadGlobal(&owner, false); err != nil {
				t.Fatal(err)
			}
		}
		return original(path)
	}
	text, err := runSessionTool(t, s, tools.MemorySearchName, map[string]string{"query": "发布核验"})
	if !revoked || err == nil || text != "" || strings.Contains(err.Error(), "before-marker") {
		t.Fatalf("expected the stale snapshot to be rejected, got %q, %v", text, err)
	}
}

func TestMemorySearchScopeExportKeepsAgentBoundary(t *testing.T) {
	m, _ := agentMemoryTestManager(t, nil)
	a, b := agentMemoryTestAgent(t, m, "Exported"), agentMemoryTestAgent(t, m, "Unrelated")
	seedNote(t, m.agentMemoryDir(nil, a.ID), "exported.md", memory.OriginSession, "", "发布核验 exported-marker")
	seedNote(t, m.agentMemoryDir(nil, b.ID), "unrelated.md", memory.OriginSession, "", "发布核验 unrelated-marker")
	if err := m.setMemoryReadGlobal(nil, true); err != nil {
		t.Fatal(err)
	}
	s, err := m.createStudioBoundConversation(a, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	checkMemorySearchScope(t, s, []string{"exported-marker"}, []string{"unrelated.md", "unrelated-marker"})
}

func TestMemorySearchScopePersonalAssistantAndRoom(t *testing.T) {
	m, _ := agentMemoryTestManager(t, nil)
	alice, bob, room := identity.LocalScope("search-one"), identity.LocalScope("search-two"), identity.RoomScope("search-group")
	a, b := agentMemoryTestAgent(t, m, "Alpha"), agentMemoryTestAgent(t, m, "Beta")
	for root, marker := range map[string]string{
		m.agentMemoryDir(&alice, a.ID):      "alpha-owner",
		m.agentMemoryDir(&alice, b.ID):      "beta-owner",
		m.agentMemoryDir(&bob, a.ID):        "private-foreign",
		m.agentMemoryDir(&room, a.ID):       "alpha-room",
		m.agentMemoryDir(&room, b.ID):       "beta-room",
		memory.ProjectDir(m.UserRoot(room)): "room-root",
	} {
		seedNote(t, root, marker+".md", memory.OriginSession, "", "发布核验 "+marker)
	}
	if err := m.setMemoryPaused(&alice, true); err != nil {
		t.Fatal(err)
	}
	if err := m.setMemoryReadGlobal(&room, true); err != nil {
		t.Fatal(err)
	}
	for _, role := range []string{assistantRoleRouter, assistantRoleSuper} {
		s, err := m.createAssistantConversation(a, &alice, studioAssistantRole{Role: role})
		if err != nil {
			t.Fatal(err)
		}
		foreign := []string{"private-foreign", "alpha-room", "beta-room", "room-root"}
		if role == assistantRoleSuper {
			checkMemorySearchScope(t, s, []string{"alpha-owner", "beta-owner"}, foreign)
		} else {
			checkMemorySearchScope(t, s, nil, append(foreign, "alpha-owner", "beta-owner"))
		}
	}
	member, err := m.createStudioConversation(a, &room, ".")
	if err != nil {
		t.Fatal(err)
	}
	checkMemorySearchScope(t, member, []string{"alpha-room"}, []string{"alpha-owner", "beta-owner", "private-foreign", "beta-room", "room-root"})
}

func TestMemorySearchScopeRevokedAndDeletedNotes(t *testing.T) {
	m, _ := agentMemoryTestManager(t, nil)
	owner := identity.LocalScope("search-deleted")
	a, b := agentMemoryTestAgent(t, m, "Alpha"), agentMemoryTestAgent(t, m, "Beta")
	own, other := m.agentMemoryDir(&owner, a.ID), m.agentMemoryDir(&owner, b.ID)
	seedNote(t, own, "first.md", memory.OriginManual, "", "发布核验 keep-marker")
	seedNote(t, own, "retired.md", memory.OriginManual, "", "发布核验 retired-marker")
	seedNote(t, other, "second.md", memory.OriginManual, "", "发布核验 dropped-agent")
	if err := m.setMemoryReadGlobal(&owner, true); err != nil {
		t.Fatal(err)
	}
	s, err := m.createStudioConversation(a, &owner)
	if err != nil {
		t.Fatal(err)
	}
	checkMemorySearchScope(t, s, []string{"keep-marker", "retired-marker", "dropped-agent"}, nil)
	// Leave the note history and the deleted Agent's files on disk.
	// Neither is an active source after the corresponding deletion.
	if err := memory.DeleteNote(own, "retired.md"); err != nil {
		t.Fatal(err)
	}
	if err := m.studio.remove(b.ID); err != nil {
		t.Fatal(err)
	}
	checkMemorySearchScope(t, s, []string{"keep-marker"}, []string{"retired-marker", "retired.md", "dropped-agent", "second.md"})
}

func TestMemorySearchScopeReopenedSessionFindsOldNoteOutsidePrompt(t *testing.T) {
	m, _ := agentMemoryTestManager(t, nil)
	a := agentMemoryTestAgent(t, m, "Legacy")
	s, err := m.createStudioConversation(a, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.store.Append(llm.UserText("legacy session")); err != nil {
		t.Fatal(err)
	}
	// Older sessions wrote plain Markdown directly, without frontmatter.
	dir := s.agentMemoryPath
	legacy := filepath.Join(dir, "旧记录.md")
	if err := os.WriteFile(legacy, []byte("发布核验 legacy-marker"), 0600); err != nil {
		t.Fatal(err)
	}
	old := time.Unix(1500000000, 0)
	if err := os.Chtimes(legacy, old, old); err != nil {
		t.Fatal(err)
	}
	for i := range 41 {
		seedNote(t, dir, fmt.Sprintf("new-%02d.md", i), memory.OriginSession, "", "different topic")
	}
	m.evictAll()
	reopened, err := m.Get(s.ID)
	if err != nil || reopened == s {
		t.Fatalf("could not reopen original session: %v", err)
	}
	if listing := sessionMemoryListing(reopened, m); strings.Contains(listing, "旧记录.md") || !strings.Contains(listing, "<truncated") {
		t.Fatal("fixture should fall outside the initial memory listing")
	}
	checkMemorySearchScope(t, reopened, []string{"旧记录.md", "legacy-marker"}, nil)
}
