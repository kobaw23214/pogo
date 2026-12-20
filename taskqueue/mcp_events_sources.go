package taskqueue

import (
	"database/sql"
	"errors"
)

const eventSourceChanged = "source_or_identity_changed"

func migrateMCPEventSources(tx *sql.Tx) error {
	var current bool
	if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM pragma_table_info('mcp_event_grants') WHERE name='source_disabled')`).Scan(&current); err != nil {
		return err
	}
	if !current {
		// Legacy grants have no trustworthy revocation cause. The old audit
		// actor field also accepted administrator names, and a later explicit
		// revoke of an already revoked grant was not recorded. Keep all of
		// those revocations final even if an identical grant is issued.
		_, err := tx.Exec(`ALTER TABLE mcp_event_grants ADD COLUMN source_disabled INTEGER NOT NULL DEFAULT 0;
ALTER TABLE mcp_event_grants ADD COLUMN revoke_reason TEXT NOT NULL DEFAULT '';
UPDATE mcp_event_grants SET revoke_reason='legacy_revoked' WHERE revoked=1;`)
		if err != nil {
			return err
		}
	}
	// Retrying a Run inherits its root's grant even if the account later moves
	// its subscription to a newly authorized upstream identity.
	if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE type='table' AND name='mcp_event_origin_grants')`).Scan(&current); err != nil || current {
		return err
	}
	_, err := tx.Exec(`CREATE TABLE mcp_event_origin_grants(root_run_id TEXT PRIMARY KEY REFERENCES agent_workflow_runs(id),grant_id TEXT NOT NULL REFERENCES mcp_event_grants(id));
INSERT INTO mcp_event_origin_grants(root_run_id,grant_id) SELECT DISTINCT o.root_run_id,s.grant_id FROM mcp_event_run_origins o JOIN mcp_event_subscriptions s ON s.id=o.subscription_id`)
	return err
}

func (s *Store) MCPEventSourceImpacts() (map[string]int, error) {
	rows, err := s.db.Query(`SELECT g.source_name,count(*) FROM mcp_event_grants g JOIN mcp_event_subscriptions s ON s.grant_id=g.id WHERE g.revoked=0 AND s.state NOT IN ('archived','revoked') GROUP BY g.source_name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := map[string]int{}
	for rows.Next() {
		var name string
		var count int
		if err = rows.Scan(&name, &count); err != nil {
			return nil, err
		}
		result[name] = count
	}
	return result, rows.Err()
}

func (s *Store) MCPSetEventSourceDisabled(id string, disabled bool) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	change, err := tx.Exec(`UPDATE mcp_event_grants SET source_disabled=? WHERE id=? AND revoked=0 AND source_disabled<>?`, disabled, id, disabled)
	if err != nil {
		return err
	}
	n, err := change.RowsAffected()
	if err != nil || n == 0 {
		return err
	}
	kind := "source_enabled"
	reason := ""
	if disabled {
		kind, reason = "source_disabled", "source_disabled"
	}
	if _, err = tx.Exec(`INSERT INTO mcp_event_history(subscription_id,grant_id,at,kind,actor,reason,event_id) SELECT id,grant_id,?,?,'',?,'' FROM mcp_event_subscriptions WHERE grant_id=? AND enabled=1`, now(), kind, reason, id); err != nil {
		return err
	}
	if _, err = tx.Exec(`UPDATE mcp_event_subscriptions SET state=CASE WHEN ? THEN 'source_disabled' WHEN (SELECT enabled FROM mcp_event_settings WHERE singleton=1) THEN 'pending' ELSE 'disabled' END,last_reason=?,revision=revision+1,generation=generation+1,updated_at=? WHERE grant_id=? AND enabled=1`, disabled, reason, now(), id); err != nil {
		return err
	}
	if err = mcpEventLog(tx, "", id, kind, "", reason, ""); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) MCPInvalidateEventSource(id string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	ch, err := tx.Exec(`UPDATE mcp_event_grants SET revoked=1,revoke_reason=? WHERE id=? AND revoked=0`, eventSourceChanged, id)
	if err != nil {
		return err
	}
	n, err := ch.RowsAffected()
	if err != nil || n == 0 {
		return err
	}
	if _, err = tx.Exec(`INSERT INTO mcp_event_history(subscription_id,grant_id,at,kind,actor,reason,event_id) SELECT id,grant_id,?,'source_invalidated','',?,'' FROM mcp_event_subscriptions WHERE grant_id=? AND state<>'archived'`, now(), eventSourceChanged, id); err != nil {
		return err
	}
	if _, err = tx.Exec(`UPDATE mcp_event_subscriptions SET state=CASE WHEN enabled THEN 'requires_auth' ELSE state END,last_reason=CASE WHEN enabled THEN ? ELSE last_reason END,revision=revision+1,generation=generation+1,updated_at=? WHERE grant_id=? AND state<>'archived'`, eventSourceChanged, now(), id); err != nil {
		return err
	}
	if err = mcpEventLog(tx, "", id, "source_invalidated", "", eventSourceChanged, ""); err != nil {
		return err
	}
	return tx.Commit()
}

func reauthorizeMCPEventSubscriptions(tx *sql.Tx, g MCPEventGrant, actor string) error {
	rows, err := tx.Query(`SELECT s.id FROM mcp_event_subscriptions s JOIN mcp_event_grants old ON old.id=s.grant_id WHERE old.owner_id=? AND old.account_id=? AND old.source_name=? AND old.identity_mode=? AND old.revoked=1 AND old.revoke_reason=? AND s.state<>'archived' ORDER BY s.id`, g.OwnerID, g.AccountID, g.SourceName, g.IdentityMode, eventSourceChanged)
	if err != nil {
		return err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	if err = rows.Err(); err != nil {
		rows.Close()
		return err
	}
	if err = rows.Close(); err != nil {
		return err
	}
	for _, id := range ids {
		sub, err := eventSub(tx, g.OwnerID, g.AccountID, id)
		if err != nil {
			return err
		}
		sub.GrantID = g.ID
		state, reason := sub.State, sub.LastReason
		if sub.Enabled {
			state, reason = "pending", ""
			var enabled bool
			if err = tx.QueryRow(`SELECT enabled FROM mcp_event_settings WHERE singleton=1`).Scan(&enabled); err != nil {
				return err
			}
			if !enabled {
				state = "disabled"
			}
			if err = eventReaderCapacity(tx, sub); errors.Is(err, ErrMCPEventCapacity) {
				sub.Enabled, state, reason = false, "paused", "reader_capacity"
			} else if err != nil {
				return err
			}
		} else if state == "revoked" || state == "requires_auth" {
			state, reason = "paused", ""
		}
		if _, err = tx.Exec(`UPDATE mcp_event_subscriptions SET grant_id=?,enabled=?,state=?,last_reason=?,generation=generation+1,revision=revision+1,updated_at=? WHERE id=?`, g.ID, sub.Enabled, state, reason, now(), id); err != nil {
			return err
		}
		if err = mcpEventLog(tx, id, g.ID, "reauthorized", actor, reason, ""); err != nil {
			return err
		}
	}
	return nil
}

// Keep the original seal for auditing. Distinct old grants may legitimately
// have reached the same effective HTTP identity. No run or grant changes ID.
func (s *Store) MCPUpgradeEventHTTPFingerprint(id, previous, current string) error {
	_, err := s.db.Exec(`INSERT INTO mcp_event_http_fingerprints(grant_id,fingerprint) SELECT id,? FROM mcp_event_grants WHERE id=? AND source_fingerprint=? AND revoked=0 ON CONFLICT(grant_id) DO NOTHING`, current, id, previous)
	return err
}
