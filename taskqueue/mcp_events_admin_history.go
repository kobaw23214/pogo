package taskqueue

import (
	"database/sql"
	"errors"
)

// Operators see configuration changes here. Event IDs and payloads belong in
// the account-scoped history and are never selected by this query.
type MCPEventAdminChange struct {
	At      int64  `json:"at"`
	Kind    string `json:"kind"`
	Actor   string `json:"actor"`
	Source  string `json:"source,omitempty"`
	Account string `json:"account,omitempty"`
}

func (s *Store) MCPEventAdminHistory() ([]MCPEventAdminChange, error) {
	rows, err := s.db.Query(`SELECT h.at,h.kind,h.actor,coalesce(g.source_name,''),coalesce(g.label,'')
FROM mcp_event_history h LEFT JOIN mcp_event_grants g ON g.id=h.grant_id
WHERE h.subscription_id IS NULL ORDER BY h.id DESC LIMIT 50`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []MCPEventAdminChange{}
	for rows.Next() {
		var v MCPEventAdminChange
		if err := rows.Scan(&v.At, &v.Kind, &v.Actor, &v.Source, &v.Account); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

type MCPReplayEvidence struct {
	At        int64  `json:"at"`
	Retention string `json:"retention"`
}

// Verification is an operator's dated observation about a particular grant's
// source identity. A replacement grant starts without evidence.
func (s *Store) MCPRecordReplayEvidence(grantID, retention, actor string) error {
	if !validText(retention, 512, true) || !validText(actor, 512, true) {
		return ErrConflict
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var revoked bool
	if err = tx.QueryRow("SELECT revoked FROM mcp_event_grants WHERE id=?", grantID).Scan(&revoked); err != nil {
		return mcpEventScanErr(err)
	}
	if revoked {
		return ErrConflict
	}
	_, err = tx.Exec(`INSERT INTO mcp_event_replay_evidence(grant_id,verified_at,retention) VALUES(?,?,?)
ON CONFLICT(grant_id) DO UPDATE SET verified_at=excluded.verified_at,retention=excluded.retention`, grantID, now(), retention)
	if err != nil {
		return err
	}
	if err = mcpEventLog(tx, "", grantID, "replay_verified", actor, "", ""); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) MCPReplayEvidence(grantID string) (*MCPReplayEvidence, error) {
	var v MCPReplayEvidence
	err := s.db.QueryRow("SELECT verified_at,retention FROM mcp_event_replay_evidence WHERE grant_id=?", grantID).Scan(&v.At, &v.Retention)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return &v, err
}
