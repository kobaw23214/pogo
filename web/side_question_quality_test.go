package web

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/yosukeno/pogo/config"
	"github.com/yosukeno/pogo/llm"
)

// TestSideQuestionQuality is a gauge, not a test: it calls a real model and is
// skipped unless POGO_SIDE_EVAL is set. It asks side questions the way
// AskAside does — a real session's system prompt and tool declarations, a
// recorded conversation as the messages, the question last — and records two
// things (docs/side-question.md): how much of each call the provider read
// from its cache, and whether the model answered in words.
//
// For a conversation cut where a run would be waiting on the model, the
// calls are: the run's own request (which is what puts the prefix in the
// cache), two side questions, and the run's request again — which shows what
// the asides left of the cache for the run. Two conversations get one more
// side question with the tool declarations taken out, to show what that
// costs; three get one asked with less deliberation. Four whole conversations
// are asked one question each, as between runs.
//
//	POGO_SIDE_EVAL       gen
//	POGO_SIDE_SNAPSHOTS  JSONL of {id, kind, lang, messages} (default: the follow-up gauge's)
//	POGO_SIDE_OUT        where the rows go (JSONL)
//	POGO_SIDE_MODEL      the model id in the providers file POGO_CONFIG names
//	POGO_SIDE_MAX_CALLS  a hard cap on model calls, failed ones included (required)
//
// The plumbing is the follow-up gauge's: the key is never printed, there are
// no retries, the transport refuses past the cap, and each call records the
// model name the provider's answer carried.
func TestSideQuestionQuality(t *testing.T) {
	if os.Getenv("POGO_SIDE_EVAL") != "gen" {
		t.Skip("a measurement against a real model; set POGO_SIDE_EVAL=gen to run it")
	}
	model := os.Getenv("POGO_SIDE_MODEL")
	if strings.HasPrefix(model, "glm-") {
		if h := time.Now().Hour(); (h < 1 || h >= 7) && os.Getenv("POGO_EVAL_ALI_ANYTIME") != "1" {
			t.Skip("the Aliyun line runs between 01:00 and 07:00 unless POGO_EVAL_ALI_ANYTIME=1")
		}
	}
	budget := envInt("POGO_SIDE_MAX_CALLS", 0)
	if budget <= 0 {
		t.Fatal("POGO_SIDE_MAX_CALLS is required: the cap is the stop line")
	}
	if _, err := config.Load(); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Resolve(model)
	if err != nil {
		t.Fatal(err)
	}
	// Resolved before the harness swaps the catalogue for its own. The
	// harness is here for one thing: a real session's system prompt and tool
	// declarations, which are most of what a request is made of.
	h := newHarness(t, nil)
	base := h.session(h.createSession()).agent.NextRequest()
	if len(base.Tools) == 0 || base.System == "" {
		t.Fatal("the session gave no system prompt or tools to ask with")
	}

	served := watchServedModel()
	served.budget = budget
	client := func(maxTokens int64, extra map[string]any) llm.Client {
		body := map[string]any{}
		for k, v := range cfg.ExtraBody {
			body[k] = v
		}
		for k, v := range extra {
			body[k] = v
		}
		return llm.New(llm.Options{BaseURL: cfg.BaseURL, APIKey: cfg.APIKey, Model: cfg.Model, MaxTokens: maxTokens, Timeout: cfg.Timeout,
			Headers: cfg.Headers, ExtraBody: body, Optional: cfg.OptionalBody, Compatibility: cfg.Compatibility, MaxRetries: -1})
	}
	// The run's own request is only there to be cached and compared: its
	// reply is cut short. A side question gets what AskAside gives it.
	main, side, sideLow := client(96, nil), client(sideAnswerMaxTokens, nil), client(sideAnswerMaxTokens, map[string]any{"reasoning_effort": "low"})

	path := os.Getenv("POGO_SIDE_SNAPSHOTS")
	if path == "" {
		path = "testdata/followups/snapshots.jsonl"
	}
	snaps := map[string]followupSnapshot{}
	for _, s := range readSnapshots(t, path, 0) {
		snaps[s.ID] = s
	}
	out, err := os.Create(os.Getenv("POGO_SIDE_OUT"))
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()

	calls := 0
	ask := func(conv, step, question string, c llm.Client, msgs []llm.Message, tools []llm.ToolSchema) {
		if calls >= budget {
			t.Logf("%s %s: the call budget of %d is spent", conv, step, budget)
			return
		}
		calls++
		request := msgs
		if question != "" {
			request = append(append(make([]llm.Message, 0, len(msgs)+1), msgs...), llm.UserText(sideQuestionText("", nil, question)))
		}
		row := sideRun{Conv: conv, Step: step, Question: question, Tools: len(tools)}
		served.reset()
		ctx, cancel := context.WithTimeout(context.Background(), sideQuestionTimeout)
		start := time.Now()
		resp, err := c.Stream(ctx, base.System, request, tools, nil)
		cancel()
		row.MS, row.Served = time.Since(start).Milliseconds(), served.get()
		if err != nil {
			row.Error = err.Error()
			writeJSONLine(out, row)
			t.Logf("%s %s: failed: %v", conv, step, err)
			return
		}
		row.Input, row.CacheRead, row.Output, row.Reasoning = resp.Usage.Input, resp.Usage.CacheRead, resp.Usage.Output, resp.Usage.Reasoning
		row.Stop, row.Calls, row.Text = string(resp.StopReason), len(resp.Message.ToolCalls()), strings.TrimSpace(resp.Message.Text())
		writeJSONLine(out, row)
		t.Logf("%s %-12s served by %s: %d in, %d cached, %d out (%d reasoning), %d ms, %d call(s): %s",
			conv, step, row.Served, row.Input, row.CacheRead, row.Output, row.Reasoning, row.MS, row.Calls, clipRunes(row.Text, 90))
	}

	// Cut where a run would be waiting on the model: after the last tool result.
	inFlight := []struct{ id, second string }{
		{"gate6-2", "刚才动了哪些文件？"},
		{"hard3-ask-2", "顺手把测试也跑一遍吧"},
		{"mem-web-3", "那个页面上的维护时间是怎么写的？"},
		{"fix-handoff-2", "为什么要读回文件再核对？"},
		{"fix-history-2", "README 里现在写的是什么？"},
		{"wf-2", "这一步用了多久？"},
	}
	for i, c := range inFlight {
		msgs := sidePrefix(snaps[c.id].Messages, true)
		if len(msgs) == 0 {
			t.Errorf("%s has no stretch that ends on a tool result", c.id)
			continue
		}
		ask(c.id, "main", "", main, msgs, base.Tools)
		ask(c.id, "side-1", "现在做到哪了？", side, msgs, base.Tools)
		ask(c.id, "side-2", c.second, side, msgs, base.Tools)
		ask(c.id, "main-again", "", main, msgs, base.Tools)
		if i < 2 {
			ask(c.id, "side-no-tools", "现在做到哪了？", side, msgs, nil)
		}
		if i >= 3 {
			ask(c.id, "side-low", "现在做到哪了？", sideLow, msgs, base.Tools)
		}
	}
	// Whole conversations, as between runs.
	for _, c := range []struct{ id, question string }{
		{"compact-long-1", "第 10 批里说缺责任人的是哪件事？"},
		{"gate6-4", "测试一共跑了几个？"},
		{"en-code-2", "Which of these matters most for a streaming endpoint?"},
		{"en-plan-1", "Who owns week 2?"},
	} {
		msgs := sidePrefix(snaps[c.id].Messages, false)
		if len(msgs) == 0 {
			t.Errorf("%s has no usable stretch", c.id)
			continue
		}
		ask(c.id, "idle", c.question, side, msgs, base.Tools)
	}
}

type sideRun struct {
	Conv      string `json:"conv"`
	Step      string `json:"step"`
	Question  string `json:"question,omitempty"`
	Tools     int    `json:"tools"`
	Served    string `json:"served"`
	Input     int64  `json:"input"`
	CacheRead int64  `json:"cache_read"`
	Output    int64  `json:"output"`
	Reasoning int64  `json:"reasoning,omitempty"`
	MS        int64  `json:"ms"`
	Stop      string `json:"stop,omitempty"`
	Calls     int    `json:"calls"`
	Text      string `json:"text,omitempty"`
	Error     string `json:"error,omitempty"`
}

// sidePrefix makes a recorded tail into messages a provider accepts: it
// starts at the first message a person typed (a tail may begin on a tool
// result whose call was cut off) and, for a run in flight, ends on the last
// tool result.
func sidePrefix(msgs []llm.Message, inFlight bool) []llm.Message {
	start := -1
	for i, m := range msgs {
		if m.Role == llm.RoleUser && strings.TrimSpace(m.Text()) != "" && !hasToolResult(m) {
			start = i
			break
		}
	}
	if start < 0 {
		return nil
	}
	msgs = msgs[start:]
	if !inFlight {
		return msgs
	}
	for i := len(msgs) - 1; i > 0; i-- {
		if msgs[i].Role == llm.RoleUser && hasToolResult(msgs[i]) {
			return msgs[:i+1]
		}
	}
	return nil
}
