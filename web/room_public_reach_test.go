package web

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

// A public room's card gives someone outside the room no Agent id.
//
// The discover page lists every public room to every account, and its card
// carried the id of the Agent the room was made around. For a room made
// around its owner's own Agent that is the owner's assistant, which nobody
// outside the room reaches by its id: an Agent id is what every route that
// takes one answers by (reachableAgent). The page does not use it on a card
// for a room the viewer is not in; a member opens the room with it.
func TestAPublicRoomsCardGivesSomeoneOutsideNoAgentID(t *testing.T) {
	h, team := newRoomHarness(t, scriptedTurns(textTurn("ok")))
	mine, _ := h.createMyRoom(aliceToken, "alice's open room", "bob")
	other, _ := h.createRoom(aliceToken, team, "team room", "bob")
	agentOf := map[string]string{mine.ID: mine.AgentID, other: team}
	for rid, aid := range agentOf {
		if aid == "" {
			t.Fatalf("room %s has no Agent", rid)
		}
		h.expect(aliceToken, http.MethodPatch, "/api/rooms/"+rid, `{"visibility":"public"}`, http.StatusOK)
	}

	cards, raw := h.publicRooms(carolToken, "")
	if len(cards) != 2 {
		t.Fatalf("carol finds %d public rooms, want 2: %s", len(cards), raw)
	}
	for _, card := range cards {
		if card.AgentID != "" {
			t.Errorf("the card of %q gives carol, who is not in it, the Agent id %s", card.Title, card.AgentID)
		}
	}
	for rid, aid := range agentOf {
		if strings.Contains(raw, aid) {
			t.Errorf("the public list gives carol the Agent id of room %s", rid)
		}
	}
	// Nor does the card that answers her request to join.
	answer := string(h.expect(carolToken, http.MethodPost, "/api/rooms/"+mine.ID+"/requests", `{"note":"hi"}`, http.StatusCreated))
	if strings.Contains(answer, mine.AgentID) {
		t.Errorf("the answer to carol's request gives her alice's assistant's id: %s", answer)
	}
	var asked struct {
		Room roomPublicView `json:"room"`
	}
	if err := json.Unmarshal([]byte(answer), &asked); err != nil || asked.Room.ID != mine.ID || asked.Room.Request != "pending" {
		t.Errorf("the answer to carol's request: %s (%v)", answer, err)
	}

	// A member's card still opens the room.
	cards, _ = h.publicRooms(bobToken, "")
	for _, card := range cards {
		if card.MyRole == "" || card.AgentID != agentOf[card.ID] || card.SessionID == "" {
			t.Errorf("bob's card of %q, a room he is in: %+v", card.Title, card)
		}
	}
}

// Nor its Agent's name: the card says what the room is, and what the room is
// made around is the members' to see (2026-11-16, the coordinator's decision
// after the fourteenth round).
func TestAPublicRoomsCardGivesSomeoneOutsideNoAgentName(t *testing.T) {
	h, team := newRoomHarness(t, scriptedTurns(textTurn("ok")))
	mine, _ := h.createMyRoom(aliceToken, "alice's open room", "bob")
	other, _ := h.createRoom(aliceToken, team, "team room", "bob")
	for _, rid := range []string{mine.ID, other} {
		h.expect(aliceToken, http.MethodPatch, "/api/rooms/"+rid, `{"visibility":"public"}`, http.StatusOK)
	}
	cards, raw := h.publicRooms(carolToken, "")
	if len(cards) != 2 {
		t.Fatalf("carol finds %d public rooms, want 2: %s", len(cards), raw)
	}
	if strings.Contains(raw, "agent_name") || strings.Contains(raw, "Team Bot") {
		t.Errorf("the public list names the rooms' Agents to carol, who is in neither: %s", raw)
	}
	answer := string(h.expect(carolToken, http.MethodPost, "/api/rooms/"+mine.ID+"/requests", `{"note":"hi"}`, http.StatusCreated))
	if strings.Contains(answer, "agent_name") {
		t.Errorf("the answer to carol's request names the room's Agent: %s", answer)
	}
	// Searching by it finds nothing for someone outside; a member's search
	// still does, as the name is on the member's card.
	if found, raw := h.publicRooms(carolToken, "?q=Team%20Bot"); len(found) != 0 {
		t.Errorf("carol's search for the Agent's name finds rooms she is not in: %s", raw)
	}
	if found, raw := h.publicRooms(bobToken, "?q=Team%20Bot"); len(found) != 1 || found[0].ID != other {
		t.Errorf("bob's search for the Agent's name of a room he is in: %s", raw)
	}
	cards, _ = h.publicRooms(bobToken, "")
	for _, card := range cards {
		if card.AgentName == "" {
			t.Errorf("bob's card of %q, a room he is in, has no Agent name: %+v", card.Title, card)
		}
	}
}
