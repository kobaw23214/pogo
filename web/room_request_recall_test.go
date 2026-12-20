package web

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/yosukeno/pogo/llm"
)

func lastRequest(t *testing.T, sess *Session) Message {
	t.Helper()
	msgs := sess.Hub().Snapshot().Messages
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role == string(llm.RoleUser) {
			return msgs[i]
		}
	}
	t.Fatal("no request in the conversation")
	return Message{}
}

func roomEntriesOf(sess *Session) []RoomLogEntry {
	sess.room.mu.Lock()
	defer sess.room.mu.Unlock()
	return append([]RoomLogEntry(nil), sess.room.entries...)
}

func hasText(msgs []Message, text string) bool {
	for _, m := range msgs {
		for _, b := range m.Content {
			if strings.Contains(b.Text, text) {
				return true
			}
		}
	}
	return false
}

// A member takes back their own request to an Agent: the conversation forgets
// it and the answer, the room shows the usual taken-back line, and the answer
// mark the run left is emptied. Nobody else can take it back.
func TestRoomRequestRecallTakesTheExchangeBack(t *testing.T) {
	h, agentID := newRoomHarness(t, scriptedTurns(textTurn("第一个回答")))
	_, sid := h.createRoom(aliceToken, agentID, "周报", "bob")
	sess := h.session(sid)
	h.askAgent(bobToken, sid, "帮我看看本周的数据")
	waitIdleRun(t, sess)
	req := lastRequest(t, sess)
	if req.Author == nil || req.Author.Name != "bob" || req.RunID == "" {
		t.Fatalf("request = %+v", req)
	}
	waitFor(t, 5*time.Second, func() bool {
		for _, e := range roomEntriesOf(sess) {
			if e.Kind == roomKindAnswer && e.RunID == req.RunID {
				return true
			}
		}
		return false
	})
	body := `{"message_id":"` + req.ID + `"}`
	path := "/api/sessions/" + sid + "/room-requests/recall"

	h.expect(aliceToken, http.MethodPost, path, body, http.StatusForbidden)
	h.expect(bobToken, http.MethodPost, path, body, http.StatusOK)

	after := sess.Hub().Snapshot().Messages
	if hasText(after, "帮我看看本周的数据") || hasText(after, "第一个回答") {
		t.Fatal("the request or its answer is still in the conversation")
	}
	entries := roomEntriesOf(sess)
	last := entries[len(entries)-1]
	if last.Kind != roomKindChat || !last.Recalled || last.Author == nil || last.Author.Name != "bob" {
		t.Fatalf("last room line = %+v", last)
	}
	for _, e := range entries {
		if e.Kind == roomKindAnswer && e.RunID == req.RunID && (!e.Recalled || e.Text != "") {
			t.Fatalf("answer mark not emptied: %+v", e)
		}
	}
	// Gone is gone: asking again for the same message finds nothing.
	h.expect(bobToken, http.MethodPost, path, body, http.StatusNotFound)
}

// Only within the window, and only while nothing has been asked of the Agent
// since: a rewind would take the later request with it.
func TestRoomRequestRecallRules(t *testing.T) {
	h, agentID := newRoomHarness(t, scriptedTurns(textTurn("一"), textTurn("二")))
	_, sid := h.createRoom(aliceToken, agentID, "周报", "bob")
	sess := h.session(sid)
	h.askAgent(aliceToken, sid, "第一个问题")
	waitIdleRun(t, sess)
	first := lastRequest(t, sess)
	if _, err := sess.recallRoomRequest(first.ID, "alice", time.Now().Add(11*time.Minute)); err != errRoomRecallRefused {
		t.Fatalf("past the window: %v", err)
	}
	h.askAgent(bobToken, sid, "第二个问题")
	waitIdleRun(t, sess)
	h.expect(aliceToken, http.MethodPost, "/api/sessions/"+sid+"/room-requests/recall", `{"message_id":"`+first.ID+`"}`, http.StatusConflict)
	if !hasText(sess.Hub().Snapshot().Messages, "第一个问题") {
		t.Fatal("a refused recall changed the conversation")
	}
}
