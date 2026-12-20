package web

import (
	"encoding/json"
	"net/http"
	"net/url"
	"testing"

	"github.com/yosukeno/pogo/llm"
)

// The lists and searches a page reads tell an account its conversations, not
// where their transcripts lie on the server's disk (N2 of the 11-16
// walkthrough): every row and every hit comes without a path. The workspace
// stays: the page works a row's folder out from it.
func TestSessionListsDoNotTellTheServersPaths(t *testing.T) {
	h, agentID := newRoomHarness(t, func(int) (llm.Response, error) { return textTurn("好的，记下了。"), nil })
	sid := h.studioConversationAs(aliceToken, agentID)
	h.expect(aliceToken, http.MethodPost, "/api/sessions/"+sid+"/messages", `{"prompt":"记一下橙子的价格"}`, http.StatusAccepted)
	waitIdleRun(t, h.session(sid))
	q := url.QueryEscape("橙子")
	for _, u := range []string{
		"/api/sessions",
		"/api/sessions?limit=10",
		"/api/apps/" + agentID + "/sessions",
		"/api/sessions/search?q=" + q,
		"/api/apps/" + agentID + "/sessions/search?q=" + q,
	} {
		var body struct {
			Sessions []map[string]any `json:"sessions"`
			Hits     []map[string]any `json:"hits"`
		}
		if err := json.Unmarshal(h.expect(aliceToken, http.MethodGet, u, "", http.StatusOK), &body); err != nil {
			t.Fatalf("%s: %v", u, err)
		}
		found := false
		for _, row := range append(body.Sessions, body.Hits...) {
			if p, _ := row["path"].(string); p != "" {
				t.Errorf("%s: a row carries the transcript's path on the server: %q", u, p)
			}
			if row["id"] == sid {
				found = true
				if c, _ := row["cwd"].(string); c == "" {
					t.Errorf("%s: the row lost its workspace, which the page reads", u)
				}
			}
		}
		if !found {
			t.Errorf("%s: alice's conversation is not there", u)
		}
	}
}
