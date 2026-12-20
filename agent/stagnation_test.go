package agent

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/yosukeno/pogo/llm"
)

// The counter behind the two-stage stop-loss: a notice at the threshold, the end
// at twice the threshold, and any different round in between starts over.
func TestRepeatedRounds(t *testing.T) {
	type step struct {
		round  string
		notice bool
		end    string
	}
	tests := []struct {
		name  string
		limit int
		steps []step
	}{
		{name: "notice at the threshold, once", limit: 3, steps: []step{
			{round: "a"}, {round: "a"}, {round: "a", notice: true}, {round: "a"}, {round: "a"},
			{round: "a", end: "6 identical rounds of tool calls in a row"},
		}},
		{name: "a different round starts over", limit: 3, steps: []step{
			{round: "a"}, {round: "a"}, {round: "b"}, {round: "a"}, {round: "a"}, {round: "a", notice: true},
		}},
		{name: "a second streak earns its own notice", limit: 3, steps: []step{
			{round: "a"}, {round: "a"}, {round: "a", notice: true}, {round: "b"},
			{round: "b"}, {round: "b", notice: true}, {round: "b"}, {round: "a"}, {round: "a"},
		}},
		{name: "alternating rounds never count", limit: 3, steps: []step{
			{round: "a"}, {round: "b"}, {round: "a"}, {round: "b"}, {round: "a"}, {round: "b"}, {round: "a"},
		}},
		{name: "off", limit: 0, steps: []step{
			{round: "a"}, {round: "a"}, {round: "a"}, {round: "a"}, {round: "a"}, {round: "a"}, {round: "a"},
		}},
		{name: "a limit of one is read as two", limit: 1, steps: []step{
			{round: "a"}, {round: "a", notice: true}, {round: "a"},
			{round: "a", end: "4 identical rounds of tool calls in a row"},
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var r repeatedRounds
			for i, s := range tt.steps {
				notice, end := r.observe(tt.limit, s.round)
				if (notice != "") != s.notice {
					t.Errorf("round %d: notice = %q, want one: %v", i+1, notice, s.notice)
				}
				if end != s.end {
					t.Errorf("round %d: end = %q, want %q", i+1, end, s.end)
				}
			}
		})
	}
}

// The notice is a loop notice (the page hides it, memory does not read it as the
// user's words) and tells the model how many rounds it has left.
func TestStagnationNoticeSaysWhereTheRunStops(t *testing.T) {
	notice := stagnationNotice(3, 6)
	if !strings.HasPrefix(notice, NoticePrefix) {
		t.Errorf("notice lacks the loop prefix: %q", notice)
	}
	for _, want := range []string{"last 3 rounds", "stopped at 6 identical rounds"} {
		if !strings.Contains(notice, want) {
			t.Errorf("notice lacks %q: %q", want, notice)
		}
	}
}

// TestHashToolResults tests the hash function for tool results
func TestHashToolResults(t *testing.T) {
	a := &Agent{}

	calls := []llm.Block{
		{Type: llm.BlockToolUse, ID: "call1", Name: "read", Input: json.RawMessage(`{"path":"a.go"}`)},
		{Type: llm.BlockToolUse, ID: "call2", Name: "write", Input: json.RawMessage(`{"path":"b.go"}`)},
	}
	results := []llm.Block{
		{Type: llm.BlockToolResult, ToolUseID: "call1", Text: "file content"},
		{Type: llm.BlockToolResult, ToolUseID: "call2", Text: "written"},
	}

	hash1 := a.hashToolResults(calls, results)
	if hash1 != a.hashToolResults(calls, results) {
		t.Error("same calls and results must hash the same")
	}

	// The regression this test exists for: providers mint a fresh tool_use id
	// on every call, so an id in the hash means two identical turns never
	// compare equal — and the detector never fires outside tests.
	freshIDs := []llm.Block{
		{Type: llm.BlockToolUse, ID: "call_9f3a", Name: "read", Input: json.RawMessage(`{"path":"a.go"}`)},
		{Type: llm.BlockToolUse, ID: "call_b71c", Name: "write", Input: json.RawMessage(`{"path":"b.go"}`)},
	}
	freshIDResults := []llm.Block{
		{Type: llm.BlockToolResult, ToolUseID: "call_9f3a", Text: "file content"},
		{Type: llm.BlockToolResult, ToolUseID: "call_b71c", Text: "written"},
	}
	if got := a.hashToolResults(freshIDs, freshIDResults); got != hash1 {
		t.Errorf("fresh tool_use ids must not change the hash: %q != %q", got, hash1)
	}

	differentText := []llm.Block{
		{Type: llm.BlockToolResult, ToolUseID: "call1", Text: "different content"},
		{Type: llm.BlockToolResult, ToolUseID: "call2", Text: "written"},
	}
	if got := a.hashToolResults(calls, differentText); got == hash1 {
		t.Error("different result text must hash differently")
	}

	differentArgs := []llm.Block{
		{Type: llm.BlockToolUse, ID: "call1", Name: "read", Input: json.RawMessage(`{"path":"c.go"}`)},
		{Type: llm.BlockToolUse, ID: "call2", Name: "write", Input: json.RawMessage(`{"path":"b.go"}`)},
	}
	if got := a.hashToolResults(differentArgs, results); got == hash1 {
		t.Error("different arguments must hash differently")
	}

	differentError := []llm.Block{
		{Type: llm.BlockToolResult, ToolUseID: "call1", Text: "file content", IsError: true},
		{Type: llm.BlockToolResult, ToolUseID: "call2", Text: "written"},
	}
	if got := a.hashToolResults(calls, differentError); got == hash1 {
		t.Error("different error flag must hash differently")
	}
}

// TestCheckBudgets tests the budget checking logic.
//
// The assertion is on the EndReason rather than on a boolean, because which budget
// was hit is the part a caller acts on: the two are refilled by different things
// (money, waiting) and a driver deciding whether to start another run needs to tell
// them apart without reading the detail prose.
func TestCheckBudgets(t *testing.T) {
	tests := []struct {
		name         string
		tokenBudget  int64
		costBudget   float64
		price        *llm.Price
		timeBudget   time.Duration
		elapsed      time.Duration
		currentUsage llm.Usage
		want         EndReason
		detailSubstr string
	}{
		{
			name:         "No budget limit",
			tokenBudget:  0,
			currentUsage: llm.Usage{Input: 1000, Output: 500},
			want:         "",
		},
		{
			name:         "Within budget",
			tokenBudget:  10000,
			currentUsage: llm.Usage{Input: 4000, Output: 1000},
			want:         "",
		},
		{
			name:         "At budget limit",
			tokenBudget:  5000,
			currentUsage: llm.Usage{Input: 3000, Output: 2000},
			want:         EndTokenBudget,
			detailSubstr: "token budget exceeded",
		},
		{
			name:         "Over budget",
			tokenBudget:  1000,
			currentUsage: llm.Usage{Input: 800, Output: 400},
			want:         EndTokenBudget,
			detailSubstr: "token budget exceeded",
		},
		{
			name:         "Time budget spent",
			timeBudget:   time.Minute,
			elapsed:      2 * time.Minute,
			currentUsage: llm.Usage{Input: 10, Output: 10},
			want:         EndTimeBudget,
			detailSubstr: "time budget exceeded",
		},
		{
			name:         "Time budget still has room",
			timeBudget:   time.Hour,
			elapsed:      time.Minute,
			currentUsage: llm.Usage{Input: 10, Output: 10},
			want:         "",
		},
		{
			// Reasoning is a subset of Output, so it must not be added on top. This case
			// is over budget only if it is: 600 + 500 is under 1200, 600 + 500 + 400 is
			// not. The bug this pins used to stop thinking-heavy runs that had room left,
			// which reads as the budget working.
			name:         "Reasoning is not added on top of Output",
			tokenBudget:  1200,
			currentUsage: llm.Usage{Input: 600, Output: 500, Reasoning: 400},
			want:         "",
		},
		{
			// CacheRead is a subset of Input, same rule in the other field. Was already
			// right; pinned so the two stay consistent.
			name:         "CacheRead is not added on top of Input",
			tokenBudget:  1200,
			currentUsage: llm.Usage{Input: 600, CacheRead: 500, Output: 500},
			want:         "",
		},
		{
			// A cost budget with no price does nothing here, on purpose: the CLI refuses
			// that combination before a run starts (see checkCostBudget), so reaching it
			// would mean that guard was bypassed, and inventing a cost then would compound
			// two errors rather than catching one.
			name:         "Cost budget without a price does not fire",
			costBudget:   0.001,
			currentUsage: llm.Usage{Input: 10_000_000, Output: 10_000_000},
			want:         "",
		},
		{
			name:         "Cost budget spent",
			costBudget:   1.0,
			price:        &llm.Price{Input: 10, Output: 30},
			currentUsage: llm.Usage{Input: 1_000_000, Output: 0}, // 10 units
			want:         EndCostBudget,
			detailSubstr: "cost budget exceeded",
		},
		{
			name:         "Cost budget still has room",
			costBudget:   1.0,
			price:        &llm.Price{Input: 10, Output: 30},
			currentUsage: llm.Usage{Input: 10_000, Output: 0}, // 0.1 units
			want:         "",
		},
		{
			// The cache rate is where a ceiling earns its keep: the same token count
			// costs an order of magnitude less when the prefix was reused, so a budget
			// that ignored CacheRead would stop a cheap run early.
			name:         "Cached tokens are charged at the cache rate",
			costBudget:   1.0,
			price:        &llm.Price{Input: 10, Output: 30, CacheRead: 0.1},
			currentUsage: llm.Usage{Input: 1_000_000, CacheRead: 990_000},
			want:         "", // 0.01M*10 + 0.99M*0.1 = 0.199, under 1.0
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a := &Agent{
				tokenBudget:  tt.tokenBudget,
				costBudget:   tt.costBudget,
				price:        tt.price,
				timeBudget:   tt.timeBudget,
				usage:        tt.currentUsage,
				runStartTime: time.Now().Add(-tt.elapsed),
			}
			got, detail := a.checkBudgets()
			if got != tt.want {
				t.Errorf("checkBudgets() reason = %q, want %q", got, tt.want)
			}
			if tt.detailSubstr != "" && !strings.Contains(detail, tt.detailSubstr) {
				t.Errorf("checkBudgets() detail = %q, want it to contain %q", detail, tt.detailSubstr)
			}
			if tt.want == "" && detail != "" {
				t.Errorf("checkBudgets() returned no reason but a detail %q", detail)
			}
		})
	}
}
