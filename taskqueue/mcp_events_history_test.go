package taskqueue

import (
	"database/sql"
	"errors"
	"testing"
	"time"
)

func TestMCPEventMissingCheckpointPreservesLastPosition(t *testing.T) {
	s, _ := testStore(t)
	sub, _ := eventSetup(t, s)
	sub, e := s.MCPEventCheckpoint(sub, eventString("good"), "heartbeat", false)
	if e != nil {
		t.Fatal(e)
	}
	sub, e = s.MCPEventCheckpoint(sub, nil, "heartbeat", false)
	if e != nil || sub.Enabled || sub.Cursor == nil || *sub.Cursor != "good" {
		t.Fatalf("missing cursor erased last safe position: cursor=%v enabled=%v err=%v", sub.Cursor, sub.Enabled, e)
	}
}
func TestMCPEventConsecutiveReconnectsHaveOneInterval(t *testing.T) {
	s, _ := testStore(t)
	sub, _ := eventSetup(t, s)
	var e error
	for range 4 {
		if e = s.MCPEventReaderState(sub, "reconnecting", "connection_lost", "", "", false); e != nil {
			t.Fatal(e)
		}
		sub, e = s.MCPBeginEventReader(sub.ID)
		if e != nil {
			t.Fatal(e)
		}
		sub, e = s.MCPEventCheckpoint(sub, sub.Cursor, "active", false)
		if e != nil {
			t.Fatal(e)
		}
	}
	sub, e = s.MCPEventCheckpoint(sub, eventString("recovered"), "heartbeat", false)
	if e != nil {
		t.Fatal(e)
	}
	logs, e := s.MCPEventHistory(sub.OwnerID, sub.AccountID, sub.ID, 0, 100)
	if e != nil {
		t.Fatal(e)
	}
	n, connecting, active := 0, 0, 0
	for _, l := range logs {
		switch l.Kind {
		case "reconnecting":
			n++
			if l.Attempts != 4 || l.FirstAt == 0 || l.LastAt < l.FirstAt || l.ClosedAt < l.LastAt {
				t.Fatalf("bad reconnect interval: %+v", l)
			}
		case "active":
			active++
		case "connecting":
			connecting++
		}
	}
	if connecting != 1 || active != 1 {
		t.Fatalf("unbounded state records: active=%d connecting=%d", active, connecting)
	}
	if n != 1 {
		t.Fatalf("a single outage produced %d reconnect history rows; want 1", n)
	}
}
func TestMCPEventExpiredDiagnosticsLeaveReceipt(t *testing.T) {
	s, path := testStore(t)
	sub, d := eventSetup(t, s)
	r := eventRun(d, "old-admission")
	sub, _, _, e := s.AWAdmitMCPEvent(sub, "a", eventString("a"), &r)
	if e != nil {
		t.Fatal(e)
	}
	if e = s.MCPEventReaderState(sub, "blocked_mapping", "payload_schema", "skipped-old", "", true); e != nil {
		t.Fatal(e)
	}
	sub, e = s.MCPEventSubscription(sub.OwnerID, sub.AccountID, sub.ID)
	if e != nil {
		t.Fatal(e)
	}
	sub, e = s.MCPSkipEvent(sub.OwnerID, sub.AccountID, sub.ID, "skipped-old", "upstream malformed", "alice", sub.Revision)
	if e != nil {
		t.Fatal(e)
	}
	old := time.Now().Add(-31 * 24 * time.Hour).UnixMilli()
	_, e = s.db.Exec("INSERT INTO mcp_event_history(subscription_id,grant_id,at,kind,actor,reason,event_id) VALUES(?,?,?,'stream_error','','old_transport_error','')", sub.ID, sub.GrantID, old)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = s.db.Exec("UPDATE mcp_event_history SET at=? WHERE kind IN ('admitted','skipped')", old); e != nil {
		t.Fatal(e)
	}
	if _, e = s.db.Exec("UPDATE mcp_event_receipts SET at=?", old); e != nil {
		t.Fatal(e)
	}
	reopened, e := Open(path)
	if e != nil {
		t.Fatal(e)
	}
	defer reopened.Close()
	logs, e := reopened.MCPEventHistory(sub.OwnerID, sub.AccountID, sub.ID, 0, 100)
	if e != nil {
		t.Fatal(e)
	}
	for _, l := range logs {
		if l.Reason == "old_transport_error" {
			t.Fatalf("31-day-old diagnostic remains visible after reopening")
		}
	}
	for id, want := range map[string]string{"a": "admitted", "skipped-old": "skipped"} {
		receipt, e := reopened.MCPEventReceipt(sub.ID, id)
		if e != nil || receipt.Outcome != want {
			t.Fatalf("expired receipt %s: %+v %v", id, receipt, e)
		}
	}
	// A running manager prunes after the same interval even with the switch off.
	if _, e = reopened.MCPSetEventEnabled(false, "admin"); e != nil {
		t.Fatal(e)
	}
	if _, e = reopened.db.Exec("UPDATE mcp_event_history_gc SET next_at=0"); e != nil {
		t.Fatal(e)
	}
	if _, e = reopened.db.Exec("INSERT INTO mcp_event_history(subscription_id,grant_id,at,kind,actor,reason,event_id) VALUES(?,?,?,'stream_error','','idle_error','')", sub.ID, sub.GrantID, old); e != nil {
		t.Fatal(e)
	}
	if _, e = reopened.MCPEventSettings(); e != nil {
		t.Fatal(e)
	}
	if e = reopened.db.QueryRow("SELECT id FROM mcp_event_history WHERE reason='idle_error'").Scan(new(int64)); !errors.Is(e, sql.ErrNoRows) {
		t.Fatalf("running expiry: %v", e)
	}
}

func TestMCPEventSkipRequiresExactBlockerAndAtomicAudit(t *testing.T) {
	s, path := testStore(t)
	sub, _ := eventSetup(t, s)
	last := sub
	if err := s.MCPEventReaderState(sub, "blocked_mapping", "invalid_workflow_input/topic", "", "", true); err != nil {
		t.Fatal(err)
	}
	sub, e := s.MCPEventSubscription(sub.OwnerID, sub.AccountID, sub.ID)
	if e != nil || sub.BlockedEventID == nil || *sub.BlockedEventID != "" {
		t.Fatalf("valid empty occurrence was lost: %+v %v", sub, e)
	}
	for _, test := range []struct {
		account, id, reason string
		revision            int64
		want                error
	}{
		{"foreign", "", "because", sub.Revision, ErrNotFound},
		{sub.AccountID, "wrong", "because", sub.Revision, ErrConflict},
		{sub.AccountID, "", "because", last.Revision, ErrConflict},
		{sub.AccountID, "", "  ", sub.Revision, ErrConflict},
	} {
		if _, e = s.MCPSkipEvent(sub.OwnerID, test.account, sub.ID, test.id, test.reason, "alice", test.revision); !errors.Is(e, test.want) {
			t.Fatalf("%+v got %v", test, e)
		}
	}
	if _, e = s.MCPSetEventEnabled(false, "admin"); e != nil {
		t.Fatal(e)
	}
	if _, e = s.MCPSkipEvent(sub.OwnerID, sub.AccountID, sub.ID, "", "confirmed", "alice", sub.Revision); !errors.Is(e, ErrConflict) {
		t.Fatalf("disabled settings: %v", e)
	}
	if _, e = s.MCPSetEventEnabled(true, "admin"); e != nil {
		t.Fatal(e)
	}
	if _, e = s.db.Exec(`CREATE TRIGGER inject_skip_failure BEFORE UPDATE ON mcp_event_subscriptions WHEN NEW.state='pending'
 BEGIN SELECT RAISE(ABORT,'skip fault'); END;`); e != nil {
		t.Fatal(e)
	}
	if _, e = s.MCPSkipEvent(sub.OwnerID, sub.AccountID, sub.ID, "", "confirmed", "alice", sub.Revision); e == nil {
		t.Fatal("failed skip returned success")
	}
	if _, e = s.MCPEventReceipt(sub.ID, ""); !errors.Is(e, ErrNotFound) {
		t.Fatalf("partial skip receipt: %v", e)
	}
	var n int
	if e = s.db.QueryRow("SELECT count(*) FROM mcp_event_history WHERE kind='skipped'").Scan(&n); e != nil || n != 0 {
		t.Fatalf("partial skip history: %d %v", n, e)
	}
	if _, e = s.db.Exec("DROP TRIGGER inject_skip_failure"); e != nil {
		t.Fatal(e)
	}
	reopened, e := Open(path)
	if e != nil {
		t.Fatal(e)
	}
	defer reopened.Close()
	next, e := reopened.MCPSkipEvent(sub.OwnerID, sub.AccountID, sub.ID, "", "confirmed", "alice", sub.Revision)
	if e != nil || !next.Enabled || next.BlockedEventID != nil || next.CheckpointRevision != last.CheckpointRevision || next.Cursor == nil || *next.Cursor != *last.Cursor {
		t.Fatalf("skip %+v %v", next, e)
	}
	if _, e = s.MCPSkipEvent(sub.OwnerID, sub.AccountID, sub.ID, "", "again", "alice", sub.Revision); !errors.Is(e, ErrConflict) {
		t.Fatalf("old confirmation reused: %v", e)
	}
	receipt, e := reopened.MCPEventReceipt(sub.ID, "")
	if e != nil || receipt.Outcome != "skipped" || receipt.RunID != "" || receipt.ExecutionID != "" || receipt.Actor != "alice" || receipt.Reason != "confirmed" {
		t.Fatalf("skip receipt %+v %v", receipt, e)
	}
}

func TestMCPEventRunReceiptMigratesWithoutLosingDeduplication(t *testing.T) {
	s, path := testStore(t)
	sub, d := eventSetup(t, s)
	r := eventRun(d, "existing")
	sub, old, _, err := s.AWAdmitMCPEvent(sub, "existing", eventString("pos"), &r)
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.db.Exec(`ALTER TABLE mcp_event_receipts RENAME TO new_receipts;
 CREATE TABLE mcp_event_receipts(subscription_id TEXT NOT NULL REFERENCES mcp_event_subscriptions(id),event_id TEXT NOT NULL,
 run_id TEXT NOT NULL UNIQUE REFERENCES agent_workflow_runs(id),execution_id TEXT NOT NULL REFERENCES taskqueue_runs(id),
 version_id TEXT NOT NULL,revision INTEGER NOT NULL,at INTEGER NOT NULL,duplicates INTEGER NOT NULL DEFAULT 0,PRIMARY KEY(subscription_id,event_id));
 INSERT INTO mcp_event_receipts SELECT subscription_id,event_id,run_id,execution_id,version_id,revision,at,duplicates FROM new_receipts;
 DROP TABLE new_receipts;`)
	if err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	_, receipt, reused, err := reopened.AWAdmitMCPEvent(sub, "existing", eventString("pos"), nil)
	if err != nil || !reused || receipt.Outcome != "admitted" || receipt.Duplicates != 1 || receipt.RunID != old.RunID || receipt.ExecutionID != old.ExecutionID {
		t.Fatalf("migration: %+v %v", receipt, err)
	}
}
