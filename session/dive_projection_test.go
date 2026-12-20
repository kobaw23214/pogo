package session

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/yosukeno/pogo/llm"
)

func TestDiveTimingFollowsCurrentBranchWithoutEnteringPrompt(t *testing.T) {
	s := newStore(t, "legacy")
	write := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	send := func(run string, steering bool) {
		m := llm.UserText("same request")
		m.RunID, m.Steering, m.Origin = run, steering, llm.OriginPerson
		write(s.Append(m))
	}
	record := func(run string, ms int64) {
		write(s.AppendStats(Stats{DiveTiming: &DiveTiming{RunID: run, TotalMS: ms,
			Steps: []DiveStep{{Kind: "model", DurationMS: ms, Model: "private-timing-model"}}}}))
	}
	send("first", false)
	send("first", true)
	write(s.Append(llm.Message{Role: llm.RoleAssistant, RunID: "first", Content: []llm.Block{{Type: llm.BlockText, Text: "ok"}}}))
	record("first", 50)
	head := s.Head()
	send("abandoned", false)
	record("abandoned", 100)
	abandoned := s.Head()
	write(s.Fork(head))
	send("retry", false)
	// No assistant reply or usage on the current branch.
	record("retry", 75)
	reopened, err := Open(s.Path())
	write(err)
	check := func(leaf, run string, ms int64) {
		t.Helper()
		entries := reopened.TimedMessages(leaf)
		if len(entries) != 5 || entries[0].DiveTiming != nil || entries[2].DiveTiming != nil || entries[3].DiveTiming != nil {
			t.Fatalf("misplaced timing: %+v", entries)
		}
		first, last := entries[1], entries[4]
		if first.Message.RunID != "first" || first.DiveTiming == nil || first.DiveTiming.TotalMS != 50 ||
			last.Message.RunID != run || last.DiveTiming == nil || last.DiveTiming.RunID != run ||
			last.DiveTiming.TotalMS != ms || len(last.DiveTiming.Steps) != 1 || last.DiveTiming.Steps[0].DurationMS != ms {
			t.Fatalf("cold run projection differs on branch %s", leaf)
		}
		last.DiveTiming.Steps[0].DurationMS = 0
		raw, err := json.Marshal(reopened.Messages(leaf))
		write(err)
		if bytes.Contains(raw, []byte("dive_timing")) || bytes.Contains(raw, []byte("private-timing-model")) {
			t.Fatal("timings entered the prompt")
		}
	}
	check("", "retry", 75)
	check(abandoned, "abandoned", 100)
	check("", "retry", 75)
}
