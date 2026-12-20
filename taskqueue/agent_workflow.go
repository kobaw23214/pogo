package taskqueue

// Agent-private workflow state uses separate tables. Admission, confirmation
// and queue continuation share one transaction; no platform workflow record is
// imported, reinterpreted, or rewritten.
import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"

	af "github.com/yosukeno/pogo/agentworkflow"
)

var ErrAWEventStartRequired = errors.New("数据流只能由已绑定的事件启动")

func initAgentWorkflowSchema(db *sql.DB) error {
	_, err := db.Exec(`CREATE TABLE IF NOT EXISTS agent_workflow_definitions(
 id TEXT PRIMARY KEY,owner_id TEXT NOT NULL,agent_id TEXT NOT NULL,definition BLOB NOT NULL);
CREATE INDEX IF NOT EXISTS agent_workflow_scope ON agent_workflow_definitions(owner_id,agent_id);
CREATE TABLE IF NOT EXISTS agent_workflow_versions(
 workflow_id TEXT NOT NULL,version_id TEXT NOT NULL,definition BLOB NOT NULL,PRIMARY KEY(workflow_id,version_id));
CREATE TABLE IF NOT EXISTS agent_workflow_edits(
 owner_id TEXT NOT NULL,agent_id TEXT NOT NULL,request_key TEXT NOT NULL,fingerprint TEXT NOT NULL,response BLOB NOT NULL,
 PRIMARY KEY(owner_id,agent_id,request_key));
CREATE TABLE IF NOT EXISTS agent_workflow_runs(
 id TEXT PRIMARY KEY,owner_id TEXT NOT NULL,agent_id TEXT NOT NULL,workflow_id TEXT NOT NULL,created_at INTEGER NOT NULL,record BLOB NOT NULL);
CREATE INDEX IF NOT EXISTS agent_workflow_run_scope ON agent_workflow_runs(owner_id,agent_id,workflow_id,created_at DESC);
CREATE INDEX IF NOT EXISTS agent_workflow_pending_scope ON agent_workflow_runs(owner_id,agent_id,workflow_id)
 WHERE json_extract(CAST(record AS TEXT),'$.status') IN ('queued','running','waiting_confirmation');
CREATE TABLE IF NOT EXISTS agent_workflow_admissions(
 owner_id TEXT NOT NULL,agent_id TEXT NOT NULL,workflow_id TEXT NOT NULL,request_key TEXT NOT NULL,fingerprint TEXT NOT NULL,
 run_id TEXT NOT NULL REFERENCES agent_workflow_runs(id),execution_id TEXT NOT NULL REFERENCES taskqueue_runs(id),
 PRIMARY KEY(owner_id,agent_id,workflow_id,request_key));
CREATE TABLE IF NOT EXISTS agent_workflow_executions(
 run_id TEXT NOT NULL REFERENCES agent_workflow_runs(id),execution_id TEXT NOT NULL UNIQUE REFERENCES taskqueue_runs(id),PRIMARY KEY(run_id,execution_id));
CREATE TABLE IF NOT EXISTS agent_workflow_commands(
 run_id TEXT NOT NULL REFERENCES agent_workflow_runs(id),step_id TEXT NOT NULL,command_key TEXT NOT NULL,fingerprint TEXT NOT NULL,
 execution_id TEXT REFERENCES taskqueue_runs(id),PRIMARY KEY(run_id,step_id),UNIQUE(run_id,command_key));`)
	return err
}

func awScope(owner, agent string) error {
	if !validText(owner, 512, true) || !validText(agent, 256, true) {
		return ErrConflict
	}
	return nil
}
func awDecodeDefinition(row rowScanner) (af.Definition, error) {
	var b []byte
	var d af.Definition
	var through int
	var mode, nativeHash string
	if err := row.Scan(&b, &through, &mode, &nativeHash); err != nil {
		if err == sql.ErrNoRows {
			return d, ErrNotFound
		}
		return d, err
	}
	if err := json.Unmarshal(b, &d); err != nil {
		return d, fmt.Errorf("%w: invalid internal workflow record", ErrConflict)
	}
	if d.DefinitionHash != af.Hash(d) {
		return d, fmt.Errorf("%w: internal workflow integrity check", ErrConflict)
	}
	d.LegacyDataflow = d.Revision > 0 && d.Revision <= through
	err := awRestoreProjectedVersion(&d, mode, nativeHash)
	return d, err
}
func awGet(q queryer, owner, agent, id string) (af.Definition, error) {
	return awDecodeDefinition(q.QueryRow(awDefinitionQuery+` WHERE d.id=? AND d.owner_id=? AND d.agent_id=?`, id, owner, agent))
}
func awSaveDefinition(tx *sql.Tx, d af.Definition) error {
	projected := d
	if d.StartMode != "" {
		projected.StartMode = ""
		projected.DefinitionHash = af.Hash(projected)
	}
	b, err := json.Marshal(projected)
	if err != nil {
		return err
	}
	_, err = tx.Exec(`INSERT INTO agent_workflow_definitions(id,owner_id,agent_id,definition) VALUES(?,?,?,?) ON CONFLICT(id) DO UPDATE SET definition=excluded.definition`, d.ID, d.OwnerID, d.AgentID, b)
	if err != nil {
		return err
	}
	if d.StartMode != "" {
		// r75 can write a trial with this projected hash. Keep the mapping
		// after subsequent edits so its original Run and version stay readable.
		_, err = tx.Exec(`INSERT INTO agent_workflow_start_projections(workflow_id,projected_hash,native_hash,mode) VALUES(?,?,?,?)
 ON CONFLICT(workflow_id,projected_hash) DO NOTHING`, d.ID, projected.DefinitionHash, d.DefinitionHash, d.StartMode)
	}
	return err
}
func (s *Store) AWList(owner, agent string, includeDeleted ...bool) ([]af.Definition, error) {
	if len(includeDeleted) > 1 {
		return nil, ErrConflict
	}
	withDeleted := len(includeDeleted) == 1 && includeDeleted[0]
	if err := awScope(owner, agent); err != nil {
		return nil, err
	}
	rows, err := s.db.Query(awDefinitionQuery+` WHERE d.owner_id=? AND d.agent_id=? ORDER BY d.id`, owner, agent)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []af.Definition{}
	for rows.Next() {
		d, e := awDecodeDefinition(rows)
		if e != nil {
			return nil, e
		}
		if (!d.Archived && !d.Deleted) || withDeleted {
			out = append(out, d)
		}
	}
	return out, rows.Err()
}

// awWorkflowActive is evaluated inside the same immediate write transaction as
// the deletion marker. Admission cannot insert a Run between this check and the
// tombstone. A cancelling execution also has to exit before deletion succeeds.
func awWorkflowActive(q queryer, owner, agent, workflow string) (bool, error) {
	var active bool
	err := q.QueryRow(`SELECT EXISTS(
 SELECT 1 FROM agent_workflow_runs WHERE owner_id=? AND agent_id=? AND workflow_id=?
 AND COALESCE(json_extract(CAST(record AS TEXT),'$.status'),'') NOT IN ('completed','failed','cancelled','interrupted')
 ) OR EXISTS(
 SELECT 1 FROM agent_workflow_runs r JOIN agent_workflow_executions e ON e.run_id=r.id
 JOIN taskqueue_runs q ON q.id=e.execution_id
 WHERE r.owner_id=? AND r.agent_id=? AND r.workflow_id=? AND q.status IN ('queued','running')
 )`, owner, agent, workflow, owner, agent, workflow).Scan(&active)
	return active, err
}

func (s *Store) AWGet(owner, agent, id string) (af.Definition, error) {
	if err := awScope(owner, agent); err != nil {
		return af.Definition{}, err
	}
	return awGet(s.db, owner, agent, id)
}

// AWHasSavedWorkflow checks the scoped index without loading every definition
// just to decide whether an older workspace needs its workflow directory.
func (s *Store) AWHasSavedWorkflow(ctx context.Context, owner, agent string) (bool, error) {
	var exists bool
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS(
 SELECT 1 FROM agent_workflow_definitions WHERE owner_id=? AND agent_id=?
 AND NOT COALESCE(json_extract(CAST(definition AS TEXT),'$.deleted'),0))`, owner, agent).Scan(&exists)
	return exists, err
}

func (s *Store) AWEdit(owner, agent string, req af.EditRequest) (af.Definition, bool, error) {
	return s.AWEditWithWorkspace(owner, agent, req, nil)
}

// AWEditWithWorkspace prepares the shared directory for an accepted create.
// A filesystem error rolls back both the definition and its idempotency record.
func (s *Store) AWEditWithWorkspace(owner, agent string, req af.EditRequest, ensureWorkspace func() error) (af.Definition, bool, error) {
	return s.awEditWithWorkspace(owner, agent, req, nil, ensureWorkspace)
}

func (s *Store) awEditWithWorkspace(owner, agent string, req af.EditRequest, template *af.WorkflowTemplate, ensureWorkspace func() error) (af.Definition, bool, error) {
	if err := awScope(owner, agent); err != nil {
		return af.Definition{}, false, err
	}
	if !validText(req.RequestID, 128, true) || strings.TrimSpace(req.RequestID) != req.RequestID {
		return af.Definition{}, false, ErrConflict
	}
	b, err := json.Marshal(req)
	if err != nil || len(b) > af.MaxRequestBytes {
		return af.Definition{}, false, ErrConflict
	}
	if req.Action == "create" && req.StartMode == af.StartManual {
		// The original default was implicit; preserve retries from older clients.
		fingerprintRequest := req
		fingerprintRequest.StartMode = ""
		b, _ = json.Marshal(fingerprintRequest)
	}
	if template != nil {
		// Distinguish import from ordinary create and include the portable
		// layout so replay cannot silently accept different coordinates.
		b, err = json.Marshal(template)
		if err != nil || len(b) > af.MaxRequestBytes {
			return af.Definition{}, false, fmt.Errorf("%w: 流程模板过大或无法读取", af.ErrInvalid)
		}
		b = append([]byte("import_template:"), b...)
	}
	fingerprint := digest(b, nil)
	tx, err := s.db.Begin()
	if err != nil {
		return af.Definition{}, false, err
	}
	defer tx.Rollback()
	var oldFingerprint string
	var response []byte
	err = tx.QueryRow(`SELECT fingerprint,response FROM agent_workflow_edits WHERE owner_id=? AND agent_id=? AND request_key=?`, owner, agent, req.RequestID).Scan(&oldFingerprint, &response)
	if err == nil {
		if oldFingerprint != fingerprint {
			return af.Definition{}, false, ErrConflict
		}
		var old af.Definition
		if json.Unmarshal(response, &old) != nil {
			return old, false, ErrConflict
		}
		if current, e := awGet(tx, owner, agent, old.ID); e != nil {
			return af.Definition{}, false, e
		} else if current.Deleted && req.Action != "delete" {
			return af.Definition{}, false, fmt.Errorf("%w: 流程已删除，只能查看历史", ErrConflict)
		} else {
			through, err := awLegacyThrough(tx, old.ID)
			if err != nil {
				return old, false, err
			}
			old.LegacyDataflow = old.Revision > 0 && old.Revision <= through
		}
		if req.Action == "create" && req.StartMode != "" && req.StartMode != old.EffectiveStartMode() {
			return af.Definition{}, false, ErrConflict
		}
		if req.Action == "create" && ensureWorkspace != nil {
			if err := ensureWorkspace(); err != nil {
				return af.Definition{}, false, err
			}
		}
		return old, true, nil
	}
	if err != sql.ErrNoRows {
		return af.Definition{}, false, err
	}
	var d af.Definition
	switch req.Action {
	case "create":
		if req.WorkflowID != "" || req.ExpectedRevision != 0 || len(req.Operations) > 0 || req.VersionID != "" || req.TargetRevision != 0 {
			return d, false, ErrConflict
		}
		id, e := randomID()
		if e != nil {
			return d, false, e
		}
		d = af.Definition{ID: "aw_" + id, OwnerID: owner, AgentID: agent, Name: req.Name, Description: req.Description, Revision: 1, Inputs: req.Inputs, Steps: req.Steps, Graph: req.Graph, ToolApprovalMode: req.ToolApprovalMode, StartMode: req.StartMode, CreatedAt: now()}
	case "patch", "archive", "delete":
		if req.WorkflowID == "" || req.ExpectedRevision < 1 || req.Name != "" || req.Description != "" || req.Steps != nil || req.Inputs != nil || req.Graph != nil || req.ToolApprovalMode != "" || req.StartMode != "" || req.VersionID != "" || req.TargetRevision != 0 {
			return d, false, ErrConflict
		}
		d, err = awGet(tx, owner, agent, req.WorkflowID)
		if err != nil {
			return d, false, err
		}
		if d.Deleted || (d.Archived && req.Action != "delete") || d.Revision != req.ExpectedRevision || d.Revision == math.MaxInt {
			return d, false, ErrConflict
		}
		if req.Action == "archive" || req.Action == "delete" {
			if len(req.Operations) > 0 {
				return d, false, ErrConflict
			}
			if req.Action == "delete" {
				busy, e := awWorkflowActive(tx, owner, agent, d.ID)
				if e != nil {
					return d, false, e
				}
				if busy {
					return d, false, fmt.Errorf("%w: 流程仍有运行或等待确认，请先结束运行后再删除", ErrConflict)
				}
				d.Deleted = true
			}
			d.Archived = true
			d.EnabledVersion = ""
		} else {
			d, err = af.Patch(d, req.Operations)
			if err != nil {
				return d, false, fmt.Errorf("%w: %w", ErrConflict, err)
			}
		}
		d.Revision++
	case "restore":
		if req.WorkflowID == "" || req.ExpectedRevision < 1 || !af.ValidHash(req.VersionID) || req.TargetRevision < 1 || req.Name != "" || req.Description != "" || req.Steps != nil || req.Inputs != nil || req.Graph != nil || req.ToolApprovalMode != "" || req.StartMode != "" || len(req.Operations) != 0 {
			return d, false, ErrConflict
		}
		current, e := awVersionCurrent(tx, owner, agent, req.WorkflowID)
		if e != nil {
			return d, false, e
		}
		if current.Archived || current.Deleted || current.Revision != req.ExpectedRevision || current.Revision == math.MaxInt {
			return d, false, ErrConflict
		}
		d, _, err = awExactDefinitionVersion(tx, current, req.VersionID, req.TargetRevision)
		if err != nil {
			return d, false, err
		}
		// Restoring creates a new draft. The active version and every previous
		// definition/Run remain immutable until an explicit enable operation.
		d.ID, d.OwnerID, d.AgentID = current.ID, current.OwnerID, current.AgentID
		d.CreatedAt, d.EnabledVersion, d.Archived = current.CreatedAt, current.EnabledVersion, false
		d.Revision = current.Revision + 1
	default:
		return d, false, ErrConflict
	}
	if d.Inputs == nil {
		d.Inputs = []af.Input{}
	}
	if d.Steps == nil {
		d.Steps = []af.Step{}
	}
	if req.Action != "delete" {
		if ds := af.Validate(d); len(ds) > 0 {
			return d, false, fmt.Errorf("%w: %w: %s", ErrConflict, af.ErrInvalid, ds[0].Message)
		}
	}
	d.UpdatedAt = now()
	d.CanonicalizeStartMode()
	d.DefinitionHash = af.Hash(d)
	if err = awSaveDefinition(tx, d); err != nil {
		return d, false, err
	}
	if template != nil && template.Layout != nil {
		if err = awSaveImportedLayout(tx, d, *template.Layout); err != nil {
			return d, false, err
		}
	}
	if d.Archived || d.Deleted {
		if err = pauseMCPEventVersion(tx, d); err != nil {
			return d, false, err
		}
	}
	response, _ = json.Marshal(d)
	_, err = tx.Exec(`INSERT INTO agent_workflow_edits(owner_id,agent_id,request_key,fingerprint,response) VALUES(?,?,?,?,?)`, owner, agent, req.RequestID, fingerprint, response)
	if err != nil {
		return d, false, err
	}
	if req.Action == "create" && ensureWorkspace != nil {
		if err := ensureWorkspace(); err != nil {
			return af.Definition{}, false, err
		}
	}
	if err = tx.Commit(); err != nil {
		return d, false, err
	}
	return d, false, nil
}

func (s *Store) AWEnable(owner, agent, id string, revision int, hash string, enabled bool, reviewedTrial ...string) (af.Definition, error) {
	if len(reviewedTrial) > 1 {
		return af.Definition{}, ErrConflict
	}
	tx, err := s.db.Begin()
	if err != nil {
		return af.Definition{}, err
	}
	defer tx.Rollback()
	d, err := awGet(tx, owner, agent, id)
	if err != nil {
		return d, err
	}
	if d.Archived || d.Deleted || d.Revision != revision || d.DefinitionHash != hash {
		return d, ErrConflict
	}
	if len(reviewedTrial) == 1 && reviewedTrial[0] != "" {
		var eligible bool
		if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 `+awLatestTrialJoin+` AND d.id=? AND r.id=?)`, owner, agent, id, reviewedTrial[0]).Scan(&eligible); err != nil {
			return d, err
		}
		if !enabled || !eligible || (d.EnabledVersion != "" && d.EnabledVersion != hash) {
			return d, fmt.Errorf("%w: 试跑或草稿状态已变化，请重新查看工作流", ErrConflict)
		}
		if d.EnabledVersion == hash {
			return d, nil // replay of an enable that already succeeded
		}
	}
	if enabled {
		if ds := af.Validate(d); len(ds) > 0 {
			return d, fmt.Errorf("%w: %s", ErrConflict, ds[0].Message)
		}
		snapshot := d
		snapshot.EnabledVersion = ""
		raw, _ := json.Marshal(snapshot)
		_, err = tx.Exec(`INSERT INTO agent_workflow_versions(workflow_id,version_id,definition) VALUES(?,?,?) ON CONFLICT(workflow_id,version_id) DO NOTHING`, id, hash, raw)
		if err != nil {
			return d, err
		}
		d.EnabledVersion = hash
	} else {
		d.EnabledVersion = ""
	}
	d.UpdatedAt = now()
	if err = awSaveDefinition(tx, d); err != nil {
		return d, err
	}
	if err = pauseMCPEventVersion(tx, d); err != nil {
		return d, err
	}

	if err = tx.Commit(); err != nil {
		return d, err
	}
	return d, nil
}
func (s *Store) AWVersion(owner, agent, id, version string) (af.Definition, error) {
	if _, err := awGet(s.db, owner, agent, id); err != nil {
		return af.Definition{}, err
	}
	return awStoredVersion(s.db, id, version)
}

func awDecodeRun(row rowScanner) (af.Run, error) {
	var b []byte
	var r af.Run
	var through int
	var projectionMode string
	if err := row.Scan(&b, &through, &projectionMode); err != nil {
		if err == sql.ErrNoRows {
			return r, ErrNotFound
		}
		return r, err
	}
	if json.Unmarshal(b, &r) != nil {
		return r, ErrConflict
	}
	r.Definition.LegacyDataflow = r.Definition.Revision > 0 && r.Definition.Revision <= through
	if projectionMode != "" {
		// Its original row and version ID are also needed to retry an r75 Run.
		r.Definition.LegacyDataflow = projectionMode == af.StartDataflow
	}
	return r, nil
}
func awRun(q queryer, owner, agent, wid, rid string) (af.Run, error) {
	return awDecodeRun(q.QueryRow(awRunQuery+` WHERE r.id=? AND r.owner_id=? AND r.agent_id=? AND r.workflow_id=?`, rid, owner, agent, wid))
}
func awSaveRun(tx *sql.Tx, r af.Run) error {
	r.ResumeFrom = "" // a view's, never the record's
	b, e := json.Marshal(r)
	if e != nil || len(b) > 8<<20 {
		return ErrConflict
	}
	_, e = tx.Exec(`UPDATE agent_workflow_runs SET record=? WHERE id=? AND owner_id=? AND agent_id=? AND workflow_id=?`, b, r.ID, r.OwnerID, r.AgentID, r.WorkflowID)
	return e
}
func awRequest(r af.Run, trigger, key string) Request {
	payload, _ := json.Marshal(map[string]string{"run_id": r.ID})
	return Request{TaskID: "agent-workflow-run:" + r.ID, Source: "agent_workflow", SourceID: r.WorkflowID, Trigger: trigger, TriggerID: key, DefinitionHash: r.VersionID, OwnerID: r.OwnerID, AgentID: r.AgentID, WorkflowID: r.WorkflowID, WorkflowRunID: r.ID, Title: r.Definition.Name, Payload: payload}
}
func awLink(tx *sql.Tx, rid, eid string) error {
	_, err := tx.Exec(`INSERT INTO agent_workflow_executions(run_id,execution_id) VALUES(?,?)`, rid, eid)
	return err
}

func normalizeAWRun(r af.Run) (af.Run, error) {
	if awScope(r.OwnerID, r.AgentID) != nil || !validText(r.ID, 128, true) || !validText(r.WorkflowID, 256, true) || !validText(r.VersionID, 256, true) || r.Definition.ID != r.WorkflowID || r.Definition.OwnerID != r.OwnerID || r.Definition.AgentID != r.AgentID || r.Definition.DefinitionHash != af.Hash(r.Definition) || r.VersionID != r.Definition.DefinitionHash || len(af.Validate(r.Definition)) > 0 {
		return r, conflictBecause("运行带的工作流定义无效")
	}
	if !validText(r.AgentFingerprint, 256, true) || len(r.AgentSnapshot) > 1<<20 || !json.Valid(r.AgentSnapshot) || !validText(r.SourceSessionID, 256, false) || !validText(r.RetryOf, 128, false) || len(r.Files) > 32 || len(r.Inputs) > 32 {
		return r, conflictBecause("运行带的 Agent 快照、文件或输入超出上限")
	}
	if !af.ValidRunResources(r.Definition, r.Resources) {
		return r, conflictBecause("运行冻结的资源和工作流定义对不上")
	}
	if r.FromSaved && r.Trial {
		return r, conflictBecause("运行类型冲突")
	}
	if r.NodeTest != nil && (!r.Trial || r.NodeTest.StepID == "" || len(r.Files) > 0 || !awValidNodeTest(r)) {
		return r, conflictBecause("节点试跑参数无效")
	}
	normalizedInputs, inputErr := af.NormalizeInputs(r.Definition, r.Inputs)
	if r.NodeTest != nil {
		normalizedInputs, inputErr = map[string]string{}, nil
	}
	if inputErr != nil {
		return r, fmt.Errorf("%w: 工作流输入无效：%v", ErrConflict, inputErr)
	}
	r.Inputs = normalizedInputs
	declared := map[string]bool{}
	for _, i := range r.Definition.Inputs {
		declared[i.Key] = true
	}
	for k, v := range r.Inputs {
		if !declared[k] || !validText(v, 64<<10, false) {
			return r, fmt.Errorf("%w: 输入 %s 没有声明或超过 64 KiB", ErrConflict, k)
		}
	}
	copyInputs := map[string]string{}
	for _, i := range r.Definition.Inputs {
		v := r.Inputs[i.Key]
		if r.NodeTest == nil && i.Required && strings.TrimSpace(v) == "" {
			return r, fmt.Errorf("%w: 必填输入 %s 是空的", ErrConflict, i.Key)
		}
		copyInputs[i.Key] = v
	}
	r.Inputs = copyInputs
	for _, f := range r.Files {
		if !validText(f.Source, 4096, true) || !af.SafePath(f.Path) || !af.ValidHash(f.SHA256) {
			return r, conflictBecause("运行附带的文件无效")
		}
	}
	r.Status = af.Queued
	r.Error = ""
	r.Summary = ""
	r.CurrentStep = 0
	r.ExecutionSessionID = ""
	r.CancelRequested = false
	r.Revision = 1
	r.CreatedAt = now()
	r.UpdatedAt = r.CreatedAt
	r.Steps = []af.StepRun{}
	for _, s := range r.Definition.Steps {
		status := af.Queued
		if r.NodeTest != nil && s.ID != r.NodeTest.StepID {
			status = af.Skipped
		}
		r.Steps = append(r.Steps, af.StepRun{StepID: s.ID, Status: status})
	}
	return r, nil
}

func awAdmissionFingerprint(r af.Run) string {
	r.ID = ""
	r.CreatedAt = 0
	r.UpdatedAt = 0
	r.Workspace = ""
	// The host's stable capability fingerprint covers all executable Agent
	// fields. Its full snapshot also contains harmless presentation metadata
	// such as conversation counts that may change after the first admission.
	r.AgentSnapshot = nil
	raw, _ := json.Marshal(r)
	return digest(raw, nil)
}

func (s *Store) AWAdmit(r af.Run, key string) (af.Run, Run, bool, error) {
	var err error
	r, err = normalizeAWRun(r)
	if err != nil || !validText(key, 128, true) {
		return r, Run{}, false, ErrConflict
	}
	fingerprint := awAdmissionFingerprint(r)
	tx, err := s.db.Begin()
	if err != nil {
		return r, Run{}, false, err
	}
	defer tx.Rollback()
	if r.RetryOf != "" {
		if err := eventRunMayContinue(tx, r.RetryOf); err != nil {
			return r, Run{}, false, err
		}
	}
	var rid, eid, oldFingerprint string
	err = tx.QueryRow(`SELECT run_id,execution_id,fingerprint FROM agent_workflow_admissions WHERE owner_id=? AND agent_id=? AND workflow_id=? AND request_key=?`, r.OwnerID, r.AgentID, r.WorkflowID, key).Scan(&rid, &eid, &oldFingerprint)
	if err == nil {
		if oldFingerprint != fingerprint {
			return r, Run{}, false, ErrConflict
		}
		old, e := awRun(tx, r.OwnerID, r.AgentID, r.WorkflowID, rid)
		if e != nil {
			return r, Run{}, false, e
		}
		q, e := get(tx, eid)
		return old, q.Run, true, e
	}
	if err != sql.ErrNoRows {
		return r, Run{}, false, err
	}
	execution, err := awAdmitTx(tx, r, "manual")
	if err != nil {
		return r, Run{}, false, err
	}
	if r.RetryOf != "" {
		if _, err = tx.Exec(`INSERT INTO mcp_event_run_origins(run_id,root_run_id,subscription_id)
			SELECT ?,root_run_id,subscription_id FROM mcp_event_run_origins WHERE run_id=?`, r.ID, r.RetryOf); err != nil {
			return r, Run{}, false, err
		}
	}
	_, err = tx.Exec(`INSERT INTO agent_workflow_admissions(owner_id,agent_id,workflow_id,request_key,fingerprint,run_id,execution_id) VALUES(?,?,?,?,?,?,?)`, r.OwnerID, r.AgentID, r.WorkflowID, key, fingerprint, r.ID, execution.ID)
	if err != nil {
		return r, Run{}, false, err
	}
	if err = tx.Commit(); err != nil {
		return r, Run{}, false, err
	}
	return r, execution, false, nil
}

// awAdmitTx receives a normalized Run and atomically creates its execution.
// The caller owns the source-specific admission identity and the commit.
func awAdmitTx(tx *sql.Tx, r af.Run, trigger string) (Run, error) {
	d, err := awGet(tx, r.OwnerID, r.AgentID, r.WorkflowID)
	if err != nil {
		return Run{}, err
	}
	if d.Archived || d.Deleted {
		return Run{}, conflictBecause("工作流已归档或删除")
	}
	if trigger == "manual" && r.RetryOf == "" && !r.Trial && d.EffectiveStartMode() == af.StartDataflow {
		return Run{}, ErrAWEventStartRequired
	}
	if r.RetryOf != "" {
		old, e := awRun(tx, r.OwnerID, r.AgentID, r.WorkflowID, r.RetryOf)
		if e != nil {
			return Run{}, e
		}
		oldInputs, _ := json.Marshal(old.Inputs)
		newInputs, _ := json.Marshal(r.Inputs)
		oldFiles, _ := json.Marshal(old.Files)
		newFiles, _ := json.Marshal(r.Files)
		oldResources, _ := json.Marshal(old.Resources)
		newResources, _ := json.Marshal(r.Resources)
		oldTest, _ := json.Marshal(old.NodeTest)
		newTest, _ := json.Marshal(r.NodeTest)
		if (old.Status != af.Failed && old.Status != af.Cancelled && old.Status != af.Interrupted) ||
			r.VersionID != old.VersionID || af.Hash(r.Definition) != af.Hash(old.Definition) || r.Trial != old.Trial || r.FromSaved != old.FromSaved ||
			r.AgentFingerprint != old.AgentFingerprint || !bytes.Equal(old.AgentSnapshot, r.AgentSnapshot) ||
			!bytes.Equal(oldInputs, newInputs) || !bytes.Equal(oldFiles, newFiles) || !bytes.Equal(oldResources, newResources) || !bytes.Equal(oldTest, newTest) {
			return Run{}, conflictBecause("重试的运行和原来的运行不一致")
		}
	} else if r.Trial || r.FromSaved {
		if d.Revision != r.Definition.Revision || d.DefinitionHash != r.VersionID {
			return Run{}, conflictBecause("工作流草稿已经更新")
		}
	} else {
		if d.EnabledVersion != r.VersionID {
			return Run{}, conflictBecause("工作流现在启用的不是这个版本")
		}
		version, e := awStoredVersion(tx, r.WorkflowID, r.VersionID)
		if e != nil || version.DefinitionHash != r.VersionID {
			return Run{}, conflictBecause("找不到这个工作流版本的记录")
		}
		if trigger == "manual" && version.EffectiveStartMode() == af.StartDataflow {
			return Run{}, ErrAWEventStartRequired
		}
		if trigger == "mcp_event" && version.EffectiveStartMode() != af.StartDataflow {
			return Run{}, conflictBecause("这个工作流版本不是数据流触发")
		}
	}
	raw, _ := json.Marshal(r)
	_, err = tx.Exec(`INSERT INTO agent_workflow_runs(id,owner_id,agent_id,workflow_id,created_at,record) VALUES(?,?,?,?,?,?)`, r.ID, r.OwnerID, r.AgentID, r.WorkflowID, r.CreatedAt, raw)
	if err != nil {
		return Run{}, err
	}
	execution, _, err := enqueueTx(tx, awRequest(r, trigger, "start"))
	if err != nil {
		return Run{}, err
	}
	if err = awLink(tx, r.ID, execution.ID); err != nil {
		return Run{}, err
	}
	return execution, nil
}

func (s *Store) AWRun(owner, agent, wid, rid string) (af.Run, error) {
	if err := awScope(owner, agent); err != nil {
		return af.Run{}, err
	}
	return awRun(s.db, owner, agent, wid, rid)
}

// AWMatchRunWorkspaces verifies run IDs and their immutable paths in one
// scoped lookup, without loading their inputs, step results or definitions.
func (s *Store) AWMatchRunWorkspaces(ctx context.Context, owner, agent string, workspaces map[string]string) (bool, error) {
	if err := awScope(owner, agent); err != nil || len(workspaces) == 0 {
		return false, err
	}
	expected, err := json.Marshal(workspaces)
	if err != nil {
		return false, err
	}
	var count int
	err = s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM json_each(?) AS e
 JOIN agent_workflow_runs AS r ON r.id=e.key
 WHERE r.owner_id=? AND r.agent_id=? AND json_extract(CAST(r.record AS TEXT),'$.workspace')=e.value`,
		string(expected), owner, agent).Scan(&count)
	return count == len(workspaces), err
}
func (s *Store) AWRuns(owner, agent, wid string) ([]af.Run, error) {
	if err := awScope(owner, agent); err != nil {
		return nil, err
	}
	rows, err := s.db.Query(awRunQuery+` WHERE r.owner_id=? AND r.agent_id=? AND r.workflow_id=? ORDER BY r.created_at DESC,r.id DESC`, owner, agent, wid)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []af.Run{}
	for rows.Next() {
		r, e := awDecodeRun(rows)
		if e != nil {
			return nil, e
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// AWLatestRun is a workflow's newest run, when it has one (the assistant's
// workflow list shows its day and outcome).
func (s *Store) AWLatestRun(owner, agent, wid string) (af.Run, bool, error) {
	if err := awScope(owner, agent); err != nil {
		return af.Run{}, false, err
	}
	r, err := awDecodeRun(s.db.QueryRow(awRunQuery+` WHERE r.owner_id=? AND r.agent_id=? AND r.workflow_id=? ORDER BY r.created_at DESC,r.id DESC LIMIT 1`, owner, agent, wid))
	if err == ErrNotFound {
		return af.Run{}, false, nil
	}
	if err != nil {
		return af.Run{}, false, err
	}
	return r, true, nil
}
func (s *Store) AWExecutions(owner, agent, wid, rid string) ([]Run, error) {
	if _, err := s.AWRun(owner, agent, wid, rid); err != nil {
		return nil, err
	}
	rows, err := s.db.Query(`SELECT `+prefixedColumns("q")+` FROM taskqueue_runs q JOIN agent_workflow_executions e ON e.execution_id=q.id WHERE e.run_id=? ORDER BY q.created_at,q.id`, rid)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Run{}
	for rows.Next() {
		r, e := decodeRow(rows)
		if e != nil {
			return nil, e
		}
		out = append(out, r.Run)
	}
	return out, rows.Err()
}

func awImmutable(r af.Run) []byte {
	r.ExecutionSessionID = ""
	r.Workspace = ""
	r.Status = ""
	r.Error = ""
	r.Summary = ""
	r.Steps = nil
	r.CurrentStep = 0
	r.CancelRequested = false
	r.Revision = 0
	r.UpdatedAt = 0
	raw, _ := json.Marshal(r)
	return raw
}
func awTerminal(status string) bool {
	return status == af.Completed || status == af.Failed || status == af.Cancelled || status == af.Interrupted
}

// AWUpdate is fenced by both the logical record revision and the currently
// running dispatcher claim. A pre-restart or superseded worker cannot commit.
func (s *Store) AWUpdate(r af.Run, expectedRevision int64, executionID string, claimRevision int64) (af.Run, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return r, err
	}
	defer tx.Rollback()
	old, err := awRun(tx, r.OwnerID, r.AgentID, r.WorkflowID, r.ID)
	if err != nil {
		return r, err
	}
	if old.Definition.Graph != nil || old.NodeTest != nil {
		return r, ErrConflict
	}
	execution, err := get(tx, executionID)
	if err != nil {
		return r, err
	}
	if execution.Status != Running || execution.Revision != claimRevision || execution.WorkflowRunID != r.ID || execution.OwnerID != r.OwnerID || execution.AgentID != r.AgentID || execution.Source != "agent_workflow" || old.Revision != expectedRevision || old.Revision == math.MaxInt64 || !bytes.Equal(awImmutable(old), awImmutable(r)) {
		return r, ErrConflict
	}
	if awTerminal(old.Status) {
		return r, ErrConflict
	}
	if old.ExecutionSessionID != "" && old.ExecutionSessionID != r.ExecutionSessionID {
		return r, ErrConflict
	}
	if old.Workspace != "" && old.Workspace != r.Workspace {
		return r, ErrConflict
	}
	if r.CurrentStep < old.CurrentStep || r.CurrentStep > len(r.Definition.Steps) || len(r.Steps) != len(r.Definition.Steps) || !validText(r.Error, 64<<10, false) || !validText(r.Summary, 128<<10, false) {
		return r, ErrConflict
	}
	switch r.Status {
	case af.Running, af.WaitingConfirmation, af.Completed, af.Failed, af.Cancelled, af.Interrupted:
	default:
		return r, ErrConflict
	}
	if r.Status == af.WaitingConfirmation && (r.CurrentStep >= len(r.Definition.Steps) || r.Definition.Steps[r.CurrentStep].Kind != "confirm") {
		return r, ErrConflict
	}
	if r.Status == af.Completed && r.CurrentStep != len(r.Definition.Steps) {
		return r, ErrConflict
	}
	for i, sr := range r.Steps {
		if !awValidCodeReceipt(r.Definition.Steps[i], sr) || !awValidReceiptTransition(r, i, old.Steps[i], sr) {
			return r, ErrConflict
		}
		if sr.StepID != r.Definition.Steps[i].ID || !validText(sr.Summary, 128<<10, false) || !validText(sr.Feedback, 64<<10, false) ||
			(sr.Artifact != "" && (!af.SafePath(sr.Artifact) || !af.ValidHash(sr.ArtifactSHA256))) || (sr.Artifact == "" && sr.ArtifactSHA256 != "") {
			return r, ErrConflict
		}
		switch sr.Status {
		case af.Queued, af.Running, af.WaitingConfirmation, af.Completed, af.Failed, af.Cancelled, af.Interrupted:
		default:
			return r, ErrConflict
		}
		if (i < r.CurrentStep && sr.Status != af.Completed) || (i > r.CurrentStep && sr.Status != af.Queued) ||
			(sr.Status == af.WaitingConfirmation && (r.Definition.Steps[i].Kind != "confirm" || i != r.CurrentStep)) {
			return r, ErrConflict
		}
		if old.Steps[i].Status == af.Completed {
			a, _ := json.Marshal(old.Steps[i])
			b, _ := json.Marshal(sr)
			if !bytes.Equal(a, b) {
				return r, ErrConflict
			}
		}
	}
	r.CancelRequested = old.CancelRequested || execution.CancelRequested
	if r.ExecutionSessionID == "" {
		for _, step := range r.Steps {
			if step.Repeat != nil {
				for _, item := range step.Repeat.Items {
					if item.SessionID != "" {
						r.ExecutionSessionID = item.SessionID
						break
					}
				}
			}
			if r.ExecutionSessionID != "" {
				break
			}
		}
	}
	if r.CancelRequested && r.Status == af.Completed {
		r.Status, r.Error = af.Cancelled, "已取消；已完成的节点结果保留"
	}
	r.Revision = old.Revision + 1
	r.UpdatedAt = now()
	if err = awSaveRun(tx, r); err != nil {
		return r, err
	}
	if err = tx.Commit(); err != nil {
		return r, err
	}
	return r, nil
}

// AWConfirm accepts a decision once for the current wait, persists feedback,
// advances the step and enqueues its continuation in one durable transaction.
func (s *Store) AWConfirm(owner, agent, wid, rid, key, feedback string, expectedStepID ...string) (af.Run, Run, bool, error) {
	if !validText(key, 128, true) || !validText(feedback, 64<<10, false) || len(expectedStepID) > 1 || len(expectedStepID) == 1 && !af.ValidID(expectedStepID[0]) {
		return af.Run{}, Run{}, false, ErrConflict
	}
	tx, err := s.db.Begin()
	if err != nil {
		return af.Run{}, Run{}, false, err
	}
	defer tx.Rollback()
	r, err := awRun(tx, owner, agent, wid, rid)
	if err != nil {
		return r, Run{}, false, err
	}
	if err := eventRunMayContinue(tx, r.ID); err != nil {
		return r, Run{}, false, err
	}
	if r.Definition.Graph != nil {
		return s.awGraphConfirmTx(tx, r, key, feedback, expectedStepID)
	}
	fingerprint := digest([]byte(feedback), nil)
	var priorFingerprint, eid, priorStep string
	err = tx.QueryRow(`SELECT fingerprint,execution_id,step_id FROM agent_workflow_commands WHERE run_id=? AND command_key=?`, rid, key).Scan(&priorFingerprint, &eid, &priorStep)
	if err == nil {
		if priorFingerprint != fingerprint || len(expectedStepID) == 1 && expectedStepID[0] != priorStep {
			return r, Run{}, false, ErrConflict
		}
		q, e := get(tx, eid)
		return r, q.Run, true, e
	}
	if err != sql.ErrNoRows {
		return r, Run{}, false, err
	}
	if r.Status != af.WaitingConfirmation || r.CancelRequested || r.CurrentStep < 0 || r.CurrentStep >= len(r.Steps) || r.Definition.Steps[r.CurrentStep].Kind != "confirm" || r.Revision == math.MaxInt64 {
		return r, Run{}, false, ErrConflict
	}
	stepID := r.Steps[r.CurrentStep].StepID
	if len(expectedStepID) == 1 && expectedStepID[0] != stepID {
		return r, Run{}, false, ErrConflict
	}
	var count int
	if err = tx.QueryRow(`SELECT count(*) FROM agent_workflow_commands WHERE run_id=? AND step_id=?`, rid, stepID).Scan(&count); err != nil {
		return r, Run{}, false, err
	}
	if count != 0 {
		return r, Run{}, false, ErrConflict
	}
	// The previous worker may still be finishing its completed segment. The
	// queue's per-task running constraint keeps this continuation unclaimable
	// until that slot is released; no synchronous wait occurs here.
	r.Steps[r.CurrentStep].Status = af.Completed
	r.Steps[r.CurrentStep].Feedback = feedback
	r.Steps[r.CurrentStep].FinishedAt = now()
	r.CurrentStep++
	r.Status = af.Queued
	r.Error = ""
	r.Revision++
	r.UpdatedAt = now()
	q, _, err := enqueueTx(tx, awRequest(r, "confirmation", "confirm:"+stepID))
	if err != nil {
		return r, Run{}, false, err
	}
	if err = awLink(tx, rid, q.ID); err != nil {
		return r, Run{}, false, err
	}
	_, err = tx.Exec(`INSERT INTO agent_workflow_commands(run_id,step_id,command_key,fingerprint,execution_id) VALUES(?,?,?,?,?)`, rid, stepID, key, fingerprint, q.ID)
	if err != nil {
		return r, Run{}, false, err
	}
	if err = awSaveRun(tx, r); err != nil {
		return r, Run{}, false, err
	}
	if err = tx.Commit(); err != nil {
		return r, Run{}, false, err
	}
	return r, q, false, nil
}

// awResumeFingerprint marks a command row as a resume rather than a
// confirmation, so a request key can never be replayed as the other.
var awResumeFingerprint = digest([]byte("agent-workflow-resume-v1"), nil)

// AWResume goes on with a run that stopped — failed (a timeout among other
// reasons), interrupted or cancelled — from the node where it stopped, in the
// same run: what completed keeps its results and is not executed again; the
// node that stopped, and every node not completed, go back to queued
// (awResumeSteps); and a new execution of the run is queued. Only a person's
// request does this: nothing resumes a run by itself. Refused while some
// execution of the run is still queued or running (a stop that has not reached
// its worker yet), while a run started again from the first node of this one
// has not ended, and once the workflow is deleted or archived — checked here,
// in the transaction, as admission and purge check theirs. Refused too once
// an execution could not open the conversation a step was to go on in
// (af.StepRun.SessionGone): it would fail there again, every time, and the
// run can only run again from the first node. key makes a repeated request
// return what the first one queued.
func (s *Store) AWResume(owner, agent, wid, rid, key string) (af.Run, Run, bool, error) {
	if !validText(key, 128, true) {
		return af.Run{}, Run{}, false, ErrConflict
	}
	tx, err := s.db.Begin()
	if err != nil {
		return af.Run{}, Run{}, false, err
	}
	defer tx.Rollback()
	r, err := awRun(tx, owner, agent, wid, rid)
	if err != nil {
		return r, Run{}, false, err
	}
	if err := eventRunMayContinue(tx, r.ID); err != nil {
		return r, Run{}, false, err
	}
	var priorFingerprint, eid string
	err = tx.QueryRow(`SELECT fingerprint,execution_id FROM agent_workflow_commands WHERE run_id=? AND command_key=?`, rid, key).Scan(&priorFingerprint, &eid)
	if err == nil {
		if priorFingerprint != awResumeFingerprint {
			return r, Run{}, false, ErrConflict
		}
		q, e := get(tx, eid)
		return r, q.Run, true, e
	}
	if err != sql.ErrNoRows {
		return r, Run{}, false, err
	}
	d, err := awGet(tx, r.OwnerID, r.AgentID, r.WorkflowID)
	if err != nil {
		return r, Run{}, false, err
	}
	if d.Archived || d.Deleted {
		return r, Run{}, false, conflictBecause("工作流已归档或删除")
	}
	if r.NodeTest != nil {
		return r, Run{}, false, conflictBecause("节点试跑只能重新运行")
	}
	if r.Status != af.Failed && r.Status != af.Interrupted && r.Status != af.Cancelled || r.Revision == math.MaxInt64 {
		return r, Run{}, false, conflictBecause("只有失败、中断或已停止的运行可以接着运行")
	}
	if awResumeSessionGone(r) {
		return r, Run{}, false, conflictBecause("原来的会话已经不可用，只能从头重新运行")
	}
	var active int
	if err = tx.QueryRow(`SELECT count(*) FROM agent_workflow_executions e JOIN taskqueue_runs q ON q.id=e.execution_id WHERE e.run_id=? AND q.status IN ('queued','running')`, rid).Scan(&active); err != nil {
		return r, Run{}, false, err
	}
	if active > 0 {
		return r, Run{}, false, conflictBecause("上一次执行还没有退出，请稍后再接着运行")
	}
	// Two runs doing the same work: this one going on, and the one that
	// started it again from the first node.
	if err = tx.QueryRow(`SELECT count(*) FROM agent_workflow_runs WHERE owner_id=? AND agent_id=? AND workflow_id=?
 AND json_extract(CAST(record AS TEXT),'$.retry_of')=? AND json_extract(CAST(record AS TEXT),'$.status') IN ('queued','running','waiting_confirmation')`,
		r.OwnerID, r.AgentID, r.WorkflowID, r.ID).Scan(&active); err != nil {
		return r, Run{}, false, err
	}
	if active > 0 {
		return r, Run{}, false, conflictBecause("这次运行已经从头重新运行，那次还没有结束；等它结束后再接着运行")
	}
	from := awResumeSteps(&r)
	if from == "" {
		return r, Run{}, false, conflictBecause("这次运行没有可以接着执行的节点")
	}
	r.Status = af.Queued
	r.Error = ""
	r.CancelRequested = false
	r.Revision++
	r.UpdatedAt = now()
	q, _, err := enqueueTx(tx, awRequest(r, "resume", fmt.Sprintf("resume:%d:%s", r.Revision, from)))
	if err != nil {
		return r, Run{}, false, err
	}
	if err = awLink(tx, r.ID, q.ID); err != nil {
		return r, Run{}, false, err
	}
	// The command table keys one row per step; a resume is not a step, and a
	// run may be resumed more than once, so its row is named by the revision.
	_, err = tx.Exec(`INSERT INTO agent_workflow_commands(run_id,step_id,command_key,fingerprint,execution_id) VALUES(?,?,?,?,?)`, rid, fmt.Sprintf("resume#%d", r.Revision), key, awResumeFingerprint, q.ID)
	if err != nil {
		return r, Run{}, false, err
	}
	if err = awSaveRun(tx, r); err != nil {
		return r, Run{}, false, err
	}
	if err = tx.Commit(); err != nil {
		return r, Run{}, false, err
	}
	return r, q, false, nil
}

// AWResumeFrom is the step a resume of r would go on from, by the rules
// AWResume follows, or "" when r cannot be resumed: it has not stopped (failed,
// interrupted or cancelled), it is a node test, a conversation to go on in is
// gone, or nothing would run again. The panel offers "continue from where it
// stopped" only where this names a step, so the two never disagree about
// where that is.
func AWResumeFrom(r af.Run) string {
	if r.NodeTest != nil || r.Status != af.Failed && r.Status != af.Interrupted && r.Status != af.Cancelled {
		return ""
	}
	r.Steps = slices.Clone(r.Steps)
	return awResumeSteps(&r)
}

// awResumeSessionGone says whether a step the run has not completed could not
// open the conversation it was to go on in (af.StepRun.SessionGone). Every
// such step is one a resume puts back to go on there.
func awResumeSessionGone(r af.Run) bool {
	for _, st := range r.Steps {
		if st.SessionGone && st.Status != af.Completed {
			return true
		}
	}
	return false
}

// awSequenceStepDone says whether step i of a sequence is complete: completed,
// and holding the output file its definition asks for. A step recorded as
// completed without it — as executions recorded a step whose file was not
// written, or whose snapshot was not saved, before they waited for both — is
// not, and runs again.
func awSequenceStepDone(r *af.Run, i int) bool {
	st := r.Steps[i]
	return st.Status == af.Completed && (i >= len(r.Definition.Steps) || r.Definition.Steps[i].OutputFile == "" || st.Artifact != "")
}

// awResumeSteps puts the steps a resumed run executes again back to queued and
// says which it goes on from ("" when there is none, or when a step to go on
// could not open its conversation).
//
// A sequence goes on at its first step that is not complete
// (awSequenceStepDone) and executes every step from there.
// A graph puts back every node that did not complete, including those skipped
// when the run stopped; the dispatcher works out again which branches a
// completed condition leaves out, and when that is all that is left there is
// nothing to go on with.
//
// What a step's earlier attempt leaves is kept, in fields an older version can
// ignore and still run the step: a sequence's step keeps its conversation in
// SessionID, which every version goes on in; a graph Agent node's goes to
// ResumeSessionID, which only this version goes on in (an older dispatcher
// sees an ordinary queued node and opens a conversation of its own); an
// iteration's or loop's item conversations go to EarlierSessionIDs, and its
// items start again from the first, in snapshots and folders named by Resumed.
func awResumeSteps(r *af.Run) string {
	if awResumeSessionGone(*r) {
		return ""
	}
	graph := r.Definition.Graph != nil
	fresh := func(st af.StepRun) af.StepRun {
		next := af.StepRun{StepID: st.StepID, Status: af.Queued, Resumed: st.Resumed + 1, EarlierSessionIDs: slices.Clone(st.EarlierSessionIDs)}
		if st.Repeat != nil {
			for _, item := range st.Repeat.Items {
				if item.SessionID != "" && !slices.Contains(next.EarlierSessionIDs, item.SessionID) {
					next.EarlierSessionIDs = append(next.EarlierSessionIDs, item.SessionID)
				}
			}
		}
		switch {
		case !graph:
			next.SessionID = st.SessionID
		case st.SessionID != "":
			next.ResumeSessionID = st.SessionID
		default:
			next.ResumeSessionID = st.ResumeSessionID
		}
		return next
	}
	if !graph {
		// From the first step, not the current one: an earlier resume that
		// took such a step as complete left the run past it. Every step
		// before the current one is completed (AWUpdate), so for any other
		// run this ends where starting at the current step would.
		first := 0
		for first < len(r.Steps) && awSequenceStepDone(r, first) {
			first++
		}
		if first >= len(r.Steps) {
			return ""
		}
		for i := first; i < len(r.Steps); i++ {
			r.Steps[i] = fresh(r.Steps[i])
		}
		r.CurrentStep = first
		return r.Steps[first].StepID
	}
	stopped := map[string]bool{}
	for i, st := range r.Steps {
		if st.Status == af.Completed {
			continue
		}
		stopped[st.StepID] = st.Status == af.Failed || st.Status == af.Interrupted || st.Status == af.Cancelled
		r.Steps[i] = fresh(st)
	}
	awGraphProgress(r)
	// The branches a completed condition leaves out, as the dispatcher marks
	// them, one round of propagation at a time.
	planned := slices.Clone(r.Steps)
	for range planned {
		plan, err := af.PlanGraph(r.Definition, planned)
		if err != nil {
			return ""
		}
		if len(plan.Skipped) == 0 {
			break
		}
		for _, id := range plan.Skipped {
			if i := awGraphStepIndex(af.Run{Steps: planned}, id); i >= 0 && planned[i].Status == af.Queued {
				planned[i].Status = af.Skipped
			}
		}
	}
	from := ""
	for _, st := range planned {
		if st.Status != af.Queued {
			continue
		}
		if stopped[st.StepID] {
			return st.StepID
		}
		if from == "" {
			from = st.StepID
		}
	}
	return from
}

func (s *Store) AWCancel(owner, agent, wid, rid string) (af.Run, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return af.Run{}, err
	}
	defer tx.Rollback()
	r, err := awRun(tx, owner, agent, wid, rid)
	if err != nil {
		return r, err
	}
	if awTerminal(r.Status) {
		if r.Status == af.Cancelled {
			return r, nil
		}
		return r, ErrConflict
	}
	if r.Revision == math.MaxInt64 {
		return r, ErrConflict
	}
	rows, err := tx.Query(`SELECT `+prefixedColumns("q")+` FROM taskqueue_runs q JOIN agent_workflow_executions e ON e.execution_id=q.id WHERE e.run_id=?`, rid)
	if err != nil {
		return r, err
	}
	executions := []storedRun{}
	for rows.Next() {
		q, e := decodeRow(rows)
		if e != nil {
			rows.Close()
			return r, e
		}
		executions = append(executions, q)
	}
	if err = rows.Close(); err != nil {
		return r, err
	}
	active := false
	for _, q := range executions {
		if q.Status == Running {
			active = true
			_, err = tx.Exec(`UPDATE taskqueue_runs SET cancel_requested=1 WHERE id=? AND status='running'`, q.ID)
		} else if q.Status == Queued {
			_, err = tx.Exec(`UPDATE taskqueue_runs SET status='cancelled',cancel_requested=1,revision=revision+1,finished_at=?,end_reason='cancelled_before_start' WHERE id=? AND status='queued'`, now(), q.ID)
		}
		if err != nil {
			return r, err
		}
	}
	r.CancelRequested = true
	// Like the queue cancellation intent, an active logical Run keeps its
	// execution revision so the actual worker can still settle its receipt.
	// A persisted confirmation is already a safe boundary, even if its old
	// dispatcher segment has not yet returned from its short finish epilogue.
	stopNow := !active || r.Status == af.WaitingConfirmation || r.Status == af.Queued
	if stopNow {
		r.Revision++
	}
	r.UpdatedAt = now()
	if stopNow {
		r.Status = af.Cancelled
	}
	if err = awSaveRun(tx, r); err != nil {
		return r, err
	}
	if err = tx.Commit(); err != nil {
		return r, err
	}
	return r, nil
}

// AWRecover follows Store.Recover under the exclusive controller lease. Only
// unknown executing work is interrupted; persisted human waits are untouched.
func (s *Store) AWRecover() error {
	if err := s.awGraphRecover(); err != nil {
		return err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	rows, err := tx.Query(awRunQuery + ` WHERE EXISTS(SELECT 1 FROM agent_workflow_executions e JOIN taskqueue_runs q ON q.id=e.execution_id WHERE e.run_id=r.id AND q.status='interrupted') AND NOT EXISTS(SELECT 1 FROM agent_workflow_executions e JOIN taskqueue_runs q ON q.id=e.execution_id WHERE e.run_id=r.id AND q.status IN ('queued','running'))`)
	if err != nil {
		return err
	}
	runs := []af.Run{}
	for rows.Next() {
		r, e := awDecodeRun(rows)
		if e != nil {
			rows.Close()
			return e
		}
		runs = append(runs, r)
	}
	if err = rows.Close(); err != nil {
		return err
	}
	for _, r := range runs {
		if r.Status != af.Running && r.Status != af.Queued {
			continue
		}
		r.Status = af.Interrupted
		r.Error = "执行期间服务中断，外部操作结果待核查；未自动重跑"
		if r.CurrentStep < len(r.Steps) && r.Steps[r.CurrentStep].Status == af.Running {
			r.Steps[r.CurrentStep].Status = af.Interrupted
			r.Steps[r.CurrentStep].FinishedAt = now()
			awStopRepeatItems(&r.Steps[r.CurrentStep], af.Interrupted, r.Error)
		}
		r.Revision++
		r.UpdatedAt = now()
		if err = awSaveRun(tx, r); err != nil {
			return err
		}
	}
	return tx.Commit()
}
