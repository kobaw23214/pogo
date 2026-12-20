package agent

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/tools"
)

// cutoffRun drives the loop against protocolEndpoint. It returns the events, how
// often the tool really ran, every request body the endpoint saw, and the backoff
// waits the loop asked for (recorded instead of slept).
func cutoffRun(t *testing.T, frames []protocolFrame) ([]Event, int32, []map[string]any, []int) {
	t.Helper()
	var waits []int
	prev := cutoffBackoff
	cutoffBackoff = func(n int) time.Duration { waits = append(waits, n); return 0 }
	t.Cleanup(func() { cutoffBackoff = prev })

	var (
		executed atomic.Int32
		mu       sync.Mutex
		requests []map[string]any
	)
	srv := protocolEndpoint(t, frames, func(_ int, body map[string]any) {
		mu.Lock()
		defer mu.Unlock()
		requests = append(requests, body)
	})
	a := newWithEvidence(Config{Client: llm.New(llm.Options{BaseURL: srv.URL, MaxRetries: -1}),
		Registry: tools.NewRegistry(protocolMCP(t, &executed)), Gate: &fakeGate{decide: func(GateRequest) GateDecision { return Allow }},
		MaxTurns: 10})
	events := drain(a.Run(context.Background(), "overview"))
	mu.Lock()
	defer mu.Unlock()
	return events, executed.Load(), requests, waits
}

// checkDiscarded asserts that a cut-off reply was recorded without its effects and
// that the model was asked again with the notice and none of the reply.
func checkDiscarded(t *testing.T, events []Event, requests []map[string]any, notice, dropped string) {
	t.Helper()
	steers := eventsOf(events, EventSteer)
	if len(steers) != 1 || steers[0].Text != notice {
		t.Fatalf("steers = %+v", steers)
	}
	first := eventsOf(events, EventMessage)[0].Message
	if len(first.Content) != 1 || first.Content[0].Type != llm.BlockThinking || len(first.ToolCalls()) != 0 {
		t.Fatalf("recorded cut-off reply = %+v", first.Content)
	}
	if len(requests) != 2 {
		t.Fatalf("requests = %d", len(requests))
	}
	messages, _ := requests[1]["messages"].([]any)
	last, _ := messages[len(messages)-1].(map[string]any)
	if last["role"] != "user" || last["content"] != notice {
		t.Fatalf("last message of the retry = %+v", last)
	}
	for _, m := range messages {
		msg, _ := m.(map[string]any)
		if content, _ := msg["content"].(string); strings.Contains(content, dropped) || msg["tool_calls"] != nil {
			t.Fatalf("the discarded reply reached the provider: %+v", msg)
		}
	}
}

// The glm-5.3-flash failure on Terminal-Bench's polyglot-c-py: the provider cut a
// reply off with finish_reason "repeat", and the whole run used to end there as a
// transport error.
func TestRepetitionCutoffIsDiscardedAndRetried(t *testing.T) {
	events, executed, requests, waits := cutoffRun(t, []protocolFrame{
		{text: "loop loop loop", native: true, reason: "repeat"},
		{text: "done"},
	})
	if end := endOf(t, events); end.EndReason != EndCompleted || end.Err != nil {
		t.Fatalf("end = %+v", end)
	}
	if executed != 0 {
		t.Fatalf("a tool call from a cut-off reply ran %d times", executed)
	}
	if len(waits) != 0 {
		t.Fatalf("a repetition is not a failing provider, yet the loop backed off: %v", waits)
	}
	checkDiscarded(t, events, requests, cutoffs[llm.StopRepetition].notice, "loop loop")
}

// Zhipu's documented "network_error": the inference failed after the reply had
// started to stream. Before any output the client replays it itself (see llm's
// TestProviderErrorBeforeOutputIsReplayed); here output had been shown.
func TestProviderErrorMidReplyIsDiscardedAndRetried(t *testing.T) {
	events, executed, requests, waits := cutoffRun(t, []protocolFrame{
		{text: "half an answer", native: true, reason: "network_error"},
		{text: "done"},
	})
	if end := endOf(t, events); end.EndReason != EndCompleted || end.Err != nil || executed != 0 {
		t.Fatalf("end=%+v executed=%d", end, executed)
	}
	if len(waits) != 1 || waits[0] != 1 {
		t.Fatalf("backoff before asking a failing provider again: %v", waits)
	}
	checkDiscarded(t, events, requests, cutoffs[llm.StopProviderError].notice, "half an answer")
}

func TestCutoffsInARowEndTheRun(t *testing.T) {
	repeat := protocolFrame{text: "again", reason: "repeat"}
	failed := protocolFrame{text: "partial", reason: "network_error"}
	for _, tc := range []struct {
		name   string
		frames []protocolFrame
		stop   llm.StopReason
		end    EndReason
		then   Disposition
		waits  int
	}{
		{"repetition", []protocolFrame{repeat, repeat, repeat}, llm.StopRepetition, EndStagnation, DispositionIntervene, 0},
		{"provider errors", []protocolFrame{failed, failed, failed}, llm.StopProviderError, EndTransportError, DispositionHalt, 2},
		// One bound for both kinds, so alternating cannot go on for ever; the last
		// cut-off decides how the run is reported.
		{"mixed", []protocolFrame{failed, repeat, failed}, llm.StopProviderError, EndTransportError, DispositionHalt, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			events, executed, requests, waits := cutoffRun(t, tc.frames)
			end := endOf(t, events)
			if end.EndReason != tc.end || end.StopReason != tc.stop || end.EndReason.Disposition() != tc.then ||
				end.Err == nil || !strings.Contains(end.Err.Error(), "3 replies in a row") {
				t.Fatalf("end = %+v", end)
			}
			if len(requests) != maxCutoffRetries+1 || executed != 0 || len(eventsOf(events, EventSteer)) != maxCutoffRetries || len(waits) != tc.waits {
				t.Fatalf("requests=%d executed=%d steers=%d waits=%v", len(requests), executed, len(eventsOf(events, EventSteer)), waits)
			}
		})
	}
}

// Only cut-offs in a row count: a reply that ends normally resets the count, so
// two unrelated incidents in a long run do not add up to a stuck one.
func TestCutoffCountResetsAfterANormalReply(t *testing.T) {
	repeat := protocolFrame{text: "again", reason: "repeat"}
	failed := protocolFrame{text: "partial", reason: "network_error"}
	events, executed, _, _ := cutoffRun(t, []protocolFrame{
		repeat, failed, {native: true, reason: "tool_calls"}, failed, repeat, {text: "done"},
	})
	if end := endOf(t, events); end.EndReason != EndCompleted || executed != 1 {
		t.Fatalf("end=%+v executed=%d", end, executed)
	}
}

func TestCancelDuringCutoffBackoffAborts(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	prev := cutoffBackoff
	cutoffBackoff = func(int) time.Duration { cancel(); return time.Minute }
	t.Cleanup(func() { cutoffBackoff = prev })
	var executed atomic.Int32
	srv := protocolEndpoint(t, []protocolFrame{{text: "partial", reason: "network_error"}}, nil)
	a := newWithEvidence(Config{Client: llm.New(llm.Options{BaseURL: srv.URL, MaxRetries: -1}),
		Registry: tools.NewRegistry(protocolMCP(t, &executed)), MaxTurns: 10})
	started := time.Now()
	end := endOf(t, drain(a.Run(ctx, "overview")))
	if end.EndReason != EndAborted || time.Since(started) > 10*time.Second {
		t.Fatalf("end=%+v after %s", end, time.Since(started))
	}
}

func TestEndReasonForCutoffsIsNeverCompleted(t *testing.T) {
	if got := endReasonForStop(llm.StopRepetition); got != EndStagnation {
		t.Fatalf("endReasonForStop(repetition) = %s", got)
	}
	if got := endReasonForStop(llm.StopProviderError); got != EndTransportError {
		t.Fatalf("endReasonForStop(provider_error) = %s", got)
	}
}
