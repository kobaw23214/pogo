package main

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

// compactionStats is what a conversation's event feed said about compaction
// during a run: how often the context was replaced by a summary, and how.
//
// A workload about a long conversation is only about compaction if compaction
// happened. Nothing else in a report says whether it did — a run under the
// wrong thresholds reads exactly like one under the right ones, a little
// better — so the feed's compact_end events are counted, the report carries
// the counts, and a workload can require them (the compactions check).
type compactionStats struct {
	// Auto is the compactions the threshold started that replaced the
	// context; Idle is how many of those ran in the gap after a run rather
	// than at the top of the next one. Manual is the ones a person asked for
	// (the harness never does).
	Auto   int `json:"auto"`
	Idle   int `json:"idle"`
	Manual int `json:"manual,omitempty"`
	// Declined is the attempts that replaced nothing, and Reasons says why,
	// by the server's identifiers (nothing_to_compact, not_smaller, …).
	Declined int            `json:"declined,omitempty"`
	Reasons  map[string]int `json:"reasons,omitempty"`
}

// note folds one compact_end event into the counts.
func (s *compactionStats) note(data []byte) {
	var e struct {
		Compact *struct {
			Auto   bool   `json:"auto"`
			Idle   bool   `json:"idle"`
			OK     bool   `json:"ok"`
			Reason string `json:"reason"`
		} `json:"compact"`
	}
	if json.Unmarshal(data, &e) != nil || e.Compact == nil {
		return
	}
	c := e.Compact
	switch {
	case !c.OK:
		s.Declined++
		reason := c.Reason
		if reason == "" {
			reason = "unknown"
		}
		if s.Reasons == nil {
			s.Reasons = map[string]int{}
		}
		s.Reasons[reason]++
	case !c.Auto:
		s.Manual++
	default:
		s.Auto++
		if c.Idle {
			s.Idle++
		}
	}
}

func (s compactionStats) any() bool { return s.Auto+s.Manual+s.Declined > 0 }

func (s compactionStats) clone() compactionStats {
	out := s
	if s.Reasons != nil {
		out.Reasons = make(map[string]int, len(s.Reasons))
		for k, v := range s.Reasons {
			out.Reasons[k] = v
		}
	}
	return out
}

// atLeast is the compactions check: the threshold compacted the conversation
// at least n times.
func (s compactionStats) atLeast(n int) (bool, string) {
	if s.Auto >= n {
		return true, ""
	}
	why := fmt.Sprintf("%d automatic compaction(s) so far, want at least %d", s.Auto, n)
	if s.Declined > 0 {
		why += fmt.Sprintf("; %d attempt(s) replaced nothing (%s)", s.Declined, reasonCounts(s.Reasons))
	}
	if s.Auto == 0 && s.Declined == 0 {
		why += "; the server never tried — check the threshold it runs with (the workload's server_args, -server-arg, working_window)"
	}
	return false, why
}

// reasonCounts renders reasons as "not_smaller ×2, timeout ×1", in a fixed order.
func reasonCounts(reasons map[string]int) string {
	names := make([]string, 0, len(reasons))
	for name := range reasons {
		names = append(names, name)
	}
	sort.Strings(names)
	parts := make([]string, 0, len(names))
	for _, name := range names {
		parts = append(parts, fmt.Sprintf("%s ×%d", name, reasons[name]))
	}
	return strings.Join(parts, ", ")
}
