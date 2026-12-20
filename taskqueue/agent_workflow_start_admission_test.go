package taskqueue

import (
	"errors"
	"testing"

	af "github.com/yosukeno/pogo/agentworkflow"
)

func TestWorkflowStartModeEnforcedWithinAdmissionTransaction(t *testing.T) {
	s, _ := testStore(t)
	sub, published := eventSetup(t, s)
	rejectManual := func(d af.Definition, id string, fromSaved bool) {
		t.Helper()
		r := eventRun(d, id)
		r.FromSaved = fromSaved
		if _, _, _, err := s.AWAdmit(r, id); !errors.Is(err, ErrAWEventStartRequired) {
			t.Fatalf("manual admission %s returned %v", id, err)
		}
		if _, err := s.AWRun(d.OwnerID, d.AgentID, d.ID, id); !errors.Is(err, ErrNotFound) {
			t.Fatalf("run persisted after rejection: %v", err)
		}
	}
	editMode := func(d af.Definition, mode string) af.Definition {
		t.Helper()
		next, _, err := s.AWEdit(d.OwnerID, d.AgentID, af.EditRequest{Action: "patch", WorkflowID: d.ID, RequestID: "set-" + mode, ExpectedRevision: d.Revision, Operations: []af.Operation{{Op: "set_metadata", StartMode: &mode}}})
		if err != nil {
			t.Fatal(err)
		}
		return next
	}
	rejectManual(published, "dataflow-published", false)
	rejectManual(published, "dataflow-saved", true)
	draft := editMode(published, af.StartManual)
	// The event reader is pinned to the published version, even when a human
	// is editing the draft's start mode at the same time.
	rejectManual(published, "published-dataflow-with-manual-draft", false)
	event := eventRun(published, "bound-while-editing")
	sub, receipt, reused, err := s.AWAdmitMCPEvent(sub, "E1", eventString("one"), &event)
	if err != nil || reused || receipt.RunID != event.ID {
		t.Fatalf("bound event: %+v reused=%v %v", receipt, reused, err)
	}
	sub, again, reused, err := s.AWAdmitMCPEvent(sub, "E1", eventString("one"), nil)
	if err != nil || !reused || again.RunID != receipt.RunID {
		t.Fatalf("receipt replay: %+v reused=%v %v", again, reused, err)
	}
	saved := eventRun(draft, "saved-manual-draft")
	saved.FromSaved = true
	if _, _, _, err = s.AWAdmit(saved, "run-saved"); err != nil {
		t.Fatalf("running a saved manual draft: %v", err)
	}
	manual, err := s.AWEnable(draft.OwnerID, draft.AgentID, draft.ID, draft.Revision, draft.DefinitionHash, true)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, err = s.AWAdmitMCPEvent(sub, "E2", eventString("two"), &event); !errors.Is(err, ErrConflict) {
		t.Fatalf("new occurrence for retired version: %v", err)
	}
	sub, err = s.MCPEventSubscription(sub.OwnerID, sub.AccountID, sub.ID)
	if err != nil || sub.Enabled {
		t.Fatalf("retired version still listening: %+v %v", sub, err)
	}
	historical, err := s.MCPEventReceipt(sub.ID, "E1")
	if err != nil || historical.RunID != receipt.RunID || historical.Duplicates != 1 {
		t.Fatalf("losing a published version lost its prior receipt: %+v %v", historical, err)
	}
	newBinding := sub
	newBinding.VersionID = manual.EnabledVersion
	if _, err = s.MCPCreateSubscription(newBinding, "manual-target"); !errors.Is(err, ErrConflict) {
		t.Fatalf("created manual binding: %v", err)
	}
	if _, err = s.MCPUpdateSubscription(newBinding, sub.Revision); !errors.Is(err, ErrConflict) {
		t.Fatalf("rebound to manual target: %v", err)
	}
	// Emulate a stored malformed binding pointing at the *current* version.
	// This exercises the final queue check independently of API validation and
	// of the stale-version check above.
	if _, err = s.db.Exec("UPDATE mcp_event_subscriptions SET version_id=?,enabled=1,state='active' WHERE id=?", manual.EnabledVersion, sub.ID); err != nil {
		t.Fatal(err)
	}
	sub, err = s.MCPEventSubscription(sub.OwnerID, sub.AccountID, sub.ID)
	if err != nil {
		t.Fatal(err)
	}
	manualCandidate := eventRun(manual, "invalid-manual-target")
	if _, _, _, err = s.AWAdmitMCPEvent(sub, "E2", eventString("two"), &manualCandidate); !errors.Is(err, ErrConflict) {
		t.Fatalf("admitted an event on a manual version: %v", err)
	}
	current, err := s.MCPEventSubscription(sub.OwnerID, sub.AccountID, sub.ID)
	if err != nil || current.Cursor == nil || *current.Cursor != "one" {
		t.Fatalf("failed event advanced cursor: %+v %v", current, err)
	}
	if _, err = s.MCPEventReceipt(sub.ID, "E2"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("failed event wrote receipt: %v", err)
	}
	if _, err = s.MCPControlSubscription(sub.OwnerID, sub.AccountID, sub.ID, "resume", sub.Revision); !errors.Is(err, ErrConflict) {
		t.Fatalf("resumed a binding to a manual version: %v", err)
	}
	editMode(manual, af.StartDataflow)
	rejectManual(manual, "published-manual-with-dataflow-draft", false)
}
