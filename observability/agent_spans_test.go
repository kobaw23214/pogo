package observability

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// A run's span, a model request under it and a call cancelled with it, as a
// collector receives them: identity, kind, nanosecond times as decimal
// strings, numeric status, and each attribute under its value's own type.
func TestRunSpansReachTheCollectorAsOTLPHasThem(t *testing.T) {
	// Room for every request a wrong count could make: a span too many must
	// fail the count below, not block the collector.
	data := make(chan []byte, 8)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		data <- raw
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{}`)
	}))
	defer ts.Close()
	x, err := NewOTLPExporter(OTLPOptions{Endpoint: ts.URL + "/v1/traces", BatchSize: 3})
	if err != nil {
		t.Fatal(err)
	}
	trace, run, chat, call := strings.Repeat("a", 32), strings.Repeat("b", 16), strings.Repeat("c", 16), strings.Repeat("d", 16)
	start := time.Unix(1_800_000_000, 123_456_789)
	x.RecordSpan(Span{
		TraceID: trace, SpanID: run, Name: "invoke_agent 代码讲解", Kind: SpanInternal,
		Started: start, Finished: start.Add(1500 * time.Millisecond), Status: "ok",
		Strings: map[string]string{"gen_ai.operation.name": "invoke_agent", "gen_ai.agent.name": "代码讲解", "pogo.abort_reason": ""},
		Ints:    map[string]int64{"gen_ai.usage.input_tokens": 1200, "pogo.tool_calls": 0, "pogo.unmeasured": -1},
	})
	x.RecordSpan(Span{
		TraceID: trace, SpanID: chat, ParentSpanID: run, Name: "chat demo-model", Kind: SpanClient,
		Started: start, Finished: start.Add(60 * time.Millisecond), Status: "error",
		Lists: map[string][]string{"gen_ai.response.finish_reasons": {"stop", ""}, "pogo.nothing": {""}},
	})
	x.RecordSpan(Span{
		TraceID: trace, SpanID: call, ParentSpanID: run, Name: "execute_tool bash", Kind: SpanInternal,
		Started: start, Finished: start, Status: "cancelled",
	})
	x.RecordSpan(Span{
		TraceID: trace, SpanID: strings.Repeat("e", 16), ParentSpanID: run, TraceFlags: "00", Name: "execute_tool read", Kind: SpanInternal,
		Started: start, Finished: start, Status: "ok",
	})
	otlpShutdown(t, x)
	ts.Close()
	close(data)

	var spans []map[string]any
	for raw := range data {
		var body struct {
			ResourceSpans []struct {
				ScopeSpans []struct {
					Spans []map[string]any `json:"spans"`
				} `json:"scopeSpans"`
			} `json:"resourceSpans"`
		}
		if err := json.Unmarshal(raw, &body); err != nil {
			t.Fatal(err)
		}
		for _, rs := range body.ResourceSpans {
			for _, ss := range rs.ScopeSpans {
				spans = append(spans, ss.Spans...)
			}
		}
	}
	if len(spans) != 3 {
		t.Fatalf("%d spans exported, want the three sampled ones", len(spans))
	}
	first, second, third := spans[0], spans[1], spans[2]
	if first["traceId"] != trace || first["spanId"] != run || first["kind"] != float64(1) || first["name"] != "invoke_agent 代码讲解" {
		t.Errorf("run span identity: %+v", first)
	}
	if _, has := first["parentSpanId"]; has {
		t.Errorf("a root span carries a parent: %+v", first)
	}
	if first["startTimeUnixNano"] != "1800000000123456789" || first["endTimeUnixNano"] != "1800000001623456789" {
		t.Errorf("times: %v to %v; want nanoseconds as decimal strings", first["startTimeUnixNano"], first["endTimeUnixNano"])
	}
	if code := first["status"].(map[string]any)["code"]; code != float64(1) {
		t.Errorf("status code of an ok span: %v", code)
	}
	attrs, _ := json.Marshal(first["attributes"])
	want := `[{"key":"gen_ai.agent.name","value":{"stringValue":"代码讲解"}},` +
		`{"key":"gen_ai.operation.name","value":{"stringValue":"invoke_agent"}},` +
		`{"key":"gen_ai.usage.input_tokens","value":{"intValue":"1200"}},` +
		`{"key":"pogo.tool_calls","value":{"intValue":"0"}}]`
	if string(attrs) != want {
		t.Errorf("run span attributes:\n got %s\nwant %s", attrs, want)
	}
	if second["parentSpanId"] != run || second["kind"] != float64(3) || second["status"].(map[string]any)["code"] != float64(2) {
		t.Errorf("model span: %+v", second)
	}
	if attrs, _ := json.Marshal(second["attributes"]); string(attrs) != `[{"key":"gen_ai.response.finish_reasons","value":{"arrayValue":{"values":[{"stringValue":"stop"}]}}}]` {
		t.Errorf("model span attributes: %s", attrs)
	}
	if code := third["status"].(map[string]any)["code"]; code != float64(0) {
		t.Errorf("a cancelled span's status is %v; OTLP leaves it unset", code)
	}
	st := x.Stats()
	if st.Exported != 3 || st.SampledOut != 1 || st.Invalid != 0 {
		t.Errorf("stats: %+v", st)
	}
}

// A span that is not well formed is counted and dropped, never sent half
// right; and a server with no collector has no exporter to call.
func TestASpanThatIsNotWellFormedIsDropped(t *testing.T) {
	x, err := NewOTLPExporter(OTLPOptions{Endpoint: "http://127.0.0.1:9/v1/traces", FlushInterval: 30 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	defer otlpShutdown(t, x)
	start := time.Now()
	good := Span{TraceID: strings.Repeat("a", 32), SpanID: strings.Repeat("b", 16), Name: "chat m", Kind: SpanClient, Started: start, Finished: start.Add(time.Second), Status: "ok"}
	bad := map[string]func(*Span){
		"a short trace id":             func(s *Span) { s.TraceID = strings.Repeat("a", 31) },
		"an all-zero trace id":         func(s *Span) { s.TraceID = strings.Repeat("0", 32) },
		"an upper-case span id":        func(s *Span) { s.SpanID = strings.Repeat("B", 16) },
		"a parent of the wrong length": func(s *Span) { s.ParentSpanID = strings.Repeat("c", 15) },
		"no name":                      func(s *Span) { s.Name = "" },
		"no kind":                      func(s *Span) { s.Kind = 0 },
		"no start":                     func(s *Span) { s.Started = time.Time{} },
		"no end":                       func(s *Span) { s.Finished = time.Time{} },
		"an end before its start":      func(s *Span) { s.Finished = s.Started.Add(-time.Millisecond) },
		"a status still running":       func(s *Span) { s.Status = "running" },
		"flags of one digit":           func(s *Span) { s.TraceFlags = "1" },
	}
	for name, spoil := range bad {
		s := good
		spoil(&s)
		before := x.Stats().Invalid
		x.RecordSpan(s)
		if x.Stats().Invalid != before+1 {
			t.Errorf("%s: not counted as invalid", name)
		}
	}
	x.RecordSpan(good)
	if st := x.Stats(); st.Invalid != int64(len(bad)) || st.Queued != 1 {
		t.Errorf("stats after one good span: %+v", st)
	}
	var none *OTLPExporter
	none.RecordSpan(good)
}
