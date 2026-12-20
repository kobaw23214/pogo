package web

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/memory"
	"github.com/yosukeno/pogo/tools"
)

func memoryCall(t *testing.T, h *harness, method, path, body string, code int) map[string]any {
	t.Helper()
	resp := h.do(method, path, body)
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != code {
		t.Fatalf("%s %s: %d %s", method, path, resp.StatusCode, raw)
	}
	var out map[string]any
	_ = json.Unmarshal(raw, &out)
	return out
}

func overviewScope(t *testing.T, view map[string]any, id string) map[string]any {
	t.Helper()
	scopes, _ := view["scopes"].([]any)
	for _, s := range scopes {
		if row, _ := s.(map[string]any); row["id"] == id {
			return row
		}
	}
	t.Fatalf("no scope %s in %v", id, view)
	return nil
}

// The switch is the owner's: off, a session built afterwards is not told about
// memory (so it neither reads nor is asked to write notes) and nothing is
// distilled when its run ends; on again, both come back. Notes are kept.
func TestTheMemorySwitchPausesReadingAndWriting(t *testing.T) {
	armMemoryAuto(t, true)
	h, cap := newStudioHarness(t, []llm.Response{
		textTurn("好的。"),
		textTurn("好的。"),
		distillTurn(`{"notes": []}`),
	}, func(c *Config) { c.Cwd = realTempDir(t); c.SessionDir = realTempDir(t) })
	agent := createStudioAgent(t, h, "记忆员", "记住结论", "ready")
	seedNote(t, h.mgr.agentMemoryDir(nil, agent.ID), "release.md", memory.OriginSession, "", "发布目录是 /srv/app。")

	if v := memoryCall(t, h, http.MethodPut, "/api/memory/paused", `{"paused":true}`, http.StatusOK); v["paused"] != true {
		t.Fatalf("paused = %v", v)
	}
	memoryCall(t, h, http.MethodPut, "/api/memory/paused", `{}`, http.StatusBadRequest)
	if v := memoryCall(t, h, http.MethodGet, "/api/memory/overview", "", http.StatusOK); v["paused"] != true {
		t.Fatalf("overview = %v", v)
	}
	paused := startStudioConversation(t, h, agent.ID)
	h.start(paused, "发布在哪").wait(t, EvRunEnd)
	time.Sleep(300 * time.Millisecond) // a distillation would have started by now
	systems, _, _, _ := cap.snapshot()
	if len(systems) != 1 || strings.Contains(systems[0], "<memory>") || strings.Contains(systems[0], "release.md") {
		t.Fatalf("paused: %d calls, memory in the prompt: %v", len(systems), len(systems) > 0 && strings.Contains(systems[0], "<memory>"))
	}
	if _, err := memory.ReadNote(h.mgr.agentMemoryDir(nil, agent.ID), "release.md"); err != nil {
		t.Fatalf("pausing touched the notes: %v", err)
	}

	memoryCall(t, h, http.MethodPut, "/api/memory/paused", `{"paused":false}`, http.StatusOK)
	on := startStudioConversation(t, h, agent.ID)
	h.start(on, "发布在哪").wait(t, EvRunEnd)
	deadline := time.Now().Add(5 * time.Second)
	for {
		systems, _, _, _ = cap.snapshot()
		if len(systems) == 3 || time.Now().After(deadline) {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if len(systems) != 3 || !strings.Contains(systems[1], "<memory>") || !strings.Contains(systems[1], "release.md") {
		t.Fatalf("on again: %d calls, memory in the prompt: %v", len(systems), len(systems) > 1 && strings.Contains(systems[1], "<memory>"))
	}
	// A restart reads the switch from disk.
	h.mgr.consolidation.paused.Clear()
	if h.mgr.MemoryPaused(nil) {
		t.Fatal("the switch did not persist")
	}
}

// Paused, no consolidation runs: neither the schedule nor a manual one.
func TestAPausedMemoryIsNotConsolidated(t *testing.T) {
	noCatalogCache(t)
	h, fake := newConsolidationHarness(t)
	a := createStudioAgent(t, h, "Assistant", "", "ready")
	seedNote(t, h.mgr.agentMemoryDir(nil, a.ID), "notes.md", memory.OriginDistill, "", "旧笔记")
	if err := h.mgr.setMemoryPaused(nil, true); err != nil {
		t.Fatal(err)
	}
	memoryCall(t, h, http.MethodPost, "/api/memory/consolidate?scope_id=agent%3A"+a.ID, "", http.StatusConflict)
	if err := h.mgr.consolidateMemory(context.Background(), nil, a.ID, h.mgr.agentMemoryDir(nil, a.ID), false); err != errMemoryPaused {
		t.Fatalf("consolidate while paused: %v", err)
	}
	h.mgr.SetMemoryConsolidate(true)
	h.mgr.consolidationDue(context.Background())
	if seen := fake.shown(); len(seen) != 0 {
		t.Fatalf("a paused memory was consolidated: %v", seen)
	}
}

// The page shows each memory by how much it holds, never what, and the
// preferences whole; a preference deleted there is gone for the assistant too.
func TestTheOverviewListsPreferencesAndCountsTheRest(t *testing.T) {
	noCatalogCache(t)
	h, _ := newAssistantHarness(t)
	a := createStudioAgent(t, h, "Assistant", "", "ready")
	router := ensureRouter(t, h, a.ID)
	studioAsk(t, h, router, "以后周报都用三段式：本周完成、遇到的问题、下周计划。")
	dir := h.mgr.agentMemoryDir(nil, a.ID)
	seedNote(t, dir, "release.md", memory.OriginSession, "", "发布目录是 /srv/app。")
	seedNote(t, dir, "deploy-notes.md", memory.OriginConsolidated, "", "部署前先跑 make check。")

	scope := "agent:" + a.ID
	view := memoryCall(t, h, http.MethodGet, "/api/memory/overview", "", http.StatusOK)
	row := overviewScope(t, view, scope)
	prefs, _ := row["prefs"].([]any)
	if row["notes"] != float64(2) || row["modified"] == "" || len(prefs) != 1 {
		t.Fatalf("row = %v", row)
	}
	if p, _ := prefs[0].(map[string]any); p["id"] != "weekly-report" || p["title"] != "周报格式" || !strings.Contains(p["quote"].(string), "以后周报都用三段式") {
		t.Fatalf("preference = %v", p)
	}
	if strings.Contains(mustJSON(t, view), "/srv/app") {
		t.Fatalf("the overview carries a note's content: %v", view)
	}

	q := "/api/memory/preferences?scope_id=agent%3A" + a.ID
	memoryCall(t, h, http.MethodDelete, q+"&id=Bad_Id", "", http.StatusBadRequest)
	memoryCall(t, h, http.MethodDelete, q+"&id=weekly-report", "", http.StatusNoContent)
	memoryCall(t, h, http.MethodDelete, q+"&id=weekly-report", "", http.StatusNotFound)
	if _, err := memory.ReadNote(dir, "pref-weekly-report.md"); err == nil {
		t.Fatal("the preference's note is still there")
	}
	if prompt := routerPrompt(h, router); strings.Contains(prompt, "standing preferences") {
		t.Fatalf("a deleted preference is listed:\n%s", prompt)
	}
	if row := overviewScope(t, memoryCall(t, h, http.MethodGet, "/api/memory/overview", "", http.StatusOK), scope); len(row["prefs"].([]any)) != 0 || row["notes"] != float64(2) {
		t.Fatalf("after the delete: %v", row)
	}
	events, _ := os.ReadFile(filepath.Join(h.mgr.assistantDir(nil), a.ID+".events.jsonl"))
	if !strings.Contains(string(events), `"by":"page"`) {
		t.Fatalf("events:\n%s", events)
	}
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// Clearing an Agent's memory removes every note, file and kept version but the
// preferences in force, and what the host recorded about those notes; it waits
// for a consolidation that is running.
func TestClearingMemoryKeepsPreferencesAndForgetsTheRest(t *testing.T) {
	noCatalogCache(t)
	h, _ := newAssistantHarness(t)
	a := createStudioAgent(t, h, "Assistant", "", "ready")
	router := ensureRouter(t, h, a.ID)
	studioAsk(t, h, router, "以后周报都用三段式：本周完成、遇到的问题、下周计划。")
	dir := h.mgr.agentMemoryDir(nil, a.ID)
	seedNote(t, dir, "release.md", memory.OriginSession, "发布目录", "发布目录是 /srv/app。")
	seedNote(t, dir, "release.md", memory.OriginSession, "发布目录", "发布目录是 /srv/app，构建用 make build。") // a kept version
	note, _ := memory.ReadNote(dir, "release.md")
	h.mgr.markReviewed(dir, note)
	if err := os.MkdirAll(filepath.Join(dir, "drafts"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "drafts", "x.txt"), []byte("草稿"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := h.mgr.updateConsolidation(nil, a.ID, func(st *memoryConsolidation) error {
		st.LastRunAt = assistantNow()
		st.Proposal = &memoryProposal{ID: "mp_1", Items: []memoryProposalItem{{Kind: "update", Path: "release.md", Content: "发布目录是 /srv/app。", Status: "applied"}}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	scope := "agent%3A" + a.ID
	p, _ := h.mgr.consolidationPath(nil, a.ID)
	h.mgr.consolidation.running.Store(p, struct{}{})
	memoryCall(t, h, http.MethodPost, "/api/memory/clear?scope_id="+scope, "", http.StatusConflict)
	h.mgr.consolidation.running.Delete(p)

	if v := memoryCall(t, h, http.MethodPost, "/api/memory/clear?scope_id="+scope, "", http.StatusOK); v["removed"] != float64(1) {
		t.Fatalf("clear = %v", v)
	}
	entries, _ := os.ReadDir(dir)
	var left []string
	for _, e := range entries {
		left = append(left, e.Name())
	}
	if strings.Join(left, ",") != "pref-weekly-report.md" {
		t.Fatalf("left in the directory: %v", left)
	}
	if h.mgr.reviewedDescription(dir, "release.md") != "" {
		t.Fatal("the cleared note's summary is still vouched for")
	}
	if h.mgr.reviewedDescription(dir, "pref-weekly-report.md") == "" {
		t.Fatal("the preference lost its summary")
	}
	st, _ := h.mgr.loadConsolidation(nil, a.ID)
	if st.Proposal != nil || st.LastRunAt == "" {
		t.Fatalf("consolidation state = %+v", st)
	}
	if prompt := routerPrompt(h, router); !strings.Contains(prompt, "周报格式") {
		t.Fatalf("the preference is gone from the assistant:\n%s", prompt)
	}
	events, _ := os.ReadFile(filepath.Join(h.mgr.assistantDir(nil), a.ID+".events.jsonl"))
	if !strings.Contains(string(events), `"kind":"memory_cleared"`) || strings.Contains(string(events), "/srv/app") {
		t.Fatalf("events:\n%s", events)
	}
	memoryCall(t, h, http.MethodPost, "/api/memory/clear?scope_id=agent%3Anobody", "", http.StatusNotFound)
}

// "That is wrong" or "forget that", said to the assistant, changes memory there
// and then — on the user's own words only.
func TestTheAssistantCorrectsMemoryOnTheUsersWord(t *testing.T) {
	noCatalogCache(t)
	h, _ := newAssistantHarness(t)
	a := createStudioAgent(t, h, "Assistant", "", "ready")
	router := ensureRouter(t, h, a.ID)
	dir := h.mgr.agentMemoryDir(nil, a.ID)
	seedNote(t, dir, "release.md", memory.OriginSession, "发布目录 /srv/app", "发布目录是 /srv/app。\n构建用 make build。")
	seedNote(t, dir, "old-habit.md", memory.OriginConsolidated, "", "周报用表格。")

	// End to end: the Router calls the tool itself.
	studioAsk(t, h, router, "发布目录记错了，现在是 /srv/app2")
	if got := noteText(t, dir, "release.md"); !strings.Contains(got, "发布目录是 /srv/app2。") || !strings.Contains(got, "make build") {
		t.Fatalf("release.md = %q", got)
	}
	if d := h.mgr.reviewedDescription(dir, "release.md"); d != "发布目录 /srv/app2，构建用 make build" {
		t.Fatalf("summary = %q", d)
	}

	b, ok := h.mgr.assistantMemoryNotes(h.session(router), &studioAssistantRole{Role: assistantRoleRouter}, nil).(*assistantMemoryBackend)
	if !ok {
		t.Fatal("the Router has no memory backend")
	}
	ctx := context.Background()
	forget := tools.MemoryNoteRequest{Action: "forget", Path: "old-habit.md", Quote: "记忆测试：周报不用表格了，忘掉那条"}
	if _, err := b.MemoryNote(ctx, forget); err == nil || !strings.Contains(err.Error(), "not in the user's recent messages") {
		t.Fatalf("an unsaid quote: %v", err)
	}
	studioAsk(t, h, router, "记忆测试：周报不用表格了，忘掉那条")
	for _, bad := range []tools.MemoryNoteRequest{
		{Action: "edit", Path: "release.md", Old: "不存在的一段", New: "x", Quote: "周报不用表格了"},
		{Action: "edit", Path: "release.md", Old: "发布目录是 /srv/app2。\n构建用 make build。", New: "", Quote: "周报不用表格了"}, // nothing left
		{Action: "forget", Path: "pref-weekly-report.md", Quote: "周报不用表格了"},
		{Action: "forget", Path: "missing.md", Quote: "周报不用表格了"},
	} {
		if _, err := b.MemoryNote(ctx, bad); err == nil {
			t.Fatalf("accepted %+v", bad)
		}
	}
	if out, err := b.MemoryNote(ctx, tools.MemoryNoteRequest{Action: "forget", Path: "old-habit.md", Quote: "周报不用表格了"}); err != nil || !strings.Contains(out, "Deleted old-habit.md") {
		t.Fatalf("forget: %q %v", out, err)
	}
	if _, err := memory.ReadNote(dir, "old-habit.md"); err == nil {
		t.Fatal("the note is still there")
	}

	// Paused, nothing changes.
	if err := h.mgr.setMemoryPaused(nil, true); err != nil {
		t.Fatal(err)
	}
	if _, err := b.MemoryNote(ctx, tools.MemoryNoteRequest{Action: "forget", Path: "release.md", Quote: "周报不用表格了"}); err == nil || !strings.Contains(err.Error(), "turned off") {
		t.Fatalf("while paused: %v", err)
	}
	events, _ := os.ReadFile(filepath.Join(h.mgr.assistantDir(nil), a.ID+".events.jsonl"))
	if !strings.Contains(string(events), `"kind":"memory_note_edited"`) || !strings.Contains(string(events), `"kind":"memory_note_forgotten"`) {
		t.Fatalf("events:\n%s", events)
	}
}

func TestMemoryNoteToolChecksItsArguments(t *testing.T) {
	for _, raw := range []string{
		`{"action":"edit","path":"a.md","quote":"改一下"}`,
		`{"action":"edit","path":"a.md","old_text":"  ","quote":"改一下"}`,
		`{"action":"forget","path":"a.md","old_text":"x","quote":"忘掉"}`,
		`{"action":"forget","path":"../a.md","quote":"忘掉"}`,
		`{"action":"forget","path":"a.md"}`,
		`{"action":"drop","path":"a.md","quote":"忘掉"}`,
		`{"action":"forget","path":"a.md","quote":"忘掉","extra":1}`,
	} {
		if _, err := (&tools.MemoryNote{}).Execute(context.Background(), json.RawMessage(raw)); err == nil {
			t.Fatalf("accepted %s", raw)
		}
	}
	if _, err := (&tools.MemoryNote{}).Execute(context.Background(), json.RawMessage(`{"action":"forget","path":"a.md","quote":"忘掉"}`)); err == nil || !strings.Contains(err.Error(), "not available") {
		t.Fatalf("no backend: %v", err)
	}
}
