package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yosukeno/pogo/identity"
	"github.com/yosukeno/pogo/memory"
	"github.com/yosukeno/pogo/tools"
)

func sessionMemoryListing(s *Session, m *Manager) string {
	_, parts := s.buildSkillPrompt(m.skillViews(), "")
	for _, p := range parts {
		if p.Key == "memory" {
			return p.Text
		}
	}
	return ""
}

func runSessionTool(t *testing.T, s *Session, name string, args any) (string, error) {
	t.Helper()
	tool, ok := s.agent.Tool(name)
	if !ok {
		t.Fatalf("no %s tool", name)
	}
	raw, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	res, err := tool.Execute(context.Background(), raw)
	return res.Text, err
}

func wantMemoryFenced(t *testing.T, what string, err error) {
	t.Helper()
	if !errors.Is(err, tools.ErrMemoryFenced) {
		t.Fatalf("%s: want the memory fence's refusal, got %v", what, err)
	}
}

// Off (the default), each conversation reads only its own memory: an Agent's
// conversation its Agent's notes, a conversation without an Agent the
// account's. Its file tools refuse the others' by path and leave them out of
// a search, and its listing names none of them. On, an Agent's listing
// carries the others' after its own, saying whose each is, and its tools read
// them; nothing of theirs can be changed either way. An open conversation
// follows the switch from its next run.
func TestTheReadGlobalSwitchFencesOtherMemory(t *testing.T) {
	m, _ := agentMemoryTestManager(t, nil)
	owner := identity.LocalScope("memory-fence")
	a, b := agentMemoryTestAgent(t, m, "Alpha"), agentMemoryTestAgent(t, m, "Beta")
	root := m.UserRoot(owner)
	dirA, dirB, account := m.agentMemoryDir(&owner, a.ID), m.agentMemoryDir(&owner, b.ID), memory.ProjectDir(root)
	for dir, name := range map[string]string{dirA: "only-a.md", dirB: "only-b.md", account: "only-account.md"} {
		seedNote(t, dir, name, memory.OriginSession, "", "fence "+name)
	}
	sa, err := m.createStudioConversation(a, &owner, ".")
	if err != nil {
		t.Fatal(err)
	}
	plain, err := m.CreateAs("k3", "", &owner)
	if err != nil {
		t.Fatal(err)
	}
	if sa.shellScope != nil && sa.shellScope.Fence == nil {
		t.Fatal("the command boundary is not fenced")
	}

	// Off.
	if listing := sessionMemoryListing(sa, m); strings.Contains(listing, "global") || strings.Contains(listing, "only-b.md") {
		t.Fatalf("off: the Agent's listing carries other memory:\n%s", listing)
	}
	if out, err := runSessionTool(t, sa, "read", map[string]any{"path": filepath.Join(dirA, "only-a.md")}); err != nil || !strings.Contains(out, "fence only-a.md") {
		t.Fatalf("off: own note: %q %v", out, err)
	}
	for _, path := range []string{filepath.Join(dirB, "only-b.md"), filepath.Join(account, "only-account.md")} {
		_, err := runSessionTool(t, sa, "read", map[string]any{"path": path})
		wantMemoryFenced(t, "off: Agent reads "+path, err)
	}
	// Exercise the actual fence, independently of default search filtering.
	out, err := runSessionTool(t, sa, "grep", map[string]any{"pattern": "fence only-", "path": root, "include_system": true})
	if err != nil || !strings.Contains(out, "only-a.md") || strings.Contains(out, "only-b.md") || strings.Contains(out, "only-account.md") {
		t.Fatalf("off: grep over the workspace: %q %v", out, err)
	}
	_, err = runSessionTool(t, plain, "read", map[string]any{"path": filepath.Join(dirA, "only-a.md")})
	wantMemoryFenced(t, "off: a conversation without an Agent reads an Agent's note", err)
	if out, err := runSessionTool(t, plain, "read", map[string]any{"path": filepath.Join(account, "only-account.md")}); err != nil || !strings.Contains(out, "fence only-account.md") {
		t.Fatalf("off: the account's own note: %q %v", out, err)
	}

	// On.
	if err := m.setMemoryReadGlobal(&owner, true); err != nil {
		t.Fatal(err)
	}
	listing := sessionMemoryListing(sa, m)
	for _, want := range []string{
		`<directory path="` + dirB + `" scope="global" from="Agent &quot;Beta&quot;">`,
		`<directory path="` + account + `" scope="global" from="conversations without an Agent">`,
		"only-b.md", "only-account.md", `Directories with scope="global" are not yours`,
	} {
		if !strings.Contains(listing, want) {
			t.Fatalf("on: the Agent's listing lacks %q:\n%s", want, listing)
		}
	}
	if strings.Index(listing, "only-a.md") > strings.Index(listing, "only-b.md") {
		t.Fatalf("on: the Agent's own notes come first:\n%s", listing)
	}
	if out, err := runSessionTool(t, sa, "read", map[string]any{"path": filepath.Join(dirB, "only-b.md")}); err != nil || !strings.Contains(out, "fence only-b.md") {
		t.Fatalf("on: read another Agent's note: %q %v", out, err)
	}
	_, err = runSessionTool(t, sa, "write", map[string]any{"path": filepath.Join(dirB, "planted.md"), "content": "x"})
	wantMemoryFenced(t, "on: write into another Agent's memory", err)
	if _, err := runSessionTool(t, sa, "write", map[string]any{"path": filepath.Join(dirA, "own-new.md"), "content": "kept"}); err != nil {
		t.Fatalf("on: write the Agent's own memory: %v", err)
	}
	if listing := sessionMemoryListing(plain, m); !strings.Contains(listing, "only-a.md") || !strings.Contains(listing, `from="Agent &quot;Alpha&quot;"`) {
		t.Fatalf("on: a conversation without an Agent does not list the Agents' memory:\n%s", listing)
	}

	// Off again: the same conversation is fenced again.
	if err := m.setMemoryReadGlobal(&owner, false); err != nil {
		t.Fatal(err)
	}
	_, err = runSessionTool(t, sa, "read", map[string]any{"path": filepath.Join(dirB, "only-b.md")})
	wantMemoryFenced(t, "off again", err)
	if listing := sessionMemoryListing(sa, m); strings.Contains(listing, "only-b.md") {
		t.Fatalf("off again: the listing still carries another Agent's notes:\n%s", listing)
	}
}

func TestGlobalMemoryPromptReleasesOwnLockBeforeOtherRoots(t *testing.T) {
	m, _ := agentMemoryTestManager(t, nil)
	owner := identity.LocalScope("parallel-prompt")
	if err := m.setMemoryReadGlobal(&owner, true); err != nil {
		t.Fatal(err)
	}
	sessions := make([]*Session, 0, 2)
	for _, name := range []string{"alpha", "beta"} {
		a := agentMemoryTestAgent(t, m, name)
		seedNote(t, m.agentMemoryDir(&owner, a.ID), name+".md", memory.OriginSession, "", name)
		s, err := m.createStudioConversation(a, &owner)
		if err != nil {
			t.Fatal(err)
		}
		sessions = append(sessions, s)
	}

	// LoadAgent calls MakeDir while holding its own lock. Synchronize both
	// listings there so an A->B/B->A inversion is deterministic. This hook
	// is process-wide, hence the test must not run in parallel with others.
	ready, resume := make(chan struct{}, 2), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(resume) })
	original := memory.MakeDir
	memory.MakeDir = func(dir string) error {
		if dir == sessions[0].agentMemoryPath || dir == sessions[1].agentMemoryPath {
			ready <- struct{}{}
			<-resume
		}
		return original(dir)
	}
	defer func() { memory.MakeDir = original }()
	defer unblock()
	result := make(chan string, 2)
	for _, s := range sessions {
		go func() { result <- s.liveMemoryPrompt(nil, true) }()
	}
	deadline := time.After(5 * time.Second)
	for range sessions {
		select {
		case <-ready:
		case <-deadline:
			t.Fatal("expected both Agents to reach their own memory directory")
		}
	}
	unblock()
	for range sessions {
		select {
		case prompt := <-result:
			if !strings.Contains(prompt, "alpha.md") || !strings.Contains(prompt, "beta.md") {
				t.Fatal("lost an Agent's memory when building shared prompts")
			}
		case <-deadline:
			t.Fatal("Agents reading one another's memory blocked each other")
		}
	}
}

// In a group conversation every member's Agent reads only its own memory of
// the room, whatever the switches say: the others' are in the same room
// workspace and stay hidden from its file tools.
func TestARoomKeepsEachAgentToItsOwnMemory(t *testing.T) {
	m, _ := agentMemoryTestManager(t, nil)
	owner := identity.LocalScope("memory-fence-room")
	a, b := agentMemoryTestAgent(t, m, "Alpha"), agentMemoryTestAgent(t, m, "Beta")
	room := identity.RoomScope("memory-fence-room")
	roomA, roomB := m.agentMemoryDir(&room, a.ID), m.agentMemoryDir(&room, b.ID)
	seedNote(t, roomA, "room-a.md", memory.OriginSession, "", "fence room-a.md")
	seedNote(t, roomB, "room-b.md", memory.OriginSession, "", "fence room-b.md")
	member, err := m.createStudioConversation(a, &room, ".")
	if err != nil {
		t.Fatal(err)
	}
	for _, scope := range []*identity.Scope{&owner, &room} {
		if err := m.setMemoryReadGlobal(scope, true); err != nil {
			t.Fatal(err)
		}
	}
	if out, err := runSessionTool(t, member, "read", map[string]any{"path": filepath.Join(roomA, "room-a.md")}); err != nil || !strings.Contains(out, "fence room-a.md") {
		t.Fatalf("own memory of the room: %q %v", out, err)
	}
	_, err = runSessionTool(t, member, "read", map[string]any{"path": filepath.Join(roomB, "room-b.md")})
	wantMemoryFenced(t, "another member's Agent's memory of the room", err)
	if listing := sessionMemoryListing(member, m); strings.Contains(listing, "room-b.md") || strings.Contains(listing, "global") {
		t.Fatalf("the room listing carries another Agent's memory:\n%s", listing)
	}
}

// The account's personal assistant ("我的助理") reads every memory of the
// account whatever the switches say: with read-global off and memory paused it
// still lists its own notes and the others', reads them, and changes none of
// the others'. An ordinary Agent and an Agent's assistant mode do not.
func TestThePersonalAssistantReadsAllMemoryWhateverTheSwitches(t *testing.T) {
	m, _ := agentMemoryTestManager(t, nil)
	owner := identity.LocalScope("memory-fence-super")
	a, b := agentMemoryTestAgent(t, m, "Alpha"), agentMemoryTestAgent(t, m, "Beta")
	root := m.UserRoot(owner)
	dirA, dirB, account := m.agentMemoryDir(&owner, a.ID), m.agentMemoryDir(&owner, b.ID), memory.ProjectDir(root)
	for dir, name := range map[string]string{dirA: "only-a.md", dirB: "only-b.md", account: "only-account.md"} {
		seedNote(t, dir, name, memory.OriginSession, "", "fence "+name)
	}
	super, err := m.createAssistantConversation(a, &owner, studioAssistantRole{Role: assistantRoleSuper})
	if err != nil {
		t.Fatal(err)
	}
	router, err := m.createAssistantConversation(b, &owner, studioAssistantRole{Role: assistantRoleRouter})
	if err != nil {
		t.Fatal(err)
	}
	plain, err := m.createStudioConversation(a, &owner, ".")
	if err != nil {
		t.Fatal(err)
	}
	if !super.personalAssistant() || router.personalAssistant() || plain.personalAssistant() {
		t.Fatalf("personal assistant: super=%v router=%v plain=%v", super.personalAssistant(), router.personalAssistant(), plain.personalAssistant())
	}
	check := func(state string) {
		t.Helper()
		listing := sessionMemoryListing(super, m)
		for _, want := range []string{"only-a.md", "only-b.md", "only-account.md", `scope="global"`} {
			if !strings.Contains(listing, want) {
				t.Fatalf("%s: the assistant's listing lacks %q:\n%s", state, want, listing)
			}
		}
		for _, path := range []string{filepath.Join(dirB, "only-b.md"), filepath.Join(account, "only-account.md")} {
			if out, err := runSessionTool(t, super, "read", map[string]any{"path": path}); err != nil || !strings.Contains(out, "fence ") {
				t.Fatalf("%s: the assistant reads %s: %q %v", state, path, out, err)
			}
		}
		// Reading is all it gains: it has no file tool that writes, and the
		// fence keeps the others' memory read-only besides (memory_fence.go).
		if _, ok := super.agent.Tool("write"); ok {
			_, err := runSessionTool(t, super, "write", map[string]any{"path": filepath.Join(dirB, "planted.md"), "content": "x"})
			wantMemoryFenced(t, state+": the assistant writes another Agent's memory", err)
		}
		// An Agent's assistant mode works in its Agent's folder: another
		// Agent's memory is out of its reach, by the fence or by the folder.
		if out, err := runSessionTool(t, router, "read", map[string]any{"path": filepath.Join(dirA, "only-a.md")}); err == nil {
			t.Fatalf("%s: an Agent's assistant mode read another Agent's memory: %q", state, out)
		}
	}
	// Both switches as they come: read-global off, memory on.
	check("defaults")
	// Memory off: ordinary conversations are told nothing; the assistant still reads it all.
	if err := m.setMemoryPaused(&owner, true); err != nil {
		t.Fatal(err)
	}
	check("paused")
	if listing := sessionMemoryListing(plain, m); listing != "" {
		t.Fatalf("paused: an ordinary Agent still lists memory:\n%s", listing)
	}
}

// The switch is the owner's, off until turned on, and changing it keeps the
// memory switch as it was (and the other way round), on disk too.
func TestTheReadGlobalSwitchKeepsThePause(t *testing.T) {
	h, _ := newStudioHarness(t, nil, func(c *Config) { c.Cwd = realTempDir(t); c.SessionDir = realTempDir(t) })
	if v := memoryCall(t, h, http.MethodGet, "/api/memory/overview", "", http.StatusOK); v["read_global"] != false {
		t.Fatalf("default overview = %v", v)
	}
	memoryCall(t, h, http.MethodPut, "/api/memory/global", `{}`, http.StatusBadRequest)
	if v := memoryCall(t, h, http.MethodPut, "/api/memory/global", `{"read_global":true}`, http.StatusOK); v["read_global"] != true {
		t.Fatalf("PUT global = %v", v)
	}
	memoryCall(t, h, http.MethodPut, "/api/memory/paused", `{"paused":true}`, http.StatusOK)
	if v := memoryCall(t, h, http.MethodGet, "/api/memory/overview", "", http.StatusOK); v["read_global"] != true || v["paused"] != true {
		t.Fatalf("both switches = %v", v)
	}
	h.mgr.consolidation.paused.Clear()
	if !h.mgr.MemoryReadGlobal(nil) || !h.mgr.MemoryPaused(nil) {
		t.Fatal("a switch did not persist beside the other")
	}
	memoryCall(t, h, http.MethodPut, "/api/memory/global", `{"read_global":false}`, http.StatusOK)
	h.mgr.consolidation.paused.Clear()
	if h.mgr.MemoryReadGlobal(nil) || !h.mgr.MemoryPaused(nil) {
		t.Fatal("turning the read switch off changed the pause")
	}
}
