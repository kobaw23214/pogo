package taskqueue

import (
	"errors"
	"strconv"
	"testing"
)

func TestMCPEventRevokedRunsReleasePendingCapacity(t *testing.T) {
	s, _ := testStore(t)
	sub, d := eventSetup(t, s)
	grant, err := s.MCPEventGrant(sub.GrantID)
	if err != nil {
		t.Fatal(err)
	}
	for i := range 64 {
		id := strconv.Itoa(i)
		run := eventRun(d, "queued-"+id)
		sub, _, _, err = s.AWAdmitMCPEvent(sub, "ev-"+id, eventString(id), &run)
		if err != nil {
			t.Fatal(err)
		}
	}
	if n, e := s.MCPEventPending(sub.OwnerID, sub.AccountID); e != nil || n != 64 {
		t.Fatalf("before revoke pending=%d err=%v", n, e)
	}
	if err = s.MCPRevokeEventGrant(sub.GrantID, "admin"); err != nil {
		t.Fatal(err)
	}
	if n, e := s.MCPEventPending(sub.OwnerID, sub.AccountID); e != nil || n != 0 {
		t.Fatalf("revoked runs occupy pending capacity: %d err=%v", n, e)
	}
	grant, err = s.MCPCreateEventGrant(grant, "admin")
	if err != nil {
		t.Fatal(err)
	}
	sub.GrantID = grant.ID
	sub, err = s.MCPCreateSubscription(sub, "new-binding")
	if err != nil {
		t.Fatal(err)
	}
	sub, err = s.MCPControlSubscription(sub.OwnerID, sub.AccountID, sub.ID, "enable", sub.Revision)
	if err != nil {
		t.Fatal(err)
	}
	sub, err = s.MCPBeginEventReader(sub.ID)
	if err != nil {
		t.Fatal(err)
	}
	sub, err = s.MCPEventCheckpoint(sub, eventString("baseline"), "active", false)
	if err != nil {
		t.Fatal(err)
	}
	next := eventRun(d, "after-explicit-regrant")
	sub, receipt, reused, err := s.AWAdmitMCPEvent(sub, "fresh", eventString("next"), &next)
	if err != nil || reused || receipt.RunID != next.ID {
		t.Fatalf("fresh work was not queued: %+v, reused=%v err=%v", receipt, reused, err)
	}
	if n, e := s.MCPEventPending(sub.OwnerID, sub.AccountID); e != nil || n != 1 {
		t.Fatalf("after fresh admission pending=%d err=%v", n, e)
	}
	t.Log("pending 64 before revocation, 0 after revocation, 1 after a fresh authorization and admission")
}

func TestMCPEventSourceLifecycleRetainsCursorAndSealsRunAuthority(t *testing.T) {
	s, _ := testStore(t)
	sub, d := eventSetup(t, s)
	original, e := s.MCPEventGrant(sub.GrantID)
	if e != nil {
		t.Fatal(e)
	}
	run := eventRun(d, "root-old")
	sub, receipt, _, e := s.AWAdmitMCPEvent(sub, "one", eventString("anchor"), &run)
	if e != nil {
		t.Fatal(e)
	}
	if e = s.MCPSetEventSourceDisabled(original.ID, true); e != nil {
		t.Fatal(e)
	}
	if _, e = s.MCPBeginEventReader(sub.ID); !errors.Is(e, ErrConflict) {
		t.Fatalf("reader not fenced: %v", e)
	}
	if e = eventRunMayContinue(s.db, run.ID); e != nil {
		t.Fatalf("source pause denied execution: %v", e)
	}
	if n, e := s.MCPEventPending(sub.OwnerID, sub.AccountID); e != nil || n != 1 {
		t.Fatalf("valid work disappeared: %d %v", n, e)
	}
	if e = s.MCPSetEventSourceDisabled(original.ID, false); e != nil {
		t.Fatal(e)
	}
	sub, e = s.MCPBeginEventReader(sub.ID)
	if e != nil || sub.Cursor == nil || *sub.Cursor != "anchor" {
		t.Fatalf("lost resume position: %+v %v", sub, e)
	}
	if _, e = s.AWCancel(run.OwnerID, run.AgentID, run.WorkflowID, run.ID); e != nil {
		t.Fatal(e)
	}
	again := run
	again.ID = "root-retry"
	again.RetryOf = run.ID
	if _, _, _, e = s.AWAdmit(again, "old-retry"); e != nil {
		t.Fatal(e)
	}
	if e = s.MCPInvalidateEventSource(original.ID); e != nil {
		t.Fatal(e)
	}
	newGrant := original
	newGrant.SourceFingerprint = "rotated"
	newGrant, e = s.MCPCreateEventGrant(newGrant, "admin")
	if e != nil {
		t.Fatal(e)
	}
	if newGrant.ID == original.ID {
		t.Fatal("credential rotation reused old execution authority")
	}
	for _, id := range []string{run.ID, again.ID} {
		origin, e := s.MCPEventRunOrigin(id)
		if e != nil || origin.GrantID != original.ID || !errors.Is(eventRunMayContinue(s.db, id), ErrConflict) {
			t.Fatalf("old run %q regained authority %+v %v", id, origin, e)
		}
	}
	if n, e := s.MCPEventPending(sub.OwnerID, sub.AccountID); e != nil || n != 0 {
		t.Fatalf("old work occupied capacity: %d %v", n, e)
	}
	sub, e = s.MCPBeginEventReader(sub.ID)
	if e != nil || sub.GrantID != newGrant.ID || sub.Cursor == nil || *sub.Cursor != "anchor" {
		t.Fatalf("new grant could not resume old position: %+v %v", sub, e)
	}
	sub, e = s.MCPEventCheckpoint(sub, eventString("anchor"), "active", false)
	if e != nil {
		t.Fatal(e)
	}
	sub, replayed, reused, e := s.AWAdmitMCPEvent(sub, "one", eventString("anchor"), nil)
	if e != nil || !reused || replayed.RunID != receipt.RunID {
		t.Fatalf("reauthorization lost old receipt: %+v %v", replayed, e)
	}
	fresh := eventRun(d, "root-new")
	_, _, _, e = s.AWAdmitMCPEvent(sub, "two", eventString("next"), &fresh)
	if e != nil {
		t.Fatal(e)
	}
	if e = eventRunMayContinue(s.db, fresh.ID); e != nil {
		t.Fatalf("new run denied: %v", e)
	}
}

func TestMCPEventLegacyRevocationIsFinal(t *testing.T) {
	s, _ := testStore(t)
	sub, d := eventSetup(t, s)
	run := eventRun(d, "legacy-root")
	_, _, _, err := s.AWAdmitMCPEvent(sub, "before", eventString("saved"), &run)
	if err != nil {
		t.Fatal(err)
	}
	old, err := s.MCPEventGrant(sub.GrantID)
	if err != nil {
		t.Fatal(err)
	}
	// An administrator could have the same name as the old reconciler. A later
	// explicit revoke also left no evidence once a grant was already revoked.
	if err = s.MCPRevokeEventGrant(old.ID, eventSourceChanged); err != nil {
		t.Fatal(err)
	}
	if _, err = s.db.Exec(`ALTER TABLE mcp_event_grants DROP COLUMN source_disabled; ALTER TABLE mcp_event_grants DROP COLUMN revoke_reason; DROP TABLE mcp_event_origin_grants`); err != nil {
		t.Fatal(err)
	}
	if err = initMCPEventSchema(s.db); err != nil {
		t.Fatal(err)
	}
	oldAfter, err := s.MCPEventGrant(old.ID)
	if err != nil || !oldAfter.Revoked || oldAfter.RevokeReason != "legacy_revoked" {
		t.Fatalf("ambiguous legacy authority migrated as %+v err=%v", oldAfter, err)
	}
	if _, err = s.MCPCreateEventGrant(old, "admin"); err != nil {
		t.Fatal(err)
	}
	persisted, err := s.MCPEventSubscription(sub.OwnerID, sub.AccountID, sub.ID)
	if err != nil || persisted.GrantID != old.ID || persisted.Enabled {
		t.Fatalf("old revoked binding reactivated %+v err=%v", persisted, err)
	}
	origin, err := s.MCPEventRunOrigin(run.ID)
	if err != nil || origin.GrantID != old.ID || !errors.Is(eventRunMayContinue(s.db, run.ID), ErrConflict) {
		t.Fatalf("old execution authority was restored %+v err=%v", origin, err)
	}
	if _, err = s.MCPEventReceipt(sub.ID, "before"); err != nil {
		t.Fatalf("legacy history was discarded: %v", err)
	}
}

func TestMCPEventManualRevocationAfterRotationIsFinal(t *testing.T) {
	s, _ := testStore(t)
	sub, _ := eventSetup(t, s)
	old, err := s.MCPEventGrant(sub.GrantID)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.MCPInvalidateEventSource(old.ID); err != nil {
		t.Fatal(err)
	}
	if err = s.MCPRevokeEventGrant(old.ID, "admin"); err != nil {
		t.Fatal(err)
	}
	old.SourceFingerprint = "new-token"
	if _, err = s.MCPCreateEventGrant(old, "admin"); err != nil {
		t.Fatal(err)
	}
	sub, err = s.MCPEventSubscription(sub.OwnerID, sub.AccountID, sub.ID)
	if err != nil || sub.GrantID != old.ID || sub.Enabled || sub.State != "revoked" {
		t.Fatalf("explicit revocation lost after rotation %+v err=%v", sub, err)
	}
}
