package web

import (
	"strings"
	"testing"

	"github.com/yosukeno/pogo/llm"
)

// A model that ends its turn with nothing, twice, through the web runtime. The
// run used to be reported as completed with no reply at all; it now ends under
// its own reason, with an error to show, after one notice (agent/emptyreply.go).
func TestWebRunWithEmptyRepliesIsNotCompleted(t *testing.T) {
	h := newHarness(t, scriptedTurns(textTurn(""), textTurn("")))
	sid := h.createSession()
	s := h.start(sid, "帮我总结一下")
	defer s.close()

	end := s.wait(t, EvRunEnd)
	if end.EndReason != "empty_reply" || !strings.Contains(end.Error, "empty reply") {
		t.Fatalf("run_end = %+v", end)
	}
	if n := h.calls(); n != 2 {
		t.Errorf("model calls = %d, want 2: one notice, then the end", n)
	}
	// What a reload shows: the same reason and error, not a finished run.
	if run := h.session(sid).hub.Snapshot().Run; run.EndReason != "empty_reply" || run.Error == "" {
		t.Errorf("snapshot run = %+v", run)
	}
}

// One empty reply is asked about and the answer that follows finishes the run.
func TestWebRunRecoversFromOneEmptyReply(t *testing.T) {
	h := newHarness(t, scriptedTurns(textTurn(""), textTurn("总结好了：三点。")))
	sid := h.createSession()
	s := h.start(sid, "帮我总结一下")
	defer s.close()

	end := s.wait(t, EvRunEnd)
	if end.EndReason != "completed" || end.Error != "" {
		t.Fatalf("run_end = %+v", end)
	}
	if n := h.calls(); n != 2 {
		t.Errorf("model calls = %d, want 2", n)
	}
	msgs := h.session(sid).agent.Messages()
	if last := msgs[len(msgs)-1]; last.Role != llm.RoleAssistant || last.Text() != "总结好了：三点。" {
		t.Errorf("the conversation does not end with the answer: %+v", last)
	}
}
