package web

import (
	"encoding/json"
	"github.com/yosukeno/pogo/llm"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync/atomic"
	"testing"

	"github.com/yosukeno/pogo/config"
)

func TestComputerStrictVisionThinking(t *testing.T) {
	for _, field := range []string{"thinking", "enable_thinking"} {
		base := config.Resolved{Model: "vision", ExtraBody: map[string]any{"custom": 42}, OptionalBody: []string{field, "custom"}}
		override, ok := disableVisionThinking(base, field)
		got := visionProfile(override)
		if !ok || len(base.ExtraBody) != 1 || base.OptionalBody[0] != field || !slices.Equal(got.OptionalBody, []string{"custom"}) || got.ExtraBody["custom"] != 42 {
			t.Fatal("scope or fallback changed", field)
		}
		if field == "enable_thinking" && got.ExtraBody[field] != false || field == "thinking" && got.ExtraBody[field].(map[string]any)["type"] != "disabled" {
			t.Fatal(field)
		}
		if _, ok = disableVisionThinking(got, field); !ok {
			t.Fatal("already disabled")
		}
	}
	for _, field := range []string{"arbitrary", "enable_thinking", "thinking"} {
		if _, ok := disableVisionThinking(config.Resolved{ExtraBody: map[string]any{"reasoning_effort": "high"}}, field); ok {
			t.Fatal(field)
		}
	}
}

func TestComputerNoFallbackToThinking(t *testing.T) {
	var count atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		count.Add(1)
		var body map[string]any
		if json.NewDecoder(r.Body).Decode(&body) != nil || body["enable_thinking"] != false || body["thinking"] != nil {
			t.Error("expected explicit non-thinking wire field")
		}
		w.WriteHeader(400)
		w.Write([]byte(`{"error":{"message":"unsupported parameter enable_thinking"}}`))
	}))
	defer server.Close()
	cfg, ok := disableVisionThinking(config.Resolved{Provider: "test", BaseURL: server.URL, Model: "vision"}, "enable_thinking")
	if !ok {
		t.Fatal("rejected supported switch")
	}
	_, err := demoSession().computerClient(cfg).Stream(llm.WithPrivateComputer(t.Context()), "", nil, compatibilityTool(), nil)
	if err == nil || count.Load() != 1 {
		t.Fatal("explicit non-thinking request fell back", count.Load())
	}
}
