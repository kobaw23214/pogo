package agent

import (
	"context"
	"testing"
	"time"

	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/tools"
)

// textTurnWithTiming is a final answer that reports how long it took to start.
func textTurnWithTiming(ttfb, ttft time.Duration) llm.Response {
	return llm.Response{
		Message: llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{
			{Type: llm.BlockText, Text: "done"},
		}},
		StopReason: llm.StopEndTurn,
		Timing:     llm.Timing{TTFB: ttfb, TTFT: ttft, Total: ttft * 2},
	}
}

func finalEvent(t *testing.T, events []Event) Event {
	t.Helper()
	last := events[len(events)-1]
	if last.Kind != EventAgentEnd {
		t.Fatalf("last event = %s, want agent_end", last.Kind)
	}
	return last
}

func TestAgentEndCarriesTheAverageFirstTokenLatency(t *testing.T) {
	// Two calls: a tool-calling turn and the answer. The average has to be over
	// model calls, which is not the same as the number of turns once a run ends
	// on a budget or a turn limit.
	toolTurn := toolCalls("noop")
	toolTurn.Timing = llm.Timing{TTFB: 100 * time.Millisecond, TTFT: 1 * time.Second}
	c := &fakeClient{responses: []llm.Response{
		toolTurn,
		textTurnWithTiming(200*time.Millisecond, 3*time.Second),
	}}
	a := newWithEvidence(Config{Client: c, Registry: tools.NewRegistry(&fakeTool{name: "noop"})})

	end := finalEvent(t, drain(a.Run(context.Background(), "go")))

	if end.Timing.Calls != 2 {
		t.Fatalf("Calls = %d, want 2", end.Timing.Calls)
	}
	if want := 2 * time.Second; end.Timing.AvgTTFT != want {
		t.Errorf("AvgTTFT = %v, want %v", end.Timing.AvgTTFT, want)
	}
	if want := 150 * time.Millisecond; end.Timing.AvgTTFB != want {
		t.Errorf("AvgTTFB = %v, want %v", end.Timing.AvgTTFB, want)
	}
	// The worst wait is the one the user remembers, so it must survive the
	// averaging.
	if want := 3 * time.Second; end.Timing.MaxTTFT != want {
		t.Errorf("MaxTTFT = %v, want %v", end.Timing.MaxTTFT, want)
	}
	if want := 4 * time.Second; end.Timing.TotalWait != want {
		t.Errorf("TotalWait = %v, want %v", end.Timing.TotalWait, want)
	}
}

// TestCallsWithNoMeasurementAreNotAveragedInAsZero is why timingAccum counts
// calls itself. A provider that sends no content, or an aborted turn, would
// otherwise halve the reported latency.
func TestCallsWithNoMeasurementAreNotAveragedInAsZero(t *testing.T) {
	unmeasured := toolCalls("noop") // Timing left zero
	c := &fakeClient{responses: []llm.Response{
		unmeasured,
		textTurnWithTiming(50*time.Millisecond, 2*time.Second),
	}}
	a := newWithEvidence(Config{Client: c, Registry: tools.NewRegistry(&fakeTool{name: "noop"})})

	end := finalEvent(t, drain(a.Run(context.Background(), "go")))

	if end.Timing.Calls != 1 {
		t.Fatalf("Calls = %d, want 1: the unmeasured call must be skipped", end.Timing.Calls)
	}
	if want := 2 * time.Second; end.Timing.AvgTTFT != want {
		t.Errorf("AvgTTFT = %v, want %v", end.Timing.AvgTTFT, want)
	}
}

func TestPerCallTimingRidesOnTheMessageEvent(t *testing.T) {
	c := &fakeClient{responses: []llm.Response{
		textTurnWithTiming(80*time.Millisecond, 900*time.Millisecond),
	}}
	a := newWithEvidence(Config{Client: c, Registry: tools.NewRegistry()})

	var seen []llm.Timing
	for _, e := range drain(a.Run(context.Background(), "go")) {
		if e.Kind == EventMessage {
			seen = append(seen, e.CallTiming)
		}
	}
	if len(seen) != 1 {
		t.Fatalf("message events = %d, want 1", len(seen))
	}
	if want := 900 * time.Millisecond; seen[0].TTFT != want {
		t.Errorf("TTFT = %v, want %v (the call's own number, not an average)", seen[0].TTFT, want)
	}
}

// TestTimingSummaryIsEmptyBeforeAnyCall keeps the renderer from printing
// "ttft n/a" on a run that failed before it reached the model.
func TestTimingSummaryIsEmptyBeforeAnyCall(t *testing.T) {
	a := newWithEvidence(Config{Client: &fakeClient{}, Registry: tools.NewRegistry()})
	if got := a.Timing(); got.Calls != 0 || got.AvgTTFT != 0 {
		t.Errorf("Timing() = %+v, want the zero value", got)
	}
}

// TestTimingAccumulatesAcrossRuns matches Usage: in a REPL the average should
// cover the session, because "is this model slow today" is a session question.
func TestTimingAccumulatesAcrossRuns(t *testing.T) {
	c := &fakeClient{responses: []llm.Response{
		textTurnWithTiming(10*time.Millisecond, 1*time.Second),
		textTurnWithTiming(10*time.Millisecond, 3*time.Second),
	}}
	a := newWithEvidence(Config{Client: c, Registry: tools.NewRegistry()})

	drain(a.Run(context.Background(), "first"))
	drain(a.Run(context.Background(), "second"))

	got := a.Timing()
	if got.Calls != 2 {
		t.Fatalf("Calls = %d, want 2 across both runs", got.Calls)
	}
	if want := 2 * time.Second; got.AvgTTFT != want {
		t.Errorf("AvgTTFT = %v, want %v", got.AvgTTFT, want)
	}
}

// TestEachAssistantMessageCarriesItsOwnCall is what lets a slow turn be
// explained from the transcript: the message a call produced keeps that call's
// first-token wait, total time and usage, and so does the event built from it.
func TestEachAssistantMessageCarriesItsOwnCall(t *testing.T) {
	toolTurn := toolCalls("noop")
	toolTurn.Timing = llm.Timing{TTFB: 100 * time.Millisecond, TTFT: time.Second, Total: 1500 * time.Millisecond}
	toolTurn.Usage = llm.Usage{Input: 12000, Output: 40, CacheRead: 11000}
	answer := textTurnWithTiming(200*time.Millisecond, 3*time.Second)
	answer.Timing.FirstText = 3500 * time.Millisecond
	answer.Timing.LastContent = 5600 * time.Millisecond
	c := &fakeClient{responses: []llm.Response{toolTurn, answer}}
	a := newWithEvidence(Config{Client: c, Registry: tools.NewRegistry(&fakeTool{name: "noop"})})

	events := drain(a.Run(context.Background(), "go"))

	var calls []*llm.CallStats
	for _, e := range events {
		if e.Kind == EventMessage {
			calls = append(calls, e.Message.Call)
		}
	}
	if len(calls) != 2 || calls[0] == nil || calls[1] == nil {
		t.Fatalf("calls on message events = %v, want two records", calls)
	}
	if got := *calls[0]; got.TTFBMS != 100 || got.TTFTMS != 1000 || got.TotalMS != 1500 || got.FirstTextMS != 0 ||
		got.Usage != toolTurn.Usage || got.Model != c.Model() {
		t.Errorf("tool turn call = %+v", got)
	}
	if got := *calls[1]; got.TTFTMS != 3000 || got.FirstTextMS != 3500 || got.LastContentMS != 5600 || got.TotalMS != 6000 {
		t.Errorf("answer call = %+v", got)
	}
	// The history holds the same records, so the transcript does too.
	var kept int
	for _, m := range a.Messages() {
		if m.Role == llm.RoleAssistant && m.Call != nil {
			kept++
		}
	}
	if kept != 2 {
		t.Errorf("assistant messages with a call record in history = %d, want 2", kept)
	}
}

// A call that measured nothing and reported no usage leaves no record, so a
// scripted or aborted call does not write an empty object into the transcript.
func TestAnUnmeasuredCallLeavesNoRecord(t *testing.T) {
	c := &fakeClient{responses: []llm.Response{final("done")}}
	a := newWithEvidence(Config{Client: c, Registry: tools.NewRegistry()})

	drain(a.Run(context.Background(), "go"))

	for _, m := range a.Messages() {
		if m.Call != nil {
			t.Fatalf("message carries a call record with nothing measured: %+v", *m.Call)
		}
	}
}
