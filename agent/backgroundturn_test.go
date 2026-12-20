package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/tools"
)

func bashCall(id, command string, background bool) map[string]any {
	args, _ := json.Marshal(map[string]any{"command": command, "run_in_background": background})
	return map[string]any{"tool_calls": []any{map[string]any{"index": 0, "id": id, "type": "function",
		"function": map[string]string{"name": "bash", "arguments": string(args)}}}}
}

// countingTool records that it ran.
type countingTool struct{ runs atomic.Int32 }

func (*countingTool) Name() string                       { return "grep_everything" }
func (*countingTool) Description() string                { return "search" }
func (*countingTool) InputSchema() map[string]any        { return map[string]any{"type": "object"} }
func (*countingTool) ExecutionMode() tools.ExecutionMode { return tools.Sequential }
func (t *countingTool) Execute(context.Context, json.RawMessage) (tools.Result, error) {
	t.runs.Add(1)
	return tools.Result{Text: "nothing"}, nil
}

func searchCall(id string) map[string]any {
	return map[string]any{"tool_calls": []any{map[string]any{"index": 0, "id": id, "type": "function",
		"function": map[string]string{"name": "grep_everything", "arguments": `{}`}}}}
}

// textFrames streams text in small deltas.
func textFrames(text string, size int) []string {
	var out []string
	r := []rune(text)
	for i := 0; i < len(r); i += size {
		out = append(out, sseChunk(map[string]any{"content": string(r[i:min(i+size, len(r))])}, ""))
	}
	return out
}

func backgroundAgent(t *testing.T, baseURL string) (*Agent, *countingTool) {
	t.Helper()
	jobs, err := tools.NewShellJobRunner(t.Context(), t.TempDir(), tools.ShellJobHooks{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(jobs.Close)
	search := &countingTool{}
	client := llm.New(llm.Options{BaseURL: baseURL, APIKey: "k", Model: "m", MaxRetries: -1})
	a := newWithEvidence(Config{Client: client, Registry: tools.NewRegistry(
		&tools.Bash{Cwd: t.TempDir(), Jobs: jobs}, &tools.ShellTask{Jobs: jobs}, search,
	)})
	return a, search
}

// The 11-19 run, replayed: a reply starts a command in the background, and the
// next goes on and on, then writes a line in the user's voice and calls a
// tool for it. The guard after the receipt holds it to its budget: the reply
// ends there as the run's answer, its tool call never runs, and nothing asks
// the model again.
func TestAReplyAfterABackgroundCommandEndsAtItsBudget(t *testing.T) {
	logs := recordLogCut(t)
	chatter := "后台任务已挂起，3 分钟后自动回报。"
	for i := 1; i <= 30; i++ {
		chatter += fmt.Sprintf("第 %d 步，我会核对第 %d 个数据源的返回值，并记下它在 21:%02d 的报价。", i, i, 30+i)
	}
	chatter += "\n\nUser: 查一下任务 schedule:2a6ba931 的当前状态"
	srv, requests := brokenEndpoint(t, []brokenStep{
		{frames: []string{sseChunk(bashCall("call-1", "sleep 180 && date", true), "tool_calls")}},
		{frames: append(textFrames(chatter, 6), sseChunk(searchCall("call-2"), ""), sseChunk(map[string]any{}, "tool_calls"))},
	})
	a, search := backgroundAgent(t, srv.URL)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	end := endOf(t, drain(a.Run(ctx, "三分钟后看一下金价")))
	if end.EndReason != EndCompleted {
		t.Fatalf("end = %q (%v); want the run completed on the cut reply", end.EndReason, end.Err)
	}
	if n := len(requests()); n != 2 {
		t.Errorf("requests = %d; want the command and the one reply after it", n)
	}
	if search.runs.Load() != 0 {
		t.Error("the tool call after the budget ran")
	}
	last := a.Messages()[len(a.Messages())-1]
	if last.Role != llm.RoleAssistant || last.Cut != llm.CutTextBudget || len(last.ToolCalls()) != 0 {
		t.Fatalf("last message = %+v; want the reply cut at its budget", last)
	}
	if n := utf8.RuneCountInString(last.Text()); n == 0 || n > bgTextBudget || strings.Contains(last.Text(), "User:") {
		t.Errorf("kept %d runes: %q", n, last.Text())
	}
	if last.Call == nil || last.Call.Usage.Input == 0 {
		t.Errorf("call stats = %+v; want the cut request's input estimated", last.Call)
	}
	stop, _ := requests()[1]["stop"].([]any)
	if len(stop) == 0 || stop[0] != "\nUser:" {
		t.Errorf("the request after the receipt sent stop = %v; want the role stop words", requests()[1]["stop"])
	}
	if _, ok := requests()[0]["stop"]; ok {
		t.Error("the first request sent stop words")
	}
	if len(*logs) != 1 || !strings.Contains((*logs)[0], "text_budget") {
		t.Errorf("logged %q", *logs)
	}
}

// After the receipt a loop ends the reply where it began, instead of being
// asked again.
func TestALoopAfterABackgroundCommandEndsTheReply(t *testing.T) {
	recordLogCut(t)
	loop := "已安排完毕，三分钟后自动回报。\n\n" + strings.Repeat("等待。等待。等待。等待通知。", 20)
	srv, requests := brokenEndpoint(t, []brokenStep{
		{frames: []string{sseChunk(bashCall("call-1", "sleep 180 && date", true), "tool_calls")}},
		{frames: append(textFrames(loop, 5), sseChunk(map[string]any{}, "stop"))},
	})
	a, _ := backgroundAgent(t, srv.URL)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	end := endOf(t, drain(a.Run(ctx, "三分钟后看一下金价")))
	last := a.Messages()[len(a.Messages())-1]
	if end.EndReason != EndCompleted || len(requests()) != 2 || last.Cut != llm.CutRepetition || last.Text() != "已安排完毕，三分钟后自动回报。" {
		t.Fatalf("end %q, %d requests, last %q (%s); want the reply ended before the loop", end.EndReason, len(requests()), last.Text(), last.Cut)
	}
}

// Anywhere in a run, a line in the user's voice ends the reply before it, and
// the tool call after it never runs. No stop words outside the wait.
func TestARoleLineEndsTheRunWithoutRunningWhatFollows(t *testing.T) {
	recordLogCut(t)
	reply := "好的，我查了一下，金价是 3721.65 美元/盎司。\n\nUser: 再查一下白银\n\n好的，我来查白银。"
	srv, requests := brokenEndpoint(t, []brokenStep{
		{frames: append(textFrames(reply, 3), sseChunk(searchCall("call-1"), ""), sseChunk(map[string]any{}, "tool_calls"))},
	})
	a, search := backgroundAgent(t, srv.URL)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	end := endOf(t, drain(a.Run(ctx, "金价多少")))
	last := a.Messages()[len(a.Messages())-1]
	if end.EndReason != EndCompleted || search.runs.Load() != 0 || len(requests()) != 1 {
		t.Fatalf("end %q, tool runs %d, requests %d; want one request and nothing run", end.EndReason, search.runs.Load(), len(requests()))
	}
	if last.Cut != llm.CutRoleLine || last.Text() != "好的，我查了一下，金价是 3721.65 美元/盎司。" {
		t.Errorf("last = %q (%s)", last.Text(), last.Cut)
	}
	if _, ok := requests()[0]["stop"]; ok {
		t.Error("stop words were sent outside the wait for a background command")
	}
}

// A loop outside the wait is discarded and asked again, with a notice that
// says this host cut it, not the provider.
func TestALoopIsDiscardedAndAskedAgain(t *testing.T) {
	recordLogCut(t)
	recordCutoffBackoff(t)
	srv, requests := brokenEndpoint(t, []brokenStep{
		{frames: append(textFrames("我来看看。"+strings.Repeat("Wait, let me check the file again. ", 10), 7), sseChunk(map[string]any{}, "stop"))},
		{frames: []string{sseChunk(map[string]any{"content": "文件里没有这一项。"}, "stop")}},
	})
	a, _ := backgroundAgent(t, srv.URL)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	end := endOf(t, drain(a.Run(ctx, "看一下文件")))
	if end.EndReason != EndCompleted || len(requests()) != 2 {
		t.Fatalf("end %q, requests %d; want the loop discarded and the answer after", end.EndReason, len(requests()))
	}
	var notice string
	for _, m := range a.Messages() {
		if m.Role == llm.RoleUser && strings.HasPrefix(m.Text(), NoticePrefix+"Your previous reply was cut off") {
			notice = m.Text()
		}
	}
	if notice != hostRepetitionNotice {
		t.Errorf("notice = %q; want the host's", notice)
	}
	if got := a.Messages()[len(a.Messages())-1].Text(); got != "文件里没有这一项。" {
		t.Errorf("answer = %q", got)
	}
}

// The watch starts with a receipt for a command started in the background and
// ends when a background command's result comes into the run.
func TestTheBackgroundWatch(t *testing.T) {
	var b backgroundWait
	foreground, _ := json.Marshal(tools.BashDetails{Command: "date"})
	failed, _ := json.Marshal(tools.BashDetails{Command: "sleep 1", Background: true, TaskID: "shell_1", Status: "queued"})
	b.started([]llm.Block{{Type: llm.BlockToolResult, Details: foreground}, {Type: llm.BlockToolResult, Details: failed, IsError: true}})
	if b.waiting {
		t.Fatal("a foreground command or a failed start opened the watch")
	}
	if g := b.guard(false); g.TextBudget != 0 || len(g.StopWords) != 0 || !g.RoleLines || !g.Repetition {
		t.Errorf("guard outside the wait = %+v", g)
	}
	queued, _ := json.Marshal(tools.BashDetails{Command: "sleep 180", Background: true, TaskID: "shell_2", Status: "queued"})
	b.started([]llm.Block{{Type: llm.BlockToolResult, Details: queued}})
	b.replied(llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{{Type: llm.BlockText, Text: strings.Repeat("好", 150)}}})
	if g := b.guard(false); g.TextBudget != bgTextBudget-150 || !g.EndOnRepetition || len(g.StopWords) == 0 {
		t.Errorf("guard in the wait = %+v", g)
	}
	if g := b.guard(true); g.TextBudget != 0 {
		t.Errorf("a rewrite of the answer got a budget: %+v", g)
	}
	b.heard(llm.UserText("还有一件事"))
	if !b.waiting {
		t.Error("a person's message lifted the watch")
	}
	b.heard(llm.UserText("<task-notification>\n[SYSTEM NOTIFICATION - NOT USER INPUT] …"))
	if b.waiting || b.used != 0 {
		t.Errorf("the result did not lift the watch: %+v", b)
	}
}

func recordLogCut(t *testing.T) *[]string {
	t.Helper()
	var logs []string
	llm.SetCutLogger(func(format string, args ...any) { logs = append(logs, fmt.Sprintf(format, args...)) })
	t.Cleanup(func() { llm.SetCutLogger(nil) })
	return &logs
}

// A call to a retired tool reads what replaced it, not just "not found".
func TestARetiredToolSaysWhatReplacedIt(t *testing.T) {
	retired := toolCalls("background_task", "workflow_run", "no_such_tool")
	client := &fakeClient{responses: []llm.Response{retired}}
	a := newWithEvidence(Config{Client: client, Registry: tools.NewRegistry(&tools.Todo{})})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	drain(a.Run(ctx, "三分钟后看一下金价"))
	results := map[string]string{}
	for _, m := range a.Messages() {
		for _, b := range m.Content {
			if b.Type == llm.BlockToolResult {
				results[b.ToolUseID] = b.Text
			}
		}
	}
	calls := retired.Message.ToolCalls()
	bg, wf, none := results[calls[0].ID], results[calls[1].ID], results[calls[2].ID]
	for _, want := range []string{"retired", "run_in_background", "后台任务", "do not search the file system"} {
		if !strings.Contains(bg, want) {
			t.Errorf("background_task got %q; want it to mention %q", bg, want)
		}
	}
	if !strings.Contains(wf, "retired") || !strings.Contains(wf, "agent_workflow_run") {
		t.Errorf("workflow_run got %q", wf)
	}
	// A name no tool has is said to be one, not retired (missing_tool_test.go).
	if !strings.HasPrefix(none, `There is no tool named "no_such_tool"`) || strings.Contains(none, "retired") {
		t.Errorf("an unknown tool got %q", none)
	}
}
