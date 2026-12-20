package web

import (
	"slices"
	"time"

	"github.com/yosukeno/pogo/agent"
	"github.com/yosukeno/pogo/config"
	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/mcpobserve"
	"github.com/yosukeno/pogo/observability"
)

// A run's own spans, for a collector (observability.Span): the run itself
// (invoke_agent), each model request it made (chat) and each tool call
// (execute_tool), named and attributed as OpenTelemetry's generative-AI
// conventions have them. Until now only MCP and skill calls were spans, so a
// trace showed the calls a run made to other servers and nothing of the run:
// not how long its model requests took, not how many tokens they used, not
// which of its own tools were slow.
//
// Recorded from the events a run already produces (consume), so the loop is
// untouched. Made only when a collector is configured (Manager.SpanRecorder);
// otherwise a run has no trace and nothing here runs.
//
// The run span is the parent of everything the run does: its model requests,
// its tool calls, and — because the run's observation metadata names it as
// the parent of the next span — every MCP call its tools make, which until
// now sat beside the run under whatever had started it. The attributes are
// names, ids, counts, times and enumerated outcomes, the boundary the MCP
// observations keep: no prompt, reply, argument, result or error text.
type runTrace struct {
	rec                                  observability.SpanRecorder
	traceID, spanID, parentSpanID, flags string
	started                              time.Time
	sessionID, runID                     string
	agentID, agentName, entrypoint       string
	// open holds the tool calls that have started and not ended. Only the
	// run's goroutine touches it: consume, then end.
	open                  map[string]openToolCall
	modelCalls, toolCalls int64
}

type spanRecorderHolder struct{ recorder observability.SpanRecorder }

// SetSpanRecorder installs where runs' own spans go: the OTLP exporter when a
// collector is configured. Nil turns them off. Read at each run's start, so a
// run already going keeps what it started with.
func (m *Manager) SetSpanRecorder(r observability.SpanRecorder) {
	if r == nil {
		m.spanRecorder.Store(nil)
		return
	}
	m.spanRecorder.Store(&spanRecorderHolder{recorder: r})
}

// SpanRecorder is the installed recorder, or nil when spans are not recorded.
func (m *Manager) SpanRecorder() observability.SpanRecorder {
	if h := m.spanRecorder.Load(); h != nil {
		return h.recorder
	}
	return nil
}

type openToolCall struct {
	name    string
	started time.Time
}

// newRunTrace begins a run's span when spans are recorded, and makes it the
// parent of what the run's tools observe: meta.ParentSpanID becomes the run
// span. Its own parent is whatever meta named before — the span of a caller
// that continued its trace into this run, or nothing for a run that starts
// one. Without a recorder meta is left exactly as it was and the answer is
// nil, which every method below accepts.
func newRunTrace(rec observability.SpanRecorder, meta *mcpobserve.Metadata, started time.Time) *runTrace {
	if rec == nil {
		return nil
	}
	span := mcpobserve.SpanIDFor(mcpobserve.NewID())
	if span == "" {
		return nil
	}
	parent := meta.ParentSpanID
	if parent == "" {
		parent = mcpobserve.SpanIDFor(meta.ParentID)
	}
	t := &runTrace{
		rec: rec, traceID: meta.TraceID, spanID: span, parentSpanID: parent, flags: meta.TraceFlags,
		started: started, sessionID: meta.SessionID, runID: meta.RunID,
		agentID: meta.AgentID, agentName: meta.AgentName, entrypoint: meta.Entrypoint,
		open: map[string]openToolCall{},
	}
	meta.ParentSpanID = span
	return t
}

// observe records what one event of the run finished: a model request when
// its reply settles, a tool call when its result arrives.
func (t *runTrace) observe(e agent.Event, now time.Time) {
	if t == nil {
		return
	}
	switch e.Kind {
	case agent.EventToolStart:
		if e.ToolCallID != "" {
			t.open[e.ToolCallID] = openToolCall{name: e.ToolName, started: now}
		}
	case agent.EventToolEnd:
		call, ok := t.open[e.ToolCallID]
		if !ok {
			// A result with no start seen: a call refused before it began.
			call = openToolCall{name: e.ToolName, started: now}
		}
		delete(t.open, e.ToolCallID)
		if call.name == "" {
			call.name = e.ToolName
		}
		status := "ok"
		if e.IsError {
			status = "error"
		}
		t.toolSpan(e.ToolCallID, call, now, status)
	case agent.EventMessage:
		if e.Message.Role == llm.RoleAssistant && e.Message.Call != nil {
			t.modelSpan(*e.Message.Call, now)
		}
	}
}

// end records the run's own span, and the span of every tool call still open
// when the run stopped: started, never answered, cancelled with the run.
func (t *runTrace) end(end Event, now time.Time) {
	if t == nil {
		return
	}
	for _, id := range slices.Sorted(func(yield func(string) bool) {
		for id := range t.open {
			if !yield(id) {
				return
			}
		}
	}) {
		t.toolSpan(id, t.open[id], now, "cancelled")
	}
	clear(t.open)
	status, errorType := runOutcome(end)
	strs := t.identity(map[string]string{
		"gen_ai.operation.name": "invoke_agent",
		"gen_ai.agent.name":     t.agentName,
		"gen_ai.agent.id":       t.agentID,
		"pogo.end_reason":       end.EndReason,
		"pogo.abort_reason":     end.AbortReason,
		"error.type":            errorType,
	})
	ints := map[string]int64{"pogo.model_calls": t.modelCalls, "pogo.tool_calls": t.toolCalls}
	if end.Usage != nil {
		ints["gen_ai.usage.input_tokens"] = end.Usage.Input
		ints["gen_ai.usage.output_tokens"] = end.Usage.Output
		ints["gen_ai.usage.cache_read.input_tokens"] = end.Usage.CacheRead
	}
	name := "invoke_agent"
	if t.agentName != "" {
		name += " " + t.agentName
	}
	t.rec.RecordSpan(observability.Span{
		TraceID: t.traceID, SpanID: t.spanID, ParentSpanID: t.parentSpanID, TraceFlags: t.flags,
		Name: name, Kind: observability.SpanInternal, Started: t.started, Finished: laterOf(t.started, now),
		Status: status, Strings: strs, Ints: ints,
	})
}

func (t *runTrace) modelSpan(call llm.CallStats, finished time.Time) {
	t.modelCalls++
	strs := t.identity(map[string]string{
		"gen_ai.operation.name": "chat",
		"gen_ai.request.model":  call.Model,
		"gen_ai.provider.name":  providerOf(call.Model),
	})
	ints := map[string]int64{
		"gen_ai.usage.input_tokens":            call.Usage.Input,
		"gen_ai.usage.output_tokens":           call.Usage.Output,
		"gen_ai.usage.cache_read.input_tokens": call.Usage.CacheRead,
		"pogo.usage.reasoning_tokens":          call.Usage.Reasoning,
	}
	// A zero timing means the moment did not happen (no visible text, say),
	// not that it took no time: left out rather than reported as zero.
	for key, ms := range map[string]int64{"pogo.ttfb_ms": call.TTFBMS, "pogo.ttft_ms": call.TTFTMS, "pogo.first_text_ms": call.FirstTextMS} {
		if ms > 0 {
			ints[key] = ms
		}
	}
	name := "chat"
	if call.Model != "" {
		name += " " + call.Model
	}
	started := finished.Add(-time.Duration(max(call.TotalMS, 0)) * time.Millisecond)
	t.rec.RecordSpan(observability.Span{
		TraceID: t.traceID, SpanID: mcpobserve.SpanIDFor(mcpobserve.NewID()), ParentSpanID: t.spanID, TraceFlags: t.flags,
		Name: name, Kind: observability.SpanClient, Started: started, Finished: finished,
		Status: "ok", Strings: strs, Ints: ints,
	})
}

func (t *runTrace) toolSpan(id string, call openToolCall, finished time.Time, status string) {
	t.toolCalls++
	strs := t.identity(map[string]string{
		"gen_ai.operation.name": "execute_tool",
		"gen_ai.tool.name":      call.name,
		"gen_ai.tool.call.id":   id,
		"gen_ai.tool.type":      "function",
	})
	if status == "error" {
		strs["error.type"] = "tool_error"
	}
	name := "execute_tool"
	if call.name != "" {
		name += " " + call.name
	}
	t.rec.RecordSpan(observability.Span{
		TraceID: t.traceID, SpanID: mcpobserve.SpanIDFor(mcpobserve.NewID()), ParentSpanID: t.spanID, TraceFlags: t.flags,
		Name: name, Kind: observability.SpanInternal, Started: call.started, Finished: laterOf(call.started, finished),
		Status: status, Strings: strs,
	})
}

// identity adds what every span of the run carries to attrs.
func (t *runTrace) identity(attrs map[string]string) map[string]string {
	attrs["gen_ai.conversation.id"] = t.sessionID
	attrs["pogo.session.id"] = t.sessionID
	attrs["pogo.run.id"] = t.runID
	attrs["pogo.agent.id"] = t.agentID
	attrs["pogo.entrypoint"] = t.entrypoint
	return attrs
}

// runOutcome is a run's end as a span status. A run that completed is ok;
// one a person stopped is cancelled, which OTLP leaves unset; anything else
// did not do what it was started for — a limit, a timeout, a failure — and is
// an error typed by its end reason, an enumerated value (agent.EndReason).
func runOutcome(end Event) (status, errorType string) {
	switch {
	case end.EndReason == string(agent.EndCompleted):
		return "ok", ""
	case end.EndReason == string(agent.EndAborted) && end.AbortReason == "":
		return "cancelled", ""
	}
	for _, r := range agent.AllEndReasons {
		if string(r) == end.EndReason {
			return "error", end.EndReason
		}
	}
	return "error", "unknown"
}

// providerOf names the provider a model id is served by, from the catalogue;
// "" for one it does not list.
func providerOf(model string) string {
	if model == "" {
		return ""
	}
	for _, m := range config.Catalog() {
		if m.ID == model {
			return m.Provider
		}
	}
	return ""
}

func laterOf(a, b time.Time) time.Time {
	if b.Before(a) {
		return a
	}
	return b
}
