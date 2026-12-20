package taskqueue

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"

	af "github.com/yosukeno/pogo/agentworkflow"
)

// awDumpRows is every row of every table as one line of text, counted. It is
// how the purge tests check two things at once: nothing that names a purged
// workflow, Run, execution or binding is left, and nothing else changed.
func awDumpRows(t *testing.T, s *Store) map[string]int {
	t.Helper()
	rows, err := s.db.Query(`SELECT name FROM sqlite_schema WHERE type='table' AND name NOT LIKE 'sqlite_%' ORDER BY name`)
	if err != nil {
		t.Fatal(err)
	}
	var tables []string
	for rows.Next() {
		var name string
		if err = rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		tables = append(tables, name)
	}
	if err = rows.Close(); err != nil {
		t.Fatal(err)
	}
	out := map[string]int{}
	for _, table := range tables {
		r, err := s.db.Query(`SELECT * FROM "` + table + `"`)
		if err != nil {
			t.Fatal(err)
		}
		columns, err := r.Columns()
		if err != nil {
			t.Fatal(err)
		}
		for r.Next() {
			values := make([]any, len(columns))
			targets := make([]any, len(columns))
			for i := range values {
				targets[i] = &values[i]
			}
			if err = r.Scan(targets...); err != nil {
				t.Fatal(err)
			}
			line := []string{table}
			for i, value := range values {
				if b, ok := value.([]byte); ok {
					value = string(b)
				}
				line = append(line, fmt.Sprintf("%s=%v", columns[i], value))
			}
			out[strings.Join(line, "\x1f")]++
		}
		if err = r.Close(); err != nil {
			t.Fatal(err)
		}
	}
	return out
}

func awForeignKeysIntact(t *testing.T, s *Store) {
	t.Helper()
	rows, err := s.db.Query(`PRAGMA foreign_key_check`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	if rows.Next() {
		var table, parent string
		var row, index any
		_ = rows.Scan(&table, &row, &parent, &index)
		t.Fatalf("dangling reference in %s (row %v) to %s", table, row, parent)
	}
}

// awTerminalTrial admits a trial Run and stops it while it is still queued.
func awTerminalTrial(t *testing.T, s *Store, d af.Definition, id string) af.Run {
	t.Helper()
	r := awRunFixture(d, id)
	if len(d.Inputs) == 0 {
		r.Inputs = map[string]string{}
	}
	r, _, _, err := s.AWAdmit(r, "trial-"+id)
	if err != nil {
		t.Fatal(err)
	}
	if r, err = s.AWCancel(d.OwnerID, d.AgentID, d.ID, r.ID); err != nil || r.Status != af.Cancelled {
		t.Fatalf("stop %s: %+v %v", id, r, err)
	}
	return r
}

func TestAgentWorkflowPurgeRemovesEveryLedgerTraceAndNothingElse(t *testing.T) {
	s, _ := testStore(t)
	sub, d := eventSetup(t, s)
	owner, agent := d.OwnerID, d.AgentID

	// Two event Runs with receipts and origins, a retry that inherits the
	// first one's origin, and a skipped event's receipt.
	first := eventRun(d, "afr_purge_event_a")
	if err := s.MCPStageEventRun(sub, first.ID, first.Workspace); err != nil {
		t.Fatal(err)
	}
	sub, receiptA, _, err := s.AWAdmitMCPEvent(sub, "A", eventString("p1"), &first)
	if err != nil {
		t.Fatal(err)
	}
	second := eventRun(d, "afr_purge_event_b")
	sub, receiptB, _, err := s.AWAdmitMCPEvent(sub, "B", eventString("p2"), &second)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.db.Exec(`INSERT INTO mcp_event_receipts(subscription_id,event_id,version_id,revision,at,outcome,actor,reason)
 VALUES(?,'C',?,?,1,'skipped','alice','not needed')`, sub.ID, sub.VersionID, sub.Revision); err != nil {
		t.Fatal(err)
	}
	for _, r := range []af.Run{first, second} {
		if _, err = s.AWCancel(owner, agent, d.ID, r.ID); err != nil {
			t.Fatal(err)
		}
	}
	retry := first
	retry.ID, retry.RetryOf = "afr_purge_retry_a", first.ID
	retry.Workspace = "agents/agent/workflow-runs/" + retry.ID
	retried, retryExecution, _, err := s.AWAdmit(retry, "retry-a")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.AWCancel(owner, agent, d.ID, retried.ID); err != nil {
		t.Fatal(err)
	}

	// A trial that waited for a person, was confirmed, then stopped: its
	// confirmation command, both queue segments and its conversations.
	trial, segment, _, err := s.AWAdmit(awRunFixture(d, "afr_purge_trial"), "trial")
	if err != nil {
		t.Fatal(err)
	}
	trial, segment = awWaiting(t, s, trial, segment)
	_, continuation, _, err := s.AWConfirm(owner, agent, d.ID, trial.ID, "confirm-key", "可以继续")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.Finish(segment.ID, segment.Revision, Outcome{Status: Completed}); err != nil {
		t.Fatal(err)
	}
	if trial, err = s.AWCancel(owner, agent, d.ID, trial.ID); err != nil || trial.Status != af.Cancelled {
		t.Fatalf("stop confirmed trial %+v %v", trial, err)
	}
	// Node and iteration conversations are recorded on the steps.
	trial.Steps[0].SessionID = "node-session-collect"
	trial.Steps[2].Repeat = &af.RepeatRun{Kind: "iteration", Total: 1, Items: []af.RepeatItem{{Index: 0, Status: af.Completed, SessionID: "item-session-report"}}}
	raw, _ := json.Marshal(trial)
	if _, err = s.db.Exec(`UPDATE agent_workflow_runs SET record=? WHERE id=?`, raw, trial.ID); err != nil {
		t.Fatal(err)
	}

	// Layout, its receipt, and the classification an r75 database carries.
	positions := map[string]af.Position{}
	for i, step := range d.Steps {
		positions[step.ID] = af.Position{X: float64(40 + 200*i), Y: 80}
	}
	if _, _, err = s.AWSaveLayout(owner, agent, d.ID, af.LayoutSave{RequestID: "layout-1", ExpectedDefinitionRevision: d.Revision, Positions: positions}); err != nil {
		t.Fatal(err)
	}
	if _, err = s.db.Exec(`INSERT INTO agent_workflow_legacy_dataflows(workflow_id,through_revision) VALUES(?,1)`, d.ID); err != nil {
		t.Fatal(err)
	}
	// A receipt that is not JSON (of nothing in particular) must not stop the purge.
	if _, err = s.db.Exec(`INSERT INTO agent_workflow_edits(owner_id,agent_id,request_key,fingerprint,response) VALUES(?,?,'unreadable','x',X'00FF')`, owner, agent); err != nil {
		t.Fatal(err)
	}

	// What must stay: another workflow of the same Agent and account, and
	// another account's, each with a Run of its own.
	kept, _, err := s.AWEdit(owner, agent, af.EditRequest{Action: "create", RequestID: "create-kept", Name: "保留的流程", Steps: []af.Step{{ID: "review", Kind: "confirm", Prompt: "核对"}}})
	if err != nil {
		t.Fatal(err)
	}
	keptRun := awTerminalTrial(t, s, kept, "afr_kept_trial")
	bob := awFixture(t, s, "bob", "research")
	bobRun := awTerminalTrial(t, s, bob, "afr_bob_trial")

	for table, want := range map[string]string{
		"agent_workflow_start_projections": `SELECT count(*) FROM agent_workflow_start_projections WHERE workflow_id=?`,
		"agent_workflow_versions":          `SELECT count(*) FROM agent_workflow_versions WHERE workflow_id=?`,
		"agent_workflow_layouts":           `SELECT count(*) FROM agent_workflow_layouts WHERE workflow_id=?`,
		"agent_workflow_commands":          `SELECT count(*) FROM agent_workflow_commands c JOIN agent_workflow_runs r ON r.id=c.run_id WHERE r.workflow_id=?`,
		"mcp_event_origin_grants":          `SELECT count(*) FROM mcp_event_origin_grants o JOIN agent_workflow_runs r ON r.id=o.root_run_id WHERE r.workflow_id=?`,
	} {
		var count int
		if err = s.db.QueryRow(want, d.ID).Scan(&count); err != nil || count == 0 {
			t.Fatalf("fixture has no %s rows (%v)", table, err)
		}
	}

	before := awDumpRows(t, s)
	plan, err := s.AWPreparePurge(owner, agent, d.ID, d.Revision, false)
	if err != nil {
		t.Fatal(err)
	}
	// The first step stops the workflow the way deleting it does: no Run can
	// start and its binding stops listening, before anything is removed.
	tomb, err := s.AWGet(owner, agent, d.ID)
	if err != nil || !tomb.Deleted || tomb.EnabledVersion != "" || tomb.Revision != d.Revision+1 || plan.Revision != tomb.Revision {
		t.Fatalf("not stopped before cleanup: %+v plan %+v %v", tomb, plan, err)
	}
	if paused, err := s.MCPEventSubscription(sub.OwnerID, sub.AccountID, sub.ID); err != nil || paused.Enabled {
		t.Fatalf("binding still listening: %+v %v", paused, err)
	}
	if _, _, _, err = s.AWAdmit(awRunFixture(d, "afr_too_late"), "too-late"); !errors.Is(err, ErrConflict) {
		t.Fatalf("a Run started during the purge: %v", err)
	}
	if plan.OwnerID != owner || plan.AgentID != agent || plan.WorkflowID != d.ID || plan.Name != d.Name || plan.Bindings != 1 {
		t.Fatalf("plan %+v", plan)
	}
	ids := []string{}
	for _, r := range plan.Runs {
		ids = append(ids, r.ID)
		if r.Workspace != "agents/agent/workflow-runs/"+r.ID {
			t.Errorf("run %s folder %q", r.ID, r.Workspace)
		}
	}
	slices.Sort(ids)
	if want := []string{first.ID, second.ID, retried.ID, trial.ID}; !slices.Equal(ids, func() []string { slices.Sort(want); return want }()) {
		t.Fatalf("plan runs %v", ids)
	}
	for _, r := range plan.Runs {
		if r.ID == trial.ID && !slices.Equal(r.Sessions, []string{"execution-session-afr_purge_trial", "item-session-report", "node-session-collect"}) {
			t.Fatalf("trial conversations %v", r.Sessions)
		}
		if r.ID != trial.ID && len(r.Sessions) != 0 {
			t.Fatalf("run %s conversations %v", r.ID, r.Sessions)
		}
	}

	if err = s.AWPurge(plan); err != nil {
		t.Fatal(err)
	}
	after := awDumpRows(t, s)
	executions := []string{receiptA.ExecutionID, receiptB.ExecutionID, retryExecution.ID, segment.ID, continuation.ID}
	gone := append([]string{d.ID, sub.ID}, append(ids, executions...)...)
	mentions := func(line string) bool {
		return slices.ContainsFunc(gone, func(id string) bool { return id != "" && strings.Contains(line, id) })
	}
	for line, n := range before {
		if !mentions(line) && after[line] != n {
			t.Errorf("purge changed a row of something else:\n%s", strings.ReplaceAll(line, "\x1f", " | "))
		}
	}
	for line := range after {
		if mentions(line) {
			t.Errorf("purge left a trace:\n%s", strings.ReplaceAll(line, "\x1f", " | "))
		}
	}
	awForeignKeysIntact(t, s)

	if _, err = s.AWGet(owner, agent, d.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("definition still readable: %v", err)
	}
	if runs, err := s.AWRuns(owner, agent, d.ID); err != nil || len(runs) != 0 {
		t.Fatalf("runs still listed: %+v %v", runs, err)
	}
	if listed, err := s.AWList(owner, agent, true); err != nil || len(listed) != 1 || listed[0].ID != kept.ID {
		t.Fatalf("removed list %+v %v", listed, err)
	}
	if _, err = s.MCPEventSubscription(sub.OwnerID, sub.AccountID, sub.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("binding still there: %v", err)
	}
	if _, err = s.MCPEventRunOrigin(first.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("origin still there: %v", err)
	}
	for _, id := range executions {
		if _, err = s.Get(id); !errors.Is(err, ErrNotFound) {
			t.Fatalf("queue execution %s still there: %v", id, err)
		}
	}
	if grants, err := s.MCPEventGrants(sub.OwnerID, sub.AccountID); err != nil || len(grants) != 1 {
		t.Fatalf("the account's grant went with the binding: %+v %v", grants, err)
	}
	if r, err := s.AWRun(owner, agent, kept.ID, keptRun.ID); err != nil || r.ID != keptRun.ID {
		t.Fatalf("another workflow's Run: %v", err)
	}
	if r, err := s.AWRun("bob", "research", bob.ID, bobRun.ID); err != nil || r.ID != bobRun.ID {
		t.Fatalf("another account's Run: %v", err)
	}
	if err = s.AWPurge(plan); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a second purge of the same plan: %v", err)
	}
}

func TestAgentWorkflowPurgeRefusesOtherScopesStaleRevisionsAndUnfinishedRuns(t *testing.T) {
	s, _ := testStore(t)
	d := awFixture(t, s, "alice", "research")
	for _, scope := range [][2]string{{"bob", "research"}, {"alice", "other-agent"}} {
		if _, err := s.AWPreparePurge(scope[0], scope[1], d.ID, d.Revision, false); !errors.Is(err, ErrNotFound) {
			t.Fatalf("%v reached alice's workflow: %v", scope, err)
		}
	}
	if _, err := s.AWPreparePurge("alice", "research", d.ID, d.Revision+1, false); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale revision: %v", err)
	}
	if _, err := s.AWPreparePurge("alice", "research", d.ID, d.Revision, true); !errors.Is(err, ErrConflict) {
		t.Fatalf("a live workflow was treated as removed: %v", err)
	}

	for _, state := range []string{"queued", "waiting_confirmation", "cancelled_segment_exiting"} {
		t.Run(state, func(t *testing.T) {
			s, _ := testStore(t)
			d := awFixture(t, s, "alice", "research")
			r, q, _, err := s.AWAdmit(awRunFixture(d, "afr_busy"), "busy")
			if err != nil {
				t.Fatal(err)
			}
			if state != "queued" {
				r, q = awWaiting(t, s, r, q)
			}
			if state == "cancelled_segment_exiting" {
				// Stopping a wait ends the logical Run at once; its dispatcher
				// segment is still on its way out.
				if r, err = s.AWCancel("alice", "research", d.ID, r.ID); err != nil || r.Status != af.Cancelled {
					t.Fatalf("stop %+v %v", r, err)
				}
			}
			before := awDumpRows(t, s)
			_, err = s.AWPreparePurge("alice", "research", d.ID, d.Revision, false)
			awExpect(t, err, ErrConflict)
			if !strings.Contains(err.Error(), "请先结束运行后再删除") {
				t.Fatalf("busy purge says %q", err)
			}
			if !maps.Equal(before, awDumpRows(t, s)) {
				t.Fatal("a refused purge changed the ledger")
			}
			switch state {
			case "queued":
				_, err = s.AWCancel("alice", "research", d.ID, r.ID)
			case "waiting_confirmation":
				if _, err = s.AWCancel("alice", "research", d.ID, r.ID); err == nil {
					_, err = s.Finish(q.ID, q.Revision, Outcome{Status: Cancelled})
				}
			default:
				_, err = s.Finish(q.ID, q.Revision, Outcome{Status: Cancelled})
			}
			if err != nil {
				t.Fatal(err)
			}
			plan, err := s.AWPreparePurge("alice", "research", d.ID, d.Revision, false)
			if err != nil {
				t.Fatal(err)
			}
			if err = s.AWPurge(plan); err != nil {
				t.Fatal(err)
			}
			awForeignKeysIntact(t, s)
		})
	}
}

func TestAgentWorkflowPurgeOfARemovedWorkflow(t *testing.T) {
	s, _ := testStore(t)
	d := awFixture(t, s, "alice", "research")
	r := awTerminalTrial(t, s, d, "afr_removed_trial")
	deleted, _, err := s.AWEdit("alice", "research", af.EditRequest{Action: "delete", WorkflowID: d.ID, ExpectedRevision: d.Revision, RequestID: "delete"})
	if err != nil {
		t.Fatal(err)
	}
	archived := awFixtureNamed(t, s, "alice", "research", "create-archived")
	if archived, _, err = s.AWEdit("alice", "research", af.EditRequest{Action: "archive", WorkflowID: archived.ID, ExpectedRevision: archived.Revision, RequestID: "archive"}); err != nil {
		t.Fatal(err)
	}
	// An already deleted workflow is not stamped again; the revision the
	// person saw in the removed list is the one that counts.
	if _, err = s.AWPreparePurge("alice", "research", d.ID, d.Revision, true); !errors.Is(err, ErrConflict) {
		t.Fatalf("the pre-delete revision was accepted: %v", err)
	}
	plan, err := s.AWPreparePurge("alice", "research", d.ID, deleted.Revision, true)
	if err != nil || plan.Revision != deleted.Revision || len(plan.Runs) != 1 || plan.Runs[0].ID != r.ID {
		t.Fatalf("plan %+v %v", plan, err)
	}
	if err = s.AWPurge(plan); err != nil {
		t.Fatal(err)
	}
	// The receipt of the soft delete went with it: replaying it finds nothing.
	if _, _, err = s.AWEdit("alice", "research", af.EditRequest{Action: "delete", WorkflowID: d.ID, ExpectedRevision: d.Revision, RequestID: "delete"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("delete replay after purge: %v", err)
	}
	// An archived workflow is in the removed list too; purging it stops it first.
	plan, err = s.AWPreparePurge("alice", "research", archived.ID, archived.Revision, true)
	if err != nil || plan.Revision != archived.Revision+1 {
		t.Fatalf("archived plan %+v %v", plan, err)
	}
	if err = s.AWPurge(plan); err != nil {
		t.Fatal(err)
	}
	if listed, err := s.AWList("alice", "research", true); err != nil || len(listed) != 0 {
		t.Fatalf("removed list after purges %+v %v", listed, err)
	}
	awForeignKeysIntact(t, s)
}

func awFixtureNamed(t *testing.T, s *Store, owner, agent, request string) af.Definition {
	t.Helper()
	d, _, err := s.AWEdit(owner, agent, af.EditRequest{Action: "create", RequestID: request, Name: "流程 " + request, Steps: []af.Step{{ID: "review", Kind: "confirm", Prompt: "核对"}}})
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func TestAgentWorkflowPurgeChecksItsPlanAgain(t *testing.T) {
	s, _ := testStore(t)
	d := awFixture(t, s, "alice", "research")
	awTerminalTrial(t, s, d, "afr_plan_one")
	awTerminalTrial(t, s, d, "afr_plan_two")
	plan, err := s.AWPreparePurge("alice", "research", d.ID, d.Revision, false)
	if err != nil {
		t.Fatal(err)
	}
	// The host cleaned up after exactly the Runs in its plan; a plan that
	// does not match what the ledger holds now removes nothing.
	short := plan
	short.Runs = plan.Runs[:1]
	before := awDumpRows(t, s)
	if err = s.AWPurge(short); !errors.Is(err, ErrConflict) {
		t.Fatalf("mismatched plan: %v", err)
	}
	foreign := plan
	foreign.OwnerID = "bob"
	if err = s.AWPurge(foreign); !errors.Is(err, ErrNotFound) {
		t.Fatalf("plan for another account: %v", err)
	}
	stale := plan
	stale.Revision--
	if err = s.AWPurge(stale); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale plan: %v", err)
	}
	if !maps.Equal(before, awDumpRows(t, s)) {
		t.Fatal("a refused plan changed the ledger")
	}
	if err = s.AWPurge(plan); err != nil {
		t.Fatal(err)
	}
}

func TestAgentWorkflowPurgeWaitsForAStagedEvent(t *testing.T) {
	s, _ := testStore(t)
	sub, d := eventSetup(t, s)
	if err := s.MCPStageEventRun(sub, "afr_staged", "agents/agent/.pogo-workflows/afr_staged"); err != nil {
		t.Fatal(err)
	}
	// An event is being admitted: its folder exists but no Run records it yet.
	_, err := s.AWPreparePurge(d.OwnerID, d.AgentID, d.ID, d.Revision, false)
	awExpect(t, err, ErrConflict)
	if current, _ := s.AWGet(d.OwnerID, d.AgentID, d.ID); current.Deleted {
		t.Fatal("refused purge stopped the workflow")
	}
	if err = s.MCPForgetEventStage("afr_staged"); err != nil {
		t.Fatal(err)
	}
	plan, err := s.AWPreparePurge(d.OwnerID, d.AgentID, d.ID, d.Revision, false)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.AWPurge(plan); err != nil {
		t.Fatal(err)
	}
	awForeignKeysIntact(t, s)
}

func TestAgentWorkflowPurgeAndAdmissionSerialize(t *testing.T) {
	for n := 0; n < 12; n++ {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			s, _ := testStore(t)
			d := awFixture(t, s, "alice", "research")
			ready := make(chan struct{})
			var wg sync.WaitGroup
			wg.Add(2)
			var purgeErr, admitErr error
			go func() {
				defer wg.Done()
				<-ready
				_, purgeErr = s.AWPreparePurge("alice", "research", d.ID, d.Revision, false)
			}()
			go func() {
				defer wg.Done()
				<-ready
				_, _, _, admitErr = s.AWAdmit(awRunFixture(d, "afr_race"), "race")
			}()
			close(ready)
			wg.Wait()
			if (purgeErr == nil) == (admitErr == nil) {
				t.Fatalf("purge=%v admit=%v", purgeErr, admitErr)
			}
			for _, err := range []error{purgeErr, admitErr} {
				if err != nil && !errors.Is(err, ErrConflict) {
					t.Fatal(err)
				}
			}
		})
	}
}
