package web

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/yosukeno/pogo/config"
	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/tools"
)

func TestPluginReadChatOrdinaryUser(t *testing.T) {
	t.Setenv("POGO_PLUGIN_SOCKET", "")
	model := &catalogModel{requests: make(chan catalogModelCall, 8)}
	h := newMultiuserHarness(t, nil, pluginTestRoots(t), func(c *Config) {
		c.MaxTurns = 8
		c.NewClient = func(config.Resolved, func(llm.RetryInfo)) llm.Client { return model }
	})
	setupDSHChat(t, h.mgr)
	body := studioBody(studioAgentBody("Video", "", "ready"))
	var a studioAgent
	if err := json.Unmarshal(h.expect(aliceToken, http.MethodPost, "/api/manage/agents", body, http.StatusCreated), &a); err != nil {
		t.Fatal(err)
	}
	p := h.mgr.plugins
	lens := p.entries["lens"]
	lens.Enabled = true
	lens.AgentIDs = []string{a.ID, "another-agent"}
	lens.Hosts = []string{"private.example:443"}
	p.entries[lens.ID] = lens
	other := lens
	other.ID, other.AgentIDs = "other-only", []string{"another-agent"}
	p.entries[other.ID] = other
	disabled := lens
	disabled.ID, disabled.Enabled = "disabled-here", false
	p.entries[disabled.ID] = disabled

	sid := h.studioConversationAs(aliceToken, a.ID)
	s := h.session(sid)
	s.policy.Set(ModeAuto, 0)
	h.expect(aliceToken, http.MethodPost, "/api/sessions/"+sid+"/messages", `{"prompt":"List my available plugins."}`, http.StatusAccepted)
	call := model.next(t)
	modelSchema(t, call, tools.WireNameFor(pluginServerName("lens"), "inspect"))
	for _, id := range []string{other.ID, disabled.ID} {
		withoutModelTool(t, call, tools.WireNameFor(pluginServerName(id), "inspect"))
	}
	schema := modelSchema(t, call, tools.DSHPluginsName)
	props, _ := schema.InputSchema["properties"].(map[string]any)
	action, _ := props["action"].(map[string]any)
	choices, _ := action["enum"].([]string)
	if len(props) != 2 || props["id"] == nil || len(choices) != 2 ||
		!slices.Contains(choices, "list") || !slices.Contains(choices, "get") {
		t.Fatalf("expected only list/get and id in read-only schema: %v", schema.InputSchema)
	}

	invoke := func(id, args string) ToolResult {
		t.Helper()
		turn := toolTurn(tools.DSHPluginsName, args)
		turn.Message.Content[0].ID = id
		call.reply <- turn
		call = model.next(t)
		result, ok := s.Hub().Snapshot().Results[id]
		if !ok {
			t.Fatalf("missing tool result for %s", id)
		}
		assertNoDSHKey(t, "tool response", result)
		assertNoDSHKey(t, "following model request", call.messages)
		return result
	}
	// The host may append a stored-result reference after the JSON object.
	// Only the three public fields are allowed, even for a granted plugin.
	type publicPlugin struct {
		ID      string   `json:"id"`
		Version string   `json:"version"`
		Tools   []string `json:"tools"`
	}
	check := func(action, args string, out any) {
		t.Helper()
		res := invoke(action, args)
		decoder := json.NewDecoder(strings.NewReader(res.Text))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(out); err != nil || res.IsError {
			t.Fatalf("unexpected %s response: %v, %s", action, err, res.Text)
		}
	}
	var list struct {
		Plugins []publicPlugin `json:"plugins"`
	}
	var get struct {
		Plugin publicPlugin `json:"plugin"`
	}
	check("list", `{"action":"list"}`, &list)
	check("get", `{"action":"get","id":"lens"}`, &get)
	if len(list.Plugins) != 1 {
		t.Fatalf("expected one available plugin, got %+v", list.Plugins)
	}
	for _, item := range []publicPlugin{list.Plugins[0], get.Plugin} {
		if item.ID != lens.ID || item.Version != lens.Version || !slices.Equal(item.Tools, []string{"inspect"}) {
			t.Fatalf("unexpected plugin details: %+v", item)
		}
	}
	// A fabricated call can bypass the model's advertised schema. It must
	// still fail before a configuration proposal or runtime request.
	for _, tc := range []struct{ id, args string }{
		{"foreign", `{"action":"get","id":"other-only"}`},
		{"inactive", `{"action":"get","id":"disabled-here"}`},
		{"modify", `{"action":"configure","id":"lens","revision":1,"enabled":false}`},
	} {
		if result := invoke(tc.id, tc.args); !result.IsError {
			t.Fatalf("unauthorized call %s succeeded: %s", tc.id, result.Text)
		}
	}
	finishCatalogRun(t, s, call)
	p.mu.RLock()
	defer p.mu.RUnlock()
	if e := p.entries[lens.ID]; !e.Enabled || e.Revision != 1 || p.revision != 1 || e.Config["apiKey"] != dshOldTestKey {
		t.Fatal("read-only plugin inspection changed plugin state")
	}
}
