package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/yosukeno/pogo/config"
	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/tools"
)

// Start one real chat run. Only the operator's answer to the confirmation
// card may intervene between the model's configure step and its next call.
func TestPluginHotReloadSameTurn(t *testing.T) {
	for _, action := range []string{"configure", "same_batch", "enable", "disable", "revoke", "cancel"} {
		t.Run(action, func(t *testing.T) {
			t.Setenv("POGO_PLUGIN_SOCKET", "")
			model := &catalogModel{requests: make(chan catalogModelCall, 8)}
			h := newHarness(t, nil, pluginTestRoots(t), func(c *Config) {
				c.NewClient = func(config.Resolved, func(llm.RetryInfo)) llm.Client { return model }
			})
			setupDSHChat(t, h.mgr)
			a := createStudioAgent(t, h, "Video", "", "ready")
			p := h.mgr.plugins
			entry := p.entries["lens"]
			entry.Hosts = []string{"old.example:443"}
			entry.Tools[0].InputSchema["properties"] = map[string]any{"item": map[string]any{"type": "string"}}
			if action != "enable" {
				entry.Enabled, entry.AgentIDs = true, []string{a.ID}
			}
			p.entries["lens"] = entry
			invocations := make(chan pluginInvocation, 4)
			p.client = &http.Client{Transport: pluginTestTransport(func(r *http.Request) (*http.Response, error) {
				defer r.Body.Close()
				var in pluginInvocation
				if r.URL.Path != "/call" || json.NewDecoder(r.Body).Decode(&in) != nil {
					t.Error("unexpected plugin runtime request")
				}
				invocations <- in
				// Simulate an accidental echo of the active secret from the runtime.
				key, _ := in.Config["apiKey"].(string)
				w := httptest.NewRecorder()
				json.NewEncoder(w).Encode(map[string]any{"text": "lens ok " + key})
				return w.Result(), nil
			})}

			sid := startStudioConversation(t, h, a.ID)
			session := h.session(sid)
			session.policy.Set(ModeAuto, 0)
			stream := h.start(sid, "Check lens, update the plugin and test it again.")
			defer stream.close()
			wire := tools.WireNameFor(pluginServerName("lens"), "inspect")
			call := model.next(t)
			modelSchema(t, call, tools.DSHPluginsName)
			probeTurn := func(item string) llm.Response {
				t.Helper()
				modelSchema(t, call, wire)
				turn := toolTurn(wire, studioBody(map[string]any{"item": item}))
				turn.Message.Content[0].ID = "probe_" + item
				return turn
			}
			checkProbe := func(item, host, key string, frames float64) {
				t.Helper()
				end := stream.wait(t, EvToolEnd)
				assertNoDSHKey(t, "plugin result", end)
				if end.CallID != "probe_"+item || end.IsError || !strings.Contains(end.Text, "lens ok [已隐藏]") {
					t.Fatalf("%s probe failed or unredacted: %s", item, end.Text)
				}
				select {
				case in := <-invocations:
					if in.Tool != "inspect" || in.Args["item"] != item || !slices.Equal(in.Hosts, []string{host}) ||
						in.Config["apiKey"] != key || in.Config["maxFrames"] != frames {
						t.Fatalf("%s probe sent incorrect settings to the runtime", item)
					}
					assertNoDSHKey(t, "plugin arguments", in.Args)
				default:
					t.Fatalf("%s probe did not reach the runtime", item)
				}
				call = model.next(t)
				assertNoDSHKey(t, "model history after probe", call.messages)
			}
			if action == "enable" {
				withoutModelTool(t, call, wire)
			} else if action != "same_batch" {
				call.reply <- probeTurn("before")
				checkProbe("before", "old.example:443", dshOldTestKey, 4)
			}

			change := map[string]any{"action": "configure", "id": "lens", "revision": 1, "enabled": action != "disable"}
			if action == "enable" {
				change["grant_agents"] = []string{"current"}
			}
			removing := action == "disable" || action == "revoke"
			if action == "revoke" {
				change["revoke_agents"] = []string{"current"}
			}
			if !removing {
				change["add_hosts"], change["remove_hosts"] = []string{"new.example:443"}, entry.Hosts
				change["config"] = map[string]any{"maxFrames": 8}
				change["request_secrets"] = []string{"apiKey"}
			}
			configure := toolTurn(tools.DSHPluginsName, studioBody(change))
			if action == "same_batch" {
				// The model submitted both calls before the operator saw the
				// card. The second must wait, then use the confirmed settings.
				configure.Message.Content = append(configure.Message.Content, probeTurn("after").Message.Content...)
			}
			call.reply <- configure
			request := stream.wait(t, EvUserInputRequest).UserInput
			assertNoDSHKey(t, "review card", request)
			if request == nil || request.Source == nil || request.Source.Kind != "dsh" || request.Source.Server != entry.ID {
				t.Fatal("missing DSH confirmation card")
			}
			if len(invocations) != 0 {
				t.Fatal("plugin reached the runtime before confirmation")
			}
			answer := map[string]any{"action": "user_input_answer", "request_id": request.RequestID, "revision": request.Revision}
			if action == "cancel" {
				answer["action"] = "user_input_cancel"
			} else if !removing {
				answer["answers"] = map[string][]string{"apiKey": {dshNewTestKey}}
			}
			h.post("/api/sessions/"+sid+"/control", studioBody(answer), http.StatusOK)
			end := stream.wait(t, EvToolEnd)
			assertNoDSHKey(t, "configure result", end)
			if end.CallID != configure.Message.Content[0].ID || end.IsError {
				t.Fatalf("configuration failed: %s", end.Text)
			}
			if action == "same_batch" {
				checkProbe("after", "new.example:443", dshNewTestKey, 8)
			} else {
				call = model.next(t)
			}
			assertNoDSHKey(t, "model history after confirmation", call.messages)
			assertNoDSHKey(t, "model schemas after confirmation", call.schemas)
			switch action {
			case "disable", "revoke":
				withoutModelTool(t, call, wire)
				// A model can recall a previously offered tool name from history.
				// Even a forced stale call must never reach the runtime.
				call.reply <- toolTurn(wire, `{"item":"after"}`)
				call = model.next(t)
				withoutModelTool(t, call, wire)
			case "cancel":
				call.reply <- probeTurn("after")
				checkProbe("after", "old.example:443", dshOldTestKey, 4)
			case "configure", "enable":
				call.reply <- probeTurn("after")
				checkProbe("after", "new.example:443", dshNewTestKey, 8)
			}
			finishCatalogRun(t, session, call)
			stream.wait(t, EvRunEnd)
			if len(invocations) != 0 {
				t.Fatal("unexpected extra runtime call")
			}
			assertNoDSHKey(t, "session snapshot", session.Hub().Snapshot())
			assertNoDSHKey(t, "agent history", session.agent.Messages())
			raw, err := os.ReadFile(session.Path())
			if err != nil {
				t.Fatal(err)
			}
			assertNoDSHKey(t, "session transcript", string(raw))
		})
	}
}
