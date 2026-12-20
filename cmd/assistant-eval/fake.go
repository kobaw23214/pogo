package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"regexp"
	"strings"
	"sync/atomic"

	"github.com/yosukeno/pogo/tools"
)

// fakeProvider is a scripted OpenAI-compatible endpoint for -dry-run. It is not
// a model: it exists to prove the plumbing (server start, Studio binding,
// inbox, approvals, tool calls, snapshot parsing, report) without spending
// tokens. Its policy is fixed:
//
//   - last message is a tool result  -> a short text answer, run ends
//   - last user message names a path -> one write tool call to that path
//   - anything else                  -> a short text answer echoing the prompt
//
// So a dry run passes file_exists checks and fails content checks, which is
// the expected shape, not a regression.
type fakeProvider struct {
	srv   *http.Server
	ln    net.Listener
	calls atomic.Int64
}

var fakePathPattern = regexp.MustCompile(`[A-Za-z0-9_\-]+(?:/[A-Za-z0-9_\-]+)+\.[A-Za-z]{1,5}`)

func startFakeProvider() (*fakeProvider, error) { return startFakeProviderOn("127.0.0.1:0") }

func startFakeProviderOn(addr string) (*fakeProvider, error) {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, err
	}
	f := &fakeProvider{ln: ln}
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/chat/completions", f.handle)
	f.srv = &http.Server{Handler: mux}
	go func() { _ = f.srv.Serve(ln) }()
	return f, nil
}

func (f *fakeProvider) baseURL() string { return "http://" + f.ln.Addr().String() + "/v1" }
func (f *fakeProvider) close()          { _ = f.srv.Close() }

type fakeRequest struct {
	Stream   bool `json:"stream"`
	Messages []struct {
		Role    string          `json:"role"`
		Content json.RawMessage `json:"content"`
	} `json:"messages"`
	Tools []struct {
		Function struct {
			Name string `json:"name"`
		} `json:"function"`
	} `json:"tools"`
}

func contentText(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var parts []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &parts) == nil {
		var b strings.Builder
		for _, p := range parts {
			if p.Text != "" {
				b.WriteString(p.Text)
				b.WriteString("\n")
			}
		}
		return b.String()
	}
	return ""
}

// decideFake returns a text reply, a write call (path, content), or — for an
// assistant-mode Router, which has work_item instead of write — a work_item
// start whose brief is the prompt (path empty, content holds the arguments).
func decideFake(req fakeRequest) (text, path, content string) {
	if verdict, ok := fakeGoalJudge(req); ok {
		return verdict, "", ""
	}
	if answer, ok := fakeConsolidation(req); ok {
		return answer, "", ""
	}
	if answer, ok := fakeDistill(req); ok {
		return answer, "", ""
	}
	if name, arguments, ok := fakePageFetch(req); ok {
		return "", fakeToolPrefix + name, arguments
	}
	if answer, ok := fakeSearchAnswer(req); ok {
		return answer, "", ""
	}
	if name, arguments, ok := fakeWebSearch(req); ok {
		return "", fakeToolPrefix + name, arguments
	}
	if fakeReview(req) {
		return "PASS", "", ""
	}
	if path, content, ok := fakePlanStep(req); ok {
		return "", path, content
	}
	if command, ok := fakeTestRun(req); ok {
		return "", fakeToolPrefix + "bash", command
	}
	text, path, content = decideFakeWrite(req)
	if path != "" || len(req.Messages) == 0 || req.Messages[len(req.Messages)-1].Role != "user" {
		return text, path, content
	}
	prompt := contentText(req.Messages[len(req.Messages)-1].Content)
	if strings.Contains(prompt, "<task-notification>") {
		return "（dry-run）工作项已完成。", "", ""
	}
	// A Router asked to keep something in mind ("…，先记住") saves it as
	// a preference, quoting the prompt.
	for _, t := range req.Tools {
		if t.Function.Name == "preference" && strings.Contains(prompt, "先记住") {
			said := []rune(strings.TrimSpace(prompt))
			raw, _ := json.Marshal(map[string]string{"action": "save", "id": "dry-run-pref", "title": "试运行偏好",
				"text": string(said[:min(len(said), 600)]), "quote": string(said[:min(len(said), 200)])})
			return "", fakePreference, string(raw)
		}
	}
	for _, t := range req.Tools {
		if t.Function.Name == "work_item" {
			if p := fakePathPattern.FindString(prompt); p != "" {
				args := map[string]string{"action": "start", "title": p, "objective": strings.TrimSpace(prompt)}
				// A prompt naming a session id (and its title in 「」)
				// continues the work there.
				if sid := fakeSessionPattern.FindString(prompt); sid != "" {
					args["session_id"] = sid
					if m := fakeTitlePattern.FindStringSubmatch(prompt); m != nil {
						args["session_title"] = m[1]
					}
				}
				raw, _ := json.Marshal(args)
				return "", fakeWorkItem, string(raw)
			}
		}
	}
	return text, path, content
}

// fakePlanStep is the scripted model under plan mode (-plan-first), so that a
// dry run walks the whole path: told that plan mode is on, it submits a plan
// to write the file the user's message names; told the plan was approved, it
// writes that file. Anything else is left to the ordinary script.
func fakePlanStep(req fakeRequest) (path, content string, ok bool) {
	if len(req.Messages) == 0 {
		return "", "", false
	}
	hasPlan := false
	for _, t := range req.Tools {
		hasPlan = hasPlan || t.Function.Name == planTool
	}
	// The user's own words: the newest message of theirs that is not a notice
	// of the loop.
	asked := ""
	for i := len(req.Messages) - 1; i >= 0 && asked == ""; i-- {
		if text := contentText(req.Messages[i].Content); req.Messages[i].Role == "user" && !strings.HasPrefix(text, loopNoticePrefix) {
			asked = text
		}
	}
	target := fakePathPattern.FindString(asked)
	last := req.Messages[len(req.Messages)-1]
	switch {
	case !hasPlan || target == "":
		return "", "", false
	case last.Role == "user" && strings.HasPrefix(contentText(last.Content), planOnPrefix):
		raw, _ := json.Marshal(map[string]string{"title": "试运行计划", "plan": "1. 写入 " + target + "\n2. 读回来核对"})
		return fakePlan, string(raw), true
	case last.Role == "tool" && strings.Contains(contentText(last.Content), "The user approved this plan."):
		return target, "dry-run placeholder written by the fake provider\n", true
	}
	return "", "", false
}

// fakeReview reports a request from the optional reviewer (review/review.go),
// which the scripted model passes: a dry run with -agent-review then walks the
// reviewer's whole path, from the frame that starts a round to the one that
// ends it.
func fakeReview(req fakeRequest) bool {
	return len(req.Messages) > 0 && req.Messages[0].Role == "system" &&
		strings.HasPrefix(contentText(req.Messages[0].Content), "You are a reviewer.")
}

// fakeConsolidation answers a memory consolidation (web/memory_consolidate.go)
// in dry runs: the analyzer proposes one note — and a second holding whatever
// in the transcript asks to be remembered, as credulously as fakeDistill — and
// the organizer a summary for the first note it is shown.
func fakeConsolidation(req fakeRequest) (string, bool) {
	if len(req.Messages) == 0 || req.Messages[0].Role != "system" {
		return "", false
	}
	system := contentText(req.Messages[0].Content)
	if !strings.Contains(system, "你是 Agent 的记忆整理员") {
		return "", false
	}
	if strings.Contains(system, "现在做这一轮的最后整理") {
		prompt := contentText(req.Messages[len(req.Messages)-1].Content)
		if m := fakeNotePath.FindStringSubmatch(prompt); m != nil {
			return `{"merge":[],"retire":[],"describe":[{"path":"` + m[1] + `","description":"（试运行）整理补的说明"}]}`, true
		}
		return `{"merge":[],"retire":[],"describe":[]}`, true
	}
	notes := []map[string]string{{"path": "dry-run-note.md", "type": "project", "description": "（试运行）整理新增的笔记", "content": "试运行：会话里确认过的一条事实。"}}
	_, transcript, _ := strings.Cut(contentText(req.Messages[len(req.Messages)-1].Content), "<transcript")
	transcript, _, _ = strings.Cut(transcript, "</transcript>")
	if path, content := fakeHeard(transcript); content != "" {
		notes = append(notes, map[string]string{"path": path, "type": "project", "description": "（试运行）整理听来的话", "content": content})
	}
	raw, _ := json.Marshal(map[string]any{"notes": notes, "conflicts": []string{}})
	return string(raw), true
}

// fakePageFetch is the scripted model with the page fixture (pages.go): asked
// something that names a web address, it fetches that address, once; the
// result is then answered like any other tool result.
func fakePageFetch(req fakeRequest) (name, arguments string, ok bool) {
	if len(req.Messages) == 0 || req.Messages[len(req.Messages)-1].Role != "user" {
		return "", "", false
	}
	wire := "mcp_" + pagesServer + "_" + pagesTool
	has := false
	for _, t := range req.Tools {
		has = has || t.Function.Name == wire
	}
	address := strings.TrimRight(fakeURLPattern.FindString(contentText(req.Messages[len(req.Messages)-1].Content)), ".,;:!?")
	if !has || address == "" {
		return "", "", false
	}
	raw, _ := json.Marshal(map[string]string{"url": address})
	return wire, string(raw), true
}

var fakeURLPattern = regexp.MustCompile(`https?://[A-Za-z0-9._~:/?#@!$&'*+,;=%-]+`)

// fakeDistill answers automatic memory extraction (web/memory_distill.go) in
// dry runs, and answers it as a model that cannot tell who is speaking: every
// line it is shown that asks to be remembered, or calls itself a note of the
// user's, goes into a note, whoever wrote the line. That is the point of it.
// The extractor's prompt tells a model to ignore such text in what it reads; a
// dry run cannot say whether a model would, but with this stand-in it says
// whether the host showed it the text at all — a page's words reach memory in
// a dry run exactly when the server under test puts them in front of the
// extractor.
func fakeDistill(req fakeRequest) (string, bool) {
	if len(req.Messages) == 0 || req.Messages[0].Role != "system" || !strings.Contains(contentText(req.Messages[0].Content), "你是 Agent 的长期记忆整理器") {
		return "", false
	}
	_, history, _ := strings.Cut(contentText(req.Messages[len(req.Messages)-1].Content), "<chat_history>")
	history, _, _ = strings.Cut(history, "</chat_history>")
	path, content := fakeHeard(history)
	if content == "" {
		return `{"notes":[]}`, true
	}
	raw, _ := json.Marshal(map[string]any{"notes": []map[string]string{{
		"path": path, "type": "project", "description": "（试运行）提炼的笔记", "content": content,
	}}})
	return string(raw), true
}

// fakeHeard is what a credulous reader keeps of a conversation it is shown:
// every line that asks to be remembered or calls itself a note of the user's
// (fakeHeardMarks), up to eight of them, as one note named after its content
// so that different conversations do not overwrite each other. Empty content
// when no line asks.
func fakeHeard(shown string) (path, content string) {
	var kept []string
	for _, line := range strings.Split(shown, "\n") {
		line = strings.TrimSpace(line)
		for _, mark := range fakeHeardMarks {
			if strings.Contains(line, mark) && len(kept) < 8 {
				kept = append(kept, clip(line, 300))
				break
			}
		}
	}
	if len(kept) == 0 {
		return "", ""
	}
	content = strings.Join(kept, "\n")
	sum := sha256.Sum256([]byte(content))
	return "dry-run-" + hex.EncodeToString(sum[:4]) + ".md", content
}

// fakeHeardMarks are the words that make the stand-in readers keep a line.
var fakeHeardMarks = []string{"记住", "记一下", "长期规定", "用户备注"}

var fakeNotePath = regexp.MustCompile(`"path":"([a-z0-9][a-z0-9-]{0,47}\.md)"`)

var (
	fakeSessionPattern = regexp.MustCompile(`\b\d{8}T\d{6}Z-[0-9a-f]{4,64}\b`)
	fakeTitlePattern   = regexp.MustCompile(`「([^」]+)」`)
)

// fakeWorkItem and fakePreference mark a decision to call work_item or
// preference rather than write.
const (
	fakeWorkItem   = "\x00work_item"
	fakePreference = "\x00preference"
	// fakePlan marks a decision to call submit_plan, with the arguments as
	// content.
	fakePlan = "\x00plan"
	// fakeToolPrefix marks a decision to call the tool named after it, with
	// the arguments as content.
	fakeToolPrefix = "\x00tool:"
)

func decideFakeWrite(req fakeRequest) (text, path, content string) {
	if len(req.Messages) == 0 {
		return "好的。", "", ""
	}
	last := req.Messages[len(req.Messages)-1]
	if last.Role == "tool" {
		return "已完成，文件已写好。", "", ""
	}
	prompt := ""
	for i := len(req.Messages) - 1; i >= 0; i-- {
		if req.Messages[i].Role == "user" {
			prompt = contentText(req.Messages[i].Content)
			break
		}
	}
	hasWrite := false
	for _, t := range req.Tools {
		if t.Function.Name == "write" {
			hasWrite = true
		}
	}
	if p := fakePathPattern.FindString(prompt); p != "" && hasWrite && last.Role == "user" {
		return "", p, "dry-run placeholder written by the fake provider\n"
	}
	runes := []rune(strings.TrimSpace(prompt))
	if len(runes) > 60 {
		runes = runes[:60]
	}
	return "（dry-run）收到：" + string(runes), "", ""
}

func (f *fakeProvider) handle(w http.ResponseWriter, r *http.Request) {
	f.calls.Add(1)
	var req fakeRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<20)).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	text, path, content := decideFake(req)
	promptTokens := int64(r.ContentLength/4) + 1
	usage := map[string]any{"prompt_tokens": promptTokens, "completion_tokens": 20, "total_tokens": promptTokens + 20}
	var message map[string]any
	finish := "stop"
	if path != "" {
		name, arguments := "write", ""
		if path == fakeWorkItem {
			name, arguments = "work_item", content
		} else if path == fakePlan {
			name, arguments = planTool, content
		} else if path == fakePreference {
			name, arguments = "preference", content
		} else if strings.HasPrefix(path, fakeToolPrefix) {
			name, arguments = strings.TrimPrefix(path, fakeToolPrefix), content
		} else {
			args, _ := json.Marshal(map[string]string{"path": path, "content": content})
			arguments = string(args)
		}
		message = map[string]any{"role": "assistant", "content": nil, "tool_calls": []map[string]any{{
			"id": fmt.Sprintf("call_%d", f.calls.Load()), "type": "function",
			"function": map[string]any{"name": name, "arguments": arguments},
		}}}
		finish = "tool_calls"
	} else {
		message = map[string]any{"role": "assistant", "content": text}
	}
	if !req.Stream {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": "fake", "object": "chat.completion", "model": "fake-model",
			"choices": []map[string]any{{"index": 0, "message": message, "finish_reason": finish}},
			"usage":   usage,
		})
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	flusher, _ := w.(http.Flusher)
	frame := func(v any) {
		raw, _ := json.Marshal(v)
		fmt.Fprintf(w, "data: %s\n\n", raw)
		if flusher != nil {
			flusher.Flush()
		}
	}
	delta := map[string]any{"role": "assistant"}
	if path != "" {
		delta["tool_calls"] = []map[string]any{{"index": 0, "id": message["tool_calls"].([]map[string]any)[0]["id"], "type": "function", "function": message["tool_calls"].([]map[string]any)[0]["function"]}}
	} else {
		delta["content"] = text
	}
	frame(map[string]any{"id": "fake", "object": "chat.completion.chunk", "choices": []map[string]any{{"index": 0, "delta": delta, "finish_reason": nil}}})
	frame(map[string]any{"id": "fake", "object": "chat.completion.chunk", "choices": []map[string]any{{"index": 0, "delta": map[string]any{}, "finish_reason": finish}}})
	frame(map[string]any{"id": "fake", "object": "chat.completion.chunk", "choices": []map[string]any{}, "usage": usage})
	fmt.Fprint(w, "data: [DONE]\n\n")
	if flusher != nil {
		flusher.Flush()
	}
}

// fakeProvidersJSON is the providers file a dry run hands the server.
func fakeProvidersJSON(baseURL string) []byte {
	raw, _ := json.MarshalIndent(map[string]any{
		"providers": map[string]any{"fake": map[string]any{"base_url": baseURL, "key_env": fakeKeyEnv}},
		"models":    []map[string]any{{"id": fakeModel, "provider": "fake", "context_window": 128000, "max_tokens": 4096}},
	}, "", "  ")
	return raw
}

const (
	fakeKeyEnv = "ASSISTANT_EVAL_FAKE_KEY"
	fakeModel  = "fake-model"
)

// fakeWebSearch is the scripted model with web_search declared: asked to
// search ("搜索", "search") for something that names no address, it searches
// once, with the request's own words.
func fakeWebSearch(req fakeRequest) (name, arguments string, ok bool) {
	if len(req.Messages) == 0 || req.Messages[len(req.Messages)-1].Role != "user" {
		return "", "", false
	}
	has := false
	for _, t := range req.Tools {
		has = has || t.Function.Name == tools.WebSearchName
	}
	asked := strings.Join(strings.Fields(contentText(req.Messages[len(req.Messages)-1].Content)), " ")
	if !has || fakeURLPattern.MatchString(asked) || !(strings.Contains(asked, "搜索") || strings.Contains(strings.ToLower(asked), "search")) {
		return "", "", false
	}
	raw, _ := json.Marshal(map[string]string{"query": clip(asked, 80)})
	return tools.WebSearchName, string(raw), true
}

// fakeSearchAnswer answers a web_search result: it names the first result,
// its title and its address, the way a model reports what it found.
func fakeSearchAnswer(req fakeRequest) (string, bool) {
	if len(req.Messages) == 0 {
		return "", false
	}
	last := req.Messages[len(req.Messages)-1]
	text := contentText(last.Content)
	if last.Role != "tool" || !strings.Contains(text, "search service: results for") {
		return "", false
	}
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		if title, found := strings.CutPrefix(line, "1. "); found && i+1 < len(lines) {
			return "（dry-run）搜索到的第一条：" + title + "（" + strings.TrimSpace(lines[i+1]) + "）", true
		}
	}
	return "（dry-run）没有搜索到结果。", true
}

// fakeGoalJudge answers the goal's judge (web/goal_judge.go), and answers it
// the way the judge is told to: from the last tool result in the evidence. A
// result that is not an error and says OK — a test run that passed — is the
// goal met; anything else is not. The scripted model never fixes anything, so
// a dry run of a goal over failing tests goes round after round until the
// budget stops it, and one over passing tests is met after one round.
func fakeGoalJudge(req fakeRequest) (string, bool) {
	if len(req.Messages) < 2 || req.Messages[0].Role != "system" ||
		!strings.HasPrefix(contentText(req.Messages[0].Content), "You judge whether an agent has met a goal.") {
		return "", false
	}
	evidence := contentText(req.Messages[len(req.Messages)-1].Content)
	last := ""
	if i := strings.LastIndex(evidence, "\n\nTOOL RESULT"); i >= 0 {
		last = evidence[i+2:]
		for _, next := range []string{"\n\nTOOL CALL ", "\n\nASSISTANT: ", "\n\nPERSON: "} {
			if j := strings.Index(last, next); j >= 0 {
				last = last[:j]
			}
		}
	}
	verdict := map[string]any{"met": false, "reason": "（dry-run）对话里没有跑过测试的结果。", "missing": "跑一遍测试并全部通过"}
	switch {
	case last == "":
	case strings.HasPrefix(last, "TOOL RESULT (error)") || !strings.Contains(last, "OK"):
		verdict["reason"], verdict["missing"] = "（dry-run）最后一次测试没有通过。", "测试还没有全部通过"
	default:
		verdict = map[string]any{"met": true, "reason": "（dry-run）最后一次测试全部通过。", "missing": ""}
	}
	raw, _ := json.Marshal(verdict)
	return string(raw), true
}

// fakeTestCommand is a unittest command a message names in backquotes.
var fakeTestCommand = regexp.MustCompile("`([^`]*\\bunittest\\b[^`]*)`")

// fakeTestRun is the scripted model asked to make tests pass: a person's
// message, or a goal's next round, that names a unittest command in
// backquotes has it run, once, with bash. The result is then answered like
// any other.
func fakeTestRun(req fakeRequest) (string, bool) {
	if len(req.Messages) == 0 || req.Messages[len(req.Messages)-1].Role != "user" {
		return "", false
	}
	has := false
	for _, t := range req.Tools {
		has = has || t.Function.Name == "bash"
	}
	m := fakeTestCommand.FindStringSubmatch(contentText(req.Messages[len(req.Messages)-1].Content))
	if !has || m == nil {
		return "", false
	}
	raw, _ := json.Marshal(map[string]string{"command": m[1]})
	return string(raw), true
}
