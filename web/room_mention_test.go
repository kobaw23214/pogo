package web

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

// A member decides who may hand their own Agent work in a room: everyone by
// default, only themself, or themself and the members they name. The host
// refuses the rest, every member's page says whom they can ask, and the room
// is told.
func TestRoomMemberSetsWhoMayAskTheirAgent(t *testing.T) {
	h, _ := newMemberAgentHarness(t)
	view, _ := h.createMyRoom(aliceToken, "周报", "bob", "carol")
	rid := view.ID
	aliceAgent := memberAgentsOf(h.roomOf(aliceToken, rid))["alice"]
	if aliceAgent.SessionID == "" {
		t.Fatalf("alice's own Agent is missing: %+v", view.Agents)
	}
	sess := h.session(aliceAgent.SessionID)
	ask := func(bearer string, status int) string {
		t.Helper()
		body := h.expect(bearer, http.MethodPost, "/api/sessions/"+aliceAgent.SessionID+"/messages", studioBody(map[string]any{"prompt": "@alice的Agent 看看", "to_agent": true}), status)
		waitIdleRun(t, sess)
		return string(body)
	}
	closedFor := func(bearer string) bool {
		t.Helper()
		return memberAgentsOf(h.roomOf(bearer, rid))["alice"].NoMention
	}
	set := func(body map[string]any, status int) roomView {
		t.Helper()
		var out struct {
			Room roomView `json:"room"`
		}
		raw := h.expect(aliceToken, http.MethodPatch, "/api/rooms/"+rid+"/my-agent", studioBody(body), status)
		if status == http.StatusOK {
			if err := json.Unmarshal(raw, &out); err != nil {
				t.Fatal(err)
			}
		}
		return out.Room
	}

	// Everyone, by default.
	ask(bobToken, http.StatusAccepted)
	if closedFor(bobToken) || closedFor(carolToken) {
		t.Fatal("alice's Agent is closed before she set anything")
	}

	// Only alice.
	if v := set(map[string]any{"mention": "self"}, http.StatusOK); v.MyAgentMention != agentMentionSelf {
		t.Fatalf("alice's view says %q", v.MyAgentMention)
	}
	if got := ask(bobToken, http.StatusForbidden); !strings.Contains(got, "alice 设置了只有部分成员能 @ alice的Agent") {
		t.Fatalf("bob was told %q", got)
	}
	ask(aliceToken, http.StatusAccepted)
	if !closedFor(bobToken) || !closedFor(carolToken) || closedFor(aliceToken) {
		t.Fatal("the pages do not say whom alice's Agent takes requests from")
	}

	// alice and bob.
	if v := set(map[string]any{"mention": "some", "allow": []string{"bob", "alice", "bob"}}, http.StatusOK); v.MyAgentMention != agentMentionSome || len(v.MyAgentMentionAllow) != 1 || v.MyAgentMentionAllow[0] != "bob" {
		t.Fatalf("alice's view says %q %v", v.MyAgentMention, v.MyAgentMentionAllow)
	}
	ask(bobToken, http.StatusAccepted)
	ask(carolToken, http.StatusForbidden)
	if closedFor(bobToken) || !closedFor(carolToken) {
		t.Fatal("the pages do not follow alice's list")
	}

	// Nonsense is refused and changes nothing.
	set(map[string]any{"mention": "anyone"}, http.StatusBadRequest)
	set(map[string]any{"mention": "some", "allow": []string{"dave"}}, http.StatusBadRequest)
	if closedFor(bobToken) || !closedFor(carolToken) {
		t.Fatal("a refused setting changed alice's list")
	}

	// The room was told each change.
	var told []string
	for _, e := range h.mgr.loadedSession(view.SessionID).room.entries {
		if e.Kind == roomKindSystem && strings.HasPrefix(e.Event, "agent_mention_") {
			told = append(told, e.Event)
		}
	}
	if strings.Join(told, ",") != "agent_mention_self,agent_mention_some" {
		t.Fatalf("the room was told %v", told)
	}
}
