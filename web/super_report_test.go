package web

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yosukeno/pogo/identity"
	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/session"
	"github.com/yosukeno/pogo/tools"
)

// reportDays is a period that holds what a test just did, even when it runs
// across midnight.
func reportDays() (since, until string) {
	now := time.Now()
	return now.AddDate(0, 0, -1).Format("2006-01-02"), now.Format("2006-01-02")
}

// The facts for "what did I do": every conversation with every Agent active
// in the period, its link, its requests and answer in the period, counted by
// the host; nothing outside the period, and one Agent's alone when asked.
func TestActivityReportCountsWhatTheUserDidAcrossAgents(t *testing.T) {
	h, _ := newSuperHarness(t)
	writer := createStudioAgent(t, h, "写作", "write things", "ready")
	research := createStudioAgent(t, h, "研究", "look things up", "ready")
	open := func(a studioAgent, prompts ...string) string {
		t.Helper()
		sess, err := h.mgr.createStudioConversation(a, nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range prompts {
			studioAsk(t, h, sess.ID, p)
		}
		return sess.ID
	}
	w := open(writer, "天坛周报的初稿", "再加一节风险")
	r := open(research, "查一下天坛门票")
	got := ensureSuper(t, h)

	b := &superReportBackend{m: h.mgr, router: got.SessionID}
	ctx := context.Background()
	since, until := reportDays()
	text, err := b.Report(ctx, tools.ActivityReportRequest{Since: since, Until: until})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"# Activity of the user's Agents, " + since + " to " + until,
		"- Conversations active in the period: 2 (2 started in it), with 2 Agents: 写作 1, 研究 1.",
		"- Requests sent in the period, by the user or handed over by you: 3.",
		"- Files the Agents wrote or edited: 0, in 0 conversations.",
		"- Right now: 0 running, 0 waiting for the user.",
		"- link: " + conversationLink(writer.ID, w) + " (id " + w + ")",
		"- link: " + conversationLink(research.ID, r) + " (id " + r + ")",
		`- first request in the period: "天坛周报的初稿"`,
		`- last request in the period: "再加一节风险"`,
		`- request: "查一下天坛门票"`,
		`- last answer: "好的"`,
		"; 2 requests in the period",
		"## Writing the report",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("the facts lack %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, got.SessionID) {
		t.Errorf("the assistant's own conversation is in its facts:\n%s", text)
	}
	if strings.Contains(text, "## Work items") {
		t.Errorf("work items are listed although none was handed out:\n%s", text)
	}

	// A period before any of it: nothing, said plainly.
	empty, err := b.Report(ctx, tools.ActivityReportRequest{Since: "2020-01-01", Until: "2020-01-07"})
	if err != nil || !strings.Contains(empty, "No conversation with the user's Agents was active in this period") || strings.Contains(empty, w) {
		t.Fatalf("an empty period = %q (%v)", empty, err)
	}
	// One Agent's.
	only, err := b.Report(ctx, tools.ActivityReportRequest{Since: since, Until: until, Agent: "研究"})
	if err != nil || !strings.Contains(only, r) || strings.Contains(only, w) || !strings.Contains(only, `the user's Agent "研究"`) {
		t.Fatalf("研究 alone = %q (%v)", only, err)
	}
	if _, err := b.Report(ctx, tools.ActivityReportRequest{Since: since, Until: until, Agent: "画图"}); err == nil {
		t.Fatal("an unknown Agent was reported on")
	}
}

// Only what happened inside the period counts: the requests, the newest
// answer, and the files a write or edit call changed. A failed edit, a read
// and anything before the period do not.
func TestActivityReportReadsTheTurnsOfThePeriod(t *testing.T) {
	at := func(day, hour int) int64 { return time.Date(2026, 11, day, hour, 0, 0, 0, time.Local).UnixMilli() }
	user := func(text string, ms int64) session.Timed {
		return session.Timed{Time: ms, Message: llm.Message{Role: llm.RoleUser, Content: []llm.Block{{Type: llm.BlockText, Text: text}}}}
	}
	call := func(id, name, input string, ms int64) session.Timed {
		return session.Timed{Time: ms, Message: llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{{Type: llm.BlockToolUse, ID: id, Name: name, Input: json.RawMessage(input)}}}}
	}
	result := func(id, text string, failed bool, ms int64) session.Timed {
		return session.Timed{Time: ms, Message: llm.Message{Role: llm.RoleUser, Content: []llm.Block{{Type: llm.BlockToolResult, ToolUseID: id, Text: text, IsError: failed}}}}
	}
	answer := func(text string, ms int64) session.Timed {
		return session.Timed{Time: ms, Message: llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{{Type: llm.BlockText, Text: text}}}}
	}
	timed := []session.Timed{
		user("上周的事", at(20, 9)),
		call("c0", "write", `{"path":"old.md","content":"x"}`, at(20, 9)),
		result("c0", "wrote old.md", false, at(20, 9)),
		answer("旧的回答", at(20, 9)),

		user("写周报", at(28, 10)),
		call("c1", "write", `{"path":"notes/weekly.md","content":"x"}`, at(28, 10)),
		result("c1", "wrote", false, at(28, 10)),
		call("c2", "edit", `{"path":"notes/broken.md","edits":[]}`, at(28, 10)),
		result("c2", "no match", true, at(28, 10)),
		call("c3", "read", `{"path":"notes/source.md"}`, at(28, 10)),
		result("c3", "text", false, at(28, 10)),
		answer("周报写好了", at(28, 10)),

		user("再加一节\n风险", at(29, 11)),
		call("c4", "edit", `{"path":"notes/weekly.md","edits":[]}`, at(29, 11)),
		result("c4", "edited", false, at(29, 11)),
		answer("加好了", at(29, 11)),
	}
	from, to := dayBounds("2026-11-28", "2026-11-30")
	var f activityConversation
	f.readPeriod(buildReadTurns(timed), from, to)
	if !f.read || f.requests != 2 || f.first != "写周报" || f.last != "再加一节 风险" || f.answer != "加好了" || !slices.Equal(f.files, []string{"notes/weekly.md"}) {
		t.Fatalf("period facts = %+v", f)
	}
}

// The work items the assistant handed out are in the facts with their
// Agent, state and the conversation they run in.
func TestActivityReportListsTheWorkItems(t *testing.T) {
	h, _ := newSuperHarness(t)
	writer := createStudioAgent(t, h, "写作", "write things", "ready")
	got := ensureSuper(t, h)
	studioAsk(t, h, got.SessionID, "把周报交给写作")
	var items []superStatusItem
	waitFor(t, 10*time.Second, func() bool {
		items = superStatus(t, h).Items
		return len(items) == 1 && items[0].LastReport != nil
	})
	since, until := reportDays()
	text, err := (&superReportBackend{m: h.mgr, router: got.SessionID}).Report(context.Background(), tools.ActivityReportRequest{Since: since, Until: until})
	if err != nil {
		t.Fatal(err)
	}
	superLedgerMu.Lock()
	l, err := h.mgr.loadSuperLedgerLocked(nil)
	superLedgerMu.Unlock()
	if err != nil || len(l.Items) != 1 {
		t.Fatalf("ledger: %v %+v", err, l)
	}
	it := l.Items[0]
	for _, want := range []string{
		"- Work items you handed out: 1 started in the period",
		"## Work items",
		"- " + it.ID + " · 写作 · \"写周报\" · " + it.State,
		"link " + conversationLink(writer.ID, it.WorkerSessionID),
		"- link: " + conversationLink(writer.ID, it.WorkerSessionID),
		"- work item " + it.ID,
		// The brief it was handed is its title, without the host's note
		// to the Agent that follows it.
		`- request: "写周报"`,
	} {
		if !strings.Contains(text, want) {
			t.Errorf("the facts lack %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "助理转来的任务") {
		t.Errorf("the host's note to the Agent is in the facts:\n%s", text)
	}
}

// What the assistant hands over is shown as what was asked: a brief as its
// title, a forwarded follow-up as its label and words. Built with the same
// functions that write them, so a change to their wording shows here.
func TestActivityReportRequestGist(t *testing.T) {
	brief := workBriefFor(workItem{ID: "s7", Title: "写周报", Brief: tools.WorkBrief{Objective: "写 notes/weekly.md", Constraints: "只写这个文件"}})
	if got := requestGist(brief); got != "写周报" {
		t.Errorf("a brief = %q", got)
	}
	if got := requestGist(workFollowupText("addition", "再加一节风险")); got != "【助理转来的追问：补充要求】再加一节风险" {
		t.Errorf("a follow-up = %q", got)
	}
	if got := requestGist(workFollowupText("question", "用哪个模板？")); got != "【助理转来的提问】用哪个模板？" {
		t.Errorf("a question = %q", got)
	}
	if got := requestGist("帮我写周报\n\n要短"); got != "帮我写周报\n\n要短" {
		t.Errorf("the user's own request = %q", got)
	}
}

// The tool is the account's own window's: its assistant's requests declare
// it, the conversations it hands work to and ordinary ones do not, and a
// member's own Agent in a room or assistant mode's Router get no backend.
func TestActivityReportIsOnlyTheAccountWindows(t *testing.T) {
	h, fake := newSuperHarness(t)
	writer := createStudioAgent(t, h, "写作", "write things", "ready")
	plain, err := h.mgr.createStudioConversation(writer, nil)
	if err != nil {
		t.Fatal(err)
	}
	studioAsk(t, h, plain.ID, "你好")
	got := ensureSuper(t, h)
	studioAsk(t, h, got.SessionID, "你好")

	declares := func(role string) (bool, int) {
		calls, _ := fake.log.get(role)
		for _, names := range calls {
			if slices.Contains(names, tools.ActivityReportName) {
				return true, len(calls)
			}
		}
		return false, len(calls)
	}
	if ok, n := declares("super"); !ok {
		t.Fatalf("the assistant's %d requests do not declare activity_report", n)
	}
	if ok, n := declares("other"); ok || n == 0 {
		t.Fatalf("an ordinary conversation declares activity_report (%v, %d requests)", ok, n)
	}

	s := &Session{ID: "c1", studioID: got.AgentID}
	super := &studioAssistantRole{Role: assistantRoleSuper}
	room := identity.RoomScope("r1")
	alice := identity.LocalScope("alice")
	if h.mgr.roleReport(s, super, &room) != nil {
		t.Fatal("a member's own Agent in a room has the report")
	}
	if h.mgr.roleReport(s, &studioAssistantRole{Role: assistantRoleRouter}, &alice) != nil || h.mgr.roleReport(s, nil, &alice) != nil {
		t.Fatal("a conversation that is not the account's assistant has the report")
	}
	if b, ok := h.mgr.roleReport(s, super, &alice).(*superReportBackend); !ok || b.owner == nil || *b.owner != alice || b.router != "c1" {
		t.Fatalf("the account's own window: %+v", b)
	}
}

// One account's report never holds another's conversations.
func TestActivityReportIsTheAccountsOwn(t *testing.T) {
	h := newMultiuserHarness(t, scriptedTurns(textTurn("ok")))
	aliceScope, bobScope := identity.LocalScope("alice"), identity.LocalScope("bob")
	agentFor := func(bearer, name string) studioAgent {
		t.Helper()
		var a studioAgent
		if err := json.Unmarshal(h.expect(bearer, http.MethodPost, "/api/manage/agents", studioBody(studioAgentBody(name, "does things.", "ready")), http.StatusCreated), &a); err != nil {
			t.Fatal(err)
		}
		return a
	}
	talk := func(bearer string, scope identity.Scope, a studioAgent, prompt string) string {
		t.Helper()
		sess, err := h.mgr.createStudioConversation(a, &scope)
		if err != nil {
			t.Fatal(err)
		}
		h.expect(bearer, http.MethodPost, "/api/sessions/"+sess.ID+"/messages", studioBody(map[string]any{"prompt": prompt}), http.StatusAccepted)
		waitFor(t, 10*time.Second, func() bool {
			convs, err := h.mgr.superConversations(&scope, "")
			return err == nil && slices.ContainsFunc(convs, func(c superConversation) bool { return c.ID == sess.ID }) && !h.session(sess.ID).Active()
		})
		return sess.ID
	}
	aliceConv := talk(aliceToken, aliceScope, agentFor(aliceToken, "爱丽丝的写作"), "爱丽丝的周报")
	bobConv := talk(bobToken, bobScope, agentFor(bobToken, "鲍勃的研究"), "鲍勃的秘密")

	since, until := reportDays()
	report := func(scope identity.Scope) string {
		t.Helper()
		text, err := (&superReportBackend{m: h.mgr, owner: &scope}).Report(context.Background(), tools.ActivityReportRequest{Since: since, Until: until})
		if err != nil {
			t.Fatal(err)
		}
		return text
	}
	if a := report(aliceScope); !strings.Contains(a, aliceConv) || strings.Contains(a, bobConv) || strings.Contains(a, "鲍勃") {
		t.Fatalf("alice's facts:\n%s", a)
	}
	if b := report(bobScope); !strings.Contains(b, bobConv) || strings.Contains(b, aliceConv) || strings.Contains(b, "爱丽丝") {
		t.Fatalf("bob's facts:\n%s", b)
	}
}
