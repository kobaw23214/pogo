package web

import (
	"io"
	"testing"
	"time"

	"github.com/yosukeno/pogo/llm"
)

// The frame a page words a retry from. Both sources of a retry go through this
// one translation, so the fields a page reads cannot differ between them.
func TestRetryFrameCarriesWhatAPageNeedsToWordTheWait(t *testing.T) {
	// "Retrying, attempt 3 of 7, in 4 seconds" — and why, without parsing prose.
	e := retryEvent(llm.RetryInfo{Kind: llm.RetryStatus, Status: 429, Attempt: 3, Max: 7,
		Delay: 4 * time.Second, ServerDelay: true, Reason: "429 Too Many Requests: engine overloaded"})
	if e.Type != EvRetry || e.RetryKind != "status" || e.HTTPStatus != 429 || e.Attempt != 3 || e.Max != 7 ||
		e.DelayMS != 4000 || !e.ServerDelay || e.Reason == "" {
		t.Fatalf("frame = %+v", e)
	}
	// "The reply was interrupted, asking again."
	e = retryEvent(llm.RetryInfo{Kind: llm.RetryInterrupted, Attempt: 1, Max: 2, Delay: 500 * time.Millisecond, Reason: "unexpected EOF"})
	if e.RetryKind != "interrupted" || e.HTTPStatus != 0 || e.ServerDelay || e.DelayMS != 500 || e.Attempt != 1 || e.Max != 2 {
		t.Fatalf("frame = %+v", e)
	}
}

// End to end through the session: a reply whose stream breaks mid-way no longer
// ends the run. The page is told the reply was interrupted and is being asked
// for again, and the run then completes on the second reply.
func TestInterruptedReplyReachesThePageAsARetryFrameAndTheRunCompletes(t *testing.T) {
	h := newHarness(t, func(n int) (llm.Response, error) {
		if n == 1 {
			return llm.Response{}, &llm.StreamInterruptedError{Err: io.ErrUnexpectedEOF, Thinking: "weighing it"}
		}
		return textTurn("done"), nil
	})
	sid := h.createSession()
	s := h.start(sid, "hi")
	defer s.close()

	retry := s.wait(t, EvRetry)
	if retry.RetryKind != string(llm.RetryInterrupted) || retry.Attempt != 1 || retry.Max != 2 ||
		retry.DelayMS <= 0 || retry.Reason == "" {
		t.Fatalf("retry frame = %+v", retry)
	}
	end := s.wait(t, EvRunEnd)
	if end.EndReason != "completed" || end.Error != "" {
		t.Fatalf("run end = %+v", end)
	}
	if h.calls() != 2 {
		t.Fatalf("model calls = %d, want the broken reply and one more", h.calls())
	}
}
