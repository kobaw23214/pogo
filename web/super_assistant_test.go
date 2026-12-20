package web

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yosukeno/pogo/config"
	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/tools"
)

// superFakeClient answers the account's assistant by its system prompt, a
// conversation carrying one of its items by the brief, and anything else
// plainly. They run concurrently, so a turn-ordered script cannot serve.
type superFakeClient struct {
	model string
	log   *assistantFakeLog
	// systems: what the assistant's requests told it — the system prompt and
	// the newest state note, where the runtime sections now travel.
	mu      sync.Mutex
	systems []string
}

func (c *superFakeClient) Model() string { return c.model }

func (c *superFakeClient) Stream(ctx context.Context, system string, history []llm.Message, schemas []llm.ToolSchema, onDelta func(llm.Delta)) (llm.Response, error) {
	role := "other"
	switch {
	case strings.Contains(system, "Your role: the user's own assistant"):
		role = "super"
		c.mu.Lock()
		c.systems = append(c.systems, system+"\n\n"+currentStateNote(history))
		c.mu.Unlock()
	case slices.ContainsFunc(history, func(m llm.Message) bool { return strings.Contains(studioMessageText(m), "助理转来的任务") }):
		role = "worker"
	}
	last := history[len(history)-1]
	lastText := studioMessageText(last)
	toolResult := false
	for _, b := range last.Content {
		if b.Type == llm.BlockToolResult {
			toolResult = true
			lastText = b.Text
		}
	}
	c.log.record(role, schemas, lastText)
	switch {
	case role == "super" && toolResult:
		return textTurn("已交给写作。"), nil
	case role == "super" && strings.Contains(lastText, bgNotificationMarker):
		return textTurn("写作写好了周报。"), nil
	case role == "super" && strings.Contains(lastText, "交给写作"):
		return toolTurn("work_item", `{"action":"start","agent":"写作","title":"写周报","objective":"写 notes/weekly.md","constraints":"只写 notes/weekly.md"}`), nil
	case role == "super" && strings.Contains(lastText, "交给不存在的"):
		return toolTurn("work_item", `{"action":"start","agent":"画图","title":"画图","objective":"画一张图"}`), nil
	case role == "worker":
		return textTurn("写好了 notes/weekly.md"), nil
	}
	return textTurn("好的"), nil
}

func (c *superFakeClient) lastSystem() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.systems) == 0 {
		return ""
	}
	return c.systems[len(c.systems)-1]
}

func newSuperHarness(t *testing.T) (*harness, *superFakeClient) {
	t.Helper()
	fake := &superFakeClient{log: &assistantFakeLog{schemas: map[string][][]string{}, seen: map[string][]string{}}}
	h := newHarness(t, scriptedTurns(textTurn("unused")), func(c *Config) {
		var err error
		if c.Cwd, err = filepath.EvalSymlinks(c.Cwd); err != nil {
			t.Fatal(err)
		}
		if c.SessionDir, err = filepath.EvalSymlinks(c.SessionDir); err != nil {
			t.Fatal(err)
		}
		c.NewClient = func(rc config.Resolved, _ func(llm.RetryInfo)) llm.Client {
			fake.model = rc.Model
			return fake
		}
	})
	return h, fake
}

type superEnsured struct {
	AgentID   string `json:"agent_id"`
	SessionID string `json:"session_id"`
}

func ensureSuper(t *testing.T, h *harness) superEnsured {
	t.Helper()
	resp := h.do(http.MethodPost, "/api/me/assistant", "")
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(resp.Body)
		t.Fatalf("ensure: %d (%s)", resp.StatusCode, msg)
	}
	var out superEnsured
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil || out.AgentID == "" || out.SessionID == "" {
		t.Fatalf("ensure: %v %+v", err, out)
	}
	return out
}

type superStatusBody struct {
	AgentID   string            `json:"agent_id"`
	SessionID string            `json:"session_id"`
	Items     []superStatusItem `json:"items"`
}

func superStatus(t *testing.T, h *harness) superStatusBody {
	t.Helper()
	resp := h.do(http.MethodGet, "/api/me/assistant", "")
	defer resp.Body.Close()
	var out superStatusBody
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestSuperAssistantHandsWorkToTheRightAgent(t *testing.T) {
	// The conversation list is coalesced across a turn's requests; the notice
	// run comes within that window here.
	ttl := assistantCatalogTTL
	assistantCatalogTTL = 0
	t.Cleanup(func() { assistantCatalogTTL = ttl })
	h, fake := newSuperHarness(t)
	writer := createStudioAgent(t, h, "写作", "write things", "ready")
	research := createStudioAgent(t, h, "研究", "look things up", "ready")

	got := ensureSuper(t, h)
	if again := ensureSuper(t, h); again != got {
		t.Fatalf("a second ensure made another assistant: %+v vs %+v", again, got)
	}
	if b, ok := h.mgr.studio.binding(got.SessionID); !ok || !superRole(b.Assistant) || b.Agent.ID != got.AgentID {
		t.Fatalf("assistant binding = %+v", b)
	}
	if mode := h.session(got.SessionID).policy.State().Mode; mode != string(ModeAuto) {
		t.Fatalf("operator's assistant policy = %q, want auto", mode)
	}
	// The definition is hidden from every Agent list.
	for _, a := range h.mgr.studio.list(true) {
		if a.ID == got.AgentID {
			t.Fatal("the assistant's definition is listed among the Agents")
		}
	}
	if !h.mgr.studio.isSuper(got.AgentID) {
		t.Fatal("the definition is not marked as the account's assistant")
	}

	studioAsk(t, h, got.SessionID, "把周报交给写作")

	// The item runs in a new, ordinary conversation of 写作, its answer is the
	// report, and the assistant is told once.
	var items []superStatusItem
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		items = superStatus(t, h).Items
		if len(items) == 1 && items[0].State == "done" && items[0].LastReport != nil {
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	if len(items) != 1 || items[0].ID != "s1" || items[0].AgentID != writer.ID || items[0].AgentName != "写作" || items[0].State != "done" ||
		items[0].LastReport == nil || items[0].LastReport.Summary != "写好了 notes/weekly.md" {
		t.Fatalf("items = %+v", items)
	}
	worker := items[0].WorkerSessionID
	if b, ok := h.mgr.studio.binding(worker); !ok || b.Agent.ID != writer.ID || b.Assistant != nil {
		t.Fatalf("the work went to %+v", b)
	}
	var seen []string
	for time.Now().Before(deadline) {
		if _, seen = fake.log.get("super"); len(seen) >= 3 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	time.Sleep(100 * time.Millisecond) // a second notice would have started by now
	if _, seen = fake.log.get("super"); len(seen) != 3 || !strings.Contains(seen[2], "Work item: s1") || !strings.Contains(seen[2], `Agent: "写作"`) ||
		!strings.Contains(seen[2], "Conversation: "+worker) || !strings.Contains(seen[2], "A work item's run completed") {
		t.Fatalf("assistant calls = %q, want the request, the tool result and one notice", seen)
	}
	// The notice names the item's folder from the account's root, where the
	// assistant's file tools start.
	if !strings.Contains(seen[2], `Its folder, from your space: "agents/`+writer.ID+`"`) {
		t.Errorf("notice lacks the folder: %q", seen[2])
	}
	_, workerSeen := fake.log.get("worker")
	if len(workerSeen) == 0 || !strings.Contains(workerSeen[0], "助理转来的任务 s1") || !strings.Contains(workerSeen[0], "只写 notes/weekly.md") {
		t.Fatalf("brief = %q", workerSeen)
	}

	// The operator's assistant combines its coordination tools with scoped bash.
	schemas, _ := fake.log.get("super")
	for _, want := range []string{"work_item", "sessions_list", "session_read", "session_recall", "preference", "memory_note", "read", "grep", "bash"} {
		if !slices.Contains(schemas[0], want) {
			t.Errorf("assistant lacks %s: %v", want, schemas[0])
		}
	}
	for _, banned := range []string{"write", "edit", "subagent", "browser", "web_service"} {
		if slices.Contains(schemas[0], banned) {
			t.Errorf("assistant has %s: %v", banned, schemas[0])
		}
	}

	// Its runtime sections: the Agents with what they can do, the account's
	// conversations with their Agent, and the board.
	system := fake.lastSystem()
	for _, want := range []string{"# Agents", "写作 (id " + writer.ID + ")", "研究 (id " + research.ID + ")", "# Conversations", "写作 · ", "s1 [done] 写周报 — 写作"} {
		if !strings.Contains(system, want) {
			t.Errorf("runtime prompt lacks %q", want)
		}
	}
	if strings.Contains(system, "("+got.AgentID+")") {
		t.Error("the assistant lists itself among the Agents")
	}

	// Assistant mode's per-Agent ledger of 写作 is untouched.
	if own := assistantItems(t, h, writer.ID); len(own) != 0 {
		t.Fatalf("写作's assistant-mode ledger = %+v", own)
	}
}

func TestSuperAssistantRefusesAnUnknownAgent(t *testing.T) {
	h, fake := newSuperHarness(t)
	createStudioAgent(t, h, "写作", "write things", "ready")
	got := ensureSuper(t, h)
	studioAsk(t, h, got.SessionID, "交给不存在的画图 Agent")
	_, seen := fake.log.get("super")
	if len(seen) < 2 || !strings.Contains(seen[1], `no Agent "画图" among the user's Agents; pick one of: 写作`) {
		t.Fatalf("tool result = %q", seen)
	}
	if items := superStatus(t, h).Items; len(items) != 0 {
		t.Fatalf("an item was started: %+v", items)
	}
}

// The assistant sees the account's conversations with every Agent and reads
// any of them; the list narrows by Agent.
func TestSuperAssistantReadsConversationsAcrossAgents(t *testing.T) {
	h, _ := newSuperHarness(t)
	writer := createStudioAgent(t, h, "写作", "write things", "ready")
	research := createStudioAgent(t, h, "研究", "look things up", "ready")
	open := func(a studioAgent, prompt string) string {
		t.Helper()
		sess, err := h.mgr.createStudioConversation(a, nil)
		if err != nil {
			t.Fatal(err)
		}
		studioAsk(t, h, sess.ID, prompt)
		return sess.ID
	}
	w := open(writer, "天坛周报的初稿")
	r := open(research, "查一下天坛门票")
	got := ensureSuper(t, h)

	b := &superSessionsBackend{m: h.mgr, router: got.SessionID}
	all, err := b.List(context.Background(), tools.SessionsListRequest{Limit: 30})
	if err != nil || !strings.Contains(all, w) || !strings.Contains(all, r) || !strings.Contains(all, "— 写作 —") || !strings.Contains(all, "— 研究 —") || strings.Contains(all, got.SessionID) {
		t.Fatalf("list = %q (%v)", all, err)
	}
	only, err := b.List(context.Background(), tools.SessionsListRequest{Limit: 30, Agent: "研究"})
	if err != nil || !strings.Contains(only, r) || strings.Contains(only, w) {
		t.Fatalf("list with 研究 = %q (%v)", only, err)
	}
	read, err := b.Read(context.Background(), tools.SessionReadRequest{SessionID: w})
	if err != nil || !strings.HasPrefix(read, "Agent: 写作\n") || !strings.Contains(read, "天坛周报的初稿") {
		t.Fatalf("read = %q (%v)", read, err)
	}
	if _, err := b.Read(context.Background(), tools.SessionReadRequest{SessionID: got.SessionID}); err == nil {
		t.Fatal("the assistant read its own conversation as another")
	}
	rec := &superRecallBackend{m: h.mgr, router: got.SessionID}
	hits, err := rec.Recall(context.Background(), "门票", 8)
	if err != nil || !strings.Contains(hits, "研究 · ") || !strings.Contains(hits, r) {
		t.Fatalf("recall = %q (%v)", hits, err)
	}
}

// The definition stays with its account and its one conversation.
func TestSuperAssistantDefinitionIsTheAccountsOwn(t *testing.T) {
	h := newMultiuserHarness(t, scriptedTurns(textTurn("ok")))
	alice, bob := h.alice(t), h.bob(t)
	resp := h.doAs(alice, http.MethodPost, "/api/me/assistant", "")
	var got superEnsured
	if err := json.NewDecoder(resp.Body).Decode(&got); err != nil || resp.StatusCode != http.StatusOK || got.AgentID == "" {
		t.Fatalf("ensure: %d %v %+v", resp.StatusCode, err, got)
	}
	resp.Body.Close()
	status := func(bearer, method, path string) int {
		t.Helper()
		resp := h.doAs(bearer, method, path, "")
		resp.Body.Close()
		return resp.StatusCode
	}
	if code := status(bob, http.MethodGet, "/api/apps/"+got.AgentID); code != http.StatusNotFound {
		t.Fatalf("bob reads alice's assistant: %d", code)
	}
	if code := status(alice, http.MethodGet, "/api/apps/"+got.AgentID); code != http.StatusOK {
		t.Fatalf("alice reads her assistant: %d", code)
	}
	for _, path := range []string{"/api/apps/" + got.AgentID + "/sessions", "/api/apps/" + got.AgentID + "/assistant"} {
		if code := status(alice, http.MethodPost, path); code != http.StatusForbidden {
			t.Fatalf("POST %s = %d, want 403", path, code)
		}
	}
	// Bob's own is another one; nobody's appears in an Agent list.
	resp = h.doAs(bob, http.MethodPost, "/api/me/assistant", "")
	var bobs superEnsured
	_ = json.NewDecoder(resp.Body).Decode(&bobs)
	resp.Body.Close()
	if bobs.AgentID == "" || bobs.AgentID == got.AgentID || bobs.SessionID == got.SessionID {
		t.Fatalf("bob's assistant = %+v, alice's = %+v", bobs, got)
	}
	bobAssistant := h.session(bobs.SessionID)
	if mode := bobAssistant.policy.State().Mode; mode != string(ModeStandard) {
		t.Fatalf("non-operator assistant policy = %q, want standard", mode)
	}
	if _, ok := bobAssistant.agent.Tool("bash"); ok {
		t.Fatal("non-operator assistant acquired bash")
	}
	for _, bearer := range []string{alice, bob, h.token} {
		resp := h.doAs(bearer, http.MethodGet, "/api/manage/agents", "")
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if strings.Contains(string(body), got.AgentID) || strings.Contains(string(body), bobs.AgentID) {
			t.Fatalf("an assistant is listed among the Agents: %s", body)
		}
	}
}
