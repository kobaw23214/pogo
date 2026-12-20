package web

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

// reachCase is one route that takes an Agent id, in its path, its query or its
// body.
type reachCase struct {
	name, method string
	path, body   func(id string) string
	// app says the route lives under /api/apps/{aid}: an Agent the caller does
	// not reach is then a 404 there, as on the Agent's own page.
	app bool
}

func reachCases(rid string) []reachCase {
	at := func(format string) func(string) string {
		return func(id string) string { return strings.ReplaceAll(format, "{id}", id) }
	}
	none := func(string) string { return "" }
	lit := func(body string) func(string) string { return func(string) string { return body } }
	flows := "/api/apps/{id}/agent-workflows"
	return []reachCase{
		{"the flows of an Agent", "GET", at(flows), none, true},
		{"flows: list", "POST", at(flows + "/read"), lit(`{"action":"list"}`), true},
		{"flows: capabilities", "POST", at(flows + "/read"), lit(`{"action":"capabilities"}`), true},
		{"flows: resources", "POST", at(flows + "/read"), lit(`{"action":"resources"}`), true},
		{"flows: run status", "POST", at(flows + "/read"), lit(`{"action":"run_status"}`), true},
		// A candidate flow is checked against the Agent's own skills: the
		// answer said which skills a draft had been given.
		{"flows: validate a candidate", "POST", at(flows + "/read"), lit(`{"action":"validate","definition":{"name":"n","steps":[{"id":"a","kind":"agent","task":"t","skills":["probe"]}]}}`), true},
		{"flows: create", "POST", at(flows + "/edit"), lit(`{"action":"create","request_id":"reach-1","name":"n","steps":[{"id":"a","kind":"confirm","prompt":"p"}]}`), true},
		{"flows: a layout", "GET", at(flows + "/wf_reach/layout"), none, true},
		{"flows: save a layout", "PUT", at(flows + "/wf_reach/layout"), lit(`{}`), true},
		{"flows: a run's activity", "GET", at(flows + "/wf_reach/runs/afr_reach/activity"), none, true},
		{"the skills written with an Agent", "GET", at("/api/apps/{id}/authored-skills"), none, true},
		{"the shortcuts kept beside an Agent", "GET", at("/api/shortcuts?agent_id={id}"), none, false},
		{"the bookmarks kept beside an Agent", "GET", at("/api/browser/bookmarks?agent_id={id}"), none, false},
		{"the tools of an Agent", "GET", at("/api/tools?agent_id={id}"), none, false},
		{"a shortcut of an Agent into the library", "POST", lit("/api/information/import-shortcut"), at(`{"revision":0,"parent_id":"","source_agent_id":"{id}","shortcut_id":"reach"}`), false},
		{"a scheduled task for an Agent", "POST", lit("/api/schedule/jobs"), func(id string) string {
			// A task's name is short, and one of a kind.
			return `{"agent_id":"` + id + `","name":"reach-` + randomID(6) + `","title":"t","prompt":"p","timezone":"Asia/Shanghai","kind":"every","every_sec":3600}`
		}, false},
		{"starter cards for an Agent being edited", "POST", lit("/api/manage/agents/generate-starters"), at(`{"agent_id":"{id}","name":"n","description":"d","instructions":"i","model":"k3","models":["k3"],"skills":[],"mcp_servers":[],"tools":[],"count":1}`), false},
		{"an Agent into a room", "POST", lit("/api/rooms/" + rid + "/agents"), at(`{"agent_id":"{id}"}`), false},
	}
}

// ask sends one of the routes for an Agent id, and returns the answer with the
// id taken out of it: two ids are answered alike when what is left is equal.
func (c reachCase) ask(h *muHarness, bearer, id string) (int, string) {
	h.t.Helper()
	resp := h.doAs(bearer, c.method, c.path(id), c.body(id))
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	return resp.StatusCode, strings.ReplaceAll(string(raw), id, "{id}")
}

// An Agent the caller does not reach is answered as an id that is no Agent,
// by every route that takes an Agent id.
//
// Three ids are worth the same to an account that is not the Agent's: another
// account's draft, another account's own assistant, and an id that is no
// Agent at all. The Agent's page says so of all three (reachableAgent). The
// routes here each asked a question of their own instead — "is it published",
// "is it published, or is the caller an operator", or nothing — so that:
//
//   - the flows of an Agent answered 200 and 403 for any id, where its page
//     answers 404, and checked a candidate flow against a draft's own skills;
//   - another account's assistant, published like any Agent, was answered as
//     one the caller reaches: its shortcuts, tools and bookmarks came back,
//     and a scheduled task could be made for it;
//   - an operator was given another account's draft by its id, starter cards
//     and all, though the draft is in no list of the operator's
//     (studio_owners.go) and the operator may not change it;
//   - starter cards were generated against any Agent's selection, a draft's
//     included, where an id that is no Agent was refused.
func TestRoutesTakingAnAgentIDAnswerAnUnreachedAgentAsAMissingOne(t *testing.T) {
	scheduleEnv(t)
	h, team := newRoomHarness(t, scriptedTurns(textTurn("ok")))
	create := func(bearer, name, status string) string {
		t.Helper()
		def := studioAgentBody(name, "works for its account.", status)
		def["starters"] = []map[string]any{{"title": "STARTER OF " + name, "prompt": "PROMPT OF " + name}}
		var a struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(h.expect(bearer, http.MethodPost, "/api/manage/agents", studioBody(def), http.StatusCreated), &a); err != nil {
			t.Fatal(err)
		}
		return a.ID
	}
	draft := create(aliceToken, "ALICE-DRAFT", "draft")
	published := create(aliceToken, "ALICE-PUBLISHED", "ready")
	var assistant superEnsured
	if err := json.Unmarshal(h.expect(aliceToken, http.MethodPost, "/api/me/assistant", "", http.StatusOK), &assistant); err != nil || assistant.AgentID == "" {
		t.Fatalf("alice's assistant: %v %+v", err, assistant)
	}
	// A room of bob's, to add Agents to; alice is not in it.
	rid, _ := h.createRoom(bobToken, team, "bob's room")
	cases := reachCases(rid)
	missing := func() string { return "ag_" + randomID(16) }

	// 1. An ordinary account, and an operator: another account's draft and
	// another account's assistant are answered as an id that is no Agent.
	for _, caller := range []struct{ name, bearer string }{{"bob", bobToken}, {"the operator", h.token}} {
		for _, c := range cases {
			if caller.bearer == h.token && strings.HasPrefix(c.name, "an Agent into a room") {
				continue // the room is bob's: the operator is not in it
			}
			wantStatus, wantBody := c.ask(h, caller.bearer, missing())
			if c.app && wantStatus != http.StatusNotFound {
				t.Errorf("%s, %s, an id that is no Agent: %d (%s), want 404 as on the Agent's page", caller.name, c.name, wantStatus, clipText(wantBody, 160))
			}
			for _, other := range []struct{ what, id string }{{"alice's draft", draft}, {"alice's own assistant", assistant.AgentID}} {
				status, body := c.ask(h, caller.bearer, other.id)
				if status != wantStatus || body != wantBody {
					t.Errorf("%s, %s, %s: %d (%s)\n\tan id that is no Agent: %d (%s)", caller.name, c.name, other.what, status, clipText(body, 200), wantStatus, clipText(wantBody, 200))
				}
				if strings.Contains(body, "STARTER OF") || strings.Contains(body, "PROMPT OF") {
					t.Errorf("%s, %s, %s: the answer carries its starter cards", caller.name, c.name, other.what)
				}
			}
		}
	}

	// 2. What is reached stays reached.
	ok := func(what, bearer, method, path, body string, want ...int) string {
		t.Helper()
		resp := h.doAs(bearer, method, path, body)
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		for _, code := range want {
			if resp.StatusCode == code {
				return string(raw)
			}
		}
		t.Errorf("%s: %s %s: %d (%s), want %v", what, method, path, resp.StatusCode, clipText(string(raw), 200), want)
		return string(raw)
	}
	// A published Agent, by its link, for anyone.
	for _, c := range cases {
		switch {
		case strings.HasPrefix(c.name, "flows: a "), c.name == "flows: save a layout", c.name == "flows: create", c.name == "flows: validate a candidate":
			continue // these need a flow, or the flow tools the Agent was not given
		case c.name == "a shortcut of an Agent into the library", c.name == "starter cards for an Agent being edited":
			continue // the first needs a shortcut; the second is the owner's, below
		}
		want := http.StatusOK
		if c.method == "POST" && !strings.HasPrefix(c.name, "flows") {
			want = http.StatusCreated
		}
		if status, body := c.ask(h, bobToken, published); status != want {
			t.Errorf("bob, %s, alice's published Agent: %d (%s), want %d", c.name, status, clipText(body, 200), want)
		}
	}
	if body := ok("bob, the shortcuts beside alice's published Agent", bobToken, "GET", "/api/shortcuts?agent_id="+published, "", http.StatusOK); !strings.Contains(body, "STARTER OF ALICE-PUBLISHED") {
		t.Errorf("the starter cards of a published Agent are part of what its link gives: %s", clipText(body, 200))
	}
	// Its own account reaches a draft where an operator used to: beside the
	// Agents page, which lists it.
	if body := ok("alice, the shortcuts beside her own draft", aliceToken, "GET", "/api/shortcuts?agent_id="+draft, "", http.StatusOK); !strings.Contains(body, "STARTER OF ALICE-DRAFT") {
		t.Errorf("alice's own draft, its starter cards: %s", clipText(body, 200))
	}
	ok("alice, the skills written with her own draft", aliceToken, "GET", "/api/apps/"+draft+"/authored-skills", "", http.StatusOK)
	ok("alice, the bookmarks beside her own draft", aliceToken, "GET", "/api/browser/bookmarks?agent_id="+draft, "", http.StatusOK)
	// Generating starter cards for it gets as far as the model (whose scripted
	// answer here is no list of cards).
	ok("alice, starter cards for her own draft", aliceToken, "POST", "/api/manage/agents/generate-starters",
		`{"agent_id":"`+draft+`","name":"n","description":"d","instructions":"i","model":"k3","models":["k3"],"skills":[],"mcp_servers":[],"tools":[],"count":1}`, http.StatusBadGateway)
	// A draft is not a page, for its own account either, and its flows follow.
	ok("alice, the flows of her own draft", aliceToken, "GET", "/api/apps/"+draft+"/agent-workflows", "", http.StatusNotFound)
	// Her own assistant.
	ok("alice, the flows of her own assistant", aliceToken, "GET", "/api/apps/"+assistant.AgentID+"/agent-workflows", "", http.StatusOK)
	ok("alice, the shortcuts beside her own assistant", aliceToken, "GET", "/api/shortcuts?agent_id="+assistant.AgentID, "", http.StatusOK)
	// An Agent from before Agents had owners is the operators': a draft too.
	legacy, err := h.mgr.studio.put("", studioInput{Name: "LEGACY-DRAFT", Instructions: "from before owners", Model: "k3", Status: "draft"}, 0)
	if err != nil {
		t.Fatal(err)
	}
	ok("the operator, the shortcuts beside the operators' older draft", h.token, "GET", "/api/shortcuts?agent_id="+legacy.ID, "", http.StatusOK)
	ok("the operator, the skills written with the operators' older draft", h.token, "GET", "/api/apps/"+legacy.ID+"/authored-skills", "", http.StatusOK)
	if status, _ := (reachCase{method: "GET", path: func(id string) string { return "/api/shortcuts?agent_id=" + id }, body: func(string) string { return "" }}).ask(h, bobToken, legacy.ID); status != http.StatusNotFound {
		t.Errorf("bob, the operators' older draft: %d, want 404", status)
	}

	// 3. In a room, a member's own assistant is reached by the others there:
	// the room's page asks these of it.
	h.createMyRoom(aliceToken, "alice's room", "carol")
	ok("carol, in a room with alice's assistant, its run status", carolToken, "POST", "/api/apps/"+assistant.AgentID+"/agent-workflows/read", `{"action":"run_status"}`, http.StatusOK)
	ok("carol, in a room with alice's assistant, its shortcuts", carolToken, "GET", "/api/shortcuts?agent_id="+assistant.AgentID, "", http.StatusOK)
	ok("carol, in a room with alice's assistant, its tools", carolToken, "GET", "/api/tools?agent_id="+assistant.AgentID, "", http.StatusOK)
	// But it is alice's, not carol's to run on her own: no scheduled task.
	for _, c := range cases {
		if c.name != "a scheduled task for an Agent" {
			continue
		}
		wantStatus, wantBody := c.ask(h, carolToken, missing())
		if status, body := c.ask(h, carolToken, assistant.AgentID); status != wantStatus || body != wantBody {
			t.Errorf("carol, in a room with alice's assistant, %s: %d (%s), want what an id that is no Agent gets: %d (%s)", c.name, status, clipText(body, 200), wantStatus, clipText(wantBody, 200))
		}
	}
}
