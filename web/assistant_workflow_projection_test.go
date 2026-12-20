package web

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	af "github.com/yosukeno/pogo/agentworkflow"
	"github.com/yosukeno/pogo/identity"
	"github.com/yosukeno/pogo/llm"
)

// A finished chat can own a live workflow confirmation. Both read models
// must follow that node through an archive and stop advertising it on answer.
func TestAssistantWorkflowStatusAndAttentionFollowTheSameConfirmation(t *testing.T) {
	h := newMultiuserHarness(t, nil)
	a := awTestAgent(t, h, "试跑交接")
	sid := h.studioConversationAs(aliceToken, a.ID)
	d := awSecurityConfirmFlow(t, h, a.ID)
	r := awTestValue[af.Run](t, awTestCall(t, h, aliceToken, a.ID, "run", map[string]any{
		"action": "trial", "workflow_id": d.ID, "source_session_id": sid,
		"request_id": "handoff-trial", "expected_revision": d.Revision, "expected_hash": d.DefinitionHash,
	}, 200), "run")
	awTestRun(t, h, aliceToken, a.ID, d.ID, r.ID, af.WaitingConfirmation)
	receipt, err := json.Marshal(map[string]any{"type": "agent_workflow", "group": "run", "action": "trial",
		"result": map[string]any{"ok": true, "agent_id": a.ID, "run": map[string]string{"id": r.ID, "workflow_id": d.ID}}})
	if err != nil {
		t.Fatal(err)
	}
	const turn = "delegated-turn"
	worker := h.session(sid)
	if err := worker.store.AppendAll([]llm.Message{
		{Role: llm.RoleUser, InboxID: "brief-w1", RunID: turn, Content: []llm.Block{{Type: llm.BlockText, Text: "试跑"}}},
		{Role: llm.RoleAssistant, Content: []llm.Block{{Type: llm.BlockToolUse, ID: "call", Name: "agent_workflow_run"}}},
		{Role: llm.RoleUser, Content: []llm.Block{{Type: llm.BlockToolResult, ToolUseID: "call", Details: receipt}}},
	}); err != nil {
		t.Fatal(err)
	}
	it := finishedItem("w1", 48*time.Hour)
	it.WorkerSessionID = sid
	owner := identity.LocalScope("alice")
	ledger := assistantLedger{Version: assistantLedgerVersion, AgentID: a.ID, NextSeq: 2, Items: []workItem{it}}
	save := func() {
		t.Helper()
		h.mgr.assistant.mu.Lock()
		defer h.mgr.assistant.mu.Unlock()
		if err := h.mgr.saveLedgerLocked(&owner, &ledger); err != nil {
			t.Fatal(err)
		}
	}
	get := func(token, path string, result any) {
		t.Helper()
		response := h.doAs(token, http.MethodGet, path, "")
		defer response.Body.Close()
		if response.StatusCode != 200 {
			t.Fatalf("%s: HTTP %d", path, response.StatusCode)
		}
		if err := json.NewDecoder(response.Body).Decode(result); err != nil {
			t.Fatal(err)
		}
	}
	verify := func(want bool) {
		t.Helper()
		var status struct {
			Items []workStatus `json:"work_items"`
		}
		var attention, other struct {
			Items []attentionItem `json:"items"`
		}
		get(aliceToken, "/api/apps/"+a.ID+"/assistant", &status)
		get(aliceToken, "/api/assistant/attention", &attention)
		get(bobToken, "/api/assistant/attention", &other)
		if len(other.Items) != 0 {
			t.Fatalf("another user saw the confirmation: %+v", other)
		}
		if !want {
			if len(attention.Items) != 0 || len(status.Items) != 0 {
				t.Fatalf("resolved archive still active: %+v %+v", status, attention)
			}
			return
		}
		if len(status.Items) != 1 || len(attention.Items) != 1 {
			t.Fatalf("confirmation missing: %+v %+v", status, attention)
		}
		work, pending := status.Items[0], attention.Items[0]
		action := assistantWorkflowAction{Kind: "confirm_step", WorkflowID: d.ID, RunID: r.ID, TurnID: turn, StepID: "review", Name: d.Name}
		if work.State != "done" || work.ID != "w1" || work.WorkerSessionID != sid || len(work.WorkflowActions) != 1 || work.WorkflowActions[0] != action ||
			pending.Reason != "workflow" || pending.SessionID != sid || pending.WorkID != work.ID || len(pending.WorkflowActions) != 1 || pending.WorkflowActions[0] != action {
			t.Fatalf("status and attention disagree: %+v %+v", work, pending)
		}
	}
	save()
	verify(true)
	path, err := h.mgr.assistantLedgerPath(&owner, a.ID)
	if err != nil {
		t.Fatal(err)
	}
	archived, err := json.Marshal(archivedRecord{ArchivedAt: assistantNow(), Item: it})
	if err != nil {
		t.Fatal(err)
	}
	if err := appendArchive(archivePath(path), append(archived, '\n')); err != nil {
		t.Fatal(err)
	}
	ledger.Items, ledger.Archived = nil, 1
	save()
	verify(true)
	awTestCall(t, h, aliceToken, a.ID, "confirm", map[string]any{"workflow_id": d.ID, "run_id": r.ID, "step_id": "review", "request_id": "answer-node", "feedback": "继续"}, 200)
	awTestRun(t, h, aliceToken, a.ID, d.ID, r.ID, af.Completed)
	verify(false)
}
