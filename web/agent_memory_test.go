package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yosukeno/pogo/config"
	"github.com/yosukeno/pogo/identity"
	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/memory"
	"github.com/yosukeno/pogo/tools"
)

// These integration tests use the real manager and HTTP handlers without
// binding a TCP port, so the memory lifecycle can be tested in a sandbox.
func agentMemoryTestManager(t *testing.T, client llm.Client) (*Manager, *Server) {
	t.Helper()
	installTestCatalog(t)
	t.Setenv("KIMI_API_KEY", "memory-test-fixture")
	if client == nil {
		client = &consolidationFake{analyzer: `{"notes":[],"conflicts":[]}`, organizer: `{"merge":[],"retire":[],"describe":[]}`}
	}
	m, err := NewManager(Config{Cwd: realTempDir(t), SessionDir: realTempDir(t), Model: "k3", GateTimeout: 5 * time.Second,
		RunTimeout: time.Minute, IdleTimeout: time.Hour, NewClient: func(config.Resolved, func(llm.RetryInfo)) llm.Client { return client }})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Close)
	s, err := NewServer(m, ServerOptions{Token: "memory-test-fixture", AgentDeleteKeySHA256: testAgentDeleteDigest})
	if err != nil {
		t.Fatal(err)
	}
	return m, s
}

func agentMemoryTestAgent(t *testing.T, m *Manager, name string) studioAgent {
	t.Helper()
	a, err := m.studio.put("", studioInput{Name: name, Model: "k3", Status: "ready"}, 0)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func TestAgentMemoryIsolation(t *testing.T) {
	m, _ := agentMemoryTestManager(t, nil)
	owner := identity.LocalScope("memory-alice")
	a, b := agentMemoryTestAgent(t, m, "A"), agentMemoryTestAgent(t, m, "B")
	root := m.UserRoot(owner)
	dirA, dirB, account := m.agentMemoryDir(&owner, a.ID), m.agentMemoryDir(&owner, b.ID), memory.ProjectDir(root)
	for dir, name := range map[string]string{dirA: "only-a.md", dirB: "only-b.md", account: "only-account.md"} {
		seedNote(t, dir, name, memory.OriginSession, "", name)
	}
	sa, err := m.createStudioConversation(a, &owner, ".")
	if err != nil {
		t.Fatal(err)
	}
	sb, err := m.createStudioConversation(b, &owner, ".")
	if err != nil {
		t.Fatal(err)
	}
	plain, err := m.CreateAs("k3", "", &owner)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		session   *Session
		dir, name string
		absent    []string
	}{
		{sa, dirA, "only-a.md", []string{dirB, account, "only-b.md", "only-account.md"}},
		{sb, dirB, "only-b.md", []string{dirA, account, "only-a.md", "only-account.md"}},
		{plain, account, "only-account.md", []string{dirA, dirB, "only-a.md", "only-b.md"}},
	} {
		_, parts := c.session.buildSkillPrompt(m.skillViews(), "")
		listing := ""
		for _, p := range parts {
			if p.Key == "memory" {
				listing = p.Text
			}
		}
		if !strings.Contains(listing, c.dir) || !strings.Contains(listing, c.name) {
			t.Fatalf("missing own memory: %s", listing)
		}
		for _, absent := range c.absent {
			if (strings.HasSuffix(absent, ".md") && strings.Contains(listing, absent)) || strings.Contains(listing, absent+"\"") {
				t.Fatalf("foreign memory %q in %s", absent, listing)
			}
		}
		tool, ok := c.session.agent.Tool("write")
		// The host's information-library wrapper embeds the unchanged file tool.
		if ok && reflect.TypeOf(tool).Elem().Name() == "informationProtectedFileTool" {
			tool = reflect.ValueOf(tool).Elem().FieldByName("Tool").Interface().(tools.Tool)
		}
		write, concrete := tool.(*tools.Write)
		if !ok || !concrete || !reflect.DeepEqual(write.Roots, []string{c.dir}) {
			t.Fatalf("write roots: %T %+v", tool, tool)
		}
	}
	quote := "请忘记这条测试记忆，仅修改本 Agent 的笔记"
	if err := sa.store.Append(llm.UserText(quote)); err != nil {
		t.Fatal(err)
	}
	backend := m.assistantMemoryNotes(sa, &studioAssistantRole{Role: assistantRoleRouter}, &owner).(*assistantMemoryBackend)
	if !reflect.DeepEqual(backend.dirs, []string{dirA}) {
		t.Fatalf("Router roots = %v", backend.dirs)
	}
	for _, name := range []string{"only-b.md", "only-account.md", filepath.Join(dirB, "only-b.md"), filepath.Join(account, "only-account.md")} {
		if _, err := backend.MemoryNote(context.Background(), tools.MemoryNoteRequest{Action: "forget", Path: name, Quote: quote}); err == nil {
			t.Fatalf("changed foreign note %s", name)
		}
	}
	super := m.roleMemoryNotes(sa, &studioAssistantRole{Role: assistantRoleSuper}, &owner).(superMemoryBackend)
	if !reflect.DeepEqual(super.dirs, []string{dirA}) {
		t.Fatalf("super roots = %v", super.dirs)
	}
	for _, role := range []string{assistantRoleRouter, assistantRoleSuper} {
		router, err := m.createAssistantConversation(a, &owner, studioAssistantRole{Role: role})
		if err != nil {
			t.Fatal(err)
		}
		prompt, _ := router.buildSkillPrompt(m.skillViews(), "")
		if !strings.Contains(prompt, dirA) {
			t.Fatalf("%s memory listing: %s", role, prompt)
		}
		// The personal assistant reads every memory of its account (2026-11-20,
		// memory_fence.go): the others' are listed after its own, read-only.
		// An Agent's assistant mode keeps to its Agent's own.
		others := strings.Contains(prompt, "only-account.md") || strings.Contains(prompt, "only-b.md")
		if (role == assistantRoleSuper) != others {
			t.Fatalf("%s memory listing (others listed: %v): %s", role, others, prompt)
		}
	}
	room := identity.RoomScope("memory-room")
	roomDir := m.agentMemoryDir(&room, a.ID)
	seedNote(t, roomDir, "room-a.md", memory.OriginSession, "", "room")
	seedNote(t, memory.ProjectDir(m.UserRoot(room)), "room-shared.md", memory.OriginSession, "", "room account")
	member, err := m.createStudioConversation(a, &room, ".")
	if err != nil {
		t.Fatal(err)
	}
	prompt, _ := member.buildSkillPrompt(m.skillViews(), "")
	if !strings.Contains(prompt, "room-a.md") || strings.Contains(prompt, "room-shared.md") || strings.Contains(prompt, "only-a.md") {
		t.Fatalf("room memory: %s", prompt)
	}
	// The file tools are fenced too (memory_fence.go): with the account's
	// read-global switch off, as it is by default, another Agent's notes and
	// the account's are refused by path.
	read, ok := sa.agent.Tool("read")
	if !ok {
		t.Fatal("no read tool")
	}
	for _, path := range []string{filepath.Join(dirB, "only-b.md"), filepath.Join(account, "only-account.md")} {
		args, _ := json.Marshal(map[string]string{"path": path})
		if _, err := read.Execute(context.Background(), args); !errors.Is(err, tools.ErrMemoryFenced) {
			t.Fatalf("workspace read of %s: want the memory fence's refusal, got %v", path, err)
		}
	}
	// A memory-directory alias must not swap B's notes into A's memory APIs
	// or make a new A conversation fall back to the account's notes.
	if err := os.Rename(dirA, dirA+"-saved"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(dirB, dirA); err != nil {
		t.Fatal(err)
	}
	if _, err := backend.MemoryNote(context.Background(), tools.MemoryNoteRequest{Action: "forget", Path: "only-b.md", Quote: quote}); !errors.Is(err, errMemoryOutside) {
		t.Fatalf("memory alias: %v", err)
	}
	aliased, err := m.createStudioConversation(a, &owner, ".")
	if err != nil {
		t.Fatal(err)
	}
	prompt, _ = aliased.buildSkillPrompt(m.skillViews(), "")
	if strings.Contains(prompt, "only-b.md") || strings.Contains(prompt, "only-account.md") {
		t.Fatalf("alias loaded foreign memory: %s", prompt)
	}
	if err := os.Remove(dirA); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(dirA+"-saved", dirA); err != nil {
		t.Fatal(err)
	}
}

func TestDeleteAgentRemovesMemory(t *testing.T) {
	m, server := agentMemoryTestManager(t, nil)
	a, other, linked := agentMemoryTestAgent(t, m, "Deleted"), agentMemoryTestAgent(t, m, "Kept"), agentMemoryTestAgent(t, m, "Linked")
	owners := []identity.Scope{identity.LocalScope("one"), identity.LocalScope("two")}
	var removed, kept []string
	for _, owner := range owners {
		dir := m.agentMemoryDir(&owner, a.ID)
		seedNote(t, dir, "note.md", memory.OriginDistill, "reviewed", "remembered")
		note, _ := memory.ReadNote(dir, "note.md")
		m.markReviewed(dir, note)
		removed = append(removed, dir, m.reviewedPath(dir))
		for _, suffix := range []string{".memory.json", ".prefs.json"} {
			p := filepath.Join(m.assistantDir(&owner), a.ID+suffix)
			if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, []byte("{}"), 0600); err != nil {
				t.Fatal(err)
			}
			removed = append(removed, p)
		}
		otherDir := m.agentMemoryDir(&owner, other.ID)
		seedNote(t, otherDir, "kept.md", memory.OriginSession, "", "kept")
		kept = append(kept, filepath.Join(otherDir, "kept.md"))
	}
	sess, err := m.createStudioConversation(a, &owners[0])
	if err != nil {
		t.Fatal(err)
	}
	deleteAgent := func(id string) {
		t.Helper()
		r := httptest.NewRequest(http.MethodDelete, "/api/manage/agents/"+id, strings.NewReader(studioDeleteCredentialBody(testAgentDeleteKey)))
		r.SetPathValue("aid", id)
		w := httptest.NewRecorder()
		server.handleStudioDelete(w, r)
		if w.Code != http.StatusNoContent {
			t.Fatalf("DELETE: %d %s", w.Code, w.Body)
		}
	}
	deleteAgent(a.ID)
	for _, p := range removed {
		if _, err := os.Lstat(p); !os.IsNotExist(err) {
			t.Fatalf("still exists %s: %v", p, err)
		}
	}
	for _, p := range kept {
		if _, err := os.Lstat(p); err != nil {
			t.Fatalf("other Agent affected: %v", err)
		}
	}
	// Neither a delayed distiller nor consolidation/state writes resurrect it.
	sess.distillMemory(context.Background(), sess.cfg, removed[0], []llm.Message{llm.UserText("remember")})
	m.applyConsolidation(&owners[0], a.ID, removed[0], []memoryProposalItem{{Kind: "add", Path: "again.md", Type: memory.NoteProject, Content: "again"}}, 0)
	if _, err := m.updateConsolidation(&owners[0], a.ID, func(*memoryConsolidation) error { return nil }); !errors.Is(err, ErrNotFound) {
		t.Fatalf("deleted state saved: %v", err)
	}
	if _, err := os.Lstat(removed[0]); !os.IsNotExist(err) {
		t.Fatalf("memory recreated: %v", err)
	}
	target := realTempDir(t)
	seedNote(t, target, "target.md", memory.OriginSession, "", "target")
	targetNote, _ := memory.ReadNote(target, "target.md")
	m.markReviewed(target, targetNote)
	link := m.agentMemoryDir(&owners[0], linked.ID)
	if err := os.MkdirAll(filepath.Dir(link), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	deleteAgent(linked.ID)
	if _, err := os.Lstat(link); !os.IsNotExist(err) {
		t.Fatalf("memory link survived: %v", err)
	}
	if _, err := memory.ReadNote(target, "target.md"); err != nil {
		t.Fatalf("symlink target changed: %v", err)
	}
	if _, err := os.Stat(m.reviewedPath(target)); err != nil {
		t.Fatalf("symlink target's reviewed summaries changed: %v", err)
	}
}

func TestStartupSweepBacksUpOrphanMemory(t *testing.T) {
	m, _ := agentMemoryTestManager(t, nil)
	live, deleted := agentMemoryTestAgent(t, m, "Live"), agentMemoryTestAgent(t, m, "Deleted")
	if err := m.studio.remove(deleted.ID); err != nil {
		t.Fatal(err)
	}
	owners := []*identity.Scope{nil, func() *identity.Scope { s := identity.LocalScope("sweep"); return &s }()}
	orphan := "ag_unknown"
	var moved, kept []string
	for _, owner := range owners {
		for _, id := range []string{live.ID, deleted.ID, orphan} {
			dir := m.agentMemoryDir(owner, id)
			seedNote(t, dir, "note.md", memory.OriginSession, "", id)
			if id == live.ID {
				kept = append(kept, dir)
				continue
			}
			moved = append(moved, dir)
			for _, suffix := range []string{".memory.json", ".prefs.json"} {
				p := filepath.Join(m.assistantDir(owner), id+suffix)
				if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(p, []byte(id), 0600); err != nil {
					t.Fatal(err)
				}
				moved = append(moved, p)
			}
		}
	}
	m.sweepOrphanMemory()
	backups, err := os.ReadDir(filepath.Join(m.cfg.SessionDir, "memory-backup"))
	if err != nil || len(backups) != 1 {
		t.Fatalf("backups: %v, %v", backups, err)
	}
	if _, err := time.Parse("20060102-150405", backups[0].Name()); err != nil {
		t.Fatal(err)
	}
	backup := filepath.Join(m.cfg.SessionDir, "memory-backup", backups[0].Name())
	for _, p := range moved {
		if _, err := os.Lstat(p); !os.IsNotExist(err) {
			t.Fatalf("orphan not moved %s: %v", p, err)
		}
		base := m.cfg.Cwd
		if strings.HasSuffix(p, ".json") {
			base = m.cfg.SessionDir
		}
		rel, _ := filepath.Rel(base, p)
		dst := filepath.Join(backup, rel)
		if strings.HasSuffix(p, ".json") {
			if _, err := os.ReadFile(dst); err != nil {
				t.Fatal(err)
			}
		} else if n, err := memory.ReadNote(dst, "note.md"); err != nil || strings.TrimSpace(n.Content) != filepath.Base(filepath.Dir(filepath.Dir(p))) {
			t.Fatalf("backup note %s: %+v %v", dst, n, err)
		}
	}
	for _, dir := range kept {
		if _, err := memory.ReadNote(dir, "note.md"); err != nil {
			t.Fatal(err)
		}
	}
	m.sweepOrphanMemory()
	if again, _ := os.ReadDir(filepath.Dir(backup)); len(again) != 1 {
		t.Fatalf("second sweep created a directory: %v", again)
	}
	// A failed sidecar move can be retried after its memory was moved already.
	left := filepath.Join(m.assistantDir(nil), "ag_retry.memory.json")
	if err := os.WriteFile(left, []byte("retry state"), 0600); err != nil {
		t.Fatal(err)
	}
	m.sweepOrphanMemory()
	if _, err := os.Lstat(left); !os.IsNotExist(err) {
		t.Fatalf("orphan state not retried: %v", err)
	}
	entries, _ := os.ReadDir(filepath.Dir(backup))
	found := false
	for _, entry := range entries {
		rel, _ := filepath.Rel(m.cfg.SessionDir, left)
		if data, err := os.ReadFile(filepath.Join(filepath.Dir(backup), entry.Name(), rel)); err == nil && string(data) == "retry state" {
			found = true
		}
	}
	if !found {
		t.Fatal("retry state was not backed up")
	}
	t.Run("empty or unreadable studio", func(t *testing.T) {
		root, sessions := realTempDir(t), realTempDir(t)
		studio, err := openStudioStore(sessions)
		if err != nil {
			t.Fatal(err)
		}
		bare := &Manager{cfg: Config{Cwd: root, SessionDir: sessions}, studio: studio}
		dir := memory.ProjectDir(filepath.Join(root, "agents", orphan))
		seedNote(t, dir, "keep.md", memory.OriginSession, "", "keep")
		bare.sweepOrphanMemory()
		bare.studio = nil
		bare.sweepOrphanMemory()
		if _, err := memory.ReadNote(dir, "keep.md"); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Lstat(filepath.Join(sessions, "memory-backup")); !os.IsNotExist(err) {
			t.Fatal("empty studio created a backup")
		}
	})
	t.Run("manager startup hook and repeat", func(t *testing.T) {
		cfg := m.cfg
		cfg.Cwd, cfg.SessionDir = realTempDir(t), realTempDir(t)
		studio, err := openStudioStore(cfg.SessionDir)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := studio.put("", studioInput{Name: "Live", Model: "k3", Status: "ready"}, 0); err != nil {
			t.Fatal(err)
		}
		dir := memory.ProjectDir(filepath.Join(cfg.Cwd, "agents", orphan))
		seedNote(t, dir, "note.md", memory.OriginSession, "", "orphan")
		for i := 0; i < 2; i++ {
			started, err := NewManager(cfg)
			if err != nil {
				t.Fatal(err)
			}
			started.Close()
			entries, err := os.ReadDir(filepath.Join(cfg.SessionDir, "memory-backup"))
			if err != nil || len(entries) != 1 {
				t.Fatalf("startup backups: %v %v", entries, err)
			}
		}
		if _, err := os.Lstat(dir); !os.IsNotExist(err) {
			t.Fatalf("startup left orphan: %v", err)
		}
	})
}

func TestAgentMemoryBudget(t *testing.T) {
	fake := &consolidationFake{analyzer: `{"notes":[],"conflicts":[]}`, organizer: `{"merge":[],"retire":[],"describe":[]}`}
	m, server := agentMemoryTestManager(t, fake)
	a := agentMemoryTestAgent(t, m, "Budget")
	sess, err := m.createStudioConversation(a, nil)
	if err != nil {
		t.Fatal(err)
	}
	dir := m.agentMemoryDir(nil, a.ID)
	seedNote(t, dir, "full.md", memory.OriginSession, "", strings.Repeat("x", memory.AgentBudgetBytes))
	sess.distillMemory(context.Background(), sess.cfg, dir, []llm.Message{llm.UserText("remember this")})
	if len(fake.shown()) != 0 {
		t.Fatal("full memory reached the distillation model")
	}
	state, err := m.loadConsolidation(nil, a.ID)
	if err != nil || state.BudgetDueAt == 0 {
		t.Fatal("full Agent not due for consolidation")
	}
	if written := writeDistilledNotes(dir, []distillNote{{Path: "extra.md", Content: "new"}}, nil, false); written != 0 {
		t.Fatal("distiller wrote past budget")
	}
	request := httptest.NewRequest(http.MethodPut, "/api/memory/notes?scope_id=agent:"+a.ID, strings.NewReader(`{"path":"new.md","type":"project","content":"new manual note"}`))
	w := httptest.NewRecorder()
	server.handleManagedMemoryNote(w, request)
	if w.Code != http.StatusRequestEntityTooLarge || !strings.Contains(w.Body.String(), `"error":"memory_budget_exceeded"`) {
		t.Fatalf("budget HTTP: %d %s", w.Code, w.Body)
	}
	if _, err := memory.ReadNote(dir, "new.md"); err == nil {
		t.Fatal("413 wrote the note")
	}
	// A full directory ignores the normal cadence, even without new sessions;
	// a recent failure still holds the retry interval.
	m.SetMemoryConsolidate(true)
	_, err = m.updateConsolidation(nil, a.ID, func(st *memoryConsolidation) error {
		st.LastRunAt, st.LastError, st.Failures = assistantNow(), "failed", 1
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	m.consolidationDue(context.Background())
	if len(fake.shown()) != 0 {
		t.Fatal("budget ignored consolidateRetry")
	}
	_, _ = m.updateConsolidation(nil, a.ID, func(st *memoryConsolidation) error { st.LastError, st.Failures = "", 0; return nil })
	m.consolidationDue(context.Background())
	if len(fake.shown()) != 1 {
		t.Fatalf("over-budget organizer calls = %v", fake.shown())
	}
	if bytes, _, _ := memory.Usage(dir); bytes > memory.AgentBudgetBytes {
		t.Fatalf("consolidation did not trim: %d", bytes)
	}
	seedNote(t, dir, "overflow.md", memory.OriginDistill, "", strings.Repeat("x", memory.AgentBudgetBytes))
	m.SetMemoryConsolidate(false)
	m.consolidationDue(context.Background())
	if bytes, _, _ := memory.Usage(dir); bytes > memory.AgentBudgetBytes {
		t.Fatalf("disabled schedule did not trim: %d", bytes)
	}
	t.Run("exact note limit is organized once and retained across reloads", func(t *testing.T) {
		b := agentMemoryTestAgent(t, m, "Note limit")
		sess, err := m.createStudioConversation(b, nil)
		if err != nil {
			t.Fatal(err)
		}
		dir := m.agentMemoryDir(nil, b.ID)
		for i := 0; i < memory.AgentMaxNotes; i++ {
			seedNote(t, dir, fmt.Sprintf("manual-%02d.md", i), memory.OriginManual, "", "kept")
		}
		before := len(fake.shown())
		sess.distillMemory(context.Background(), sess.cfg, dir, nil)
		state, err := m.loadConsolidation(nil, b.ID)
		if err != nil || state.BudgetDueAt == 0 {
			t.Fatalf("budget request not persisted: %+v %v", state, err)
		}
		w := httptest.NewRecorder()
		server.handleManagedMemoryNote(w, httptest.NewRequest(http.MethodPut, "/api/memory/notes?scope_id=agent:"+b.ID, strings.NewReader(`{"path":"extra.md","type":"project","content":"extra"}`)))
		if w.Code != http.StatusRequestEntityTooLarge {
			t.Fatalf("note count HTTP: %d %s", w.Code, w.Body)
		}
		m.SetMemoryConsolidate(true)
		m.consolidationDue(context.Background())
		m.consolidationDue(context.Background())
		if len(fake.shown()) != before+1 {
			t.Fatal("exact limit repeatedly bypassed cadence")
		}
		state, _ = m.loadConsolidation(nil, b.ID)
		if state.BudgetDueAt != 0 {
			t.Fatal("successful organization did not clear the budget request")
		}
	})
}

type memoryDeletionClient struct {
	entered, resume chan struct{}
	calls           atomic.Int32
}

func (*memoryDeletionClient) Model() string { return "fake" }
func (c *memoryDeletionClient) Stream(ctx context.Context, _ string, _ []llm.Message, _ []llm.ToolSchema, _ func(llm.Delta)) (llm.Response, error) {
	c.calls.Add(1)
	close(c.entered)
	select {
	case <-c.resume:
		return textTurn(`{"notes":[{"path":"late.md","content":"late"}]}`), nil
	case <-ctx.Done():
		return llm.Response{}, ctx.Err()
	}
}

func TestDeleteAgentDuringMemoryDistill(t *testing.T) {
	client := &memoryDeletionClient{entered: make(chan struct{}), resume: make(chan struct{})}
	m, server := agentMemoryTestManager(t, client)
	a := agentMemoryTestAgent(t, m, "Racing")
	sess, err := m.createStudioConversation(a, nil)
	if err != nil {
		t.Fatal(err)
	}
	dir := m.agentMemoryDir(nil, a.ID)
	done := make(chan struct{})
	go func() { defer close(done); sess.distillMemory(context.Background(), sess.cfg, dir, nil) }()
	select {
	case <-client.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("distiller did not start")
	}
	deleted := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		r := httptest.NewRequest(http.MethodDelete, "/api/manage/agents/"+a.ID, strings.NewReader(studioDeleteCredentialBody(testAgentDeleteKey)))
		r.SetPathValue("aid", a.ID)
		w := httptest.NewRecorder()
		server.handleStudioDelete(w, r)
		deleted <- w
	}()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, exists := m.studio.get(a.ID); !exists {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("Agent not deleted")
		}
		time.Sleep(time.Millisecond)
	}
	close(client.resume)
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("distiller stuck")
	}
	select {
	case w := <-deleted:
		if w.Code != http.StatusNoContent {
			t.Fatalf("delete: %d", w.Code)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("delete stuck")
	}
	if _, err := os.Lstat(dir); !os.IsNotExist(err) {
		t.Fatalf("late distillation recreated memory: %v", err)
	}
}
