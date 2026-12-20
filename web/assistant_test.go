package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yosukeno/pogo/config"
	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/tools"
)

// assistantFakeClient answers by role — the Router by its system prompt, and
// a conversation carrying a work item (otherwise an ordinary conversation) by
// the brief in its history — because they run concurrently and a
// turn-ordered script cannot tell them apart.
type assistantFakeClient struct {
	model string
	log   *assistantFakeLog
}

type assistantFakeLog struct {
	mu      sync.Mutex
	schemas map[string][][]string // role -> tool names per call
	seen    map[string][]string   // role -> last user text per call
	systems map[string][]string   // role -> system prompt per call, where a fake records it
	// hold keeps the reply to a message containing the key back until its
	// channel is closed or the run is cancelled, for a case that needs a run
	// to be still going while it acts.
	hold map[string]chan struct{}
}

// holdReplyTo makes the fake wait before answering a message that contains
// text. The returned function lets it answer; calling it twice is fine.
func (l *assistantFakeLog) holdReplyTo(text string) (release func()) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.hold == nil {
		l.hold = map[string]chan struct{}{}
	}
	gate := make(chan struct{})
	l.hold[text] = gate
	var once sync.Once
	return func() { once.Do(func() { close(gate) }) }
}

func (l *assistantFakeLog) held(last string) chan struct{} {
	l.mu.Lock()
	defer l.mu.Unlock()
	for text, gate := range l.hold {
		if strings.Contains(last, text) {
			return gate
		}
	}
	return nil
}

func (l *assistantFakeLog) record(role string, schemas []llm.ToolSchema, last string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	var names []string
	for _, s := range schemas {
		names = append(names, s.Name)
	}
	l.schemas[role] = append(l.schemas[role], names)
	l.seen[role] = append(l.seen[role], last)
}

func (l *assistantFakeLog) get(role string) ([][]string, []string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([][]string(nil), l.schemas[role]...), append([]string(nil), l.seen[role]...)
}

func (c *assistantFakeClient) Model() string { return c.model }

func (c *assistantFakeClient) Stream(ctx context.Context, system string, history []llm.Message, schemas []llm.ToolSchema, onDelta func(llm.Delta)) (llm.Response, error) {
	role := "other"
	switch {
	case strings.Contains(system, "Assistant role: coordinator"):
		role = "router"
	case slices.ContainsFunc(history, func(m llm.Message) bool { return strings.Contains(studioMessageText(m), "助理转来的任务") }):
		role = "worker"
	}
	last := history[len(history)-1]
	lastText := studioMessageText(last)
	toolResult := false
	for _, b := range last.Content {
		if b.Type == llm.BlockToolResult {
			toolResult = true
			if role == "worker" && !b.IsError && b.ToolUseID == "call_"+tools.ProjectGitName {
				var status struct{ Revision string }
				if err := json.NewDecoder(strings.NewReader(b.Text)).Decode(&status); err != nil || status.Revision == "" {
					return llm.Response{}, fmt.Errorf("missing project status revision: %v", err)
				}
				request := tools.ProjectGitRequest{Action: "commit", Dir: "demo", Message: "第一次提交", Revision: status.Revision, Paths: []string{"page.md"}}
				args, err := json.Marshal(request)
				if err != nil {
					return llm.Response{}, err
				}
				next := toolTurn(tools.ProjectGitName, string(args))
				next.Message.Content[0].ID = "call_git_commit"
				return next, nil
			}
		}
	}
	c.log.record(role, schemas, lastText)
	if gate := c.log.held(lastText); gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
			return llm.Response{}, ctx.Err()
		}
	}
	switch {
	case toolResult:
		return textTurn("done"), nil
	case role == "router" && strings.Contains(lastText, bgNotificationMarker):
		return textTurn("执行器需要你确认：用 Markdown 还是纯文本？"), nil
	case role == "router" && strings.Contains(lastText, "提交项目版本"):
		return toolTurn(WorkItemNameForTest, `{"action":"start","title":"提交项目版本","objective":"将 demo 的 page.md 提交为「第一次提交」"}`), nil
	case role == "worker" && strings.Contains(lastText, "将 demo 的 page.md 提交"):
		return toolTurn(tools.ProjectGitName, `{"action":"status","dir":"demo"}`), nil
	case role == "router" && strings.Contains(lastText, "前台慢命令"):
		return toolTurn(WorkItemNameForTest, `{"action":"start","title":"前台慢命令","objective":"前台慢命令：运行一条要几秒的命令"}`), nil
	case role == "router" && strings.Contains(lastText, "跑个慢作业"):
		return toolTurn(WorkItemNameForTest, `{"action":"start","title":"慢作业","objective":"需要跑后台作业，跑完整理结果"}`), nil
	case role == "router" && strings.Contains(lastText, "确认格式"):
		return toolTurn(WorkItemNameForTest, `{"action":"start","title":"写说明","objective":"写 notes/b.md，格式需要用户确认"}`), nil
	case role == "router" && strings.Contains(lastText, "要审批的命令"):
		return toolTurn(WorkItemNameForTest, `{"action":"start","title":"审批命令","objective":"要审批：运行 echo approved"}`), nil
	case role == "router" && strings.Contains(lastText, "以后周报"):
		return toolTurn("preference", `{"action":"save","id":"weekly-report","title":"周报格式","text":"周报分三段：本周完成、遇到的问题、下周计划。","quote":"以后周报都用三段式"}`), nil
	case role == "router" && strings.Contains(lastText, "先问我"):
		return toolTurn(WorkItemNameForTest, `{"action":"start","title":"问格式","objective":"动手前当面问用户格式"}`), nil
	case role == "router" && strings.Contains(lastText, "接着原会话 "):
		f := strings.Fields(lastText[strings.Index(lastText, "接着原会话 ")+len("接着原会话 "):])
		return toolTurn(WorkItemNameForTest, fmt.Sprintf(`{"action":"start","title":"重启网站","objective":"重启天坛网站并给出访问地址","session_id":%q,"session_title":%q}`, f[0], f[1])), nil
	case role == "router" && strings.Contains(lastText, "发布目录记错了"):
		return toolTurn("memory_note", `{"action":"edit","path":"release.md","old_text":"发布目录是 /srv/app。","new_text":"发布目录是 /srv/app2。","description":"发布目录 /srv/app2，构建用 make build","quote":"发布目录记错了，现在是 /srv/app2"}`), nil
	case role == "router" && strings.Contains(lastText, "记忆测试"):
		return textTurn("好的。"), nil
	case role == "router":
		return toolTurn(WorkItemNameForTest, `{"action":"start","title":"写笔记","objective":"写 notes/a.md","constraints":"只写 notes/a.md"}`), nil
	case role == "worker" && strings.Contains(lastText, bgNotificationMarker):
		return textTurn("后台作业完成，结果已整理"), nil
	case role == "worker" && strings.Contains(lastText, "前台慢命令"):
		return toolTurn("bash", `{"command":"sleep 3"}`), nil
	case role == "worker" && strings.Contains(lastText, "需要跑后台作业"):
		return toolTurn("bash", `{"command":"sleep 2","run_in_background":true}`), nil
	case role == "worker" && strings.Contains(lastText, "格式需要用户确认"):
		return llm.Response{}, errors.New("模型暂时不可用")
	case role == "worker" && strings.Contains(lastText, "要审批：运行 echo approved"):
		return toolTurn("bash", `{"command":"echo approved | tee /dev/null"}`), nil
	case role == "worker" && strings.Contains(lastText, "等我决定"):
		return textTurn("文字部分改好了。\n需要你决定：首页用春季还是夏季的配图？"), nil
	case role == "worker" && strings.Contains(lastText, "附可选偏好"):
		return toolTurn("request_user_input", `{"wait":false,"questions":[{"id":"format","header":"格式","question":"下次偏好什么格式？","options":[{"label":"Markdown","description":"带标题"},{"label":"纯文本","description":"不带格式"}],"multi_select":false}]}`), nil
	case role == "worker" && strings.Contains(lastText, "当面问用户格式"):
		return toolTurn("request_user_input", `{"questions":[{"id":"format","header":"格式","question":"用 Markdown 还是纯文本？","options":[{"label":"Markdown","description":"带标题"},{"label":"纯文本","description":"不带格式"}],"multi_select":false}]}`), nil
	case role == "worker":
		return textTurn("写好了 notes/a.md"), nil
	}
	return textTurn("ok"), nil
}

const WorkItemNameForTest = "work_item"

func newAssistantHarness(t *testing.T) (*harness, *assistantFakeLog) {
	t.Helper()
	log := &assistantFakeLog{schemas: map[string][][]string{}, seen: map[string][]string{}}
	h := newHarness(t, scriptedTurns(textTurn("unused")), func(c *Config) {
		// Session-owned Skill storage requires canonical private roots (macOS
		// temp dirs sit behind the /var symlink).
		var err error
		if c.Cwd, err = filepath.EvalSymlinks(c.Cwd); err != nil {
			t.Fatal(err)
		}
		if c.SessionDir, err = filepath.EvalSymlinks(c.SessionDir); err != nil {
			t.Fatal(err)
		}
		c.NewClient = func(rc config.Resolved, _ func(llm.RetryInfo)) llm.Client {
			return &assistantFakeClient{model: rc.Model, log: log}
		}
	})
	return h, log
}

func ensureRouter(t *testing.T, h *harness, agentID string) string {
	t.Helper()
	resp := h.do(http.MethodPost, "/api/apps/"+agentID+"/assistant", "")
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(resp.Body)
		t.Fatalf("ensure router: %d (%s)", resp.StatusCode, msg)
	}
	var out struct {
		RouterSessionID string `json:"router_session_id"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil || out.RouterSessionID == "" {
		t.Fatalf("ensure router: %v %+v", err, out)
	}
	return out.RouterSessionID
}

func assistantItems(t *testing.T, h *harness, agentID string) []workStatus {
	t.Helper()
	resp := h.do(http.MethodGet, "/api/apps/"+agentID+"/assistant", "")
	defer resp.Body.Close()
	var out struct {
		Items []workStatus `json:"work_items"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	return out.Items
}

func TestAssistantRouterDelegatesToAnOrdinaryConversation(t *testing.T) {
	h, log := newAssistantHarness(t)
	a := createStudioAgent(t, h, "Assistant", "be helpful", "ready")

	router := ensureRouter(t, h, a.ID)
	if again := ensureRouter(t, h, a.ID); again != router {
		t.Fatalf("second ensure created another router: %s vs %s", again, router)
	}
	if b, ok := h.mgr.studio.binding(router); !ok || b.Assistant == nil || b.Assistant.Role != assistantRoleRouter {
		t.Fatalf("router binding lacks its role: %+v", b.Assistant)
	}

	studioAsk(t, h, router, "帮我写 notes/a.md")

	// The conversation runs on its own and its answer becomes the report. A
	// completed run finishes the item and tells the router, once.
	items := waitAssistant(t, h, a.ID, func(items []workStatus) bool {
		return len(items) == 1 && items[0].LastReport != nil && items[0].State == "done"
	})
	deadline := time.Now().Add(5 * time.Second)
	var routerSeen []string
	for time.Now().Before(deadline) {
		if _, routerSeen = log.get("router"); len(routerSeen) >= 3 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	time.Sleep(100 * time.Millisecond) // a second notice would start by now
	if _, routerSeen = log.get("router"); len(routerSeen) != 3 || !strings.Contains(routerSeen[2], "A work item's run completed") ||
		!strings.Contains(routerSeen[2], "Work item: w1") {
		t.Fatalf("router calls = %d (%q), want the request, the tool result and one completion notice", len(routerSeen), routerSeen)
	}
	it := items[0]
	if it.ID != "w1" || it.Title != "写笔记" || it.Adopted || it.LastReport.Status != "done" || it.LastReport.Summary != "写好了 notes/a.md" || !it.LastReport.Synthesized {
		t.Fatalf("work item = %+v report=%+v", it, it.LastReport)
	}
	// Each reply is kept for the assistant window, where it arrived.
	if len(it.Reports) != 1 || it.Reports[0].Summary != "写好了 notes/a.md" || it.Reports[0].RunID != it.LastReport.RunID {
		t.Fatalf("replies = %+v", it.Reports)
	}

	// The conversation is like any other: no role, named after its task,
	// listed with the rest, the same tools and prompt as one the user opens.
	if b, ok := h.mgr.studio.binding(it.WorkerSessionID); !ok || b.Assistant != nil {
		t.Fatalf("the work item's conversation took a role: %+v", b.Assistant)
	}
	if info, err := h.mgr.assistantConversations(nil, a.ID, router); err != nil || len(info) != 1 || info[0].Title != "写笔记" {
		t.Fatalf("conversation listing = %+v (%v)", info, err)
	}
	routerSchemas, _ := log.get("router")
	workerSchemas, workerSeen := log.get("worker")
	if len(routerSchemas) == 0 || len(workerSchemas) == 0 {
		t.Fatalf("calls: router=%d worker=%d", len(routerSchemas), len(workerSchemas))
	}
	for _, want := range []string{"work_item", "session_recall", "sessions_list", "session_read", "preference", "read", "grep", "report_page"} {
		if !slices.Contains(routerSchemas[0], want) {
			t.Errorf("router lacks %s: %v", want, routerSchemas[0])
		}
	}
	for _, banned := range []string{"bash", "write", "edit", "subagent", "browser", "web_service", "project_git"} {
		if slices.Contains(routerSchemas[0], banned) {
			t.Errorf("router has %s: %v", banned, routerSchemas[0])
		}
	}
	for _, want := range []string{"bash", "write", "project_git"} {
		if !slices.Contains(workerSchemas[0], want) {
			t.Errorf("the conversation lacks %s: %v", want, workerSchemas[0])
		}
	}
	for _, banned := range []string{"work_item", "session_recall", "session_read", "work_report", "preference", "report_page"} {
		if slices.Contains(workerSchemas[0], banned) {
			t.Errorf("the conversation has %s: %v", banned, workerSchemas[0])
		}
	}
	if !strings.HasPrefix(workerSeen[0], "写笔记") || !strings.Contains(workerSeen[0], "助理转来的任务 w1") || !strings.Contains(workerSeen[0], "只写 notes/a.md") || strings.Contains(workerSeen[0], "work_report") {
		t.Errorf("the conversation did not receive the structured brief: %q", workerSeen[0])
	}

	// The work board the router's RuntimePrompt pins on each request keeps the
	// finished item with its reply.
	if board := h.mgr.assistantRuntimePrompt(h.session(router), &studioAssistantRole{Role: assistantRoleRouter}, nil)(); !strings.Contains(board, "w1 [done] 写笔记 — last report done: 写好了 notes/a.md") {
		t.Errorf("router runtime prompt lacks the board: %q", board)
	}
}

func waitAssistant(t *testing.T, h *harness, agentID string, done func([]workStatus) bool) []workStatus {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	var items []workStatus
	for time.Now().Before(deadline) {
		if items = assistantItems(t, h, agentID); done(items) {
			return items
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("assistant did not settle: %+v", items)
	return nil
}

func TestAssistantBlockedRunWakesRouterAndFollowUpReopensDoneItem(t *testing.T) {
	h, log := newAssistantHarness(t)
	a := createStudioAgent(t, h, "Assistant", "", "ready")
	router := ensureRouter(t, h, a.ID)

	studioAsk(t, h, router, "写个说明，确认格式后再定")
	items := waitAssistant(t, h, a.ID, func(items []workStatus) bool {
		return len(items) == 1 && items[0].LastReport != nil && items[0].LastReport.Status == "blocked"
	})
	deadline := time.Now().Add(10 * time.Second)
	woken := false
	for time.Now().Before(deadline) && !woken {
		_, seen := log.get("router")
		for _, s := range seen {
			if strings.Contains(s, bgNotificationMarker) && strings.Contains(s, "Status: blocked") {
				woken = true
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !woken {
		t.Fatal("a run that did not complete did not wake the router")
	}

	// A follow-up on an item the router closed as done reopens the same item
	// and reaches the same conversation, which keeps its context.
	backend := &assistantWorkBackend{m: h.mgr, owner: nil, agentID: a.ID, router: router}
	ctx := context.Background()
	if _, err := backend.Work(ctx, tools.WorkItemRequest{Action: "close", WorkID: items[0].ID, Outcome: "done"}); err != nil {
		t.Fatal(err)
	}
	// The follow-up's run is held open until the item is dropped below. The
	// next steps are about an item that is open with work in hand; left to
	// itself the run usually had not finished by then, and on a busy machine
	// it sometimes had. Then the item was done again, dropping an item that is
	// already done changes nothing, and the follow-up after it was accepted.
	release := log.holdReplyTo("用 Markdown")
	defer release()
	if _, err := backend.Work(ctx, tools.WorkItemRequest{Action: "send", WorkID: items[0].ID, Kind: "addition", Message: "用 Markdown"}); err != nil {
		t.Fatalf("follow-up on a done item: %v", err)
	}
	after := assistantItems(t, h, a.ID)
	if len(after) != 1 || after[0].State == "done" || after[0].WorkerSessionID != items[0].WorkerSessionID || after[0].Followups != 1 {
		t.Fatalf("item after follow-up = %+v", after)
	}
	if _, err := backend.Work(ctx, tools.WorkItemRequest{Action: "close", WorkID: items[0].ID, Outcome: "dropped"}); err != nil {
		t.Fatal(err)
	}
	if _, err := backend.Work(ctx, tools.WorkItemRequest{Action: "send", WorkID: items[0].ID, Kind: "addition", Message: "还是做吧"}); err == nil || !strings.Contains(err.Error(), "dropped") {
		t.Fatalf("follow-up on a dropped item: %v", err)
	}
}

// The Agent's session list marks the Router only, so the client keeps the
// assistant window out of the ordinary list and lists every other
// conversation as it is; status carries each item's brief for the work panel.
func TestAssistantSessionListMarksOnlyTheRouterAndStatusCarriesTheBrief(t *testing.T) {
	h, _ := newAssistantHarness(t)
	a := createStudioAgent(t, h, "Assistant", "", "ready")
	router := ensureRouter(t, h, a.ID)
	plain := createStudioConversationBody(t, h, a.ID, `{}`).ID
	studioAsk(t, h, router, "帮我写 notes/a.md")
	items := waitAssistant(t, h, a.ID, func(items []workStatus) bool { return len(items) == 1 && items[0].LastReport != nil })
	if b := items[0].Brief; b.Objective != "写 notes/a.md" || b.Constraints != "只写 notes/a.md" {
		t.Fatalf("brief = %+v", b)
	}
	resp := h.do(http.MethodGet, "/api/apps/"+a.ID+"/sessions", "")
	defer resp.Body.Close()
	var out struct {
		Sessions []struct {
			ID        string               `json:"id"`
			Assistant *studioAssistantRole `json:"assistant"`
		} `json:"sessions"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	roles, listed := map[string]string{}, map[string]bool{}
	for _, s := range out.Sessions {
		listed[s.ID] = true
		if s.Assistant != nil {
			roles[s.ID] = s.Assistant.Role + ":" + s.Assistant.WorkID
		}
	}
	if roles[router] != "router:" || len(roles) != 1 || !listed[items[0].WorkerSessionID] {
		t.Fatalf("roles = %v, listed = %v (router %s, work item's conversation %s)", roles, listed, router, items[0].WorkerSessionID)
	}
	if !listed[plain] || roles[plain] != "" {
		t.Fatalf("the ordinary conversation is missing or marked: listed=%v role=%q", listed[plain], roles[plain])
	}
}

// The assistant window answers Worker approvals and questions without the
// user opening the Worker: status carries them in full, Router tools only
// count them, and answering on the Worker conversation resumes it.
func TestAssistantStatusMirrorsWorkerApprovalsAndQuestions(t *testing.T) {
	h, log := newAssistantHarness(t)
	a := createStudioAgent(t, h, "Assistant", "", "ready")
	router := ensureRouter(t, h, a.ID) // standard mode: the worker's bash call waits on a card

	studioAsk(t, h, router, "帮我跑一条要审批的命令")
	studioAsk(t, h, router, "写之前先问我格式")
	items := waitAssistant(t, h, a.ID, func(items []workStatus) bool {
		gates, questions := 0, 0
		for _, it := range items {
			gates, questions = gates+len(it.Gates), questions+len(it.Questions)
		}
		return gates == 1 && questions == 1
	})
	var gated, asking workStatus
	for _, it := range items {
		if len(it.Gates) == 1 {
			gated = it
		} else if len(it.Questions) == 1 {
			asking = it
		}
	}
	if gated.State != "waiting_human" || gated.PendingGates != 1 || gated.Gates[0].Tool != "bash" || !strings.Contains(string(gated.Gates[0].Args), "echo approved") {
		t.Fatalf("gated item = %+v", gated)
	}
	if asking.State != "waiting_human" || asking.PendingGates != 1 || len(asking.Questions[0].Questions) != 1 || asking.Questions[0].Questions[0].ID != "format" {
		t.Fatalf("asking item = %+v", asking)
	}
	// The wire names the assistant window reads.
	resp := h.do(http.MethodGet, "/api/apps/"+a.ID+"/assistant", "")
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if !strings.Contains(string(raw), `"gates":[{"gate_id":`) || !strings.Contains(string(raw), `"questions":[{"request_id":`) {
		t.Fatalf("status lacks the details: %s", raw)
	}
	backend := &assistantWorkBackend{m: h.mgr, owner: nil, agentID: a.ID, router: router}
	if out, err := backend.Work(context.Background(), tools.WorkItemRequest{Action: "read", WorkID: gated.ID}); err != nil || !strings.Contains(out, "Waiting for the user: 1 approval(s)") || strings.Contains(out, "echo approved") {
		t.Fatalf("router read while waiting: %q %v", out, err)
	}

	h.post("/api/sessions/"+gated.WorkerSessionID+"/control", fmt.Sprintf(`{"action":"gate_decide","gate_id":%q,"allow":true}`, gated.Gates[0].GateID), http.StatusOK)
	q := asking.Questions[0]
	h.post("/api/sessions/"+asking.WorkerSessionID+"/control", fmt.Sprintf(`{"action":"user_input_answer","request_id":%q,"revision":%d,"answers":{"format":["Markdown"]}}`, q.RequestID, q.Revision), http.StatusOK)
	waitAssistant(t, h, a.ID, func(items []workStatus) bool {
		for _, it := range items {
			if it.LastReport == nil || it.PendingGates > 0 || len(it.Gates)+len(it.Questions) > 0 {
				return false
			}
		}
		return len(items) == 2
	})
	ran := false
	for _, r := range h.session(gated.WorkerSessionID).Hub().Snapshot().Results {
		ran = ran || (!r.IsError && strings.Contains(r.Text, "approved"))
	}
	if !ran {
		t.Fatal("the approved command did not run")
	}
	// Neither the card nor the question woke the router: only the runs that
	// completed did, with completion notices.
	time.Sleep(100 * time.Millisecond)
	if _, seen := log.get("router"); slices.ContainsFunc(seen, func(s string) bool {
		return strings.Contains(s, bgNotificationMarker) && !strings.Contains(s, "A work item's run completed")
	}) {
		t.Fatalf("router was notified of something other than a completion: %q", seen)
	}
}

// withAssistantQueue sets the queue's knobs for the rest of the test. Call it
// before building the harness: cleanups run last-registered first, so the old
// values come back only after the harness's Close has waited for the
// Manager's goroutines that read them (a Worker's run end starting queued
// items, the queue watcher). Restored before that, they overlapped such a
// read, which -race reports.
func withAssistantQueue(t *testing.T, longTool, recheck time.Duration) {
	t.Helper()
	savedLong, savedRecheck := assistantLongTool, assistantQueueRecheck
	assistantLongTool, assistantQueueRecheck = longTool, recheck
	t.Cleanup(func() {
		assistantLongTool, assistantQueueRecheck = savedLong, savedRecheck
	})
}

func TestAssistantQueuesBeyondCapacityAndFoldsFollowUpsIntoTheBrief(t *testing.T) {
	h, log := newAssistantHarness(t)
	h.mgr.assistant.maxRunning.Store(0) // every start queues
	a := createStudioAgent(t, h, "Assistant", "", "ready")
	router := ensureRouter(t, h, a.ID)

	backend := &assistantWorkBackend{m: h.mgr, owner: nil, agentID: a.ID, router: router}
	ctx := context.Background()
	out, err := backend.Work(ctx, tools.WorkItemRequest{Action: "start", Title: "排队的事", Brief: tools.WorkBrief{Objective: "写 notes/q.md"}})
	if err != nil || !strings.Contains(out, "Queued") {
		t.Fatalf("start at capacity: %q %v", out, err)
	}
	items := assistantItems(t, h, a.ID)
	if len(items) != 1 || items[0].State != "queued" {
		t.Fatalf("items = %+v, want one queued", items)
	}
	worker := h.session(items[0].WorkerSessionID)
	if snap := worker.Hub().Snapshot(); len(snap.Inbox) != 0 || len(snap.Messages) != 0 {
		t.Fatalf("a queued worker already received input: %+v", snap.Inbox)
	}
	if out, err := backend.Work(ctx, tools.WorkItemRequest{Action: "send", WorkID: items[0].ID, Kind: "addition", Message: "顺便加上日期"}); err != nil || !strings.Contains(out, "part of its brief") {
		t.Fatalf("follow-up on a queued item: %q %v", out, err)
	}
	// A second start queues behind the first even though nothing is running.
	if out, _ := backend.Work(ctx, tools.WorkItemRequest{Action: "start", Title: "第二件", Brief: tools.WorkBrief{Objective: "写 notes/r.md"}}); !strings.Contains(out, "Queued") {
		t.Fatalf("second start: %q", out)
	}

	// A slot frees and the watcher picks up the new limit.
	h.mgr.setAssistantMaxRunning(1)
	got := waitAssistant(t, h, a.ID, func(items []workStatus) bool {
		for _, it := range items {
			if it.Title == "排队的事" {
				return it.LastReport != nil
			}
		}
		return false
	})
	_, seen := log.get("worker")
	if len(seen) == 0 || !strings.Contains(seen[0], "写 notes/q.md") || !strings.Contains(seen[0], "开工前追加：补充要求】顺便加上日期") {
		t.Fatalf("the started worker's brief = %q", seen)
	}
	// The first worker finishing frees the slot: the second item starts on its own.
	got = waitAssistant(t, h, a.ID, func(items []workStatus) bool {
		for _, it := range items {
			if it.Title == "第二件" {
				return it.State != "queued" && it.LastReport != nil
			}
		}
		return false
	})
	_ = got
}

// The queue watcher starts items, so it writes the Agent's records: Close
// stops it and waits for it, instead of leaving it asleep to wake into a
// closed Manager (or a test's removed directory).
func TestCloseStopsTheAssistantQueueWatcher(t *testing.T) {
	// Every start queues, and the watcher's sleep is far longer than Close may
	// take: Close has to stop it, not wait it out.
	withAssistantQueue(t, assistantLongTool, 30*time.Second)
	h, _ := newAssistantHarness(t)
	h.mgr.assistant.maxRunning.Store(0)
	a := createStudioAgent(t, h, "Assistant", "", "ready")
	router := ensureRouter(t, h, a.ID)
	backend := &assistantWorkBackend{m: h.mgr, owner: nil, agentID: a.ID, router: router}
	if out, err := backend.Work(context.Background(), tools.WorkItemRequest{Action: "start", Title: "排队的事", Brief: tools.WorkBrief{Objective: "写 notes/q.md"}}); err != nil || !strings.Contains(out, "Queued") {
		t.Fatalf("start at capacity: %q %v", out, err)
	}
	key, err := h.mgr.assistantLedgerPath(nil, a.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, watching := h.mgr.assistant.watchers.Load(key); !watching {
		t.Fatal("no queue watcher for the queued item")
	}
	closed := make(chan struct{})
	go func() {
		h.mgr.Close()
		close(closed)
	}()
	select {
	case <-closed:
	case <-time.After(5 * time.Second):
		t.Fatal("Close waited out the watcher's sleep instead of stopping it")
	}
	if _, watching := h.mgr.assistant.watchers.Load(key); watching {
		t.Fatal("the queue watcher outlived Close")
	}
}

func TestAssistantWorkerWaitingOnBackgroundJobFreesItsSlot(t *testing.T) {
	h, _ := newAssistantHarness(t)
	a := createStudioAgent(t, h, "Assistant", "", "ready")
	router := ensureRouter(t, h, a.ID)
	h.session(router).SetPolicy(ModeAuto, 0) // workers inherit it: the bash call must not wait on a card

	studioAsk(t, h, router, "跑个慢作业")
	// The worker backgrounds its job and ends its turn: shown as running,
	// but holding no capacity slot while it waits.
	deadline := time.Now().Add(10 * time.Second)
	sawWaiting := false
	for time.Now().Before(deadline) && !sawWaiting {
		_, items, err := h.mgr.assistantStatus(a.ID, nil)
		if err != nil {
			t.Fatal(err)
		}
		if len(items) == 1 && items[0].BackgroundJobs > 0 {
			if items[0].State != "running" {
				t.Fatalf("a worker with a running background job shows %s", items[0].State)
			}
			// Status is a snapshot: the turn that launched the job may still be
			// finishing, so wait for the moment it no longer holds a slot.
			sawWaiting = !items[0].occupies
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !sawWaiting {
		t.Fatal("never observed the worker waiting on its background job")
	}
	// The job's completion notification wakes the conversation; the run it
	// starts is still the item's, and its answer becomes the report.
	got := waitAssistant(t, h, a.ID, func(items []workStatus) bool {
		return len(items) == 1 && items[0].LastReport != nil && strings.Contains(items[0].LastReport.Summary, "后台作业完成")
	})
	// The first run ended while its job was still going, so only the second
	// one finishes the item.
	if got[0].LastReport.Status != "done" || got[0].Runs != 2 || got[0].State != "done" || len(got[0].Reports) != 2 {
		t.Fatalf("report = %+v runs=%d state=%s replies=%d", got[0].LastReport, got[0].Runs, got[0].State, len(got[0].Reports))
	}
}

func TestAssistantLongForegroundCommandFreesTheSlotForQueuedWork(t *testing.T) {
	withAssistantQueue(t, 500*time.Millisecond, 100*time.Millisecond)
	h, _ := newAssistantHarness(t)
	h.mgr.setAssistantMaxRunning(1)
	a := createStudioAgent(t, h, "Assistant", "", "ready")
	router := ensureRouter(t, h, a.ID)
	h.session(router).SetPolicy(ModeAuto, 0)

	studioAsk(t, h, router, "跑一个前台慢命令")
	var slow workStatus
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		_, items, err := h.mgr.assistantStatus(a.ID, nil)
		if err != nil {
			t.Fatal(err)
		}
		if len(items) == 1 && h.session(items[0].WorkerSessionID).Active() && items[0].occupies {
			slow = items[0]
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if slow.ID == "" {
		t.Fatal("the slow worker never held its slot")
	}
	backend := &assistantWorkBackend{m: h.mgr, owner: nil, agentID: a.ID, router: router}
	out, err := backend.Work(context.Background(), tools.WorkItemRequest{Action: "start", Title: "后来的小事", Brief: tools.WorkBrief{Objective: "写 notes/small.md"}})
	if err != nil || !strings.Contains(out, "Queued") {
		t.Fatalf("second item while the slot is held: %q %v", out, err)
	}
	// Once the command has run past assistantLongTool the slot frees; the
	// queue watcher starts the small item, which finishes while the slow
	// command is still running.
	got := waitAssistant(t, h, a.ID, func(items []workStatus) bool {
		for _, it := range items {
			if it.Title == "后来的小事" {
				return it.LastReport != nil
			}
		}
		return false
	})
	if !h.session(slow.WorkerSessionID).Active() {
		t.Fatal("the small item only started after the slow command finished")
	}
	for _, it := range got {
		if it.ID == slow.ID && (it.State != "running" || it.occupies) {
			t.Fatalf("worker waiting on a long command: state=%s occupies=%v", it.State, it.occupies)
		}
	}
}

func TestWaitingOnLongTool(t *testing.T) {
	now := time.UnixMilli(1_000_000)
	long := assistantLongTool.Milliseconds()
	if waitingOnLongTool(nil, now) {
		t.Error("no call in flight is not waiting on a command")
	}
	if !waitingOnLongTool([]PendingTool{{StartedAt: now.UnixMilli() - long}}, now) {
		t.Error("a call past the threshold should count as waiting")
	}
	if waitingOnLongTool([]PendingTool{{StartedAt: now.UnixMilli() - long}, {StartedAt: now.UnixMilli() - 10}}, now) {
		t.Error("a fresh call means the worker is still busy")
	}
	if waitingOnLongTool([]PendingTool{{}}, now) {
		t.Error("an unknown start time must not free the slot")
	}
}

func TestAssistantRouterEffortKnob(t *testing.T) {
	router := &studioAssistantRole{Role: assistantRoleRouter}
	base := config.Resolved{Model: "glm-5.3", ExtraBody: map[string]any{"tool_stream": true}}
	if got := applyStudioEffortFor(base, nil); got.ExtraBody["reasoning_effort"] != "max" {
		t.Fatalf("ordinary conversation lost the Studio rule: %+v", got.ExtraBody)
	}
	off := func(got config.Resolved) bool {
		_, effort := got.ExtraBody["reasoning_effort"]
		thinking, _ := got.ExtraBody["thinking"].(map[string]any)
		return !effort && thinking["type"] == "disabled" && got.ExtraBody["tool_stream"] == true
	}
	t.Setenv(envAssistantRouterEffort, "")
	if got := applyStudioEffortFor(base, router); !off(got) {
		t.Fatalf("router default should disable thinking: %+v", got.ExtraBody)
	}
	if _, set := base.ExtraBody["thinking"]; set {
		t.Fatal("the knob mutated the shared provider settings")
	}
	if got := applyStudioEffortFor(base, &studioAssistantRole{Role: assistantRoleWorker}); got.ExtraBody["reasoning_effort"] != "max" {
		t.Fatalf("a worker followed the router rule: %+v", got.ExtraBody)
	}
	if got := applyStudioEffortFor(config.Resolved{Model: "other-model", ExtraBody: map[string]any{"x": 1}}, router); len(got.ExtraBody) != 1 {
		t.Fatalf("an unpinned model's settings changed: %+v", got.ExtraBody)
	}
	t.Setenv(envAssistantRouterEffort, "max")
	if got := applyStudioEffortFor(base, router); got.ExtraBody["reasoning_effort"] != "max" {
		t.Fatalf("max = %+v", got.ExtraBody)
	}
	t.Setenv(envAssistantRouterEffort, "provider")
	if got := applyStudioEffortFor(base, router); len(got.ExtraBody) != 1 {
		t.Fatalf("provider = %+v", got.ExtraBody)
	}
}

func TestAssistantWorkRejectsUnknownAndClosedItems(t *testing.T) {
	h, _ := newAssistantHarness(t)
	a := createStudioAgent(t, h, "Assistant", "", "ready")
	router := ensureRouter(t, h, a.ID)
	backend := &assistantWorkBackend{m: h.mgr, owner: nil, agentID: a.ID, router: router}
	ctx := context.Background()
	if _, err := backend.Work(ctx, tools.WorkItemRequest{Action: "send", WorkID: "w9", Kind: "revision", Message: "改成表格"}); err == nil {
		t.Fatal("send to an unknown item succeeded")
	}
	h.mgr.assistant.mu.Lock()
	l, err := h.mgr.loadLedgerLocked(nil, a.ID)
	if err != nil {
		t.Fatal(err)
	}
	l.Items = append(l.Items, workItem{ID: "w1", Title: "done one", State: "done", WorkerSessionID: "x"})
	if err := h.mgr.saveLedgerLocked(nil, l); err != nil {
		t.Fatal(err)
	}
	h.mgr.assistant.mu.Unlock()
	if out, err := backend.Work(ctx, tools.WorkItemRequest{Action: "close", WorkID: "w1", Outcome: "done"}); err != nil || !strings.Contains(out, "already") {
		t.Fatalf("closing twice: %q %v", out, err)
	}
	if out, err := backend.Work(ctx, tools.WorkItemRequest{Action: "list"}); err != nil || !strings.Contains(out, "w1 [done] done one") {
		t.Fatalf("list: %q %v", out, err)
	}
}

func TestAssistantReportIsTheConversationsLastAnswer(t *testing.T) {
	r := synthesizeWorkReport("completed", "  写完了  ", []string{"notes/a.md"})
	if r.Status != "done" || r.Summary != "写完了" || !r.Synthesized || len(r.Artifacts) != 1 {
		t.Fatalf("report = %+v", r)
	}
	if r := synthesizeWorkReport("aborted", "", nil); r.Status != "blocked" || r.Summary == "" {
		t.Fatalf("aborted report = %+v", r)
	}
	// Suggested next steps survive a completed run; text alone cannot open a request.
	asks := synthesizeWorkReport("completed", "改好了文字。\n\n**需要你决定：** 用春季还是夏季的配图？\nNeeds your decision: keep the old URL?", nil)
	if asks.Status != "done" || strings.Join(asks.NextSteps, " | ") != "用春季还是夏季的配图？ | keep the old URL?" {
		t.Fatalf("asking report = %+v", asks)
	}
	if r := synthesizeWorkReport("completed", "我没有需要你决定的事，都做完了。", nil); r.Status != "done" || len(r.NextSteps) != 0 {
		t.Fatalf("a mention mid-sentence is not a question: %+v", r)
	}
	// Reply history keeps the newest ten, summaries clipped.
	var history []workReport
	for i := range 12 {
		history = appendWorkReport(history, workReport{RunID: fmt.Sprint(i), Summary: strings.Repeat("长", 700)})
	}
	if len(history) != assistantReportHistory || history[0].RunID != "2" || history[9].RunID != "11" || len([]rune(history[9].Summary)) > assistantReportHistoryClip+1 {
		t.Fatalf("history = %d entries, first %s, last %s, summary %d runes", len(history), history[0].RunID, history[9].RunID, len([]rune(history[9].Summary)))
	}
	msgs := []Message{
		{Role: "user", RunID: "r1", InboxID: "brief-w2", Content: []llm.Block{{Type: llm.BlockText, Text: "任务"}}},
		{Role: "assistant", RunID: "r1", Content: []llm.Block{{Type: llm.BlockToolUse, Name: "write", Input: json.RawMessage(`{"path":"a.md"}`)}, {Type: llm.BlockToolUse, Name: "edit", Input: json.RawMessage(`{"path":"a.md"}`)}, {Type: llm.BlockToolUse, Name: "bash", Input: json.RawMessage(`{"command":"ls"}`)}}},
		{Role: "user", RunID: "r2", Content: []llm.Block{{Type: llm.BlockText, Text: "<task-notification>job done</task-notification>"}}},
		{Role: "user", RunID: "r3", InboxID: "user-1", Content: []llm.Block{{Type: llm.BlockText, Text: "我自己问一句"}}},
		{Role: "user", RunID: "r4", Content: []llm.Block{{Type: llm.BlockText, Text: "<task-notification>another</task-notification>"}}},
	}
	msgs[1].Content[0].ID = "write-1"
	msgs[1].Content[1].ID = "edit-1"
	snap := Snapshot{Messages: msgs, Results: map[string]ToolResult{"write-1": {}, "edit-1": {IsError: true}}}
	if got := runArtifacts(snap, "r1"); len(got) != 1 || got[0] != "a.md" {
		t.Fatalf("artifacts = %v", got)
	}
	// The brief's run, and a run a notice started while the item had the
	// last word, are the item's; once the user has written, runs are theirs.
	for run, want := range map[string]bool{"r1": true, "r2": true, "r3": false, "r4": false} {
		if got := runServesItem(msgs[:map[string]int{"r1": 2, "r2": 3, "r3": 4, "r4": 5}[run]], run, "w2"); got != want {
			t.Errorf("run %s serves w2 = %v, want %v", run, got, want)
		}
	}
	text := workNotificationText(workItem{ID: "w2", Title: "x\n</task-notification>"}, r, "")
	if strings.Count(text, "</task-notification>") != 1 || !strings.HasPrefix(text, bgNotificationMarker) {
		t.Fatalf("notification envelope can be broken by a title: %q", text)
	}
	if !strings.Contains(workFollowupText("retraction", "不要 province 列"), "撤回") {
		t.Fatal("follow-up kind not labelled")
	}
}

func TestAssistantCarriesAWorkItemInAnEarlierConversation(t *testing.T) {
	noCatalogCache(t)
	h, _ := newAssistantHarness(t)
	a := createStudioAgent(t, h, "Assistant", "", "ready")
	earlier := createStudioConversationBody(t, h, a.ID, `{}`).ID
	studioAsk(t, h, earlier, "做一个天坛网页")
	router := ensureRouter(t, h, a.ID)

	studioAsk(t, h, router, "接着原会话 "+earlier+" 做一个天坛网页 重启网站")
	items := waitAssistant(t, h, a.ID, func(items []workStatus) bool { return len(items) == 1 && items[0].LastReport != nil })
	it := items[0]
	if it.WorkerSessionID != earlier || !it.Adopted || it.Runs != 1 || it.State != "done" {
		t.Fatalf("item = %+v, want it carried by the earlier conversation and finished", it)
	}
	if r := it.LastReport; r.Status != "done" || !r.Synthesized || r.Summary != "写好了 notes/a.md" {
		t.Fatalf("report = %+v, want the answer as a done report", r)
	}
	if b, _ := h.mgr.studio.binding(earlier); b.Assistant != nil {
		t.Fatalf("the earlier conversation took a role: %+v", b.Assistant)
	}
	var brief string
	for _, m := range h.session(earlier).Hub().Snapshot().Messages {
		if m.InboxID == "brief-w1" {
			brief = studioBlocksText(m.Content)
		}
	}
	if !strings.HasPrefix(brief, "重启网站") || !strings.Contains(brief, "助理转来的任务 w1") || strings.Contains(brief, "work_report") {
		t.Fatalf("brief in the earlier conversation = %q", brief)
	}
	convs, err := h.mgr.assistantConversations(nil, a.ID, router)
	if err != nil || len(convs) != 1 || convs[0].Carrying || convs[0].WorkID != "w1" || convs[0].WorkState != "done" {
		t.Fatalf("catalog = %+v (%v)", convs, err)
	}

	// The user's own run there is not the item's work.
	runID := it.LastReport.RunID
	studioAsk(t, h, earlier, "我自己再问一句")
	time.Sleep(100 * time.Millisecond)
	if after := assistantItems(t, h, a.ID)[0]; after.Runs != 1 || after.LastReport.RunID != runID {
		t.Fatalf("a run the user started was reported as the item's: %+v", after)
	}

	b := &assistantWorkBackend{m: h.mgr, agentID: a.ID, router: router}
	start := func(sid, title string) error {
		_, err := b.Work(context.Background(), tools.WorkItemRequest{Action: "start", Title: "再来", Brief: tools.WorkBrief{Objective: "x"}, SessionID: sid, SessionTitle: title})
		return err
	}
	// The user wrote there last, but their run is over, so the conversation
	// went back to the assistant (assistant_handback.go): the follow-up goes
	// straight in and reopens the finished item in the same conversation. Its
	// answer mentions an optional follow-up, and the completed item closes normally.
	if out, err := b.Work(context.Background(), tools.WorkItemRequest{Action: "send", WorkID: "w1", Kind: "addition", Message: "首页配图等我决定"}); err != nil || !strings.Contains(out, "Forwarded") {
		t.Fatalf("follow-up after the user's own run: %q %v", out, err)
	}
	items = waitAssistant(t, h, a.ID, func(items []workStatus) bool {
		return len(items) == 1 && items[0].Runs == 2 && items[0].State == "done"
	})
	if it := items[0]; it.LastReport.Status != "done" || it.PendingGates != 0 || len(it.Reports) != 2 || len(it.LastReport.NextSteps) != 1 || it.LastReport.NextSteps[0] != "首页用春季还是夏季的配图？" {
		t.Fatalf("a follow-up that asks the user: %+v %+v", it, it.LastReport)
	}
	if _, err := b.adoptable(earlier, "「做一个天坛网页」"); err != nil {
		t.Fatalf("a suggested next step kept the previous hand-off open: %v", err)
	}
	// An id from the wrong row is refused before anything is sent.
	if err := start(earlier, "写一条 SQL"); err == nil || !strings.Contains(err.Error(), `is "做一个天坛网页"`) || !strings.Contains(err.Error(), `not "写一条 SQL"; check the row`) || !strings.Contains(err.Error(), "Nothing was started") {
		t.Fatalf("a mismatched title: %v", err)
	}
	other := createStudioConversationBody(t, h, a.ID, `{}`).ID
	studioAsk(t, h, other, "看下 MCP 工具")
	if err := start(earlier, "看下 MCP 工具"); err == nil || !strings.Contains(err.Error(), "the conversation with that title is "+other) {
		t.Fatalf("the hint should name the conversation the title belongs to: %v", err)
	}
	if err := start(router, "x"); err == nil || !strings.Contains(err.Error(), "current conversation") {
		t.Fatalf("the Router adopted itself: %v", err)
	}
	if _, err := b.Work(context.Background(), tools.WorkItemRequest{Action: "start", Title: "新事", Brief: tools.WorkBrief{Objective: "写 notes/a.md"}}); err != nil {
		t.Fatal(err)
	}
	// The conversation opened for w2 is like any other: w2 finishes when its
	// run completes, and new work can run there right away.
	items = waitAssistant(t, h, a.ID, func(items []workStatus) bool {
		return len(items) == 2 && items[0].LastReport != nil && items[0].State == "done"
	})
	if err := start(items[0].WorkerSessionID, "新事"); err != nil {
		t.Fatalf("new work in the conversation a finished item used: %v", err)
	}
}

// Optional requests remain answerable in either view after the foreground
// run ends and after reconnect. Their IDs do not count as blocking gates.
func TestAssistantOptionalQuestionsUseTheOriginalSessionRequest(t *testing.T) {
	h, _ := newAssistantHarness(t)
	a := createStudioAgent(t, h, "Assistant", "", "ready")
	router := ensureRouter(t, h, a.ID)
	backend := assistantWorkBackend{m: h.mgr, agentID: a.ID, router: router}
	if _, err := backend.Work(t.Context(), tools.WorkItemRequest{Action: "start", Title: "写笔记", Brief: tools.WorkBrief{Objective: "写 notes/a.md 并附可选偏好"}}); err != nil {
		t.Fatal(err)
	}
	items := waitAssistant(t, h, a.ID, func(items []workStatus) bool {
		return len(items) == 1 && items[0].State == "done" && len(items[0].Questions) == 1
	})
	it := ledgerItem(t, h, a.ID, items[0].ID)
	s := h.session(it.WorkerSessionID)
	our := items[0].Questions[0]
	if !slices.Equal(it.OptionalRequestIDs, []string{our.RequestID}) {
		t.Fatalf("lost original optional request: %+v", it)
	}
	if _, err := s.userInput.AskAsync(t.Context(), tools.UserInputRequest{RunID: "unrelated-user-turn", CallID: "different-question", Questions: userInputQuestionsFixture()}); err != nil {
		t.Fatal(err)
	}
	cold := &Manager{cfg: h.mgr.cfg}
	for _, mgr := range []*Manager{h.mgr, cold} {
		st := mgr.workStatusOf(it)
		if st.State != "done" || st.PendingGates != 0 || len(st.Questions) != 1 || st.Questions[0].RequestID != our.RequestID || !st.Questions[0].Async || st.Questions[0].Revision != our.Revision || st.occupies {
			t.Fatalf("optional request projection = %+v", st)
		}
	}
	open := it
	open.State = "open"
	if st := h.mgr.workStatus(open, false); st.State != "idle" || st.PendingGates != 0 || st.occupies || len(st.Questions) != 1 {
		t.Fatalf("optional input counted as blocking = %+v", st)
	}
	if _, ok := h.mgr.workAttention(open); ok {
		t.Fatal("optional question raised an alert")
	}
	if _, err := s.userInput.Cancel(our.RequestID, our.Revision); err != nil {
		t.Fatal(err)
	}
	for _, mgr := range []*Manager{h.mgr, cold} {
		if got := mgr.workStatusOf(it).Questions; len(got) != 0 {
			t.Fatalf("settled question still displayed: %+v", got)
		}
	}
}

// A background child's real gate can arrive after the parent has returned.
func TestAssistantWaitingGateOutlivesForegroundRun(t *testing.T) {
	h, _ := newAssistantHarness(t)
	a := createStudioAgent(t, h, "Assistant", "", "ready")
	sid := createStudioConversationBody(t, h, a.ID, "{}").ID
	s := h.session(sid)
	s.Hub().Publish(Event{Type: EvSubagentStart, TaskID: "bg1"})
	s.Hub().Publish(Event{Type: EvGateRequest, GateID: "gate1", CallID: "child-call", Origin: "bg1"})
	s.Hub().Publish(Event{Type: EvRunEnd, EndReason: "completed"})
	it := workItem{ID: "w1", State: "open", WorkerSessionID: sid}
	if !backgroundWorkRunning(s.Hub().Snapshot()) {
		t.Fatal("closing a hand-off while its child is running")
	}
	if at, ok := h.mgr.workAttention(it); !ok || !slices.Equal(at.GateIDs, []string{"gate1"}) {
		t.Fatalf("child gate: %+v", at)
	}
	check := func(want bool) {
		t.Helper()
		resp := h.do(http.MethodGet, "/api/sessions/activity", "")
		var act struct{ Busy, Waiting []string }
		err := json.NewDecoder(resp.Body).Decode(&act)
		resp.Body.Close()
		if err != nil || slices.Contains(act.Busy, sid) || slices.Contains(act.Waiting, sid) != want {
			t.Fatalf("activity %+v, %v", act, err)
		}
	}
	check(true)
	s.Hub().Publish(Event{Type: EvGateResolved, GateID: "gate1"})
	if _, ok := h.mgr.workAttention(it); ok {
		t.Fatal("answered child gate remained open")
	}
	check(false)
}

func TestAssistantConversationDriver(t *testing.T) {
	said := func(id, inbox, text string) Message {
		return Message{ID: id, Role: "user", InboxID: inbox, Content: []llm.Block{{Type: llm.BlockText, Text: text}}}
	}
	answer := Message{ID: "a", Role: "assistant", Content: []llm.Block{{Type: llm.BlockText, Text: "好"}}}
	brief, mine := said("m1", "brief-w2", "任务"), said("m2", "inbox-1", "我来改")
	for _, c := range []struct {
		name, back, want string
		msgs             []Message
	}{
		{"the brief alone", "", "assistant", []Message{brief, answer}},
		{"the user wrote after it", "", "user", []Message{brief, answer, mine}},
		{"a follow-up after the user", "", "assistant", []Message{brief, mine, said("m3", "followup-w2-1", "补充")}},
		{"handed back after the user wrote", "m2", "assistant", []Message{brief, mine}},
		{"wrote again after handing back", "m2", "user", []Message{brief, mine, said("m4", "inbox-2", "再改一下")}},
		{"host notices are nobody's", "", "assistant", []Message{brief, said("m5", "", "<task-notification>job done</task-notification>")}},
	} {
		if got := conversationDriver(c.msgs, "w2", c.back); got != c.want {
			t.Errorf("%s: driver = %s, want %s", c.name, got, c.want)
		}
	}
	if got := lastSaidID([]Message{brief, mine, answer, said("m6", "", "<task-notification>x</task-notification>")}); got != "m2" {
		t.Errorf("last said = %q, want m2", got)
	}
}

// Step three of docs/assistant-mode-p0.md: once the user writes in a work
// item's conversation, the Router's follow-ups wait there for them; they
// deliver or discard each one, or hand the conversation back.
// A follow-up waits while the user's own work in the item's conversation goes
// on, and goes in by itself once that work is done: the conversation goes back
// to the assistant when the user's run there completes (assistant_handback.go).
// While it waits, the user can deliver or discard it, or hand back by hand; a
// run the user stopped leaves the conversation with them.
func TestAssistantFollowupWaitsWhileTheUserFollowsTheConversation(t *testing.T) {
	h, _ := newAssistantHarness(t)
	a := createStudioAgent(t, h, "Assistant", "", "ready")
	router := ensureRouter(t, h, a.ID)
	studioAsk(t, h, router, "帮我写 notes/a.md")
	items := waitAssistant(t, h, a.ID, func(items []workStatus) bool { return len(items) == 1 && items[0].State == "done" })
	worker := items[0].WorkerSessionID
	b := &assistantWorkBackend{m: h.mgr, agentID: a.ID, router: router}
	send := func(message string) string {
		t.Helper()
		out, err := b.Work(context.Background(), tools.WorkItemRequest{Action: "send", WorkID: "w1", Kind: "addition", Message: message})
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	delivered := func() []string {
		var out []string
		for _, m := range h.session(worker).Hub().Snapshot().Messages {
			if strings.HasPrefix(m.InboxID, "followup-w1-") {
				out = append(out, m.InboxID)
			}
		}
		return out
	}
	// The user's own message there, whose bash call waits on an approval
	// (Approve for Me): their run goes on until it is answered.
	userRunWaits := func() string {
		t.Helper()
		h.post("/api/sessions/"+worker+"/messages", `{"prompt":"要审批：运行 echo approved"}`, http.StatusAccepted)
		deadline := time.Now().Add(10 * time.Second)
		for time.Now().Before(deadline) {
			if gates := h.session(worker).Hub().Work().Live.PendingGates; len(gates) > 0 {
				return gates[0].GateID
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatal("the user's run did not reach its approval")
		return ""
	}

	// While the user's run goes on, a follow-up waits instead of cutting in.
	gate := userRunWaits()
	if out := send("顺便加个标题"); !strings.Contains(out, "waits there and goes in by itself") {
		t.Fatalf("send while the user's run goes on = %q", out)
	}
	it := assistantItems(t, h, a.ID)[0]
	if it.State != "done" || it.Driver != "user" || len(it.Queued) != 1 || it.Queued[0].ID != "q1" || it.Queued[0].Message != "顺便加个标题" || len(delivered()) != 0 {
		t.Fatalf("a follow-up while the user's run goes on: %+v", it)
	}
	if board := h.mgr.assistantBoard(nil, a.ID); !strings.Contains(board, "1 of your follow-ups wait in its conversation until the user's work there is done") {
		t.Errorf("board = %q", board)
	}
	// Discarded while it waits: nothing reaches the conversation.
	send("再加个目录")
	if err := h.mgr.assistantFollowupAction(nil, a.ID, "w1", "discard", "q2"); err != nil {
		t.Fatal(err)
	}
	if err := h.mgr.assistantFollowupAction(nil, a.ID, "w1", "discard", "q2"); !errors.Is(err, errFollowupGone) {
		t.Fatalf("discarding twice: %v", err)
	}

	// The approval goes through and the user's run completes: the
	// conversation goes back by itself, and the follow-up goes in as the
	// assistant's, reopening the item for a run of its own.
	h.post("/api/sessions/"+worker+"/control", fmt.Sprintf(`{"action":"gate_decide","gate_id":%q,"allow":true}`, gate), http.StatusOK)
	items = waitAssistant(t, h, a.ID, func(items []workStatus) bool {
		return items[0].Runs == 2 && items[0].State == "done" && len(items[0].Queued) == 0
	})
	if !slices.Equal(delivered(), []string{"followup-w1-1"}) {
		t.Fatalf("after the user's run: %v", delivered())
	}
	// From then on the assistant's follow-ups go straight in.
	routerQuiet(t, h, router)
	if out := send("再确认一下"); !strings.Contains(out, "Forwarded") {
		t.Fatalf("send after the conversation went back = %q", out)
	}
	waitAssistant(t, h, a.ID, func(items []workStatus) bool { return items[0].Runs == 3 && items[0].State == "done" })

	// A run the user stops leaves the conversation with them: the follow-up
	// waits, and they deliver it, or hand the conversation back, by hand.
	userRunWaits()
	h.post("/api/sessions/"+worker+"/control", `{"action":"cancel"}`, http.StatusOK)
	deadline := time.Now().Add(10 * time.Second)
	for h.session(worker).inFlight() && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if out := send("最后检查一遍"); !strings.Contains(out, "waits there") {
		t.Fatalf("send after the user stopped their run = %q", out)
	}
	if err := h.mgr.assistantFollowupAction(nil, a.ID, "w1", "deliver", "q3"); err != nil {
		t.Fatal(err)
	}
	items = waitAssistant(t, h, a.ID, func(items []workStatus) bool { return items[0].Runs == 4 && items[0].State == "done" })
	if it := items[0]; len(it.Queued) != 0 || len(delivered()) != 3 {
		t.Fatalf("after delivering: %+v %v", it, delivered())
	}
	userRunWaits()
	h.post("/api/sessions/"+worker+"/control", `{"action":"cancel"}`, http.StatusOK)
	for h.session(worker).inFlight() && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	send("还有一处")
	h.post("/api/apps/"+a.ID+"/assistant/work/w1", `{"action":"hand_back"}`, http.StatusOK)
	items = waitAssistant(t, h, a.ID, func(items []workStatus) bool { return items[0].Runs == 5 && items[0].State == "done" })
	if it := items[0]; len(it.Queued) != 0 || len(delivered()) != 4 {
		t.Fatalf("after handing back: %+v %v", it, delivered())
	}

	h.post("/api/apps/"+a.ID+"/assistant/work/w9", `{"action":"hand_back"}`, http.StatusNotFound)
	h.post("/api/apps/"+a.ID+"/assistant/work/w1", `{"action":"deliver","id":"x"}`, http.StatusBadRequest)
	h.post("/api/apps/"+a.ID+"/assistant/work/w1", `{"action":"deliver","id":"q7"}`, http.StatusConflict)
	h.post("/api/apps/"+a.ID+"/assistant/work/w1", `{"action":"auto_hand_back","id":"q1"}`, http.StatusBadRequest)
}

// "Three more rounds without asking", said in the assistant conversation, is
// not a standing choice: it lapses by itself, and it is neither remembered nor
// synced to the Agent's other conversations (ChoosePolicy). A conversation the
// assistant opens during those rounds was still handed the mode by its name
// alone, and started in an auto mode with no limit that outlived them.
func TestAssistantWorkerDoesNotTakeALimitedAutoAsAStandingOne(t *testing.T) {
	h, _ := newAssistantHarness(t)
	a := createStudioAgent(t, h, "Assistant", "be helpful", "ready")
	router := ensureRouter(t, h, a.ID)
	h.session(router).SetPolicy(ModeAuto, 3)

	// The mode of the conversation behind a work item, once it has reported.
	modeOf := func(id string) string {
		t.Helper()
		items := waitAssistant(t, h, a.ID, func(items []workStatus) bool {
			return slices.ContainsFunc(items, func(it workStatus) bool { return it.ID == id && it.LastReport != nil })
		})
		for _, it := range items {
			if it.ID == id {
				return policyModeOf(h, it.WorkerSessionID)
			}
		}
		return ""
	}

	studioAsk(t, h, router, "帮我写 notes/a.md")
	if got := modeOf("w1"); got != string(ModeStandard) {
		t.Errorf("the work item's conversation is in %q; the assistant had three rounds of auto, and the Agent's default is standard", got)
	}

	// A standing auto is still handed on, as before.
	h.session(router).SetPolicy(ModeAuto, 0)
	studioAsk(t, h, router, "帮我写 notes/a.md")
	if got := modeOf("w2"); got != string(ModeAuto) {
		t.Errorf("a conversation opened under a standing auto is in %q", got)
	}
}
