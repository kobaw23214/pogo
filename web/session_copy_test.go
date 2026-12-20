package web

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/yosukeno/pogo/llm"
)

type copyListRow struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	Pinned   bool   `json:"pinned"`
	Archived bool   `json:"archived"`
	Messages int    `json:"messages"`
}

// "复制到新会话": the copy is a new conversation of the same Agent holding
// the original's history, named as the page asks, without the original's
// pin or archive; the original is as it was, and the two go their own ways.
func TestACopyIsANewConversationWithTheSameHistory(t *testing.T) {
	dir := t.TempDir()
	h, _ := newStudioHarness(t, []llm.Response{textTurn("first answer"), textTurn("second answer")}, func(c *Config) { c.SessionDir = dir })
	a := createStudioAgent(t, h, "Copy Bot", "COPY persona.", "ready")
	sid := startStudioConversation(t, h, a.ID)
	h.post("/api/sessions/"+sid+"/messages", `{"prompt":"the first question"}`, http.StatusAccepted)
	waitIdleRun(t, h.session(sid))
	patchSession(t, h, sid, `{"title":"Original","pinned":true}`, http.StatusNoContent)
	patchSession(t, h, sid, `{"archived":true}`, http.StatusNoContent)

	res := h.do(http.MethodPost, "/api/sessions/"+sid+"/copy", `{"title":"Original (copy)"}`)
	var out struct {
		ID string `json:"id"`
	}
	if res.StatusCode != http.StatusCreated {
		t.Fatalf("copy: %d", res.StatusCode)
	}
	if err := json.NewDecoder(res.Body).Decode(&out); err != nil || out.ID == "" || out.ID == sid {
		t.Fatalf("copy answered %+v (%v)", out, err)
	}
	res.Body.Close()

	rows := func() map[string]copyListRow {
		t.Helper()
		r := h.do(http.MethodGet, "/api/apps/"+a.ID+"/sessions", "")
		defer r.Body.Close()
		var list struct {
			Sessions []copyListRow `json:"sessions"`
		}
		if err := json.NewDecoder(r.Body).Decode(&list); err != nil {
			t.Fatal(err)
		}
		m := map[string]copyListRow{}
		for _, s := range list.Sessions {
			m[s.ID] = s
		}
		return m
	}
	listed := rows()
	copyRow, ok := listed[out.ID]
	if !ok {
		t.Fatalf("the copy is not among the Agent's conversations: %+v", listed)
	}
	if copyRow.Title != "Original (copy)" || copyRow.Pinned || copyRow.Archived || copyRow.Messages != 1 {
		t.Fatalf("the copy's row = %+v", copyRow)
	}
	if orig := listed[sid]; orig.Title != "Original" || !orig.Pinned || !orig.Archived || orig.Messages != 1 {
		t.Fatalf("the original changed: %+v", orig)
	}
	// The copy holds what was said, and answers in its own right.
	copied := h.session(out.ID)
	if got := copied.Hub().Snapshot().Messages; len(got) < 2 {
		t.Fatalf("the copy's history has %d messages, want the question and its answer", len(got))
	}
	h.post("/api/sessions/"+out.ID+"/messages", `{"prompt":"a second question"}`, http.StatusAccepted)
	waitIdleRun(t, copied)
	listed = rows()
	if listed[out.ID].Messages != 2 || listed[sid].Messages != 1 {
		t.Fatalf("after a message in the copy: copy %+v, original %+v", listed[out.ID], listed[sid])
	}
}

// A group conversation is not copied, and an unknown one is not found.
func TestARoomConversationIsNotCopied(t *testing.T) {
	h, agentID := newRoomHarness(t, scriptedTurns(textTurn("ok")))
	_, sid := h.createRoom(aliceToken, agentID, "周报", "bob")
	h.expect(aliceToken, http.MethodPost, "/api/sessions/"+sid+"/copy", `{}`, http.StatusBadRequest)
	h.expect(aliceToken, http.MethodPost, "/api/sessions/no-such-conversation/copy", `{}`, http.StatusNotFound)
}
