package agent

import (
	"testing"

	"github.com/yosukeno/pogo/tools"
)

func emptyRegistry() *tools.Registry { return tools.NewRegistry() }

// Small windows clear at half; large windows wait until the bounded band below
// auto compaction. The configured window still caps the budget.
func TestParseContextEditAutoUsesTheWorkingWindowAndCompactBand(t *testing.T) {
	cases := []struct {
		model, working int
		want           int64
	}{
		{1_048_576, 0, 851_968},         // full 1M window, 128K before compaction
		{262_144, 0, 131_072},           // half of the full model window
		{200_000, 0, 100_000},           // the 200K policy is unchanged
		{128_000, 0, 64_000},            // a smaller model: its own window binds
		{1_048_576, 272_000, 136_000},   // a larger working window, configured per model
		{1_048_576, 128_000, 64_000},    // a smaller one
		{128_000, 272_000, 64_000},      // configuration cannot exceed the model's window
		{16_384, 0, 8_192},              // auto compaction is off; clearing still uses half
		{1_048_576, 1_048_576, 851_968}, // an explicit full window uses the same formula
	}
	for _, c := range cases {
		got, err := ParseContextEdit("auto", c.model, c.working)
		if err != nil {
			t.Fatalf("model %d, working %d: %v", c.model, c.working, err)
		}
		if got.Trigger != c.want {
			t.Errorf("model %d, working %d: Trigger = %d, want %d", c.model, c.working, got.Trigger, c.want)
		}
		w := int64(WorkingWindow(c.model, c.working))
		if got.Trigger < w/2 || got.Trigger >= int64(c.model) {
			t.Errorf("model %d, working %d: trigger %d must be at least W/2 and below the limit",
				c.model, c.working, got.Trigger)
		}
	}
	// The default flag value is "auto", but an empty spec has to mean the same:
	// every caller that forgets to set it should get the intended policy.
	if got, _ := ParseContextEdit("", 262_144, 0); got.Trigger != 131_072 {
		t.Errorf("empty spec: Trigger = %d, want the same as auto", got.Trigger)
	}
}

// A model outside the catalogue has no window of its own, and that used to
// switch clearing off. It now clears against the working window like any other
// model: the session nobody declared a limit for is the one that most needs a
// reduction that does not depend on knowing the limit.
func TestParseContextEditAutoWithNoKnownWindowUsesTheWorkingWindow(t *testing.T) {
	got, err := ParseContextEdit("auto", 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if want := int64(FallbackWorkingWindow / 2); got.Trigger != want {
		t.Errorf("Trigger = %d with an unknown window, want %d (half the fallback working window)", got.Trigger, want)
	}
	if got, _ := ParseContextEdit("auto", 0, 64_000); got.Trigger != 32_000 {
		t.Errorf("Trigger = %d with an unknown window and a configured 64,000, want 32000", got.Trigger)
	}
}

func TestParseContextEditExplicitValues(t *testing.T) {
	if got, _ := ParseContextEdit("40000", 200_000, 0); got.Trigger != 40_000 {
		t.Errorf("Trigger = %d, want the number given", got.Trigger)
	}
	// Three spellings of off, because "0" is what someone types by analogy with
	// -token-budget and it would be hostile to reject it.
	for _, spec := range []string{"off", "0"} {
		if got, err := ParseContextEdit(spec, 200_000, 0); err != nil || got.Trigger != 0 {
			t.Errorf("%q: got %+v, %v; want disabled", spec, got, err)
		}
	}
}

// A rejected spec must name the alternatives: the whole point of erroring instead
// of silently disabling is that a typo should not look like a working setting.
func TestParseContextEditRejectsNonsense(t *testing.T) {
	for _, spec := range []string{"yes", "half", "-1", "1e5", "100k"} {
		_, err := ParseContextEdit(spec, 200_000, 0)
		if err == nil {
			t.Errorf("%q was accepted", spec)
			continue
		}
		for _, want := range []string{"auto", "off"} {
			if !contains(err.Error(), want) {
				t.Errorf("%q: error does not offer %q: %v", spec, want, err)
			}
		}
	}
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

// A model switch has to move the threshold with it. The working window is per
// model, so going from a model with a small window to one whose entry configures
// a large working window raises the trigger, and going the other way has to lower
// it — a trigger left above the new window would never be reached.
func TestSetContextEditFollowsAModelSwitch(t *testing.T) {
	small, _ := ParseContextEdit("auto", 128_000, 0)
	a := newWithEvidence(Config{Client: &fakeClient{}, Registry: emptyRegistry(), ContextEdit: small})
	if a.contextEdit.Trigger != 64_000 {
		t.Fatalf("Trigger = %d, want 64000", a.contextEdit.Trigger)
	}

	big, _ := ParseContextEdit("auto", 1_048_576, 272_000)
	a.SetContextEdit(big)
	if a.contextEdit.Trigger != 136_000 {
		t.Errorf("after the switch: Trigger = %d, want 136000", a.contextEdit.Trigger)
	}
}

// The already-cleared set survives a switch. Those results are gone from the prompt
// whatever the new threshold is, and restoring them would flap the prefix and cost a
// cache miss for nothing.
func TestSetContextEditKeepsWhatWasAlreadyCleared(t *testing.T) {
	a := newWithEvidence(Config{Client: &fakeClient{}, Registry: emptyRegistry()})
	a.cleared = map[string]bool{"call-1": true}
	a.SetContextEdit(ContextEditConfig{Trigger: 999_999})
	if !a.cleared["call-1"] {
		t.Error("a model switch un-cleared a result")
	}
}
