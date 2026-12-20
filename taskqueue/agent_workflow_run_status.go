package taskqueue

// AWRunStatus contains only the metadata needed by the always-visible Agent
// workflow entry. It deliberately excludes the frozen definition, inputs,
// execution transcripts and artifacts from periodic status requests.
type AWRunStatus struct {
	ID              string `json:"id"`
	WorkflowID      string `json:"workflow_id"`
	Name            string `json:"name"`
	Status          string `json:"status"`
	CancelRequested bool   `json:"cancel_requested"`
	CreatedAt       int64  `json:"created_at"`
	StartedAt       int64  `json:"started_at,omitempty"`
	UpdatedAt       int64  `json:"updated_at"`
}

// AWActiveRunStatus reads every nonterminal Run in this exact owner/Agent
// scope. No historical record is rewritten or decoded into a full Run.
func (s *Store) AWActiveRunStatus(owner, agent string) ([]AWRunStatus, error) {
	if err := awScope(owner, agent); err != nil {
		return nil, err
	}
	rows, err := s.db.Query(`SELECT id,workflow_id,
 COALESCE(json_extract(CAST(record AS TEXT),'$.definition.name'),''),
 json_extract(CAST(record AS TEXT),'$.status'),
 COALESCE(json_extract(CAST(record AS TEXT),'$.cancel_requested'),0),created_at,
 COALESCE((SELECT MIN(q.started_at) FROM agent_workflow_executions e
 JOIN taskqueue_runs q ON q.id=e.execution_id WHERE e.run_id=r.id AND q.started_at>0),0),
 COALESCE(json_extract(CAST(record AS TEXT),'$.updated_at'),created_at)
 FROM agent_workflow_runs r WHERE owner_id=? AND agent_id=?
 AND json_extract(CAST(record AS TEXT),'$.status') IN ('queued','running','waiting_confirmation')
 ORDER BY created_at DESC,id DESC`, owner, agent)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AWRunStatus{}
	for rows.Next() {
		var row AWRunStatus
		if err := rows.Scan(&row.ID, &row.WorkflowID, &row.Name, &row.Status, &row.CancelRequested, &row.CreatedAt, &row.StartedAt, &row.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

// AWReviewRun is an action that the current workflow record still supports.
// SourceSessionID scopes its receipt to the conversation that admitted the run.
type AWReviewRun struct {
	ID, WorkflowID, SourceSessionID, Name, Status, StepID string
}

// Use the same eligibility predicate for displaying the action and for
// enabling a reviewed trial in a write transaction. Looking up the newest
// run per draft avoids opening every historical execution on each poll.
const awLatestTrialJoin = ` FROM agent_workflow_definitions d JOIN agent_workflow_runs r ON r.id=(
 SELECT newest.id FROM agent_workflow_runs newest WHERE newest.owner_id=d.owner_id AND newest.agent_id=d.agent_id
 AND newest.workflow_id=d.id ORDER BY newest.created_at DESC,newest.id DESC LIMIT 1)` + awProjectionJoin + `
 WHERE d.owner_id=? AND d.agent_id=?
 AND json_extract(CAST(r.record AS TEXT),'$.status')='completed' AND json_extract(CAST(r.record AS TEXT),'$.trial')=1
 AND json_extract(CAST(r.record AS TEXT),'$.node_test') IS NULL
 AND NOT COALESCE(json_extract(CAST(d.definition AS TEXT),'$.deleted'),0)
 AND NOT COALESCE(json_extract(CAST(d.definition AS TEXT),'$.archived'),0)
 AND json_extract(CAST(r.record AS TEXT),'$.version_id') IN (p.native_hash,json_extract(CAST(d.definition AS TEXT),'$.definition_hash'))
 AND json_extract(CAST(d.definition AS TEXT),'$.revision')=json_extract(CAST(r.record AS TEXT),'$.definition.revision')`

// AWReviewRuns returns real confirmation steps and, when requested, successful
// whole-workflow trials of the current, still-disabled draft. A newer run
// supersedes a trial suggestion, even if that newer attempt failed.
func (s *Store) AWReviewRuns(owner, agent string, includeTrials bool) ([]AWReviewRun, error) {
	if err := awScope(owner, agent); err != nil {
		return nil, err
	}
	rows, err := s.db.Query(`SELECT id,workflow_id,source,name,status,step_id FROM (
 SELECT r.id,r.workflow_id,r.created_at,json_extract(CAST(r.record AS TEXT),'$.source_session_id') AS source,
 json_extract(CAST(d.definition AS TEXT),'$.name') AS name,'waiting_confirmation' AS status,json_extract(step.value,'$.step_id') AS step_id
 FROM agent_workflow_runs r JOIN agent_workflow_definitions d ON d.id=r.workflow_id AND d.owner_id=r.owner_id AND d.agent_id=r.agent_id
 JOIN json_each(CAST(r.record AS TEXT),'$.steps') AS step
 WHERE r.owner_id=? AND r.agent_id=? AND json_extract(CAST(r.record AS TEXT),'$.status') IN ('queued','running','waiting_confirmation')
 AND json_extract(CAST(r.record AS TEXT),'$.source_session_id') IS NOT NULL AND NOT COALESCE(json_extract(CAST(r.record AS TEXT),'$.cancel_requested'),0)
 AND json_extract(step.value,'$.status')='waiting_confirmation'
 UNION ALL
 SELECT r.id,r.workflow_id,r.created_at,json_extract(CAST(r.record AS TEXT),'$.source_session_id'),
 json_extract(CAST(d.definition AS TEXT),'$.name'),'completed','' `+awLatestTrialJoin+
		` AND ? AND COALESCE(json_extract(CAST(d.definition AS TEXT),'$.enabled_version'),'')='' AND json_extract(CAST(r.record AS TEXT),'$.source_session_id') IS NOT NULL
 ) ORDER BY created_at DESC,id DESC,step_id`, owner, agent, owner, agent, includeTrials)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []AWReviewRun
	for rows.Next() {
		var row AWReviewRun
		if err := rows.Scan(&row.ID, &row.WorkflowID, &row.SourceSessionID, &row.Name, &row.Status, &row.StepID); err != nil {
			return nil, err
		}
		result = append(result, row)
	}
	return result, rows.Err()
}
