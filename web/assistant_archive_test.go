package web

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/yosukeno/pogo/tools"
)

func seedLedger(t *testing.T, h *harness, agentID string, items ...workItem) {
	t.Helper()
	h.mgr.assistant.mu.Lock()
	defer h.mgr.assistant.mu.Unlock()
	l, err := h.mgr.loadLedgerLocked(nil, agentID)
	if err != nil {
		t.Fatal(err)
	}
	l.Items = append(l.Items, items...)
	for _, it := range items {
		l.NextSeq = max(l.NextSeq, workSeq(it.ID)+1)
	}
	if err := h.mgr.saveLedgerLocked(nil, l); err != nil {
		t.Fatal(err)
	}
}

func loadLedger(t *testing.T, h *harness, agentID string) *assistantLedger {
	t.Helper()
	h.mgr.assistant.mu.Lock()
	defer h.mgr.assistant.mu.Unlock()
	l, err := h.mgr.loadLedgerLocked(nil, agentID)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func agoStamp(d time.Duration) string { return time.Now().Add(-d).UTC().Format(time.RFC3339Nano) }

func finishedItem(id string, touched time.Duration) workItem {
	at := agoStamp(touched)
	return workItem{ID: id, Title: "事项 " + id, WorkerSessionID: "s-" + id, State: "done", Outcome: "done", CreatedAt: at, UpdatedAt: at, ClosedAt: at,
		LastReport: &workReport{Status: "done", Summary: "做完了 " + id, At: at}, Reports: []workReport{{Status: "done", Summary: "做完了 " + id, At: at}}}
}

func TestArchivablePicksLongFinishedItemsBeyondTheRecentOnes(t *testing.T) {
	now := time.Now()
	var items []workItem
	for i := 1; i <= assistantKeepClosed; i++ {
		items = append(items, finishedItem(fmt.Sprintf("w%d", i), 72*time.Hour))
	}
	if got := archivable(items, now); got != nil {
		t.Fatalf("no more finished items than are kept, none archived: %v", got)
	}
	// Older than the rest, so these are beyond the kept ones.
	old := finishedItem("w100", 96*time.Hour)
	queued := finishedItem("w101", 96*time.Hour)
	queued.Queued = []queuedFollowup{{ID: "q1", Kind: "addition", Message: "再加一段"}}
	notice := finishedItem("w102", 96*time.Hour)
	notice.NoticePending = "work-w102-r1"
	unreadable := finishedItem("w103", 96*time.Hour)
	unreadable.UpdatedAt = "yesterday"
	open := finishedItem("w104", 96*time.Hour)
	open.State = "open"
	dropped := finishedItem("w105", 97*time.Hour)
	dropped.State = "dropped"
	got := archivable(append(items, old, queued, notice, unreadable, open, dropped), now)
	if len(got) != 2 || !got["w100"] || !got["w105"] {
		t.Fatalf("archivable = %v, want w100 and w105", got)
	}
	// Recent ones stay however many there are.
	var recent []workItem
	for i := 1; i <= assistantKeepClosed+10; i++ {
		recent = append(recent, finishedItem(fmt.Sprintf("w%d", i), time.Hour))
	}
	if got := archivable(recent, now); got != nil {
		t.Fatalf("items finished an hour ago were archived: %v", got)
	}
}

func TestAssistantArchiveKeepsTheLedgerToTheWorkInFlight(t *testing.T) {
	h, _ := newAssistantHarness(t)
	a := createStudioAgent(t, h, "Assistant", "", "ready")
	router := ensureRouter(t, h, a.ID)

	var seeded []workItem
	for i := 1; i <= 40; i++ {
		seeded = append(seeded, finishedItem(fmt.Sprintf("w%d", i), time.Duration(200-i)*time.Hour))
	}
	seeded[2].State, seeded[2].Outcome = "dropped", "dropped" // w3
	seeded = append(seeded, workItem{ID: "w41", Title: "还在做", WorkerSessionID: "s-w41", State: "open", CreatedAt: agoStamp(time.Hour), UpdatedAt: agoStamp(time.Hour)})
	seedLedger(t, h, a.ID, seeded...)

	l := loadLedger(t, h, a.ID)
	// 40 finished: the 30 most recent stay, w1..w10 leave.
	if len(l.Items) != 31 || l.Items[0].ID != "w11" || l.Archived != 10 {
		t.Fatalf("ledger after save: %d items, first %s, archived %d", len(l.Items), l.Items[0].ID, l.Archived)
	}
	if want := unixMilliOf(seeded[9].UpdatedAt); l.ArchivedThrough != want {
		t.Fatalf("archived through %d, want %d (w10)", l.ArchivedThrough, want)
	}
	p, _ := h.mgr.assistantLedgerPath(nil, a.ID)
	raw, err := os.ReadFile(archivePath(p))
	if err != nil || strings.Count(string(raw), "\n") != 10 {
		t.Fatalf("archive file: %v\n%s", err, raw)
	}

	// The status lists the ledger and says what the archive holds.
	resp := h.do(http.MethodGet, "/api/apps/"+a.ID+"/assistant", "")
	var status struct {
		Items   []workStatus         `json:"work_items"`
		Archive assistantArchiveInfo `json:"archive"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&status); err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if len(status.Items) != 31 || status.Archive.Count != 10 || status.Archive.Through != l.ArchivedThrough {
		t.Fatalf("status: %d items, archive %+v", len(status.Items), status.Archive)
	}

	archive := func(query string, code int) ([]workStatus, bool) {
		t.Helper()
		resp := h.do(http.MethodGet, "/api/apps/"+a.ID+"/assistant/archive"+query, "")
		defer resp.Body.Close()
		if resp.StatusCode != code {
			body, _ := io.ReadAll(resp.Body)
			t.Fatalf("archive%s: %d %s", query, resp.StatusCode, body)
		}
		var out struct {
			Items []workStatus `json:"work_items"`
			More  bool         `json:"more"`
		}
		_ = json.NewDecoder(resp.Body).Decode(&out)
		return out.Items, out.More
	}
	all, more := archive("", http.StatusOK)
	if len(all) != 10 || more || all[0].ID != "w10" || all[9].ID != "w1" || all[0].State != "done" || all[7].State != "dropped" || len(all[0].Reports) != 1 {
		t.Fatalf("archive, newest first: %+v (more %v)", all, more)
	}
	byID, _ := archive("?ids=w2,w7,w40", http.StatusOK)
	if len(byID) != 2 || byID[0].ID != "w7" || byID[1].ID != "w2" {
		t.Fatalf("archive by id: %+v", byID)
	}
	since, until := unixMilliOf(seeded[3].UpdatedAt), unixMilliOf(seeded[6].UpdatedAt) // w4 .. w6
	window, _ := archive(fmt.Sprintf("?since=%d&until=%d", since, until), http.StatusOK)
	if len(window) != 3 || window[0].ID != "w6" || window[2].ID != "w4" {
		t.Fatalf("archive window: %+v", window)
	}
	archive("?ids=w1,x", http.StatusBadRequest)
	archive("?since=soon", http.StatusBadRequest)

	// The Router reads, closes and follows up on archived items by id.
	backend := &assistantWorkBackend{m: h.mgr, owner: nil, agentID: a.ID, router: router}
	ctx := context.Background()
	list, err := backend.Work(ctx, tools.WorkItemRequest{Action: "list"})
	if err != nil || !strings.Contains(list, "10 older finished items are archived") || strings.Contains(list, "w2 ") {
		t.Fatalf("list: %q %v", list, err)
	}
	read, err := backend.Work(ctx, tools.WorkItemRequest{Action: "read", WorkID: "w2"})
	if err != nil || !strings.Contains(read, "Work item w2: 事项 w2") || !strings.Contains(read, "做完了 w2") {
		t.Fatalf("read archived: %q %v", read, err)
	}
	if out, err := backend.Work(ctx, tools.WorkItemRequest{Action: "close", WorkID: "w2", Outcome: "done"}); err != nil || out != "w2 was already done." {
		t.Fatalf("close archived: %q %v", out, err)
	}
	if _, err := backend.Work(ctx, tools.WorkItemRequest{Action: "send", WorkID: "w3", Kind: "addition", Message: "还是做吧"}); err == nil || !strings.Contains(err.Error(), "dropped") {
		t.Fatalf("follow-up on an archived dropped item: %v", err)
	}
	if loadLedger(t, h, a.ID).item("w3") != nil {
		t.Fatal("a dropped item came back to the ledger")
	}
	// A follow-up brings a finished item back; the ledger holds it from then
	// on, and the next save does not archive it again at once.
	it, err := backend.openItem("w2", true)
	if err != nil || it.State != "done" || unixMilliOf(it.UpdatedAt) < time.Now().Add(-time.Minute).UnixMilli() {
		t.Fatalf("restored: %+v %v", it, err)
	}
	seedLedger(t, h, a.ID) // any later save
	l = loadLedger(t, h, a.ID)
	// w2 is now the most recently touched finished item, so w11 is the one
	// beyond the 30 kept.
	if l.item("w2") == nil || l.item("w11") != nil || l.Archived != 10 {
		t.Fatalf("after restore: w2 in ledger %v, w11 in ledger %v, archived %d", l.item("w2") != nil, l.item("w11") != nil, l.Archived)
	}
	if byID, _ := archive("?ids=w2", http.StatusOK); len(byID) != 0 {
		t.Fatalf("the archive still lists a restored item: %+v", byID)
	}
}

// A record cut short by a failed write costs only itself: the next append
// starts on a line of its own.
func TestAssistantArchiveSurvivesATornRecord(t *testing.T) {
	path := t.TempDir() + "/a.archive.jsonl"
	line := func(id string) []byte {
		raw, _ := json.Marshal(archivedRecord{ArchivedAt: assistantNow(), Item: finishedItem(id, 48*time.Hour)})
		return append(raw, '\n')
	}
	if err := appendArchive(path, line("w1")); err != nil {
		t.Fatal(err)
	}
	torn := line("w2")
	f, _ := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
	_, _ = f.Write(torn[:len(torn)/2])
	f.Close()
	if err := appendArchive(path, append(line("w3"), line("w1")...)); err != nil {
		t.Fatal(err)
	}
	items, err := readArchive(path)
	if err != nil || len(items) != 2 || items[0].ID != "w1" || items[1].ID != "w3" {
		t.Fatalf("read back: %+v %v", items, err)
	}
	if items, err := readArchive(t.TempDir() + "/missing.jsonl"); err != nil || items != nil {
		t.Fatalf("a missing archive is an empty one: %v %v", items, err)
	}
}

// What waits on the user, across their Agents: approvals and questions in
// the conversations the assistant handed work to, and reports that need them.
func TestAssistantAttentionListsWhatWaitsOnTheUser(t *testing.T) {
	h, _ := newAssistantHarness(t)
	a := createStudioAgent(t, h, "Assistant", "", "ready")
	other := createStudioAgent(t, h, "资料助手", "", "ready")
	router := ensureRouter(t, h, a.ID)

	attention := func() []attentionItem {
		t.Helper()
		resp := h.do(http.MethodGet, "/api/assistant/attention", "")
		defer resp.Body.Close()
		var out struct {
			Items []attentionItem `json:"items"`
		}
		if resp.StatusCode != http.StatusOK || json.NewDecoder(resp.Body).Decode(&out) != nil || out.Items == nil {
			t.Fatalf("attention: %d", resp.StatusCode)
		}
		return out.Items
	}
	if got := attention(); len(got) != 0 {
		t.Fatalf("nothing waits yet: %+v", got)
	}

	studioAsk(t, h, router, "帮我跑一条要审批的命令")
	studioAsk(t, h, router, "写之前先问我格式")
	waitAssistant(t, h, a.ID, func(items []workStatus) bool {
		gates, questions := 0, 0
		for _, it := range items {
			gates, questions = gates+len(it.Gates), questions+len(it.Questions)
		}
		return gates == 1 && questions == 1
	})
	needs := workItem{ID: "w7", Title: "换配图", WorkerSessionID: "s-w7", State: "open", Runs: 1, CreatedAt: agoStamp(time.Hour), UpdatedAt: agoStamp(time.Hour),
		LastReport: &workReport{RunID: "r9", Status: "needs_user", EndReason: "completed", Synthesized: true, Summary: "文字改好了。\n需要你决定：首页用春季还是夏季的配图？", At: agoStamp(time.Minute)}}
	done := finishedItem("w8", time.Hour)
	running := workItem{ID: "w9", Title: "整理", WorkerSessionID: "s-w9", State: "open", CreatedAt: agoStamp(time.Hour), UpdatedAt: agoStamp(time.Hour),
		LastReport: &workReport{Status: "done", Summary: "上一轮做完了", At: agoStamp(time.Hour)}}
	seedLedger(t, h, other.ID, needs, done, running)

	got := attention()
	if len(got) != 2 {
		t.Fatalf("attention = %+v", got)
	}
	by := map[string]attentionItem{}
	for _, it := range got {
		by[it.AgentID+"/"+it.Reason] = it
	}
	approval, question := by[a.ID+"/approval"], by[a.ID+"/question"]
	if approval.AgentName != "Assistant" || len(approval.GateIDs) != 1 || approval.SessionID == "" || approval.WorkID == "" {
		t.Fatalf("approval = %+v", approval)
	}
	if len(question.QuestionIDs) != 1 || question.Detail == "" {
		t.Fatalf("question = %+v", question)
	}
	legacy := ledgerItem(t, h, other.ID, "w7")
	if legacy.State != "done" || legacy.LastReport.Summary != needs.LastReport.Summary || len(legacy.LastReport.NextSteps) != 1 || legacy.LastReport.NextSteps[0] != "首页用春季还是夏季的配图？" {
		t.Fatalf("legacy report: %+v", legacy)
	}
	if unixMilliOf(got[0].Since) < unixMilliOf(got[1].Since) {
		t.Fatalf("not newest first: %+v", got)
	}

	// An Agent that is no longer ready takes its items with it.
	h.mgr.studio.mu.Lock()
	gone := h.mgr.studio.data.Agents[other.ID]
	gone.Status = "draft"
	h.mgr.studio.data.Agents[other.ID] = gone
	h.mgr.studio.mu.Unlock()
	if got := attention(); len(got) != 2 {
		t.Fatalf("after the Agent left: %+v", got)
	}
}
