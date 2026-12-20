package latencyprobe

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yosukeno/pogo/config"
)

// fakeModel answers every chat-completions request at once and keeps the
// request bodies, so a test can see what each case actually sent.
type fakeModel struct {
	mu     sync.Mutex
	bodies []map[string]any
	fail   func(body map[string]any) bool
}

func (f *fakeModel) handler(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	var body map[string]any
	_ = json.Unmarshal(raw, &body)
	f.mu.Lock()
	f.bodies = append(f.bodies, body)
	fail := f.fail != nil && f.fail(body)
	f.mu.Unlock()
	if fail {
		http.Error(w, `{"error":{"message":"refused for the test"}}`, http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	for _, line := range []string{
		`{"choices":[{"index":0,"delta":{"role":"assistant"}}]}`,
		`{"choices":[{"index":0,"delta":{"content":"你好！"}}]}`,
		`{"choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`,
		`{"choices":[],"usage":{"prompt_tokens":1200,"completion_tokens":5,"prompt_tokens_details":{"cached_tokens":1000},"completion_tokens_details":{"reasoning_tokens":2}}}`,
	} {
		_, _ = io.WriteString(w, "data: "+line+"\n\n")
	}
	_, _ = io.WriteString(w, "data: [DONE]\n\n")
}

func system(body map[string]any) string {
	for _, m := range body["messages"].([]any) {
		msg := m.(map[string]any)
		if msg["role"] == "system" {
			text, _ := msg["content"].(string)
			return text
		}
	}
	return ""
}

func TestProbeSendsEachShapeAndReportsFirstToken(t *testing.T) {
	model := &fakeModel{}
	srv := httptest.NewServer(http.HandlerFunc(model.handler))
	defer srv.Close()

	var progress []string
	report, err := Run(context.Background(), Options{
		Config: config.Resolved{Model: "probe-model", BaseURL: srv.URL + "/v1", MaxTokens: 1024,
			ExtraBody: map[string]any{"tool_stream": true}},
		Rounds: 2, Efforts: []string{"low", " max "}, Cwd: t.TempDir(), Pause: time.Millisecond,
		Progress: func(line string) { progress = append(progress, line) },
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Cases) != 6 || len(model.bodies) != 12 || len(progress) != 12 {
		t.Fatalf("cases = %d, requests = %d, progress lines = %d, want 6, 12, 12", len(report.Cases), len(model.bodies), len(progress))
	}
	// The cases are interleaved: the first six requests are round one, in order.
	bare, prompt, native, text, low, max := model.bodies[0], model.bodies[1], model.bodies[2], model.bodies[3], model.bodies[4], model.bodies[5]

	if system(bare) != "" || bare["tools"] != nil || len(bare["messages"].([]any)) != 1 {
		t.Errorf("the bare question carries more than the question: %v", bare)
	}
	if system(prompt) == "" || prompt["tools"] != nil {
		t.Errorf("the system-prompt case must carry the prompt and no tools")
	}
	declared, _ := native["tools"].([]any)
	if len(declared) < 10 || len(declared) != report.Cases[2].Tools {
		t.Errorf("native case declared %d tools, report says %d, want the default set", len(declared), report.Cases[2].Tools)
	}
	// The text protocol is the point of the fourth case: same tools, no tools field.
	if text["tools"] != nil {
		t.Errorf("the text-protocol case still sent a tools field")
	}
	if !strings.Contains(system(text), `"bash"`) || len(system(text)) <= len(system(native)) {
		t.Errorf("the text-protocol case did not write the declarations into the system prompt")
	}
	if low["reasoning_effort"] != "low" || max["reasoning_effort"] != "max" || low["tool_stream"] != true {
		t.Errorf("effort cases: low = %v, max = %v, tool_stream kept = %v", low["reasoning_effort"], max["reasoning_effort"], low["tool_stream"])
	}
	if native["reasoning_effort"] != nil {
		t.Errorf("a case without an effort must leave the provider default alone")
	}

	for _, c := range report.Cases {
		if c.OK != 2 || c.TTFTMS <= 0 && c.Samples[0].TTFTMS < 0 || c.Input != 1200 {
			t.Errorf("%s: ok = %d, input = %d, samples = %+v", c.Name, c.OK, c.Input, c.Samples)
		}
		if c.Samples[0].Cached != 1000 || c.Samples[0].Stop == "" {
			t.Errorf("%s: sample lost usage or stop reason: %+v", c.Name, c.Samples[0])
		}
	}
	out := FormatText(report)
	for _, want := range []string{"probe-model", "native function calling", "text protocol", "reasoning_effort=low", "Reading:", "Declaring tools natively adds"} {
		if !strings.Contains(out, want) {
			t.Errorf("text report lacks %q:\n%s", want, out)
		}
	}
	if _, err := FormatJSON(report); err != nil {
		t.Errorf("FormatJSON: %v", err)
	}
}

// One shape failing (a provider that rejects a parameter, say) is a finding,
// not a reason to lose the other measurements.
func TestProbeKeepsGoingWhenOneShapeFails(t *testing.T) {
	model := &fakeModel{fail: func(body map[string]any) bool { return body["tools"] != nil }}
	srv := httptest.NewServer(http.HandlerFunc(model.handler))
	defer srv.Close()

	report, err := Run(context.Background(), Options{
		Config: config.Resolved{Model: "m", BaseURL: srv.URL + "/v1", MaxTokens: 256},
		Rounds: 1, Cwd: t.TempDir(), Pause: time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	if report.Cases[0].OK != 1 || report.Cases[1].OK != 1 || report.Cases[3].OK != 1 {
		t.Errorf("the shapes without a tools field must still be measured: %+v", report.Cases)
	}
	if report.Cases[2].OK != 0 || !strings.Contains(report.Cases[2].Samples[0].Error, "refused for the test") {
		t.Errorf("the failed shape must carry the provider's reason: %+v", report.Cases[2].Samples)
	}
	if out := FormatText(report); !strings.Contains(out, "every call failed: ") || strings.Contains(out, "Declaring tools natively adds") {
		t.Errorf("text report must name the failure and skip a comparison it cannot make:\n%s", out)
	}
}

func TestMedianPicksAMeasuredValue(t *testing.T) {
	if got := median([]int64{9, 1, 5, 3}); got != 3 {
		t.Errorf("median of four = %d, want the lower middle value 3", got)
	}
	if got := median(nil); got != 0 {
		t.Errorf("median of nothing = %d, want 0", got)
	}
}
