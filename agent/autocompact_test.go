package agent

import (
	"testing"

	"github.com/yosukeno/pogo/llm"
)

// The default is manual, exactly as before the flag existed: every empty and
// explicit-off spelling resolves to a zero Threshold.
func TestParseCompactSpecOffIsTheDefault(t *testing.T) {
	for _, spec := range []string{"", "off"} {
		for _, window := range []int{0, 200_000, 1_000_000} {
			cfg, err := ParseCompactSpec(spec, window, 0)
			if err != nil || cfg.Threshold != 0 {
				t.Errorf("ParseCompactSpec(%q, %d, 0) = %+v, %v; want the zero config", spec, window, cfg, err)
			}
		}
	}
}

// Each regime of the bounded reserve: the working budget, reserve floor, and
// reserve cap. Large models use their full window unless explicitly lowered.
func TestParseCompactSpecAutoUsesTheWorkingWindowAndBoundedReserve(t *testing.T) {
	cases := []struct {
		name           string
		model, working int
		want           int64
	}{
		{"a 1M model: leave the 64K reserve cap", 1_000_000, 0, 934_464},
		{"a 200K model: nine tenths leaves the 20K reserve", 200_000, 0, 180_000},
		{"a 128K model: the reserve floor binds, 128000-16384", 128_000, 0, 111_616},
		{"a 40K model: the reserve floor binds hard, 40000-16384", 40_000, 0, 23_616},
		{"a configured 272K working window on a 1M model", 1_000_000, 272_000, 244_800},
		{"a small working window is not eaten by the reserve of a large model", 1_000_000, 20_000, 18_000},
		{"configuration cannot exceed the model's window", 128_000, 272_000, 111_616},
		{"no declared window: the working window is the limit too", 0, 0, 180_000},
		{"no declared window, small working window: the floor binds against it", 0, 64_000, 47_616},
		{"below the reserve cap boundary: nine tenths", 655_359, 0, 589_823},
		{"at the reserve cap boundary", 655_360, 0, 589_824},
		{"above the reserve cap boundary: W less 64K", 655_361, 0, 589_825},
		{"explicit full 1M budget follows the same formula", 1_048_576, 1_048_576, 983_040},
	}
	for _, c := range cases {
		got, err := ParseCompactSpec("auto", c.model, c.working)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if got.Threshold != c.want {
			t.Errorf("%s: threshold %d, want %d", c.name, got.Threshold, c.want)
		}
		// The design's ordering, reversible means first: compaction must arm
		// above the clearing trigger, or the lossy path would run while the
		// reversible one still had work to do.
		if edit, _ := ParseContextEdit("auto", c.model, c.working); got.Threshold <= edit.Trigger {
			t.Errorf("%s: compaction (%d) does not arm above the clearing trigger (%d)",
				c.name, got.Threshold, edit.Trigger)
		}
	}
}

// Below a window of 32,768 — twice the reserve floor — the reserve takes more
// than half the window, so compaction arms at or under the clearing trigger and
// the ordering above cannot hold. Nothing corrects for it: the reserve is what
// keeps the reply inside the limit, and that outranks the ordering. Pinned so
// that the boundary is a known property rather than a surprise, and so that
// nobody "fixes" the ordering by shrinking the reserve.
func TestParseCompactSpecAutoOrderingGivesWayToTheReserveOnTinyWindows(t *testing.T) {
	compact, _ := ParseCompactSpec("auto", 32_000, 0)
	edit, _ := ParseContextEdit("auto", 32_000, 0)
	if compact.Threshold != 32_000-CompactReserveFloor {
		t.Fatalf("threshold %d, want the window less the reserve floor", compact.Threshold)
	}
	if compact.Threshold > edit.Trigger {
		t.Errorf("compaction (%d) above clearing (%d) on a 32,000 window: the boundary moved, update this test's comment",
			compact.Threshold, edit.Trigger)
	}
	// One token past the boundary the ordering is back.
	compact, _ = ParseCompactSpec("auto", 32_770, 0)
	edit, _ = ParseContextEdit("auto", 32_770, 0)
	if compact.Threshold <= edit.Trigger {
		t.Errorf("compaction (%d) not above clearing (%d) on a 32,770 window", compact.Threshold, edit.Trigger)
	}
}

// The reserve exists so that the reply still fits: whatever the windows, the
// threshold has to leave R(L) below the model's limit, including either cap.
func TestParseCompactSpecAutoKeepsTheReserveBelowTheModelsLimit(t *testing.T) {
	for _, model := range []int{20_000, 32_000, 64_000, 128_000, 200_000, 262_144, 1_048_576} {
		for _, working := range []int{0, 8_000, 64_000, 128_000, 272_000, 2_000_000} {
			got, err := ParseCompactSpec("auto", model, working)
			if err != nil {
				t.Fatalf("model %d, working %d: %v", model, working, err)
			}
			if got.Threshold == 0 {
				continue
			}
			reserve := max(int64(CompactReserveFloor), min(int64(model)/10, int64(CompactReserveCap)))
			if room := int64(model) - got.Threshold; room < reserve {
				t.Errorf("model %d, working %d: threshold %d leaves %d below the limit, want at least %d",
					model, working, got.Threshold, room, reserve)
			}
		}
	}
}

// A window too small to hold the reserve leaves no size at which a summary
// could help, so "auto" resolves to manual instead of a threshold of nothing.
// This is the one case left where auto is off, and it takes a window under the
// reserve floor to reach it — not merely an undeclared one.
func TestParseCompactSpecAutoIsManualOnlyWhenTheWindowCannotHoldTheReserve(t *testing.T) {
	for _, c := range []struct{ model, working int }{{16_000, 0}, {0, 16_384}, {0, 1_000}} {
		got, err := ParseCompactSpec("auto", c.model, c.working)
		if err != nil || got.Threshold != 0 {
			t.Errorf("model %d, working %d: %+v, %v; want the zero config", c.model, c.working, got, err)
		}
	}
	// An undeclared window is no longer one of those cases.
	if got, _ := ParseCompactSpec("auto", 0, 0); got.Threshold == 0 {
		t.Error("an undeclared window switched auto compaction off; it should use the working window")
	}
}

func TestParseCompactSpecExplicitForms(t *testing.T) {
	// A percentage is of W, including full model windows and the fallback.
	for _, model := range []int{0, 200_000, 1_000_000} {
		pct, err := ParseCompactSpec("auto:80%", model, 0)
		want := int64(WorkingWindow(model, 0)) * 80 / 100
		if err != nil || pct.Threshold != want {
			t.Errorf("80%% with a model window of %d = %+v, %v; want %d", model, pct, err, want)
		}
	}
	if pct, _ := ParseCompactSpec("auto:50%", 1_000_000, 64_000); pct.Threshold != 32_000 {
		t.Errorf("50%% of a configured 64,000 = %d, want 32000", pct.Threshold)
	}
	n, err := ParseCompactSpec("auto:120000", 200_000, 0)
	if err != nil || n.Threshold != 120_000 {
		t.Errorf("absolute form = %+v, %v; want 120000 (no window may rescale it)", n, err)
	}
	for _, spec := range []string{"on", "auto:", "auto:0", "auto:200%", "auto:0%", "auto:-5", "auto:abc", "80%"} {
		if _, err := ParseCompactSpec(spec, 200_000, 0); err == nil {
			t.Errorf("ParseCompactSpec(%q) accepted a spec it should refuse", spec)
		}
	}
}

// ShouldCompact's floor: a conversation with less than two messages has nothing
// a summary could be smaller than, and Compact itself would refuse it.
func TestShouldCompactDeclinesShortConversations(t *testing.T) {
	a := newWithEvidence(Config{Client: &summariser{}, Registry: emptyRegistry(), Compact: CompactConfig{Threshold: 1}})
	a.SetMessages([]llm.Message{llm.UserText("hi")})
	if a.ShouldCompact() {
		t.Error("one message should never arm compaction")
	}
}

// The threshold is crossed on promptTokens — the same part-measured,
// part-estimated figure the clearing trigger reads — and honoured from both
// sides of the line.
func TestShouldCompactReadsTheThreshold(t *testing.T) {
	msgs := history(4, 2_000)
	for _, tc := range []struct {
		threshold int64
		want      bool
	}{
		{1, true},        // anything arms on a real history
		{1 << 62, false}, // an unreachable threshold never arms
	} {
		a := newWithEvidence(Config{Client: &summariser{}, Registry: emptyRegistry(), Compact: CompactConfig{Threshold: tc.threshold}})
		a.SetMessages(msgs)
		if got := a.ShouldCompact(); got != tc.want {
			t.Errorf("threshold %d: ShouldCompact = %v, want %v", tc.threshold, got, tc.want)
		}
	}
}

// Off is not just a zero threshold on the config — the agent built without the
// feature must never arm, whatever the history.
func TestShouldCompactOffNeverArms(t *testing.T) {
	a := newWithEvidence(Config{Client: &summariser{}, Registry: emptyRegistry()})
	a.SetMessages(history(4, 2_000))
	if a.ShouldCompact() {
		t.Error("a zero config must leave compaction manual")
	}
}

// promptTokens' guard was "clearing is off, so nobody is asking". Compaction
// is a second asker: with clearing off and compaction armed, the estimate has
// to exist, or ShouldCompact would read zero forever and the feature would be
// a flag that does nothing.
func TestPromptTokensAnswersWhenOnlyCompactionAsks(t *testing.T) {
	msgs := history(4, 2_000)
	silent := newWithEvidence(Config{Client: &summariser{}, Registry: emptyRegistry(), ToolOutputBudget: ToolOutputBudgetConfig{Disabled: true}})
	silent.SetMessages(msgs)
	if got := silent.promptTokens(); got != 0 {
		t.Errorf("nobody asking: promptTokens = %d, want 0 (the walk is not free)", got)
	}
	asking := newWithEvidence(Config{Client: &summariser{}, Registry: emptyRegistry(), Compact: CompactConfig{Threshold: 1}, ToolOutputBudget: ToolOutputBudgetConfig{Disabled: true}})
	asking.SetMessages(msgs)
	if got := asking.promptTokens(); got <= 0 {
		t.Errorf("compaction asking with clearing off: promptTokens = %d, want > 0", got)
	}
}
