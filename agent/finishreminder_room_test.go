package agent

import (
	"context"
	"strings"
	"testing"

	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/tools"
)

// A reminder at the finish is sent only where the model has a turn and a
// budget left to act on it. Sent on the last allowed turn, or with the budget
// already spent, it ends the run on the next pass through the loop as a
// turn-limit or budget failure, and the answer the model had just given is
// reported as "stopped without a final answer".
//
// The completion audit has kept to this since it was added
// (TestCompletionAuditNeverCostsAFinishedAnswer). These are the reminders that
// did not: the task list, the unsaved document and the evidence review.
func TestFinishRemindersNeverCostAFinishedAnswer(t *testing.T) {
	unfinished := `[{"task":"a","status":"in_progress"}]`
	spent := func(r llm.Response) llm.Response { return withUsage(r, llm.Usage{Input: 5000}) }
	todo := func() *tools.Registry { return tools.NewRegistry(&tools.Todo{}) }
	office := func() *tools.Registry { return tools.NewRegistry(&tools.Office{Link: &officeFinishLink{}}) }

	tests := []struct {
		name      string
		registry  *tools.Registry
		responses []llm.Response
		cfg       Config
	}{
		{
			name:      "task list, no turn left",
			registry:  todo(),
			responses: []llm.Response{todoTurn(unfinished), final("done")},
			cfg:       Config{MaxTurns: 2},
		},
		{
			name:      "task list, no budget left",
			registry:  todo(),
			responses: []llm.Response{todoTurn(unfinished), spent(final("done"))},
			cfg:       Config{TokenBudget: 1000},
		},
		{
			name:      "unsaved document, no turn left",
			registry:  office(),
			responses: []llm.Response{officeFinishTurn("change_001", "command", "word.replace"), final("done")},
			cfg:       Config{MaxTurns: 2, FinishChecks: []FinishCheck{OfficeFinishCheck()}},
		},
		{
			name:      "unsaved document, no budget left",
			registry:  office(),
			responses: []llm.Response{officeFinishTurn("change_001", "command", "word.replace"), spent(final("done"))},
			cfg:       Config{TokenBudget: 1000, FinishChecks: []FinishCheck{OfficeFinishCheck()}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := &fakeClient{responses: tt.responses}
			cfg := tt.cfg
			cfg.Client, cfg.Registry = c, tt.registry
			events := drain(newWithEvidence(cfg).Run(context.Background(), "go"))
			if end := endOf(t, events); end.EndReason != EndCompleted || end.Err != nil {
				t.Fatalf("EndReason = %q, err = %v; want completed: the model had answered", end.EndReason, end.Err)
			}
			if got := steerTexts(events); len(got) != 0 {
				t.Errorf("a reminder was sent with nothing left to act on it: %q", got)
			}
			if n := c.callCount(); n != 2 {
				t.Errorf("model calls = %d, want 2", n)
			}
		})
	}
}

// The evidence review is the last reminder in the finish branch and had no
// check of its own: on the last allowed turn it turned a cited answer into a
// turn-limit failure.
func TestMCPEvidenceReviewNeverCostsAFinishedAnswer(t *testing.T) {
	answer := "Finding with its scope. [1](#cite:S1) [1](#cite:S2)"
	script := func() []llm.Response {
		return []llm.Response{
			toolUseResp("first", "mcp_synthetic_readonly", `{"query":"first"}`),
			toolUseResp("second", "mcp_synthetic_readonly", `{"query":"second"}`),
			answerTurn(answer),
		}
	}
	reviews := func(events []Event) int {
		n := 0
		for _, e := range events {
			if e.Kind == EventSteer && strings.Contains(e.Text, "Evidence review") {
				n++
			}
		}
		return n
	}
	allow := gateFunc(func(GateRequest) GateDecision { return Allow })

	t.Run("no turn left", func(t *testing.T) {
		registry, _ := guideCatalog(t, &stampingCaller{})
		client := &viewClient{responses: script()}
		a := newWithEvidence(Config{Client: client, Registry: registry, Citations: true, Gate: allow, MaxTurns: 3})
		events := drainEvents(t, a, "research")
		if end := endOf(t, events); end.EndReason != EndCompleted || end.Err != nil {
			t.Fatalf("EndReason = %q, err = %v; want completed: the model had answered", end.EndReason, end.Err)
		}
		if n := reviews(events); n != 0 {
			t.Errorf("reviews = %d with no turn left, want 0", n)
		}
	})
	t.Run("no budget left", func(t *testing.T) {
		registry, _ := guideCatalog(t, &stampingCaller{})
		responses := script()
		responses[2] = withUsage(responses[2], llm.Usage{Input: 5000})
		client := &viewClient{responses: responses}
		a := newWithEvidence(Config{Client: client, Registry: registry, Citations: true, Gate: allow, TokenBudget: 1000})
		events := drainEvents(t, a, "research")
		if end := endOf(t, events); end.EndReason != EndCompleted || end.Err != nil {
			t.Fatalf("EndReason = %q, err = %v; want completed: the model had answered", end.EndReason, end.Err)
		}
		if n := reviews(events); n != 0 {
			t.Errorf("reviews = %d with no budget left, want 0", n)
		}
	})
}
