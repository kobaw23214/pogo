package web

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/yosukeno/pogo/catalog"
	"github.com/yosukeno/pogo/identity"
	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/session"
)

// The search endpoint is the index's public face: it must find a session by a
// word that appears only inside the conversation, and refuse an empty query
// rather than return everything (which reads as "all sessions match" in a UI).
func TestSearchEndpointFindsSessionByText(t *testing.T) {
	h := newHarness(t, scriptedTurns(textTurn("quokka facts incoming")))
	sid := h.createSession()
	s := h.start(sid, "tell me about the quokka")
	s.wait(t, EvRunEnd)
	s.close()

	resp := h.do(http.MethodGet, "/api/sessions/search?q=quokka&limit=5", "")
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("search: %d", resp.StatusCode)
	}
	var out struct {
		Q    string `json:"q"`
		Hits []struct {
			ID     string `json:"id"`
			Blocks []struct {
				Text   string `json:"text"`
				Anchor string `json:"anchor"`
			} `json:"blocks"`
		} `json:"hits"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	if len(out.Hits) != 1 || out.Hits[0].ID != sid {
		t.Fatalf("hits = %+v, want exactly session %s", out.Hits, sid)
	}
	// The hit must quote the conversation around the match — the sidebar
	// renders these blocks as the "what matched" lines under the title, each
	// clickable through to the message holding the anchor.
	if len(out.Hits[0].Blocks) == 0 || !strings.Contains(out.Hits[0].Blocks[0].Text, "quokka") {
		t.Fatalf("blocks = %+v, want one quoting the match", out.Hits[0].Blocks)
	}

	// Empty q is a client mistake; answering it with the full listing would
	// render as "everything matched".
	bad := h.do(http.MethodGet, "/api/sessions/search?q="+url.PathEscape("  "), "")
	defer bad.Body.Close()
	if bad.StatusCode != http.StatusBadRequest {
		t.Fatalf("blank q: %d, want 400", bad.StatusCode)
	}
}

// The Studio sidebar searches what was said in this Agent's conversations and
// nowhere else: another Agent's conversation, matching just as well, is not in
// its answer. Hits quote the match, as the sidebar shows them under the name.
func TestStudioSearchStaysWithTheAgentsConversations(t *testing.T) {
	h, _ := newStudioHarness(t, []llm.Response{textTurn("noted"), textTurn("noted")})
	alpha := createStudioAgent(t, h, "Alpha", "Be brief.", "ready")
	beta := createStudioAgent(t, h, "Beta", "Be brief.", "ready")
	sa := startStudioConversation(t, h, alpha.ID)
	studioAsk(t, h, sa, "the wombat plan for alpha")
	sb := startStudioConversation(t, h, beta.ID)
	studioAsk(t, h, sb, "a wombat plan for beta")

	for _, tc := range []struct{ agent, want string }{{alpha.ID, sa}, {beta.ID, sb}} {
		resp := h.do(http.MethodGet, "/api/apps/"+tc.agent+"/sessions/search?q=wombat", "")
		var out struct {
			Hits []struct {
				ID     string `json:"id"`
				Blocks []struct {
					Text   string `json:"text"`
					Anchor string `json:"anchor"`
				} `json:"blocks"`
			} `json:"hits"`
		}
		err := json.NewDecoder(resp.Body).Decode(&out)
		resp.Body.Close()
		if err != nil || resp.StatusCode != http.StatusOK {
			t.Fatalf("search %s: %d %v", tc.agent, resp.StatusCode, err)
		}
		if len(out.Hits) != 1 || out.Hits[0].ID != tc.want {
			t.Fatalf("agent %s: hits = %+v, want only its own conversation %s", tc.agent, out.Hits, tc.want)
		}
		if len(out.Hits[0].Blocks) == 0 || !strings.Contains(out.Hits[0].Blocks[0].Text, "wombat") || out.Hits[0].Blocks[0].Anchor == "" {
			t.Fatalf("agent %s: blocks = %+v, want one quoting the match with an anchor", tc.agent, out.Hits[0].Blocks)
		}
	}
	if code := studioStatus(t, h, http.MethodGet, "/api/apps/"+alpha.ID+"/sessions/search?q=+", ""); code != http.StatusBadRequest {
		t.Fatalf("blank q: %d, want 400", code)
	}
	if code := studioStatus(t, h, http.MethodGet, "/api/apps/no-such-agent/sessions/search?q=wombat", ""); code != http.StatusNotFound {
		t.Fatalf("unknown agent: %d, want 404", code)
	}
}

// The Studio search answers for the caller alone, worked out from one look at
// whose conversations are whose: two accounts using the same Agent never find
// each other's, not even by crowding the ranking; every one of the caller's
// conversations is in scope, older ones past the sidebar's newest 200 too; a
// room's members find its conversation and nobody else does; and a query
// past the ceiling is the caller's mistake (400, with a code the page tells
// apart from a failure) whether or not they have anything to search.
func TestStudioSearchAnswersForTheCallerAlone(t *testing.T) {
	h, agentID := newRoomHarness(t, scriptedTurns(textTurn("ok")))
	start := func(bearer string) string {
		t.Helper()
		var out struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(h.expect(bearer, http.MethodPost, "/api/apps/"+agentID+"/sessions", "", http.StatusCreated), &out); err != nil {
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
	search := func(bearer, q string, limit int) map[string]bool {
		t.Helper()
		path := "/api/apps/" + agentID + "/sessions/search?q=" + url.QueryEscape(q) + "&limit=" + strconv.Itoa(limit)
		var out struct {
			Hits []struct {
				ID string `json:"id"`
			} `json:"hits"`
		}
		if err := json.Unmarshal(h.expect(bearer, http.MethodGet, path, "", http.StatusOK), &out); err != nil {
			t.Fatal(err)
		}
		ids := map[string]bool{}
		for _, hit := range out.Hits {
			ids[hit.ID] = true
		}
		return ids
	}

	// Bob says the word more often, so his conversations would rank first
	// were they in alice's ranking.
	mine := start(aliceToken)
	say(mine, "the kumquat budget, once, among other words "+strings.Repeat("filler ", 30))
	// Alice has 200 newer conversations besides, more than the catalog's list
	// gives (the sidebar's newest 200): hers with this Agent is past them all
	// and is still found.
	newer := time.Now().Add(time.Hour).UnixMilli()
	for i := 0; i < 200; i++ {
		at := newer + int64(i)
		if err := h.mgr.cfg.Catalog.Create(t.Context(), catalog.Session{ID: fmt.Sprintf("newer-%03d", i), Scope: identity.LocalScope("alice"), State: "active", CreatedAt: at, UpdatedAt: at}); err != nil {
			t.Fatal(err)
		}
	}
	if h.mgr.OwnedIDs(identity.LocalScope("alice"))[mine] {
		t.Fatal("setup: alice's conversation is still among her newest 200")
	}
	var bobs []string
	for i := 0; i < 3; i++ {
		sid := start(bobToken)
		say(sid, "kumquat kumquat kumquat: bob's numbers")
		bobs = append(bobs, sid)
	}
	rid, room := h.createRoom(aliceToken, agentID, "Kumquat room", "bob")
	say(room, "a kumquat plan for the whole team")

	if got := search(aliceToken, "kumquat", 10); len(got) != 2 || !got[mine] || !got[room] {
		t.Fatalf("alice found %v, want her own %s and the room's %s", got, mine, room)
	}
	if got := search(aliceToken, "kumquat", 1); len(got) != 1 || !(got[mine] || got[room]) {
		t.Fatalf("alice with limit 1 found %v: another account's conversations took the place", got)
	}
	if got := search(bobToken, "kumquat", 10); len(got) != 4 || got[mine] || !got[room] {
		t.Fatalf("bob found %v, want his three and the room's, never alice's", got)
	}
	if got := search(carolToken, "kumquat", 10); len(got) != 0 {
		t.Fatalf("carol, in no room and with no conversations, found %v", got)
	}
	// Carol joins the room and finds it; leaving takes it away again.
	h.expect(aliceToken, http.MethodPost, "/api/rooms/"+rid+"/members", `{"username":"carol"}`, http.StatusOK)
	if got := search(carolToken, "kumquat", 10); len(got) != 1 || !got[room] {
		t.Fatalf("carol as a member found %v, want the room's %s", got, room)
	}
	h.expect(carolToken, http.MethodDelete, "/api/rooms/"+rid+"/members/carol", "", http.StatusNoContent)
	if got := search(carolToken, "kumquat", 10); len(got) != 0 {
		t.Fatalf("carol after leaving found %v", got)
	}

	// Too long, by characters or by words: refused for someone with
	// conversations and for someone without, before anything is searched.
	for _, bearer := range []string{aliceToken, carolToken} {
		for _, q := range []string{strings.Repeat("k", session.MaxSearchQueryRunes+1), strings.Repeat("kumquat ", session.MaxSearchTerms+1)} {
			body := h.expect(bearer, http.MethodGet, "/api/apps/"+agentID+"/sessions/search?q="+url.QueryEscape(q), "", http.StatusBadRequest)
			var refusal struct {
				Code string `json:"code"`
			}
			if err := json.Unmarshal(body, &refusal); err != nil || refusal.Code != "search_query_too_long" {
				t.Fatalf("a query of %d bytes: %s, want the code search_query_too_long", len(q), body)
			}
		}
	}
	if got := search(aliceToken, strings.TrimSpace(strings.Repeat("kumquat ", session.MaxSearchTerms)), 10); len(got) != 2 {
		t.Fatalf("a query right at the ceiling found %v", got)
	}
}

// The global search reaches every one of the caller's conversations. Whose
// conversations are whose came from the catalog's list, which stops at the
// newest 200 (the sidebar's), so an account with more could not find its
// older ones. Another account still finds none of them.
func TestGlobalSearchReachesEveryOneOfTheCallersConversations(t *testing.T) {
	h := newMultiuserHarness(t, scriptedTurns(textTurn("ok")))
	alice := identity.LocalScope("alice")
	first := h.createAs(aliceToken)
	if err := h.session(first).store.AppendAll([]llm.Message{
		llm.UserText("the persimmon ledger from the first week"),
		{Role: llm.RoleAssistant, Content: []llm.Block{{Type: llm.BlockText, Text: "noted"}}},
	}); err != nil {
		t.Fatal(err)
	}
	if !h.mgr.OwnedIDs(alice)[first] {
		t.Fatal("setup: alice's conversation is not hers in the catalog")
	}
	newer := time.Now().Add(time.Hour).UnixMilli()
	for i := 0; i < 200; i++ {
		at := newer + int64(i)
		if err := h.mgr.cfg.Catalog.Create(t.Context(), catalog.Session{ID: fmt.Sprintf("newer-%03d", i), Scope: alice, State: "active", CreatedAt: at, UpdatedAt: at}); err != nil {
			t.Fatal(err)
		}
	}
	if h.mgr.OwnedIDs(alice)[first] {
		t.Fatal("setup: alice's first conversation is still among her newest 200")
	}
	search := func(bearer string) []string {
		t.Helper()
		var out struct {
			Hits []struct {
				ID string `json:"id"`
			} `json:"hits"`
		}
		if err := json.Unmarshal(h.expect(bearer, http.MethodGet, "/api/sessions/search?q=persimmon", "", http.StatusOK), &out); err != nil {
			t.Fatal(err)
		}
		ids := []string{}
		for _, hit := range out.Hits {
			ids = append(ids, hit.ID)
		}
		return ids
	}
	if got := search(aliceToken); len(got) != 1 || got[0] != first {
		t.Fatalf("alice found %v, want her first conversation %s", got, first)
	}
	if got := search(bobToken); len(got) != 0 {
		t.Fatalf("bob found %v among alice's conversations", got)
	}
}
