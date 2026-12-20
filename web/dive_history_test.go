package web

import (
	"encoding/json"
	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/session"
	"os"
	"testing"
	"time"
)

func TestDiveHistoryMatchesOnlyUncoveredLedgerTime(t *testing.T) {
	base := time.Date(2026, 12, 18, 17, 39, 7, 0, time.Local).UnixMilli()
	tool := func(id, action string) llm.Block {
		return llm.Block{Type: llm.BlockToolUse, Name: "computer", ID: id, Input: json.RawMessage(`{"action":"` + action + `"}`)}
	}
	messages := []Message{
		{Role: "user", TS: base, RunID: "turn"},
		{Role: "assistant", TS: base + 500, Content: []llm.Block{tool("cu_1", "observe")}},
		{Role: "assistant", TS: base + 2000, Content: []llm.Block{tool("cu_2", "act")}, Call: &llm.CallStats{TotalMS: 1300, Model: "vision", TTFTMS: 600}},
		{Role: "assistant", TS: base + 11400, Content: []llm.Block{tool("cu_3", "observe")}},
		{Role: "assistant", TS: base + 12800, Call: &llm.CallStats{Model: "vision", TotalMS: 1390}},
	}
	results := map[string]ToolResult{"cu_1": {DurationMS: 490}, "cu_2": {DurationMS: 199}, "cu_3": {DurationMS: 680}}
	d := legacyDive(messages, results)
	if d == nil || !d.Legacy || len(d.Steps) != 5 || d.TotalMS != 12800 || d.Steps[1].CallID != "cu_2" || d.Steps[1].TTFTMS != 600 || d.Steps[2].DurationMS != 199 {
		t.Fatalf("%+v", d)
	}
	b := &usageBook{dir: t.TempDir()}
	day := time.UnixMilli(base).Format(usageDayLayout)
	f, err := os.Create(usageCallsPath(b.dir, day))
	if err != nil {
		t.Fatal(err)
	}
	rec := usageRecord{At: base + 10705, MS: 8705, Session: "s", Account: "me", Model: "vision", Agent: "a", Calls: 1}
	enc := json.NewEncoder(f)
	for _, change := range []func(*usageRecord){
		func(r *usageRecord) { r.Account = "other" }, func(r *usageRecord) { r.Agent = "b" }, func(r *usageRecord) { r.Session = "t" }, func(r *usageRecord) { r.Kind = "aside" }, func(r *usageRecord) { r.Child = true }, func(r *usageRecord) { r.Model = "different" }, func(r *usageRecord) { r.At = base + 1700 }, func(r *usageRecord) { r.MS = 9999 },
	} {
		other := rec
		change(&other)
		other.Output = 700
		if err := enc.Encode(other); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 2; i++ {
		if err := enc.Encode(rec); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	b.fillDiveGaps(usageWho{Session: "s", Account: "me", Agent: "a"}, diveGaps(d, base))
	if len(d.Steps) != 6 || d.Steps[3].Status != "unattributed" || d.Steps[3].DurationMS != 8705 || d.Steps[3].UsageReported || d.Steps[3].TTFTMS != 0 {
		t.Fatal(d)
	}
	messages[0].DiveTiming = d
	if legacyDive(messages, results) != nil {
		t.Fatal("persisted timing overridden")
	}
	messages[0].DiveTiming = nil
	messages[2].Content[0].Name = "read"
	if legacyDive(messages, results) != nil {
		t.Fatal("mixed tools included")
	}
}

func TestDiveRecorderPauseAndLimit(t *testing.T) {
	base := time.Now()
	r := diveRecorder{start: base, pause: base.Add(time.Second)}
	r.endPause(base.Add(7 * time.Second))
	r.endPause(base.Add(9 * time.Second))
	if len(r.steps) != 1 || r.steps[0].Kind != "pause" || r.steps[0].DurationMS != 6000 {
		t.Fatal(r.steps)
	}
	for i := 0; i < 500; i++ {
		r.record(base, base.Add(time.Second), session.DiveStep{Kind: "act"})
	}
	if len(r.steps) != 384 || !r.partial {
		t.Fatal("unbounded timing")
	}
}
