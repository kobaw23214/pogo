package observability

import (
	"math"
	"sort"
	"strconv"
	"time"
)

// Spans for what an agent run does: the run itself, each model request and
// each tool call — OpenTelemetry's generative-AI operations invoke_agent,
// chat and execute_tool. The MCP and skill observations above have a local
// table and a page; these go to a collector through the same exporter and
// nowhere else, so with no endpoint configured nothing is made at all.
//
// The same boundary holds: names, ids, counts, times and enumerated outcomes.
// No prompt, reply, argument, result, path, credential or raw error is a
// field here, and a caller has no place to put one.

// SpanKind is OTLP's span kind.
type SpanKind int

const (
	SpanInternal SpanKind = 1
	SpanServer   SpanKind = 2
	SpanClient   SpanKind = 3
)

// Span is one finished operation.
type Span struct {
	// TraceID is 32 hex digits, SpanID and ParentSpanID 16; an empty
	// ParentSpanID makes a root span. TraceFlags is the W3C flags byte as two
	// hex digits; empty means sampled.
	TraceID, SpanID, ParentSpanID, TraceFlags string
	Name                                      string
	Kind                                      SpanKind
	Started, Finished                         time.Time
	// Status is "ok", "error" or "cancelled" (left unset, as OTLP has it).
	Status string
	// Strings, Ints and Lists are the attributes by their value's type. An
	// empty string, an empty list and a negative number are left out; a zero
	// is a count of nothing and is kept.
	Strings map[string]string
	Ints    map[string]int64
	Lists   map[string][]string
}

// SpanRecorder takes finished spans. RecordSpan is called on a run's own
// goroutine and must not block.
type SpanRecorder interface {
	RecordSpan(Span)
}

// RecordSpan queues one span for export. A span that is not well formed —
// an identifier of the wrong shape, an end before its start, an unknown
// status — is counted as invalid and dropped, never sent half right.
func (x *OTLPExporter) RecordSpan(s Span) {
	if x == nil {
		return
	}
	span, ok := otlpAgentSpan(s)
	if !ok {
		x.invalid.Add(1)
		return
	}
	x.record(span)
}

func otlpAgentSpan(s Span) (otlpSpan, bool) {
	flags := s.TraceFlags
	if flags == "" {
		flags = "01"
	}
	f, err := strconv.ParseUint(flags, 16, 8)
	if err != nil || len(flags) != 2 || !otlpHex(s.TraceID, 32) || !otlpHex(s.SpanID, 16) ||
		s.ParentSpanID != "" && !otlpHex(s.ParentSpanID, 16) || s.Name == "" {
		return otlpSpan{}, false
	}
	switch s.Kind {
	case SpanInternal, SpanServer, SpanClient:
	default:
		return otlpSpan{}, false
	}
	start, end := s.Started.UnixNano(), s.Finished.UnixNano()
	if s.Started.IsZero() || s.Finished.IsZero() || start <= 0 || end < start || start > math.MaxInt64-1 {
		return otlpSpan{}, false
	}
	code := 0
	switch s.Status {
	case "ok":
		code = 1
	case "error":
		code = 2
	case "cancelled":
	default:
		return otlpSpan{}, false
	}
	return otlpSpan{
		TraceID: s.TraceID, SpanID: s.SpanID, ParentSpanID: s.ParentSpanID, Flags: uint32(f),
		Name: otlpText(s.Name), Kind: int(s.Kind),
		Start: strconv.FormatInt(start, 10), End: strconv.FormatInt(end, 10),
		Attributes: otlpTypedAttributes(s.Strings, s.Ints, s.Lists),
		Status:     otlpStatus{Code: code},
	}, true
}

// otlpTypedAttributes is otlpAttributes for values that are not all strings,
// in a fixed order so that the same span always encodes the same way.
func otlpTypedAttributes(strs map[string]string, ints map[string]int64, lists map[string][]string) []otlpAttribute {
	attrs := otlpAttributes(strs)
	for k, v := range ints {
		if v >= 0 {
			attrs = append(attrs, otlpAttribute{Key: k, Value: otlpValue{Int: strconv.FormatInt(v, 10)}})
		}
	}
	for k, vs := range lists {
		var values []otlpValue
		for _, v := range vs {
			if v != "" {
				values = append(values, otlpValue{String: otlpText(v)})
			}
		}
		if len(values) > 0 {
			attrs = append(attrs, otlpAttribute{Key: k, Value: otlpValue{Array: &otlpArray{Values: values}}})
		}
	}
	sort.Slice(attrs, func(i, j int) bool { return attrs[i].Key < attrs[j].Key })
	return attrs
}
