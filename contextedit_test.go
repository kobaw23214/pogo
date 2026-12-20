package main

import (
	"testing"

	"github.com/yosukeno/pogo/agent"
	"github.com/yosukeno/pogo/config"
)

// These tests iterate the catalogue, which is file-only now (see config.Load):
// a CI machine has no providers.json, so they install their own. The windows span
// small and large model windows, plus an explicitly configured working budget.
func installScalingCatalog(t *testing.T) {
	t.Helper()
	saved := config.Catalog()
	t.Cleanup(func() { config.SetCatalogForTest(saved) })
	config.SetCatalogForTest([]config.Model{
		{ID: "small-window", Provider: "kimi", ContextWindow: 64_000, MaxTokens: 8_192},
		{ID: "mid-window", Provider: "kimi", ContextWindow: 200_000, MaxTokens: 8_192},
		{ID: "wide-window", Provider: "kimi", ContextWindow: 1_000_000, MaxTokens: 32_768},
		{ID: "wide-working", Provider: "kimi", ContextWindow: 1_000_000, WorkingWindow: 272_000, MaxTokens: 32_768},
	})
}

// Both automatic thresholds retain headroom for the provider's own output (on
// kimi, prompt + max_tokens is charged against one limit), the error in an estimate
// that is only part measured, and the growth of the turn that is about to start.
//
// The output half of that is checkable, and it is the assumption a future catalogue
// entry would break — a model with a large output cap and a small window. This test
// lives in the root package because it is the only one that imports both the rule and
// the catalogue; agent deliberately knows nothing about the model list.
func TestAutoThresholdsLeaveRoomForEveryModelsOutput(t *testing.T) {
	installScalingCatalog(t)
	for _, m := range config.Catalog() {
		edit, err := agent.ParseContextEdit("auto", m.ContextWindow, m.WorkingWindow)
		if err != nil {
			t.Errorf("%s: %v", m.ID, err)
			continue
		}
		compact, err := agent.ParseCompactSpec("auto", m.ContextWindow, m.WorkingWindow)
		if err != nil {
			t.Errorf("%s: %v", m.ID, err)
			continue
		}
		for name, threshold := range map[string]int64{"clearing trigger": edit.Trigger, "compaction threshold": compact.Threshold} {
			if threshold <= 0 {
				t.Errorf("%s: the %s resolved to off", m.ID, name)
				continue
			}
			if margin := int64(m.ContextWindow) - threshold; margin <= m.MaxTokens {
				t.Errorf("%s: window %d leaves a margin of %d above the %s, "+
					"which does not clear MaxTokens %d — the reduction would begin only after the "+
					"prompt plus the reply could no longer fit",
					m.ID, m.ContextWindow, margin, name, m.MaxTokens)
			}
		}
		if compact.Threshold <= edit.Trigger {
			t.Errorf("%s: compaction (%d) does not arm above clearing (%d)", m.ID, compact.Threshold, edit.Trigger)
		}
	}
}

// The trigger follows the working window of each entry rather than being one number
// for the whole catalogue: a small model's own window, the full large window,
// and the configured value where the entry gives one.
func TestAutoTriggerFollowsEachModelsWorkingWindow(t *testing.T) {
	installScalingCatalog(t)
	want := map[string]int64{
		"small-window": 32_000,
		"mid-window":   100_000,
		"wide-window":  803_392,
		"wide-working": 136_000,
	}
	seen := map[int64]bool{}
	for _, m := range config.Catalog() {
		cfg, _ := agent.ParseContextEdit("auto", m.ContextWindow, m.WorkingWindow)
		w := int64(agent.WorkingWindow(m.ContextWindow, m.WorkingWindow))
		compact, _ := agent.ParseCompactSpec("auto", m.ContextWindow, m.WorkingWindow)
		if cfg.Trigger < w/2 || compact.Threshold-cfg.Trigger > agent.ClearBandCap {
			t.Errorf("%s: trigger %d below W/2 or more than %d below compaction %d (W=%d)",
				m.ID, cfg.Trigger, agent.ClearBandCap, compact.Threshold, w)
		}
		if cfg.Trigger != want[m.ID] {
			t.Errorf("%s: trigger = %d, want %d", m.ID, cfg.Trigger, want[m.ID])
		}
		seen[cfg.Trigger] = true
	}
	// Four distinct working windows in the catalogue, so four distinct triggers —
	// fewer would mean the per-model part of the rule had been replaced by a constant.
	if len(seen) != 4 {
		t.Errorf("the catalogue resolved to %d distinct triggers (%v), want 4", len(seen), seen)
	}
}
