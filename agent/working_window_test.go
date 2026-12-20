package agent

import (
	"fmt"
	"testing"
)

// W uses the full model window unless explicitly lowered, and falls back only
// when neither is declared. An unknown model still has a positive budget.
func TestWorkingWindow(t *testing.T) {
	for _, c := range []struct {
		name              string
		model, configured int
		want              int
	}{
		{"nothing declared anywhere", 0, 0, FallbackWorkingWindow},
		{"a 1M model uses its full window", 1_048_576, 0, 1_048_576},
		{"a smaller model uses its full window", 128_000, 0, 128_000},
		{"a model exactly at the fallback", FallbackWorkingWindow, 0, FallbackWorkingWindow},
		{"configured below the model", 1_048_576, 128_000, 128_000},
		{"configured above the default, below the model", 1_048_576, 272_000, 272_000},
		{"configured above the model", 128_000, 272_000, 128_000},
		{"configured, model undeclared", 0, 64_000, 64_000},
		{"a negative configuration reads as undeclared", 262_144, -1, 262_144},
		{"a negative model window reads as undeclared", -1, 0, FallbackWorkingWindow},
	} {
		if got := WorkingWindow(c.model, c.configured); got != c.want {
			t.Errorf("%s: WorkingWindow(%d, %d) = %d, want %d", c.name, c.model, c.configured, got, c.want)
		}
	}
}

// Pin all specified (L, configured) pairs, including integer truncation and
// unknown models. Both parsers must agree on the same automatic compaction point.
func TestWorkingWindowAutoThresholds(t *testing.T) {
	for _, c := range []struct {
		model, configured, window int
		clear, compact            int64
	}{
		{1_048_576, 0, 1_048_576, 851_968, 983_040},
		{1_000_000, 0, 1_000_000, 803_392, 934_464},
		{262_144, 0, 262_144, 131_072, 235_929},
		{200_000, 0, 200_000, 100_000, 180_000},
		{128_000, 0, 128_000, 64_000, 111_616},
		{64_000, 0, 64_000, 32_000, 47_616},
		{1_048_576, 272_000, 272_000, 136_000, 244_800},
		{1_048_576, 128_000, 128_000, 64_000, 115_200},
		{0, 0, 200_000, 100_000, 180_000},
		{0, 64_000, 64_000, 32_000, 47_616},
	} {
		t.Run(fmt.Sprintf("L=%d/configured=%d", c.model, c.configured), func(t *testing.T) {
			if got := WorkingWindow(c.model, c.configured); got != c.window {
				t.Errorf("W = %d, want %d", got, c.window)
			}
			edit, err := ParseContextEdit("auto", c.model, c.configured)
			if err != nil || edit.Trigger != c.clear {
				t.Errorf("clearing = %+v, %v; want %d", edit, err, c.clear)
			}
			compact, err := ParseCompactSpec("auto", c.model, c.configured)
			if err != nil || compact.Threshold != c.compact {
				t.Errorf("compaction = %+v, %v; want %d", compact, err, c.compact)
			}
		})
	}
}

// Small models and the existing 64K/128K/200K/272K configured budgets retain
// their old behavior. Larger configured budgets follow the bounded bands too.
func TestWorkingWindowSmallAndConfiguredBudgetsMatchLegacy(t *testing.T) {
	legacy := func(model, configured int) (int, int64, int64) {
		w := configured
		if w <= 0 {
			w = 200_000
		}
		if model > 0 && model < w {
			w = model
		}
		limit := int64(model)
		if limit <= 0 {
			limit = int64(w)
		}
		c := max(int64(0), min(int64(w)*9/10, limit-max(int64(16_384), limit/20)))
		return w, int64(w) / 2, c
	}
	for _, model := range []int{0, 16_385, 20_000, 32_768, 32_770, 64_000, 128_000, 163_840, 200_000, 262_144, 655_360, 1_000_000, 1_048_576} {
		for _, configured := range []int{0, 16_385, 64_000, 128_000, 200_000, 272_000} {
			if model > 200_000 && configured == 0 {
				continue // Unconfigured large models now use their full window.
			}
			w, clear, compact := legacy(model, configured)
			edit, editErr := ParseContextEdit("auto", model, configured)
			cfg, compactErr := ParseCompactSpec("auto", model, configured)
			if got := WorkingWindow(model, configured); got != w || edit.Trigger != clear || cfg.Threshold != compact || editErr != nil || compactErr != nil {
				t.Errorf("L=%d configured=%d: W/T/C=%d/%d/%d (%v, %v), legacy=%d/%d/%d", model, configured, got, edit.Trigger, cfg.Threshold, editErr, compactErr, w, clear, compact)
			}
		}
	}
}
