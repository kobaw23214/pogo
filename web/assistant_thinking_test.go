package web

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"testing"

	"github.com/yosukeno/pogo/config"
	"github.com/yosukeno/pogo/llm"
)

// thinkingProvider is a provider that answers every request with a short
// reply, or refuses the ones that switch thinking off the way Aliyun refused
// glm-5.3's (r56, 2026-11-14), word for word. It keeps what each request said
// about thinking.
type thinkingProvider struct {
	mu       sync.Mutex
	thinking []any // each request's "thinking" field, nil when absent
}

func (p *thinkingProvider) server(t *testing.T, refuseOff bool) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(raw, &body)
		p.mu.Lock()
		p.thinking = append(p.thinking, body["thinking"])
		p.mu.Unlock()
		if off, _ := body["thinking"].(map[string]any); refuseOff && off != nil && off["type"] == "disabled" {
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprint(w, `{"error":{"code":"invalid_parameter_error","message":"The value of the enable_thinking parameter is restricted to True.","type":"invalid_request_error"}}`)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"好的。\"},\"finish_reason\":null}]}\n\n"+
			"data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":7,\"completion_tokens\":2}}\n\n"+
			"data: [DONE]\n\n")
	}))
	t.Cleanup(srv.Close)
	return srv
}

func (p *thinkingProvider) offCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	n := 0
	for _, v := range p.thinking {
		if m, _ := v.(map[string]any); m != nil && m["type"] == "disabled" {
			n++
		}
	}
	return n
}

// realClientHarness runs the web layer with its own model client against srv:
// the production path from a resolved configuration to the request.
func realClientHarness(t *testing.T, srv *httptest.Server) *harness {
	return newHarness(t, scriptedTurns(textTurn("unused")), func(c *Config) {
		var err error
		if c.Cwd, err = filepath.EvalSymlinks(c.Cwd); err != nil {
			t.Fatal(err)
		}
		if c.SessionDir, err = filepath.EvalSymlinks(c.SessionDir); err != nil {
			t.Fatal(err)
		}
		config.SetProvidersForTest(map[string]config.Provider{
			"kimi": {Name: "kimi", BaseURL: srv.URL, KeyEnv: "KIMI_API_KEY"},
		})
		c.NewClient = nil
	})
}

// The r56 failure: the dispatcher switches thinking off, the provider refuses
// that for this model, and every message to the assistant failed. Switching
// thinking off is an optimization: the request goes again without it and the
// dispatcher answers. The refusal is remembered, so the next message does not
// try again.
func TestTheDispatcherAnswersWhereThinkingCannotBeSwitchedOff(t *testing.T) {
	p := &thinkingProvider{}
	srv := p.server(t, true)
	h := realClientHarness(t, srv)
	a := createStudioAgent(t, h, "Assistant", "", "ready")
	router := ensureRouter(t, h, a.ID)

	if end := studioAsk(t, h, router, "你好"); end.EndReason != "completed" {
		t.Fatalf("the dispatcher's run ended %q: %+v", end.EndReason, end)
	}
	if n := p.offCount(); n != 1 {
		t.Errorf("requests that switched thinking off = %d, want the one that was refused", n)
	}
	if !llm.FieldRefused(srv.URL, "k3", "thinking") {
		t.Error("the refusal was not remembered")
	}
	if end := studioAsk(t, h, router, "再说一次"); end.EndReason != "completed" {
		t.Fatalf("the second run ended %q", end.EndReason)
	}
	if n := p.offCount(); n != 1 {
		t.Errorf("requests that switched thinking off = %d after the second message, want still 1", n)
	}
}

// Where switching thinking off is accepted (Zhipu's own endpoint), nothing
// changes: the dispatcher asks with thinking off and nothing is sent twice.
func TestTheDispatcherStillSwitchesThinkingOffWhereItIsAccepted(t *testing.T) {
	p := &thinkingProvider{}
	srv := p.server(t, false)
	h := realClientHarness(t, srv)
	a := createStudioAgent(t, h, "Assistant", "", "ready")
	router := ensureRouter(t, h, a.ID)
	if end := studioAsk(t, h, router, "你好"); end.EndReason != "completed" {
		t.Fatalf("the dispatcher's run ended %q", end.EndReason)
	}
	if n := p.offCount(); n < 1 {
		t.Errorf("the dispatcher did not switch thinking off")
	}
	if llm.FieldRefused(srv.URL, "k3", "thinking") {
		t.Error("an accepted switch was recorded as refused")
	}
}

// A thinking setting the model's configuration names is the configuration's:
// the dispatcher does not override it.
func TestTheDispatcherKeepsAConfiguredThinkingSetting(t *testing.T) {
	router := &studioAssistantRole{Role: assistantRoleRouter}
	for _, field := range []string{"thinking", "enable_thinking"} {
		value := any(true)
		if field == "thinking" {
			value = map[string]any{"type": "enabled"}
		}
		cfg := config.Resolved{Model: "glm-5.3", BaseURL: "https://example.invalid/v1", ExtraBody: map[string]any{field: value, "reasoning_effort": "high"}}
		got := applyStudioEffortFor(cfg, router)
		if fmt.Sprint(got.ExtraBody) != fmt.Sprint(cfg.ExtraBody) || len(got.OptionalBody) != 0 {
			t.Errorf("%s configured: the dispatcher sent %v (optional %v), want the configuration as it is", field, got.ExtraBody, got.OptionalBody)
		}
	}
	got := applyStudioEffortFor(config.Resolved{Model: "glm-5.3", BaseURL: "https://example.invalid/v1"}, router)
	if off, _ := got.ExtraBody["thinking"].(map[string]any); off == nil || off["type"] != "disabled" || fmt.Sprint(got.OptionalBody) != "[thinking]" {
		t.Errorf("nothing configured: %v, optional %v; want thinking off, and optional", got.ExtraBody, got.OptionalBody)
	}
}

// A request the provider refuses (400) is not a connection problem. The run's
// end says which status the provider answered, so the page does not say it
// could not reach the model service; the snapshot keeps it for a reload.
func TestARefusedRequestEndsWithTheProvidersStatus(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		fmt.Fprint(w, `{"error":{"code":"invalid_parameter_error","message":"max_tokens is too large","type":"invalid_request_error"}}`)
	}))
	t.Cleanup(srv.Close)
	h := realClientHarness(t, srv)
	sid := h.createSession()
	s := h.start(sid, "你好")
	defer s.close()
	end := s.wait(t, EvRunEnd)
	if end.EndReason != "transport_error" || end.HTTPStatus != http.StatusBadRequest || end.Error == "" {
		t.Fatalf("run_end = reason %q, status %d, error %q; want the provider's 400 with its words", end.EndReason, end.HTTPStatus, end.Error)
	}
	waitIdle(t, h, sid)
	if run := h.session(sid).Hub().Snapshot().Run; run.HTTPStatus != http.StatusBadRequest {
		t.Errorf("snapshot run = %+v; want the status kept", run)
	}
}
