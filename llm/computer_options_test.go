package llm

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestComputerRequestOptions(t *testing.T) {
	base := []byte(`{"model":"demo","stream":true,"messages":[{"role":"user","content":"}\\\"{"}],"max_tokens":9007199254740993}`)
	orig := bytes.Clone(base)
	dec := func(data []byte) any {
		var v any
		d := json.NewDecoder(bytes.NewReader(data))
		d.UseNumber()
		if !json.Valid(data) || d.Decode(&v) != nil {
			t.Fatal("invalid JSON")
		}
		return v
	}
	for _, opts := range []map[string]any{nil, {"thinking": map[string]string{"type": "disabled"}},
		{"enable_thinking": false, "reasoning_effort": "high", "reasoning": map[string]string{"key": "\"{}<>&"}, "thinking_budget": 123},
		{"stream": false, "thinking": nil}, {"model": "override"}, {"custom": true}} {
		want, err := mergeExtraBody(base, opts)
		if err != nil {
			t.Fatal(err)
		}
		for _, private := range []bool{false, true} {
			got, err := mergeRequestOptions(base, opts, private)
			if err != nil || !reflect.DeepEqual(dec(got), dec(want)) || !bytes.Equal(base, orig) {
				t.Fatal("request changed", err)
			}
		}
	}
	if _, err := mergeRequestOptions(base, map[string]any{"thinking": make(chan int)}, true); err == nil {
		t.Fatal("invalid option")
	}
}

func BenchmarkComputerRequestOptions(b *testing.B) {
	base := []byte(`{"model":"demo","messages":["data:image/png;base64,` + strings.Repeat("A", 1<<20) + `"]}`)
	opts := map[string]any{"thinking": map[string]string{"type": "disabled"}}
	for _, v := range []struct {
		name    string
		private bool
	}{{"standard", false}, {"private", true}} {
		b.Run(v.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if _, err := mergeRequestOptions(base, opts, v.private); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func TestComputerWireEncodingMatchesOrdinaryRequests(t *testing.T) {
	reasoning := "text < > 严格"
	for _, msgs := range [][]wireMessage{nil, {}, {
		{Role: "system", Content: "policy\n\"{}"},
		{Role: "assistant", ReasoningContent: &reasoning, ToolCalls: []wireToolCall{{ID: "x", Type: "function", Function: wireFunction{Name: "computer", Arguments: `{"action":"watch"}`}}}},
		{Role: "tool", ToolCallID: "x"},
		{Role: "user", Parts: []wireContentPart{{Type: "text", Text: "\u2028 <>&"}, {Type: "image_url", ImageURL: &wireImageURL{URL: "data:image/png;base64,AB+/="}}}},
	}} {
		want, err := json.Marshal(wireRequest{Model: "m", Messages: msgs, Stream: true})
		if err != nil {
			t.Fatal(err)
		}
		for _, private := range []bool{false, true} {
			got, err := json.Marshal(requestEnvelope[any]{Model: "m", Messages: requestMessages(msgs, private), Stream: true})
			if err != nil || !bytes.Equal(want, got) {
				t.Fatal("request shape drift", err)
			}
		}
	}
}
