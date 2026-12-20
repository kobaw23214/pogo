package web

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yosukeno/pogo/config"
	"github.com/yosukeno/pogo/llm"
)

// The account's assistant ("我的助理") runs on the workspace's default model —
// the one the Models page sets — and each of its conversations may switch to
// any model the Models page has connected. Two reports of 2026-12-04: a new
// default did not reach the assistant, and the assistant offered one model.
// Every provider here is a stand-in; no key in them reaches anything.

// assistantLabKey is the key variable of the stand-in provider "lab", left
// empty: its model is on the Models page and not connected yet.
const assistantLabKey = "POGO_TEST_ASSISTANT_LAB_KEY"

// assistantModelProviders says which stand-in provider each model is on; a
// model not named here is corp's.
var assistantModelProviders = map[string]string{"k3": "kimi", "lab-1": "lab", "stub-1": "stub"}

// assistantModelsFile is a providers.json as the Models page saves it, made of
// stand-ins: kimi (the harness sets its key), corp (it needs none), lab (its
// key is not set) and stub, the installation's placeholder.
func assistantModelsFile(def string, models ...string) string {
	list := make([]map[string]any, 0, len(models))
	for _, id := range models {
		provider := assistantModelProviders[id]
		if provider == "" {
			provider = "corp"
		}
		list = append(list, map[string]any{"id": id, "provider": provider, "context_window": 131072})
	}
	raw, err := json.Marshal(map[string]any{
		"default": def,
		"providers": map[string]any{
			"kimi": map[string]any{"base_url": "https://kimi.example/v1", "key_env": "KIMI_API_KEY"},
			"corp": map[string]any{"base_url": "https://llm.corp.example/v1"},
			"lab":  map[string]any{"base_url": "https://lab.example/v1", "key_env": assistantLabKey},
			"stub": map[string]any{"base_url": "http://10.0.0.1:8080/v1", "placeholder": true},
		},
		"models": list,
	})
	if err != nil {
		panic(err)
	}
	return string(raw)
}

// useAssistantModels points the configuration at a file holding raw and loads
// it, as a server started with that file would.
func useAssistantModels(t *testing.T, raw string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "providers.json")
	t.Setenv("POGO_CONFIG", path)
	t.Setenv(assistantLabKey, "")
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := config.Reload(); err != nil {
		t.Fatal(err)
	}
}

type requester func(method, path, body string) *http.Response

// saveModelsPage saves raw the way the Models page does, as an administrator,
// and wants every conversation it touched to have followed (no warning).
func saveModelsPage(t *testing.T, do requester, raw string) {
	t.Helper()
	put, _ := json.Marshal(map[string]any{"raw": raw})
	resp := do(http.MethodPut, "/api/config", string(put))
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	var saved struct {
		OK       bool     `json:"ok"`
		Warnings []string `json:"warnings"`
	}
	if err := json.Unmarshal(body, &saved); err != nil || resp.StatusCode != http.StatusOK || !saved.OK {
		t.Fatalf("saving the Models page: %d %s", resp.StatusCode, body)
	}
	if len(saved.Warnings) != 0 {
		t.Fatalf("the save warned %q; every conversation should have followed", saved.Warnings)
	}
}

// assistantModelState is a conversation's model and the models it may switch
// to, as its page reads them.
type assistantModelState struct {
	Model  string   `json:"model"`
	Models []string `json:"models"`
}

// conversationModels reads the capabilities the page reads first: what the
// server has the conversation on, without the page asking it to sync.
func conversationModels(t *testing.T, do requester, agentID, sid string) assistantModelState {
	t.Helper()
	resp := do(http.MethodGet, "/api/apps/"+agentID+"/sessions/"+sid+"/capabilities", "")
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	var got assistantModelState
	if err := json.Unmarshal(body, &got); err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("capabilities: %d %s", resp.StatusCode, body)
	}
	return got
}

// openedModels is the page's own step on opening a conversation (useCatalogs:
// model_sync): it asks the server to bring the conversation to its Agent's
// model policy, loading it if it is not in memory, and shows the answer.
func openedModels(t *testing.T, do requester, agentID, sid string) assistantModelState {
	t.Helper()
	resp := do(http.MethodPost, "/api/apps/"+agentID+"/sessions/"+sid+"/model-config/sync", "")
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	var got assistantModelState
	if err := json.Unmarshal(body, &got); err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("model sync: %d %s", resp.StatusCode, body)
	}
	return got
}

// assistantAnswers notes the model of every request the assistant itself
// makes: which model answered it.
type assistantAnswers struct {
	mu     sync.Mutex
	models []string
}

func (a *assistantAnswers) last() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.models) == 0 {
		return ""
	}
	return a.models[len(a.models)-1]
}

type modelNotingClient struct {
	model   string
	answers *assistantAnswers
}

func (c *modelNotingClient) Model() string { return c.model }

func (c *modelNotingClient) Stream(ctx context.Context, system string, history []llm.Message, schemas []llm.ToolSchema, onDelta func(llm.Delta)) (llm.Response, error) {
	if strings.Contains(system, "Your role: the user's own assistant") {
		c.answers.mu.Lock()
		c.answers.models = append(c.answers.models, c.model)
		c.answers.mu.Unlock()
	}
	return textTurn("好的"), nil
}

func newAssistantModelHarness(t *testing.T) (*harness, *assistantAnswers) {
	t.Helper()
	answers := &assistantAnswers{}
	h := newHarness(t, scriptedTurns(textTurn("unused")), func(c *Config) {
		var err error
		if c.Cwd, err = filepath.EvalSymlinks(c.Cwd); err != nil {
			t.Fatal(err)
		}
		if c.SessionDir, err = filepath.EvalSymlinks(c.SessionDir); err != nil {
			t.Fatal(err)
		}
		c.NewClient = func(rc config.Resolved, _ func(llm.RetryInfo)) llm.Client {
			return &modelNotingClient{model: rc.Model, answers: answers}
		}
	})
	return h, answers
}

// openAgentConversation opens a conversation with one of the user's Agents.
func openAgentConversation(t *testing.T, h *harness, agentID string) string {
	t.Helper()
	resp := h.do(http.MethodPost, "/api/apps/"+agentID+"/sessions", `{}`)
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	var out struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(body, &out); err != nil || resp.StatusCode != http.StatusCreated || out.ID == "" {
		t.Fatalf("opening a conversation with %s: %d %s", agentID, resp.StatusCode, body)
	}
	return out.ID
}

// Report 1: the administrator chose another default on the Models page and
// the assistant stayed on the model the server had started with. The default
// is the assistant's: its definition and its open conversation are on a new
// one at once, without a restart, and so is the conversation when it was out
// of memory and is opened again. An Agent of the user's own making keeps the
// model its owner gave it, and so do its conversations.
func TestAssistantFollowsTheWorkspaceDefaultModel(t *testing.T) {
	h, answered := newAssistantModelHarness(t)
	all := []string{"k3", "qwen", "qwen-max", "lab-1", "stub-1"}
	useAssistantModels(t, assistantModelsFile("k3", all...))
	got := ensureSuper(t, h)
	if a, _ := h.mgr.studio.get(got.AgentID); a.Model != "k3" {
		t.Fatalf("the assistant's model = %q, want the default, k3", a.Model)
	}

	// One of the user's own Agents, on k3 with qwen allowed, and a
	// conversation with it.
	body := studioAgentBody("写作", "写东西。", "ready")
	body["models"] = []string{"k3", "qwen"}
	resp := h.do(http.MethodPost, "/api/manage/agents", studioBody(body))
	var own studioAgent
	if err := json.NewDecoder(resp.Body).Decode(&own); err != nil || resp.StatusCode != http.StatusCreated {
		t.Fatalf("creating the user's own Agent: %d %v", resp.StatusCode, err)
	}
	resp.Body.Close()
	ownSID := openAgentConversation(t, h, own.ID)

	saveModelsPage(t, h.do, assistantModelsFile("qwen", all...))
	if a, _ := h.mgr.studio.get(got.AgentID); a.Model != "qwen" {
		t.Fatalf("the assistant's model after the default changed = %q, want qwen", a.Model)
	}
	if now := conversationModels(t, h.do, got.AgentID, got.SessionID); now.Model != "qwen" {
		t.Fatalf("the open conversation is on %q after the default changed, want qwen", now.Model)
	}
	studioAsk(t, h, got.SessionID, "你好")
	if model := answered.last(); model != "qwen" {
		t.Fatalf("the assistant answered on %q, want qwen", model)
	}
	if a, _ := h.mgr.studio.get(own.ID); a.Model != "k3" || !slices.Equal(a.allowedModels(), []string{"k3", "qwen"}) {
		t.Fatalf("the user's own Agent changed with the default: %q %v", a.Model, a.allowedModels())
	}
	if _, model := sessionCwdAndModel(h.session(ownSID)); model != "k3" {
		t.Fatalf("the conversation with the user's own Agent is on %q, want k3", model)
	}

	// Out of memory when the default changes again: opened, it is on the
	// new one.
	h.mgr.evictAll()
	saveModelsPage(t, h.do, assistantModelsFile("qwen-max", all...))
	if opened := openedModels(t, h.do, got.AgentID, got.SessionID); opened.Model != "qwen-max" {
		t.Fatalf("the conversation opened after the default changed is on %q, want qwen-max", opened.Model)
	}
	studioAsk(t, h, got.SessionID, "再说一次")
	if model := answered.last(); model != "qwen-max" {
		t.Fatalf("the assistant answered on %q, want qwen-max", model)
	}
	if again := ensureSuper(t, h); again != got {
		t.Fatalf("opening the assistant again made another one: %+v, was %+v", again, got)
	}
}

// Report 2: the assistant offered only the model it ran on. Each of its
// conversations now offers every model the Models page has connected — not
// the installation's placeholder, nor a model whose key is not set — and a
// switch there is that conversation's own: a new default leaves it where it
// is, until the Models page takes the model it chose away. A model connected
// later is offered at once.
func TestAssistantOffersEveryConnectedModel(t *testing.T) {
	h, answered := newAssistantModelHarness(t)
	all := []string{"k3", "qwen", "qwen-max", "lab-1", "stub-1"}
	useAssistantModels(t, assistantModelsFile("k3", all...))
	got := ensureSuper(t, h)
	sid := got.SessionID
	connected := []string{"k3", "qwen", "qwen-max"}
	if now := conversationModels(t, h.do, got.AgentID, sid); now.Model != "k3" || !slices.Equal(now.Models, connected) {
		t.Fatalf("the assistant's conversation: on %q choosing among %v, want k3 among %v", now.Model, now.Models, connected)
	}
	var page struct {
		Model  string   `json:"model"`
		Models []string `json:"models"`
	}
	if err := decodeJSONBody(h.do(http.MethodGet, "/api/apps/"+got.AgentID, ""), &page); err != nil {
		t.Fatal(err)
	}
	if page.Model != "k3" || !slices.Equal(page.Models, connected) {
		t.Fatalf("the assistant's page reads %q among %v, want k3 among %v", page.Model, page.Models, connected)
	}

	// Not the placeholder, nor the model with no key.
	for _, refused := range []string{"stub-1", "lab-1"} {
		if code := studioStatus(t, h, http.MethodPost, "/api/sessions/"+sid+"/control", `{"action":"set_model","model":"`+refused+`"}`); code != http.StatusBadRequest {
			t.Fatalf("switching the assistant to %s: %d, want 400", refused, code)
		}
	}
	h.post("/api/sessions/"+sid+"/control", `{"action":"set_model","model":"qwen-max"}`, http.StatusOK)
	studioAsk(t, h, sid, "你好")
	if model := answered.last(); model != "qwen-max" {
		t.Fatalf("the assistant answered on %q, want qwen-max", model)
	}

	// A new default leaves the conversation on the model it chose, in memory
	// and when opened again.
	saveModelsPage(t, h.do, assistantModelsFile("qwen", all...))
	if a, _ := h.mgr.studio.get(got.AgentID); a.Model != "qwen" {
		t.Fatalf("the assistant's default = %q, want qwen", a.Model)
	}
	if now := conversationModels(t, h.do, got.AgentID, sid); now.Model != "qwen-max" || !slices.Equal(now.Models, connected) {
		t.Fatalf("after the default changed the conversation is on %q among %v, want its own qwen-max among %v", now.Model, now.Models, connected)
	}
	h.mgr.evictAll()
	if opened := openedModels(t, h.do, got.AgentID, sid); opened.Model != "qwen-max" {
		t.Fatalf("opened again the conversation is on %q, want its own qwen-max", opened.Model)
	}

	// Taken away while the conversation is out of memory: opened, it is on
	// the default and answers there.
	h.mgr.evictAll()
	saveModelsPage(t, h.do, assistantModelsFile("qwen", "k3", "qwen", "lab-1", "stub-1"))
	if opened := openedModels(t, h.do, got.AgentID, sid); opened.Model != "qwen" || !slices.Equal(opened.Models, []string{"k3", "qwen"}) {
		t.Fatalf("its model taken away, the conversation opened on %q among %v, want qwen among [k3 qwen]", opened.Model, opened.Models)
	}
	studioAsk(t, h, sid, "还在吗")
	if model := answered.last(); model != "qwen" {
		t.Fatalf("the assistant answered on %q, want qwen", model)
	}

	// Taken away while it is open: it moves to the default at once.
	h.post("/api/sessions/"+sid+"/control", `{"action":"set_model","model":"k3"}`, http.StatusOK)
	saveModelsPage(t, h.do, assistantModelsFile("qwen", "qwen", "lab-1", "stub-1"))
	if now := conversationModels(t, h.do, got.AgentID, sid); now.Model != "qwen" || !slices.Equal(now.Models, []string{"qwen"}) {
		t.Fatalf("its model taken away while open, the conversation is on %q among %v, want qwen among [qwen]", now.Model, now.Models)
	}

	// A key for lab: its model is offered at once.
	t.Setenv(assistantLabKey, "stand-in")
	saveModelsPage(t, h.do, assistantModelsFile("qwen", "qwen", "lab-1", "stub-1"))
	if now := conversationModels(t, h.do, got.AgentID, sid); now.Model != "qwen" || !slices.Equal(now.Models, []string{"qwen", "lab-1"}) {
		t.Fatalf("with lab's key set the conversation is on %q among %v, want qwen among [qwen lab-1]", now.Model, now.Models)
	}
}

// While the default cannot run — the installation's placeholder, or a model
// whose key is not set — the assistant runs on one that can: the model the
// server started with while that one is connected, else the first connected.
// It offers every connected model all the same, and is on the default as soon
// as the default can run.
func TestAssistantRunsOnAConnectedModelWhileTheDefaultCannot(t *testing.T) {
	h, answered := newAssistantModelHarness(t)
	all := []string{"k3", "qwen", "lab-1", "stub-1"}
	useAssistantModels(t, assistantModelsFile("stub-1", all...))
	got := ensureSuper(t, h)
	if now := conversationModels(t, h.do, got.AgentID, got.SessionID); now.Model != "k3" || !slices.Equal(now.Models, []string{"k3", "qwen"}) {
		t.Fatalf("with the placeholder as the default the assistant is on %q among %v, want the server's k3 among [k3 qwen]", now.Model, now.Models)
	}
	saveModelsPage(t, h.do, assistantModelsFile("stub-1", "qwen", "lab-1", "stub-1"))
	if now := conversationModels(t, h.do, got.AgentID, got.SessionID); now.Model != "qwen" || !slices.Equal(now.Models, []string{"qwen"}) {
		t.Fatalf("with k3 gone too the assistant is on %q among %v, want qwen, the first connected", now.Model, now.Models)
	}
	saveModelsPage(t, h.do, assistantModelsFile("lab-1", "qwen", "lab-1", "stub-1"))
	if now := conversationModels(t, h.do, got.AgentID, got.SessionID); now.Model != "qwen" {
		t.Fatalf("with a default whose key is not set the assistant is on %q, want qwen", now.Model)
	}
	t.Setenv(assistantLabKey, "stand-in")
	saveModelsPage(t, h.do, assistantModelsFile("lab-1", "qwen", "lab-1", "stub-1"))
	if now := conversationModels(t, h.do, got.AgentID, got.SessionID); now.Model != "lab-1" || !slices.Equal(now.Models, []string{"qwen", "lab-1"}) {
		t.Fatalf("with the default's key set the assistant is on %q among %v, want lab-1 among [qwen lab-1]", now.Model, now.Models)
	}
	studioAsk(t, h, got.SessionID, "你好")
	if model := answered.last(); model != "lab-1" {
		t.Fatalf("the assistant answered on %q, want lab-1", model)
	}
}

// Every account's assistant follows: one save on the Models page moves them
// all.
func TestEveryAccountsAssistantFollowsTheDefault(t *testing.T) {
	h := newMultiuserHarness(t, scriptedTurns(textTurn("好的")))
	useAssistantModels(t, assistantModelsFile("k3", "k3", "qwen", "stub-1"))
	ensure := func(bearer string) superEnsured {
		t.Helper()
		resp := h.doAs(bearer, http.MethodPost, "/api/me/assistant", "")
		defer resp.Body.Close()
		var got superEnsured
		if err := json.NewDecoder(resp.Body).Decode(&got); err != nil || resp.StatusCode != http.StatusOK || got.SessionID == "" {
			t.Fatalf("ensure: %d %v", resp.StatusCode, err)
		}
		return got
	}
	assistants := map[string]superEnsured{"alice": ensure(aliceToken), "bob": ensure(bobToken)}
	asAdmin := func(method, path, body string) *http.Response { return h.doAs(h.token, method, path, body) }
	saveModelsPage(t, asAdmin, assistantModelsFile("qwen", "k3", "qwen", "stub-1"))
	for name, got := range assistants {
		if a, _ := h.mgr.studio.get(got.AgentID); a.Model != "qwen" || !slices.Equal(a.allowedModels(), []string{"k3", "qwen"}) {
			t.Errorf("%s's assistant after the save: %q among %v, want qwen among [k3 qwen]", name, a.Model, a.allowedModels())
		}
		if _, model := sessionCwdAndModel(h.session(got.SessionID)); model != "qwen" {
			t.Errorf("%s's assistant conversation is on %q, want qwen", name, model)
		}
	}
}

// The Agent editor lets an Agent list at most 16 models; the assistant's list
// is the host's and holds every connected model, however many.
func TestAssistantOffersMoreModelsThanAnAgentMayList(t *testing.T) {
	h, _ := newAssistantModelHarness(t)
	models := []string{"k3"}
	for i := 1; i <= 19; i++ {
		models = append(models, fmt.Sprintf("corp-%02d", i))
	}
	useAssistantModels(t, assistantModelsFile("corp-07", models...))
	got := ensureSuper(t, h)
	if now := conversationModels(t, h.do, got.AgentID, got.SessionID); now.Model != "corp-07" || !slices.Equal(now.Models, models) {
		t.Fatalf("the assistant's conversation: on %q among %d models, want corp-07 among all %d", now.Model, len(now.Models), len(models))
	}
}

// An assistant made before this — on the model the server started with,
// allowed only that one — is brought to the default and the connected models
// when the server starts: nobody has to save the Models page first.
func TestAssistantFromBeforeFollowsTheDefaultOnStart(t *testing.T) {
	t.Setenv("KIMI_API_KEY", "test-key")
	installTestCatalog(t)
	useAssistantModels(t, assistantModelsFile("qwen", "k3", "qwen", "stub-1"))
	cwd, dir := realTempDir(t), realTempDir(t)
	store, err := openStudioStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	none := func() *[]string { v := []string{}; return &v }
	old, err := store.putOwned("", studioInput{Name: superAssistantName, Model: "k3", Status: "ready", Skills: none(), MCPServers: none(), Tools: none()}, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.registerSuper(old.ID, sessionResultOwnerKey(nil)); err != nil {
		t.Fatal(err)
	}
	m, err := NewManager(Config{Cwd: cwd, SessionDir: dir, Model: "k3", MaxTurns: 5, GateTimeout: 5 * time.Second, RunTimeout: time.Minute, IdleTimeout: time.Hour,
		NewClient: func(rc config.Resolved, _ func(llm.RetryInfo)) llm.Client {
			return &modelNotingClient{model: rc.Model, answers: &assistantAnswers{}}
		}})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	if a, _ := m.studio.get(old.ID); a.Model != "qwen" || !slices.Equal(a.allowedModels(), []string{"k3", "qwen"}) {
		t.Fatalf("after the start the assistant is on %q among %v, want qwen among [k3 qwen]", a.Model, a.allowedModels())
	}
}
