package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/tools"
)

// batch is one turn's calls and results for observe: each entry is a tool name and
// whether its call failed; details, when set, are the result's Details.
type outcome struct {
	tool    string
	failed  bool
	text    string
	details string
}

func batch(turn int, outcomes ...outcome) (calls, results []llm.Block) {
	for i, o := range outcomes {
		id := fmt.Sprintf("t%d-c%d", turn, i)
		calls = append(calls, llm.Block{Type: llm.BlockToolUse, ID: id, Name: o.tool, Input: json.RawMessage(`{}`)})
		text := o.text
		if text == "" {
			text = "ok"
			if o.failed {
				text = "error"
			}
		}
		r := llm.Block{Type: llm.BlockToolResult, ToolUseID: id, Text: "[cite:S1 | " + o.tool + " | x]\n" + text, IsError: o.failed}
		if o.details != "" {
			r.Details = json.RawMessage(o.details)
		}
		results = append(results, r)
	}
	return calls, results
}

func TestToolFailuresCountOneToolWhateverItsArguments(t *testing.T) {
	var f toolFailures
	for turn := 1; turn <= 4; turn++ {
		// The browser failing with a different action each time, and a successful
		// read in between: neither changes what is happening to the browser.
		calls, results := batch(turn,
			outcome{tool: "browser", failed: true, text: fmt.Sprintf("browser tab%d: actions are blocked", turn)},
			outcome{tool: "read"})
		if notice, end := f.observe(5, calls, results); notice != "" || end != "" {
			t.Fatalf("turn %d: notice %q end %q before the limit", turn, notice, end)
		}
	}
	calls, results := batch(5, outcome{tool: "browser", failed: true, text: "browser tabs: actions are blocked"})
	notice, end := f.observe(5, calls, results)
	if end != "" || !strings.HasPrefix(notice, "[pogo] Tool failure: \"browser\" has failed 5 times in a row") ||
		!strings.Contains(notice, "browser tabs: actions are blocked") || strings.Contains(notice, "[cite:") {
		t.Fatalf("at the limit: notice %q end %q", notice, end)
	}
	for turn := 6; turn <= 9; turn++ {
		calls, results := batch(turn, outcome{tool: "browser", failed: true})
		if notice, end := f.observe(5, calls, results); notice != "" || end != "" {
			t.Fatalf("turn %d: the notice is given once, the end waits for twice the limit: %q %q", turn, notice, end)
		}
	}
	calls, results = batch(10, outcome{tool: "browser", failed: true})
	if _, end := f.observe(5, calls, results); !strings.Contains(end, `tool "browser" failed 10 times in a row`) {
		t.Fatalf("at twice the limit: end %q", end)
	}
}

func TestToolFailuresResetOnSuccess(t *testing.T) {
	var f toolFailures
	for turn := 1; turn <= 21; turn++ {
		// Two failures, then a success: the retry worked, so nothing is stuck.
		calls, results := batch(turn, outcome{tool: "mcp_alerts_query", failed: turn%3 != 0})
		if notice, end := f.observe(5, calls, results); notice != "" || end != "" {
			t.Fatalf("turn %d: %q %q", turn, notice, end)
		}
	}
	// A tool that recovered and then broke again is warned again.
	for turn := 22; turn <= 26; turn++ {
		calls, results := batch(turn, outcome{tool: "mcp_alerts_query", failed: true})
		notice, _ := f.observe(5, calls, results)
		if (notice != "") != (turn == 26) {
			t.Fatalf("turn %d: notice %q", turn, notice)
		}
	}
}

func TestToolFailuresIgnoreACommandThatExitedNonZero(t *testing.T) {
	var f toolFailures
	for turn := 1; turn <= 12; turn++ {
		// A test suite failing on every run of a debugging loop is the program's
		// verdict, not the tool failing.
		calls, results := batch(turn, outcome{tool: "bash", failed: true, text: "FAILED tests/test_x.py\nCommand exited with code 1",
			details: `{"command": "pytest", "exit_code": 1, "duration_ms": 900}`})
		if notice, end := f.observe(5, calls, results); notice != "" || end != "" {
			t.Fatalf("turn %d: %q %q", turn, notice, end)
		}
	}
	// A command the tool could not run to the end is the tool failing.
	for turn := 13; turn <= 17; turn++ {
		calls, results := batch(turn, outcome{tool: "bash", failed: true, text: "Command timed out after 30 seconds",
			details: `{"command": "sleep 99", "exit_code": -1, "timed_out": true}`})
		notice, _ := f.observe(5, calls, results)
		if (notice != "") != (turn == 17) {
			t.Fatalf("turn %d: notice %q", turn, notice)
		}
	}
}

func TestToolFailuresOffAtZero(t *testing.T) {
	var f toolFailures
	for turn := 1; turn <= 50; turn++ {
		calls, results := batch(turn, outcome{tool: "browser", failed: true})
		if notice, end := f.observe(0, calls, results); notice != "" || end != "" {
			t.Fatalf("a zero limit disables the check: %q %q", notice, end)
		}
	}
}

func TestToolFailuresWarnEveryToolThatReachesTheLimitInOneBatch(t *testing.T) {
	var f toolFailures
	var notice string
	for turn := 1; turn <= 3; turn++ {
		calls, results := batch(turn, outcome{tool: "b", failed: true}, outcome{tool: "a", failed: true})
		notice, _ = f.observe(3, calls, results)
	}
	if strings.Count(notice, "[pogo] Tool failure:") != 2 || strings.Index(notice, `"a"`) > strings.Index(notice, `"b"`) {
		t.Fatalf("both tools, in a stable order: %q", notice)
	}
}

// The deployed failure end to end: a model that keeps calling an MCP query that
// keeps answering a business error. The run used to go on until the web app's
// 30-minute timeout; now the model is told to stop at the limit, and the run ends
// at twice the limit if it does not.
func TestRunStopsRetryingAFailingTool(t *testing.T) {
	failing := &fakeTool{name: "mcp_alerts_query", run: func(context.Context, json.RawMessage) (tools.Result, error) {
		return tools.Result{Text: "business_error: 业务查询失败，请稍后重试"}, errors.New("tool error")
	}}
	responses := make([]llm.Response, 40)
	for i := range responses {
		responses[i] = toolCalls("mcp_alerts_query")
	}
	c := &fakeClient{responses: responses}
	a := newWithEvidence(Config{Client: c, Registry: tools.NewRegistry(failing), MaxTurns: 100, ToolFailureLimit: 3})

	events := drain(a.Run(context.Background(), "统计告警"))

	if n := len(failing.callArgs()); n != 6 {
		t.Fatalf("the tool ran %d times, want 6 (twice the limit)", n)
	}
	steers := eventsOf(events, EventSteer)
	if len(steers) != 1 || !strings.Contains(steers[0].Text, `"mcp_alerts_query" has failed 3 times in a row`) ||
		!strings.Contains(steers[0].Text, "业务查询失败") {
		t.Fatalf("steers = %+v", steers)
	}
	// The notice reached the model on the call after the third failure.
	if seen := c.seen[3]; seen[len(seen)-1].Role != llm.RoleUser || !strings.HasPrefix(seen[len(seen)-1].Content[0].Text, "[pogo] Tool failure:") {
		t.Fatalf("history of the fourth call ends with %+v", seen[len(seen)-1])
	}
	end := endOf(t, events)
	if end.EndReason != EndStagnation || end.Err == nil || !strings.Contains(end.Err.Error(), "failed 6 times in a row") {
		t.Fatalf("end = %+v", end)
	}
}

// A model that heeds the notice answers, and the run completes normally.
func TestRunThatHeedsTheNoticeCompletes(t *testing.T) {
	failing := &fakeTool{name: "browser", run: func(context.Context, json.RawMessage) (tools.Result, error) {
		return tools.Result{Text: "browser tab: actions are blocked"}, errors.New("tool error")
	}}
	c := &fakeClient{responses: []llm.Response{toolCalls("browser"), toolCalls("browser"), toolCalls("browser")}}
	a := newWithEvidence(Config{Client: c, Registry: tools.NewRegistry(failing), MaxTurns: 100, ToolFailureLimit: 3})

	events := drain(a.Run(context.Background(), "看金价"))

	if end := endOf(t, events); end.EndReason != EndCompleted || end.Err != nil {
		t.Fatalf("end = %+v", end)
	}
	if len(eventsOf(events, EventSteer)) != 1 || len(failing.callArgs()) != 3 {
		t.Fatalf("one notice after three failures; calls = %d", len(failing.callArgs()))
	}
}

// Without the setting, nothing changes: the loop is bounded only by its other limits.
func TestToolFailureLimitZeroLeavesTheLoopAlone(t *testing.T) {
	failing := &fakeTool{name: "browser", run: func(context.Context, json.RawMessage) (tools.Result, error) {
		return tools.Result{Text: "blocked"}, errors.New("tool error")
	}}
	responses := make([]llm.Response, 12)
	for i := range responses {
		responses[i] = toolCalls("browser")
	}
	a := newWithEvidence(Config{Client: &fakeClient{responses: responses}, Registry: tools.NewRegistry(failing), MaxTurns: 100})

	events := drain(a.Run(context.Background(), "go"))

	if len(eventsOf(events, EventSteer)) != 0 || len(failing.callArgs()) != 12 {
		t.Fatalf("steers %d, calls %d", len(eventsOf(events, EventSteer)), len(failing.callArgs()))
	}
	if end := endOf(t, events); end.EndReason != EndCompleted {
		t.Fatalf("end = %+v", end)
	}
}
