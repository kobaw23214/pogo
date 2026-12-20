package agent

import (
	"testing"

	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/tools"
)

// The working set clearing leaves alone can be sized by weight: the newest
// results that fit in a number of tokens, and never fewer than one.
func TestContextEditKeepsRecentResultsByWeight(t *testing.T) {
	msgs := history(8, 1000) // eight results of 1,000 tokens
	for _, tc := range []struct {
		name       string
		keepTokens int64
		cleared    int
	}{
		{"four fit exactly", 4000, 4},
		{"three and a half is three", 3500, 5},
		{"smaller than one result still keeps one", 500, 7},
		{"everything fits", 50_000, 0},
	} {
		c := ContextEditConfig{Trigger: 10_000, Keep: 2, KeepTokens: tc.keepTokens, ClearAtLeast: 1}
		got, edit := editContext(msgs, c, nil, 20_000)
		if edit.ClearedResults != tc.cleared {
			t.Errorf("%s: cleared %d results, want %d", tc.name, edit.ClearedResults, tc.cleared)
		}
		// The ones left alone are the newest.
		for i := 0; i < 8-tc.cleared; i++ {
			at := len(got) - 1 - 2*i
			if got[at].Content[0].Text != msgs[at].Content[0].Text {
				t.Errorf("%s: the result %d from the end was cleared", tc.name, i+1)
			}
		}
	}
	// Uneven sizes: one large recent result uses up the window by itself.
	uneven := history(4, 200)
	uneven[len(uneven)-1].Content[0].Text = big(5000)
	c := ContextEditConfig{Trigger: 1000, KeepTokens: 4000, ClearAtLeast: 1}
	if _, edit := editContext(uneven, c, nil, 6000); edit.ClearedResults != 3 {
		t.Errorf("a large newest result: cleared %d, want the three before it", edit.ClearedResults)
	}
	// Without the weight, the count decides as before.
	if _, edit := editContext(msgs, ContextEditConfig{Trigger: 10_000, Keep: 2, ClearAtLeast: 1}, nil, 20_000); edit.ClearedResults != 6 {
		t.Errorf("by count: cleared %d, want 6", edit.ClearedResults)
	}
}

// The trial sizes come from the experiments and hold across whatever sets the
// clearing policy afterwards, a model switch included.
func TestClearKeepExperimentsSetTheWorkingSet(t *testing.T) {
	base := ContextEditConfig{Trigger: 10_000, ClearAtLeast: 1}
	byCount := newWithEvidence(Config{Client: &recordingClient{}, Registry: tools.NewRegistry(), ContextEdit: base, Experiments: Experiments{ClearKeep: 10}})
	if got := byCount.activeContextEditConfig(); got.Keep != 10 || got.KeepTokens != 0 {
		t.Fatalf("clear-keep=10: %+v", got)
	}
	byCount.SetContextEdit(ContextEditConfig{Trigger: 50_000, Keep: 3})
	if got := byCount.activeContextEditConfig(); got.Keep != 10 || got.Trigger != 50_000 {
		t.Errorf("after the policy was set again: %+v", got)
	}
	byWeight := newWithEvidence(Config{Client: &recordingClient{}, Registry: tools.NewRegistry(), ContextEdit: base, Experiments: Experiments{ClearKeepTokens: 40_000}})
	if got := byWeight.activeContextEditConfig(); got.KeepTokens != 40_000 {
		t.Fatalf("clear-keep-tokens=40000: %+v", got)
	}
	plain := newWithEvidence(Config{Client: &recordingClient{}, Registry: tools.NewRegistry(), ContextEdit: base})
	if got := plain.activeContextEditConfig(); got.Keep != 0 || got.KeepTokens != 0 {
		t.Errorf("by default: %+v", got)
	}
	// And the view a request gets is cleared accordingly.
	byCount.SetContextEdit(base)
	byCount.SetMessages(history(8, 1000))
	view, edit := editContext(byCount.Messages(), byCount.activeContextEditConfig(), nil, 20_000)
	if edit.ClearedResults != 0 || llm.EstimateTokens(view) != llm.EstimateTokens(byCount.Messages()) {
		t.Errorf("clear-keep=10 over eight results cleared %d", edit.ClearedResults)
	}
}
