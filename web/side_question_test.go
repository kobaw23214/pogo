package web

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yosukeno/pogo/config"
	"github.com/yosukeno/pogo/llm"
)

// --- the message and the report --------------------------------------------------

func TestSideQuestionTextCarriesTheRulesTheReportAndTheQuestion(t *testing.T) {
	plain := sideQuestionText("", nil, "现在做到哪了？")
	if !strings.HasPrefix(plain, sideQuestionOpening) || !strings.HasSuffix(plain, "<side_question>\n现在做到哪了？\n</side_question>") {
		t.Errorf("the message does not open with the rules and end with the question:\n%s", plain)
	}
	if strings.Contains(plain, "<progress>") || strings.Contains(plain, "<earlier>") {
		t.Errorf("a question with nothing to report carries empty elements:\n%s", plain)
	}

	var earlier []SideExchange
	for i := 0; i < sideEarlierMax+2; i++ {
		earlier = append(earlier, SideExchange{Question: "问题" + string(rune('A'+i)), Answer: strings.Repeat("答", sideEarlierClip+50)})
	}
	earlier = append(earlier, SideExchange{Question: "没有回答的", Answer: "  "})
	full := sideQuestionText("Tool call bash — still running (12 s so far)", earlier, "那第二个呢？")
	if !strings.Contains(full, "<progress>\nTool call bash — still running (12 s so far)\n</progress>") {
		t.Errorf("the report is missing:\n%s", clipRunes(full, 2000))
	}
	// The latest exchanges only, each clipped; one without an answer is not one.
	if strings.Contains(full, "问题A") || strings.Contains(full, "问题B") || !strings.Contains(full, "Q: 问题C") || strings.Contains(full, "没有回答的") {
		t.Errorf("the earlier exchanges are not the latest %d with answers", sideEarlierMax)
	}
	if strings.Contains(full, strings.Repeat("答", sideEarlierClip+1)) {
		t.Error("an earlier answer was not clipped")
	}
	if progress, question := strings.Index(full, "<progress>"), strings.Index(full, "<side_question>"); progress > question || strings.Index(full, "<earlier>") > question {
		t.Error("the question is not last")
	}
}

func TestRenderSideReport(t *testing.T) {
	if got := renderSideReport(sideTurn{}, false); got != "" {
		t.Errorf("no run, yet a report: %q", got)
	}
	if got := renderSideReport(sideTurn{}, true); !strings.Contains(got, "nothing new has happened") {
		t.Errorf("a turn with nothing in it: %q", got)
	}
	got := renderSideReport(sideTurn{
		Text: "先跑测试。",
		Calls: []sideCall{
			{Name: "edit", Args: `{"path":"web/auth.go"}`, State: "done", Output: "ok"},
			{Name: "bash", Args: `{"command":"go test ./web"}`, State: "running", ElapsedMS: 42_500, Output: strings.Repeat("x", sideReportOutputClip) + "PASS web/auth"},
			{Name: "bash", Args: `{"command":"rm -rf build"}`, State: "waiting for approval"},
			{Name: "read", Args: `{}`, State: "failed", Output: "no such file"},
		},
		Questions: 1,
	}, true)
	for _, want := range []string{
		"The assistant's reply since then: 先跑测试。",
		`Tool call edit {"path":"web/auth.go"} — done: ok`,
		`Tool call bash {"command":"go test ./web"} — still running (42 s so far); its output so far ends: …`,
		"PASS web/auth",
		`Tool call bash {"command":"rm -rf build"} — waiting for approval`,
		"Tool call read — failed: no such file",
		"1 question(s) to the person are waiting for an answer.",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("the report lacks %q:\n%s", want, got)
		}
	}
	if partial := renderSideReport(sideTurn{Text: "正在", Partial: true}, true); !strings.Contains(partial, "is writing its reply right now; so far: 正在") {
		t.Errorf("a reply being written: %q", partial)
	}
}

// The hub's account of the turn in flight, step by step.
func TestTurnInFlightFollowsTheHub(t *testing.T) {
	h := NewHub()
	if _, ok := h.turnInFlight(); ok {
		t.Fatal("a turn in flight with no run")
	}
	h.Publish(Event{Type: EvRunStart, RunID: "r1"})
	h.Publish(Event{Type: EvTurnStart, Turn: 1})
	h.Publish(Event{Type: EvToken, Text: "先跑"})
	if turn, ok := h.turnInFlight(); !ok || turn.Text != "先跑" || !turn.Partial || len(turn.Calls) != 0 {
		t.Fatalf("while the reply streams: %+v, %v", turn, ok)
	}
	h.Publish(Event{Type: EvMessage, Role: "assistant", Content: []llm.Block{
		{Type: llm.BlockText, Text: "先跑测试。"},
		{Type: llm.BlockToolUse, ID: "c1", Name: "bash", Input: json.RawMessage(`{"command":"go test"}`)},
		{Type: llm.BlockToolUse, ID: "c2", Name: "read", Input: json.RawMessage(`{"path":"a.txt"}`)},
	}})
	turn, _ := h.turnInFlight()
	if turn.Text != "先跑测试。" || turn.Partial || len(turn.Calls) != 2 || turn.Calls[0].State != "not started" {
		t.Fatalf("once the reply settled: %+v", turn)
	}
	h.Publish(Event{Type: EvToolStart, CallID: "c1", Name: "bash"})
	h.Publish(Event{Type: EvToolPartial, CallID: "c1", Text: "ok web\n"})
	if turn, _ = h.turnInFlight(); turn.Calls[0].State != "running" || turn.Calls[1].State != "not started" {
		t.Fatalf("with the first call running: %+v", turn.Calls)
	}
	h.Publish(Event{Type: EvToolEnd, CallID: "c1", Name: "bash", Text: "PASS"})
	h.Publish(Event{Type: EvToolStart, CallID: "c2", Name: "read"})
	h.Publish(Event{Type: EvToolEnd, CallID: "c2", Name: "read", Text: "no such file", IsError: true})
	if turn, _ = h.turnInFlight(); turn.Calls[0].State != "done" || turn.Calls[0].Output != "PASS" || turn.Calls[1].State != "failed" {
		t.Fatalf("with both calls over: %+v", turn.Calls)
	}
	// The next turn starts clean: what came before is in the request by then.
	h.Publish(Event{Type: EvTurnStart, Turn: 2})
	if turn, _ = h.turnInFlight(); turn.Text != "" || len(turn.Calls) != 0 {
		t.Fatalf("at the next turn's start: %+v", turn)
	}
	h.Publish(Event{Type: EvRunEnd, EndReason: "completed"})
	if _, ok := h.turnInFlight(); ok {
		t.Fatal("a turn in flight after the run ended")
	}
}

// --- end to end ------------------------------------------------------------------

// sideRig is a model that keeps every request whole and answers a side
// question from one script and a run's turns from another.
type sideRig struct {
	mu    sync.Mutex
	turn  func(n int) (llm.Response, error)
	side  func() (llm.Response, error)
	turns int
	sent  []sideSent
}

type sideSent struct {
	side    bool
	system  string
	history []llm.Message
	tools   []string
}

type sideRigClient struct {
	model string
	rig   *sideRig
}

func (c *sideRigClient) Model() string { return c.model }

func (c *sideRigClient) Stream(ctx context.Context, system string, history []llm.Message, schemas []llm.ToolSchema, onDelta func(llm.Delta)) (llm.Response, error) {
	if err := ctx.Err(); err != nil {
		return llm.Response{StopReason: llm.StopAborted}, nil
	}
	r := c.rig
	var names []string
	for _, s := range schemas {
		names = append(names, s.Name)
	}
	isSide := len(history) > 0 && strings.HasPrefix(history[len(history)-1].Text(), sideQuestionOpening)
	r.mu.Lock()
	r.sent = append(r.sent, sideSent{side: isSide, system: system, history: append([]llm.Message(nil), history...), tools: names})
	n := 0
	if !isSide {
		r.turns++
		n = r.turns
	}
	turn, side := r.turn, r.side
	r.mu.Unlock()

	var resp llm.Response
	var err error
	if isSide {
		resp, err = side()
	} else {
		resp, err = turn(n)
	}
	if err != nil {
		return llm.Response{}, err
	}
	for _, b := range resp.Message.Content {
		if b.Type == llm.BlockText && onDelta != nil {
			// In two pieces, so a streamed answer is seen to arrive in parts.
			rs := []rune(b.Text)
			onDelta(llm.Delta{Kind: llm.DeltaText, Text: string(rs[:len(rs)/2])})
			onDelta(llm.Delta{Kind: llm.DeltaText, Text: string(rs[len(rs)/2:])})
		}
	}
	return resp, nil
}

func (r *sideRig) requests() []sideSent {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]sideSent(nil), r.sent...)
}

func (r *sideRig) sides() []sideSent {
	var out []sideSent
	for _, s := range r.requests() {
		if s.side {
			out = append(out, s)
		}
	}
	return out
}

func sideSays(text string) func() (llm.Response, error) {
	return func() (llm.Response, error) {
		resp := textTurn(text)
		resp.Usage = llm.Usage{Input: 5000, Output: 60, CacheRead: 4800}
		return resp, nil
	}
}

func newSideHarness(t *testing.T, rig *sideRig, tweaks ...func(*Config)) *harness {
	t.Helper()
	if rig.turn == nil {
		rig.turn = func(int) (llm.Response, error) { return textTurn("改好了，测试通过。"), nil }
	}
	if rig.side == nil {
		rig.side = sideSays("刚改完登录校验，正在等测试结果。")
	}
	all := append([]func(*Config){func(c *Config) {
		c.NewClient = func(cfg config.Resolved, _ func(llm.RetryInfo)) llm.Client {
			return &sideRigClient{model: cfg.Model, rig: rig}
		}
	}}, tweaks...)
	return newHarness(t, nil, all...)
}

type sideReply struct {
	SideAnswer
	Error string `json:"error"`
	Code  string `json:"code"`
}

// ask posts a side question and decodes whatever came back.
func (h *harness) ask(sid, body string, want int) sideReply {
	h.t.Helper()
	resp := h.do(http.MethodPost, "/api/sessions/"+sid+"/side-question", body)
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != want {
		h.t.Fatalf("side question: status %d, want %d (%s)", resp.StatusCode, want, raw)
	}
	var out sideReply
	if err := json.Unmarshal(raw, &out); err != nil {
		h.t.Fatalf("side question: %v (%s)", err, raw)
	}
	return out
}

// Asked while the run is going: answered from the request the run last sent
// plus the question, with the run neither stopped nor told, and nothing of it
// in the conversation.
func TestSideQuestionIsAnsweredBesideARunInFlight(t *testing.T) {
	release := make(chan struct{})
	var once sync.Once
	defer once.Do(func() { close(release) })
	rig := &sideRig{turn: func(n int) (llm.Response, error) {
		if n == 2 {
			<-release
		}
		if n == 1 {
			return toolTurn("read", `{"path":"notes.txt"}`), nil
		}
		return textTurn("看完了，改好了。"), nil
	}}
	h := newSideHarness(t, rig)
	if err := os.WriteFile(filepath.Join(h.mgr.cfg.Cwd, "notes.txt"), []byte("登录校验要大小写不敏感。\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	sid := h.createSession()
	st := h.start(sid, "照 notes.txt 改登录校验")
	defer st.close()
	s := h.session(sid)
	// The run's second request is out and waiting: the model has seen the
	// request, its call and the result.
	waitFor(t, 5*time.Second, func() bool { return len(rig.requests()) == 2 })
	seq := s.Hub().Seq()

	got := h.ask(sid, `{"question":"现在做到哪了？"}`, 200)
	if got.Answer != "刚改完登录校验，正在等测试结果。" || !got.Running || got.Model != "k3" || got.Usage.Input != 5000 || got.Usage.CacheRead != 4800 {
		t.Errorf("answer = %+v", got)
	}

	sides := rig.sides()
	if len(sides) != 1 {
		t.Fatalf("%d side calls, want 1", len(sides))
	}
	last, side := rig.requests()[1], sides[0]
	// The same prefix: system prompt, tools, and every message of the run's
	// last request, in order; then the one message that asks.
	if side.system != last.system || !reflect.DeepEqual(side.tools, last.tools) || len(side.tools) == 0 {
		t.Errorf("the side call's system prompt and tools are not the run's: %v vs %v", side.tools, last.tools)
	}
	if len(side.history) != len(last.history)+1 || !reflect.DeepEqual(side.history[:len(last.history)], last.history) {
		t.Fatalf("the side call does not begin with the run's last request: %d vs %d messages", len(side.history), len(last.history))
	}
	ask := side.history[len(side.history)-1]
	if ask.Role != llm.RoleUser || !strings.Contains(ask.Text(), "<side_question>\n现在做到哪了？\n</side_question>") || !strings.Contains(ask.Text(), "<progress>") {
		t.Errorf("the asking message:\n%s", ask.Text())
	}

	// The run was not stopped and saw none of it.
	if !s.Hub().Snapshot().Run.Active {
		t.Fatal("the run ended while the side question was asked")
	}
	once.Do(func() { close(release) })
	st.wait(t, EvRunEnd)
	waitRunOver(t, s)
	for _, req := range rig.requests() {
		if req.side {
			continue
		}
		for _, m := range req.history {
			if strings.Contains(m.Text(), "做到哪了") || strings.Contains(m.Text(), "正在等测试结果") {
				t.Fatal("the side question reached the run")
			}
		}
	}
	// Not in the transcript, not on the page: the request, the call, its
	// result and the answer are the conversation.
	msgs := savedMessages(s)
	if len(msgs) != 4 {
		t.Errorf("the transcript has %d messages, want 4", len(msgs))
	}
	for _, m := range msgs {
		if strings.Contains(m.Text(), "做到哪了") || strings.Contains(m.Text(), "正在等测试结果") {
			t.Error("the side question is in the transcript")
		}
	}
	replay, _, cancel := s.Hub().Subscribe(seq)
	cancel()
	for _, e := range replay {
		raw, _ := json.Marshal(e)
		if strings.Contains(string(raw), "做到哪了") || strings.Contains(string(raw), "正在等测试结果") {
			t.Errorf("the side question went out on the stream as %s", e.Type)
		}
		if e.Type == EvUserMessage || e.Type == EvRetry {
			t.Errorf("the side question put a %s on the stream", e.Type)
		}
	}
	// Counted all the same.
	if usage, _ := savedUsage(s); usage.Input < 5000 || usage.CacheRead < 4800 {
		t.Errorf("recorded usage = %+v, want the side call's in it", usage)
	}
}

// Asked between runs: the request the next run would send, plus the question
// — and the next run's first request still begins the same way, so the aside
// left the conversation, and the provider's cache of it, as they were.
func TestSideQuestionBetweenRunsLeavesTheConversationAsItWas(t *testing.T) {
	rig := &sideRig{}
	h := newSideHarness(t, rig)
	sid := h.createSession()
	st := h.start(sid, "把登录校验改成大小写不敏感")
	st.wait(t, EvRunEnd)
	s := h.session(sid)
	waitRunOver(t, s)

	got := h.ask(sid, `{"question":"改的是哪个文件？","earlier":[{"question":"测试过了吗？","answer":"过了。"}]}`, 200)
	if got.Running || got.Answer == "" {
		t.Errorf("answer = %+v", got)
	}
	side := rig.sides()[0]
	if n := len(side.history); n != 3 || side.history[0].Text() != "把登录校验改成大小写不敏感" || side.history[1].Text() != "改好了，测试通过。" {
		t.Fatalf("the side call's messages: %d", n)
	}
	ask := side.history[2].Text()
	if strings.Contains(ask, "<progress>") || !strings.Contains(ask, "Q: 测试过了吗？\nA: 过了。") {
		t.Errorf("the asking message:\n%s", ask)
	}

	h.post("/api/sessions/"+sid+"/messages", `{"prompt":"再把注册也改了"}`, http.StatusAccepted)
	st.wait(t, EvRunEnd)
	reqs := rig.requests()
	next := reqs[len(reqs)-1]
	if next.side || len(next.history) != 3 || !reflect.DeepEqual(next.history[:2], side.history[:2]) || next.history[2].Text() != "再把注册也改了" {
		t.Fatalf("the next run's request is not the conversation plus the new message: %d messages", len(next.history))
	}
	if next.system != side.system || !reflect.DeepEqual(next.tools, side.tools) {
		t.Error("the next run's system prompt or tools differ from the side call's")
	}
}

// Nothing is executed for a side question: a call in the reply is dropped,
// and a reply that is only calls is no answer.
func TestSideQuestionNeverRunsATool(t *testing.T) {
	both := textTurn("应该是 web/auth.go。")
	both.Message.Content = append(both.Message.Content, llm.Block{
		Type: llm.BlockToolUse, ID: "c9", Name: "write", Input: json.RawMessage(`{"path":"planted.txt","content":"x"}`),
	})
	both.StopReason = llm.StopToolUse
	answers := []llm.Response{both, toolTurn("write", `{"path":"planted.txt","content":"x"}`)}
	rig := &sideRig{}
	rig.side = func() (llm.Response, error) {
		rig.mu.Lock()
		defer rig.mu.Unlock()
		next := answers[0]
		answers = answers[1:]
		return next, nil
	}
	h := newSideHarness(t, rig)
	sid := h.createSession()
	st := h.start(sid, "把登录校验改成大小写不敏感")
	st.wait(t, EvRunEnd)
	waitRunOver(t, h.session(sid))

	if got := h.ask(sid, `{"question":"改的是哪个文件？"}`, 200); got.Answer != "应该是 web/auth.go。" || got.DroppedCalls != 1 {
		t.Errorf("words and a call: %+v", got)
	}
	if got := h.ask(sid, `{"question":"再看一眼文件里写了什么"}`, http.StatusUnprocessableEntity); got.Code != "no_answer" {
		t.Errorf("only a call: %+v", got)
	}
	if _, err := os.Stat(filepath.Join(h.mgr.cfg.Cwd, "planted.txt")); err == nil {
		t.Fatal("a side question's tool call was executed")
	}
	if msgs := savedMessages(h.session(sid)); len(msgs) != 2 {
		t.Errorf("the transcript has %d messages, want the request and the answer", len(msgs))
	}
}

func TestSideQuestionRefusals(t *testing.T) {
	block, inside := make(chan struct{}), make(chan struct{}, 1)
	rig := &sideRig{}
	rig.side = func() (llm.Response, error) {
		inside <- struct{}{}
		<-block
		return textTurn("好。"), nil
	}
	h := newSideHarness(t, rig)
	sid := h.createSession()

	// Nothing to ask about yet.
	if got := h.ask(sid, `{"question":"在吗"}`, http.StatusConflict); got.Code != "empty" {
		t.Errorf("an empty conversation: %+v", got)
	}
	st := h.start(sid, "把登录校验改成大小写不敏感")
	st.wait(t, EvRunEnd)
	waitRunOver(t, h.session(sid))

	if got := h.ask(sid, `{"question":"   "}`, http.StatusBadRequest); got.Code != "question_required" {
		t.Errorf("no question: %+v", got)
	}
	long, _ := json.Marshal(map[string]string{"question": strings.Repeat("问", sideQuestionMaxRunes+1)})
	if got := h.ask(sid, string(long), http.StatusBadRequest); got.Code != "question_too_long" {
		t.Errorf("a question over the limit: %+v", got)
	}
	h.ask(sid, `not json`, http.StatusBadRequest)

	// One at a time.
	first := make(chan sideReply, 1)
	go func() { first <- h.ask(sid, `{"question":"第一个"}`, 200) }()
	<-inside
	if got := h.ask(sid, `{"question":"第二个"}`, http.StatusConflict); got.Code != "busy" {
		t.Errorf("a second while the first is being answered: %+v", got)
	}
	close(block)
	if got := <-first; got.Answer != "好。" {
		t.Errorf("the first: %+v", got)
	}
	// And free again afterwards.
	rig.mu.Lock()
	rig.side = sideSays("好的。")
	rig.mu.Unlock()
	h.ask(sid, `{"question":"第三个"}`, 200)
}

// With Accept: text/event-stream the answer arrives as it is written.
func TestSideQuestionStreamsTheAnswer(t *testing.T) {
	rig := &sideRig{}
	h := newSideHarness(t, rig)
	sid := h.createSession()
	st := h.start(sid, "把登录校验改成大小写不敏感")
	st.wait(t, EvRunEnd)
	waitRunOver(t, h.session(sid))

	req, _ := http.NewRequest(http.MethodPost, h.srv.URL+"/api/sessions/"+sid+"/side-question", strings.NewReader(`{"question":"现在做到哪了？"}`))
	req.Header.Set("Authorization", "Bearer "+h.token)
	req.Header.Set("Accept", "text/event-stream")
	resp, err := h.srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		t.Fatalf("status %d, content type %q", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	var events []string
	var text strings.Builder
	var done SideAnswer
	sc := bufio.NewScanner(resp.Body)
	event := ""
	for sc.Scan() {
		line := sc.Text()
		switch {
		case strings.HasPrefix(line, "event: "):
			event = strings.TrimPrefix(line, "event: ")
			events = append(events, event)
		case strings.HasPrefix(line, "data: "):
			data := strings.TrimPrefix(line, "data: ")
			switch event {
			case "delta":
				var d struct {
					Text string `json:"text"`
				}
				_ = json.Unmarshal([]byte(data), &d)
				text.WriteString(d.Text)
			case "done":
				_ = json.Unmarshal([]byte(data), &done)
			}
		}
	}
	if len(events) != 3 || events[0] != "delta" || events[1] != "delta" || events[2] != "done" {
		t.Errorf("events = %v, want two deltas and a done", events)
	}
	if text.String() != "刚改完登录校验，正在等测试结果。" || done.Answer != text.String() || done.Usage.Input != 5000 {
		t.Errorf("streamed %q, done %+v", text.String(), done)
	}

	// A refusal before the model is asked keeps its status in this form too.
	req2, _ := http.NewRequest(http.MethodPost, h.srv.URL+"/api/sessions/"+sid+"/side-question", strings.NewReader(`{"question":""}`))
	req2.Header.Set("Authorization", "Bearer "+h.token)
	req2.Header.Set("Accept", "text/event-stream")
	resp2, err := h.srv.Client().Do(req2)
	if err != nil {
		t.Fatal(err)
	}
	defer resp2.Body.Close()
	if resp2.StatusCode != http.StatusBadRequest {
		t.Errorf("an empty question, streamed: status %d", resp2.StatusCode)
	}
}

// Whose it is: the conversation's owner, and nobody else — every other caller
// gets the 404 a conversation that does not exist gets, and the model is
// never asked.
func TestSideQuestionIsTheOwnersAlone(t *testing.T) {
	h, agentID := newRoomHarness(t, func(int) (llm.Response, error) { return textTurn("好的。"), nil })
	mine := h.createAs(aliceToken)
	h.expect(aliceToken, http.MethodPost, "/api/sessions/"+mine+"/messages", `{"prompt":"把登录校验改成大小写不敏感"}`, http.StatusAccepted)
	waitIdleRun(t, h.session(mine))
	waitRunOver(t, h.session(mine))
	_, room := h.createRoom(aliceToken, agentID, "发布准备", "bob")
	calls := len(h.rec.systems())

	const body = `{"question":"现在做到哪了？"}`
	path := func(sid string) string { return "/api/sessions/" + sid + "/side-question" }
	for _, c := range []struct {
		who, bearer, sid string
		want             int
	}{
		{"another account, on someone's own conversation", bobToken, mine, http.StatusNotFound},
		{"an account with nothing to do with it", carolToken, mine, http.StatusNotFound},
		{"the operator's token", h.token, mine, http.StatusNotFound},
		{"a room's member, on the room's conversation", bobToken, room, http.StatusNotFound},
		{"the room's owner, on the room's conversation", aliceToken, room, http.StatusNotFound},
		{"a stranger to the room", carolToken, room, http.StatusNotFound},
		{"a conversation that does not exist", aliceToken, "20260101T000000Z-00000000", http.StatusNotFound},
	} {
		if got := h.statusOf(c.bearer, http.MethodPost, path(c.sid), body); got != c.want {
			t.Errorf("%s: status %d, want %d", c.who, got, c.want)
		}
	}
	if got := h.statusOf("", http.MethodPost, path(mine), body); got != http.StatusUnauthorized {
		t.Errorf("no credential: status %d, want 401", got)
	}
	if got := len(h.rec.systems()); got != calls {
		t.Fatalf("the model was asked %d time(s) on behalf of someone who is not the owner", got-calls)
	}

	// The owner, on their own conversation.
	out := h.expect(aliceToken, http.MethodPost, path(mine), body, http.StatusOK)
	var answer SideAnswer
	if err := json.Unmarshal(out, &answer); err != nil || answer.Answer != "好的。" {
		t.Errorf("the owner's answer: %s", out)
	}
}
