package web

import (
	"net/http"
	"testing"

	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/session"
)

// Walkthrough 13: the page's "retry" after a failed run sends "继续", and the
// conversation showed it as something the person said. The message the model
// reads is the same; it carries a mark that the page draws as "retried".
func TestRetrySendsTheSameWordsMarkedAsARetry(t *testing.T) {
	h := newHarness(t, func(int) (llm.Response, error) { return textTurn("好的"), nil })
	sid := h.createSession()
	h.post("/api/sessions/"+sid+"/messages", `{"prompt":"先写个开头"}`, http.StatusAccepted)
	waitIdle(t, h, sid)
	h.post("/api/sessions/"+sid+"/messages", `{"prompt":"继续","retry":true}`, http.StatusAccepted)
	waitIdle(t, h, sid)

	store, err := session.Open(h.mgr.transcriptPath(sid))
	if err != nil {
		t.Fatal(err)
	}
	var said []llm.Message
	for _, m := range store.Messages("") {
		if m.Role == llm.RoleUser {
			said = append(said, m)
		}
	}
	if len(said) != 2 || said[0].Retry || !said[1].Retry || said[1].Text() != "继续" || said[1].Steering {
		t.Fatalf("stored user messages: %+v", said)
	}
	// What a page reads, whether it was there or opens the conversation later.
	snap := h.session(sid).Hub().Snapshot()
	var marked []bool
	for _, m := range snap.Messages {
		if m.Role == string(llm.RoleUser) {
			marked = append(marked, m.Retry)
		}
	}
	if len(marked) != 2 || marked[0] || !marked[1] {
		t.Fatalf("snapshot retry marks: %v", marked)
	}
}
