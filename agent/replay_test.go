package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/tools"
)

// measuringClient reports, as a provider does, the size of the prompt it was
// sent: here pogo's own estimate of it, so that the loop's trigger arithmetic
// and the replay's run on the same numbers. Every call is recorded.
type measuringClient struct {
	mu      sync.Mutex
	fixed   func() int64
	script  []llm.Response
	n       int
	seen    [][]llm.Message
	reports []int64
}

func (c *measuringClient) Model() string { return "fake" }

func (c *measuringClient) Stream(_ context.Context, _ string, history []llm.Message, _ []llm.ToolSchema, _ func(llm.Delta)) (llm.Response, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.seen = append(c.seen, append([]llm.Message(nil), history...))
	resp := llm.Response{
		Message:    llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{{Type: llm.BlockText, Text: "done"}}},
		StopReason: llm.StopEndTurn,
	}
	if c.n < len(c.script) {
		resp = c.script[c.n]
	}
	c.n++
	resp.Usage.Input = c.fixed() + llm.EstimateTokens(history)
	c.reports = append(c.reports, resp.Usage.Input)
	return resp, nil
}

func readCall(id string, n int) llm.Response {
	return llm.Response{
		Message: llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{{
			Type: llm.BlockToolUse, ID: id, Name: "read", Input: json.RawMessage(fmt.Sprintf(`{"n":%d}`, n)),
		}}},
		StopReason: llm.StopToolUse,
	}
}

// The replay's claim is that it rebuilds what the loop sent. So the loop is
// run for real, with clearing on, and its transcript replayed under the same
// configuration: every rebuilt request has to be the request the provider
// got, and its fingerprint the one the call record carries.
func TestReplayRebuildsWhatTheLoopSent(t *testing.T) {
	read := &fakeTool{name: "read", run: func(_ context.Context, args json.RawMessage) (tools.Result, error) {
		return tools.Result{Text: strings.Repeat("line of a file "+string(args)+"\n", 300)}, nil
	}}
	var script []llm.Response
	for i := range 8 {
		script = append(script, readCall(fmt.Sprintf("a%d", i), i))
	}
	script = append(script, finalText("first answer"))
	for i := range 4 {
		script = append(script, readCall(fmt.Sprintf("b%d", i), 10+i))
	}
	script = append(script, finalText("second answer"))

	cfg := ContextEditConfig{Trigger: 12_000, Keep: 2, ClearAtLeast: 1}
	c := &measuringClient{script: script}
	a := newWithEvidence(Config{
		Client: c, Registry: tools.NewRegistry(read), SystemPrompt: "You are a test.",
		ContextEdit: cfg, ToolOutputBudget: ToolOutputBudgetConfig{Disabled: true},
	})
	c.fixed = a.OverheadTokens
	drain(a.Run(context.Background(), "read everything"))
	drain(a.Run(context.Background(), "and four more"))

	got := Replay(a.Messages(), ReplayConfig{
		ContextEdit: cfg, Budget: ToolOutputBudgetConfig{Disabled: true}, FixedTokens: a.OverheadTokens(),
	})
	if len(got.Requests) != len(c.seen) {
		t.Fatalf("replayed %d requests, the loop sent %d", len(got.Requests), len(c.seen))
	}
	calls := recordedCalls(t, a)
	for k, req := range got.Requests {
		sent, _ := llm.HistoryFingerprints(c.seen[k], -1)
		if req.HistoryFP != sent {
			t.Errorf("request %d: replayed history differs from the one sent", req.N)
		}
		if req.HistoryFP != calls[k].HistoryFP {
			t.Errorf("request %d: replayed fingerprint is not the one the call record carries", req.N)
		}
		if req.PromptTokens != c.reports[k] {
			t.Errorf("request %d: replayed size %d, the provider was sent %d", req.N, req.PromptTokens, c.reports[k])
		}
	}
	if got.ClearingPasses == 0 || got.ClearedResults == 0 {
		t.Fatalf("nothing was cleared, so the test proved nothing: %+v", got)
	}
	if got.Runs != 2 || !got.Requests[0].RunStart || !got.Requests[9].RunStart || got.Requests[1].RunStart {
		t.Errorf("runs = %d, run starts at %v/%v/%v; want 2 runs starting at requests 1 and 10",
			got.Runs, got.Requests[0].RunStart, got.Requests[9].RunStart, got.Requests[1].RunStart)
	}
	// A pass that clears rewrites the history in front of the new messages;
	// a request that clears nothing new only appends.
	for _, req := range got.Requests[1:] {
		if (req.NewlyCleared > 0) != (req.RewriteTokens > 0) {
			t.Errorf("request %d: newly cleared %d, rewrite %d — a rewrite must come from a pass and only from one",
				req.N, req.NewlyCleared, req.RewriteTokens)
		}
	}
}

// Without clearing, every request extends the one before it, and the replay
// says so: nothing is ever rewritten, and the compaction threshold is checked
// only where a run begins.
func TestReplayWithoutClearingOnlyAppends(t *testing.T) {
	history := []llm.Message{llm.UserText("go")}
	for i := range 6 {
		id := fmt.Sprintf("c%d", i)
		history = append(history,
			llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{{Type: llm.BlockToolUse, ID: id, Name: "read", Input: json.RawMessage(`{}`)}}},
			llm.Message{Role: llm.RoleUser, Content: []llm.Block{{Type: llm.BlockToolResult, ToolUseID: id, Text: strings.Repeat("x", 8000)}}},
		)
	}
	history = append(history,
		llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{{Type: llm.BlockText, Text: "done"}}},
		llm.UserText("again"),
		llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{{Type: llm.BlockText, Text: "again done"}}},
	)
	got := Replay(history, ReplayConfig{Budget: ToolOutputBudgetConfig{Disabled: true}, FixedTokens: 1000, CompactThreshold: 10_000, Window: 12_000})
	if len(got.Requests) != 8 || got.Runs != 2 {
		t.Fatalf("requests/runs = %d/%d, want 8/2", len(got.Requests), got.Runs)
	}
	if got.RewriteTokens != 0 || got.ClearingPasses != 0 {
		t.Errorf("rewrite %d, clearing passes %d without clearing", got.RewriteTokens, got.ClearingPasses)
	}
	first := got.Requests[0]
	if first.CommonTokens != 0 || first.FreshTokens != first.PromptTokens || first.PromptTokens != 1000+llm.EstimateTokens(history[:1]) {
		t.Errorf("the first request = %+v: nothing in front of it, all of it fresh", first)
	}
	for _, req := range got.Requests[1:] {
		if req.CommonMessages != got.Requests[req.N-2].Message {
			t.Errorf("request %d shares %d messages with the one before, want all %d it had", req.N, req.CommonMessages, got.Requests[req.N-2].Message)
		}
	}
	// 14 messages of 8,000 bytes put the second run's start at about 13,000
	// tokens: over the threshold, so it would have compacted, and over the
	// window too.
	last := got.Requests[7]
	if !last.RunStart || !last.CompactBefore || got.CompactRuns != 1 || got.FirstCompact != 8 {
		t.Errorf("the second run's start = %+v; compact runs %d, first %d", last, got.CompactRuns, got.FirstCompact)
	}
	for _, req := range got.Requests[1:7] {
		if req.CompactBefore {
			t.Errorf("request %d is inside a run and was marked for compaction", req.N)
		}
	}
	if got.OverWindow == 0 || !last.OverWindow {
		t.Errorf("over window = %d; the last request is %d tokens against 12,000", got.OverWindow, last.PromptTokens)
	}
}

// The budget is replayed by size: a result over its allowance is stood in for
// by its first bytes and a note, no larger than the allowance, decided once.
func TestReplayBudgetsBySize(t *testing.T) {
	big := strings.Repeat("日志一行，", 20000) // 300,000 bytes
	history := []llm.Message{
		llm.UserText("go"),
		{Role: llm.RoleAssistant, Content: []llm.Block{{Type: llm.BlockToolUse, ID: "c1", Name: "bash", Input: json.RawMessage(`{}`)}}},
		{Role: llm.RoleUser, Content: []llm.Block{{Type: llm.BlockToolResult, ToolUseID: "c1", Text: big}}},
		{Role: llm.RoleAssistant, Content: []llm.Block{{Type: llm.BlockText, Text: "read it"}}},
		llm.UserText("more"),
		{Role: llm.RoleAssistant, Content: []llm.Block{{Type: llm.BlockText, Text: "ok"}}},
	}
	budget := ToolOutputBudgetConfig{ContextWindow: 200_000, MaxOutputTokens: 16_384}
	got := Replay(history, ReplayConfig{Budget: budget, FixedTokens: 500})
	if got.BudgetReduced != 1 {
		t.Fatalf("budget reduced %d results, want the one large result", got.BudgetReduced)
	}
	second := got.Requests[1]
	if second.HistoryTokens <= second.BudgetedTokens || second.BudgetedTokens > 500+toolBudgetDefaultPerResult+200 {
		t.Errorf("history %d, budgeted %d: the result should be cut to about its 8,192-token allowance", second.HistoryTokens, second.BudgetedTokens)
	}
	// The stand-in is stable: the third request carries the same one.
	third := got.Requests[2]
	if third.RewriteTokens != 0 || third.CommonMessages != 3 {
		t.Errorf("the request after the budget = %+v; the stand-in must not change between requests", third)
	}

	off := Replay(history, ReplayConfig{Budget: ToolOutputBudgetConfig{Disabled: true}, FixedTokens: 500})
	if off.BudgetReduced != 0 || off.Requests[1].BudgetedTokens != off.Requests[1].HistoryTokens {
		t.Errorf("with the budget off: %+v", off.Requests[1])
	}

	s := budgetStandIn(big, 1000)
	if estimatedToolText(s) > 1000 || !strings.HasPrefix(big, strings.SplitN(s, "\n[replay:", 2)[0]) || !strings.Contains(s, "of 300000 bytes") {
		t.Errorf("stand-in of %d tokens: %q", estimatedToolText(s), s[len(s)-80:])
	}
	if budgetStandIn("short", 1000) != "short"+fmt.Sprintf(replayNote, 5, 5) {
		t.Error("a result shorter than its allowance is not kept whole in its stand-in")
	}
}

func TestReplayIsDeterministic(t *testing.T) {
	history := []llm.Message{llm.UserText("go")}
	for i := range 30 {
		id := fmt.Sprintf("c%d", i)
		history = append(history,
			llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{{Type: llm.BlockToolUse, ID: id, Name: "read", Input: json.RawMessage(`{}`)}}},
			llm.Message{Role: llm.RoleUser, Content: []llm.Block{{Type: llm.BlockToolResult, ToolUseID: id, Text: strings.Repeat(fmt.Sprint(i), 3000+i*500)}}},
		)
	}
	cfg := ReplayConfig{ContextEdit: ContextEditConfig{Trigger: 20_000}, Budget: ToolOutputBudgetConfig{ContextWindow: 64_000}, FixedTokens: 4000}
	a, _ := json.Marshal(Replay(history, cfg))
	for range 5 {
		if b, _ := json.Marshal(Replay(history, cfg)); string(b) != string(a) {
			t.Fatal("two replays of one history under one configuration differ")
		}
	}
}
