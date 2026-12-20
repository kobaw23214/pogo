package web

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/yosukeno/pogo/llm"
)

// The search over saved conversations ranks only the caller's own.
//
// It used to rank every account's transcripts together, take the top of the
// list, and only then drop what the caller does not own. Nothing of another
// account's was returned, but its conversations took places in the ranking:
// with one conversation of their own that holds a word, a caller who asked
// for one result got none whenever another account had said the same word.
// That is an answer to "has anyone else written this?", for any string of
// three characters or more (the index matches substrings), and a pasted key
// can be read out that way one character at a time. Owned sessions are now
// the scope of the query itself, before ranking and the limit, as the
// assistant's search and the Studio search already do.
func TestSearchRanksOnlyTheCallersOwnConversations(t *testing.T) {
	h := newMultiuserHarness(t, func(int) (llm.Response, error) { return textTurn("ok"), nil })
	say := func(bearer, text string) string {
		t.Helper()
		sid := h.createAs(bearer)
		if err := h.session(sid).store.AppendAll([]llm.Message{
			llm.UserText(text),
			{Role: llm.RoleAssistant, Content: []llm.Block{{Type: llm.BlockText, Text: "noted"}}},
		}); err != nil {
			t.Fatal(err)
		}
		return sid
	}
	// Bob's conversations say the word more often, so they rank first.
	for i := 0; i < 3; i++ {
		say(bobToken, "zqxkey zqxkey zqxkey zqxkey: bob's deploy key")
	}
	mine := say(aliceToken, "a long note that mentions zqxkey once, among many other words that dilute the match "+strings.Repeat("filler ", 40))

	search := func(bearer, q string, limit int) []string {
		t.Helper()
		resp := h.doAs(bearer, http.MethodGet, "/api/sessions/search?q="+url.QueryEscape(q)+"&limit="+string(rune('0'+limit)), "")
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("search %q: %d", q, resp.StatusCode)
		}
		var out struct {
			Hits []struct {
				ID string `json:"id"`
			} `json:"hits"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
			t.Fatal(err)
		}
		var ids []string
		for _, hit := range out.Hits {
			ids = append(ids, hit.ID)
		}
		return ids
	}
	for _, q := range []string{"zqxkey", "zq"} { // the index's match, and the short-query path
		if got := search(aliceToken, q, 1); len(got) != 1 || got[0] != mine {
			t.Errorf("alice searching %q with limit 1 got %v, want her own conversation %s: "+
				"another account's conversations took the places", q, got, mine)
		}
	}
	if got := search(bobToken, "zqxkey", 5); len(got) != 3 {
		t.Errorf("bob sees %d of his three conversations: %v", len(got), got)
	}
	for _, id := range search(bobToken, "zqxkey", 5) {
		if id == mine {
			t.Error("bob's search returned alice's conversation")
		}
	}
}

// A search query has a ceiling. Each word becomes a phrase of the index's
// match and is then looked for again in every message of every hit to quote
// it, so a query of a few thousand words made one request cost what thousands
// of searches cost, and any account could send one. A query past the ceiling
// is refused as a client mistake; an ordinary one is not affected.
func TestSearchRefusesAnOversizedQuery(t *testing.T) {
	h := newHarness(t, scriptedTurns(textTurn("ok")))
	for _, q := range []string{strings.Repeat("ab ", 200), strings.Repeat("x", 1000)} {
		resp := h.do(http.MethodGet, "/api/sessions/search?q="+url.QueryEscape(q), "")
		resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest {
			t.Errorf("a query of %d bytes: status %d, want 400", len(q), resp.StatusCode)
		}
	}
	resp := h.do(http.MethodGet, "/api/sessions/search?q="+url.QueryEscape("an ordinary query of a few words"), "")
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("an ordinary query: status %d", resp.StatusCode)
	}
}
