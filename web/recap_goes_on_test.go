package web

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yosukeno/pogo/config"
	"github.com/yosukeno/pogo/llm"
)

// A run that is followed by another without anyone asking is not where the
// conversation stops, and gets no recap: the one it goes on with does.

// The stretch a recap describes starts at what the person asked, not at the
// "继续" a retry sends — the page's button, or the server going on by itself.
func TestRecapStartsBeforeARetry(t *testing.T) {
	retry := recapUser("继续")
	retry.Retry = true
	msgs := []llm.Message{
		recapUser("先看看目录"),
		recapAssistant(recapText("看过了。")),
		recapUser("把报告写完"),
		recapAssistant(recapCall("c1", "write", `{"path":"report.md"}`)),
		recapResult("c1", "ok", false),
		retry,
		recapAssistant(recapText("接着写完了。")),
	}
	if got := recapStart(msgs); got != 2 {
		t.Fatalf("the stretch starts at message %d, want 2: what was asked", got)
	}
	got := renderRecapHistory(msgs)
	if !strings.HasPrefix(got, "user: 把报告写完\n") || !strings.Contains(got, "user: 继续") || strings.Contains(got, "先看看目录") {
		t.Errorf("the rendering:\n%s", got)
	}
	// A retry with nothing typed before it falls back on the window.
	if got := recapStart([]llm.Message{retry, recapAssistant(recapText("好。"))}); got != 0 {
		t.Errorf("with only a retry in reach the stretch starts at %d", got)
	}
}

// recapProvider is a fake model service for the runs a provider's limit ends.
// What it does with each of the conversation's own requests is the test's to
// say (plan): answer with a tool call, refuse the way a provider whose usage
// limit is used up does, or answer in words. It answers the recap writer with
// a line and the follow-up generator with none.
type recapProvider struct {
	mu sync.Mutex
	// plan says what request n (from 1) for model gets: "call", "limit", or
	// anything else for words.
	plan   func(n int, model string) string
	after  string // Retry-After of a refusal, "" for none
	mains  int
	recaps []string // what each recap request was shown
}

func (p *recapProvider) recapCalls() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.recaps...)
}

func (p *recapProvider) server(t *testing.T) *httptest.Server {
	const done = "data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":%q}],\"usage\":{\"prompt_tokens\":7,\"completion_tokens\":2}}\n\ndata: [DONE]\n\n"
	say := func(w http.ResponseWriter, text string) {
		content, _ := json.Marshal(text)
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintf(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":%s},\"finish_reason\":null}]}\n\n"+done, content, "stop")
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body struct {
			Model    string `json:"model"`
			Messages []struct {
				Role    string `json:"role"`
				Content any    `json:"content"`
			} `json:"messages"`
		}
		_ = json.Unmarshal(raw, &body)
		text := func(i int) string {
			if i < 0 || i >= len(body.Messages) {
				return ""
			}
			s, _ := body.Messages[i].Content.(string)
			return s
		}
		switch system := text(0); {
		case strings.HasPrefix(system, `你是"离开期间回顾"的撰写者`):
			p.mu.Lock()
			p.recaps = append(p.recaps, text(len(body.Messages)-1))
			p.mu.Unlock()
			say(w, `{"recap": "接着把报告写完了。"}`)
			return
		case strings.HasPrefix(system, `你是聊天助手的"追问生成器"`):
			say(w, `{"follow_ups": []}`)
			return
		}
		p.mu.Lock()
		p.mains++
		n := p.mains
		p.mu.Unlock()
		switch p.plan(n, body.Model) {
		case "call":
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprintf(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"call_%d\",\"type\":\"function\","+
				"\"function\":{\"name\":\"read\",\"arguments\":\"{\\\"path\\\":\\\"notes.md\\\"}\"}}]},\"finish_reason\":null}]}\n\n"+done, n, "tool_calls")
		case "limit":
			if p.after != "" {
				w.Header().Set("Retry-After", p.after)
			}
			w.WriteHeader(http.StatusTooManyRequests)
			fmt.Fprint(w, kimiCodeFiveHours)
		default:
			say(w, "接着做完了。")
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func setRecapAwayAfter(t *testing.T, d time.Duration) {
	t.Helper()
	saved := recapAwayAfter
	recapAwayAfter = d
	t.Cleanup(func() { recapAwayAfter = saved })
}

// At a provider's limit that says when it lifts, the conversation is to go on
// at that time: the run that stopped there gets no recap, and the run it goes
// on with does — of the whole stretch, from what the person asked.
func TestRecapWaitsForTheRunThatGoesOnAtATime(t *testing.T) {
	setRecapAwayAfter(t, 0)
	// One step done, then the limit — an hour away, so that the conversation
	// goes on when this test says and not before.
	p := &recapProvider{after: "3600", plan: func(n int, _ string) string {
		return map[int]string{1: "call", 2: "limit"}[n]
	}}
	h := limitHarness(t, p.server(t), t.TempDir(), func(c *Config) { c.Followups = true })
	sid := h.createSession()
	h.visitAndLeave(sid)
	s := h.session(sid)
	h.send(sid, "把报告写完")

	var at int64
	waitFor(t, 5*time.Second, func() bool {
		at = h.mgr.resumeAt(sid)
		return at != 0
	})
	waitRunOver(t, s)
	time.Sleep(300 * time.Millisecond)
	if n := len(p.recapCalls()); n != 0 {
		t.Fatalf("%d recap calls for a run that is to go on at a time", n)
	}
	s.mu.Lock()
	waiting := s.recap.timer != nil
	s.mu.Unlock()
	if waiting || s.Hub().Snapshot().Recap != nil {
		t.Fatal("a recap is written or waiting for a run that is to go on at a time")
	}

	// Its time comes.
	h.mgr.resumes.fire(sid, at)
	got := waitRecap(t, s)
	calls := p.recapCalls()
	if len(calls) != 1 || got.Text != "接着把报告写完了。" {
		t.Fatalf("%d recap calls, recap %+v; want one, for the run it went on with", len(calls), got)
	}
	for _, want := range []string{"user: 把报告写完", "assistant: [called tool read", "user: 继续", "assistant: 接着做完了。", "<outcome>运行正常结束。</outcome>"} {
		if !strings.Contains(calls[0], want) {
			t.Errorf("the writer was not shown %q:\n%s", want, calls[0])
		}
	}
}

// The same limit with no word on when it lifts, and no backup model: nothing
// goes on by itself, so this is the stop, and the line says what stopped it.
func TestRecapIsWrittenAtALimitNothingGoesOnFrom(t *testing.T) {
	setRecapAwayAfter(t, 0)
	p := &recapProvider{plan: func(n int, _ string) string {
		return map[int]string{1: "call", 2: "limit"}[n]
	}}
	h := limitHarness(t, p.server(t), t.TempDir(), func(c *Config) { c.Followups = true })
	sid := h.createSession()
	h.visitAndLeave(sid)
	s := h.session(sid)
	h.send(sid, "把报告写完")

	waitRecap(t, s)
	if at := h.mgr.resumeAt(sid); at != 0 {
		t.Fatalf("a plan to go on at %d without a reset time", at)
	}
	calls := p.recapCalls()
	if len(calls) != 1 || !strings.Contains(calls[0], "<outcome>模型服务商那边的用量额度用完了，运行停下，没有做完；") {
		t.Fatalf("%d recap calls; the first:\n%s", len(calls), strings.Join(calls, "\n---\n"))
	}
	if !strings.Contains(calls[0], "user: 把报告写完") || !strings.Contains(calls[0], "assistant: [called tool read") {
		t.Errorf("the stretch is not what was done before the limit:\n%s", calls[0])
	}
}

// With a backup model the conversation goes on at once: one recap, for the
// run on the backup model.
func TestRecapWaitsForTheRunOnTheBackupModel(t *testing.T) {
	setRecapAwayAfter(t, 0)
	// On the Agent's own model: one step done, then the limit. The backup
	// model answers.
	var onK3 int
	p := &recapProvider{plan: func(_ int, model string) string {
		if model != "k3" {
			return "words"
		}
		onK3++
		if onK3 == 1 {
			return "call"
		}
		return "limit"
	}}
	h := limitHarness(t, p.server(t), t.TempDir(), func(c *Config) { c.Followups = true })
	config.SetCatalogForTest([]config.Model{
		{ID: "k3", Provider: "kimi", ContextWindow: 200_000},
		{ID: "k3-backup", Provider: "kimi", ContextWindow: 200_000},
	})
	a := postStudioAgent(t, h, studioAgentCapsBody("Writer", "ready", map[string]any{
		"models": []string{"k3", "k3-backup"}, "fallback_model": "k3-backup",
	}), http.StatusCreated)
	sid := startStudioConversation(t, h, a.ID)
	h.visitAndLeave(sid)
	s := h.session(sid)
	h.send(sid, "把报告写完")

	got := waitRecap(t, s)
	time.Sleep(300 * time.Millisecond)
	calls := p.recapCalls()
	if len(calls) != 1 || got.Text == "" {
		t.Fatalf("%d recap calls, want one: for the run on the backup model", len(calls))
	}
	if !strings.Contains(calls[0], "user: 把报告写完") || !strings.Contains(calls[0], "assistant: [called tool read") || !strings.Contains(calls[0], "assistant: 接着做完了。") {
		t.Errorf("the one recap is not of the run that went on:\n%s", calls[0])
	}
	if model := s.Hub().Snapshot().Run.Model; model != "k3-backup" {
		t.Errorf("the conversation is on %q, want the backup model", model)
	}
}

// goalRig is recapRig for a conversation with a goal: the judge's answers
// come from a script of their own.
func goalRig(verdicts ...string) *recapRig {
	rig := &recapRig{}
	rig.turn = func(n int) (llm.Response, error) {
		if n%2 == 1 {
			return toolTurn("read", readNotes), nil
		}
		return textTurn("这一轮做完了。"), nil
	}
	rig.judge = func() (llm.Response, error) {
		rig.mu.Lock()
		defer rig.mu.Unlock()
		next := verdicts[0]
		if len(verdicts) > 1 {
			verdicts = verdicts[1:]
		}
		return textTurn(next), nil
	}
	return rig
}

// Under a goal a round's end is not a stop until the judge has said so: the
// rounds in between get no recap, and the round the goal stops on gets one
// that says how the goal stands.
func TestRecapWaitsForTheGoalToStop(t *testing.T) {
	// Met after two rounds.
	rig := goalRig(`{"met": false, "reason": "还没写", "missing": "写出 notes.md"}`, `{"met": true, "reason": "读到了 notes.md"}`)
	h := newRecapHarness(t, 0, rig)
	sid := h.createSession()
	h.visitAndLeave(sid)
	s := h.session(sid)
	setGoal(t, h, sid, "写出 notes.md", 5)

	got := waitRecap(t, s)
	waitIdle(t, h, sid)
	time.Sleep(300 * time.Millisecond)
	calls := rig.recapCalls()
	if len(calls) != 1 || got.Text == "" {
		t.Fatalf("%d recap calls, want one: for the round the goal was met on", len(calls))
	}
	if !strings.Contains(calls[0], "<outcome>运行正常结束。这是按一个目标一轮一轮做的；经评判，目标已经达成。</outcome>") {
		t.Errorf("the outcome does not say the goal is met:\n%s", calls[0])
	}
	// Both rounds are in it, the host's note between them is not, and neither
	// is anything the judge wrote.
	if n := strings.Count(calls[0], "assistant: 这一轮做完了。"); n != 2 {
		t.Errorf("the stretch shows %d rounds, want 2:\n%s", n, calls[0])
	}
	if strings.Contains(calls[0], "Goal not met yet") || strings.Contains(calls[0], "还没写") {
		t.Errorf("the stretch carries the host's note or the judge's words:\n%s", calls[0])
	}
	if g := s.Hub().Snapshot().Goal; g == nil || g.State != goalMet || g.Used.Rounds != 2 {
		t.Fatalf("goal = %+v; want met after two rounds", g)
	}

	// Paused because its budget is spent: one round, and the line says so.
	rig2 := goalRig(`{"met": false, "reason": "还没写", "missing": "写出 notes.md"}`)
	h2 := newRecapHarness(t, 0, rig2)
	sid2 := h2.createSession()
	h2.visitAndLeave(sid2)
	setGoal(t, h2, sid2, "写出 notes.md", 1)
	waitRecap(t, h2.session(sid2))
	calls2 := rig2.recapCalls()
	if len(calls2) != 1 || !strings.Contains(calls2[0], "预算用完了，已暂停，等用户决定。</outcome>") {
		t.Fatalf("%d recap calls for a goal out of budget; the first:\n%s", len(calls2), strings.Join(calls2, "\n---\n"))
	}
}
