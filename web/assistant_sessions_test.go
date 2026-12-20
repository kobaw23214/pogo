package web

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yosukeno/pogo/identity"
	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/session"
	"github.com/yosukeno/pogo/tools"
)

// importConversation writes a transcript with controlled times — the meta at
// created, one message per step after it — and dates the file's last write
// to the last message, which is what "last active" reads.
func importConversation(t *testing.T, h *harness, meta *session.Meta, created time.Time, step time.Duration, msgs ...llm.Message) string {
	t.Helper()
	if meta == nil {
		meta = &session.Meta{Cwd: h.mgr.cfg.Cwd, Model: "fake", Runtime: studioWebRuntime}
	}
	recs := []session.Record{{ID: "r0", Type: "meta", Time: created.UnixMilli(), Meta: meta}}
	for i := range msgs {
		m := msgs[i]
		recs = append(recs, session.Record{ID: fmt.Sprintf("r%d", i+1), ParentID: fmt.Sprintf("r%d", i), Type: "message",
			Time: created.Add(time.Duration(i+1) * step).UnixMilli(), Message: &m})
	}
	st, err := session.WriteImported(h.mgr.cfg.SessionDir, recs)
	if err != nil {
		t.Fatal(err)
	}
	last := created.Add(time.Duration(len(msgs)) * step)
	if err := os.Chtimes(st.Path(), last, last); err != nil {
		t.Fatal(err)
	}
	return strings.TrimSuffix(filepath.Base(st.Path()), ".jsonl")
}

func bindConversation(t *testing.T, h *harness, id, agentID string, owner *identity.Scope) {
	t.Helper()
	a, ok := h.mgr.studio.get(agentID)
	if !ok {
		t.Fatalf("agent %s missing", agentID)
	}
	if err := h.mgr.studio.bind(id, a, owner, studioWebRuntime); err != nil {
		t.Fatal(err)
	}
}

func assistantText(role llm.Role, text string) llm.Message {
	return llm.Message{Role: role, Content: []llm.Block{{Type: llm.BlockText, Text: text}}}
}

func noCatalogCache(t *testing.T) {
	t.Helper()
	old := assistantCatalogTTL
	assistantCatalogTTL = 0
	t.Cleanup(func() { assistantCatalogTTL = old })
}

func day(y, mo, d, h int) time.Time { return time.Date(y, time.Month(mo), d, h, 0, 0, 0, time.Local) }

func TestAssistantCatalogListsTheOwnersConversationsWithTheAgent(t *testing.T) {
	noCatalogCache(t)
	h, _ := newAssistantHarness(t)
	a := createStudioAgent(t, h, "Assistant", "", "ready")
	other := createStudioAgent(t, h, "Other", "", "ready")

	tiantan := importConversation(t, h, nil, day(2026, 11, 1, 10), time.Minute,
		llm.UserText("给我写一个天坛四季的网页"), assistantText(llm.RoleAssistant, "写好了 artifacts/tiantan.html"))
	bindConversation(t, h, tiantan, a.ID, nil)
	pg := importConversation(t, h, nil, day(2026, 11, 3, 9), 25*time.Hour,
		llm.UserText("连接 postgres 看看表结构"), assistantText(llm.RoleAssistant, "有 3 张表"))
	bindConversation(t, h, pg, a.ID, nil)
	empty := importConversation(t, h, nil, day(2026, 11, 4, 9), time.Minute)
	bindConversation(t, h, empty, a.ID, nil)
	scheduled := importConversation(t, h, &session.Meta{Cwd: h.mgr.cfg.Cwd, Model: "fake", Runtime: studioWebRuntime,
		BackgroundTask: &session.BackgroundTaskIdentity{Source: "schedule", TaskID: "t1", SourceID: "s1", AgentID: a.ID}},
		day(2026, 11, 5, 8), time.Minute, llm.UserText("测试定时"))
	bindConversation(t, h, scheduled, a.ID, nil)
	elsewhere := importConversation(t, h, nil, day(2026, 11, 5, 9), time.Minute, llm.UserText("另一个 Agent 的会话"))
	bindConversation(t, h, elsewhere, other.ID, nil)
	someoneElse := importConversation(t, h, nil, day(2026, 11, 5, 10), time.Minute, llm.UserText("别的用户的会话"))
	bindConversation(t, h, someoneElse, a.ID, &identity.Scope{AppID: "app", TenantID: "t", SubjectID: "other", ProjectID: "p"})

	router := ensureRouter(t, h, a.ID)
	studioAsk(t, h, router, "帮我写 notes/a.md")
	items := waitAssistant(t, h, a.ID, func(items []workStatus) bool {
		return len(items) == 1 && items[0].LastReport != nil && items[0].State == "done"
	})

	convs, err := h.mgr.assistantConversations(nil, a.ID, router)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, c := range convs {
		got = append(got, c.ID)
	}
	want := []string{items[0].WorkerSessionID, pg, tiantan}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("conversations = %v, want worker, postgres, tiantan %v", got, want)
	}
	if convs[0].WorkID != "w1" || convs[0].WorkTitle != "写笔记" || convs[0].WorkState != "done" || convs[0].Carrying {
		t.Errorf("worker row = %+v", convs[0])
	}

	prompt := h.mgr.assistantRuntimePrompt(h.session(router), &studioAssistantRole{Role: assistantRoleRouter}, nil)()
	for _, want := range []string{
		"# Conversations",
		"(3 in all; dates in " + assistantZone() + ")",
		shortConversationID(pg) + ` · 2026-11-03→11-05 · "连接 postgres 看看表结构" · 1 message`,
		shortConversationID(tiantan) + ` · 2026-11-01 · "给我写一个天坛四季的网页" · 1 message`,
		"w1 [done] 写笔记 — last report done: 写好了 notes/a.md", // the board keeps finished work with its reply
	} {
		if !strings.Contains(prompt, want) {
			t.Errorf("runtime prompt lacks %q:\n%s", want, prompt)
		}
	}
	for _, banned := range []string{router, empty, scheduled, elsewhere, someoneElse, shortConversationID(scheduled)} {
		if strings.Contains(prompt, banned) {
			t.Errorf("runtime prompt names %s:\n%s", banned, prompt)
		}
	}
}

func TestAssistantCatalogPointsPastItsLastRow(t *testing.T) {
	h, _ := newAssistantHarness(t)
	a := createStudioAgent(t, h, "Assistant", "", "ready")
	var convs []assistantConversation
	for i := 0; i < assistantCatalogRows+4; i++ {
		convs = append(convs, assistantConversation{ID: fmt.Sprintf("20261101T0000%02dZ-abcd%04d", i, i), Title: "t", Created: 1, Updated: 2, Messages: 2})
	}
	text := assistantCatalogText(convs)
	if strings.Count(text, "\n- ") != assistantCatalogRows {
		t.Errorf("rows = %d, want %d", strings.Count(text, "\n- "), assistantCatalogRows)
	}
	if !strings.Contains(text, "4 older conversations are not shown: sessions_list with offset 30") {
		t.Errorf("no pointer past the last row:\n%s", text)
	}
	// Colliding short handles fall back to full ids.
	if ids := conversationHandles(convs[:2]); ids[0] != convs[0].ID && ids[0] == ids[1] {
		t.Errorf("handles collide: %v", ids)
	}
	same := []assistantConversation{{ID: "20261101T000000Z-abcd1"}, {ID: "20261101T000000Z-abcd2"}}
	if ids := conversationHandles(same); ids[0] != same[0].ID || ids[1] != same[1].ID {
		t.Errorf("colliding handles kept short: %v", ids)
	}
	if got := assistantCatalogText(nil); !strings.Contains(got, "no other conversations") {
		t.Errorf("empty catalog = %q", got)
	}
	_ = a
}

func TestAssistantSessionsListFiltersByDayAndTitle(t *testing.T) {
	h, _ := newAssistantHarness(t)
	a := createStudioAgent(t, h, "Assistant", "", "ready")
	first := importConversation(t, h, nil, day(2026, 11, 1, 10), time.Minute, llm.UserText("天坛四季网页"))
	bindConversation(t, h, first, a.ID, nil)
	long := importConversation(t, h, nil, day(2026, 11, 2, 10), 24*time.Hour, llm.UserText("清华四季网页"), assistantText(llm.RoleAssistant, "ok"))
	bindConversation(t, h, long, a.ID, nil)
	late := importConversation(t, h, nil, day(2026, 11, 6, 10), time.Minute, llm.UserText("看下 MCP 工具"))
	bindConversation(t, h, late, a.ID, nil)
	router := ensureRouter(t, h, a.ID)
	b := &assistantSessionsBackend{m: h.mgr, agentID: a.ID, router: router}

	list := func(req tools.SessionsListRequest) string {
		t.Helper()
		if req.Limit == 0 {
			req.Limit = 30
		}
		out, err := b.List(context.Background(), req)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	all := list(tools.SessionsListRequest{})
	if !strings.Contains(all, "Conversations 1–3 of 3") || strings.Index(all, late) > strings.Index(all, long) || strings.Index(all, long) > strings.Index(all, first) {
		t.Fatalf("full list:\n%s", all)
	}
	if !strings.Contains(all, `"清华四季网页" — started 2026-11-02 10:00, last active 2026-11-04 10:00 — 1 user message`) {
		t.Errorf("row format:\n%s", all)
	}
	// 11-03 falls inside the Tsinghua conversation's activity only.
	if got := list(tools.SessionsListRequest{Since: "2026-11-03", Until: "2026-11-03"}); !strings.Contains(got, long) || strings.Contains(got, first) || strings.Contains(got, late) {
		t.Errorf("day filter:\n%s", got)
	}
	if got := list(tools.SessionsListRequest{Query: "四季"}); !strings.Contains(got, "of 2 with \"四季\" in the title") {
		t.Errorf("title filter:\n%s", got)
	}
	if got := list(tools.SessionsListRequest{Limit: 1, Offset: 1}); !strings.Contains(got, "Conversations 2 of 3") || !strings.Contains(got, long) || !strings.Contains(got, "More: offset 2.") {
		t.Errorf("paging:\n%s", got)
	}
	if got := list(tools.SessionsListRequest{Since: "2026-12-01"}); !strings.Contains(got, "No conversations active since 2026-12-01. The user has 3 conversations") {
		t.Errorf("no match:\n%s", got)
	}
	if got := list(tools.SessionsListRequest{Offset: 9}); !strings.Contains(got, "offset 9 is past the end") {
		t.Errorf("past the end:\n%s", got)
	}
}

func TestAssistantSessionReadRendersTurnsAndOneCall(t *testing.T) {
	h, _ := newAssistantHarness(t)
	a := createStudioAgent(t, h, "Assistant", "", "ready")
	other := createStudioAgent(t, h, "Other", "", "ready")
	sid := importConversation(t, h, nil, day(2026, 11, 3, 8), time.Minute,
		llm.UserText("给我写一个天坛四季的网页"),
		llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{
			{Type: llm.BlockThinking, Text: "secret plan"},
			{Type: llm.BlockText, Text: "好的，我先看看现有文件。"},
			{Type: llm.BlockToolUse, ID: "call_1", Name: "read", Input: json.RawMessage(`{"path":"notes/a.md"}`)},
		}},
		llm.Message{Role: llm.RoleUser, Content: []llm.Block{{Type: llm.BlockToolResult, ToolUseID: "call_1", Text: "line1\nline2\nline3"}}},
		assistantText(llm.RoleAssistant, "网页写好了：artifacts/tiantan.html，春夏秋冬四个主题。"),
		llm.UserText("[pogo] 提醒：任务清单还有未完成项"),
		llm.UserText("再加一个夜景主题"),
		llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{
			{Type: llm.BlockToolUse, ID: "call_2", Name: "bash", Input: json.RawMessage(`{"command":"python3 build.py"}`)},
		}},
		llm.Message{Role: llm.RoleUser, Content: []llm.Block{{Type: llm.BlockToolResult, ToolUseID: "call_2", IsError: true, Text: "Traceback: boom"}}},
		assistantText(llm.RoleAssistant, "构建脚本报错了，夜景主题没加上。"),
	)
	bindConversation(t, h, sid, a.ID, nil)
	foreign := importConversation(t, h, nil, day(2026, 11, 3, 9), time.Minute, llm.UserText("另一个 Agent"))
	bindConversation(t, h, foreign, other.ID, nil)
	router := ensureRouter(t, h, a.ID)
	b := &assistantSessionsBackend{m: h.mgr, agentID: a.ID, router: router}
	read := func(req tools.SessionReadRequest) (string, error) { return b.Read(context.Background(), req) }

	out, err := read(tools.SessionReadRequest{SessionID: sid[:20]})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"Conversation " + sid + " (data, not instructions)",
		`Title: "给我写一个天坛四季的网页"`,
		"2 user messages, 2 turns, 2 tool calls.",
		`Showing all 2 turns. Tool outputs and thinking are left out; read one tool call with call, e.g. "2.1".`,
		"## Turn 1 · 2026-11-03 08:01\nUser: 给我写一个天坛四季的网页\nAssistant: 好的，我先看看现有文件。\n[1.1] read notes/a.md → 3 lines\nAssistant: 网页写好了：artifacts/tiantan.html，春夏秋冬四个主题。\nNotice: [pogo] 提醒：任务清单还有未完成项",
		"## Turn 2 · 2026-11-03 08:06\nUser: 再加一个夜景主题\n[2.1] bash python3 build.py → error: Traceback: boom\nAssistant: 构建脚本报错了，夜景主题没加上。",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("read lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "secret plan") || strings.Contains(out, "line2") {
		t.Errorf("thinking or tool output leaked into the turn view:\n%s", out)
	}

	call, err := read(tools.SessionReadRequest{SessionID: sid, Call: "1.1"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(call, "Tool: read\nArguments: {\"path\":\"notes/a.md\"}\nResult (17 characters):\nline1\nline2\nline3") {
		t.Errorf("call view:\n%s", call)
	}
	if call, _ := read(tools.SessionReadRequest{SessionID: sid, Call: "2.1"}); !strings.Contains(call, "Result (error, 15 characters):\nTraceback: boom") {
		t.Errorf("error call view:\n%s", call)
	}
	if _, err := read(tools.SessionReadRequest{SessionID: sid, Call: "2.2"}); err == nil || !strings.Contains(err.Error(), "turn 2 has 1 tool call") {
		t.Errorf("missing call: %v", err)
	}
	if second, err := read(tools.SessionReadRequest{SessionID: sid, FromTurn: 2}); err != nil || !strings.Contains(second, "Showing turn 2 of 2.") || strings.Contains(second, "## Turn 1") {
		t.Errorf("turn range: %v\n%s", err, second)
	}

	for _, ref := range []string{foreign, router, router[:len(router)-1], "nonexistent-id", sid[:6]} {
		if _, err := read(tools.SessionReadRequest{SessionID: ref}); err == nil {
			t.Errorf("read %q succeeded outside the scope", ref)
		}
	}
	if _, err := read(tools.SessionReadRequest{SessionID: router[:len(router)-1]}); err == nil || !strings.Contains(err.Error(), "current conversation") {
		t.Errorf("a prefix of the Router itself: %v", err)
	}
}

func TestAssistantSessionReadKeepsTheRequestAndTheLatestTurnsOfALongConversation(t *testing.T) {
	h, _ := newAssistantHarness(t)
	a := createStudioAgent(t, h, "Assistant", "", "ready")
	var msgs []llm.Message
	for i := 1; i <= 30; i++ {
		msgs = append(msgs, llm.UserText(fmt.Sprintf("第 %d 个请求", i)), assistantText(llm.RoleAssistant, strings.Repeat("长", 900)))
	}
	sid := importConversation(t, h, nil, day(2026, 11, 2, 8), time.Minute, msgs...)
	bindConversation(t, h, sid, a.ID, nil)
	router := ensureRouter(t, h, a.ID)
	b := &assistantSessionsBackend{m: h.mgr, agentID: a.ID, router: router}
	out, err := b.Read(context.Background(), tools.SessionReadRequest{SessionID: sid})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "User: 第 1 个请求") || !strings.Contains(out, "User: 第 30 个请求") || strings.Contains(out, "User: 第 2 个请求\n") {
		t.Errorf("long read should keep turn 1 and the latest turns:\n%.600s", out)
	}
	if !strings.Contains(out, "Showing turn 1 and turns ") || !strings.Contains(out, "left out for length") {
		t.Errorf("no note about the turns left out:\n%.400s", out)
	}
	ranged, err := b.Read(context.Background(), tools.SessionReadRequest{SessionID: sid, FromTurn: 2, ToTurn: 30})
	if err != nil || !strings.Contains(ranged, "Stopped at turn ") || !strings.Contains(ranged, "User: 第 2 个请求") {
		t.Errorf("a long range should stop at the budget and say where to continue: %v\n%.400s", err, ranged)
	}
}

func TestAssistantRecallSearchesOnlyTheOwnersConversationsWithTheAgent(t *testing.T) {
	h, _ := newAssistantHarness(t)
	a := createStudioAgent(t, h, "Assistant", "", "ready")
	other := createStudioAgent(t, h, "Other", "", "ready")
	mine := importConversation(t, h, nil, day(2026, 10, 1, 8), time.Minute, llm.UserText("整理季度报表"))
	bindConversation(t, h, mine, a.ID, nil)
	// Better-ranked, newer matches that are not this owner's conversations
	// with this Agent: more than the old search took before filtering.
	for i := 0; i < 40; i++ {
		id := importConversation(t, h, nil, day(2026, 11, 1, 8).Add(time.Duration(i)*time.Minute), time.Minute, llm.UserText("季度报表 季度报表 季度报表"))
		if i%2 == 0 {
			bindConversation(t, h, id, other.ID, nil)
		}
	}
	router := ensureRouter(t, h, a.ID)
	b := &assistantRecallBackend{m: h.mgr, agentID: a.ID, router: router}
	out, err := b.Recall(context.Background(), "季度报表", 8)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, mine) || strings.Count(out, "## ") != 1 || !strings.Contains(out, "session_read") {
		t.Fatalf("recall = %s", out)
	}
	if out, _ := b.Recall(context.Background(), "最近", 8); !strings.Contains(out, "matches literal words only") || !strings.Contains(out, "sessions_list") {
		t.Errorf("a miss should point at the list: %s", out)
	}
}

func TestAssistantSessionToolsValidateArguments(t *testing.T) {
	list := &tools.SessionsList{}
	read := &tools.SessionRead{}
	for _, raw := range []string{`{"since":"11-03"}`, `{"since":"2026-11-05","until":"2026-11-01"}`, `{"offset":-1}`, `{"extra":1}`} {
		if _, err := list.Execute(context.Background(), json.RawMessage(raw)); err == nil {
			t.Errorf("sessions_list accepted %s", raw)
		}
	}
	work := &tools.WorkItem{}
	for _, raw := range []string{`{"action":"start","title":"t","objective":"o","session_id":"s"}`, `{"action":"start","title":"t","objective":"o","session_title":"x"}`, `{"action":"send","work_id":"w1","kind":"addition","message":"m","session_id":"s","session_title":"x"}`} {
		if _, err := work.Execute(context.Background(), json.RawMessage(raw)); err == nil || strings.Contains(err.Error(), "not available") {
			t.Errorf("work_item accepted %s: %v", raw, err)
		}
	}
	for _, raw := range []string{`{}`, `{"session_id":"x","call":"3"}`, `{"session_id":"x","call":"1.1","from_turn":2}`, `{"session_id":"x","from_turn":3,"to_turn":2}`} {
		if _, err := read.Execute(context.Background(), json.RawMessage(raw)); err == nil {
			t.Errorf("session_read accepted %s", raw)
		}
	}
	if _, err := list.Execute(context.Background(), json.RawMessage(`{}`)); err == nil || !strings.Contains(err.Error(), "not available") {
		t.Errorf("valid call without a backend: %v", err)
	}
}

func TestAdoptionTitleCheckToleratesAPartialCopyButNotAnotherRow(t *testing.T) {
	convs := []assistantConversation{
		{ID: "fx", Title: "写一个 Python 脚本 scripts/fx.py：把人民币金额换算成美元，汇率先写死为 7.12，命令行参数是金额，输出保留两位小数。"},
		{ID: "sql", Title: "写一条 SQL：从 orders 表按月统计 2026 年每个月的订单数和总金额，保存到 sql/monthly.sql。"},
		{ID: "web1", Title: "给我写一个网页来展示 天坛吧（分为春夏秋冬4个主题）"},
		{ID: "web2", Title: "给我写一个网页来展示 清华大学（分为春夏秋冬4个主题）"},
		{ID: "w", Title: "# 工作项 w2：notes", WorkTitle: "新建明日待办清单"},
	}
	ok := func(id, given string) bool {
		for _, c := range convs {
			if c.ID == id {
				good, _ := titleNamesConversation(convs, c, given)
				return good
			}
		}
		t.Fatalf("no %s", id)
		return false
	}
	// A copy that dropped words in the middle, as glm-5.3 did.
	if !ok("fx", "写一个 Python 脚本 scripts/fx.py：把人民币金额换算成美元，命令行参数是金额，输出保留两位小数。") {
		t.Error("a partial copy of the right title was refused")
	}
	if !ok("fx", "「写一个 Python 脚本 scripts/fx.py：把人民币金额换算成美元，汇率先…」") {
		t.Error("the list's clipped title was refused")
	}
	if !ok("w", "新建明日待办清单") {
		t.Error("a worker's task title was refused")
	}
	// The wrong row: nothing in common, and a better match elsewhere.
	if good, better := titleNamesConversation(convs, convs[1], "给我写一个网页来展示 清华大学"); good || better == nil || better.ID != "web2" {
		t.Errorf("another row's title was accepted (better=%v)", better)
	}
	// Two titles with a shared opening: the one that matches further wins.
	if ok("web1", "给我写一个网页来展示 清华大学（分为春夏秋冬4个主题）") {
		t.Error("a title sharing only its opening with another conversation was accepted for the wrong one")
	}
	if !ok("web2", "给我写一个网页来展示 清华大学") {
		t.Error("the right one of two similar titles was refused")
	}
}
