package web

import (
	"encoding/json"
	"net/http"
	"testing"
)

// The assistant's usage numbers name only Agents the caller reaches, as the
// Agent's page does (studioApp). Asked about any id, they used to give back
// that Agent's name: another account's draft, or another account's own
// assistant, to whoever held the id.
func TestAssistantStatsNameOnlyAgentsTheCallerReaches(t *testing.T) {
	h, _ := newRoomHarness(t, scriptedTurns(textTurn("ok")))
	create := func(name, status string) string {
		t.Helper()
		var a struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(h.expect(aliceToken, http.MethodPost, "/api/manage/agents", studioBody(studioAgentBody(name, "works for alice.", status)), http.StatusCreated), &a); err != nil {
			t.Fatal(err)
		}
		return a.ID
	}
	draft := create("Alice Secret Draft", "draft")
	published := create("Alice Public Bot", "ready")
	var assistant superEnsured
	if err := json.Unmarshal(h.expect(aliceToken, http.MethodPost, "/api/me/assistant", "", http.StatusOK), &assistant); err != nil || assistant.AgentID == "" {
		t.Fatalf("alice's assistant: %v %+v", err, assistant)
	}
	stats := func(bearer, agentID string) []string {
		t.Helper()
		body := h.expect(bearer, http.MethodGet, "/api/assistant/stats?agent="+agentID, "", http.StatusOK)
		var out struct {
			Agents []struct {
				AgentName string `json:"agent_name"`
			} `json:"agents"`
		}
		if err := json.Unmarshal(body, &out); err != nil {
			t.Fatal(err)
		}
		names := []string{}
		for _, a := range out.Agents {
			names = append(names, a.AgentName)
		}
		return names
	}

	if got := stats(bobToken, randomID(16)); len(got) != 0 {
		t.Fatalf("an id that is no Agent: %v", got)
	}
	for _, other := range []struct{ name, id string }{
		{"alice's draft", draft},
		{"alice's own assistant", assistant.AgentID},
	} {
		if got := stats(bobToken, other.id); len(got) != 0 {
			t.Errorf("bob asking about %s got %q, want nothing, as for an id that is no Agent", other.name, got)
		}
	}
	// A published Agent is reached by its link: its name is no secret to
	// whoever holds that.
	if got := stats(bobToken, published); len(got) != 1 || got[0] != "Alice Public Bot" {
		t.Errorf("bob asking about alice's published Agent got %q", got)
	}
	// And alice reaches her own assistant.
	if got := stats(aliceToken, assistant.AgentID); len(got) != 1 || got[0] == "" {
		t.Errorf("alice asking about her own assistant got %q", got)
	}
}
