package taskqueue

// Deleting an Agent with everything it had (web/agent_purge.go). Each
// account's workflows on it go one at a time through the workflow purge
// (agent_workflow_purge.go); what this file adds is finding them across the
// accounts, stopping what would start new work, and, once the workflows are
// gone, removing the Agent's other rows: its schedule and sentinel queue
// executions and the edit receipts of workflows it no longer has. Usage and
// billing records are not in this database and are never touched.

import (
	"errors"
	"fmt"
)

// AgentWorkflow names one account's workflow on an Agent.
type AgentWorkflow struct {
	OwnerID, WorkflowID string
}

// AgentRun names an unfinished workflow Run on an Agent.
type AgentRun struct {
	OwnerID, WorkflowID, RunID string
}

func agentScope(agent string) error {
	if !validText(agent, 256, true) {
		return fmt.Errorf("%w: invalid Agent", ErrConflict)
	}
	return nil
}

// AgentWorkflows lists every account's workflows on an Agent, deleted and
// archived ones included, in a stable order.
func (s *Store) AgentWorkflows(agent string) ([]AgentWorkflow, error) {
	if err := agentScope(agent); err != nil {
		return nil, err
	}
	rows, err := s.db.Query(`SELECT owner_id,id FROM agent_workflow_definitions WHERE agent_id=? ORDER BY owner_id,id`, agent)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AgentWorkflow{}
	for rows.Next() {
		var w AgentWorkflow
		if err = rows.Scan(&w.OwnerID, &w.WorkflowID); err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

// AgentUnfinishedRuns lists the workflow Runs on an Agent that have not
// ended: queued, running or waiting for a confirmation.
func (s *Store) AgentUnfinishedRuns(agent string) ([]AgentRun, error) {
	if err := agentScope(agent); err != nil {
		return nil, err
	}
	rows, err := s.db.Query(`SELECT owner_id,workflow_id,id FROM agent_workflow_runs WHERE agent_id=?
 AND COALESCE(json_extract(CAST(record AS TEXT),'$.status'),'') NOT IN ('completed','failed','cancelled','interrupted') ORDER BY owner_id,workflow_id,id`, agent)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AgentRun{}
	for rows.Next() {
		var r AgentRun
		if err = rows.Scan(&r.OwnerID, &r.WorkflowID, &r.RunID); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// PauseAgentEvents stops every event binding of an Agent's workflows, as
// changing a workflow's version does: no new event is taken for them, and
// their listeners stop at the runtime's next reconciliation.
func (s *Store) PauseAgentEvents(agent string) error {
	if err := agentScope(agent); err != nil {
		return err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	const enabled = ` WHERE agent_id=? AND enabled=1`
	stamp := now()
	if _, err = tx.Exec(`INSERT INTO mcp_event_history(subscription_id,grant_id,at,kind,actor,reason,event_id)
 SELECT id,grant_id,?,'paused_version','','agent_deleted','' FROM mcp_event_subscriptions`+enabled, stamp, agent); err != nil {
		return err
	}
	if _, err = tx.Exec(`UPDATE mcp_event_subscriptions SET state='paused_version',last_reason='agent_deleted',
 enabled=0,generation=generation+1,revision=revision+1,updated_at=?`+enabled, stamp, agent); err != nil {
		return err
	}
	return tx.Commit()
}

// ErrAgentBusy is what PurgeAgentRows answers while the Agent still has
// queue executions that have not ended.
var ErrAgentBusy = errors.New("taskqueue: the Agent still has unfinished executions")

// PurgeAgentRows removes what is left of an Agent in this database once each
// of its workflows went with its history: the queue executions of its
// schedules and sentinels (the task center's entries) and the edit receipts
// of its workflows. A row that something still points at makes the whole
// transaction fail, as in the workflow purge, rather than leave a reference
// to nothing.
func (s *Store) PurgeAgentRows(agent string) error {
	if err := agentScope(agent); err != nil {
		return err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var busy bool
	if err = tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM taskqueue_runs WHERE agent_id=? AND status IN ('queued','running'))`, agent).Scan(&busy); err != nil {
		return err
	}
	if busy {
		return ErrAgentBusy
	}
	var workflows bool
	if err = tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM agent_workflow_definitions WHERE agent_id=?)`, agent).Scan(&workflows); err != nil {
		return err
	}
	if workflows {
		return conflictBecause("这个 Agent 还有工作流没有删掉")
	}
	for _, query := range []string{
		`DELETE FROM agent_workflow_admissions WHERE agent_id=?`,
		`DELETE FROM agent_workflow_edits WHERE agent_id=?`,
		`DELETE FROM taskqueue_runs WHERE agent_id=?`,
	} {
		if _, err = tx.Exec(query, agent); err != nil {
			return fmt.Errorf("删除 Agent 的任务记录失败，没有删除任何记录：%w", err)
		}
	}
	return tx.Commit()
}

// AgentCounts is what the delete dialog says of an Agent's rows here.
type AgentCounts struct {
	Workflows int
}

// CountAgent counts an Agent's workflows across the accounts, deleted and
// archived ones included: they go too.
func (s *Store) CountAgent(agent string) (AgentCounts, error) {
	var c AgentCounts
	if err := agentScope(agent); err != nil {
		return c, err
	}
	err := s.db.QueryRow(`SELECT count(*) FROM agent_workflow_definitions WHERE agent_id=?`, agent).Scan(&c.Workflows)
	return c, err
}
