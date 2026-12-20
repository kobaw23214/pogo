package agent

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/tools"
)

// recordedCalls is the call record of every assistant message, in order.
func recordedCalls(t *testing.T, a *Agent) []*llm.CallStats {
	t.Helper()
	var out []*llm.CallStats
	for _, m := range a.Messages() {
		if m.Role != llm.RoleAssistant {
			continue
		}
		if m.Call == nil {
			t.Fatalf("an assistant message carries no call record: %+v", m)
		}
		out = append(out, m.Call)
	}
	return out
}

// measured gives a scripted reply the usage a provider would report, which is
// what makes the loop keep a record of the call at all.
func measured(r llm.Response, input int64) llm.Response {
	r.Usage.Input = input
	return r
}

func finalText(text string) llm.Response {
	return llm.Response{
		Message:    llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{{Type: llm.BlockText, Text: text}}},
		StopReason: llm.StopEndTurn,
	}
}

// Every call records the prefix its request carried, and while nothing in
// front of the new messages changes, each request's head is the request
// before it — across runs too, since the comparison is read from the history
// and not from anything the agent remembers.
func TestCallRecordCarriesThePrefixFingerprints(t *testing.T) {
	read := &fakeTool{name: "read"}
	c := &fakeClient{responses: []llm.Response{
		measured(toolCalls("read"), 5000),
		measured(toolCalls("read"), 5200),
		measured(finalText("first answer"), 5400),
		measured(finalText("second answer"), 5600),
	}}
	a := newWithEvidence(Config{Client: c, Registry: tools.NewRegistry(read), SystemPrompt: "You are a test."})

	drain(a.Run(context.Background(), "go"))
	drain(a.Run(context.Background(), "and again"))

	calls := recordedCalls(t, a)
	if len(calls) != 4 {
		t.Fatalf("recorded %d calls, want 4", len(calls))
	}
	wantTools := llm.ToolsFingerprint(a.schemas)
	wantSystem := llm.Fingerprint([]byte(a.modelSystemPrompt()))
	for i, call := range calls {
		if call.ToolsFP != wantTools || call.SystemFP != wantSystem {
			t.Errorf("call %d: tools %q system %q, want %q and %q", i+1, call.ToolsFP, call.SystemFP, wantTools, wantSystem)
		}
		if call.HistoryFP == "" {
			t.Errorf("call %d: no history fingerprint", i+1)
		}
		if i == 0 {
			if call.HeadFP != "" {
				t.Errorf("call 1: head %q with no earlier call to compare with", call.HeadFP)
			}
			continue
		}
		if call.HeadFP != calls[i-1].HistoryFP {
			t.Errorf("call %d: head %q, want the previous call's history %q — nothing was rewritten", i+1, call.HeadFP, calls[i-1].HistoryFP)
		}
		if call.HistoryFP == calls[i-1].HistoryFP {
			t.Errorf("call %d: same history fingerprint as the call before although messages were added", i+1)
		}
	}

	// What was fingerprinted is what the model was sent.
	whole, _ := llm.HistoryFingerprints(c.lastSeen(), -1)
	if whole != calls[3].HistoryFP {
		t.Errorf("last call's history fingerprint %q is not that of the request it sent (%q)", calls[3].HistoryFP, whole)
	}
}

// A changed tool declaration or system prompt moves its own fingerprint and
// leaves the others alone, which is what lets a report name the layer.
func TestPrefixFingerprintsNameTheLayerThatChanged(t *testing.T) {
	run := func(tool *fakeTool, system string) *llm.CallStats {
		c := &fakeClient{responses: []llm.Response{measured(finalText("ok"), 4000)}}
		a := newWithEvidence(Config{Client: c, Registry: tools.NewRegistry(tool), SystemPrompt: system})
		drain(a.Run(context.Background(), "go"))
		return recordedCalls(t, a)[0]
	}
	base := run(&fakeTool{name: "read"}, "You are a test.")
	otherTool := run(&fakeTool{name: "grep"}, "You are a test.")
	otherSystem := run(&fakeTool{name: "read"}, "You are another test.")

	if otherTool.ToolsFP == base.ToolsFP || otherTool.SystemFP != base.SystemFP || otherTool.HistoryFP != base.HistoryFP {
		t.Errorf("a different tool: %+v against %+v — only the tools fingerprint may move", otherTool, base)
	}
	if otherSystem.SystemFP == base.SystemFP || otherSystem.ToolsFP != base.ToolsFP || otherSystem.HistoryFP != base.HistoryFP {
		t.Errorf("a different system prompt: %+v against %+v — only the system fingerprint may move", otherSystem, base)
	}
}

// Clearing old tool results rewrites the history in front of the new
// messages. The call that does it records a head that is no longer the
// previous request; the call after it, sent with the same results cleared the
// same way, lines up again.
func TestClearingShowsAsARewrittenHead(t *testing.T) {
	big := &fakeTool{name: "read", run: func(context.Context, json.RawMessage) (tools.Result, error) {
		return tools.Result{Text: strings.Repeat("x", 4*5_000)}, nil
	}}
	// Each reply reports the prompt it was sent, as a provider does, so the
	// trigger is crossed by the fourth request: three results of about 5,000
	// tokens each against a trigger of 12,000.
	c := &fakeClient{responses: []llm.Response{
		measured(toolCalls("read"), 10),
		measured(toolCalls("read"), 5_010),
		measured(toolCalls("read"), 10_010),
		measured(toolCalls("read"), 5_100),
		measured(finalText("done"), 10_100),
	}}
	a := newWithEvidence(Config{
		Client: c, Registry: tools.NewRegistry(big),
		ContextEdit: ContextEditConfig{Trigger: 12_000, Keep: 1, ClearAtLeast: 1},
	})

	var clearedAt []int
	turn := 0
	for e := range a.Run(context.Background(), "go") {
		if e.Kind == EventTurnStart {
			turn++
			if e.ContextEdit != nil && e.ContextEdit.Cleared() {
				clearedAt = append(clearedAt, turn)
			}
		}
	}
	if len(clearedAt) == 0 || clearedAt[0] != 4 {
		t.Fatalf("clearing reported at turns %v, want it to begin at turn 4", clearedAt)
	}

	calls := recordedCalls(t, a)
	if len(calls) != 5 {
		t.Fatalf("recorded %d calls, want 5", len(calls))
	}
	for _, i := range []int{1, 2} {
		if calls[i].HeadFP != calls[i-1].HistoryFP {
			t.Errorf("call %d: head moved before anything was cleared", i+1)
		}
	}
	if calls[3].HeadFP == calls[2].HistoryFP {
		t.Error("call 4 cleared earlier results, yet its head is still the previous request's history")
	}
	if calls[4].HeadFP != calls[3].HistoryFP {
		t.Error("call 5 cleared nothing new, yet its head is not the previous request's history: the cleared view is not stable")
	}
}

// A view that is not one entry per message cannot be lined up with an earlier
// request, and a call the loop kept no record of has nothing to stamp.
func TestStampPrefixGuards(t *testing.T) {
	a := newWithEvidence(Config{Client: &fakeClient{}, Registry: tools.NewRegistry(&fakeTool{name: "read"})})
	a.stampPrefix(nil, nil, nil) // must not panic

	history := []llm.Message{
		llm.UserText("go"),
		{Role: llm.RoleAssistant, Content: []llm.Block{{Type: llm.BlockText, Text: "a"}}, Call: &llm.CallStats{HistoryFP: "aaaaaaaaaaaa"}},
		llm.UserText("more"),
		{Role: llm.RoleAssistant, Content: []llm.Block{{Type: llm.BlockText, Text: "b"}}, Call: &llm.CallStats{TotalMS: 5}},
		llm.UserText("and more"),
	}
	if got := previousRecordedCall(history, len(history)); got != 1 {
		t.Errorf("previous recorded call = %d, want 1: the later reply's record names no history", got)
	}
	if got := previousRecordedCall(history, len(history)-1); got != -1 {
		t.Errorf("previous recorded call = %d for a view of another length, want -1", got)
	}
	if got := previousRecordedCall(history[:1], 1); got != -1 {
		t.Errorf("previous recorded call = %d in a history without one, want -1", got)
	}
}
