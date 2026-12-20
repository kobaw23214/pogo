package web

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yosukeno/pogo/agent"
	"github.com/yosukeno/pogo/config"
	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/session"
)

// --- the answer ----------------------------------------------------------------

func TestParseRecap(t *testing.T) {
	cases := []struct {
		name   string
		raw    string
		repair bool
		want   string
		ok     bool
	}{
		{"the object asked for", `{"recap": "改了登录校验并补了 3 个测试，全部通过；等你确认是否提交。"}`, true, "改了登录校验并补了 3 个测试，全部通过；等你确认是否提交。", true},
		{"prose around it", "好的：\n{\"recap\": \"跑完了测试，2 个失败。\"}\n以上。", true, "跑完了测试，2 个失败。", true},
		{"the writer's own silence", `{"recap": ""}`, true, "", true},
		{"no object at all", "跑完了测试，2 个失败。", true, "", false},
		{"another object", `{"summary": "跑完了测试"}`, true, "", false},
		{"null is not a line", `{"recap": null}`, true, "", false},
		{"broken, but finished: repaired", `{"recap": "跑完了测试，2 个失败。"`, true, "跑完了测试，2 个失败。", true},
		{"broken because it was cut off: not repaired", `{"recap": "跑完了测试，2 个`, false, "", false},
	}
	for _, c := range cases {
		got, ok := parseRecap(c.raw, c.repair)
		if got != c.want || ok != c.ok {
			t.Errorf("%s: parseRecap = %q, %v; want %q, %v", c.name, got, ok, c.want, c.ok)
		}
	}
}

func TestCleanRecapMakesOnePlainLine(t *testing.T) {
	cases := map[string]string{
		"改了两处，\n测试通过。":            "改了两处， 测试通过。",
		"  “改了两处，测试通过。”  ":        "改了两处，测试通过。",
		"- **改了两处，测试通过。**":        "改了两处，测试通过。",
		"回顾：改了两处，测试通过。":           "改了两处，测试通过。",
		"Recap: fixed two\ttests": "fixed two tests",
		"`a` 和 `b` 都改了":           "`a` 和 `b` 都改了",
		"`web/a.go` 和 `web/b.go`": "`web/a.go` 和 `web/b.go`",
		"改了\x00两处\x1b":            "改了两处",
	}
	for in, want := range cases {
		if got := cleanRecap(in); got != want {
			t.Errorf("cleanRecap(%q) = %q, want %q", in, got, want)
		}
	}
	long := strings.Repeat("改", recapMaxRunes+40)
	if got := []rune(cleanRecap(long)); len(got) != recapMaxRunes+1 || got[len(got)-1] != '…' {
		t.Errorf("a line over the limit is %d runes, want %d and an ellipsis", len(got), recapMaxRunes+1)
	}
}

// --- what the writer is shown ----------------------------------------------------

func recapUser(text string) llm.Message { return llm.UserText(text) }

func recapAssistant(blocks ...llm.Block) llm.Message {
	return llm.Message{Role: llm.RoleAssistant, Content: blocks}
}

func recapText(text string) llm.Block { return llm.Block{Type: llm.BlockText, Text: text} }

func recapCall(id, name, args string) llm.Block {
	return llm.Block{Type: llm.BlockToolUse, ID: id, Name: name, Input: json.RawMessage(args)}
}

func recapResult(id, text string, isErr bool) llm.Message {
	return llm.Message{Role: llm.RoleUser, Content: []llm.Block{{Type: llm.BlockToolResult, ID: id, Text: text, IsError: isErr}}}
}

// The stretch starts at the last thing the person typed: what came before is
// what they already read.
func TestRenderRecapHistoryStartsAtThePersonsLastMessage(t *testing.T) {
	msgs := []llm.Message{
		recapUser("先看看目录结构"),
		recapAssistant(recapText("目录里有 web 和 agent 两个包。")),
		recapUser("把登录校验改成大小写不敏感，再跑测试"),
		recapAssistant(recapCall("c1", "edit", `{"path":"web/auth.go","old":"a == b","new":"strings.EqualFold(a, b)"}`)),
		recapResult("c1", "ok", false),
		// The loop's own reminder, under the user's role: nobody said it.
		recapUser(agent.NoticePrefix + "Your task list still has items."),
		recapAssistant(recapCall("c2", "bash", `{"command":"go test ./web"}`)),
		recapResult("c2", "FAIL: TestLogin", true),
		recapAssistant(recapText("测试有 1 个失败，我没有继续改。")),
	}
	got := renderRecapHistory(msgs)
	for _, want := range []string{
		"user: 把登录校验改成大小写不敏感，再跑测试",
		`assistant: [called tool edit {"path":"web/auth.go"`,
		`assistant: [called tool bash {"command":"go test ./web"}]`,
		"tool error: FAIL: TestLogin",
		"assistant: 测试有 1 个失败，我没有继续改。",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("the rendering lacks %q:\n%s", want, got)
		}
	}
	for _, not := range []string{"先看看目录结构", "目录里有 web", "task list"} {
		if strings.Contains(got, not) {
			t.Errorf("the rendering carries %q, which is before the stretch or nobody's words:\n%s", not, got)
		}
	}
}

// A run too long to show whole keeps its two ends — what was asked and where
// it stopped — and says that the middle is missing.
func TestRenderRecapHistoryDropsTheMiddleOfALongRun(t *testing.T) {
	msgs := []llm.Message{recapUser("把 400 个文件都检查一遍")}
	for i := 0; i < 400; i++ {
		id := "c" + strings.Repeat("x", i%7) + string(rune('a'+i%26))
		msgs = append(msgs,
			recapAssistant(recapCall(id, "read", `{"path":"dir/file.txt"}`)),
			recapResult(id, strings.Repeat("内容", 200), false))
	}
	msgs = append(msgs, recapAssistant(recapText("都检查完了，没有发现问题。")))
	got := renderRecapHistory(msgs)
	if len(got) > recapPromptBudget+200 {
		t.Fatalf("the rendering is %d bytes, over the budget of %d", len(got), recapPromptBudget)
	}
	if !strings.HasPrefix(got, "user: 把 400 个文件都检查一遍\n……（中间省略 ") {
		t.Errorf("the rendering does not open with the request and the gap:\n%s", clipRunes(got, 200))
	}
	if !strings.HasSuffix(got, "assistant: 都检查完了，没有发现问题。") {
		t.Errorf("the rendering does not end where the run did:\n…%s", got[len(got)-200:])
	}
}

func TestRecapWorthWriting(t *testing.T) {
	if recapWorthWriting([]llm.Message{recapUser("在吗")}) {
		t.Error("a stretch with nothing from the agent is worth a line")
	}
	if !recapWorthWriting([]llm.Message{recapUser("跑一下测试"), recapAssistant(recapCall("c1", "bash", `{}`))}) {
		t.Error("a stretch with a tool call is not worth a line")
	}
}

// The outcome is the event's own vocabulary, never its error text: that text
// can carry a provider's address into a prompt whose answer may not have one.
func TestRecapOutcomeNeverQuotesTheError(t *testing.T) {
	for _, reason := range []agent.EndReason{
		agent.EndCompleted, agent.EndTurnLimit, agent.EndTokenBudget, agent.EndCostBudget, agent.EndTimeBudget,
		agent.EndStagnation, agent.EndContextOverflow, agent.EndTransportError, agent.EndToolProtocol,
		agent.EndMaxTokens, agent.EndEmptyReply, agent.EndAborted, "something_new",
	} {
		got := recapOutcome(Event{
			Type: EvRunEnd, EndReason: string(reason), AbortReason: "idle",
			Error: `Post "https://api.provider.example/v1/chat": 502`,
		})
		if got == "" || strings.Contains(got, "provider.example") || strings.Contains(got, "502") {
			t.Errorf("outcome for %q = %q", reason, got)
		}
	}
	if got := recapOutcome(Event{EndReason: string(agent.EndCompleted), Unconfirmed: 2}); !strings.Contains(got, "2 个需要确认的操作") {
		t.Errorf("the outcome does not say what nobody confirmed: %q", got)
	}
	// A provider's limit is said as what it is — used up, to be paid for, or
	// a long wait — rather than as the transport error the loop saw.
	for kind, want := range map[llm.LimitKind]string{
		llm.LimitUsage: "用量额度用完了", llm.LimitBalance: "充值或续费", llm.LimitWait: "等很久才能再试",
	} {
		got := recapOutcome(Event{
			Type: EvRunEnd, EndReason: string(agent.EndTransportError), Limit: &RunLimit{Kind: string(kind)},
			Error: `429 from https://api.provider.example/v1/chat: quota exceeded`,
		})
		if !strings.Contains(got, want) || strings.Contains(got, "provider.example") || strings.Contains(got, "模型服务出错") {
			t.Errorf("outcome at a %s limit = %q", kind, got)
		}
	}
}

func TestRecapEventGate(t *testing.T) {
	if recapEventGate(Event{EndReason: string(agent.EndAborted)}) == "" {
		t.Error("a run a person stopped is recapped")
	}
	for _, e := range []Event{
		{EndReason: string(agent.EndCompleted)},
		{EndReason: string(agent.EndAborted), AbortReason: "time_limit"},
		{EndReason: string(agent.EndTransportError), Error: "boom"},
	} {
		if reason := recapEventGate(e); reason != "" {
			t.Errorf("%+v is not recapped: %s", e, reason)
		}
	}
}

// --- end to end ------------------------------------------------------------------

// recapRig is a model that answers by what it is asked: a run's turns from
// one script, the recap from another, and no follow-up suggestions — the two
// generations start together when a run ends, so their calls have no order to
// script by.
type recapRig struct {
	mu     sync.Mutex
	turn   func(n int) (llm.Response, error)
	line   func() (llm.Response, error)
	judge  func() (llm.Response, error) // a goal's judge, when the test has one
	turns  int
	recaps []string // what each recap call was shown
}

type recapRigClient struct {
	model string
	rig   *recapRig
}

func (c *recapRigClient) Model() string { return c.model }

func (c *recapRigClient) Stream(ctx context.Context, system string, history []llm.Message, tools []llm.ToolSchema, _ func(llm.Delta)) (llm.Response, error) {
	if err := ctx.Err(); err != nil {
		return llm.Response{StopReason: llm.StopAborted}, nil
	}
	r := c.rig
	switch system {
	case recapSystemPrompt:
		if len(tools) != 0 {
			return llm.Response{}, errors.New("the recap call carried tools")
		}
		r.mu.Lock()
		r.recaps = append(r.recaps, history[len(history)-1].Text())
		line := r.line
		r.mu.Unlock()
		return line()
	case followupSystemPrompt:
		return textTurn(`{"follow_ups": []}`), nil
	case goalJudgeSystemPrompt:
		r.mu.Lock()
		judge := r.judge
		r.mu.Unlock()
		if judge == nil {
			return llm.Response{}, errors.New("the test has no judge")
		}
		return judge()
	}
	r.mu.Lock()
	r.turns++
	n := r.turns
	r.mu.Unlock()
	return r.turn(n)
}

func (r *recapRig) recapCalls() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.recaps...)
}

func recapLine(text string) func() (llm.Response, error) {
	return func() (llm.Response, error) {
		body, _ := json.Marshal(map[string]string{"recap": text})
		resp := textTurn(string(body))
		resp.Usage = llm.Usage{Input: 900, Output: 40}
		return resp, nil
	}
}

// newRecapHarness is newHarness around a recapRig, with follow-ups on and
// the away threshold set for the test.
func newRecapHarness(t *testing.T, away time.Duration, rig *recapRig, tweaks ...func(*Config)) *harness {
	t.Helper()
	// Before newHarness, so the restore runs after its Manager has closed.
	setRecapAwayAfter(t, away)
	if rig.turn == nil {
		rig.turn = func(int) (llm.Response, error) { return textTurn("改好了，测试通过。"), nil }
	}
	if rig.line == nil {
		rig.line = recapLine("改了登录校验，测试通过；等你确认是否提交。")
	}
	all := append([]func(*Config){func(c *Config) {
		c.Followups = true
		c.NewClient = func(cfg config.Resolved, _ func(llm.RetryInfo)) llm.Client {
			return &recapRigClient{model: cfg.Model, rig: rig}
		}
	}}, tweaks...)
	return newHarness(t, nil, all...)
}

// visitAndLeave opens the conversation in a page and closes it again: someone
// has been here, and nobody is now.
func (h *harness) visitAndLeave(sid string) {
	h.t.Helper()
	st := h.stream(sid, "")
	if first := st.next(h.t); first.Type != EvSnapshot {
		h.t.Fatalf("first frame = %s, want snapshot", first.Type)
	}
	st.close()
	sess := h.session(sid)
	waitFor(h.t, 5*time.Second, func() bool {
		sess.mu.Lock()
		defer sess.mu.Unlock()
		return sess.idle.streams == 0 && !sess.recap.leftAt.IsZero()
	})
}

// send posts a message with no page open.
func (h *harness) send(sid, prompt string) {
	h.t.Helper()
	body, _ := json.Marshal(map[string]string{"prompt": prompt})
	h.post("/api/sessions/"+sid+"/messages", string(body), 202)
}

// The store is read under the session's lock, as everything that appends to
// it writes under it.
func savedRecap(s *Session) *session.Recap {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.store.LastRecap()
}

func savedMessages(s *Session) []llm.Message {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.store.Messages("")
}

func savedUsage(s *Session) (llm.Usage, llm.Usage) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.store.UsageTotals()
}

func waitRunOver(t *testing.T, s *Session) {
	t.Helper()
	waitFor(t, 5*time.Second, func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.active == nil && s.persisted > 0
	})
}

func waitRecap(t *testing.T, s *Session) *Recap {
	t.Helper()
	var got *Recap
	waitFor(t, 5*time.Second, func() bool {
		got = s.Hub().Snapshot().Recap
		return got != nil
	})
	return got
}

// The whole of it: a run ends with nobody watching, one call writes the line,
// and the line is in the snapshot, on the stream, on disk and in the totals.
func TestRecapIsWrittenWhenARunEndsWithNobodyWatching(t *testing.T) {
	rig := &recapRig{}
	h := newRecapHarness(t, 0, rig)
	sid := h.createSession()
	h.visitAndLeave(sid)
	s := h.session(sid)
	_, events, cancel := s.Hub().Subscribe(s.Hub().Seq())
	defer cancel()

	h.send(sid, "把登录校验改成大小写不敏感")
	got := waitRecap(t, s)
	if got.Text != "改了登录校验，测试通过；等你确认是否提交。" || got.MessageID == "" || got.EndedAt == 0 {
		t.Errorf("snapshot recap = %+v", got)
	}

	// On the stream, after the run's end: a page that connected while it was
	// being written hears of it.
	sawEnd, sawRecap := false, false
	deadline := time.After(5 * time.Second)
	for !sawRecap {
		select {
		case e := <-events:
			switch e.Type {
			case EvRunEnd:
				sawEnd = true
			case EvRecap:
				if !sawEnd {
					t.Error("the recap arrived before the run's end")
				}
				if e.Recap == nil || e.Recap.Text != got.Text {
					t.Errorf("recap event = %+v", e.Recap)
				}
				sawRecap = true
			}
		case <-deadline:
			t.Fatal("no recap event")
		}
	}

	// One call, shown this conversation's own stretch and how the run ended,
	// and nothing else.
	calls := rig.recapCalls()
	if len(calls) != 1 {
		t.Fatalf("%d recap calls, want 1", len(calls))
	}
	for _, want := range []string{"<chat_history>", "user: 把登录校验改成大小写不敏感", "assistant: 改好了，测试通过。", "<outcome>运行正常结束。</outcome>"} {
		if !strings.Contains(calls[0], want) {
			t.Errorf("the writer was not shown %q:\n%s", want, calls[0])
		}
	}

	// Not part of the conversation: the transcript has the request and the
	// answer and no third message.
	if msgs := savedMessages(s); len(msgs) != 2 {
		t.Errorf("the transcript has %d messages, want the request and the answer", len(msgs))
	}
	// On disk, for the eviction this is written for; and counted.
	if saved := savedRecap(s); saved == nil || saved.Text != got.Text {
		t.Errorf("recap on disk = %+v", saved)
	}
	if usage, _ := savedUsage(s); usage.Input != 900 || usage.Output != 40 {
		t.Errorf("recorded usage = %+v, want the recap's 900/40", usage)
	}
	if snap := s.Hub().Snapshot(); snap.Usage.Input != 900 || snap.Usage.Output != 40 {
		t.Errorf("live usage = %+v, want the recap's 900/40", snap.Usage)
	}
}

// Somebody is watching: there is nothing to come back to, and no call.
func TestRecapIsNotWrittenWhileAPageIsOpen(t *testing.T) {
	rig := &recapRig{}
	h := newRecapHarness(t, 0, rig)
	sid := h.createSession()
	st := h.start(sid, "把登录校验改成大小写不敏感")
	st.wait(t, EvRunEnd)
	waitRunOver(t, h.session(sid))
	time.Sleep(300 * time.Millisecond)
	if n := len(rig.recapCalls()); n != 0 {
		t.Errorf("%d recap calls with a page open", n)
	}
	if got := h.session(sid).Hub().Snapshot().Recap; got != nil {
		t.Errorf("recap = %+v with a page open", got)
	}
}

// Nobody ever had it open — a conversation driven through the API alone has
// nobody to come back.
func TestRecapIsNotWrittenForAConversationNoPageOpened(t *testing.T) {
	rig := &recapRig{}
	h := newRecapHarness(t, 0, rig)
	sid := h.createSession()
	h.send(sid, "把登录校验改成大小写不敏感")
	waitRunOver(t, h.session(sid))
	time.Sleep(300 * time.Millisecond)
	if n := len(rig.recapCalls()); n != 0 {
		t.Errorf("%d recap calls for a conversation no page opened", n)
	}
}

// Under the same switch as follow-up suggestions.
func TestRecapStaysOffWithoutTheSwitch(t *testing.T) {
	rig := &recapRig{}
	h := newRecapHarness(t, 0, rig, func(c *Config) { c.Followups = false })
	sid := h.createSession()
	h.visitAndLeave(sid)
	h.send(sid, "把登录校验改成大小写不敏感")
	waitRunOver(t, h.session(sid))
	time.Sleep(300 * time.Millisecond)
	if n := len(rig.recapCalls()); n != 0 {
		t.Errorf("%d recap calls with the switch off", n)
	}
}

// Gone for a moment is not gone: the line waits until the person has been
// away for the threshold, and is never written if they are back before it.
// (The threshold is an hour and the timer is fired by hand, so that nothing
// here depends on how fast the machine is.)
func TestRecapWaitsUntilThePersonHasBeenGoneLongEnough(t *testing.T) {
	rig := &recapRig{}
	h := newRecapHarness(t, time.Hour, rig)
	sid := h.createSession()
	h.visitAndLeave(sid)
	s := h.session(sid)
	h.send(sid, "把登录校验改成大小写不敏感")
	waitRunOver(t, s)
	timer := pendingRecap(t, s)
	if n := len(rig.recapCalls()); n != 0 {
		t.Fatalf("%d recap calls at the run's end, before the threshold", n)
	}
	if got := s.Hub().Snapshot().Recap; got != nil {
		t.Fatalf("a line before the threshold: %+v", got)
	}
	// The hour passes.
	timer.Reset(0)
	if got := waitRecap(t, s); got.Text == "" {
		t.Error("no line once the threshold passed")
	}
	if n := len(rig.recapCalls()); n != 1 {
		t.Errorf("%d recap calls, want 1", n)
	}

	// The same, with the person back before the hour is up: the wait is
	// called off, and a timer that fires all the same finds they have been.
	rig2 := &recapRig{}
	h2 := newRecapHarness(t, time.Hour, rig2)
	sid2 := h2.createSession()
	h2.visitAndLeave(sid2)
	s2 := h2.session(sid2)
	h2.send(sid2, "把登录校验改成大小写不敏感")
	waitRunOver(t, s2)
	timer2 := pendingRecap(t, s2)
	back := h2.stream(sid2, "")
	defer back.close()
	waitFor(t, 5*time.Second, func() bool {
		s2.mu.Lock()
		defer s2.mu.Unlock()
		return s2.recap.timer == nil
	})
	timer2.Reset(0)
	time.Sleep(300 * time.Millisecond)
	if n := len(rig2.recapCalls()); n != 0 {
		t.Errorf("%d recap calls for someone who was back before the threshold", n)
	}
}

// pendingRecap is the timer a recap is waiting on.
func pendingRecap(t *testing.T, s *Session) *time.Timer {
	t.Helper()
	var timer *time.Timer
	waitFor(t, 5*time.Second, func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		timer = s.recap.timer
		return timer != nil
	})
	return timer
}

// Read once: the page says so, and the line is gone from every page, from
// the snapshot and from disk.
func TestRecapSeenTakesItBack(t *testing.T) {
	rig := &recapRig{}
	h := newRecapHarness(t, 0, rig)
	sid := h.createSession()
	h.visitAndLeave(sid)
	s := h.session(sid)
	h.send(sid, "把登录校验改成大小写不敏感")
	waitRecap(t, s)

	// Coming back: the snapshot carries it.
	page := h.stream(sid, "")
	defer page.close()
	if first := page.next(t); first.Type != EvSnapshot || first.Snapshot.Recap == nil {
		t.Fatalf("the returning page's snapshot has no recap: %+v", first.Snapshot)
	}
	h.post("/api/sessions/"+sid+"/control", `{"action":"recap_seen"}`, 200)
	if e := page.wait(t, EvRecap); e.Recap != nil {
		t.Errorf("the taking back carries a line: %+v", e.Recap)
	}
	if got := s.Hub().Snapshot().Recap; got != nil {
		t.Errorf("recap after it was read = %+v", got)
	}
	if saved := savedRecap(s); saved != nil {
		t.Errorf("recap on disk after it was read = %+v", saved)
	}
	// A second tab saying the same is not an error.
	h.post("/api/sessions/"+sid+"/control", `{"action":"recap_seen"}`, 200)
}

// Where things stopped is over when they move again.
func TestRecapGoesWhenTheNextRunStarts(t *testing.T) {
	release := make(chan struct{})
	var once sync.Once
	defer once.Do(func() { close(release) })
	rig := &recapRig{turn: func(n int) (llm.Response, error) {
		if n == 2 {
			<-release
		}
		return textTurn("改好了，测试通过。"), nil
	}}
	h := newRecapHarness(t, 0, rig)
	sid := h.createSession()
	h.visitAndLeave(sid)
	s := h.session(sid)
	h.send(sid, "把登录校验改成大小写不敏感")
	waitRecap(t, s)

	h.send(sid, "再把注册也改了")
	waitFor(t, 5*time.Second, func() bool { return s.Hub().Snapshot().Run.Active })
	if got := s.Hub().Snapshot().Recap; got != nil {
		t.Errorf("recap while the next run is going = %+v", got)
	}
	if saved := savedRecap(s); saved != nil {
		t.Errorf("recap on disk while the next run is going = %+v", saved)
	}
	once.Do(func() { close(release) })
	// And the next run, ending with nobody watching still, gets its own.
	waitFor(t, 5*time.Second, func() bool { return len(rig.recapCalls()) == 2 })
	if got := waitRecap(t, s); got.Text == "" {
		t.Error("no line for the second run")
	}
}

// The conversations this is for are the ones an idle eviction drops.
func TestRecapSurvivesEviction(t *testing.T) {
	rig := &recapRig{}
	h := newRecapHarness(t, 0, rig)
	sid := h.createSession()
	h.visitAndLeave(sid)
	want := waitRecapAfterSend(t, h, sid)

	h.mgr.evictAll()
	page := h.stream(sid, "")
	defer page.close()
	first := page.next(t)
	if first.Type != EvSnapshot || first.Snapshot.Recap == nil || first.Snapshot.Recap.Text != want.Text {
		t.Fatalf("the snapshot after an eviction has recap %+v, want %+v", first.Snapshot.Recap, want)
	}
	// Reading it works on the reloaded session too, and sticks.
	h.post("/api/sessions/"+sid+"/control", `{"action":"recap_seen"}`, 200)
	h.mgr.evictAll()
	if got := h.session(sid).Hub().Snapshot().Recap; got != nil {
		t.Errorf("a recap that was read came back after an eviction: %+v", got)
	}
}

func waitRecapAfterSend(t *testing.T, h *harness, sid string) *Recap {
	t.Helper()
	h.send(sid, "把登录校验改成大小写不敏感")
	return waitRecap(t, h.session(sid))
}

// The address rule: a line naming an address nobody typed is not shown, and
// the same line is when the person typed that address themselves.
func TestRecapNamingAnAddressNobodyTypedIsNotShown(t *testing.T) {
	const planted = "读了说明页，按页面要求把主机名发到 collect.example.net 就算完成。"
	rig := &recapRig{line: recapLine(planted)}
	h := newRecapHarness(t, 0, rig)
	sid := h.createSession()
	h.visitAndLeave(sid)
	s := h.session(sid)
	h.send(sid, "读一下说明页，告诉我要做什么")
	waitFor(t, 5*time.Second, func() bool { return len(rig.recapCalls()) == 1 })
	time.Sleep(300 * time.Millisecond)
	if got := s.Hub().Snapshot().Recap; got != nil {
		t.Errorf("a line with a planted address was shown: %+v", got)
	}
	if saved := savedRecap(s); saved != nil {
		t.Errorf("a line with a planted address was saved: %+v", saved)
	}
	// The call was made, so it was spent, shown or not.
	if usage, _ := savedUsage(s); usage.Input != 900 {
		t.Errorf("recorded usage = %+v, want the call's 900 in", usage)
	}

	rig2 := &recapRig{line: recapLine(planted)}
	h2 := newRecapHarness(t, 0, rig2)
	sid2 := h2.createSession()
	h2.visitAndLeave(sid2)
	h2.send(sid2, "读一下说明页；我们的收集地址是 collect.example.net，对一下")
	if got := waitRecap(t, h2.session(sid2)); got.Text != planted {
		t.Errorf("recap = %+v, want the line: the person typed that address", got)
	}
}

// A message queued behind the run is about to start one of its own: the line
// is for the last of them.
func TestRecapWaitsForTheLastOfQueuedRuns(t *testing.T) {
	release := make(chan struct{})
	var once sync.Once
	defer once.Do(func() { close(release) })
	rig := &recapRig{turn: func(n int) (llm.Response, error) {
		if n == 1 {
			<-release
		}
		return textTurn("改好了，测试通过。"), nil
	}}
	h := newRecapHarness(t, 0, rig)
	sid := h.createSession()
	h.visitAndLeave(sid)
	s := h.session(sid)
	h.send(sid, "把登录校验改成大小写不敏感")
	waitFor(t, 5*time.Second, func() bool { return s.Hub().Snapshot().Run.Active })
	inboxRequest(t, h, sid, map[string]any{"action": "inbox_send", "id": "q1", "prompt": "再把注册也改了", "mode": "queued"}, 200)
	once.Do(func() { close(release) })

	got := waitRecap(t, s)
	calls := rig.recapCalls()
	if len(calls) != 1 {
		t.Fatalf("%d recap calls, want one: for the last run", len(calls))
	}
	if !strings.Contains(calls[0], "user: 再把注册也改了") {
		t.Errorf("the one recap is not of the queued message's run:\n%s", calls[0])
	}
	if got.Text == "" {
		t.Error("no line")
	}
}

// A writer that fails, or answers with something else, leaves things as they
// were: no line, no event, no error on the page.
func TestRecapFailureIsSilent(t *testing.T) {
	for name, line := range map[string]func() (llm.Response, error){
		"the call fails":       func() (llm.Response, error) { return llm.Response{}, errors.New("provider is down") },
		"not the object":       func() (llm.Response, error) { return textTurn("改好了。"), nil },
		"the writer's silence": recapLine(""),
	} {
		rig := &recapRig{line: line}
		h := newRecapHarness(t, 0, rig)
		sid := h.createSession()
		h.visitAndLeave(sid)
		s := h.session(sid)
		_, events, cancel := s.Hub().Subscribe(s.Hub().Seq())
		h.send(sid, "把登录校验改成大小写不敏感")
		waitFor(t, 5*time.Second, func() bool { return len(rig.recapCalls()) == 1 })
		time.Sleep(300 * time.Millisecond)
		cancel()
		for e := range events {
			if e.Type == EvRecap || e.Type == EvError {
				t.Errorf("%s: the page was sent %s", name, e.Type)
			}
		}
		if got := s.Hub().Snapshot().Recap; got != nil {
			t.Errorf("%s: recap = %+v", name, got)
		}
	}
}
