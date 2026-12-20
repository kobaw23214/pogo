package web

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/yosukeno/pogo/tools"
)

// leaveWithUser makes item workID look the way a conversation the user took
// over looked before conversations went back by themselves: no hand-back
// recorded, and what the assistant held for it still waiting.
func leaveWithUser(t *testing.T, h *harness, agentID, workID string, held ...string) {
	t.Helper()
	h.mgr.assistant.mu.Lock()
	defer h.mgr.assistant.mu.Unlock()
	l, err := h.mgr.loadLedgerLocked(nil, agentID)
	if err != nil {
		t.Fatal(err)
	}
	it := l.item(workID)
	it.HandBackAfter, it.Queued = "", nil
	for _, message := range held {
		it.NextQueued++
		it.Queued = append(it.Queued, queuedFollowup{ID: fmt.Sprintf("q%d", it.NextQueued), Kind: "addition", Message: message, At: assistantNow()})
	}
	if err := h.mgr.saveLedgerLocked(nil, l); err != nil {
		t.Fatal(err)
	}
}

// handedBack waits until the conversation of item workID went back after the
// user's last message there.
func handedBack(t *testing.T, h *harness, agentID, workID, sid string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if back := ledgerItem(t, h, agentID, workID).HandBackAfter; back != "" && back == lastSaidID(h.session(sid).Hub().Snapshot().Messages) {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("the conversation of %s did not go back", workID)
}

// The user writes in a work item's conversation; when their run there
// completes, it goes back to the assistant by itself. One left with the user
// from before goes back on the next status read, and what waited goes in; the
// assistant forwarding to one goes straight in too.
func TestAConversationGoesBackWhenTheUsersWorkIsDone(t *testing.T) {
	h, _ := newAssistantHarness(t)
	a := createStudioAgent(t, h, "Assistant", "", "ready")
	router := ensureRouter(t, h, a.ID)
	studioAsk(t, h, router, "帮我写 notes/a.md")
	items := waitAssistant(t, h, a.ID, func(items []workStatus) bool { return len(items) == 1 && items[0].State == "done" })
	worker := items[0].WorkerSessionID
	routerQuiet(t, h, router)

	// The user's own run completes: the conversation goes back at its end.
	studioAsk(t, h, worker, "我自己再改一下")
	handedBack(t, h, a.ID, "w1", worker)
	if msgs := h.session(worker).Hub().Snapshot().Messages; conversationDriver(msgs, "w1", ledgerItem(t, h, a.ID, "w1").HandBackAfter) != "assistant" {
		t.Fatal("after the user's run the assistant does not follow the conversation")
	}

	// Left with the user from before, a follow-up waiting: a status read
	// hands it back and the follow-up goes in.
	leaveWithUser(t, h, a.ID, "w1", "顺便加个标题")
	items = waitAssistant(t, h, a.ID, func(items []workStatus) bool {
		return len(items[0].Queued) == 0 && items[0].Runs == 2 && items[0].State == "done"
	})
	if it := ledgerItem(t, h, a.ID, "w1"); it.HandBackAfter == "" {
		t.Fatalf("the read did not hand it back: %+v", it)
	}

	// The user writes there again; left with them from before, nothing
	// waiting: the assistant's follow-up goes straight in.
	routerQuiet(t, h, router)
	studioAsk(t, h, worker, "我再看看")
	handedBack(t, h, a.ID, "w1", worker)
	leaveWithUser(t, h, a.ID, "w1")
	if msgs := h.session(worker).Hub().Snapshot().Messages; conversationDriver(msgs, "w1", "") != "user" {
		t.Fatal("the user's message is not the last word there")
	}
	b := &assistantWorkBackend{m: h.mgr, agentID: a.ID, router: router}
	out, err := b.Work(context.Background(), tools.WorkItemRequest{Action: "send", WorkID: "w1", Kind: "addition", Message: "再确认一下"})
	if err != nil || !strings.Contains(out, "Forwarded") {
		t.Fatalf("send to a conversation whose user is done = %q %v", out, err)
	}
	waitAssistant(t, h, a.ID, func(items []workStatus) bool { return items[0].Runs == 3 && items[0].State == "done" })

	if stats := h.mgr.assistantStatsFor(nil, a.ID, a.Name, time.Time{}); stats.UserFollow.AutoHandedBack < 3 {
		t.Fatalf("statistics count %d conversations that went back", stats.UserFollow.AutoHandedBack)
	}
}
