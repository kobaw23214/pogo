package web

// Public rooms: what an outsider is shown and what stays inside, the life of
// a request to join, and what happens to requests when the room changes.

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"
)

func (h *muHarness) publicRooms(bearer, query string) ([]roomPublicView, string) {
	h.t.Helper()
	raw := h.expect(bearer, http.MethodGet, "/api/rooms/public"+query, "", http.StatusOK)
	var out struct {
		Rooms []roomPublicView `json:"rooms"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		h.t.Fatal(err)
	}
	return out.Rooms, string(raw)
}

func (h *muHarness) roomAs(bearer, rid string) roomView {
	h.t.Helper()
	var out struct {
		Room roomView `json:"room"`
	}
	if err := json.Unmarshal(h.expect(bearer, http.MethodGet, "/api/rooms/"+rid, "", http.StatusOK), &out); err != nil {
		h.t.Fatal(err)
	}
	return out.Room
}

func (h *muHarness) systemEvents(sid string) []string {
	h.t.Helper()
	var out []string
	for _, e := range h.session(sid).roomLogPage(0, 50) {
		if e.Kind == roomKindSystem {
			out = append(out, e.Event+":"+e.Subject)
		}
	}
	return out
}

// A private room cannot be found or asked to join, and answers an outsider
// exactly as a room that does not exist. A public one shows its card and
// nothing from inside.
func TestPublicRoomsShowACardAndNothingElse(t *testing.T) {
	h, agentID := newRoomHarness(t, scriptedTurns(textTurn("ok")))
	rid, sid := h.createRoom(aliceToken, agentID, "周报", "bob")
	hidden, _ := h.createRoom(aliceToken, agentID, "私下商量", "bob")

	if rooms, _ := h.publicRooms(carolToken, ""); len(rooms) != 0 {
		t.Fatalf("private rooms were listed: %+v", rooms)
	}
	h.expect(carolToken, http.MethodPost, "/api/rooms/"+rid+"/requests", `{}`, http.StatusNotFound)
	h.expect(carolToken, http.MethodPost, "/api/rooms/ffffffffffffffff/requests", `{}`, http.StatusNotFound)

	// Only the owner decides who can find the room.
	h.expect(bobToken, http.MethodPatch, "/api/rooms/"+rid, `{"visibility":"public"}`, http.StatusForbidden)
	h.expect(aliceToken, http.MethodPatch, "/api/rooms/"+rid, `{"visibility":"open"}`, http.StatusBadRequest)
	h.expect(aliceToken, http.MethodPatch, "/api/rooms/"+rid, `{"description":"`+strings.Repeat("长", roomMaxDescription+1)+`"}`, http.StatusBadRequest)
	h.expect(aliceToken, http.MethodPatch, "/api/rooms/"+rid, `{"visibility":"public","description":"每周一起\n整理周报"}`, http.StatusOK)
	if v := h.roomAs(bobToken, rid); v.Visibility != roomVisibilityPublic || v.Description != "每周一起 整理周报" {
		t.Fatalf("after making it public: visibility %q, description %q", v.Visibility, v.Description)
	}
	if got := h.systemEvents(sid); len(got) != 1 || got[0] != "visibility_public:" {
		t.Fatalf("members were not told the room went public: %v", got)
	}

	rooms, raw := h.publicRooms(carolToken, "")
	if len(rooms) != 1 {
		t.Fatalf("carol finds %d rooms, want the one public room", len(rooms))
	}
	card := rooms[0]
	if card.ID != rid || card.Title != "周报" || card.Description != "每周一起 整理周报" ||
		card.Owner != "alice" || card.Members != 2 || card.Max != roomMaxMembers {
		t.Fatalf("card = %+v", card)
	}
	// Nor what the room is made around: the Agent's name is the members'.
	if card.MyRole != "" || card.SessionID != "" || card.Request != "" || card.AgentName != "" {
		t.Fatalf("an outsider's card says too much: %+v", card)
	}
	// Nothing from inside: not the conversation's id, not who else is in it,
	// not the private room.
	for _, secret := range []string{sid, "bob", hidden, "私下商量"} {
		if strings.Contains(raw, secret) {
			t.Fatalf("the public list leaks %q: %s", secret, raw)
		}
	}
	// The room itself still does not answer an outsider.
	h.expect(carolToken, http.MethodGet, "/api/rooms/"+rid, "", http.StatusNotFound)
	h.expect(carolToken, http.MethodGet, "/api/sessions/"+sid, "", http.StatusNotFound)
	h.expect(carolToken, http.MethodGet, "/api/sessions/"+sid+"/room-log", "", http.StatusNotFound)

	// Someone already in it gets the way in.
	if rooms, _ := h.publicRooms(bobToken, ""); len(rooms) != 1 || rooms[0].MyRole != roomRoleMember || rooms[0].SessionID != sid {
		t.Fatalf("a member's card = %+v", rooms)
	}

	// Search runs over what the card shows, which for carol is not the
	// Agent's name ("Team Bot").
	for query, want := range map[string]int{"?q=%E5%91%A8%E6%8A%A5": 1, "?q=team": 0, "?q=ALICE": 1, "?q=nothing-like-it": 0} {
		if rooms, _ := h.publicRooms(carolToken, query); len(rooms) != want {
			t.Errorf("search %s: %d rooms, want %d", query, len(rooms), want)
		}
	}

	// A room whose Agent was taken down has nothing to offer a newcomer.
	current, _ := h.psrv.mgr.studio.get(agentID)
	def := studioAgentBody("Team Bot", "helps the team.", "draft")
	def["tools"] = []string{"read", "write"}
	def["revision"] = current.Revision
	if got := h.statusOf(h.token, http.MethodPatch, "/api/manage/agents/"+agentID, studioBody(def)); got/100 != 2 {
		t.Fatalf("taking the Agent down: status %d", got)
	}
	if rooms, _ := h.publicRooms(carolToken, ""); len(rooms) != 0 {
		t.Fatalf("a room whose Agent is down is still listed: %+v", rooms)
	}
	h.expect(carolToken, http.MethodPost, "/api/rooms/"+rid+"/requests", `{}`, http.StatusNotFound)
}

// A request waits for the owner alone. It can be withdrawn, declined (which
// starts a wait before the next one) or approved into a member or a viewer.
func TestJoinRequestIsTheOwnersToAnswer(t *testing.T) {
	h, agentID := newRoomHarness(t, scriptedTurns(textTurn("ok")))
	rid, sid := h.createRoom(aliceToken, agentID, "周报", "bob")
	h.expect(aliceToken, http.MethodPatch, "/api/rooms/"+rid, `{"visibility":"public"}`, http.StatusOK)
	requests := "/api/rooms/" + rid + "/requests"

	// Someone in the room has nothing to ask for.
	h.expect(bobToken, http.MethodPost, requests, `{}`, http.StatusConflict)
	h.expect(carolToken, http.MethodPost, requests, `{"note":"`+strings.Repeat("长", roomMaxRequestNote+1)+`"}`, http.StatusBadRequest)
	h.expect(carolToken, http.MethodPost, requests, `{"note":"想跟进周报\n的进度"}`, http.StatusCreated)
	h.expect(carolToken, http.MethodPost, requests, `{}`, http.StatusConflict)
	if rooms, _ := h.publicRooms(carolToken, ""); len(rooms) != 1 || rooms[0].Request != "pending" || rooms[0].RequestedAt == 0 {
		t.Fatalf("carol's card after asking: %+v", rooms)
	}

	// The owner sees who asked and why; a member sees neither.
	if got := h.roomAs(aliceToken, rid).Requests; len(got) != 1 || got[0].Username != "carol" || got[0].Note != "想跟进周报 的进度" {
		t.Fatalf("the owner's requests = %+v", got)
	}
	if got := h.roomAs(bobToken, rid).Requests; len(got) != 0 {
		t.Fatalf("a member was shown the requests: %+v", got)
	}
	activity := func(bearer string) int {
		var out struct {
			Rooms map[string]roomUnreadView `json:"rooms"`
		}
		if err := json.Unmarshal(h.expect(bearer, http.MethodGet, "/api/sessions/activity", "", http.StatusOK), &out); err != nil {
			t.Fatal(err)
		}
		return out.Rooms[sid].Requests
	}
	if activity(aliceToken) != 1 || activity(bobToken) != 0 {
		t.Fatalf("pending requests in the activity poll: owner %d, member %d", activity(aliceToken), activity(bobToken))
	}
	// The note is for the owner. It is in nobody's room log, so it can never
	// reach the Agent.
	for _, e := range h.session(sid).roomLogPage(0, 50) {
		if strings.Contains(e.Text, "想跟进") || e.Subject == "carol" {
			t.Fatalf("the request reached the room log: %+v", e)
		}
	}

	// Answering is the owner's alone.
	h.expect(bobToken, http.MethodPost, requests+"/carol/approve", `{}`, http.StatusForbidden)
	h.expect(bobToken, http.MethodDelete, requests+"/carol", "", http.StatusForbidden)
	h.expect(carolToken, http.MethodPost, requests+"/carol/approve", `{}`, http.StatusNotFound)

	// Withdrawing leaves no mark: she may ask again at once.
	h.expect(carolToken, http.MethodDelete, requests+"/carol", "", http.StatusNoContent)
	h.expect(carolToken, http.MethodDelete, requests+"/carol", "", http.StatusNotFound)
	if got := h.roomAs(aliceToken, rid).Requests; len(got) != 0 {
		t.Fatalf("a withdrawn request is still listed: %+v", got)
	}
	h.expect(carolToken, http.MethodPost, requests, `{}`, http.StatusCreated)

	// A decline does: she waits out the cooldown.
	h.expect(aliceToken, http.MethodDelete, requests+"/carol", "", http.StatusOK)
	h.expect(aliceToken, http.MethodDelete, requests+"/carol", "", http.StatusNotFound)
	rooms, _ := h.publicRooms(carolToken, "")
	if len(rooms) != 1 || rooms[0].Request != "declined" {
		t.Fatalf("carol's card after the decline: %+v", rooms)
	}
	if wait := time.Until(time.UnixMilli(rooms[0].RetryAt)); wait < roomDeclineCooldown-time.Minute || wait > roomDeclineCooldown {
		t.Fatalf("retry in %v, want about %v", wait, roomDeclineCooldown)
	}
	h.expect(carolToken, http.MethodPost, requests, `{}`, http.StatusConflict)
	// A day later the decline is forgotten.
	if _, err := h.psrv.rooms.update(rid, func(x *roomRecord) error {
		x.Declined[0].At = time.Now().Add(-roomDeclineCooldown - time.Minute).UnixMilli()
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if rooms, _ := h.publicRooms(carolToken, ""); rooms[0].Request != "" {
		t.Fatalf("the decline outlived its cooldown: %+v", rooms[0])
	}
	h.expect(carolToken, http.MethodPost, requests, `{}`, http.StatusCreated)

	// Approved (an older page still asking for a viewer gets a member: the
	// role is gone): she is in, reads the history, and the room is told.
	h.expect(aliceToken, http.MethodPost, requests+"/carol/approve", `{"role":"owner"}`, http.StatusBadRequest)
	h.expect(aliceToken, http.MethodPost, requests+"/carol/approve", `{"role":"viewer"}`, http.StatusOK)
	h.expect(aliceToken, http.MethodPost, requests+"/carol/approve", `{}`, http.StatusNotFound)
	if got := h.myRole(carolToken, rid); got != roomRoleMember {
		t.Fatalf("carol was let in as %q, want member", got)
	}
	h.expect(carolToken, http.MethodGet, "/api/sessions/"+sid, "", http.StatusOK)
	if got := h.systemEvents(sid); got[len(got)-1] != "join_approved:carol" {
		t.Fatalf("the room was not told who joined: %v", got)
	}
	if rooms, _ := h.publicRooms(carolToken, ""); rooms[0].MyRole != roomRoleMember || rooms[0].Request != "" {
		t.Fatalf("carol's card once inside: %+v", rooms[0])
	}
	if activity(aliceToken) != 0 {
		t.Fatal("an answered request still counts as pending")
	}
}

// Requests follow the room: a full room takes none, going private drops them,
// a new owner inherits them, an invitation answers one, and a deleted
// account's are forgotten.
func TestJoinRequestsFollowTheRoom(t *testing.T) {
	h, agentID := newRoomHarness(t, scriptedTurns(textTurn("ok")))
	rid, sid := h.createRoom(aliceToken, agentID, "周报", "bob")
	h.expect(aliceToken, http.MethodPatch, "/api/rooms/"+rid, `{"visibility":"public"}`, http.StatusOK)
	requests := "/api/rooms/" + rid + "/requests"
	edit := func(fn func(x *roomRecord)) {
		t.Helper()
		if _, err := h.psrv.rooms.update(rid, func(x *roomRecord) error { fn(x); return nil }); err != nil {
			t.Fatal(err)
		}
	}

	// A full room takes no requests, and none can be approved into it.
	fill := func(x *roomRecord) {
		for i := len(x.Members); i < roomMaxMembers; i++ {
			x.Members = append(x.Members, roomMember{Username: "seat" + string(rune('a'+i)), Role: roomRoleMember})
		}
	}
	empty := func(x *roomRecord) { x.Members = x.Members[:2] }
	edit(fill)
	h.expect(carolToken, http.MethodPost, requests, `{}`, http.StatusConflict)
	edit(empty)
	h.expect(carolToken, http.MethodPost, requests, `{}`, http.StatusCreated)
	edit(fill)
	h.expect(aliceToken, http.MethodPost, requests+"/carol/approve", `{}`, http.StatusBadRequest)
	edit(empty)

	// Going private leaves nobody waiting, and tells the members.
	h.expect(aliceToken, http.MethodPatch, "/api/rooms/"+rid, `{"visibility":"private"}`, http.StatusOK)
	if rec, _ := h.psrv.rooms.get(rid); len(rec.Requests) != 0 {
		t.Fatalf("requests outlived the room going private: %+v", rec.Requests)
	}
	if rooms, _ := h.publicRooms(carolToken, ""); len(rooms) != 0 {
		t.Fatalf("a room made private is still listed: %+v", rooms)
	}
	h.expect(carolToken, http.MethodDelete, requests+"/carol", "", http.StatusNotFound)
	h.expect(carolToken, http.MethodPost, requests, `{}`, http.StatusNotFound)
	if got := h.systemEvents(sid); got[len(got)-1] != "visibility_private:" {
		t.Fatalf("members were not told the room went private: %v", got)
	}

	// A new owner inherits what waits.
	h.expect(aliceToken, http.MethodPatch, "/api/rooms/"+rid, `{"visibility":"public"}`, http.StatusOK)
	h.expect(carolToken, http.MethodPost, requests, `{}`, http.StatusCreated)
	h.expect(aliceToken, http.MethodPatch, "/api/rooms/"+rid+"/members/bob", `{"role":"owner"}`, http.StatusOK)
	if got := h.roomAs(aliceToken, rid).Requests; len(got) != 0 {
		t.Fatalf("the former owner still sees requests: %+v", got)
	}
	if got := h.roomAs(bobToken, rid).Requests; len(got) != 1 || got[0].Username != "carol" {
		t.Fatalf("the new owner's requests = %+v", got)
	}
	h.expect(aliceToken, http.MethodPost, requests+"/carol/approve", `{}`, http.StatusForbidden)
	h.expect(bobToken, http.MethodPost, requests+"/carol/approve", `{}`, http.StatusOK)
	if got := h.myRole(carolToken, rid); got != roomRoleMember {
		t.Fatalf("approved without a role: joined as %q, want member", got)
	}
	if got := h.systemEvents(sid); got[len(got)-1] != "join_approved:carol" {
		t.Fatalf("the room was not told who joined: %v", got)
	}

	// An invitation answers a request.
	h.expect(carolToken, http.MethodDelete, "/api/rooms/"+rid+"/members/carol", "", http.StatusNoContent)
	h.expect(carolToken, http.MethodPost, requests, `{}`, http.StatusCreated)
	h.expect(bobToken, http.MethodPost, "/api/rooms/"+rid+"/members", `{"username":"carol"}`, http.StatusOK)
	if rec, _ := h.psrv.rooms.get(rid); len(rec.Requests) != 0 || rec.role("carol") != roomRoleMember {
		t.Fatalf("after inviting someone who had asked: requests %+v, role %q", rec.Requests, rec.role("carol"))
	}

	// A deleted account's request goes with the account, and one that slipped
	// through is cleared rather than approved.
	edit(func(x *roomRecord) {
		x.Requests = append(x.Requests, roomJoinRequest{Username: "dave", At: 1}, roomJoinRequest{Username: "erin", At: 2})
		x.Declined = append(x.Declined, roomDeclined{Username: "dave", At: time.Now().UnixMilli()})
	})
	if err := h.psrv.rooms.removeUser("dave"); err != nil {
		t.Fatal(err)
	}
	rec, _ := h.psrv.rooms.get(rid)
	if len(rec.Requests) != 1 || rec.Requests[0].Username != "erin" || len(rec.Declined) != 0 {
		t.Fatalf("after deleting dave: requests %+v, declined %+v", rec.Requests, rec.Declined)
	}
	h.expect(bobToken, http.MethodPost, requests+"/erin/approve", `{}`, http.StatusNotFound)
	if rec, _ := h.psrv.rooms.get(rid); len(rec.Requests) != 0 || rec.role("erin") != "" {
		t.Fatalf("a request from an account that does not exist: requests %+v, role %q", rec.Requests, rec.role("erin"))
	}
}

// A record written before rooms could be public, or carrying a visibility
// this build does not know, reads as private.
func TestUnknownVisibilityReadsAsPrivate(t *testing.T) {
	for _, v := range []string{"", "private", "everyone"} {
		if (roomRecord{Visibility: v}).public() {
			t.Errorf("visibility %q reads as public", v)
		}
	}
	if !(roomRecord{Visibility: "public"}).public() {
		t.Error(`visibility "public" does not read as public`)
	}
}
