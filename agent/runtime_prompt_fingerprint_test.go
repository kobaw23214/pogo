package agent

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/tools"
)

// callRecords are the call records of a conversation's assistant messages, in
// order.
func callRecords(msgs []llm.Message) []*llm.CallStats {
	var out []*llm.CallStats
	for _, m := range msgs {
		if m.Role == llm.RoleAssistant && m.Call != nil {
			out = append(out, m.Call)
		}
	}
	return out
}

// A request's prefix fingerprints (fingerprint.go) are taken over the view it
// sent, state notes included, and the part it shares with the request before
// it has to be found in that view, not in the history: the notes are in one
// and not the other. With a note in the conversation, a request that rewrote
// nothing in front of its new messages has the previous request's history as
// its head; one whose run began by superseding a note has not, because the
// old note's text changed — which is a real rewrite of the prefix.
func TestPrefixFingerprintsSeeThroughStateNotes(t *testing.T) {
	state := "board: empty"
	tool := &fakeTool{name: "step", run: func(context.Context, json.RawMessage) (tools.Result, error) {
		return tools.Result{Text: "stepped"}, nil
	}}
	usage := func(r llm.Response) llm.Response { r.Usage = llm.Usage{Input: 100, Output: 10}; return r }
	done := usage(llm.Response{
		Message:    llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{{Type: llm.BlockText, Text: "done"}}},
		StopReason: llm.StopEndTurn,
	})
	c := &recordingClient{responses: []llm.Response{
		usage(toolCalls("step")), done, // run 1: no note yet
		usage(toolCalls("step")), done, // run 2: begins with a note
		done, // run 3: the same state, no new note
		done, // run 4: a new note supersedes the old one
	}}
	a := stateAgent(c, &state, tools.NewRegistry(tool))

	drain(a.Run(context.Background(), "one"))
	state = "board: one item"
	drain(a.Run(context.Background(), "two"))
	drain(a.Run(context.Background(), "three"))
	state = "board: two items"
	drain(a.Run(context.Background(), "four"))

	calls := callRecords(a.Messages())
	if len(calls) != 6 {
		t.Fatalf("%d call records, want 6", len(calls))
	}
	if notes := noteTexts(c.histories[2]); len(notes) != 1 {
		t.Fatalf("run 2 was not told the state: %q", notes)
	}
	for i, call := range calls {
		if call.HistoryFP == "" {
			t.Fatalf("call %d has no history fingerprint", i+1)
		}
		if i == 0 {
			continue
		}
		rewritten := i == 5 // run 4 superseded the note run 2 began with
		switch {
		case call.HeadFP == "":
			t.Errorf("call %d: no head fingerprint; the previous request could not be found in a view with notes", i+1)
		case (call.HeadFP != calls[i-1].HistoryFP) != rewritten:
			t.Errorf("call %d: head %s, previous history %s; want them equal unless a note was superseded", i+1, call.HeadFP, calls[i-1].HistoryFP)
		}
	}
	// The fingerprint is of what was sent: the request with its notes.
	if fp, _ := llm.HistoryFingerprints(c.histories[3], -1); calls[3].HistoryFP != fp {
		t.Error("call 4's history fingerprint is not of the request it sent")
	}
}
