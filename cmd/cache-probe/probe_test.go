package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/yosukeno/pogo/config"
	"github.com/yosukeno/pogo/llm"
)

// prefixCache is a provider that caches the way the real ones are described
// to: it lays a request out in a fixed order of layers, and serves from cache
// the longest prefix it has seen before, in whole blocks.
type prefixCache struct {
	order string // e.g. "TSM"; "fixed" for all-or-nothing on tools and system
	field string // where the hit is reported: "details", "deepseek" or "none"
	model string // the model it says answered; the requested one when empty

	mu     sync.Mutex
	seen   []string
	fixed  map[string]bool
	bodies int
}

const blockBytes = 64 * 4 // 64-token blocks at four bytes a token

func (p *prefixCache) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	var req struct {
		Model    string            `json:"model"`
		Messages []json.RawMessage `json:"messages"`
		Tools    json.RawMessage   `json:"tools"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	var first struct {
		Role    string `json:"role"`
		Content string `json:"content"`
	}
	_ = json.Unmarshal(req.Messages[0], &first)
	system, rest := "", req.Messages
	if first.Role == "system" {
		system, rest = first.Content, req.Messages[1:]
	}
	messages, _ := json.Marshal(rest)
	layers := map[byte]string{'T': string(req.Tools), 'S': system, 'M': string(messages)}

	p.mu.Lock()
	p.bodies++
	order := p.order
	if order == fixedAllOrNothing {
		order = "TSM"
	}
	var prompt strings.Builder
	for i := 0; i < len(order); i++ {
		prompt.WriteString(layers[order[i]])
	}
	text := prompt.String()
	best := 0
	for _, prev := range p.seen {
		n := 0
		for n < len(prev) && n < len(text) && prev[n] == text[n] {
			n++
		}
		best = max(best, n)
	}
	if p.order == fixedAllOrNothing {
		key := layers['T'] + "\x00" + layers['S']
		if p.fixed == nil {
			p.fixed = map[string]bool{}
		}
		if !p.fixed[key] {
			best = 0
		}
		p.fixed[key] = true
	}
	p.seen = append(p.seen, text)
	p.mu.Unlock()

	promptTokens := len(text) / 4
	cached := best / blockBytes * blockBytes / 4
	usage := map[string]any{"prompt_tokens": promptTokens, "completion_tokens": 1}
	switch p.field {
	case "details":
		usage["prompt_tokens_details"] = map[string]any{"cached_tokens": cached}
	case "deepseek":
		usage["prompt_cache_hit_tokens"] = cached
		usage["prompt_cache_miss_tokens"] = promptTokens - cached
	}
	model := p.model
	if model == "" {
		model = req.Model
	}
	w.Header().Set("Content-Type", "text/event-stream")
	chunk := func(v any) {
		b, _ := json.Marshal(v)
		fmt.Fprintf(w, "data: %s\n\n", b)
	}
	chunk(map[string]any{"model": model, "choices": []any{map[string]any{"index": 0, "delta": map[string]any{"role": "assistant", "content": "x"}}}})
	chunk(map[string]any{"model": model, "choices": []any{map[string]any{"index": 0, "delta": map[string]any{}, "finish_reason": "length"}}})
	chunk(map[string]any{"model": model, "choices": []any{}, "usage": usage})
	fmt.Fprint(w, "data: [DONE]\n\n")
}

func probeAgainst(t *testing.T, p *prefixCache, price *llm.Price) *probeReport {
	t.Helper()
	srv := httptest.NewServer(p)
	t.Cleanup(srv.Close)
	cfg := config.Resolved{Model: "probe-model", Provider: "fake", BaseURL: srv.URL + "/v1", APIKey: "test-only"}
	o := options{rounds: 2, historyKB: 24, maxTokens: 1}
	r, err := probe(context.Background(), o, cfg, price, "命令行参数", nil)
	if err != nil {
		t.Fatal(err)
	}
	if want := o.rounds * len(steps); p.bodies != want || len(r.Samples) != want {
		t.Fatalf("sent %d requests and kept %d samples, want %d", p.bodies, len(r.Samples), want)
	}
	return r
}

// Whatever order a provider uses, the probe has to find it, and say what
// appending a tool costs there.
func TestProbeFindsTheLayerOrder(t *testing.T) {
	for _, tc := range []struct {
		order, field string
		append       string
	}{
		// GLM and Kimi: tools first. A tool appended at the end of the list
		// is in front of the system prompt and the history, so both go.
		{"TSM", "details", appendRereadsHistory},
		// The order a DeepSeek line was seen to behave like: the system
		// prompt first, the tools after the messages.
		{"SMT", "deepseek", appendKeepsHistory},
		{"STM", "details", appendRereadsHistory},
		// A line that loses everything on any change to the fixed part.
		{fixedAllOrNothing, "details", appendRereadsHistory},
	} {
		t.Run(tc.order, func(t *testing.T) {
			r := probeAgainst(t, &prefixCache{order: tc.order, field: tc.field}, nil)
			if len(r.Warnings) > 0 {
				t.Errorf("warnings on a well-behaved provider: %v", r.Warnings)
			}
			if r.Order != tc.order {
				t.Errorf("order = %q, want %q; fits %+v", r.Order, tc.order, r.Fits)
			}
			if r.Append.Verdict != tc.append {
				t.Errorf("appending a tool: %s (re-read %.0f of %.0f history tokens), want %s",
					r.Append.Verdict, r.Append.RereadTokens, r.Append.HistoryTokens, tc.append)
			}
			if r.Reach < 0.95 {
				t.Errorf("an identical request kept %.2f", r.Reach)
			}
			if c := r.Steps[0]; c.Step != stepCold || c.Cached != 0 {
				t.Errorf("the first request of a round found something cached: %+v", c)
			}
			// The second round is cold again: its prefix is its own.
			for _, s := range r.Samples {
				if s.Round == 2 && s.Step == stepCold && s.Cached != 0 {
					t.Errorf("round 2 opened on a cached prefix: %+v", s)
				}
			}
			text := r.text()
			if !strings.Contains(text, orderLabel(tc.order)) || !strings.Contains(text, appendVerdictText[tc.append]) {
				t.Errorf("the report does not state the finding:\n%s", text)
			}
		})
	}
}

func TestProbePricesTheAppend(t *testing.T) {
	r := probeAgainst(t, &prefixCache{order: "TSM", field: "details"}, &llm.Price{Input: 4, CacheRead: 0.4})
	if r.Price == nil || math64(r.Price.Ratio) != 10 {
		t.Fatalf("price = %+v, want a ratio of 10", r.Price)
	}
	if r.Append.ExtraCost <= 0 || r.Append.CachedCost <= 0 || r.Append.ExtraCost/r.Append.CachedCost < 5 {
		t.Errorf("append cost %+v: re-reading most of a request at ten times the cached rate should cost several cached requests", r.Append)
	}
	if text := r.text(); !strings.Contains(text, "新读取是缓存读取的 10.0 倍") || !strings.Contains(text, "相当于这个请求全部命中时的") {
		t.Errorf("the report does not price the append:\n%s", text)
	}

	free := probeAgainst(t, &prefixCache{order: "TSM", field: "details"}, &llm.Price{Input: 4, CacheRead: 0})
	if !strings.Contains(free.text(), "缓存读取不收费") {
		t.Errorf("free cached reads are not said to be free:\n%s", free.text())
	}
	none := probeAgainst(t, &prefixCache{order: "TSM", field: "details"}, nil)
	if !strings.Contains(none.text(), "没有价格。用 -price-input 和 -price-cached") {
		t.Errorf("a missing price is not said to be missing:\n%s", none.text())
	}
}

func math64(f float64) float64 { return float64(int64(f*1000+0.5)) / 1000 }

// What the probe must not mistake for a finding.
func TestProbeWarnsInsteadOfGuessing(t *testing.T) {
	silent := probeAgainst(t, &prefixCache{order: "TSM", field: "none"}, nil)
	if silent.Order != "" || silent.Append.Verdict != appendUnknown || !strings.Contains(strings.Join(silent.Warnings, "\n"), "没有缓存命中的数字") {
		t.Errorf("a line that reports no cache figure: order %q, append %s, warnings %v", silent.Order, silent.Append.Verdict, silent.Warnings)
	}

	other := probeAgainst(t, &prefixCache{order: "TSM", field: "details", model: "another-model"}, nil)
	if !strings.Contains(strings.Join(other.Warnings, "\n"), "服务商说回答的模型是 another-model") {
		t.Errorf("a different answering model is not reported: %v", other.Warnings)
	}
}

func TestParseReplyReadsEveryKnownField(t *testing.T) {
	for _, tc := range []struct {
		name, body, field string
		prompt, cached    int64
	}{
		{"openai", `data: {"model":"m","choices":[]}` + "\n\n" + `data: {"choices":[],"usage":{"prompt_tokens":100,"prompt_tokens_details":{"cached_tokens":64}}}` + "\n\ndata: [DONE]\n\n",
			"prompt_tokens_details.cached_tokens", 100, 64},
		{"deepseek", `data: {"usage":{"prompt_tokens":100,"prompt_cache_hit_tokens":90,"prompt_cache_miss_tokens":10}}` + "\n\n",
			"prompt_cache_hit_tokens", 100, 90},
		{"moonshot", `data: {"usage":{"prompt_tokens":100,"cached_tokens":30}}` + "\n\n", "cached_tokens", 100, 30},
		{"not streamed", `{"model":"m","usage":{"prompt_tokens":100,"prompt_tokens_details":{"cached_tokens":0}}}`,
			"prompt_tokens_details.cached_tokens", 100, 0},
		{"null is not zero", `data: {"usage":{"prompt_tokens":100,"prompt_tokens_details":{"cached_tokens":null}}}` + "\n\n", "", 100, 0},
		{"no usage", `data: {"choices":[]}` + "\n\n", "", 0, 0},
	} {
		got := parseReply([]byte(tc.body))
		if got.Field != tc.field || got.Prompt != tc.prompt || got.Cached != tc.cached {
			t.Errorf("%s: %+v, want field %q prompt %d cached %d", tc.name, got, tc.field, tc.prompt, tc.cached)
		}
	}
	if got := parseReply([]byte(`data: {"model":"answering","usage":{"prompt_tokens":1}}` + "\n\n")); got.Model != "answering" {
		t.Errorf("answering model = %q", got.Model)
	}
}

// Nothing of the machine the probe runs on goes into the request, and every
// round's prefix is its own.
func TestBaseRequestIsFixedAndOwnsItsPrefix(t *testing.T) {
	a, b := baseRequest("aaaa", 24<<10), baseRequest("bbbb", 24<<10)
	if !strings.HasPrefix(a.system, "[cache-probe aaaa]") || !strings.HasPrefix(a.tools[0].Description, "[cache-probe aaaa]") {
		t.Errorf("the nonce does not open the system prompt and the first tool: %q / %q", a.system[:40], a.tools[0].Description[:40])
	}
	if !strings.Contains(a.system, "working directory: "+workdir) {
		t.Error("the system prompt does not name the fixed working directory")
	}
	if strings.Replace(a.system, "aaaa", "bbbb", 1) != b.system {
		t.Error("two rounds' system prompts differ by more than the nonce")
	}
	ha, _ := llm.HistoryFingerprints(a.history, -1)
	hb, _ := llm.HistoryFingerprints(b.history, -1)
	if ha != hb {
		t.Error("the generated history is not the same in every round")
	}
	if n := len(a.history); n < 10 || a.history[n-1].Text() != lastQuestion {
		t.Errorf("history of %d messages ending %q", n, a.history[n-1].Text())
	}
	// Each step changes the one thing it says, and leaves the base alone.
	before := llm.ToolsFingerprint(a.tools)
	for _, s := range steps {
		s.build(a)
	}
	if llm.ToolsFingerprint(a.tools) != before {
		t.Error("a step changed the base request it was built from")
	}
	edited := steps[7].build(a)
	if steps[7].name != stepToolEdited || !strings.HasPrefix(edited.tools[0].Description, "[cache-probe aaaa] (edited) ") {
		t.Errorf("tool_edited: %q", edited.tools[0].Description[:40])
	}
}
