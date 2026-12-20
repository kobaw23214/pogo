package web

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/yosukeno/pogo/config"
	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/tools"
)

const (
	dshOldTestKey = "existing-operator-secret"
	dshNewTestKey = "only-on-confirmation-card"
)

// The host manages a disabled installation. Neither the inspection nor
// the operator's configuration should execute third-party plugin code.
func setupDSHChat(t *testing.T, m *Manager) {
	t.Helper()
	entry := testPluginEntry()
	entry.ID, entry.Revision = "lens", 1
	entry.Fields = []pluginField{{Name: "apiKey", Type: "secret"}, {Name: "maxFrames", Type: "number"}}
	entry.Config = map[string]any{"apiKey": dshOldTestKey, "maxFrames": float64(4)}
	m.plugins = &pluginStore{
		dir: t.TempDir(), revision: 1, entries: map[string]pluginEntry{"lens": entry},
		client: &http.Client{Transport: pluginTestTransport(func(*http.Request) (*http.Response, error) {
			t.Error("unexpected plugin runtime request")
			return nil, errors.New("unexpected plugin runtime request")
		})},
	}
}

func assertNoDSHKey(t *testing.T, where string, v any) {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(raw, []byte(dshOldTestKey)) || bytes.Contains(raw, []byte(dshNewTestKey)) {
		t.Fatalf("plugin credential reached %s", where)
	}
}

func TestPluginAdminChat(t *testing.T) {
	for _, outcome := range []string{"save", "cancel", "stale"} {
		t.Run(outcome, func(t *testing.T) {
			t.Setenv("POGO_PLUGIN_SOCKET", "")
			model := &catalogModel{requests: make(chan catalogModelCall, 8)}
			h := newHarness(t, nil, pluginTestRoots(t), func(c *Config) {
				c.NewClient = func(config.Resolved, func(llm.RetryInfo)) llm.Client { return model }
			})
			setupDSHChat(t, h.mgr)
			a := createStudioAgent(t, h, "Video", "", "ready")
			sid := startStudioConversation(t, h, a.ID)
			session := h.session(sid)
			entry := func() pluginEntry {
				p := h.mgr.plugins
				p.mu.RLock()
				defer p.mu.RUnlock()
				return p.entries["lens"]
			}
			session.policy.Set(ModeAuto, 0)
			stream := h.start(sid, "Configure the lens plugin for this Agent.")
			call := model.next(t)
			modelSchema(t, call, tools.DSHPluginsName)
			withoutModelTool(t, call, tools.WireNameFor(pluginServerName("lens"), "inspect"))
			for i, args := range []string{`{"action":"list"}`, `{"action":"get","id":"lens"}`} {
				turn := toolTurn(tools.DSHPluginsName, args)
				turn.Message.Content[0].ID = fmt.Sprintf("read_%d", i)
				call.reply <- turn
				result := stream.wait(t, EvToolEnd)
				assertNoDSHKey(t, "read result", result)
				if result.IsError || !strings.Contains(result.Text, "lens") || !strings.Contains(result.Text, a.ID) {
					t.Fatalf("unexpected read result: %s", result.Text)
				}
				if i == 1 && (!strings.Contains(result.Text, "apiKey") || !strings.Contains(result.Text, "maxFrames")) {
					t.Fatal("get did not describe the configured fields")
				}
				call = model.next(t)
				assertNoDSHKey(t, "read history", call.messages)
			}

			call.reply <- toolTurn(tools.DSHPluginsName, fmt.Sprintf(`{"action":"configure","id":"lens","revision":1,"config":{"maxFrames":8},"enabled":true,"allow_file":true,"add_hosts":["model.example:443"],"grant_agents":[%q],"request_secrets":["apiKey"]}`, a.ID))
			request := stream.wait(t, EvUserInputRequest).UserInput
			assertNoDSHKey(t, "review card", request)
			if request == nil || request.Source == nil || request.Source.Kind != "dsh" || request.Source.Mode != "form" ||
				request.Source.Server != "lens" || request.Source.Tool != tools.DSHPluginsName || len(request.Fields) != 1 ||
				request.Fields[0].Name != "apiKey" || request.Fields[0].Format != "password" || !request.Fields[0].Required {
				t.Fatal("missing DSH password confirmation card")
			}
			for _, detail := range []string{"maxFrames", "apiKey", "model.example:443", a.ID} {
				if !strings.Contains(request.Source.Message, detail) {
					t.Fatalf("confirmation did not disclose %s", detail)
				}
			}
			// Even a matching answer from outside the operator's HTTP handler
			// cannot authorize the change.
			answers := map[string][]string{"apiKey": {dshNewTestKey}}
			if _, err := session.userInput.Answer(request.RequestID, request.Revision, answers); !errors.Is(err, errDSHAdmin) {
				t.Fatalf("ordinary form answer: %v", err)
			}
			control := "/api/sessions/" + sid + "/control"
			answer := func(revision int) string {
				return studioBody(map[string]any{"action": "user_input_answer", "request_id": request.RequestID, "revision": revision, "answers": answers})
			}
			h.post(control, answer(request.Revision+1), http.StatusConflict)
			if e := entry(); e.Enabled || e.AllowFile || e.Revision != 1 || len(e.Hosts)+len(e.AgentIDs) != 0 || e.Config["apiKey"] != dshOldTestKey || e.Config["maxFrames"] != float64(4) {
				t.Fatal("proposal applied before operator confirmation in auto mode")
			}
			if outcome == "stale" {
				// A separate edit wins while the review card is still open.
				h.post("/api/plugins/configure", `{"id":"lens","revision":1,"config":{"maxFrames":12}}`, http.StatusOK)
			}
			if outcome == "cancel" {
				h.post(control, studioBody(map[string]any{"action": "user_input_cancel", "request_id": request.RequestID, "revision": request.Revision}), http.StatusOK)
			} else {
				h.post(control, answer(request.Revision), http.StatusOK)
			}
			end := stream.wait(t, EvToolEnd)
			assertNoDSHKey(t, "configure result", end)
			next := model.next(t)
			assertNoDSHKey(t, "next model call", next.messages)
			finishCatalogRun(t, session, next)
			stream.wait(t, EvRunEnd)
			assertNoDSHKey(t, "session snapshot", session.Hub().Snapshot())
			assertNoDSHKey(t, "agent history", session.agent.Messages())
			raw, err := os.ReadFile(session.Path())
			if err != nil {
				t.Fatal(err)
			}
			assertNoDSHKey(t, "session transcript", string(raw))
			e := entry()
			if outcome == "save" {
				if end.IsError || !e.Enabled || !e.AllowFile || e.Revision != 2 || e.Config["maxFrames"] != float64(8) ||
					e.Config["apiKey"] != dshNewTestKey || !slices.Equal(e.Hosts, []string{"model.example:443"}) || !slices.Equal(e.AgentIDs, []string{a.ID}) {
					t.Fatal("confirmed configuration was not applied atomically")
				}
				return
			}
			if e.Enabled || e.AllowFile || len(e.Hosts)+len(e.AgentIDs) != 0 || e.Config["apiKey"] != dshOldTestKey {
				t.Fatal("cancelled or stale proposal changed access or the secret")
			}
			if outcome == "cancel" {
				if e.Revision != 1 || e.Config["maxFrames"] != float64(4) || !strings.Contains(end.Text, "未确认") {
					t.Fatal("cancelled proposal was not discarded")
				}
			} else if !end.IsError || !strings.Contains(end.Text, errPluginChanged.Error()) || e.Revision != 2 || e.Config["maxFrames"] != float64(12) {
				t.Fatal("stale proposal did not preserve the intervening edit")
			}
		})
	}
}

func TestPluginAdminChatHiddenForOrdinaryUser(t *testing.T) {
	t.Setenv("POGO_PLUGIN_SOCKET", "")
	model := &catalogModel{requests: make(chan catalogModelCall, 2)}
	h := newMultiuserHarness(t, nil, pluginTestRoots(t), func(c *Config) {
		c.NewClient = func(config.Resolved, func(llm.RetryInfo)) llm.Client { return model }
	})
	setupDSHChat(t, h.mgr)
	body := studioBody(studioAgentBody("Video", "", "ready"))
	var a studioAgent
	if err := json.Unmarshal(h.expect(aliceToken, http.MethodPost, "/api/manage/agents", body, http.StatusCreated), &a); err != nil {
		t.Fatal(err)
	}
	sid := h.studioConversationAs(aliceToken, a.ID)
	h.expect(aliceToken, http.MethodPost, "/api/sessions/"+sid+"/messages", `{"prompt":"List installed plugins"}`, http.StatusAccepted)
	call := model.next(t)
	withoutModelTool(t, call, tools.DSHPluginsName)
	finishCatalogRun(t, h.session(sid), call)
}

// The same session can be opened by the operator and later resumed by a
// delegated brief. The previous turn's management schema must not follow it.
func TestPluginSettingsFollowCurrentRun(t *testing.T) {
	t.Setenv("POGO_PLUGIN_SOCKET", "")
	model := &catalogModel{requests: make(chan catalogModelCall, 8)}
	h := newHarness(t, nil, pluginTestRoots(t), func(c *Config) {
		c.NewClient = func(config.Resolved, func(llm.RetryInfo)) llm.Client { return model }
	})
	setupDSHChat(t, h.mgr)
	a := createStudioAgent(t, h, "Video", "", "ready")
	s := h.session(startStudioConversation(t, h, a.ID))
	s.policy.Set(ModeAuto, 0)
	store := h.mgr.plugins
	entry := store.entries["lens"]
	setGrant := func(enabled bool) {
		t.Helper()
		store.edit.Lock()
		defer store.edit.Unlock()
		entry.AgentIDs = []string{a.ID}
		entry.Enabled = enabled
		if err := store.commit(entry.ID, &entry); err != nil {
			t.Fatal(err)
		}
	}
	direct := func() catalogModelCall {
		t.Helper()
		h.post("/api/sessions/"+s.ID+"/messages", `{"prompt":"Help with plugins"}`, http.StatusAccepted)
		return model.next(t)
	}
	automatic := func() catalogModelCall {
		t.Helper()
		if _, err := s.Start("Delegated task", nil, ""); err != nil {
			t.Fatal(err)
		}
		return model.next(t)
	}
	check := func(call catalogModelCall, admin bool) {
		t.Helper()
		schema := modelSchema(t, call, tools.DSHPluginsName)
		raw, _ := json.Marshal(schema.InputSchema)
		if bytes.Contains(raw, []byte(`"configure"`)) != admin || bytes.Contains(raw, []byte(`"config"`)) != admin {
			t.Fatalf("wrong plugin schema, expected management=%v, got %s", admin, raw)
		}
	}
	wire := tools.WireNameFor(pluginServerName("lens"), "inspect")
	call := direct()
	check(call, true)
	finishCatalogRun(t, s, call)
	call = automatic()
	withoutModelTool(t, call, tools.DSHPluginsName)
	withoutModelTool(t, call, wire)
	if slices.Contains(s.agent.NativeToolNames(), tools.DSHPluginsName) {
		t.Fatal("unavailable DSH tool still advertised in the session")
	}
	finishCatalogRun(t, s, call)

	setGrant(true)
	call = automatic()
	check(call, false)
	modelSchema(t, call, wire)
	list := toolTurn(tools.DSHPluginsName, `{"action":"list"}`)
	list.Message.Content[0].ID = "delegated_list"
	call.reply <- list
	call = model.next(t)
	r := s.Hub().Snapshot().Results["delegated_list"]
	if r.IsError || !strings.Contains(r.Text, "inspect") || strings.Contains(r.Text, "agents") {
		t.Fatal("delegated run could not inspect its granted plugin")
	}
	setGrant(false)
	call.reply <- toolTurn("ls", `{"path":"."}`)
	call = model.next(t)
	withoutModelTool(t, call, tools.DSHPluginsName)
	withoutModelTool(t, call, wire)
	finishCatalogRun(t, s, call)

	setGrant(true)
	call = direct()
	check(call, true)
	// Changing to plan mode does not modify the plugin revision.
	s.ChoosePolicy(ModePlan, 0)
	s.planNoticeMidRun()
	call.reply <- toolTurn(tools.DSHPluginsName, `{"action":"list"}`)
	call = model.next(t)
	check(call, false)
	s.ChoosePolicy(ModeAuto, 0)
	s.planNoticeMidRun()
	call.reply <- toolTurn("ls", `{"path":"."}`)
	call = model.next(t)
	check(call, true)
	finishCatalogRun(t, s, call)
}
