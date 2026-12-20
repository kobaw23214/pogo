package agent

import "github.com/yosukeno/pogo/llm"

// stampPrefix records on a call's own record what the request's cacheable
// prefix was: the tool declarations and the system prompt as they were sent,
// and the history in front of the reply (llm/fingerprint.go). It changes
// nothing a model sees and nothing the loop decides; it exists so that a call
// which came back with nothing from cache can be explained from the transcript
// (analyze.AnalyzeLatency names the layer that moved).
//
// schemas and prompt are the request's own, handed in rather than read back
// from the agent: a text-only rewrite sends no declarations although a.schemas
// has them, and prompt is the edited view, not a.messages.
//
// The system prompt is rebuilt rather than captured at the call. Everything it
// is assembled from is fixed at a request boundary — the session state in it
// is frozen when the agent is built (runtime_prompt.go), the tool view is
// refreshed at the top of a turn — and the loop does nothing between a request
// and this line that touches any of it.
//
// No state is kept for the history comparison. The previous request is found
// in the history itself: it is the one that produced the last assistant message
// carrying a record, and what it sent was everything in front of that message.
// So the comparison survives a restart and a reloaded session, and after a
// compaction that summarised the last recorded reply away there is simply
// nothing to compare with, which the record says by leaving HeadFP empty.
//
// The request holds the state notes besides the history (runtime_prompt.go),
// so the previous request's reply is looked for at its place in the request,
// not in the history (previousRecordedCallInView).
func (a *Agent) stampPrefix(call *llm.CallStats, schemas []llm.ToolSchema, prompt []llm.Message) {
	if call == nil {
		return
	}
	call.ToolsFP = llm.ToolsFingerprint(schemas)
	call.SystemFP = llm.Fingerprint([]byte(a.modelSystemPrompt()))
	call.HistoryFP, call.HeadFP = llm.HistoryFingerprints(prompt, a.previousRecordedCallInView(len(prompt)))
}

// previousRecordedCall is the index in history of the last assistant message
// whose call record names a history, or -1. A view of a different length than
// the history is not position-for-position the same messages, so nothing in it
// can be lined up with an earlier request: every view the loop builds keeps one
// entry per message, and this is the guard for one that some day does not.
func previousRecordedCall(history []llm.Message, viewLen int) int {
	if viewLen != len(history) {
		return -1
	}
	for i := len(history) - 1; i >= 0; i-- {
		if m := history[i]; m.Role == llm.RoleAssistant && m.Call != nil && m.Call.HistoryFP != "" {
			return i
		}
	}
	return -1
}
