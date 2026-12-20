package web

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/yosukeno/pogo/agent"
	"github.com/yosukeno/pogo/llm"
)

// An experiment named for the server reaches every session's agent. Here it is
// the trial form of the summarising call: the compaction's closing event says
// which form produced the summary, which it never mentions by default.
func TestExperimentsReachASessionsAgent(t *testing.T) {
	summary := func(int) (llm.Response, error) { return textTurn("SUMMARY: what was done so far"), nil }

	_, on := compactableSession(t, summary, func(c *Config) { c.Experiments = agent.Experiments{SummaryPrefix: true} })
	_, live, cancel := on.Hub().Subscribe(on.Hub().Snapshot().Seq)
	defer cancel()
	res, err := on.Compact(context.Background())
	if err != nil || res.SummaryForm != agent.SummaryPrefix {
		t.Fatalf("compaction with the experiment on: form %q, %v", res.SummaryForm, err)
	}
	_, frames := collectUntil(t, live, EvCompactEnd)
	end := frames[EvCompactEnd].Compact
	if end == nil || !end.OK || end.SummaryForm != agent.SummaryPrefix {
		t.Fatalf("compact_end = %+v, want it to name the trial form", end)
	}
	if raw, _ := json.Marshal(frames[EvCompactEnd]); !strings.Contains(string(raw), `"summary_form":"prefix"`) {
		t.Errorf("the closing frame does not carry the form:\n%s", raw)
	}

	_, off := compactableSession(t, summary)
	_, live, cancelOff := off.Hub().Subscribe(off.Hub().Snapshot().Seq)
	defer cancelOff()
	if res, err := off.Compact(context.Background()); err != nil || res.SummaryForm != agent.SummaryTranscript {
		t.Fatalf("compaction by default: form %q, %v", res.SummaryForm, err)
	}
	_, frames = collectUntil(t, live, EvCompactEnd)
	if raw, _ := json.Marshal(frames[EvCompactEnd]); strings.Contains(string(raw), "summary_form") || strings.Contains(string(raw), "discarded_replies") {
		t.Errorf("the default closing frame mentions the trial:\n%s", raw)
	}
}
