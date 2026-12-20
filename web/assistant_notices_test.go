package web

import (
	"strings"
	"testing"
	"time"
)

// routerQuiet waits, for an assistant conversation, until nothing is about to
// wake it: no conversation of its work items runs (one waiting on the user's
// answer is not about to end), no notice waits to be sent, and it runs
// nothing itself. Every completed run notifies it, so a
// test that asks again right after a hand-off would otherwise meet the run
// that notice starts (a 409 for a direct message; the composer queues).
func routerQuiet(t *testing.T, h *harness, sid string) {
	t.Helper()
	s := h.session(sid)
	if !s.router() {
		return
	}
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		quiet := !s.inFlight()
		h.mgr.assistant.mu.Lock()
		l, err := h.mgr.loadLedgerLocked(s.owner, s.studioID)
		h.mgr.assistant.mu.Unlock()
		if err == nil {
			for _, it := range l.Items {
				if it.NoticePending != "" {
					quiet = false
				}
				// A conversation waiting on the user's answer is not about to end.
				if it.State == "open" && h.mgr.workStatusOf(it).State == "running" {
					quiet = false
				}
			}
		}
		if quiet {
			time.Sleep(30 * time.Millisecond)
			if !s.inFlight() {
				return
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("assistant conversation %s did not settle", sid)
}

// seedNotice records a finished item with a notice waiting, the way a
// completed run leaves it.
func seedNotice(t *testing.T, h *harness, agentID, workID, title string) {
	t.Helper()
	h.mgr.assistant.mu.Lock()
	defer h.mgr.assistant.mu.Unlock()
	l, err := h.mgr.loadLedgerLocked(nil, agentID)
	if err != nil {
		t.Fatal(err)
	}
	now := assistantNow()
	report := &workReport{Status: "done", Summary: title + "写好了", EndReason: "completed", Synthesized: true, At: now}
	l.Items = append(l.Items, workItem{ID: workID, Title: title, State: "done", Outcome: "done", WorkerSessionID: "worker-" + workID,
		CreatedAt: now, UpdatedAt: now, ClosedAt: now, Runs: 1, LastReport: report, Reports: []workReport{*report},
		NoticePending: "work-" + workID + "-r1", NoticeAt: time.Now().UnixMilli()})
	if err := h.mgr.saveLedgerLocked(nil, l); err != nil {
		t.Fatal(err)
	}
}

// While the assistant is busy, notices wait instead of queueing runs of their
// own in front of the user's messages; once it is free they arrive as one
// message, and each item's notice is cleared.
func TestNoticesWaitForABusyAssistantAndArriveAsOne(t *testing.T) {
	h, log := newAssistantHarness(t)
	a := createStudioAgent(t, h, "Assistant", "", "ready")
	router := ensureRouter(t, h, a.ID)
	rs := h.session(router)
	seedNotice(t, h, a.ID, "w1", "周报")
	seedNotice(t, h, a.ID, "w2", "月报")

	rs.mu.Lock()
	rs.inboxStarting = "user-message" // the user's message is starting
	rs.mu.Unlock()
	h.mgr.assistantDeliverNotices(nil, a.ID, false)
	if ledgerItem(t, h, a.ID, "w1").NoticePending == "" || ledgerItem(t, h, a.ID, "w2").NoticePending == "" {
		t.Fatal("a notice went out while the assistant was busy")
	}
	if _, seen := log.get("router"); len(seen) != 0 {
		t.Fatalf("the assistant ran: %q", seen)
	}
	rs.mu.Lock()
	rs.inboxStarting = ""
	rs.mu.Unlock()

	h.mgr.assistantDeliverNotices(nil, a.ID, false) // its run end
	deadline := time.Now().Add(5 * time.Second)
	var seen []string
	for time.Now().Before(deadline) {
		if _, seen = log.get("router"); len(seen) > 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if len(seen) != 1 || !strings.Contains(seen[0], "Work item: w1") || !strings.Contains(seen[0], "Work item: w2") ||
		strings.Count(seen[0], bgNotificationMarker) != 2 {
		t.Fatalf("the assistant saw %q, want one message with both notices", seen)
	}
	for _, id := range []string{"w1", "w2"} {
		if it := ledgerItem(t, h, a.ID, id); it.NoticePending != "" || it.NoticeAt != 0 {
			t.Fatalf("%s still pending: %+v", id, it)
		}
	}
	// A completion waits on nobody: the statistics do not count it as the
	// assistant waiting for the user's answer.
	if stats := h.mgr.assistantStatsFor(nil, a.ID, a.Name, time.Time{}); stats.Waits.RouterWoken != 0 {
		t.Fatalf("waits = %+v", stats.Waits)
	}
}

// Held notices are looked at again even when no run end of the assistant
// comes to send them.
func TestHeldNoticesAreRetried(t *testing.T) {
	old := assistantNoticeRetry
	assistantNoticeRetry = 50 * time.Millisecond
	t.Cleanup(func() { assistantNoticeRetry = old })
	h, log := newAssistantHarness(t)
	a := createStudioAgent(t, h, "Assistant", "", "ready")
	router := ensureRouter(t, h, a.ID)
	rs := h.session(router)
	seedNotice(t, h, a.ID, "w1", "周报")
	rs.mu.Lock()
	rs.compacting = true
	rs.mu.Unlock()
	h.mgr.assistantDeliverNotices(nil, a.ID, false)
	rs.mu.Lock()
	rs.compacting = false
	rs.mu.Unlock()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if _, seen := log.get("router"); len(seen) == 1 && strings.Contains(seen[0], "Work item: w1") {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	_, seen := log.get("router")
	t.Fatalf("the held notice was not sent: %q", seen)
}
