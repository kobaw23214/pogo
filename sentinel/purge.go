package sentinel

import (
	"encoding/json"
	"errors"
)

// AgentWatch is one watch of an Agent, removed or not, as deleting the Agent
// needs it: who it is, which conversation it kept and where its copied
// script bundle is.
type AgentWatch struct {
	ID        string
	OwnerID   string
	Removed   bool
	Enabled   bool
	SessionID string
	ScriptDir string
}

// AgentWatches lists every watch of an Agent, those already removed included:
// a removed watch keeps its events and batches for audit, and deleting the
// Agent deletes them too.
func (s *Store) AgentWatches(agentID string) ([]AgentWatch, error) {
	if agentID == "" {
		return nil, errors.New("sentinel: agent is required")
	}
	rows, err := s.db.Query(`SELECT id,owner_id,removed,spec FROM sentinel_watches WHERE agent_id=? ORDER BY rowid`, agentID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AgentWatch{}
	for rows.Next() {
		var w AgentWatch
		var removed int
		var raw []byte
		if err = rows.Scan(&w.ID, &w.OwnerID, &removed, &raw); err != nil {
			return nil, err
		}
		w.Removed = removed != 0
		var spec Spec
		// A spec that cannot be read still goes; it only cannot say where its
		// script was or which conversation it kept.
		if json.Unmarshal(raw, &spec) == nil && spec.ID == w.ID {
			w.Enabled, w.SessionID, w.ScriptDir = spec.Enabled && !w.Removed, spec.SessionID, spec.ScriptDir
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

// PurgeAgent deletes every row of an Agent's watches: the watches, their
// frames, events and batches. It refuses while a batch is still admitting,
// queued or running, the same rule as Remove; the supervisor must stop the
// watch and its run first. Repeating it after it succeeded deletes nothing.
func (s *Store) PurgeAgent(agentID string) error {
	if agentID == "" {
		return errors.New("sentinel: agent is required")
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	const watches = `SELECT id FROM sentinel_watches WHERE agent_id=?`
	var active int
	if err = tx.QueryRow(`SELECT count(*) FROM sentinel_batches WHERE watch_id IN (`+watches+`) AND status IN ('admitting','running','queued')`, agentID).Scan(&active); err != nil {
		return err
	}
	if active > 0 {
		return ErrBatchActive
	}
	for _, query := range []string{
		`DELETE FROM sentinel_events WHERE watch_id IN (` + watches + `)`,
		`DELETE FROM sentinel_batches WHERE watch_id IN (` + watches + `)`,
		`DELETE FROM sentinel_frames WHERE watch_id IN (` + watches + `)`,
		`DELETE FROM sentinel_watches WHERE agent_id=?`,
	} {
		if _, err = tx.Exec(query, agentID); err != nil {
			return err
		}
	}
	return tx.Commit()
}
