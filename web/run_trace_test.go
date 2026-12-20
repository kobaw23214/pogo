package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yosukeno/pogo/agent"
	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/mcpobserve"
	"github.com/yosukeno/pogo/observability"
)

// spanSink keeps the spans a run records.
type spanSink struct {
	mu    sync.Mutex
	spans []observability.Span
}

func (s *spanSink) RecordSpan(span observability.Span) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.spans = append(s.spans, span)
}

// waitFor returns the spans once one of them is named with prefix, which the
// run's own span is the last to be: it is recorded when the run has ended.
func (s *spanSink) waitFor(t *testing.T, prefix string) []observability.Span {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		s.mu.Lock()
		spans := slices.Clone(s.spans)
		s.mu.Unlock()
		if slices.ContainsFunc(spans, func(sp observability.Span) bool { return strings.HasPrefix(sp.Name, prefix) }) {
			return spans
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("no span named %q was recorded", prefix)
	return nil
}

func named(spans []observability.Span, prefix string) []observability.Span {
	var out []observability.Span
	for _, sp := range spans {
		if strings.HasPrefix(sp.Name, prefix) {
			out = append(out, sp)
		}
	}
	return out
}

// measured is a scripted reply with the timing and usage a real one reports;
// a reply that reports neither has no call record and so no model span.
func measured(r llm.Response, input, cached, output int64) llm.Response {
	r.Usage = llm.Usage{Input: input, Output: output, CacheRead: cached}
	r.Timing = llm.Timing{TTFB: 10 * time.Millisecond, TTFT: 40 * time.Millisecond, Total: 60 * time.Millisecond}
	return r
}

// A run's model requests and tool calls are spans under the run's own span, in
// one trace, with what OpenTelemetry's generative-AI conventions name: the
// operation, the model and its provider, tokens, the tool and its call id.
// What was said and done stays out: not the prompt, not the command, not
// the answer.
func TestARunsRequestsAndCallsAreSpansUnderTheRun(t *testing.T) {
	sink := &spanSink{}
	h := newHarness(t, scriptedTurns(
		measured(toolTurn("bash", `{"command":"echo secret-command-text"}`), 1200, 1000, 30),
		measured(textTurn("the secret answer text"), 1300, 1200, 20),
	))
	h.mgr.SetSpanRecorder(sink)
	sid := h.createSession()
	h.setPolicy(sid, ModeAuto, 0)
	s := h.start(sid, "the secret prompt text")
	end := s.wait(t, EvRunEnd)
	s.close()
	if end.EndReason != string(agent.EndCompleted) {
		t.Fatalf("run ended %q: %s", end.EndReason, end.Error)
	}
	spans := sink.waitFor(t, "invoke_agent")

	runs, chats, calls := named(spans, "invoke_agent"), named(spans, "chat "), named(spans, "execute_tool ")
	if len(runs) != 1 || len(chats) != 2 || len(calls) != 1 || len(spans) != 4 {
		t.Fatalf("spans: %d runs, %d model requests, %d tool calls, %d in all; want 1, 2, 1, 4", len(runs), len(chats), len(calls), len(spans))
	}
	run := runs[0]
	seen := map[string]bool{}
	for _, sp := range spans {
		if sp.TraceID != run.TraceID || len(sp.TraceID) != 32 {
			t.Errorf("%s is in trace %q, the run in %q", sp.Name, sp.TraceID, run.TraceID)
		}
		if seen[sp.SpanID] || len(sp.SpanID) != 16 {
			t.Errorf("%s has span id %q, not one of its own", sp.Name, sp.SpanID)
		}
		seen[sp.SpanID] = true
		if sp.SpanID != run.SpanID && sp.ParentSpanID != run.SpanID {
			t.Errorf("%s hangs under %q, not under the run %q", sp.Name, sp.ParentSpanID, run.SpanID)
		}
		if sp.Strings["pogo.session.id"] != sid || sp.Strings["gen_ai.conversation.id"] != sid || sp.Strings["pogo.run.id"] == "" {
			t.Errorf("%s does not say which conversation and run it is: %v", sp.Name, sp.Strings)
		}
		if sp.Finished.Before(sp.Started) {
			t.Errorf("%s ends before it starts", sp.Name)
		}
	}
	if run.ParentSpanID != "" || run.Kind != observability.SpanInternal || run.Status != "ok" ||
		run.Strings["gen_ai.operation.name"] != "invoke_agent" || run.Strings["pogo.end_reason"] != "completed" || run.Strings["error.type"] != "" {
		t.Errorf("run span: %+v", run)
	}
	if run.Ints["pogo.model_calls"] != 2 || run.Ints["pogo.tool_calls"] != 1 ||
		run.Ints["gen_ai.usage.input_tokens"] != 2500 || run.Ints["gen_ai.usage.output_tokens"] != 50 {
		t.Errorf("run span counts: %v", run.Ints)
	}
	for _, chat := range chats {
		if chat.Name != "chat k3" || chat.Kind != observability.SpanClient || chat.Status != "ok" ||
			chat.Strings["gen_ai.operation.name"] != "chat" || chat.Strings["gen_ai.request.model"] != "k3" || chat.Strings["gen_ai.provider.name"] != "kimi" {
			t.Errorf("model span: %+v", chat)
		}
		if chat.Finished.Sub(chat.Started) != 60*time.Millisecond || chat.Ints["pogo.ttft_ms"] != 40 || chat.Ints["pogo.ttfb_ms"] != 10 {
			t.Errorf("model span timing: %v to %v, %v", chat.Started, chat.Finished, chat.Ints)
		}
		if _, has := chat.Ints["pogo.first_text_ms"]; has {
			t.Errorf("a timing that did not happen is reported: %v", chat.Ints)
		}
	}
	if chats[0].Ints["gen_ai.usage.input_tokens"] != 1200 || chats[0].Ints["gen_ai.usage.cache_read.input_tokens"] != 1000 || chats[0].Ints["gen_ai.usage.output_tokens"] != 30 {
		t.Errorf("first model span usage: %v", chats[0].Ints)
	}
	call := calls[0]
	if call.Name != "execute_tool bash" || call.Status != "ok" || call.Strings["gen_ai.tool.call.id"] != "call_bash" ||
		call.Strings["gen_ai.tool.name"] != "bash" || call.Strings["gen_ai.operation.name"] != "execute_tool" {
		t.Errorf("tool span: %+v", call)
	}
	all, _ := json.Marshal(spans)
	for _, words := range []string{"secret-command-text", "the secret answer text", "the secret prompt text"} {
		if strings.Contains(string(all), words) {
			t.Errorf("a span carries what was said or done: %q", words)
		}
	}
}

// A run that failed is an error typed by how it ended, its words left out;
// one a person stopped is cancelled, which OTLP leaves unset.
func TestARunsSpanSaysHowItEnded(t *testing.T) {
	t.Run("failed", func(t *testing.T) {
		sink := &spanSink{}
		h := newHarness(t, func(int) (llm.Response, error) { return llm.Response{}, errors.New("provider said secret-error-text") })
		h.mgr.SetSpanRecorder(sink)
		sid := h.createSession()
		s := h.start(sid, "go")
		end := s.wait(t, EvRunEnd)
		s.close()
		run := named(sink.waitFor(t, "invoke_agent"), "invoke_agent")[0]
		if end.EndReason == string(agent.EndCompleted) || run.Status != "error" || run.Strings["error.type"] != end.EndReason || run.Strings["pogo.end_reason"] != end.EndReason {
			t.Errorf("run ended %q, span says %q / %q / %q", end.EndReason, run.Status, run.Strings["error.type"], run.Strings["pogo.end_reason"])
		}
		if all, _ := json.Marshal(run); strings.Contains(string(all), "secret-error-text") {
			t.Error("the run span carries the provider's error text")
		}
	})
	t.Run("stopped", func(t *testing.T) {
		sink := &spanSink{}
		h := newHarness(t, scriptedTurns(toolTurn("bash", `{"command":"sleep 30"}`), textTurn("unreachable")))
		h.mgr.SetSpanRecorder(sink)
		sid := h.createSession()
		h.setPolicy(sid, ModeAuto, 0)
		s := h.start(sid, "run it")
		s.wait(t, EvToolStart)
		h.post("/api/sessions/"+sid+"/control", `{"action":"cancel"}`, http.StatusOK)
		s.wait(t, EvRunEnd)
		s.close()
		spans := sink.waitFor(t, "invoke_agent")
		run := named(spans, "invoke_agent")[0]
		if run.Status != "cancelled" || run.Strings["error.type"] != "" || run.Strings["pogo.end_reason"] != string(agent.EndAborted) {
			t.Errorf("a stopped run's span: %q, %v", run.Status, run.Strings)
		}
		calls := named(spans, "execute_tool bash")
		if len(calls) != 1 || calls[0].Status == "ok" || calls[0].ParentSpanID != run.SpanID {
			t.Errorf("the call the stop cut short: %+v", calls)
		}
	})
}

// The run span becomes the parent of what the run's tools observe, so an MCP
// call made during the run hangs under it; its own parent is whatever had
// been named before. With nothing recording spans the metadata is untouched,
// and a run has no trace at all.
func TestARunsSpanIsTheParentOfWhatItsToolsObserve(t *testing.T) {
	caller := strings.Repeat("1", 32)
	for _, c := range []struct {
		name       string
		meta       mcpobserve.Metadata
		wantParent string
	}{
		{"a run that starts its trace", mcpobserve.Metadata{TraceID: strings.Repeat("2", 32)}, ""},
		{"a run a caller's span continued", mcpobserve.Metadata{TraceID: strings.Repeat("2", 32), ParentSpanID: strings.Repeat("3", 16)}, strings.Repeat("3", 16)},
		{"a run an observed call started", mcpobserve.Metadata{TraceID: strings.Repeat("2", 32), ParentID: caller}, mcpobserve.SpanIDFor(caller)},
	} {
		t.Run(c.name, func(t *testing.T) {
			untouched := c.meta
			if trace := newRunTrace(nil, &untouched, time.Now()); trace != nil || untouched != c.meta {
				t.Errorf("without a recorder: trace %v, metadata %+v", trace, untouched)
			}
			meta := c.meta
			trace := newRunTrace(&spanSink{}, &meta, time.Now())
			if trace == nil || len(trace.spanID) != 16 || trace.parentSpanID != c.wantParent || meta.ParentSpanID != trace.spanID {
				t.Fatalf("trace %+v, metadata parent %q", trace, meta.ParentSpanID)
			}
			var got mcpobserve.Call
			ctx := mcpobserve.WithRecorder(mcpobserve.WithMetadata(context.Background(), meta), recordFunc(func(call mcpobserve.Call) { got = call }))
			_, span := mcpobserve.Start(ctx, mcpobserve.Call{Direction: "outbound", Server: "srv", Tool: "lookup", Status: "running"})
			span.End("ok", "")
			if got.ParentSpanID != trace.spanID || got.TraceID != c.meta.TraceID {
				t.Errorf("an MCP call during the run: parent %q in trace %q; want the run %q in %q", got.ParentSpanID, got.TraceID, trace.spanID, c.meta.TraceID)
			}
		})
	}
	var none *runTrace
	none.observe(agent.Event{Kind: agent.EventToolStart, ToolCallID: "c1"}, time.Now())
	none.end(Event{EndReason: "completed"}, time.Now())
}

type recordFunc func(mcpobserve.Call)

func (f recordFunc) Record(c mcpobserve.Call) { f(c) }

// What the events alone decide: a call that never got its start, a model
// request that measured nothing, the outcome of every way a run ends.
func TestRunTraceReadsTheEventsItIsGiven(t *testing.T) {
	sink := &spanSink{}
	meta := mcpobserve.Metadata{TraceID: strings.Repeat("2", 32), SessionID: "s1", RunID: "r1"}
	trace := newRunTrace(sink, &meta, time.Now())
	at := time.Now()
	trace.observe(agent.Event{Kind: agent.EventToolEnd, ToolCallID: "refused", ToolName: "write", IsError: true}, at)
	trace.observe(agent.Event{Kind: agent.EventMessage, Message: llm.Message{Role: llm.RoleAssistant}}, at)
	trace.observe(agent.Event{Kind: agent.EventToolStart, ToolCallID: "open", ToolName: "read"}, at)
	trace.end(Event{EndReason: string(agent.EndTurnLimit)}, at.Add(time.Second))
	spans := sink.spans
	if len(spans) != 3 {
		t.Fatalf("%d spans, want the refused call, the open call and the run", len(spans))
	}
	if spans[0].Name != "execute_tool write" || spans[0].Status != "error" || spans[0].Strings["error.type"] != "tool_error" || !spans[0].Started.Equal(spans[0].Finished) {
		t.Errorf("a call that ended without starting: %+v", spans[0])
	}
	if spans[1].Name != "execute_tool read" || spans[1].Status != "cancelled" || spans[1].Finished.Sub(spans[1].Started) != time.Second {
		t.Errorf("a call still open at the end: %+v", spans[1])
	}
	if spans[2].Status != "error" || spans[2].Strings["error.type"] != string(agent.EndTurnLimit) || spans[2].Ints["pogo.model_calls"] != 0 || spans[2].Ints["pogo.tool_calls"] != 2 {
		t.Errorf("the run: %+v", spans[2])
	}
	for _, r := range agent.AllEndReasons {
		status, errorType := runOutcome(Event{EndReason: string(r)})
		switch {
		case r == agent.EndCompleted && (status != "ok" || errorType != ""):
			t.Errorf("%s: %q %q", r, status, errorType)
		case r == agent.EndAborted && (status != "cancelled" || errorType != ""):
			t.Errorf("%s: %q %q", r, status, errorType)
		case r != agent.EndCompleted && r != agent.EndAborted && (status != "error" || errorType != string(r)):
			t.Errorf("%s: %q %q", r, status, errorType)
		}
	}
	if status, errorType := runOutcome(Event{EndReason: string(agent.EndAborted), AbortReason: abortTimeLimit}); status != "error" || errorType != string(agent.EndAborted) {
		t.Errorf("a run the time limit stopped: %q %q", status, errorType)
	}
	if _, errorType := runOutcome(Event{EndReason: "made up"}); errorType != "unknown" {
		t.Errorf("an end reason nobody defined is typed %q", errorType)
	}
}

// A server with a collector configured sends runs' spans to it; one without
// records none.
func TestRunSpansGoWhereTheServersCollectorIs(t *testing.T) {
	bodies := make(chan string, 16)
	collector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		bodies <- string(raw)
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{}`)
	}))
	defer collector.Close()

	h := newHarness(t, scriptedTurns(measured(textTurn("done"), 100, 0, 5)))
	if h.mgr.SpanRecorder() != nil {
		t.Fatal("a server without a collector records spans")
	}
	srv := &Server{mgr: h.mgr, opts: ServerOptions{OTLP: &observability.OTLPOptions{Endpoint: collector.URL + "/v1/traces", FlushInterval: 10 * time.Millisecond}}}
	if err := srv.initObservability(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		srv.otlp.Shutdown(ctx)
		srv.observation.Close()
	}()
	if h.mgr.SpanRecorder() == nil {
		t.Fatal("a server with a collector does not record spans")
	}
	sid := h.createSession()
	s := h.start(sid, "hello")
	s.wait(t, EvRunEnd)
	s.close()
	var got string
	deadline := time.After(5 * time.Second)
	for !strings.Contains(got, "invoke_agent") {
		select {
		case body := <-bodies:
			got += body
		case <-deadline:
			t.Fatalf("the collector received %q, without the run's span", got)
		}
	}
	for _, want := range []string{`"name":"chat k3"`, `"key":"gen_ai.operation.name","value":{"stringValue":"invoke_agent"}`, fmt.Sprintf(`"stringValue":%q`, sid)} {
		if !strings.Contains(got, want) {
			t.Errorf("the collector's spans lack %s", want)
		}
	}
}
