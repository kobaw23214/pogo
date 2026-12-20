package taskqueue

import (
	"database/sql"
	"strings"
	"time"
)

// Only transport diagnostics expire. Admission and skip receipts are the
// authoritative replay ledger and must survive for the life of the binding.
const eventDiagnosticRetention = 30 * 24 * time.Hour

const eventReceiptSchema = `CREATE TABLE IF NOT EXISTS mcp_event_receipts(
 subscription_id TEXT NOT NULL REFERENCES mcp_event_subscriptions(id),event_id TEXT NOT NULL,
 run_id TEXT UNIQUE REFERENCES agent_workflow_runs(id),execution_id TEXT REFERENCES taskqueue_runs(id),
 version_id TEXT NOT NULL,revision INTEGER NOT NULL,at INTEGER NOT NULL,duplicates INTEGER NOT NULL DEFAULT 0,
 outcome TEXT NOT NULL DEFAULT 'admitted',actor TEXT NOT NULL DEFAULT '',reason TEXT NOT NULL DEFAULT '',
 PRIMARY KEY(subscription_id,event_id),
 CHECK((outcome='admitted' AND run_id IS NOT NULL AND execution_id IS NOT NULL)
    OR (outcome='skipped' AND run_id IS NULL AND execution_id IS NULL AND actor<>'' AND reason<>'')))`

func initMCPEventHistory(tx *sql.Tx) error {
	var old bool
	if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM pragma_table_info('mcp_event_receipts') WHERE name='run_id')
 AND NOT EXISTS(SELECT 1 FROM pragma_table_info('mcp_event_receipts') WHERE name='outcome')`).Scan(&old); err != nil {
		return err
	}
	if old {
		if _, err := tx.Exec(`ALTER TABLE mcp_event_receipts RENAME TO mcp_event_receipts_old`); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(eventReceiptSchema); err != nil {
		return err
	}
	if old {
		if _, err := tx.Exec(`INSERT INTO mcp_event_receipts(subscription_id,event_id,run_id,execution_id,version_id,revision,at,duplicates)
 SELECT subscription_id,event_id,run_id,execution_id,version_id,revision,at,duplicates FROM mcp_event_receipts_old;
 DROP TABLE mcp_event_receipts_old`); err != nil {
			return err
		}
	}
	var migrated bool
	if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM pragma_table_info('mcp_event_history') WHERE name='attempts')`).Scan(&migrated); err != nil {
		return err
	}
	if !migrated {
		if _, err := tx.Exec(`ALTER TABLE mcp_event_history ADD COLUMN attempts INTEGER NOT NULL DEFAULT 0;
 ALTER TABLE mcp_event_history ADD COLUMN last_at INTEGER NOT NULL DEFAULT 0;
 ALTER TABLE mcp_event_history ADD COLUMN closed_at INTEGER NOT NULL DEFAULT 0;
 ALTER TABLE mcp_event_subscriptions ADD COLUMN blocked_event_id TEXT;
 UPDATE mcp_event_subscriptions SET blocked_event_id=(SELECT h.event_id FROM mcp_event_history h
 WHERE h.subscription_id=mcp_event_subscriptions.id AND h.kind='blocked_mapping' ORDER BY h.id DESC LIMIT 1) WHERE state='blocked_mapping';
 UPDATE mcp_event_history SET attempts=1,last_at=at,closed_at=at WHERE kind='reconnecting';`); err != nil {
			return err
		}
	}
	// What exactly failed: a short text without upstream messages, addresses or
	// paths. Older binaries name their columns, so the extra one is harmless to them.
	var detailed bool
	if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM pragma_table_info('mcp_event_history') WHERE name='detail')`).Scan(&detailed); err != nil {
		return err
	}
	if !detailed {
		if _, err := tx.Exec(`ALTER TABLE mcp_event_history ADD COLUMN detail TEXT NOT NULL DEFAULT ''`); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`CREATE UNIQUE INDEX IF NOT EXISTS mcp_event_open_reconnect ON mcp_event_history(subscription_id) WHERE kind='reconnecting' AND closed_at=0;
 CREATE INDEX IF NOT EXISTS mcp_event_diagnostic_age ON mcp_event_history(at) WHERE kind IN ('connecting','active','reconnecting','stream_error','backpressure');
 CREATE TABLE IF NOT EXISTS mcp_event_history_gc(singleton INTEGER PRIMARY KEY CHECK(singleton=1), next_at INTEGER NOT NULL);
 INSERT OR IGNORE INTO mcp_event_history_gc VALUES(1,0);
 CREATE TRIGGER IF NOT EXISTS mcp_event_close_reconnect AFTER INSERT ON mcp_event_history
 WHEN NEW.kind NOT IN ('active','connecting','reconnecting','stream_error','backpressure')
 BEGIN
 UPDATE mcp_event_history SET closed_at=NEW.at WHERE kind='reconnecting' AND closed_at=0 AND
 (subscription_id=NEW.subscription_id OR NEW.kind='global_disabled'); END;`); err != nil {
		return err
	}
	return pruneEventDiagnostics(tx, now())
}

func pruneEventDiagnostics(tx *sql.Tx, stamp int64) error {
	cutoff := stamp - eventDiagnosticRetention.Milliseconds()
	if _, err := tx.Exec(`DELETE FROM mcp_event_history WHERE kind IN ('connecting','active','reconnecting','stream_error','backpressure')
 AND at<? AND max(last_at,closed_at)<? AND (kind<>'reconnecting' OR closed_at<>0)`, cutoff, cutoff); err != nil {
		return err
	}
	_, err := tx.Exec("UPDATE mcp_event_history_gc SET next_at=? WHERE singleton=1", stamp+(24*time.Hour).Milliseconds())
	return err
}

// The manager polls the setting even while all listeners are disabled.
func (s *Store) pruneEventDiagnosticsIfDue() error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var next int64
	if err = tx.QueryRow("SELECT next_at FROM mcp_event_history_gc WHERE singleton=1").Scan(&next); err != nil {
		return err
	}
	if now() < next {
		return nil
	}
	if err = pruneEventDiagnostics(tx, now()); err != nil {
		return err
	}
	return tx.Commit()
}

func closeEventReconnect(tx *sql.Tx, subID string, stamp int64) error {
	_, err := tx.Exec("UPDATE mcp_event_history SET closed_at=? WHERE subscription_id=? AND kind='reconnecting' AND closed_at=0", stamp, subID)
	return err
}

func eventMayResume(tx *sql.Tx, sub MCPEventSubscription) error {
	var allowed bool
	err := tx.QueryRow("SELECT enabled AND NOT revoked AND NOT source_disabled FROM mcp_event_settings,mcp_event_grants WHERE singleton=1 AND id=?", sub.GrantID).Scan(&allowed)
	if err != nil {
		return mcpEventScanErr(err)
	}
	if !allowed {
		return ErrConflict
	}
	if _, err = checkEventMapping(tx, sub); err != nil {
		return err
	}
	return eventReaderCapacity(tx, sub)
}

// The account authorizes exactly one occurrence. Only replay of an actual
// source frame can move the checkpoint, including after a process restart.
func (s *Store) MCPSkipEvent(ownerID, accountID, id, eventID, reason, actor string, expected int64) (MCPEventSubscription, error) {
	var sub MCPEventSubscription
	reason = strings.TrimSpace(reason)
	if !validText(reason, 512, true) || !validText(actor, 512, true) || !validMCPEventID(eventID) {
		return sub, ErrConflict
	}
	tx, err := s.db.Begin()
	if err != nil {
		return sub, err
	}
	defer tx.Rollback()
	sub, err = eventSub(tx, ownerID, accountID, id)
	if err != nil {
		return sub, err
	}
	if sub.Revision != expected || sub.State != "blocked_mapping" || sub.BlockedEventID == nil || *sub.BlockedEventID != eventID {
		return sub, ErrConflict
	}
	if err = eventMayResume(tx, sub); err != nil {
		return sub, err
	}
	result, err := tx.Exec(`INSERT INTO mcp_event_receipts(subscription_id,event_id,version_id,revision,at,outcome,actor,reason)
 VALUES(?,?,?,?,?,'skipped',?,?) ON CONFLICT(subscription_id,event_id) DO NOTHING`, id, eventID, sub.VersionID, sub.Revision, now(), actor, reason)
	if err != nil {
		return sub, err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return sub, err
	}
	if count != 1 {
		return sub, ErrConflict
	}
	if err = mcpEventLog(tx, id, sub.GrantID, "skipped", actor, reason, eventID); err != nil {
		return sub, err
	}
	if _, err = tx.Exec(`UPDATE mcp_event_subscriptions SET enabled=1,state='pending',last_reason='',blocked_event_id=NULL,
 revision=revision+1,generation=generation+1,updated_at=? WHERE id=?`, now(), id); err != nil {
		return sub, err
	}
	sub, err = eventSub(tx, ownerID, accountID, id)
	if err != nil {
		return sub, err
	}
	return sub, tx.Commit()
}
