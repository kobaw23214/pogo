package web

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yosukeno/pogo/config"
	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/tools"
)

func compatibilityTool() []llm.ToolSchema {
	s := tools.ComputerState{FullDesktop: true, Visual: true, Realtime: true, Continuous: true, Phase: "react", Remaining: 28,
		ExtendedKeyboard: true, Actions: []string{"finish", "observe", "watch", "act"},
		Operations: []string{"invoke", "press", "hotkey", "click", "type", "insert", "double_click", "drag", "right_click", "move", "wheel"},
		View:       &tools.DecisionView{DesktopField: true, TargetWidth: 500, TargetHeight: 328, Refs: map[string]string{"r1x1": "keyboard"}}}
	return []llm.ToolSchema{tools.ComputerDecisionSchema(s)}
}
func demoSession() *Session { return &Session{mgr: &Manager{}, hub: NewHub()} }
func TestComputerModelNegotiation(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var data map[string]any
		if err := json.NewDecoder(r.Body).Decode(&data); err != nil {
			t.Error(err)
			w.WriteHeader(500)
			return
		}
		n := calls.Add(1)
		if data["model"] != "alternate" {
			t.Error("model changed")
		}
		wire, _ := json.Marshal(data["tools"])
		rich := strings.Contains(string(wire), "anyOf")
		if rich != (n == 1) || (data["thinking"] != nil) != (n < 3) {
			t.Errorf("proposal %d rich=%v thinking=%v", n, rich, data["thinking"] != nil)
		}
		if rich {
			w.WriteHeader(400)
			fmt.Fprint(w, `{"error":{"message":"tools.function.parameters invalid, op.anyOf: missing type. private-text"}}`)
			return
		}
		if data["thinking"] != nil {
			w.WriteHeader(422)
			fmt.Fprint(w, `{"error":{"message":"thinking cannot be disabled"}}`)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"done\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
	}))
	defer srv.Close()
	sess := demoSession()
	cfg := config.Resolved{Provider: "custom", Model: "alternate", BaseURL: srv.URL}
	schema := compatibilityTool()
	before, _ := json.Marshal(schema)
	for i := 0; i < 2; i++ {
		c := sess.computerClient(cfg)
		out, err := c.Stream(llm.WithPrivateComputer(t.Context()), "", []llm.Message{llm.UserText("same")}, schema, nil)
		if err != nil || out.Message.Text() != "done" {
			t.Fatal(err, out.StopReason)
		}
	}
	after, _ := json.Marshal(schema)
	if string(before) != string(after) || calls.Load() != 4 {
		t.Fatalf("schema mutated or extra attempts: %d", calls.Load())
	}
	cache := &sess.mgr.computerProfiles
	if p := cache.lookup(computerProfileKey(cfg)); p.state() != "adapted" || !p.portable {
		t.Fatal(p)
	}
	cfg.Model += "2"
	if p := cache.lookup(computerProfileKey(cfg)); p.state() != "unknown" {
		t.Fatal("cross-model hint")
	}
	cfg.Model = "alternate"
	cfg.ExtraBody = map[string]any{"thinking": map[string]any{"type": "enabled"}}
	if p := cache.lookup(computerProfileKey(cfg)); p.state() != "unknown" {
		t.Fatal("cross-config hint")
	}
}
func TestComputerModelRefusalBoundaries(t *testing.T) {
	for _, test := range []struct {
		body, code       string
		status, attempts int
	}{
		{"tools.function.parameters is not a valid json schema", "model_schema", 400, 2},
		{"does not support disabled thinking mode", "model_thinking", 400, 1},
		{"tools are not supported", "model_tools", 400, 1},
		{"image input is not supported", "model_vision", 422, 1},
		{"invalid parameter max_tokens", "model_parameters", 400, 1},
		{"authentication failed", "", 400, 1}, {"maximum context length", "", 400, 1},
		{"tool schema", "", 403, 1}, {"unknown error", "", 400, 1},
	} {
		t.Run(test.body, func(t *testing.T) {
			var count atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				count.Add(1)
				w.WriteHeader(test.status)
				fmt.Fprintf(w, `{"error":{"message":"%s private-data"}}`, test.body)
			}))
			defer srv.Close()
			cfg := config.Resolved{Provider: "test", Model: "fake", BaseURL: srv.URL, ExtraBody: map[string]any{"thinking": map[string]any{"type": "disabled"}}}
			sess := demoSession()
			c := sess.computerClient(cfg)
			_, err := c.Stream(llm.WithPrivateComputer(t.Context()), "", nil, compatibilityTool(), nil)
			if err == nil || llm.ComputerRequestIssue(err) != test.code || strings.Contains(err.Error(), "private-data") || int(count.Load()) != test.attempts {
				t.Fatalf("calls=%d code=%q error=%v", count.Load(), llm.ComputerRequestIssue(err), err)
			}
			p := sess.mgr.computerProfiles.lookup(computerProfileKey(cfg))
			if p.reason != test.code || p.rejected != (test.code != "") {
				t.Fatal(p)
			}
		})
	}
}

// Opt-in, billable integration check. No user data, device or executable
// tool is attached. Exercise the real v11 declaration (including then).
func TestComputerModelLiveCompatibility(t *testing.T) {
	ids := os.Getenv("POGO_LIVE_COMPAT_MODELS")
	if ids == "" {
		t.Skip("opt-in synthetic vision test")
	}
	if _, err := config.Load(); err != nil {
		t.Fatal("catalog unavailable")
	}
	sess := demoSession()
	for _, id := range strings.Split(ids, ",") {
		cfg, err := config.Resolve(id)
		if err != nil || cfg.Model != id || cfg.Placeholder || !cfg.SeesImages {
			t.Fatal("unavailable vision model")
		}
		client := sess.computerClient(cfg)
		ctx, cancel := context.WithTimeout(llm.WithPrivateComputer(t.Context()), 22*time.Second)
		msgs := []llm.Message{{Role: llm.RoleUser, Content: []llm.Block{{Type: llm.BlockText, Text: "Read the four digits in this image. Call computer exactly once with action=finish and text=the digits. No other fields."}, visualProbeImage("4286")}}}
		start := time.Now()
		resp, err := client.Stream(ctx, "Return one computer call.", msgs, compatibilityTool(), nil)
		cancel()
		hint := sess.mgr.computerProfiles.lookup(computerProfileKey(cfg))
		t.Logf("model=%s ms=%d state=%s reason=%s mode=%s", id, time.Since(start).Milliseconds(), hint.state(), hint.reason, resp.StopReason)
		if err != nil {
			t.Error(err)
			continue
		}
		calls := resp.Message.ToolCalls()
		var r tools.ComputerRequest
		if len(calls) != 1 || calls[0].Name != "computer" || json.Unmarshal(calls[0].Input, &r) != nil || r.Action != "finish" || !strings.Contains(r.Text, "4286") {
			t.Error("synthetic readback not confirmed")
		}
	}
}
