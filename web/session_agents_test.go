package web

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/yosukeno/pogo/llm"
)

// The Agents page lists the caller's recent conversations across Agents and
// searches them (walk of 2026-11-15, items 2 and 3): a row of the paged list
// and a hit of the account-wide search say which Agent the conversation is
// with, and the Agents page's own list says which conversation "last used"
// is the time of.
func TestListsAcrossAgentsSayWhichAgentAConversationIsWith(t *testing.T) {
	h, team := newRoomHarness(t, scriptedTurns(textTurn("ok")))
	agent := func(bearer, name string) string {
		t.Helper()
		var out struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(h.expect(bearer, http.MethodPost, "/api/manage/agents", studioBody(studioAgentBody(name, "helps.", "ready")), http.StatusCreated), &out); err != nil {
			t.Fatal(err)
		}
		return out.ID
	}
	say := func(sid, text string) {
		t.Helper()
		if err := h.session(sid).store.AppendAll([]llm.Message{
			llm.UserText(text),
			{Role: llm.RoleAssistant, Content: []llm.Block{{Type: llm.BlockText, Text: "noted"}}},
		}); err != nil {
			t.Fatal(err)
		}
	}
	writer, coder := agent(aliceToken, "Writer"), agent(aliceToken, "Coder")

	// alice: a conversation with each of her Agents, one bound to no Agent,
	// her Writer's assistant window, and a room she is in with bob.
	withWriter := h.studioConversationAs(aliceToken, writer)
	say(withWriter, "the pangolin report, first draft")
	withCoder := h.studioConversationAs(aliceToken, coder)
	say(withCoder, "refactor the pangolin parser")
	plain := h.createAs(aliceToken)
	say(plain, "a pangolin, with no Agent")
	var ensured struct {
		Router string `json:"router_session_id"`
	}
	if err := json.Unmarshal(h.expect(aliceToken, http.MethodPost, "/api/apps/"+writer+"/assistant", "{}", http.StatusOK), &ensured); err != nil || ensured.Router == "" {
		t.Fatalf("the Writer's assistant window: %v %+v", err, ensured)
	}
	say(ensured.Router, "ask the pangolin question for me")
	_, room := h.createRoom(aliceToken, team, "launch", "bob")
	say(room, "the pangolin launch")
	// bob: one of his own with alice's Writer, published and so reached by its link.
	bobs := h.studioConversationAs(bobToken, writer)
	say(bobs, "bob's pangolin")

	type row struct {
		ID        string `json:"id"`
		AgentID   string `json:"agent_id"`
		Assistant *struct {
			Role string `json:"role"`
		} `json:"assistant"`
		Room *struct {
			ID string `json:"id"`
		} `json:"room"`
	}
	page := func(bearer string) map[string]row {
		t.Helper()
		var out struct {
			Sessions []row `json:"sessions"`
		}
		if err := json.Unmarshal(h.expect(bearer, http.MethodGet, "/api/sessions?limit=50", "", http.StatusOK), &out); err != nil {
			t.Fatal(err)
		}
		rows := map[string]row{}
		for _, r := range out.Sessions {
			rows[r.ID] = r
		}
		return rows
	}
	search := func(bearer string) map[string]row {
		t.Helper()
		var out struct {
			Hits []row `json:"hits"`
		}
		if err := json.Unmarshal(h.expect(bearer, http.MethodGet, "/api/sessions/search?q=pangolin&limit=50", "", http.StatusOK), &out); err != nil {
			t.Fatal(err)
		}
		rows := map[string]row{}
		for _, r := range out.Hits {
			rows[r.ID] = r
		}
		return rows
	}
	check := func(where string, rows map[string]row) {
		t.Helper()
		for _, want := range []struct {
			sid, what, agent string
			router, room     bool
		}{
			{withWriter, "her conversation with the Writer", writer, false, false},
			{withCoder, "her conversation with the Coder", coder, false, false},
			{plain, "her conversation with no Agent", "", false, false},
			{ensured.Router, "the Writer's assistant window", writer, true, false},
			{room, "the room she is in", team, false, true},
		} {
			got, listed := rows[want.sid]
			if !listed {
				t.Errorf("%s: %s is missing", where, want.what)
				continue
			}
			if got.AgentID != want.agent {
				t.Errorf("%s: %s is with Agent %q, want %q", where, want.what, got.AgentID, want.agent)
			}
			if router := got.Assistant != nil && got.Assistant.Role == assistantRoleRouter; router != want.router {
				t.Errorf("%s: %s marked as the assistant window: %v, want %v", where, want.what, router, want.router)
			}
			if (got.Room != nil) != want.room {
				t.Errorf("%s: %s marked as a group conversation: %v, want %v", where, want.what, got.Room != nil, want.room)
			}
		}
		if _, listed := rows[bobs]; listed {
			t.Errorf("%s: bob's conversation is in alice's answer", where)
		}
	}
	check("the paged list", page(aliceToken))
	check("the search", search(aliceToken))
	if got := page(bobToken)[bobs]; got.AgentID != writer {
		t.Errorf("bob's conversation with alice's published Writer is with Agent %q, want %q", got.AgentID, writer)
	}

	// The Agents page: the conversation "last used" is the time of.
	var agents struct {
		Agents []struct {
			ID                 string `json:"id"`
			LastConversationAt string `json:"last_conversation_at"`
			LastConversationID string `json:"last_conversation_id"`
		} `json:"agents"`
	}
	if err := json.Unmarshal(h.expect(aliceToken, http.MethodGet, "/api/manage/agents", "", http.StatusOK), &agents); err != nil {
		t.Fatal(err)
	}
	last := map[string]string{}
	for _, a := range agents.Agents {
		if (a.LastConversationAt == "") != (a.LastConversationID == "") {
			t.Errorf("Agent %s: last used at %q in conversation %q; a time and its conversation come together", a.ID, a.LastConversationAt, a.LastConversationID)
		}
		last[a.ID] = a.LastConversationID
	}
	if last[coder] != withCoder {
		t.Errorf("the Coder was last used in %q, want alice's one conversation with it %q", last[coder], withCoder)
	}
	if got := last[writer]; got != withWriter && got != ensured.Router {
		t.Errorf("the Writer was last used in %q, want one of alice's own (%q, or its assistant window %q), never bob's %q", got, withWriter, ensured.Router, bobs)
	}

	// A draft is reached by nobody: its conversations stay the caller's and
	// in the list, with no Agent named.
	var current struct {
		Revision int `json:"revision"`
	}
	if err := json.Unmarshal(h.expect(aliceToken, http.MethodGet, "/api/apps/"+coder, "", http.StatusOK), &current); err != nil {
		t.Fatal(err)
	}
	draft := studioAgentBody("Coder", "helps.", "draft")
	draft["revision"] = current.Revision
	h.expect(aliceToken, http.MethodPatch, "/api/manage/agents/"+coder, studioBody(draft), http.StatusOK)
	if got, listed := page(aliceToken)[withCoder]; !listed || got.AgentID != "" {
		t.Errorf("a conversation with an Agent that is a draft again: listed %v, with Agent %q; want listed, with none", listed, got.AgentID)
	}
	if got, found := search(aliceToken)[withCoder]; !found || got.AgentID != "" {
		t.Errorf("a hit in a conversation with an Agent that is a draft again: found %v, with Agent %q; want found, with none", found, got.AgentID)
	}
}
