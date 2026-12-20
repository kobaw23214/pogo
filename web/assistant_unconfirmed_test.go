package web

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/yosukeno/pogo/session"
)

// A work item whose conversation stopped at a step that waited for
// confirmation when the server stopped (gate.go, endUnconfirmed) says so in
// the assistant's status, whether that conversation is in memory or not:
// nothing runs and nothing asks there, and it read as idle. Going on from
// there clears it.
func TestAWorkItemStoppedAtAnUnconfirmedStepSaysSo(t *testing.T) {
	h, _ := newAssistantHarness(t)
	a := createStudioAgent(t, h, "Assistant", "", "ready")
	router := ensureRouter(t, h, a.ID)
	studioAsk(t, h, router, "写个说明，确认格式后再定")
	items := waitAssistant(t, h, a.ID, func(items []workStatus) bool {
		return len(items) == 1 && items[0].LastReport != nil && items[0].LastReport.Status == "blocked"
	})
	routerQuiet(t, h, router)
	worker := items[0].WorkerSessionID
	if items[0].EndReason != "" {
		t.Fatalf("an item whose run only failed says %q", items[0].EndReason)
	}

	// What a server that stopped while a card waited leaves beside the
	// transcript, for a conversation not loaded since.
	h.mgr.evictAll()
	if h.mgr.loadedSession(worker) != nil {
		t.Fatal("the work's conversation is still loaded")
	}
	store, err := session.Open(h.mgr.transcriptPath(worker))
	if err != nil {
		t.Fatal(err)
	}
	if err := store.MarkWaiting([]string{"call_waiting"}); err != nil {
		t.Fatal(err)
	}
	if got := assistantItems(t, h, a.ID); len(got) != 1 || got[0].State != "idle" || got[0].EndReason != endUnconfirmed {
		t.Fatalf("not loaded: item = %+v", got)
	}
	if h.mgr.loadedSession(worker) != nil {
		t.Fatal("reading the status loaded the conversation")
	}
	// It waits on the user wherever they are: the summary every page polls
	// says so, ahead of the older report.
	if at := attentionOf(t, h, a.ID); at == nil || at.Reason != endUnconfirmed {
		t.Fatalf("attention = %+v, want the stop", at)
	}

	// Opened, the conversation's run info says it, and the item still does.
	if end := h.session(worker).Hub().Snapshot().Run.EndReason; end != endUnconfirmed {
		t.Fatalf("the conversation's run info says %q", end)
	}
	if got := assistantItems(t, h, a.ID); len(got) != 1 || got[0].EndReason != endUnconfirmed {
		t.Fatalf("loaded: item = %+v", got)
	}

	// Going on from there, as the page's "继续" does, is a new run: the stop is
	// behind it.
	studioAsk(t, h, worker, "继续")
	got := waitAssistant(t, h, a.ID, func(items []workStatus) bool {
		return len(items) == 1 && items[0].State != "running" && items[0].EndReason == ""
	})
	if session.WaitingAtConfirmation(h.mgr.transcriptPath(worker)) {
		t.Fatalf("the record of the waiting step outlived the run that went on: %+v", got)
	}
	if at := attentionOf(t, h, a.ID); at != nil && at.Reason == endUnconfirmed {
		t.Fatalf("attention still names the stop: %+v", at)
	}
}

// attentionOf is the Agent's one item in the attention summary, or nil.
func attentionOf(t *testing.T, h *harness, agentID string) *attentionItem {
	t.Helper()
	list, err := h.mgr.assistantAttention(nil)
	if err != nil {
		t.Fatal(err)
	}
	for i := range list {
		if list[i].AgentID == agentID {
			return &list[i]
		}
	}
	return nil
}

func TestUnconfirmedAttentionHasNoPendingRequestAndYieldsToALiveWorkflow(t *testing.T) {
	h, _ := newAssistantHarness(t)
	a := createStudioAgent(t, h, "Assistant", "", "ready")
	sid := createStudioConversationBody(t, h, a.ID, "{}").ID
	h.mgr.evictAll()
	store, err := session.Open(h.mgr.transcriptPath(sid))
	if err != nil {
		t.Fatal(err)
	}
	if err := store.MarkWaiting([]string{"stale-card"}); err != nil {
		t.Fatal(err)
	}
	seedLedger(t, h, a.ID, workItem{ID: "w1", State: "open", Title: "review", WorkerSessionID: sid})
	resp := h.do(http.MethodGet, "/api/assistant/attention", "")
	defer resp.Body.Close()
	var summary struct {
		Items []attentionItem `json:"items"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&summary); err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK || len(summary.Items) != 1 {
		t.Fatalf("attention returned %d: %+v", resp.StatusCode, summary.Items)
	}
	at := summary.Items[0]
	if at.AgentID != a.ID || at.WorkID != "w1" || at.SessionID != sid || at.Reason != endUnconfirmed ||
		len(at.GateIDs) != 0 || len(at.QuestionIDs) != 0 || len(at.WorkflowActions) != 0 {
		t.Fatalf("resumable item: %+v", at)
	}

	// A still-live workflow confirmation on this same item must remain
	// actionable, even when its parent conversation stopped during a turn.
	action := assistantWorkflowAction{Kind: "confirm", WorkflowID: "flow", RunID: "run", StepID: "review"}
	current := workStatus{State: "idle", EndReason: endUnconfirmed, WorkflowActions: []assistantWorkflowAction{action}}
	if at, ok := attentionForWorkStatus(current); !ok || at.Reason != "workflow" || len(at.WorkflowActions) != 1 || at.WorkflowActions[0] != action {
		t.Fatalf("live workflow decision: %+v", at)
	}
}
