package web

// Searching chat lines across the caller's rooms (room_search.go).

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func (h *muHarness) roomSearch(bearer, query string) []roomSearchHit {
	h.t.Helper()
	var out struct {
		Hits []roomSearchHit `json:"hits"`
	}
	if err := json.Unmarshal(h.expect(bearer, http.MethodGet, "/api/rooms/search?"+query, "", http.StatusOK), &out); err != nil {
		h.t.Fatal(err)
	}
	return out.Hits
}

// A member finds what was said in their own rooms only: by words in the
// line or the names of its files, all terms at once, newest first. Recalled
// lines and system lines are not found; a viewer searches like a member.
func TestRoomSearchFindsWhatWasSaidInTheCallersRooms(t *testing.T) {
	h, agentID := newRoomHarness(t, scriptedTurns(textTurn("ok")))
	_, weekly := h.createRoom(aliceToken, agentID, "周报", "bob")
	budgetRoom, budget := h.createRoom(aliceToken, agentID, "预算")
	h.expect(aliceToken, http.MethodPost, "/api/rooms/"+budgetRoom+"/members", `{"username":"carol","role":"viewer"}`, http.StatusOK)

	h.postChat(bobToken, weekly, "第 46 周的数据整理好了，退款单已经剔掉")
	shot := h.uploadAs(bobToken, weekly, "W46-sales.csv", []byte("week,sales\n46,1410\n"))
	h.shareAs(bobToken, weekly, "原始数据在这个文件里", http.StatusCreated, shot.Path)
	h.postChat(aliceToken, budget, "下季度预算先按第 46 周的数字估")
	gone := h.postChat(aliceToken, budget, "第 46 周这条我说错了")
	h.expect(aliceToken, http.MethodPost, "/api/sessions/"+budget+"/room-log/"+gone.ID+"/recall", "", http.StatusOK)

	q := func(s string) string { return "q=" + url.QueryEscape(s) }
	// alice is in both rooms: both lines, newest first, the recalled one left out.
	hits := h.roomSearch(aliceToken, q("第 46 周"))
	if len(hits) != 2 || hits[0].SessionID != budget || hits[1].SessionID != weekly || hits[0].Seq <= 0 {
		t.Fatalf("alice's hits = %+v", hits)
	}
	if hits[0].Title != "预算" || hits[0].Author != "alice" || !strings.Contains(hits[0].Snippet, "第 46 周") {
		t.Fatalf("a hit's details = %+v", hits[0])
	}
	// bob is only in the weekly room.
	if hits := h.roomSearch(bobToken, q("第 46 周")); len(hits) != 1 || hits[0].SessionID != weekly {
		t.Fatalf("bob's hits = %+v", hits)
	}
	// A viewer searches the room they watch.
	if hits := h.roomSearch(carolToken, q("预算")); len(hits) != 1 || hits[0].SessionID != budget {
		t.Fatalf("carol's hits = %+v", hits)
	}
	// File names count, case does not, and every term must be there.
	if hits := h.roomSearch(aliceToken, q("w46-SALES")); len(hits) != 1 || len(hits[0].Files) != 1 || hits[0].Files[0] != "W46-sales.csv" {
		t.Fatalf("by file name: %+v", hits)
	}
	if hits := h.roomSearch(aliceToken, q("退款单 第 46 周")); len(hits) != 1 || hits[0].SessionID != weekly {
		t.Fatalf("all terms: %+v", hits)
	}
	if hits := h.roomSearch(aliceToken, q("退款单 预算")); len(hits) != 0 {
		t.Fatalf("terms from different lines matched one: %+v", hits)
	}
	// What the room was told about itself is not chat.
	if hits := h.roomSearch(aliceToken, q("carol")); len(hits) != 0 {
		t.Fatalf("a system line was found: %+v", hits)
	}
	// Narrowed to one Agent's rooms, and limited.
	if hits := h.roomSearch(aliceToken, q("第 46 周")+"&agent_id=someone-else"); len(hits) != 0 {
		t.Fatalf("another Agent's rooms: %+v", hits)
	}
	if hits := h.roomSearch(aliceToken, q("第 46 周")+"&limit=1"); len(hits) != 1 {
		t.Fatalf("limit=1: %+v", hits)
	}
	h.expect(aliceToken, http.MethodGet, "/api/rooms/search?q=", "", http.StatusBadRequest)
}

func TestRoomSnippetCentresOnTheMatch(t *testing.T) {
	long := strings.Repeat("前", 200) + "关键词" + strings.Repeat("后", 200)
	got := roomSnippet(long, []string{"关键词"})
	if !strings.Contains(got, "关键词") || !strings.HasPrefix(got, "…") || !strings.HasSuffix(got, "…") {
		t.Fatalf("snippet = %q", got)
	}
	if n := len([]rune(strings.Trim(got, "…"))); n != roomSnippetRunes {
		t.Fatalf("snippet has %d runes", n)
	}
	if got := roomSnippet("短的\n一行", []string{"短"}); got != "短的 一行" {
		t.Fatalf("short text = %q", got)
	}
}
