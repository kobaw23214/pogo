package web

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/yosukeno/pogo/catalog"
	"github.com/yosukeno/pogo/identity"
	"github.com/yosukeno/pogo/llm"
)

// pagedSessions is what GET /api/sessions answers when asked for a page.
type pagedSessions struct {
	Sessions []struct {
		ID     string `json:"id"`
		Pinned bool   `json:"pinned"`
		Busy   bool   `json:"busy"`
		Room   *struct {
			ID string `json:"id"`
		} `json:"room"`
	} `json:"sessions"`
	Next string `json:"next"`
}

func (p pagedSessions) ids() []string {
	out := []string{}
	for _, row := range p.Sessions {
		out = append(out, row.ID)
	}
	return out
}

func (h *muHarness) sessionPage(bearer, query string) pagedSessions {
	h.t.Helper()
	var out pagedSessions
	if err := json.Unmarshal(h.expect(bearer, http.MethodGet, "/api/sessions?"+query, "", http.StatusOK), &out); err != nil {
		h.t.Fatal(err)
	}
	return out
}

// walkSessionPages follows "next" from the first page to the last.
func (h *muHarness) walkSessionPages(bearer string, limit int) [][]string {
	h.t.Helper()
	var pages [][]string
	query := fmt.Sprintf("limit=%d", limit)
	for range 1000 {
		page := h.sessionPage(bearer, query)
		pages = append(pages, page.ids())
		if page.Next == "" {
			return pages
		}
		query = fmt.Sprintf("limit=%d&cursor=%s", limit, url.QueryEscape(page.Next))
	}
	h.t.Fatal("the pages never ended")
	return nil
}

// lastActive sets when a conversation was last active: its transcript's time
// of last change, which is what the list orders by.
func (h *muHarness) lastActive(sid string, at time.Time) {
	h.t.Helper()
	if err := os.Chtimes(h.mgr.transcriptPath(sid), at, at); err != nil {
		h.t.Fatal(err)
	}
}

// aged creates n conversations for bearer, each a minute less recently
// active than the one before: the first is the most recent, at newest.
func (h *muHarness) aged(bearer string, n int, newest time.Time) []string {
	h.t.Helper()
	ids := make([]string, 0, n)
	for i := 0; i < n; i++ {
		sid := h.createAs(bearer)
		h.lastActive(sid, newest.Add(-time.Duration(i)*time.Minute))
		ids = append(ids, sid)
	}
	return ids
}

// Two accounts page through the list at once. Each page is cut from that
// account's own conversations: full while older ones remain, in the order of
// last activity, and never holding the other account's — whose conversations
// lie between these in time, so cutting first and filtering after would
// leave pages short.
func TestSessionPagesAreCutFromEachAccountsOwnConversations(t *testing.T) {
	h := newMultiuserHarness(t, scriptedTurns(textTurn("ok")))
	newest := time.Now().Add(-time.Hour)
	var alices, bobs []string
	for i := 0; i < 5; i++ {
		a := h.createAs(aliceToken)
		h.lastActive(a, newest.Add(-time.Duration(2*i)*time.Minute))
		alices = append(alices, a)
		if i < 4 {
			b := h.createAs(bobToken)
			h.lastActive(b, newest.Add(-time.Duration(2*i+1)*time.Minute))
			bobs = append(bobs, b)
		}
	}
	if got, want := h.walkSessionPages(aliceToken, 2), [][]string{alices[0:2], alices[2:4], alices[4:5]}; !reflect.DeepEqual(got, want) {
		t.Errorf("alice's pages: %v, want %v", got, want)
	}
	if got, want := h.walkSessionPages(bobToken, 2), [][]string{bobs[0:2], bobs[2:4]}; !reflect.DeepEqual(got, want) {
		t.Errorf("bob's pages: %v, want %v", got, want)
	}
	// One request for everything is the same list, and says nothing follows.
	if all := h.sessionPage(aliceToken, "limit=1000"); !reflect.DeepEqual(all.ids(), alices) || all.Next != "" {
		t.Errorf("alice's whole list: %v next %q, want %v and no next", all.ids(), all.Next, alices)
	}
	// A cursor is for the account it was given to.
	bobsCursor := h.sessionPage(bobToken, "limit=2").Next
	if bobsCursor == "" {
		t.Fatal("setup: bob's first page names no next")
	}
	h.expect(aliceToken, http.MethodGet, "/api/sessions?limit=2&cursor="+url.QueryEscape(bobsCursor), "", http.StatusBadRequest)
	h.expect(bobToken, http.MethodGet, "/api/sessions?limit=2&cursor="+url.QueryEscape(bobsCursor), "", http.StatusOK)
}

// Only a cursor this list gave is a cursor: changed in any one place, cut
// short, lengthened or made up, it is refused with 400, as is a limit that is
// no page size. The one it gave keeps working.
func TestSessionPageRefusesACursorItDidNotGive(t *testing.T) {
	h := newMultiuserHarness(t, scriptedTurns(textTurn("ok")))
	ids := h.aged(aliceToken, 3, time.Now().Add(-time.Hour))
	cursor := h.sessionPage(aliceToken, "limit=1").Next
	if cursor == "" {
		t.Fatal("setup: the first page names no next")
	}
	refused := func(what, query string) {
		t.Helper()
		resp := h.doAs(aliceToken, http.MethodGet, "/api/sessions?"+query, "")
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest {
			t.Errorf("%s (%s): status %d, want 400", what, query, resp.StatusCode)
		}
	}
	const alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_"
	for i := 0; i < len(cursor); i++ {
		for _, swap := range []byte{alphabet[(strings.IndexByte(alphabet, cursor[i])+1+len(alphabet))%len(alphabet)], '.'} {
			if swap == cursor[i] {
				continue
			}
			changed := cursor[:i] + string(swap) + cursor[i+1:]
			refused(fmt.Sprintf("character %d changed", i), "limit=1&cursor="+url.QueryEscape(changed))
		}
	}
	place, seal, _ := strings.Cut(cursor, ".")
	for what, made := range map[string]string{
		"empty":                    "",
		"not a cursor":             "next",
		"the place alone":          place,
		"the seal alone":           seal,
		"the parts swapped":        seal + "." + place,
		"cut short":                cursor[:len(cursor)-1],
		"lengthened":               cursor + "A",
		"padded":                   cursor + "=",
		"another conversation":     strings.Replace(cursor, place, "MTcwMDAwMDAwMDAwMC4"+place[len(place)-8:], 1),
		"far too long":             strings.Repeat("A", 400) + "." + seal,
		"a place with no time":     "LmFiYw." + seal,
		"a place outside the list": "MS4uLi9ldGMvcGFzc3dk." + seal,
	} {
		refused(what, "limit=1&cursor="+url.QueryEscape(made))
	}
	for _, limit := range []string{"", "0", "-1", "1001", "ten", "1.5", "2 "} {
		refused("limit "+limit, "limit="+url.QueryEscape(limit))
	}
	if got := h.sessionPage(aliceToken, "limit=1&cursor="+url.QueryEscape(cursor)).ids(); !reflect.DeepEqual(got, ids[1:2]) {
		t.Errorf("the cursor the list gave: %v, want the second conversation %v", got, ids[1:2])
	}
	// A cursor alone gets the default page size.
	if got := h.sessionPage(aliceToken, "cursor="+url.QueryEscape(cursor)).ids(); !reflect.DeepEqual(got, ids[1:]) {
		t.Errorf("the cursor without a limit: %v, want the rest %v", got, ids[1:])
	}
}

// Conversations started while someone pages through the list are newer than
// every place a cursor names: the next page neither repeats a row nor skips
// one, and the new ones are on the first page the next time it is asked for.
func TestSessionPagesNeitherRepeatNorSkipWhenAConversationStartsMidway(t *testing.T) {
	h := newMultiuserHarness(t, scriptedTurns(textTurn("ok")))
	ids := h.aged(aliceToken, 5, time.Now().Add(-time.Hour))
	first := h.sessionPage(aliceToken, "limit=2")
	if !reflect.DeepEqual(first.ids(), ids[0:2]) || first.Next == "" {
		t.Fatalf("first page: %v next %q, want %v and a next", first.ids(), first.Next, ids[0:2])
	}

	started := h.createAs(aliceToken)
	h.createAs(bobToken)

	seen := append([]string{}, first.ids()...)
	query := "limit=2&cursor=" + url.QueryEscape(first.Next)
	for range 10 {
		page := h.sessionPage(aliceToken, query)
		seen = append(seen, page.ids()...)
		if page.Next == "" {
			break
		}
		query = "limit=2&cursor=" + url.QueryEscape(page.Next)
	}
	if !reflect.DeepEqual(seen, ids) {
		t.Errorf("paged through %v, want each of the five once, in order: %v", seen, ids)
	}
	if again := h.sessionPage(aliceToken, "limit=2").ids(); !reflect.DeepEqual(again, []string{started, ids[0]}) {
		t.Errorf("the first page afterwards: %v, want the new conversation and then %s", again, ids[0])
	}
	// And one deleted between two pages does not break the next: the cursor
	// names a place, not a conversation that has to be there.
	h.expect(aliceToken, http.MethodDelete, "/api/sessions/"+ids[1], "", http.StatusNoContent)
	if after := h.sessionPage(aliceToken, "limit=2&cursor="+url.QueryEscape(first.Next)).ids(); !reflect.DeepEqual(after, ids[2:4]) {
		t.Errorf("after the cursor's own conversation was deleted: %v, want %v", after, ids[2:4])
	}
}

// The first page carries what is listed whatever its age: every pinned
// conversation, and the group conversations of the caller's rooms. Later
// pages carry none of them again.
func TestSessionFirstPageCarriesPinnedAndGroupConversations(t *testing.T) {
	h, agentID := newRoomHarness(t, scriptedTurns(textTurn("ok")))
	ids := h.aged(aliceToken, 5, time.Now().Add(-time.Hour))
	// The oldest is pinned, and stays the oldest (pinning is itself a change).
	pinned := ids[4]
	h.expect(aliceToken, http.MethodPatch, "/api/sessions/"+pinned, `{"pinned":true}`, http.StatusNoContent)
	h.lastActive(pinned, time.Now().Add(-30*24*time.Hour))
	_, roomSID := h.createRoom(aliceToken, agentID, "launch", "bob")
	h.lastActive(roomSID, time.Now().Add(-60*24*time.Hour))
	bobs := h.createAs(bobToken)

	// A page's own conversations in order, and its group conversations (a
	// room has one for each Agent in it: the room's and each member's own).
	split := func(page pagedSessions) (own, group []string) {
		t.Helper()
		for _, row := range page.Sessions {
			if row.Room != nil {
				group = append(group, row.ID)
			} else if len(group) > 0 {
				t.Errorf("row %s follows the group conversations; they come last", row.ID)
			} else {
				own = append(own, row.ID)
			}
		}
		return own, group
	}
	first := h.sessionPage(aliceToken, "limit=2")
	own, group := split(first)
	if want := []string{pinned, ids[0], ids[1]}; !reflect.DeepEqual(own, want) {
		t.Fatalf("alice's first page: %v, want the pinned one and her two most recent: %v", own, want)
	}
	if len(group) == 0 || group[len(group)-1] != roomSID {
		t.Fatalf("alice's first page lists group conversations %v, want the room's, its first conversation (the least recent) last: %s", group, roomSID)
	}
	if !first.Sessions[0].Pinned || first.Next == "" {
		t.Errorf("first page rows: %+v next %q, want the first pinned and a next", first.Sessions, first.Next)
	}
	second := h.sessionPage(aliceToken, "limit=2&cursor="+url.QueryEscape(first.Next))
	if want := ids[2:4]; !reflect.DeepEqual(second.ids(), want) || second.Next != "" {
		t.Errorf("alice's second page: %v next %q, want %v and no next (the pinned and the room's are not repeated)", second.ids(), second.Next, want)
	}

	// The room's other member sees its conversations on their first page,
	// after their own; someone outside it sees none of this.
	bobOwn, bobGroup := split(h.sessionPage(bobToken, "limit=2"))
	if !reflect.DeepEqual(bobOwn, []string{bobs}) || !reflect.DeepEqual(bobGroup, group) {
		t.Errorf("bob's first page: %v and group conversations %v, want his conversation and the room's %v", bobOwn, bobGroup, group)
	}
	if got := h.sessionPage(carolToken, "limit=2").ids(); len(got) != 0 {
		t.Errorf("carol's first page: %v, want nothing", got)
	}
}

// An account with more conversations than a page reaches every one of them:
// a page first, the rest behind "next", down to the oldest. And the order is
// by last activity, so an old conversation taken up again is the first row,
// which the unpaged list (cut by when the catalog row was made) does not
// show at all.
func TestSessionPagesReachTheOldestOfMoreThanTwoHundred(t *testing.T) {
	h := newMultiuserHarness(t, scriptedTurns(textTurn("ok")))
	const more = 3
	ids := h.aged(aliceToken, defaultSessionPage+more, time.Now().Add(-time.Hour))
	oldest := ids[len(ids)-1]

	first := h.sessionPage(aliceToken, fmt.Sprintf("limit=%d", defaultSessionPage))
	if !reflect.DeepEqual(first.ids(), ids[:defaultSessionPage]) || first.Next == "" {
		t.Fatalf("first page: %d rows next %q, want the %d most recently active and a next", len(first.Sessions), first.Next, defaultSessionPage)
	}
	rest := h.sessionPage(aliceToken, "cursor="+url.QueryEscape(first.Next))
	if !reflect.DeepEqual(rest.ids(), ids[defaultSessionPage:]) || rest.Next != "" {
		t.Fatalf("second page: %v next %q, want the last %d down to the oldest and no next", rest.ids(), rest.Next, more)
	}

	if err := h.session(oldest).store.AppendAll([]llm.Message{llm.UserText("where were we")}); err != nil {
		t.Fatal(err)
	}
	if again := h.sessionPage(aliceToken, "limit=2").ids(); len(again) != 2 || again[0] != oldest || again[1] != ids[0] {
		t.Errorf("after the oldest was taken up again: %v, want it first and then %s", again, ids[0])
	}
	// Without a limit or a cursor the answer is the one it always was: no
	// "next", for a page that would not know what to do with it.
	var plain map[string]json.RawMessage
	if err := json.Unmarshal(h.expect(aliceToken, http.MethodGet, "/api/sessions", "", http.StatusOK), &plain); err != nil {
		t.Fatal(err)
	}
	if _, has := plain["next"]; has || plain["sessions"] == nil || plain["cwd"] == nil {
		t.Errorf("the unpaged answer: keys %v, want sessions and cwd and no next", reflect.ValueOf(plain).MapKeys())
	}
}

// The list a conversation page shows is the Agent's own, and it has no pages
// and no cap: every conversation the caller has had with the Agent, more
// than 200, down to the first, and none of anybody else's.
func TestAnAgentsOwnListGivesEveryConversationOfTheCallers(t *testing.T) {
	h := newMultiuserHarness(t, scriptedTurns(textTurn("ok")))
	var bot struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(h.expect(aliceToken, http.MethodPost, "/api/manage/agents", studioBody(studioAgentBody("Alice Bot", "helps.", "ready")), http.StatusCreated), &bot); err != nil {
		t.Fatal(err)
	}
	first := h.studioConversationAs(aliceToken, bot.ID)
	bobs := h.studioConversationAs(bobToken, bot.ID)
	want := map[string]bool{first: true}
	for i := 0; i < defaultSessionPage+2; i++ {
		want[h.studioConversationAs(aliceToken, bot.ID)] = true
	}
	if h.mgr.OwnedIDs(identity.LocalScope("alice"))[first] {
		t.Fatal("setup: alice's first conversation is still among the catalog's newest 200")
	}
	list := func(bearer string) (map[string]bool, bool) {
		t.Helper()
		var out struct {
			Sessions []struct {
				ID string `json:"id"`
			} `json:"sessions"`
			Next *string `json:"next"`
		}
		if err := json.Unmarshal(h.expect(bearer, http.MethodGet, "/api/apps/"+bot.ID+"/sessions", "", http.StatusOK), &out); err != nil {
			t.Fatal(err)
		}
		ids := map[string]bool{}
		for _, row := range out.Sessions {
			ids[row.ID] = true
		}
		return ids, out.Next != nil
	}
	got, paged := list(aliceToken)
	if !reflect.DeepEqual(got, want) || paged {
		t.Errorf("alice's conversations with her Agent: %d listed (the first among them: %v, a next: %v), want all %d and no next", len(got), got[first], paged, len(want))
	}
	if got, _ := list(bobToken); !reflect.DeepEqual(got, map[string]bool{bobs: true}) {
		t.Errorf("bob's conversations with alice's Agent: %v, want only his own %s", got, bobs)
	}
}

// A server without accounts pages the same way: everything is the one
// person's, and the unpaged answer still lists it all.
func TestSessionPagesWithoutAccounts(t *testing.T) {
	h := newHarness(t, scriptedTurns(textTurn("ok")))
	var ids []string
	newest := time.Now().Add(-time.Hour)
	for i := 0; i < 5; i++ {
		sid := h.createSession()
		at := newest.Add(-time.Duration(i) * time.Minute)
		if err := os.Chtimes(h.mgr.transcriptPath(sid), at, at); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, sid)
	}
	page := func(query string) pagedSessions {
		t.Helper()
		resp := h.do(http.MethodGet, "/api/sessions?"+query, "")
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET /api/sessions?%s: %d", query, resp.StatusCode)
		}
		var out pagedSessions
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	first := page("limit=3")
	if !reflect.DeepEqual(first.ids(), ids[:3]) || first.Next == "" {
		t.Fatalf("first page: %v next %q, want %v and a next", first.ids(), first.Next, ids[:3])
	}
	if second := page("limit=3&cursor=" + url.QueryEscape(first.Next)); !reflect.DeepEqual(second.ids(), ids[3:]) || second.Next != "" {
		t.Errorf("second page: %v next %q, want %v and no next", second.ids(), second.Next, ids[3:])
	}
	if all := page(""); len(all.Sessions) != len(ids) || all.Next != "" {
		t.Errorf("the unpaged answer: %d rows next %q, want all %d and no next", len(all.Sessions), all.Next, len(ids))
	}
}

// An Agent's page lists every conversation the caller has had with it, so a
// run in one older than the catalog's newest 200 has to show on its row like
// any other: the activity poll and the runs poll answer for every
// conversation of the caller's, and for nobody else's.
func TestARunInAnOldConversationShowsToItsOwner(t *testing.T) {
	release := make(chan struct{})
	h := newMultiuserHarness(t, func(int) (llm.Response, error) {
		<-release
		return textTurn("done"), nil
	})
	t.Cleanup(func() { close(release) })
	alice := identity.LocalScope("alice")
	old := h.createAs(aliceToken)
	newer := time.Now().Add(time.Hour).UnixMilli()
	for i := 0; i < 200; i++ {
		at := newer + int64(i)
		if err := h.mgr.cfg.Catalog.Create(t.Context(), catalog.Session{ID: fmt.Sprintf("newer-%03d", i), Scope: alice, State: "active", CreatedAt: at, UpdatedAt: at}); err != nil {
			t.Fatal(err)
		}
	}
	if h.mgr.OwnedIDs(alice)[old] {
		t.Fatal("setup: alice's conversation is still among the catalog's newest 200")
	}
	h.expect(aliceToken, http.MethodPost, "/api/sessions/"+old+"/messages", `{"prompt":"work"}`, http.StatusAccepted)
	waitFor(t, 5*time.Second, func() bool { return h.mgr.BusyIDs()[old] })

	busy := func(bearer string) []string {
		t.Helper()
		var out struct {
			Busy []string `json:"busy"`
		}
		if err := json.Unmarshal(h.expect(bearer, http.MethodGet, "/api/sessions/activity", "", http.StatusOK), &out); err != nil {
			t.Fatal(err)
		}
		return out.Busy
	}
	runs := func(bearer string) map[string]runBrief {
		t.Helper()
		var out struct {
			Runs map[string]runBrief `json:"runs"`
		}
		if err := json.Unmarshal(h.expect(bearer, http.MethodGet, "/api/sessions/runs?ids="+old, "", http.StatusOK), &out); err != nil {
			t.Fatal(err)
		}
		return out.Runs
	}
	if got := busy(aliceToken); !reflect.DeepEqual(got, []string{old}) {
		t.Errorf("alice's activity: %v, want her old conversation running: %s", got, old)
	}
	if got := runs(aliceToken); !got[old].Active {
		t.Errorf("alice's runs: %+v, want her old conversation's run", got)
	}
	if got := busy(bobToken); len(got) != 0 {
		t.Errorf("bob's activity: %v, want nothing of alice's", got)
	}
	if got := runs(bobToken); len(got) != 0 {
		t.Errorf("bob's runs: %+v, want nothing of alice's", got)
	}
	// And the page's own row says so.
	if page := h.sessionPage(aliceToken, "limit=5"); len(page.Sessions) == 0 || page.Sessions[0].ID != old || !page.Sessions[0].Busy {
		t.Errorf("alice's first page: %+v, want her running conversation first and marked busy", page.Sessions)
	}
}
