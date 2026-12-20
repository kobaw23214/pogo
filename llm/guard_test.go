package llm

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
)

// stream feeds text to a guard in small deltas, as a provider streams it, and
// returns the first cut, what was kept, and what the caller was shown.
func stream(g *StreamGuard, text string, size int) (cut *Cut, kept, shown string) {
	w := newGuardWatch(g, true)
	var b strings.Builder
	at := 0
	r := []rune(text)
	for i := 0; i < len(r); i += size {
		b.WriteString(string(r[i:min(i+size, len(r))]))
		v := w.onText(b.String())
		if v.cut != nil {
			return v.cut, b.String()[:v.keep], b.String()[:at]
		}
		at = max(at, v.show)
	}
	v := w.finish(b.String())
	if v.cut != nil {
		return v.cut, b.String()[:v.keep], b.String()[:at]
	}
	return nil, b.String(), b.String()
}

func everything() *StreamGuard { return &StreamGuard{RoleLines: true, Repetition: true} }

// The 11-19 reply: after "等待。" over and over, a line in the user's voice,
// and the work it went on to do.
const invented = "后台任务已挂起，3 分钟后自动回报。\n\n稍候，任务完成时会自动通知。\n\nUser: 查一下任务 schedule:2a6ba931 的当前状态\n\nThe user asks again to check the status."

func TestARoleLineEndsTheReplyBeforeIt(t *testing.T) {
	for _, size := range []int{1, 3, 7, 50} {
		cut, kept, shown := stream(everything(), invented, size)
		if cut == nil || cut.Kind != CutRoleLine || !strings.HasPrefix(cut.Dropped, "User:") {
			t.Fatalf("size %d: cut = %+v; want the role line", size, cut)
		}
		if strings.Contains(kept, "User") || !strings.Contains(kept, "稍候") {
			t.Errorf("size %d: kept %q; want the text before the role line", size, kept)
		}
		if strings.Contains(shown, "Us") {
			t.Errorf("size %d: the caller was shown %q; a line that may be another speaker's is held back", size, shown)
		}
	}
	zh := "我先看一下。\n\n用户：好的，再帮我查一下金价\n\n好的。"
	if cut, kept, _ := stream(everything(), zh, 2); cut == nil || cut.Kind != CutRoleLine || kept != "我先看一下。\n\n" {
		t.Errorf("用户： line: cut %+v, kept %q", cut, kept)
	}
}

// What is not a role line: one in a code block, one in a list or a quote, a
// key in a block of settings, a line that only begins like one, the reply's
// own first line.
func TestWhatIsNotARoleLine(t *testing.T) {
	for name, text := range map[string]string{
		"in a code block":     "例子：\n\n```\n\nUser: hi\nAssistant: hello\n```\n\n就这样。",
		"in a list":           "对话里有两种角色：\n\n- User: 提问的人\n- Assistant: 回答的人",
		"in a quote":          "原话是：\n\n> User: 我要退款",
		"bold":                "说明：\n\n**User:** 提问的人",
		"a block of settings": "连接参数如下：\nHost: example.com\nUser: admin\nPort: 22",
		"only the beginning":  "注意：\n\nUsers can log in twice.\n\nHumans read this.",
		"the first line":      "User: 这是文件里的第一行，照抄给你看。",
		"lower case":          "配置：\n\nuser: admin",
	} {
		if cut, kept, shown := stream(everything(), text, 3); cut != nil || kept != text || shown != text {
			t.Errorf("%s: cut %+v, kept %q, shown %q; want it left alone", name, cut, kept, shown)
		}
	}
}

// A loop: one unit with letters, over and over to the end of the text.
func TestALoopIsCut(t *testing.T) {
	loop := "后台任务已挂起。\n\n请稍候。" + strings.Repeat("等待。等待。等待。等待通知。", 12)
	cut, _, _ := stream(everything(), loop, 4)
	if cut == nil || cut.Kind != CutRepetition || cut.Thinking {
		t.Fatalf("cut = %+v; want the loop cut as repetition", cut)
	}
	g := everything()
	g.EndOnRepetition = true
	cut, kept, _ := stream(g, loop, 4)
	if cut == nil || cut.Kind != CutRepetition || strings.Count(kept, "等待") > 4 || !strings.Contains(kept, "请稍候") {
		t.Errorf("EndOnRepetition: cut %+v, kept %q; want the text before the loop", cut, kept)
	}
	english := "Checking now. " + strings.Repeat("Waiting for the task. ", 8)
	if cut, _, _ := stream(everything(), english, 5); cut == nil {
		t.Error("an English loop was not cut")
	}
}

// What is not a loop: repeated lines in a code block, a table, rules, a
// numbered list, a laugh, ordinary prose.
func TestWhatIsNotALoop(t *testing.T) {
	rows := strings.Repeat("| 2025-03 | 张三 | 12 |\n| 2025-04 | 李四 | 15 |\n", 3)
	for name, text := range map[string]string{
		"lines in a code block": "输出：\n\n```\n" + strings.Repeat("ok ok ok\n", 40) + "```\n",
		"an open code block":    "输出：\n\n```\n" + strings.Repeat("retry 1\n", 40),
		"a table":               "| 月份 | 姓名 | 次数 |\n| --- | --- | --- |\n" + rows,
		"rules":                 "上一节\n\n" + strings.Repeat("=", 120) + "\n\n" + strings.Repeat("-", 120),
		"a numbered list":       "步骤：\n1. 下载安装包\n2. 下载依赖\n3. 下载配置\n4. 下载数据\n5. 下载模型\n6. 下载日志",
		"a laugh":               strings.Repeat("哈", 200),
		"numbers":               strings.Repeat("0, ", 80),
		"prose": "黄金价格今天小幅上涨，主源 gold-api 返回 3721.65 美元/盎司，备源 goldprice.org 返回的数字一致。" +
			"三分钟后的价格会在后台任务结束时作为一条新消息送来，到时候我会把两个时刻的价格放在一起对比。",
	} {
		if cut, _, _ := stream(everything(), text, 6); cut != nil {
			t.Errorf("%s: cut %+v; want it left alone", name, cut)
		}
	}
}

// A loop in the reasoning is cut too, and reported as the reasoning's.
func TestALoopInTheReasoningIsCut(t *testing.T) {
	w := newGuardWatch(everything(), true)
	var b strings.Builder
	var cut *Cut
	for i := 0; i < 40 && cut == nil; i++ {
		b.WriteString("Wait, let me re-check the quoting. ")
		cut = w.onThinking(b.String())
	}
	if cut == nil || !cut.Thinking || cut.Kind != CutRepetition {
		t.Fatalf("cut = %+v; want the reasoning's loop", cut)
	}
}

// A reply told to end that goes on writing is ended inside its budget, at the
// last sentence end.
func TestABudgetEndsTheReplyAtASentence(t *testing.T) {
	g := &StreamGuard{TextBudget: 40}
	text := "后台任务已经开始，三分钟后会自动回报黄金价格。在这之前我先说明一下数据源的情况：主源是 gold-api，备源是 goldprice.org，两者都已经验证可用。"
	cut, kept, _ := stream(g, text, 5)
	if cut == nil || cut.Kind != CutTextBudget {
		t.Fatalf("cut = %+v; want the budget", cut)
	}
	if kept != "后台任务已经开始，三分钟后会自动回报黄金价格。" {
		t.Errorf("kept %q; want the text up to the last sentence end inside the budget", kept)
	}
	if cut, _, _ := stream(g, "后台任务已经开始。", 5); cut != nil {
		t.Errorf("a short reply was cut: %+v", cut)
	}
}

// guardServer streams the given text deltas, then a tool call, and keeps
// every request body.
func guardServer(t *testing.T, deltas []string, refuseStop bool) (*httptest.Server, func() []map[string]any) {
	t.Helper()
	var mu sync.Mutex
	var bodies []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(raw, &body)
		mu.Lock()
		bodies = append(bodies, body)
		mu.Unlock()
		if _, ok := body["stop"]; ok && refuseStop {
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprint(w, `{"error":{"message":"Invalid parameter: stop is not supported","type":"invalid_request_error"}}`)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		frame := func(v any) {
			raw, _ := json.Marshal(v)
			fmt.Fprintf(w, "data: %s\n\n", raw)
		}
		for _, d := range deltas {
			frame(map[string]any{"choices": []any{map[string]any{"index": 0, "delta": map[string]any{"content": d}}}})
		}
		frame(map[string]any{"choices": []any{map[string]any{"index": 0, "delta": map[string]any{"tool_calls": []any{map[string]any{
			"index": 0, "id": "call_1", "type": "function", "function": map[string]any{"name": "bash", "arguments": `{"command":"grep -r 2a6ba931 /"}`},
		}}}}}})
		frame(map[string]any{"choices": []any{map[string]any{"index": 0, "delta": map[string]any{}, "finish_reason": "tool_calls"}}})
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	t.Cleanup(srv.Close)
	return srv, func() []map[string]any { mu.Lock(); defer mu.Unlock(); return append([]map[string]any(nil), bodies...) }
}

func chunks(s string, size int) []string {
	var out []string
	r := []rune(s)
	for i := 0; i < len(r); i += size {
		out = append(out, string(r[i:min(i+size, len(r))]))
	}
	return out
}

var bashSchema = []ToolSchema{{Name: "bash", Description: "run", InputSchema: map[string]any{"type": "object"}}}

// The client cuts a streaming reply at a role line: the reply ends as an end
// of turn with the text before the line, the tool call after it never comes
// back, and the caller was never shown the line.
func TestTheClientCutsAReplyAtARoleLine(t *testing.T) {
	var logged []string
	logCut = func(format string, args ...any) { logged = append(logged, fmt.Sprintf(format, args...)) }
	t.Cleanup(func() { logCut = func(string, ...any) {} })
	srv, _ := guardServer(t, chunks(invented, 4), false)
	var shown strings.Builder
	ctx := WithStreamGuard(context.Background(), everything())
	resp, err := New(Options{BaseURL: srv.URL, APIKey: "k", Model: "m"}).Stream(ctx, "sys", []Message{UserText("hi")}, bashSchema, func(d Delta) {
		if d.Kind == DeltaText {
			shown.WriteString(d.Text)
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	if resp.StopReason != StopEndTurn || resp.Cut == nil || resp.Cut.Kind != CutRoleLine || len(resp.Message.ToolCalls()) != 0 {
		t.Fatalf("resp = %+v; want an end of turn cut at the role line, no tool call", resp)
	}
	if text := resp.Message.Text(); strings.Contains(text, "User") || !strings.HasSuffix(text, "会自动通知。") {
		t.Errorf("text = %q", text)
	}
	if strings.Contains(shown.String(), "User") || strings.TrimSpace(shown.String()) != resp.Message.Text() {
		t.Errorf("shown %q; want the kept text and nothing of the line after it", shown.String())
	}
	if len(logged) != 1 || !strings.Contains(logged[0], "role_line") || strings.Contains(logged[0], "2a6ba931") {
		t.Errorf("log = %q; want one line naming the kind and nothing of the text", logged)
	}
	// No guard, no cut: the reply as it came.
	resp, err = New(Options{BaseURL: srv.URL, APIKey: "k", Model: "m"}).Stream(context.Background(), "sys", []Message{UserText("hi")}, bashSchema, nil)
	if err != nil || resp.Cut != nil || len(resp.Message.ToolCalls()) != 1 || !strings.Contains(resp.Message.Text(), "User:") {
		t.Errorf("without a guard: %+v, %v", resp, err)
	}
}

// A loop comes back as StopRepetition, which the loop discards and asks again
// (agent/cutoff.go); with EndOnRepetition it ends the reply before the loop.
func TestTheClientReportsALoop(t *testing.T) {
	logCut = func(string, ...any) {}
	loop := "请稍候。" + strings.Repeat("等待。等待。等待。等待通知。", 20)
	srv, _ := guardServer(t, chunks(loop, 5), false)
	resp, err := New(Options{BaseURL: srv.URL, APIKey: "k", Model: "m"}).Stream(WithStreamGuard(context.Background(), everything()), "sys", nil, bashSchema, nil)
	if err != nil || resp.StopReason != StopRepetition || resp.Cut == nil || resp.Cut.Kind != CutRepetition || len(resp.Message.ToolCalls()) != 0 {
		t.Fatalf("resp = %+v, %v; want StopRepetition", resp, err)
	}
	g := everything()
	g.EndOnRepetition = true
	resp, err = New(Options{BaseURL: srv.URL, APIKey: "k", Model: "m"}).Stream(WithStreamGuard(context.Background(), g), "sys", nil, bashSchema, nil)
	if err != nil || resp.StopReason != StopEndTurn || resp.Message.Text() != "请稍候。" {
		t.Fatalf("EndOnRepetition: resp = %+v, %v; want the text before the loop", resp, err)
	}
}

// A guard's stop words go out as "stop"; a provider that refuses them gets
// the same request without, at once.
func TestStopWordsAreSentAndDroppedWhenRefused(t *testing.T) {
	logCut = func(string, ...any) {}
	logRefusal = func(string, ...any) {}
	srv, bodies := guardServer(t, []string{"好的。"}, false)
	g := &StreamGuard{RoleLines: true, StopWords: RoleStopWords}
	if _, err := New(Options{BaseURL: srv.URL, APIKey: "k", Model: "stop-ok"}).Stream(WithStreamGuard(context.Background(), g), "sys", nil, bashSchema, nil); err != nil {
		t.Fatal(err)
	}
	stop, _ := bodies()[0]["stop"].([]any)
	if len(stop) != 3 || stop[0] != "\nUser:" {
		t.Fatalf("stop = %v; want the role stop words", bodies()[0]["stop"])
	}
	if _, err := New(Options{BaseURL: srv.URL, APIKey: "k", Model: "stop-ok"}).Stream(context.Background(), "sys", nil, bashSchema, nil); err != nil {
		t.Fatal(err)
	}
	if _, ok := bodies()[1]["stop"]; ok {
		t.Error("a request without a guard sent stop words")
	}

	refusing, refused := guardServer(t, []string{"好的。"}, true)
	resp, err := New(Options{BaseURL: refusing.URL, APIKey: "k", Model: "stop-refused", MaxRetries: -1}).Stream(WithStreamGuard(context.Background(), g), "sys", nil, bashSchema, nil)
	if err != nil || resp.Message.Text() != "好的。" {
		t.Fatalf("Stream = %+v, %v; want the answer without the refused field", resp, err)
	}
	if got := refused(); len(got) != 2 || got[1]["stop"] != nil {
		t.Errorf("requests = %v; want one with stop and the same without", got)
	}
}
