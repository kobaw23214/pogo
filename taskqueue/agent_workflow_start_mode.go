package taskqueue

import (
	"database/sql"
	"encoding/json"
	"fmt"

	af "github.com/yosukeno/pogo/agentworkflow"
)

// A rollback reads the current-definition table with the r75 hash algorithm.
// Current rows use that format; when the reviewed hash differs, a version mapping
// restores the exact native identity. Versions, Run snapshots and references
// already issued to subscribers keep their original hashes.
func initAgentWorkflowStartModes(db *sql.DB) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var classified, projected, guarded bool
	if err = tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE name='agent_workflow_legacy_dataflows'),
 EXISTS(SELECT 1 FROM sqlite_schema WHERE name='agent_workflow_start_projections'),
 EXISTS(SELECT 1 FROM sqlite_schema WHERE type='trigger' AND name='agent_workflow_reject_projection_start')`).Scan(&classified, &projected, &guarded); err != nil {
		return err
	}
	if !classified {
		if _, err = tx.Exec(`CREATE TABLE agent_workflow_legacy_dataflows(workflow_id TEXT PRIMARY KEY REFERENCES agent_workflow_definitions(id));
 INSERT INTO agent_workflow_legacy_dataflows(workflow_id)
 SELECT DISTINCT d.id FROM mcp_event_subscriptions s JOIN mcp_event_grants g ON g.id=s.grant_id
 JOIN agent_workflow_definitions d ON d.id=s.workflow_id AND d.agent_id=s.agent_id AND d.owner_id=g.owner_id WHERE s.state<>'archived';`); err != nil {
			return err
		}
	}
	if classified && projected && guarded {
		return nil
	}
	// Only revisions that existed at migration inherit the old binding rule.
	// Future manual revisions can omit start_mode even for a formerly bound flow.
	if !classified || !projected {
		if _, err = tx.Exec(`ALTER TABLE agent_workflow_legacy_dataflows ADD COLUMN through_revision INTEGER NOT NULL DEFAULT 0;
 UPDATE agent_workflow_legacy_dataflows SET through_revision=(SELECT json_extract(CAST(definition AS TEXT),'$.revision') FROM agent_workflow_definitions WHERE id=workflow_id);`); err != nil {
			return err
		}
	}
	if !projected {
		if _, err = tx.Exec(`CREATE TABLE agent_workflow_start_projections(
 workflow_id TEXT NOT NULL REFERENCES agent_workflow_definitions(id), projected_hash TEXT NOT NULL, native_hash TEXT NOT NULL,
 mode TEXT NOT NULL CHECK(mode IN ('manual','dataflow')),PRIMARY KEY(workflow_id,projected_hash))`); err != nil {
			return err
		}
		// Users of the first start-mode release may already have either mode
		// embedded in current JSON. Read one scoped row at a time under the
		// same migration transaction, without loading large histories.
		lastID := ""
		for {
			var raw []byte
			err = tx.QueryRow(`SELECT id,definition FROM agent_workflow_definitions WHERE id>? AND
 json_extract(CAST(definition AS TEXT),'$.start_mode') IS NOT NULL ORDER BY id LIMIT 1`, lastID).Scan(&lastID, &raw)
			if err == sql.ErrNoRows {
				break
			}
			if err != nil {
				return err
			}
			var d af.Definition
			if json.Unmarshal(raw, &d) != nil || d.ID != lastID || d.DefinitionHash != af.Hash(d) || d.StartMode != af.StartManual && d.StartMode != af.StartDataflow {
				return fmt.Errorf("%w: invalid workflow start-mode migration for %q", ErrConflict, lastID)
			}
			if err = awSaveDefinition(tx, d); err != nil {
				return err
			}
		}
	}
	if !guarded {
		// An r75 client knows only the projected hash. A normal run under
		// this display-only identity is never a bound event. Stop it before
		// either the workflow Run or its queue execution is written.
		if _, err = tx.Exec(`CREATE TRIGGER agent_workflow_reject_projection_start BEFORE INSERT ON agent_workflow_runs
 WHEN NOT coalesce(json_extract(CAST(NEW.record AS TEXT),'$.trial'),0)
 AND coalesce(json_extract(CAST(NEW.record AS TEXT),'$.retry_of'),'')=''
 AND EXISTS(SELECT 1 FROM agent_workflow_start_projections p JOIN agent_workflow_definitions d ON d.id=p.workflow_id
  WHERE p.workflow_id=NEW.workflow_id AND p.mode='dataflow' AND p.native_hash<>p.projected_hash
  AND p.projected_hash=json_extract(CAST(d.definition AS TEXT),'$.definition_hash')
  AND p.projected_hash=json_extract(CAST(NEW.record AS TEXT),'$.version_id'))
 BEGIN SELECT RAISE(ABORT,'dataflow workflow requires a bound event'); END`); err != nil {
			return err
		}
	}
	return tx.Commit()
}

const awProjectionJoin = ` LEFT JOIN agent_workflow_start_projections p ON p.workflow_id=d.id AND p.projected_hash=json_extract(CAST(d.definition AS TEXT),'$.definition_hash')`
const awDefinitionQuery = `SELECT d.definition, COALESCE(l.through_revision,0), COALESCE(p.mode,''), COALESCE(p.native_hash,'') FROM agent_workflow_definitions d
 LEFT JOIN agent_workflow_legacy_dataflows l ON l.workflow_id=d.id` + awProjectionJoin
const awRunQuery = `SELECT r.record, COALESCE(l.through_revision,0), COALESCE(p.mode,'') FROM agent_workflow_runs r
 LEFT JOIN agent_workflow_legacy_dataflows l ON l.workflow_id=r.workflow_id
 LEFT JOIN agent_workflow_start_projections p ON p.workflow_id=r.workflow_id AND p.projected_hash=json_extract(CAST(r.record AS TEXT),'$.version_id')`

func awStoredVersion(q queryer, workflowID, versionID string) (af.Definition, error) {
	return awDecodeDefinition(q.QueryRow(`SELECT v.definition, COALESCE(l.through_revision,0), '', '' FROM agent_workflow_versions v
 LEFT JOIN agent_workflow_legacy_dataflows l ON l.workflow_id=v.workflow_id WHERE v.workflow_id=? AND v.version_id=?`, workflowID, versionID))
}

func awLegacyThrough(q queryer, workflowID string) (int, error) {
	var through int
	err := q.QueryRow(`SELECT COALESCE((SELECT through_revision FROM agent_workflow_legacy_dataflows WHERE workflow_id=?),0)`, workflowID).Scan(&through)
	return through, err
}

// Restore the reviewed version identity only when its content including mode
// validates. Callers already checked the stored r75 hash of the input.
func awRestoreProjectedVersion(d *af.Definition, mode, nativeHash string) error {
	if nativeHash == "" {
		return nil
	}
	d.StartMode, d.DefinitionHash = mode, nativeHash
	if af.Hash(*d) != nativeHash {
		return fmt.Errorf("%w: internal workflow start-mode integrity check", ErrConflict)
	}
	return nil
}
