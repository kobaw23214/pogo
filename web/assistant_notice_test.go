package web

import (
	"strings"
	"testing"
	"time"
)

func ledgerItem(t *testing.T, h *harness, agentID, workID string) workItem {
	t.Helper()
	h.mgr.assistant.mu.Lock()
	defer h.mgr.assistant.mu.Unlock()
	l, err := h.mgr.loadLedgerLocked(nil, agentID)
	if err != nil {
		t.Fatal(err)
	}
	it := l.item(workID)
	if it == nil {
		t.Fatalf("no item %s", workID)
	}
	return *it
}

// A run that needs the user records its notice to the Router with the report
// and clears it once delivered.
func TestAssistantNoticeIsClearedOnceDelivered(t *testing.T) {
	h, _ := newAssistantHarness(t)
	a := createStudioAgent(t, h, "Assistant", "", "ready")
	router := ensureRouter(t, h, a.ID)
	studioAsk(t, h, router, "写个说明，确认格式后再定")
	waitAssistant(t, h, a.ID, func(items []workStatus) bool {
		return len(items) == 1 && items[0].LastReport != nil && items[0].LastReport.Status == "blocked"
	})
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) && ledgerItem(t, h, a.ID, "w1").NoticePending != "" {
		time.Sleep(20 * time.Millisecond)
	}
	if it := ledgerItem(t, h, a.ID, "w1"); it.NoticePending != "" || it.NoticeAt != 0 {
		t.Fatalf("delivered notice still pending: %+v", it)
	}
}

// A notice the server never delivered (it stopped right after the run, or the
// delivery failed) is delivered by a later status read, once.
func TestAssistantRedeliversANoticeThatDidNotArrive(t *testing.T) {
	h, _ := newAssistantHarness(t)
	a := createStudioAgent(t, h, "Assistant", "", "ready")
	router := ensureRouter(t, h, a.ID)
	h.mgr.assistant.mu.Lock()
	l, err := h.mgr.loadLedgerLocked(nil, a.ID)
	if err == nil {
		l.Items = append(l.Items, workItem{ID: "w9", Title: "换配图", State: "open", Runs: 1, CreatedAt: assistantNow(), UpdatedAt: assistantNow(),
			LastReport:    &workReport{Status: "needs_user", Summary: "文字改好了。需要你决定：首页用春季还是夏季的配图？"},
			NoticePending: "work-w9-r1", NoticeAt: time.Now().Add(-time.Minute).UnixMilli()})
		err = h.mgr.saveLedgerLocked(nil, l)
	}
	h.mgr.assistant.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}

	resp := h.do("GET", "/api/apps/"+a.ID+"/assistant", "") // a status read, as the window polls
	resp.Body.Close()
	if it := ledgerItem(t, h, a.ID, "w9"); it.NoticePending != "" {
		t.Fatalf("still pending after a status read: %+v", it)
	}
	deadline := time.Now().Add(10 * time.Second)
	count := func() int {
		n := 0
		for _, m := range h.session(router).Hub().Snapshot().Messages {
			if m.InboxID == "work-w9-r1" && strings.Contains(wireText(m), "Work item: w9") {
				n++
			}
		}
		return n
	}
	for time.Now().Before(deadline) && count() == 0 {
		time.Sleep(20 * time.Millisecond)
	}
	if count() != 1 {
		t.Fatalf("the Router got the notice %d times", count())
	}
	h.mgr.assistantRedeliverNotices(nil, a.ID) // nothing pending: nothing again
	time.Sleep(100 * time.Millisecond)
	if count() != 1 {
		t.Fatalf("delivered again: %d", count())
	}
}

// Who follows a conversation that is not loaded comes from its transcript,
// the same answer as for the loaded one.
func TestColdDriverMatchesTheLiveOne(t *testing.T) {
	h, _ := newAssistantHarness(t)
	a := createStudioAgent(t, h, "Assistant", "", "ready")
	router := ensureRouter(t, h, a.ID)
	studioAsk(t, h, router, "帮我写 notes/a.md")
	items := waitAssistant(t, h, a.ID, func(items []workStatus) bool { return len(items) == 1 && items[0].State == "done" })
	worker := items[0].WorkerSessionID
	if got := h.mgr.coldDriver(worker, "w1", ""); got != "assistant" {
		t.Fatalf("before the user wrote: %q", got)
	}
	studioAsk(t, h, worker, "我自己再改一下")
	live := conversationDriver(h.session(worker).Hub().Snapshot().Messages, "w1", "")
	if got := h.mgr.coldDriver(worker, "w1", ""); got != "user" || got != live {
		t.Fatalf("cold driver = %q, live = %q", got, live)
	}
	if got := h.mgr.coldDriver(worker, "w1", ""); got != "user" {
		t.Fatalf("cached answer = %q", got)
	}
}
