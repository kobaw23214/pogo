package web

import (
	"net/http"
	"testing"

	"github.com/yosukeno/pogo/llm"
)

// An attachment that is not there, is not a file, or lies outside the
// workspace is the sender's mistake, whichever way the message names it: the
// "attachments" list answers 400 as the "parts" form always did, not 500 as
// if the server had failed (RC6 notes, section 5, item 6).
func TestAnInvalidAttachmentIsTheSendersMistakeEitherWay(t *testing.T) {
	h := newHarness(t, func(int) (llm.Response, error) { return plainTurn() })
	sid := h.createSession()
	for _, body := range []string{
		`{"prompt":"看看这个","attachments":["uploads/missing.txt"]}`,
		`{"prompt":"看看这个","attachments":["uploads"]}`,
		`{"prompt":"看看这个","attachments":["../outside.txt"]}`,
		`{"prompt":"看看这个","parts":[{"type":"text","text":"看看这个"},{"type":"file","path":"uploads/missing.txt"}]}`,
	} {
		res := h.do(http.MethodPost, "/api/sessions/"+sid+"/messages", body)
		res.Body.Close()
		if res.StatusCode != http.StatusBadRequest {
			t.Errorf("%s: %d, want 400", body, res.StatusCode)
		}
	}
	// Nothing ran for any of them.
	if snap := h.session(sid).Hub().Snapshot(); snap.Run.Active || len(snap.Messages) != 0 {
		t.Fatalf("a refused message started a run or left messages: active=%v, %d messages", snap.Run.Active, len(snap.Messages))
	}
}
