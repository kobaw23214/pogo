package web

// The Agent speaking up unasked (room_auto.go): when it judges, what it is
// given, what it posts, and when it holds back.

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yosukeno/pogo/config"
	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/roomauto"
)

// autoModel stands in for the judge and the writer, told apart by their
// prompts; every other call (a run) goes to the harness's scripted model.
type autoModel struct {
	mu sync.Mutex
	// judge answers in turn, the last one repeating.
	judge  []string
	writer string
	// beforeWrite, when set, runs inside the writer call.
	beforeWrite func()
	judged      []string // the judge's inputs
	written     int
	withTools   int // judge or writer calls that were offered tools
}

func (m *autoModel) tweak(c *Config) {
	next := c.NewClient
	c.NewClient = func(rc config.Resolved, onRetry func(llm.RetryInfo)) llm.Client {
		return &autoClient{m: m, next: next(rc, onRetry)}
	}
}

func (m *autoModel) judgements() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.judged)
}

type autoClient struct {
	m    *autoModel
	next llm.Client
}

func (c *autoClient) Model() string { return c.next.Model() }

func (c *autoClient) Stream(ctx context.Context, system string, msgs []llm.Message, tools []llm.ToolSchema, onDelta func(llm.Delta)) (llm.Response, error) {
	m := c.m
	switch {
	case system == roomauto.JudgeSystem:
		m.mu.Lock()
		m.judged = append(m.judged, msgs[len(msgs)-1].Text())
		answer := m.judge[min(len(m.judged), len(m.judge))-1]
		if len(tools) > 0 {
			m.withTools++
		}
		m.mu.Unlock()
		resp := textTurn(answer)
		resp.Usage = llm.Usage{Input: 300, Output: 20}
		return resp, nil
	case strings.Contains(system, "Nobody asked you"):
		m.mu.Lock()
		hook := m.beforeWrite
		m.beforeWrite = nil
		m.written++
		if len(tools) > 0 {
			m.withTools++
		}
		answer := m.writer
		m.mu.Unlock()
		if hook != nil {
			hook()
		}
		resp := textTurn(answer)
		resp.Usage = llm.Usage{Input: 400, Output: 30}
		resp.Timing = llm.Timing{TTFT: time.Second, LastContent: 2 * time.Second, Total: 3 * time.Second}
		return resp, nil
	}
	return c.next.Stream(ctx, system, msgs, tools, onDelta)
}

// fastAuto shortens the timing for a test.
func fastAuto(t *testing.T, pause, judgeGap, gap time.Duration) {
	t.Helper()
	oldPause, oldJudge, oldGap, oldMax := roomAutoPause, roomAutoJudgeGap, roomAutoGap, roomAutoMaxGap
	roomAutoPause, roomAutoJudgeGap, roomAutoGap, roomAutoMaxGap = pause, judgeGap, gap, 12*gap
	t.Cleanup(func() {
		roomAutoPause, roomAutoJudgeGap, roomAutoGap, roomAutoMaxGap = oldPause, oldJudge, oldGap, oldMax
	})
}

func roomLines(sess *Session, kind string) []RoomLogEntry {
	sess.room.mu.Lock()
	defer sess.room.mu.Unlock()
	var out []RoomLogEntry
	for _, e := range sess.room.entries {
		if e.Kind == kind {
			out = append(out, e)
		}
	}
	return out
}

func (h *muHarness) autoOutcomes(bearer, rid string) []string {
	h.t.Helper()
	var out struct {
		Entries []RoomAuditEntry `json:"entries"`
	}
	if err := json.Unmarshal(h.expect(bearer, http.MethodGet, "/api/rooms/"+rid+"/audit?kind=auto", "", http.StatusOK), &out); err != nil {
		h.t.Fatal(err)
	}
	var subjects []string
	for i := len(out.Entries) - 1; i >= 0; i-- {
		e := out.Entries[i]
		if e.Actor != roomAutoActor {
			h.t.Fatalf("a judgement charged to %q", e.Actor)
		}
		subjects = append(subjects, e.Subject)
	}
	return subjects
}

func TestRoomAutoSpeaksUpWhenTheChatPauses(t *testing.T) {
	fastAuto(t, 50*time.Millisecond, 0, 10*time.Minute)
	m := &autoModel{judge: []string{`{"decision":"speak","reason":"bob 问的时间没人回答","engaged":null}`}, writer: "Team Bot: 部署定在周五下午。"}
	h, agentID := newRoomHarness(t, scriptedTurns(textTurn("好的，这是汇总。")), m.tweak)
	rid, sid := h.createRoom(aliceToken, agentID, "发布", "bob")

	// Off until the owner chooses it; only the owner can.
	h.postChat(bobToken, sid, "有人在吗")
	time.Sleep(200 * time.Millisecond)
	if m.judgements() != 0 {
		t.Fatal("a room that only answers @ judged whether to speak")
	}
	h.expect(bobToken, http.MethodPatch, "/api/rooms/"+rid, `{"participation":"auto"}`, http.StatusForbidden)
	h.expect(aliceToken, http.MethodPatch, "/api/rooms/"+rid, `{"participation":"sometimes"}`, http.StatusBadRequest)
	h.expect(aliceToken, http.MethodPatch, "/api/rooms/"+rid, `{"participation":"auto"}`, http.StatusOK)
	sess := h.session(sid)
	if sys := roomLines(sess, roomKindSystem); sys[len(sys)-1].Event != "participation" || sys[len(sys)-1].Subject != roomParticipationAuto {
		t.Fatalf("the change was not announced: %+v", sys[len(sys)-1])
	}

	// A member's line without @ stays chat, and once the chat pauses the
	// Agent says its piece.
	h.postChat(bobToken, sid, "部署定在哪天？")
	waitFor(t, 5*time.Second, func() bool { return len(roomLines(sess, roomKindAuto)) == 1 })
	said := roomLines(sess, roomKindAuto)[0]
	if said.Author == nil || said.Author.Name != "Team Bot" || said.Text != "部署定在周五下午。" {
		t.Fatalf("the Agent's line = %+v", said)
	}
	if said.ModelOutput == nil || *said.ModelOutput != (RoomModelOutput{OutputTokens: 30, GenerationMS: 1000}) {
		t.Fatalf("unprompted line output timing = %+v", said.ModelOutput)
	}
	if m.withTools != 0 {
		t.Fatal("the judge or the writer was offered tools")
	}
	if in := m.judged[0]; !strings.Contains(in, "<new>\n<msg from=\"bob\"") || !strings.Contains(in, "部署定在哪天？") || !strings.Contains(in, `<assistant name="Team Bot">`) || !strings.Contains(in, "<members>alice, bob</members>") {
		t.Fatalf("judge input:\n%s", in)
	}
	if got := h.autoOutcomes(aliceToken, rid); len(got) != 1 || got[0] != roomauto.Speak {
		t.Fatalf("ledger = %v", got)
	}
	// Its cost is the room's, under its own name, and counts towards the
	// budget like any other.
	var usage struct {
		Total   roomUsageSum      `json:"total"`
		Members []roomMemberUsage `json:"members"`
	}
	if err := json.Unmarshal(h.expect(aliceToken, http.MethodGet, "/api/rooms/"+rid+"/usage", "", http.StatusOK), &usage); err != nil {
		t.Fatal(err)
	}
	if len(usage.Members) != 1 || usage.Members[0].Username != roomAutoActor || usage.Members[0].tokens() != 750 || usage.Total.tokens() != 750 {
		t.Fatalf("usage = %+v", usage)
	}
	// Everyone counts it as unread, and the Agent meets it as its own words
	// the next time it is asked.
	if n, _ := roomUnread(sess.room.entries, 0, "alice"); n < 2 {
		t.Fatalf("alice's unread = %d", n)
	}
	h.askAgent(aliceToken, sid, "@Team Bot 汇总一下")
	waitIdleRun(t, sess)
	var events string
	for _, msg := range sess.agent.Messages() {
		if ev := roomEventsOf(msg); ev != "" {
			events = ev
		}
	}
	if !strings.Contains(events, "<you_said at=") || !strings.Contains(events, "部署定在周五下午。</you_said>") {
		t.Fatalf("room events:\n%s", events)
	}
}

func TestRoomAutoJudgesEachPauseOnce(t *testing.T) {
	fastAuto(t, 80*time.Millisecond, 0, 10*time.Minute)
	m := &autoModel{judge: []string{`{"decision":"wait","reason":"carol 说她去查","engaged":null}`}}
	h, agentID := newRoomHarness(t, scriptedTurns(textTurn("ok")), m.tweak)
	rid, sid := h.createRoom(aliceToken, agentID, "发布", "bob", "carol")
	h.expect(aliceToken, http.MethodPatch, "/api/rooms/"+rid, `{"participation":"auto"}`, http.StatusOK)

	// Three lines in quick succession are one pause.
	h.postChat(bobToken, sid, "周报的数据呢？")
	h.postChat(carolToken, sid, "我去查一下")
	h.postChat(bobToken, sid, "好")
	waitFor(t, 5*time.Second, func() bool { return m.judgements() == 1 })
	time.Sleep(300 * time.Millisecond)
	if m.judgements() != 1 || m.written != 0 || len(roomLines(h.session(sid), roomKindAuto)) != 0 {
		t.Fatalf("judged %d times, wrote %d", m.judgements(), m.written)
	}
	if got := h.autoOutcomes(aliceToken, rid); len(got) != 1 || got[0] != roomauto.Wait {
		t.Fatalf("ledger = %v", got)
	}
	// A new line is a new moment.
	h.postChat(carolToken, sid, "查到了，在共享盘里")
	waitFor(t, 5*time.Second, func() bool { return m.judgements() == 2 })
	if !strings.Contains(m.judged[1], "查到了") {
		t.Fatalf("second judgement:\n%s", m.judged[1])
	}
}

func TestRoomAutoStopsWhenTheBudgetIsSpent(t *testing.T) {
	fastAuto(t, 50*time.Millisecond, 0, 10*time.Minute)
	m := &autoModel{judge: []string{`{"decision":"no","reason":"寒暄","engaged":null}`}}
	h, agentID := newRoomHarness(t, scriptedTurns(textTurn("ok")), m.tweak)
	rid, sid := h.createRoom(aliceToken, agentID, "发布", "bob")
	h.expect(aliceToken, http.MethodPatch, "/api/rooms/"+rid, `{"participation":"auto"}`, http.StatusOK)
	h.postChat(bobToken, sid, "早")
	waitFor(t, 5*time.Second, func() bool { return m.judgements() == 1 })
	// One judgement cost 320 tokens; a budget of 300 is spent.
	h.expect(aliceToken, http.MethodPatch, "/api/rooms/"+rid, `{"budget_tokens":300}`, http.StatusOK)
	h.postChat(bobToken, sid, "今天发布吗")
	time.Sleep(300 * time.Millisecond)
	if m.judgements() != 1 {
		t.Fatal("a room over its budget kept judging")
	}
}

func TestRoomAutoHoldsBackWhenIgnored(t *testing.T) {
	const gap = 300 * time.Millisecond
	fastAuto(t, 30*time.Millisecond, 0, gap)
	m := &autoModel{judge: []string{`{"decision":"speak","reason":"可以补充","engaged":false}`}, writer: "补充一点。"}
	h, agentID := newRoomHarness(t, scriptedTurns(textTurn("ok")), m.tweak)
	rid, sid := h.createRoom(aliceToken, agentID, "发布", "bob")
	sess := h.session(sid)
	h.expect(aliceToken, http.MethodPatch, "/api/rooms/"+rid, `{"participation":"auto"}`, http.StatusOK)

	h.postChat(bobToken, sid, "一")
	waitFor(t, 5*time.Second, func() bool { return len(roomLines(sess, roomKindAuto)) == 1 })
	// Within the gap nothing is even judged.
	h.postChat(bobToken, sid, "二")
	time.Sleep(100 * time.Millisecond)
	if m.judgements() != 1 {
		t.Fatalf("judged %d times inside the gap", m.judgements())
	}
	// After it, the first line went unanswered (ignored once): the gap is
	// unchanged and it speaks again.
	time.Sleep(gap)
	h.postChat(bobToken, sid, "三")
	waitFor(t, 5*time.Second, func() bool { return len(roomLines(sess, roomKindAuto)) == 2 })
	// The second went unanswered too: the gap doubles, so a judgement one gap
	// later says speak and is held back.
	time.Sleep(gap + 50*time.Millisecond)
	h.postChat(bobToken, sid, "四")
	waitFor(t, 5*time.Second, func() bool { return m.judgements() == 3 })
	waitFor(t, 5*time.Second, func() bool { return len(h.autoOutcomes(aliceToken, rid)) == 3 })
	if got := h.autoOutcomes(aliceToken, rid); strings.Join(got, ",") != "speak,speak,held" {
		t.Fatalf("ledger = %v", got)
	}
	if n := len(roomLines(sess, roomKindAuto)); n != 2 {
		t.Fatalf("%d unprompted lines", n)
	}
	// Someone @s it: taken up, back to the plain gap.
	h.askAgent(aliceToken, sid, "@Team Bot 你刚才说的展开讲讲")
	waitIdleRun(t, sess)
	time.Sleep(2 * gap)
	h.postChat(bobToken, sid, "五")
	waitFor(t, 5*time.Second, func() bool { return len(roomLines(sess, roomKindAuto)) == 3 })
	h.psrv.auto.mu.Lock()
	ignored := h.psrv.auto.rooms[sid].ignored
	h.psrv.auto.mu.Unlock()
	if ignored != 0 {
		t.Fatalf("still %d ignored after an @", ignored)
	}
}

func TestRoomAutoDropsALineTheChatHasMovedPast(t *testing.T) {
	fastAuto(t, 50*time.Millisecond, 0, 10*time.Minute)
	m := &autoModel{judge: []string{`{"decision":"speak","reason":"没人回答","engaged":null}`}, writer: "在共享盘。"}
	h, agentID := newRoomHarness(t, scriptedTurns(textTurn("ok")), m.tweak)
	rid, sid := h.createRoom(aliceToken, agentID, "发布", "bob")
	sess := h.session(sid)
	h.expect(aliceToken, http.MethodPatch, "/api/rooms/"+rid, `{"participation":"auto"}`, http.StatusOK)
	m.beforeWrite = func() { h.postChat(aliceToken, sid, "我找到了，在共享盘") }

	h.postChat(bobToken, sid, "数据在哪？")
	// The first line is written for a moment that has passed and is dropped;
	// alice's line is a new moment, judged and answered in its turn.
	waitFor(t, 5*time.Second, func() bool { return len(h.autoOutcomes(aliceToken, rid)) == 2 })
	if got := h.autoOutcomes(aliceToken, rid); strings.Join(got, ",") != "stale,speak" {
		t.Fatalf("ledger = %v", got)
	}
	if n := len(roomLines(sess, roomKindAuto)); n != 1 {
		t.Fatalf("%d unprompted lines", n)
	}
}

func TestRoomAutoIsTheFirstAgentsWhereverTheChatIs(t *testing.T) {
	fastAuto(t, 50*time.Millisecond, 0, 10*time.Minute)
	m := &autoModel{judge: []string{`{"decision":"speak","reason":"没人回答","engaged":null}`}, writer: "在共享盘。"}
	h, agentID := newRoomHarness(t, scriptedTurns(textTurn("ok")), m.tweak)
	rid, sid := h.createRoom(aliceToken, agentID, "发布", "bob")
	_, sid2 := h.addRoomAgent(aliceToken, rid, h.anotherAgent("Data Bot"), http.StatusCreated)
	h.expect(aliceToken, http.MethodPatch, "/api/rooms/"+rid, `{"participation":"auto"}`, http.StatusOK)
	// Nothing open but the second Agent's page: the first is loaded to judge.
	h.mgr.evictAll()
	h.postChat(bobToken, sid2, "数据在哪？")
	waitFor(t, 5*time.Second, func() bool { return len(roomLines(h.session(sid2), roomKindAuto)) == 1 })
	said := roomLines(h.session(sid), roomKindAuto)[0]
	if said.Agent == nil || said.Agent.ID != agentID || said.Author.Name != "Team Bot" {
		t.Fatalf("the unprompted line = %+v", said)
	}
	// The second Agent meets it as another Agent's words, not its own.
	h.askAgent(aliceToken, sid2, "@Data Bot 看一下")
	waitIdleRun(t, h.session(sid2))
	if events := lastRoomEvents(h.session(sid2)); !strings.Contains(events, `<agent from="Team Bot" at=`) || strings.Contains(events, "<you_said") {
		t.Fatalf("Data Bot's room events:\n%s", events)
	}
}

func TestRoomAutoGapDoublesFromTheSecondIgnoredLine(t *testing.T) {
	old, oldMax := roomAutoGap, roomAutoMaxGap
	roomAutoGap, roomAutoMaxGap = 10*time.Minute, 2*time.Hour
	t.Cleanup(func() { roomAutoGap, roomAutoMaxGap = old, oldMax })
	for ignored, want := range map[int]time.Duration{0: 10 * time.Minute, 1: 10 * time.Minute, 2: 20 * time.Minute, 3: 40 * time.Minute, 4: 80 * time.Minute, 5: 2 * time.Hour, 9: 2 * time.Hour} {
		if got := roomAutoGapFor(ignored); got != want {
			t.Fatalf("gap after %d ignored = %v, want %v", ignored, got, want)
		}
	}
	now := time.Now()
	said := func(ago time.Duration) roomAutoView {
		return roomAutoView{lastSelf: RoomLogEntry{Seq: 3, TS: now.Add(-ago).UnixMilli()}, spokeHour: 1}
	}
	if roomAutoMaySpeak(said(9*time.Minute), 0, now) || !roomAutoMaySpeak(said(11*time.Minute), 0, now) || roomAutoMaySpeak(said(11*time.Minute), 2, now) {
		t.Fatal("the gap is not applied")
	}
	full := said(30 * time.Minute)
	full.spokeHour = roomAutoPerHour
	if roomAutoMaySpeak(full, 0, now) {
		t.Fatal("more than the hourly number")
	}
}
