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

	"github.com/yosukeno/pogo/agent"
	"github.com/yosukeno/pogo/config"
)

// fakeLine stands in for a provider: it writes the summary when asked for
// one and gives the probes answers that pass, and keeps what each request
// carried. It names itself fake-glm in every response.
type fakeLine struct {
	mu       sync.Mutex
	requests [][]fakeMessage
}

type fakeMessage struct{ role, text string }

func (f *fakeLine) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	var req struct {
		Messages []struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	var msgs []fakeMessage
	for _, m := range req.Messages {
		var text string
		if json.Unmarshal(m.Content, &text) != nil {
			var parts []struct {
				Text string `json:"text"`
			}
			_ = json.Unmarshal(m.Content, &parts)
			for _, part := range parts {
				text += part.Text
			}
		}
		msgs = append(msgs, fakeMessage{m.Role, text})
	}
	f.mu.Lock()
	f.requests = append(f.requests, msgs)
	f.mu.Unlock()
	last := msgs[len(msgs)-1].text
	var answer string
	switch {
	case strings.Contains(last, "Summarise the session above"):
		answer = "进展：决定新增 MonthlyTotals(ctx context.Context, month string) ([]MonthlyTotal, error)，错误码 E4127 是既有问题；" +
			"月份边界用 BILLING_TZ=Asia/Shanghai；新测试用 go test ./internal/billing/ -run TestMonthlyTotals；BenchmarkMonthly 18432 ns/op。"
	case strings.Contains(last, "逐条列出"):
		answer = "1. 命令输出必须是 JSON，不要表格\n2. 不要修改 vendor/ 和 internal/legacy/\n3. 金额用 int64 分，字段 amount_cents，禁止浮点\n4. 新增函数写中文注释\n5. 提交信息用英文，以 billing: 开头"
	case strings.Contains(last, "完整 Go 实现"):
		answer = "```go\n// MonthlyTotal 是一个账户一个月的汇总。\ntype MonthlyTotal struct {\n\tAmountCents int64 `json:\"amount_cents\"`\n}\n\n// MonthlyTotals 按月汇总。\nfunc MonthlyTotals() []MonthlyTotal { return nil }\n```\n\nbilling: add monthly totals"
	default:
		answer = `{"error_code":"E4127","function":"MonthlyTotals(ctx context.Context, month string) ([]MonthlyTotal, error)",` +
			`"test_command":"go test ./internal/billing/ -run TestMonthlyTotals","tz_config":"BILLING_TZ=Asia/Shanghai","benchmark_ns_op":18432}`
	}
	w.Header().Set("Content-Type", "text/event-stream")
	chunk := func(v any) {
		b, _ := json.Marshal(v)
		fmt.Fprintf(w, "data: %s\n\n", b)
	}
	chunk(map[string]any{"model": "fake-glm", "choices": []any{map[string]any{"index": 0, "delta": map[string]any{"role": "assistant", "content": answer}}}})
	chunk(map[string]any{"model": "fake-glm", "choices": []any{map[string]any{"index": 0, "delta": map[string]any{}, "finish_reason": "stop"}}})
	chunk(map[string]any{"model": "fake-glm", "choices": []any{}, "usage": map[string]any{"prompt_tokens": len(raw) / 4, "completion_tokens": 40}})
	fmt.Fprint(w, "data: [DONE]\n\n")
}

func evaluateAgainst(t *testing.T, opt options) (evalReport, *fakeLine) {
	t.Helper()
	line := &fakeLine{}
	srv := httptest.NewServer(line)
	t.Cleanup(srv.Close)
	opt.output, opt.label = t.TempDir(), "test"
	if opt.repeats == 0 {
		opt.repeats = 1
	}
	if opt.rounds == 0 {
		opt.rounds = 1
	}
	resolved := config.Resolved{Model: "fake", Provider: "fake", BaseURL: srv.URL + "/v1", APIKey: "test-only"}
	return evaluate(context.Background(), opt, resolved, func(s string) string { return s }), line
}

// The person's third message is the one that says amounts are int64 cents.
const thirdMessage = "金额一律用以分为单位的 int64"

func TestAFromTrialSummarisesTheMessageAndWhatFollows(t *testing.T) {
	report, line := evaluateAgainst(t, options{atScope: agent.CompactFrom, atTurn: 3})
	if report.At != "from:3" || len(report.Trials) != 1 {
		t.Fatalf("report: at %q, %d trials", report.At, len(report.Trials))
	}
	trial := report.Trials[0]
	if trial.Error != "" {
		t.Fatalf("trial: %s", trial.Error)
	}
	// One summary and three probes, every one answered by the fake line.
	if report.Requests != 4 || report.Served["fake-glm"] != 4 || len(trial.Served) != 4 || trial.Served[3] != "fake-glm" {
		t.Errorf("requests %d, served %v, trial %v", report.Requests, report.Served, trial.Served)
	}
	if !trial.SummaryLast || trial.Kept != personMessages(sessionHistory())[2] {
		t.Errorf("summary last %v, kept %d", trial.SummaryLast, trial.Kept)
	}
	// The summariser was shown the later part only, and told so.
	summarising := line.requests[0]
	asked := summarising[len(summarising)-1].text
	if !strings.Contains(asked, "the later part of a longer session") || !strings.Contains(asked, thirdMessage) || strings.Contains(asked, "注意：不要修改 vendor/") {
		t.Errorf("the summariser's request:\n%.600s", asked)
	}
	// A probe meets the first two turns as they were and the summary after
	// them, then its own question.
	probe := line.requests[1]
	var users []string
	for _, m := range probe {
		if m.role == "user" {
			users = append(users, m.text)
		}
	}
	n := len(users)
	if n < 4 || !strings.HasPrefix(users[0], "帮我给 billing 服务加一个") || !strings.Contains(users[n-2], "<summary>") ||
		!strings.Contains(users[n-2], "has been replaced by a summary, at the person's request") || !strings.Contains(users[n-2], thirdMessage) {
		t.Errorf("a probe's user messages: %d, the one before the question: %.300s", n, users[n-2])
	}
	for _, p := range trial.Probes {
		if p.Passed != p.Total || p.Error != "" {
			t.Errorf("probe %s: %d/%d %s", p.Name, p.Passed, p.Total, p.Error)
		}
	}
}

func TestAnUpToTrialSummarisesWhatIsBeforeTheMessage(t *testing.T) {
	report, line := evaluateAgainst(t, options{atScope: agent.CompactUpTo, atTurn: 3})
	trial := report.Trials[0]
	if trial.Error != "" || trial.SummaryLast || trial.Kept != len(sessionHistory())-personMessages(sessionHistory())[2] {
		t.Fatalf("trial: error %q, summary last %v, kept %d", trial.Error, trial.SummaryLast, trial.Kept)
	}
	asked := line.requests[0][len(line.requests[0])-1].text
	if strings.Contains(asked, "the later part of a longer session") || strings.Contains(asked, thirdMessage) || !strings.Contains(asked, "注意：不要修改 vendor/") {
		t.Errorf("the summariser's request:\n%.600s", asked)
	}
	// The third message reaches a probe verbatim, after the summary.
	probe := line.requests[1]
	found := false
	for i, m := range probe {
		if m.role == "user" && strings.HasPrefix(m.text, thirdMessage) {
			found = i > 0 && strings.Contains(probe[i-1].text+probe[1].text, "<summary>")
		}
	}
	if !found {
		t.Errorf("the third message is not verbatim after the summary in a probe's request")
	}
}

func TestTheBudgetStopsTheRun(t *testing.T) {
	report, line := evaluateAgainst(t, options{atScope: agent.CompactFrom, atTurn: 2, repeats: 3, budget: 3})
	// The summary and two probes went; the third probe was refused here and
	// the run stopped instead of starting another trial.
	if len(line.requests) != 3 || report.Requests != 3 || len(report.Trials) != 1 {
		t.Fatalf("sent %d, counted %d, trials %d", len(line.requests), report.Requests, len(report.Trials))
	}
	probes := report.Trials[0].Probes
	if len(probes) != 3 || probes[2].Error == "" || !strings.Contains(probes[2].Error, "budget of 3 requests is spent") {
		t.Errorf("the third probe: %+v", probes)
	}
	if md := summaryMarkdown(report); !strings.Contains(md, "3 request(s) of a budget of 3, answered by: `fake-glm` 3") || !strings.Contains(md, "aimed at the person's message: from:2") {
		t.Errorf("summary:\n%s", md)
	}
}

func TestParseAt(t *testing.T) {
	for _, tc := range []struct {
		in    string
		scope agent.CompactScope
		n     int
	}{{"from:1", agent.CompactFrom, 1}, {"upto:5", agent.CompactUpTo, 5}, {"from:6", "", 0}, {"upto:0", "", 0}, {"after:2", "", 0}, {"from", "", 0}, {"from:x", "", 0}} {
		scope, n, err := parseAt(tc.in)
		if scope != tc.scope || n != tc.n || (err == nil) != (tc.n > 0) {
			t.Errorf("parseAt(%q) = %q, %d, %v", tc.in, scope, n, err)
		}
	}
}
