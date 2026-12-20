package agent

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/tools"
)

// capturePanics collects what the guards report for the length of a test,
// instead of letting it reach standard error.
func capturePanics(t *testing.T) func() []PanicReport {
	t.Helper()
	var mu sync.Mutex
	var got []PanicReport
	restore := SetPanicReporter(func(r PanicReport) {
		mu.Lock()
		got = append(got, r)
		mu.Unlock()
	})
	t.Cleanup(restore)
	return func() []PanicReport {
		mu.Lock()
		defer mu.Unlock()
		return append([]PanicReport(nil), got...)
	}
}

// lastToolResults is the tool results of the conversation's last results message.
func lastToolResults(msgs []llm.Message) []llm.Block {
	var results []llm.Block
	for _, m := range msgs {
		if m.Role == llm.RoleUser && len(m.Content) > 0 && m.Content[0].Type == llm.BlockToolResult {
			results = m.Content
		}
	}
	return results
}

// everyCallAnswered reports the first tool call in a conversation that is not
// followed by its result: the shape a provider refuses, and so the one a
// conversation must never be left in.
func everyCallAnswered(msgs []llm.Message) (missing string, ok bool) {
	for i, m := range msgs {
		calls := m.ToolCalls()
		if m.Role != llm.RoleAssistant || len(calls) == 0 {
			continue
		}
		answered := map[string]bool{}
		if i+1 < len(msgs) {
			for _, b := range msgs[i+1].Content {
				if b.Type == llm.BlockToolResult {
					answered[b.ToolUseID] = true
				}
			}
		}
		for _, c := range calls {
			if !answered[c.ID] {
				return c.ID, false
			}
		}
	}
	return "", true
}

// noTable is the table a tool forgot to make. It is a function so that the
// write below is the runtime's to catch and not the nilness check's: the
// point of nilMapWrite is a panic nobody saw coming.
func noTable() map[string]int { return nil }

func nilMapWrite(context.Context, json.RawMessage) (tools.Result, error) {
	noTable()["x"] = 1 // an ordinary programming error
	return tools.Result{}, nil
}

// A tool with a bug in it is one failed call, not the end of the process: the
// model is told the call failed and the run goes on. This is the test that used
// to end the test binary itself.
func TestAPanickingToolIsAFailedCallAndTheRunGoesOn(t *testing.T) {
	reports := capturePanics(t)
	boom := &fakeTool{name: "boom", run: func(context.Context, json.RawMessage) (tools.Result, error) {
		panic("secret-detail-from-inside-the-tool")
	}}
	c := &fakeClient{responses: []llm.Response{toolCalls("boom")}}
	a := newWithEvidence(Config{Client: c, Registry: tools.NewRegistry(boom)})

	events := drain(a.Run(context.Background(), "go"))

	end := events[len(events)-1]
	if end.Kind != EventAgentEnd || end.EndReason != EndCompleted {
		t.Fatalf("the run ended %q (%v), want completed: one failed call is not the end of a run", end.EndReason, end.Err)
	}
	results := lastToolResults(a.Messages())
	if len(results) != 1 || !results[0].IsError {
		t.Fatalf("the call's result = %+v, want one error result", results)
	}
	if !strings.Contains(results[0].Text, "internal error") || !strings.Contains(results[0].Text, `"boom"`) {
		t.Errorf("the model is told %q, want it to name the tool and say the failure was internal", results[0].Text)
	}
	// What the panic said is for the host's log. A panic value can quote
	// whatever the code was holding, and the model's context is not the place
	// for it.
	if strings.Contains(results[0].Text, "secret-detail") {
		t.Errorf("the panic's own words reached the model: %q", results[0].Text)
	}
	// The model was asked again with the failure in front of it.
	if c.callCount() != 2 {
		t.Fatalf("the model was called %d times, want 2: once for the call, once with its result", c.callCount())
	}
	if got := lastToolResults(c.lastSeen()); len(got) != 1 || !got[0].IsError {
		t.Errorf("the second request carried %+v, want the failed result", got)
	}
	got := reports()
	if len(got) != 1 {
		t.Fatalf("%d panics reported, want 1", len(got))
	}
	if got[0].Where != "tool boom" || got[0].Value != "secret-detail-from-inside-the-tool" || len(got[0].Stack) == 0 {
		t.Errorf("the report = where %q value %v stack %d bytes, want the tool named, the value kept and a stack", got[0].Where, got[0].Value, len(got[0].Stack))
	}
	// The interface is told the call ended, as for any other failure.
	var ended bool
	for _, e := range events {
		if e.Kind == EventToolEnd && e.ToolName == "boom" {
			ended = e.IsError
		}
	}
	if !ended {
		t.Error("no failed tool_end event for the call: its card would stay running")
	}
}

// A runtime panic, not one a tool raised on purpose, on a goroutine of a
// parallel batch: its siblings finish and keep their places.
func TestAPanickingToolDoesNotTakeItsSiblingsDown(t *testing.T) {
	capturePanics(t)
	boom := &fakeTool{name: "boom", run: nilMapWrite}
	slow := &fakeTool{name: "slow", run: func(ctx context.Context, _ json.RawMessage) (tools.Result, error) {
		select {
		case <-time.After(30 * time.Millisecond):
			return tools.Result{Text: "finished"}, nil
		case <-ctx.Done():
			return tools.Result{}, ctx.Err()
		}
	}}
	c := &fakeClient{responses: []llm.Response{toolCalls("slow", "boom", "slow")}}
	a := newWithEvidence(Config{Client: c, Registry: tools.NewRegistry(boom, slow)})

	drain(a.Run(context.Background(), "go"))

	results := lastToolResults(a.Messages())
	if len(results) != 3 {
		t.Fatalf("got %d results, want 3: every tool_use needs a pair", len(results))
	}
	for i, want := range []string{"call0", "call1", "call2"} {
		if results[i].ToolUseID != want {
			t.Errorf("result[%d] answers %q, want %q: results keep the order of their calls", i, results[i].ToolUseID, want)
		}
	}
	if !results[1].IsError || !strings.Contains(results[1].Text, "internal error") {
		t.Errorf("result[1] = %+v, want the internal failure", results[1])
	}
	for _, i := range []int{0, 2} {
		if results[i].IsError || results[i].Text != "finished" {
			t.Errorf("result[%d] = %q (error %v), want the sibling's own result", i, results[i].Text, results[i].IsError)
		}
	}
}

// A tool that panics every time is a failing tool like any other: the stop-loss
// for one tool failing call after call ends the run, and nothing spins.
func TestAToolThatAlwaysPanicsMeetsTheFailureLimit(t *testing.T) {
	capturePanics(t)
	boom := &fakeTool{name: "boom", run: nilMapWrite}
	var responses []llm.Response
	for i := 0; i < 20; i++ {
		responses = append(responses, toolCalls("boom"))
	}
	c := &fakeClient{responses: responses}
	a := newWithEvidence(Config{Client: c, Registry: tools.NewRegistry(boom), ToolFailureLimit: 2})

	events := drain(a.Run(context.Background(), "go"))

	end := events[len(events)-1]
	if end.EndReason != EndStagnation {
		t.Fatalf("the run ended %q after %d calls, want the tool-failure stop-loss", end.EndReason, c.callCount())
	}
}

// A panic on the run's own goroutine, outside any tool: here in the gate, after
// the model's calls are in the conversation and before any has a result. The
// run ends under its own reason, the calls are answered so the conversation can
// go on, and the agent takes the next run.
func TestAPanicInTheGateEndsTheRunWithEveryCallAnswered(t *testing.T) {
	reports := capturePanics(t)
	tool := &fakeTool{name: "edit"}
	gate := &fakeGate{decide: func(GateRequest) GateDecision { panic("the policy tripped") }}
	c := &fakeClient{responses: []llm.Response{toolCalls("edit", "edit")}}
	a := newWithEvidence(Config{Client: c, Registry: tools.NewRegistry(tool), Gate: gate})

	events := drain(a.Run(context.Background(), "go"))

	end := events[len(events)-1]
	if end.Kind != EventAgentEnd || end.EndReason != EndInternalError || end.Err == nil {
		t.Fatalf("the run ended %q (%v), want internal_error with an error", end.EndReason, end.Err)
	}
	if strings.Contains(end.Err.Error(), "the policy tripped") {
		t.Errorf("the panic's own words are in what the interface shows: %v", end.Err)
	}
	if len(tool.callArgs()) != 0 {
		t.Errorf("the tool ran %d times: nothing may run after the gate failed", len(tool.callArgs()))
	}
	if id, ok := everyCallAnswered(a.Messages()); !ok {
		t.Fatalf("call %q was left without a result: the next request would be refused", id)
	}
	results := lastToolResults(a.Messages())
	if len(results) != 2 {
		t.Fatalf("%d results, want one for each of the 2 calls", len(results))
	}
	for i, r := range results {
		if !r.IsError || !strings.Contains(r.Text, "internal error") || !strings.Contains(r.Text, "not known") {
			t.Errorf("result[%d] = %+v, want an error that says what is not known", i, r)
		}
	}
	if got := reports(); len(got) != 1 || got[0].Value != "the policy tripped" {
		t.Errorf("reports = %+v, want the one panic with its value", got)
	}
	if a.Steer("are you there") {
		t.Error("the ended run still accepts steering")
	}

	// The same agent, the next message: the history it sends is one a provider
	// accepts, and the run completes.
	gate.decide = nil
	next := drain(a.Run(context.Background(), "go on"))
	if got := next[len(next)-1]; got.EndReason != EndCompleted {
		t.Fatalf("the next run ended %q (%v), want completed", got.EndReason, got.Err)
	}
	if id, ok := everyCallAnswered(c.lastSeen()); !ok {
		t.Errorf("the next request left call %q unanswered", id)
	}
}

// The same, for what is written to disk as the run goes: the call and the
// results the guard gave it are saved together, and the incremental saving
// does not give up.
func TestAPanicOnTheRunGoroutineLeavesATranscriptThatPairs(t *testing.T) {
	capturePanics(t)
	gate := &fakeGate{decide: func(GateRequest) GateDecision { panic("the policy tripped") }}
	c := &fakeClient{responses: []llm.Response{toolCalls("edit")}}
	a := newWithEvidence(Config{Client: c, Registry: tools.NewRegistry(&fakeTool{name: "edit"}), Gate: gate})

	var saved []llm.Message
	var saveErr error
	p := NewTurnPersister(func(ms []llm.Message) error {
		saved = append(saved, ms...)
		return nil
	}, func(err error) { saveErr = err })
	for e := range a.Run(context.Background(), "go") {
		p.OnEvent(e)
	}

	if saveErr != nil || p.Failed() {
		t.Fatalf("incremental saving failed: %v", saveErr)
	}
	if len(saved) != 2 || len(saved[0].ToolCalls()) != 1 || len(saved[1].Content) != 1 || saved[1].Content[0].Type != llm.BlockToolResult {
		t.Fatalf("saved %d messages %+v, want the call and its result", len(saved), saved)
	}
	if id, ok := everyCallAnswered(saved); !ok {
		t.Errorf("the saved transcript leaves call %q unanswered", id)
	}
}

// A panic before the model has answered at all — here inside the client — has
// nothing to settle: the run ends, and the conversation holds what was asked.
func TestAPanicBeforeAnyReplyEndsTheRunCleanly(t *testing.T) {
	capturePanics(t)
	c := &fakeClient{onStream: func(int) { panic("the client tripped") }}
	a := newWithEvidence(Config{Client: c, Registry: tools.NewRegistry()})

	events := drain(a.Run(context.Background(), "go"))

	end := events[len(events)-1]
	if end.Kind != EventAgentEnd || end.EndReason != EndInternalError {
		t.Fatalf("the run ended %q, want internal_error", end.EndReason)
	}
	if msgs := a.Messages(); len(msgs) != 1 || msgs[0].Role != llm.RoleUser {
		t.Errorf("the conversation is %d messages, want the one that was asked", len(msgs))
	}
	if a.Steer("hello") {
		t.Error("the ended run still accepts steering")
	}
}

// What was steered into a run that then ends on a panic is reported back like
// any other undelivered message, not dropped.
func TestSteeringHeldWhenTheRunPanicsIsReported(t *testing.T) {
	capturePanics(t)
	var a *Agent
	c := &fakeClient{onStream: func(int) {
		a.Steer("one more thing")
		panic("the client tripped")
	}}
	a = newWithEvidence(Config{Client: c, Registry: tools.NewRegistry()})

	events := drain(a.Run(context.Background(), "go"))

	end := events[len(events)-1]
	if end.EndReason != EndInternalError {
		t.Fatalf("the run ended %q, want internal_error", end.EndReason)
	}
	if len(end.Undelivered) != 1 || end.Undelivered[0] != "one more thing" {
		t.Errorf("undelivered = %q, want the steered message handed back", end.Undelivered)
	}
}

// With no reporter set, a recovered panic is written to standard error with
// its stack. Setting one and restoring it leaves that default in place.
func TestSetPanicReporterRestores(t *testing.T) {
	var first, second int
	restoreFirst := SetPanicReporter(func(PanicReport) { first++ })
	restoreSecond := SetPanicReporter(func(PanicReport) { second++ })
	reportPanic("here", "x")
	restoreSecond()
	reportPanic("here", "x")
	restoreFirst()
	if first != 1 || second != 1 {
		t.Errorf("reports reached the first reporter %d times and the second %d, want 1 and 1", first, second)
	}
}

// panickyDetails is a tool's details that cannot be written down: the kind of
// value that passes through a tool untouched and fails in the loop's own
// handling of the result.
type panickyDetails struct{}

func (panickyDetails) MarshalJSON() ([]byte, error) { panic("details that cannot be marshalled") }

// A panic after the tool has returned, in what the loop does with its result,
// on a goroutine of a parallel batch: the call still comes back answered, its
// sibling is untouched, and the run goes on. Nothing but the guard around the
// call stands between this and the end of the process.
func TestAPanicInTheHandlingOfAResultIsStillAnAnsweredCall(t *testing.T) {
	reports := capturePanics(t)
	odd := &fakeTool{name: "odd", run: func(context.Context, json.RawMessage) (tools.Result, error) {
		return tools.Result{Text: "fine", Details: panickyDetails{}}, nil
	}}
	plain := &fakeTool{name: "plain"}
	c := &fakeClient{responses: []llm.Response{toolCalls("odd", "plain")}}
	a := newWithEvidence(Config{Client: c, Registry: tools.NewRegistry(odd, plain)})

	events := drain(a.Run(context.Background(), "go"))

	if end := events[len(events)-1]; end.EndReason != EndCompleted {
		t.Fatalf("the run ended %q (%v), want completed", end.EndReason, end.Err)
	}
	results := lastToolResults(a.Messages())
	if len(results) != 2 {
		t.Fatalf("%d results, want 2", len(results))
	}
	if !results[0].IsError || results[0].ToolUseID != "call0" || !strings.Contains(results[0].Text, "internal error") {
		t.Errorf("result[0] = %+v, want the internal failure for call0", results[0])
	}
	if results[1].IsError || results[1].Text != "ok:plain" {
		t.Errorf("result[1] = %+v, want the sibling's own result", results[1])
	}
	if got := reports(); len(got) != 1 || !strings.Contains(got[0].Where, "odd") {
		t.Errorf("reports = %+v, want one naming the tool", got)
	}
	ends := 0
	for _, e := range events {
		if e.Kind == EventToolEnd && e.ToolCallID == "call0" {
			ends++
		}
	}
	if ends != 1 {
		t.Errorf("%d tool_end events for the call, want 1", ends)
	}
}

// The run's ordinary way out can fail too, since it reads the same state the
// panic may have left half-written. The run still ends: closed to steering,
// what was steered handed back, one end on the stream.
func TestEndingAfterAPanicSurvivesAFailingFinish(t *testing.T) {
	capturePanics(t)
	a := newWithEvidence(Config{Client: &fakeClient{}, Registry: tools.NewRegistry()})
	call := llm.Block{Type: llm.BlockToolUse, ID: "c1", Name: "edit", Input: json.RawMessage(`{}`)}
	a.messages = []llm.Message{llm.UserText("go"), {Role: llm.RoleAssistant, Content: []llm.Block{call}}}
	a.mu.Lock()
	a.running = true
	a.pending = []llm.Message{llm.UserText("one more thing")}
	a.mu.Unlock()

	out := make(chan Event, 8)
	a.endAfterPanic(context.Background(), out, false, 0, func(Event) { panic("finish tripped too") })
	close(out)

	var kinds []EventKind
	var end Event
	for e := range out {
		kinds = append(kinds, e.Kind)
		end = e
	}
	// The reply had not been on the stream (0 messages were): it goes first,
	// then the results the guard gave its call, then the end.
	want := []EventKind{EventMessage, EventToolResults, EventAgentEnd}
	if len(kinds) != len(want) {
		t.Fatalf("events %v, want %v", kinds, want)
	}
	for i := range want {
		if kinds[i] != want[i] {
			t.Fatalf("events %v, want %v", kinds, want)
		}
	}
	if end.EndReason != EndInternalError || end.Err == nil {
		t.Errorf("the end = %q (%v), want internal_error with an error", end.EndReason, end.Err)
	}
	if len(end.Undelivered) != 1 || end.Undelivered[0] != "one more thing" {
		t.Errorf("undelivered = %q, want the steered message", end.Undelivered)
	}
	if id, ok := everyCallAnswered(a.Messages()); !ok {
		t.Errorf("call %q was left unanswered", id)
	}
	if a.Steer("hello") {
		t.Error("the ended run still accepts steering")
	}
}

// A run that had already begun to report its end when it panicked gets the
// least that ends one, and no second attempt at the ordinary way out.
func TestEndingAfterAPanicInsideFinishSendsOneEnd(t *testing.T) {
	capturePanics(t)
	a := newWithEvidence(Config{Client: &fakeClient{}, Registry: tools.NewRegistry()})
	a.mu.Lock()
	a.running = true
	a.mu.Unlock()

	out := make(chan Event, 4)
	called := false
	a.endAfterPanic(context.Background(), out, true, 0, func(Event) { called = true })
	close(out)

	var got []Event
	for e := range out {
		got = append(got, e)
	}
	if called {
		t.Error("the ordinary way out was taken a second time")
	}
	if len(got) != 1 || got[0].Kind != EventAgentEnd || got[0].EndReason != EndInternalError {
		t.Fatalf("events %+v, want the one end", got)
	}
	if a.Steer("hello") {
		t.Error("the ended run still accepts steering")
	}
}

// A panic before the opening message has entered the conversation — here in
// the host's own account of the session state, which the run reads first. The
// driver saved that message before it started the run, so the conversation
// must hold it afterwards all the same, or the two drift one message apart.
func TestAPanicAheadOfTheOpeningMessageStillKeepsIt(t *testing.T) {
	capturePanics(t)
	trip := false
	a := newWithEvidence(Config{Client: &fakeClient{}, Registry: tools.NewRegistry(), RuntimePrompt: func() string {
		if trip {
			panic("the host's state tripped")
		}
		return ""
	}})
	trip = true

	events := drain(a.Run(context.Background(), "go"))

	end := events[len(events)-1]
	if end.Kind != EventAgentEnd || end.EndReason != EndInternalError {
		t.Fatalf("the run ended %q, want internal_error", end.EndReason)
	}
	msgs := a.Messages()
	if len(msgs) != 1 || msgs[0].Role != llm.RoleUser || msgs[0].Text() != "go" {
		t.Fatalf("the conversation is %+v, want the opening message and nothing else", msgs)
	}
	if a.Steer("hello") {
		t.Error("the ended run still accepts steering")
	}

	// And the agent takes the next run.
	trip = false
	next := drain(a.Run(context.Background(), "again"))
	if got := next[len(next)-1]; got.EndReason != EndCompleted {
		t.Fatalf("the next run ended %q (%v), want completed", got.EndReason, got.Err)
	}
}
