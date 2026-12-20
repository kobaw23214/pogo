package web

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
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
	"github.com/yosukeno/pogo/session"
)

// aimRig is a model that keeps every request whole, answers a summarising
// call (no tools, a <transcript> to read) with a summary and every other call
// with a long answer — long, so that a summary of it is smaller.
type aimRig struct {
	mu      sync.Mutex
	summary string
	turns   int
	sent    []aimSent
	hold    chan struct{} // when set, a run's turn waits on it
}

type aimSent struct {
	summarising bool
	history     []llm.Message
}

type aimRigClient struct {
	model string
	rig   *aimRig
}

func (c *aimRigClient) Model() string { return c.model }

func (c *aimRigClient) Stream(ctx context.Context, _ string, history []llm.Message, schemas []llm.ToolSchema, _ func(llm.Delta)) (llm.Response, error) {
	if err := ctx.Err(); err != nil {
		return llm.Response{StopReason: llm.StopAborted}, nil
	}
	r := c.rig
	summarising := len(schemas) == 0 && len(history) == 1 && strings.HasPrefix(history[0].Text(), "<transcript>\n")
	r.mu.Lock()
	r.sent = append(r.sent, aimSent{summarising: summarising, history: append([]llm.Message(nil), history...)})
	summary, hold := r.summary, r.hold
	n := 0
	if !summarising {
		r.turns++
		n = r.turns
	}
	r.mu.Unlock()
	if summarising {
		return spending(textTurn(summary), 4000, 200), nil
	}
	if hold != nil {
		<-hold
	}
	return textTurn(fmt.Sprintf("第 %d 件做完了。", n) + strings.Repeat("这是一段很长的经过。", 600)), nil
}

func (r *aimRig) requests() []aimSent {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]aimSent(nil), r.sent...)
}

func newAimHarness(t *testing.T, rig *aimRig) *harness {
	t.Helper()
	if rig.summary == "" {
		rig.summary = "这一段的摘要。"
	}
	return newHarness(t, nil, func(c *Config) {
		c.NewClient = func(cfg config.Resolved, _ func(llm.RetryInfo)) llm.Client {
			return &aimRigClient{model: cfg.Model, rig: rig}
		}
	})
}

// threeExchanges runs three requests to their ends and returns the timeline
// ids of the person's three messages.
func threeExchanges(t *testing.T, h *harness, sid string) []string {
	t.Helper()
	st := h.start(sid, "第一件：先定规矩，不要动 vendor/")
	st.wait(t, EvRunEnd)
	for _, prompt := range []string{"第二件：改登录校验", "第三件：再改注册"} {
		waitRunOver(t, h.session(sid))
		h.send(sid, prompt)
		st.wait(t, EvRunEnd)
	}
	waitRunOver(t, h.session(sid))
	// The page leaves: a conversation somebody has open is never evicted, and
	// some of these tests reload it from disk.
	st.close()
	waitFor(t, 5*time.Second, func() bool { return h.session(sid).Hub().Subscribers() == 0 })
	var ids []string
	for _, m := range h.session(sid).Hub().Snapshot().Messages {
		if m.Role == string(llm.RoleUser) {
			ids = append(ids, m.ID)
		}
	}
	if len(ids) != 3 {
		t.Fatalf("%d user messages on the timeline, want 3", len(ids))
	}
	return ids
}

type compactReply struct {
	Compacted bool   `json:"compacted"`
	Scope     string `json:"scope"`
	Kept      int    `json:"kept"`
	Before    int    `json:"before"`
	Summary   string `json:"summary"`
	Error     string `json:"error"`
	Code      string `json:"code"`
}

// aim posts a compact action aimed at a message and decodes what came back.
func (h *harness) aim(sid, messageID, scope, instructions string, want int) compactReply {
	h.t.Helper()
	body, _ := json.Marshal(map[string]string{"action": "compact", "message_id": messageID, "scope": scope, "instructions": instructions})
	resp := h.do(http.MethodPost, "/api/sessions/"+sid+"/control", string(body))
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != want {
		h.t.Fatalf("compact at %s (%s): status %d, want %d (%s)", messageID, scope, resp.StatusCode, want, raw)
	}
	var out compactReply
	_ = json.Unmarshal(raw, &out)
	return out
}

func agentMessages(s *Session) []llm.Message {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]llm.Message(nil), s.agent.Messages()...)
}

// ledgerKinds reads the usage ledger's lines for today and counts them by kind.
func ledgerKinds(t *testing.T, h *harness) map[string]int {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(h.mgr.cfg.SessionDir, ".usage", "calls-"+h.mgr.usage.todayDay()+".ndjson"))
	if err != nil {
		t.Fatal(err)
	}
	kinds := map[string]int{}
	for _, line := range bytes.Split(bytes.TrimSpace(raw), []byte("\n")) {
		var r usageRecord
		if err := json.Unmarshal(line, &r); err != nil {
			t.Fatalf("%v: %s", err, line)
		}
		kinds[r.Kind]++
	}
	return kinds
}

// "从这里往后整理": what was said before the message is still the model's
// context word for word, the message and what followed are one summary after
// it; the page keeps every message and gets a line that says where the
// summarised part begins; the call is in the ledger as what it was; and the
// conversation goes on from there.
func TestCompactFromAMessageKeepsWhatCameBefore(t *testing.T) {
	rig := &aimRig{summary: "注册也改了，测试通过。"}
	h := newAimHarness(t, rig)
	sid := h.createSession()
	ids := threeExchanges(t, h, sid)
	s := h.session(sid)
	before := agentMessages(s)
	_, events, stop := s.Hub().Subscribe(s.Hub().Seq())

	got := h.aim(sid, ids[2], "from", "保留测试命令", http.StatusOK)
	// The reply counts what the summary stands for (the message and its
	// answer), as the checkpoint does, not the six messages the context held.
	if !got.Compacted || got.Scope != "from" || got.Kept != 4 || got.Before != 2 || got.Summary != "注册也改了，测试通过。" {
		t.Fatalf("reply = %+v", got)
	}
	// On the stream: started, the checkpoint, ended — once each, in order.
	var seen []EventType
	deadline := time.After(5 * time.Second)
	for len(seen) == 0 || seen[len(seen)-1] != EvCompactEnd {
		select {
		case e := <-events:
			switch e.Type {
			case EvCompactStart, EvCompactEnd:
				seen = append(seen, e.Type)
			case EvCompacted:
				seen = append(seen, e.Type)
				if e.Compaction == nil || e.Compaction.Scope != session.CompactionFrom || e.Compaction.From != 4 {
					t.Errorf("the checkpoint's event = %+v", e.Compaction)
				}
			}
		case <-deadline:
			t.Fatalf("events so far: %v", seen)
		}
	}
	stop()
	if !reflect.DeepEqual(seen, []EventType{EvCompactStart, EvCompacted, EvCompactEnd}) {
		t.Errorf("events = %v", seen)
	}

	// The model's context: the first two exchanges as they were, then the
	// summary's message.
	after := agentMessages(s)
	if len(after) != 5 || !reflect.DeepEqual(after[:4], before[:4]) || !after[4].CompactionSpan {
		t.Fatalf("the context after: %d messages", len(after))
	}
	if text := after[4].Text(); !strings.Contains(text, "第三件：再改注册") || !strings.Contains(text, "<summary>\n注册也改了，测试通过。\n</summary>") {
		t.Errorf("the summary's message:\n%s", text)
	}
	// What the summariser was shown: the third exchange and the person's
	// focus, and nothing of the first two.
	var summarising []aimSent
	for _, r := range rig.requests() {
		if r.summarising {
			summarising = append(summarising, r)
		}
	}
	if len(summarising) != 1 {
		t.Fatalf("%d summarising calls, want 1", len(summarising))
	}
	if saw := summarising[0].history[0].Text(); !strings.Contains(saw, "第三件：再改注册") || strings.Contains(saw, "第二件") || !strings.Contains(saw, "保留测试命令") {
		t.Errorf("the summariser was shown:\n%.500s", saw)
	}

	// The page: every message still there, and one line where the summarised
	// part ends, saying where it begins.
	snap := s.Hub().Snapshot()
	if len(snap.Messages) != 6 {
		t.Errorf("the timeline has %d messages, want all 6", len(snap.Messages))
	}
	if len(snap.Compactions) != 1 {
		t.Fatalf("%d compaction lines", len(snap.Compactions))
	}
	if c := snap.Compactions[0]; c.Scope != session.CompactionFrom || c.From != 4 || c.After != 6 || c.Before != 2 || c.Summary != "注册也改了，测试通过。" || c.Instructions != "保留测试命令" {
		t.Errorf("the line = %+v; want from 4, after 6, standing for 2 messages", c)
	}
	// In the ledger, as what it was.
	if kinds := ledgerKinds(t, h); kinds["compact_from"] != 1 || kinds[""] != 3 {
		t.Errorf("ledger kinds = %v; want three turns and one compact_from", kinds)
	}

	// The next message is answered from that context.
	h.send(sid, "第四件：汇报一下")
	waitFor(t, 5*time.Second, func() bool { return len(agentMessages(s)) == 7 })
	reqs := rig.requests()
	next := reqs[len(reqs)-1].history
	if len(next) != 6 || !reflect.DeepEqual(next[:4], before[:4]) || !next[4].CompactionSpan || next[5].Text() != "第四件：汇报一下" {
		t.Fatalf("the next run's request has %d messages; want the kept four, the summary's, the new one", len(next))
	}
	waitRunOver(t, s)

	// After a reload from disk it is all still so.
	h.mgr.evictAll()
	if reloaded := h.session(sid); reloaded == s {
		t.Fatal("the conversation was not evicted: this is not a reload")
	}
	s = h.session(sid)
	if reloaded := agentMessages(s); len(reloaded) != 7 || !reloaded[4].CompactionSpan || !reflect.DeepEqual(reloaded[:4], before[:4]) {
		t.Errorf("after a reload the context has %d messages", len(reloaded))
	}
	if c := s.Hub().Snapshot().Compactions; len(c) != 1 || c[0].Scope != session.CompactionFrom || c[0].From != 4 || c[0].After != 6 {
		t.Errorf("after a reload the line = %+v", c)
	}
}

// "整理到这里为止": what was before the message is the summary, in a
// continuation that pins the opening request; the message and what followed
// are as they were; the page's line sits just above the message.
func TestCompactUpToAMessageKeepsItAndWhatFollows(t *testing.T) {
	rig := &aimRig{summary: "规矩已定，登录校验已改。"}
	h := newAimHarness(t, rig)
	sid := h.createSession()
	ids := threeExchanges(t, h, sid)
	s := h.session(sid)
	before := agentMessages(s)

	got := h.aim(sid, ids[2], "upto", "", http.StatusOK)
	if !got.Compacted || got.Scope != "upto" || got.Kept != 2 || got.Before != 4 {
		t.Fatalf("reply = %+v", got)
	}
	after := agentMessages(s)
	if len(after) != 3 || !reflect.DeepEqual(after[1:], before[4:]) || after[0].CompactionSpan {
		t.Fatalf("the context after: %d messages", len(after))
	}
	first := after[0].Text()
	for _, want := range []string{"<original_request>\n第一件：先定规矩，不要动 vendor/\n</original_request>", "第二件：改登录校验", "<summary>\n规矩已定，登录校验已改。\n</summary>"} {
		if !strings.Contains(first, want) {
			t.Errorf("the continuation lacks %q", want)
		}
	}
	snap := s.Hub().Snapshot()
	if len(snap.Messages) != 6 || len(snap.Compactions) != 1 {
		t.Fatalf("timeline: %d messages, %d lines", len(snap.Messages), len(snap.Compactions))
	}
	if c := snap.Compactions[0]; c.Scope != session.CompactionUpTo || c.After != 4 || c.From != 0 || c.Before != 4 {
		t.Errorf("the line = %+v; want upto, drawn after the 4 messages before the one aimed at, which it stands for", c)
	}
	if kinds := ledgerKinds(t, h); kinds["compact_upto"] != 1 {
		t.Errorf("ledger kinds = %v", kinds)
	}

	// A message that an earlier compaction took into its summary cannot be
	// aimed at again: it is on the page, and no longer in the context.
	if refused := h.aim(sid, ids[1], "from", "", http.StatusUnprocessableEntity); refused.Code != "already_summarized" {
		t.Errorf("aimed at a summarised message: %+v", refused)
	}
	// The one that stayed can be.
	rig.mu.Lock()
	rig.summary = "注册也改了。"
	rig.mu.Unlock()
	if again := h.aim(sid, ids[2], "from", "", http.StatusOK); again.Kept != 1 {
		t.Errorf("from the message that stayed: %+v", again)
	}
	if final := agentMessages(s); len(final) != 2 || final[0].CompactionSpan || !final[1].CompactionSpan {
		t.Errorf("after both: %d messages", len(final))
	}
}

// Rewinding still works across an aimed compaction, both ways: to a message
// from before it, which finds the conversation as it was then; and the files'
// checkpoints are untouched, since nothing here writes a file.
func TestRewindAcrossAnAimedCompaction(t *testing.T) {
	rig := &aimRig{}
	h := newAimHarness(t, rig)
	sid := h.createSession()
	ids := threeExchanges(t, h, sid)
	s := h.session(sid)
	before := agentMessages(s)
	h.aim(sid, ids[2], "from", "", http.StatusOK)

	// Back to the third message: it and what followed are gone, and so is
	// the summary that stood for them.
	h.post("/api/sessions/"+sid+"/control", fmt.Sprintf(`{"action":"rewind","message_id":%q,"mode":"chat"}`, ids[2]), http.StatusOK)
	after := agentMessages(s)
	if len(after) != 4 || !reflect.DeepEqual(after, before[:4]) {
		t.Fatalf("after rewinding to the aimed message: %d messages; want the four before it, as they were", len(after))
	}
	if snap := s.Hub().Snapshot(); len(snap.Messages) != 4 || len(snap.Compactions) != 0 {
		t.Errorf("timeline after the rewind: %d messages, %d lines", len(snap.Messages), len(snap.Compactions))
	}
}

func TestCompactAtRefusals(t *testing.T) {
	hold := make(chan struct{})
	var once sync.Once
	defer once.Do(func() { close(hold) })
	rig := &aimRig{}
	h := newAimHarness(t, rig)
	sid := h.createSession()
	ids := threeExchanges(t, h, sid)
	s := h.session(sid)
	context := agentMessages(s)
	_, events, stop := s.Hub().Subscribe(s.Hub().Seq())

	h.aim(sid, "u999", "from", "", http.StatusNotFound)
	h.aim(sid, ids[2], "around", "", http.StatusBadRequest)
	h.post("/api/sessions/"+sid+"/control", fmt.Sprintf(`{"action":"compact","message_id":%q}`, ids[2]), http.StatusBadRequest)
	h.post("/api/sessions/"+sid+"/control", `{"action":"compact","scope":"from"}`, http.StatusBadRequest)
	if got := h.aim(sid, ids[0], "upto", "", http.StatusUnprocessableEntity); got.Code != "nothing_to_compact" {
		t.Errorf("up to the first message: %+v", got)
	}
	// None of that reserved the session, announced anything or spent a call.
	if snap := s.Hub().Snapshot(); len(snap.Compactions) != 0 || snap.Compacting != nil {
		t.Errorf("a refused aim left something behind: %+v", snap.Compactions)
	}
	for drained := false; !drained; {
		select {
		case e := <-events:
			if e.Type == EvCompactStart || e.Type == EvCompactEnd || e.Type == EvCompacted {
				t.Errorf("a refused aim was announced: %s", e.Type)
			}
		case <-time.After(300 * time.Millisecond):
			drained = true
		}
	}
	stop()
	for _, r := range rig.requests() {
		if r.summarising {
			t.Fatal("a refused aim made a summarising call")
		}
	}
	if !reflect.DeepEqual(agentMessages(s), context) {
		t.Error("a refused aim changed the context")
	}

	// A summary that would not be smaller replaces nothing, and says so.
	rig.mu.Lock()
	rig.summary = strings.Repeat("一个比原文还长的摘要。", 4000)
	rig.mu.Unlock()
	if got := h.aim(sid, ids[2], "from", "", http.StatusUnprocessableEntity); got.Code != "not_smaller" {
		t.Errorf("a summary that is not smaller: %+v", got)
	}
	if !reflect.DeepEqual(agentMessages(s), context) {
		t.Error("the context changed although nothing was replaced")
	}

	// Not while a run is going.
	rig.mu.Lock()
	rig.hold = hold
	rig.mu.Unlock()
	h.send(sid, "第四件")
	waitFor(t, 5*time.Second, func() bool { return s.Hub().Snapshot().Run.Active })
	h.aim(sid, ids[2], "from", "", http.StatusConflict)
	once.Do(func() { close(hold) })
	waitRunOver(t, s)
}

// Not in a group conversation, whoever asks.
func TestCompactAtIsNotOfferedInAGroupConversation(t *testing.T) {
	h, agentID := newRoomHarness(t, func(int) (llm.Response, error) {
		return textTurn("好的。" + strings.Repeat("很长的回答。", 500)), nil
	})
	_, sid := h.createRoom(aliceToken, agentID, "发布准备", "bob")
	h.askAgent(aliceToken, sid, "@Team Bot 第一件")
	waitIdleRun(t, h.session(sid))
	var id string
	for _, m := range h.session(sid).Hub().Snapshot().Messages {
		if m.Role == string(llm.RoleUser) {
			id = m.ID
		}
	}
	if id == "" {
		t.Fatal("no user message in the room's conversation")
	}
	body := fmt.Sprintf(`{"action":"compact","message_id":%q,"scope":"from"}`, id)
	for who, bearer := range map[string]string{"the room's owner": aliceToken, "a member": bobToken} {
		if got := h.statusOf(bearer, http.MethodPost, "/api/sessions/"+sid+"/control", body); got != http.StatusForbidden {
			t.Errorf("%s aiming a compaction in a room: status %d, want 403", who, got)
		}
	}
}

// A conversation from before messages carried the run they started is aimed
// at by the message's place, while nothing has been compacted.
func TestCompactAtFindsAMessageWithoutARunID(t *testing.T) {
	rig := &aimRig{}
	h := newAimHarness(t, rig)
	sid := h.createSession()
	ids := threeExchanges(t, h, sid)
	path := h.session(sid).Path()
	h.mgr.evictAll()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var lines [][]byte
	for _, line := range bytes.Split(bytes.TrimSpace(raw), []byte("\n")) {
		var rec map[string]json.RawMessage
		if err := json.Unmarshal(line, &rec); err != nil {
			t.Fatal(err)
		}
		if msg, ok := rec["message"]; ok {
			var m map[string]json.RawMessage
			_ = json.Unmarshal(msg, &m)
			delete(m, "run_id")
			rec["message"], _ = json.Marshal(m)
			line, _ = json.Marshal(rec)
		}
		lines = append(lines, line)
	}
	if err := os.WriteFile(path, append(bytes.Join(lines, []byte("\n")), '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
	s := h.session(sid)
	for _, m := range agentMessages(s) {
		if m.RunID != "" {
			t.Fatal("the reloaded conversation still carries run ids")
		}
	}
	// The timeline ids are the same after a reload: they are counted.
	if got := h.aim(sid, ids[2], "from", "", http.StatusOK); got.Kept != 4 {
		t.Fatalf("reply = %+v", got)
	}
	// Once something has been compacted, place no longer says which message
	// it is, and such a message is refused rather than guessed at.
	if got := h.aim(sid, ids[1], "from", "", http.StatusUnprocessableEntity); got.Code != "already_summarized" {
		t.Errorf("aimed by place after a compaction: %+v", got)
	}
}
