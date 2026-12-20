package taskqueue

// Deleting a workflow together with its history: the panel's 彻底删除. The
// soft delete (AWEdit "delete") only stops a workflow and keeps everything;
// this removes every ledger row that belongs to it. It takes two
// transactions with the host's own cleanup between them
// (web/agent_workflow_purge.go):
//
//  1. AWPreparePurge checks the account's scope, the revision the person saw
//     and that nothing is running, and stops the workflow the way a soft
//     delete does: no Run can start any more and its event bindings stop
//     listening. It lists what the Runs left outside the ledger: their
//     folders and the conversations their steps ran in.
//  2. The host removes those conversations, folders and saved artifacts.
//  3. AWPurge checks that the same Runs are still all there is, and removes
//     the rows: the definition, its versions, edit receipts and layout, the
//     Runs with their queue executions, admissions and confirmation commands,
//     and the event bindings with their receipts, history and the Runs'
//     origins.
//
// When the host fails between the two, the workflow stays deleted with its
// rows, in the removed list, and the same purge can simply be asked for
// again. Nothing here runs at startup. Usage and billing records are not in
// this database and are never touched.

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"math"
	"slices"

	af "github.com/yosukeno/pogo/agentworkflow"
)

// AWPurgeRun is what one Run left outside the ledger.
type AWPurgeRun struct {
	ID string
	// Workspace is the Run's folder as its record has it.
	Workspace string
	// Sessions are the conversations its steps ran in, sorted.
	Sessions []string
}

// AWPurgePlan is a stopped workflow about to go with its history.
type AWPurgePlan struct {
	OwnerID, AgentID, WorkflowID, Name string
	// Revision is the deleted workflow's, which AWPurge expects to find.
	Revision int
	Runs     []AWPurgeRun
	// Bindings is how many event bindings go with it.
	Bindings int
}

const awPurgeBusy = "流程仍有运行或等待确认，请先结束运行后再删除"

// AWPreparePurge is the first step of deleting a workflow with its history.
// removedOnly accepts only a workflow already in the removed list (deleted or
// archived), for clearing that list.
func (s *Store) AWPreparePurge(owner, agent, id string, expectedRevision int, removedOnly bool) (AWPurgePlan, error) {
	if err := awScope(owner, agent); err != nil {
		return AWPurgePlan{}, err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return AWPurgePlan{}, err
	}
	defer tx.Rollback()
	d, err := awGet(tx, owner, agent, id)
	if err != nil {
		return AWPurgePlan{}, err
	}
	if d.Revision != expectedRevision {
		return AWPurgePlan{}, ErrConflict
	}
	if removedOnly && !d.Deleted && !d.Archived {
		return AWPurgePlan{}, conflictBecause("只能彻底删除「已移除」里的工作流")
	}
	if err = awPurgeReady(tx, owner, agent, d.ID); err != nil {
		return AWPurgePlan{}, err
	}
	if !d.Deleted {
		// The tombstone of a soft delete, in the same transaction as the
		// check above: no Run can be admitted between the two.
		if d.Revision == math.MaxInt {
			return AWPurgePlan{}, ErrConflict
		}
		d.Deleted, d.Archived, d.EnabledVersion = true, true, ""
		d.Revision++
		if d.Inputs == nil {
			d.Inputs = []af.Input{}
		}
		if d.Steps == nil {
			d.Steps = []af.Step{}
		}
		d.UpdatedAt = now()
		d.CanonicalizeStartMode()
		d.DefinitionHash = af.Hash(d)
		if err = awSaveDefinition(tx, d); err != nil {
			return AWPurgePlan{}, err
		}
		if err = pauseMCPEventVersion(tx, d); err != nil {
			return AWPurgePlan{}, err
		}
	}
	plan := AWPurgePlan{OwnerID: owner, AgentID: agent, WorkflowID: d.ID, Name: d.Name, Revision: d.Revision}
	if plan.Runs, err = awPurgeRuns(tx, owner, agent, d.ID); err != nil {
		return AWPurgePlan{}, err
	}
	if err = tx.QueryRow(`SELECT count(*) FROM mcp_event_subscriptions WHERE workflow_id=?`, d.ID).Scan(&plan.Bindings); err != nil {
		return AWPurgePlan{}, err
	}
	return plan, tx.Commit()
}

// AWPurge is the last step: it removes the rows of a workflow that
// AWPreparePurge stopped, once the host has removed what plan lists.
func (s *Store) AWPurge(plan AWPurgePlan) error {
	if err := awScope(plan.OwnerID, plan.AgentID); err != nil {
		return err
	}
	owner, agent, id := plan.OwnerID, plan.AgentID, plan.WorkflowID
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	d, err := awGet(tx, owner, agent, id)
	if err != nil {
		return err
	}
	if !d.Deleted || d.Revision != plan.Revision {
		return conflictBecause("工作流在删除过程中变了，请刷新后重试")
	}
	if err = awPurgeReady(tx, owner, agent, id); err != nil {
		return err
	}
	runs, err := awPurgeRuns(tx, owner, agent, id)
	if err != nil {
		return err
	}
	if !slices.EqualFunc(runs, plan.Runs, func(a, b AWPurgeRun) bool {
		return a.ID == b.ID && a.Workspace == b.Workspace && slices.Equal(a.Sessions, b.Sessions)
	}) {
		return conflictBecause("工作流的运行记录在删除过程中变了，请刷新后重试")
	}
	runIDs := make([]string, len(runs))
	for i, r := range runs {
		runIDs[i] = r.ID
	}
	subIDs, err := awStrings(tx, `SELECT id FROM mcp_event_subscriptions WHERE workflow_id=?`, id)
	if err != nil {
		return err
	}
	runList, _ := json.Marshal(runIDs)
	subList, _ := json.Marshal(subIDs)
	executions := []string{}
	for _, query := range []string{
		`SELECT execution_id FROM agent_workflow_executions WHERE run_id IN (SELECT value FROM json_each(?))`,
		`SELECT execution_id FROM agent_workflow_admissions WHERE run_id IN (SELECT value FROM json_each(?))`,
		`SELECT execution_id FROM agent_workflow_commands WHERE execution_id IS NOT NULL AND run_id IN (SELECT value FROM json_each(?))`,
		`SELECT execution_id FROM mcp_event_receipts WHERE execution_id IS NOT NULL AND run_id IN (SELECT value FROM json_each(?))`,
		`SELECT id FROM taskqueue_runs WHERE task_id IN (SELECT 'agent-workflow-run:'||value FROM json_each(?))`,
	} {
		found, err := awStrings(tx, query, string(runList))
		if err != nil {
			return err
		}
		executions = append(executions, found...)
	}
	slices.Sort(executions)
	executionList, _ := json.Marshal(slices.Compact(executions))
	const in = ` IN (SELECT value FROM json_each(?))`
	// Children before parents: the foreign keys are checked at each
	// statement, so a row this list missed fails the whole transaction
	// instead of being left pointing at nothing.
	for _, step := range []struct {
		query string
		args  []any
	}{
		{`DELETE FROM mcp_event_receipts WHERE subscription_id` + in + ` OR run_id` + in, []any{string(subList), string(runList)}},
		{`DELETE FROM mcp_event_run_origins WHERE subscription_id` + in + ` OR run_id` + in + ` OR root_run_id` + in, []any{string(subList), string(runList), string(runList)}},
		{`DELETE FROM mcp_event_origin_grants WHERE root_run_id` + in, []any{string(runList)}},
		{`DELETE FROM mcp_event_history WHERE subscription_id` + in, []any{string(subList)}},
		{`DELETE FROM mcp_event_create_requests WHERE subscription_id` + in, []any{string(subList)}},
		{`DELETE FROM mcp_event_stages WHERE subscription_id` + in, []any{string(subList)}},
		{`DELETE FROM mcp_event_subscriptions WHERE id` + in, []any{string(subList)}},
		{`DELETE FROM agent_workflow_commands WHERE run_id` + in, []any{string(runList)}},
		{`DELETE FROM agent_workflow_admissions WHERE run_id` + in + ` OR (owner_id=? AND agent_id=? AND workflow_id=?)`, []any{string(runList), owner, agent, id}},
		{`DELETE FROM agent_workflow_executions WHERE run_id` + in, []any{string(runList)}},
		{`DELETE FROM taskqueue_runs WHERE id` + in, []any{string(executionList)}},
		{`DELETE FROM agent_workflow_runs WHERE id` + in + ` AND owner_id=? AND agent_id=? AND workflow_id=?`, []any{string(runList), owner, agent, id}},
		{`DELETE FROM agent_workflow_layout_edits WHERE workflow_id=?`, []any{id}},
		{`DELETE FROM agent_workflow_layouts WHERE workflow_id=?`, []any{id}},
		{`DELETE FROM agent_workflow_legacy_dataflows WHERE workflow_id=?`, []any{id}},
		{`DELETE FROM agent_workflow_start_projections WHERE workflow_id=?`, []any{id}},
		{`DELETE FROM agent_workflow_versions WHERE workflow_id=?`, []any{id}},
		// Edit receipts hold the whole definition they answered with. One that
		// is not JSON is no reason to keep the rest of the workflow.
		{`DELETE FROM agent_workflow_edits WHERE owner_id=? AND agent_id=?
 AND CASE WHEN json_valid(CAST(response AS TEXT)) THEN json_extract(CAST(response AS TEXT),'$.id') END=?`, []any{owner, agent, id}},
		{`DELETE FROM agent_workflow_definitions WHERE id=? AND owner_id=? AND agent_id=?`, []any{id, owner, agent}},
	} {
		if _, err = tx.Exec(step.query, step.args...); err != nil {
			return fmt.Errorf("彻底删除工作流失败，没有删除任何记录：%w", err)
		}
	}
	return tx.Commit()
}

// awPurgeReady refuses while anything of the workflow is still under way:
// an unfinished Run, a queue segment still exiting, or an event being
// admitted (its folder exists, its Run not yet).
func awPurgeReady(q queryer, owner, agent, id string) error {
	busy, err := awWorkflowActive(q, owner, agent, id)
	if err != nil {
		return err
	}
	if !busy {
		err = q.QueryRow(`SELECT EXISTS(SELECT 1 FROM mcp_event_stages z JOIN mcp_event_subscriptions s ON s.id=z.subscription_id WHERE s.workflow_id=?)`, id).Scan(&busy)
		if err != nil {
			return err
		}
	}
	if busy {
		return fmt.Errorf("%w: %s", ErrConflict, awPurgeBusy)
	}
	// A binding names its workflow by ID only. One that is not this account's
	// and Agent's would be someone else's data: leave it, and the workflow.
	var foreign bool
	if err = q.QueryRow(`SELECT EXISTS(SELECT 1 FROM mcp_event_subscriptions s LEFT JOIN mcp_event_grants g ON g.id=s.grant_id
 WHERE s.workflow_id=? AND (g.owner_id IS NULL OR g.owner_id<>? OR s.agent_id<>?))`, id, owner, agent).Scan(&foreign); err != nil {
		return err
	}
	if foreign {
		return conflictBecause("有不属于这个账号的事件绑定指向这个工作流")
	}
	return nil
}

// awPurgeRuns lists the workflow's Runs, by ID, with what each left outside
// the ledger. A record that cannot be read still goes; it only cannot say
// where its folder was.
func awPurgeRuns(q queryer, owner, agent, id string) ([]AWPurgeRun, error) {
	rows, err := q.Query(`SELECT id,record FROM agent_workflow_runs WHERE owner_id=? AND agent_id=? AND workflow_id=? ORDER BY id`, owner, agent, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AWPurgeRun{}
	for rows.Next() {
		var rid string
		var raw []byte
		if err = rows.Scan(&rid, &raw); err != nil {
			return nil, err
		}
		run := AWPurgeRun{ID: rid, Sessions: []string{}}
		var r af.Run
		if json.Unmarshal(raw, &r) == nil && r.ID == rid {
			run.Workspace = r.Workspace
			add := func(session string) {
				if session != "" && !slices.Contains(run.Sessions, session) {
					run.Sessions = append(run.Sessions, session)
				}
			}
			add(r.ExecutionSessionID)
			for _, step := range r.Steps {
				add(step.SessionID)
				// What a resume kept of earlier attempts (AWResume).
				add(step.ResumeSessionID)
				for _, earlier := range step.EarlierSessionIDs {
					add(earlier)
				}
				if step.Repeat != nil {
					for _, item := range step.Repeat.Items {
						add(item.SessionID)
					}
				}
			}
			slices.Sort(run.Sessions)
		}
		out = append(out, run)
	}
	return out, rows.Err()
}

func awStrings(q queryer, query string, args ...any) ([]string, error) {
	rows, err := q.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var value sql.NullString
		if err = rows.Scan(&value); err != nil {
			return nil, err
		}
		if value.Valid {
			out = append(out, value.String)
		}
	}
	return out, rows.Err()
}
