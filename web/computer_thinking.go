package web

import (
	"maps"
	"slices"

	"github.com/yosukeno/pogo/config"
)

// One explicit desktop task may require a non-thinking request. This is
// a closed set of wire formats, never user-supplied extra request fields.
// Do not override provider policy or silently fall back to thinking.
func disableVisionThinking(cfg config.Resolved, via string) (config.Resolved, bool) {
	var off any
	switch via {
	case "enable_thinking":
		off = false
	case "thinking":
		off = map[string]any{"type": "disabled"}
	default:
		return config.Resolved{}, false
	}
	if explicitVisionReasoning(cfg) {
		disabled := false
		switch v := cfg.ExtraBody[via].(type) {
		case bool:
			disabled = via == "enable_thinking" && !v
		case map[string]any:
			disabled = via == "thinking" && v["type"] == "disabled"
		}
		for _, key := range []string{"thinking", "enable_thinking", "reasoning_effort", "reasoning", "thinking_budget"} {
			if _, present := cfg.ExtraBody[key]; present && key != via {
				return config.Resolved{}, false
			}
		}
		if !disabled {
			return config.Resolved{}, false
		}
	}
	cfg.ExtraBody = maps.Clone(cfg.ExtraBody)
	if cfg.ExtraBody == nil {
		cfg.ExtraBody = make(map[string]any)
	}
	if _, present := cfg.ExtraBody[via]; !present {
		cfg.ExtraBody[via] = off
	}
	cfg.OptionalBody = slices.DeleteFunc(slices.Clone(cfg.OptionalBody), func(k string) bool { return k == via })
	return cfg, true
}
