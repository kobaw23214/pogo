package web

// Private Agent procedures share no platform-workflow grants, publication or
// callback state. Both conversation tools and the panel enter this boundary.
import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"time"
	"unicode/utf8"

	af "github.com/yosukeno/pogo/agentworkflow"
	"github.com/yosukeno/pogo/identity"
	"github.com/yosukeno/pogo/taskqueue"
	"github.com/yosukeno/pogo/tools"
)

type agentWorkflowRequest struct {
	Action           string          `json:"action"`
	WorkflowID       string          `json:"workflow_id,omitempty"`
	RunID            string          `json:"run_id,omitempty"`
	StepID           string          `json:"step_id,omitempty"`
	RequestID        string          `json:"request_id,omitempty"`
	SourceSessionID  string          `json:"source_session_id,omitempty"`
	ExpectedRevision int             `json:"expected_revision,omitempty"`
	ExpectedHash     string          `json:"expected_hash,omitempty"`
	VersionID        string          `json:"version_id,omitempty"`
	TargetRevision   int             `json:"target_revision,omitempty"`
	BeforeRevision   int             `json:"before_revision,omitempty"`
	Name             string          `json:"name,omitempty"`
	Description      string          `json:"description,omitempty"`
	Inputs           json.RawMessage `json:"inputs,omitempty"`
	Steps            []af.Step       `json:"steps,omitempty"`
	Graph            *af.Graph       `json:"graph,omitempty"`
	ToolApprovalMode string          `json:"tool_approval_mode,omitempty"`
	StartMode        string          `json:"start_mode,omitempty"`
	Operations       []af.Operation  `json:"operations,omitempty"`
	Definition       *af.Definition  `json:"definition,omitempty"`
	Files            []string        `json:"files,omitempty"`
	Feedback         string          `json:"feedback,omitempty"`
	NodeInputs       json.RawMessage `json:"node_inputs,omitempty"`
	ItemIndex        *int            `json:"item_index,omitempty"`
	IncludeDeleted   bool            `json:"include_deleted,omitempty"`
	// What purge_removed deletes (agent_workflow_purge.go).
	Workflows []awPurgeTarget `json:"workflows,omitempty"`

	TemplateJSON string `json:"template_json,omitempty"`
	// Path names a template file in the conversation's workspace, for
	// import_template.
	Path string `json:"path,omitempty"`

	// MCP event triggers (agent_workflow_events.go).
	SourceID        string            `json:"source_id,omitempty"`
	EventName       string            `json:"event_name,omitempty"`
	Arguments       json.RawMessage   `json:"arguments,omitempty"`
	Mapping         map[string]string `json:"mapping,omitempty"`
	Sample          *awEventSample    `json:"sample,omitempty"`
	BindingID       string            `json:"binding_id,omitempty"`
	BindingRevision int64             `json:"binding_revision,omitempty"`
	EventID         string            `json:"event_id,omitempty"`
	Reason          string            `json:"reason,omitempty"`
	Before          int64             `json:"before,omitempty"`
}
type agentWorkflowCaps struct {
	Read                    bool     `json:"read"`
	Edit                    bool     `json:"edit"`
	Enable                  bool     `json:"enable"`
	Run                     bool     `json:"run"`
	Confirm                 bool     `json:"confirm"`
	Tools                   []string `json:"tools"`
	MissingTools            []string `json:"missing_tools"`
	Reason                  string   `json:"reason,omitempty"`
	GraphVersion            int      `json:"graph_version"`
	TemplateVersion         int      `json:"template_version"`
	StepKinds               []string `json:"step_kinds"`
	ConditionOperators      []string `json:"condition_operators"`
	MaxParallelNodes        int      `json:"max_parallel_nodes"`
	MaxSteps                int      `json:"max_steps"`
	MaxRepeatItems          int      `json:"max_repeat_items"`
	MaxCodeRetries          int      `json:"max_code_retries"`
	ToolApprovalModes       []string `json:"tool_approval_modes"`
	DefaultToolApprovalMode string   `json:"default_tool_approval_mode"`
}

func awCaps(a studioAgent, available bool) agentWorkflowCaps {
	c := agentWorkflowCaps{Read: true, Tools: []string{}, MissingTools: []string{}, GraphVersion: 1, TemplateVersion: af.WorkflowTemplateVersionResources, ToolApprovalModes: []string{af.ToolApprovalStandard, af.ToolApprovalStrict, af.ToolApprovalAuto}, DefaultToolApprovalMode: af.ToolApprovalStandard,
		StepKinds:          []string{"agent", "code", "iteration", "loop", "confirm", "condition", "parallel", "join"},
		ConditionOperators: []string{"equals", "not_equals", "contains", "not_contains", "is_empty", "not_empty", "gt", "gte", "lt", "lte"}, MaxParallelNodes: awGraphConcurrency, MaxSteps: af.MaxSteps, MaxRepeatItems: af.MaxRepeatItems, MaxCodeRetries: af.MaxCodeRetries}
	for _, g := range []string{"read", "edit", "enable", "run"} {
		n := "agent_workflow_" + g
		if available && tools.BuiltinSelected(a.Tools, n) {
			c.Tools = append(c.Tools, n)
		} else {
			c.MissingTools = append(c.MissingTools, n)
		}
	}
	c.Edit = available && tools.BuiltinSelected(a.Tools, "agent_workflow_edit")
	c.Enable = available && tools.BuiltinSelected(a.Tools, "agent_workflow_enable")
	c.Run = available && tools.BuiltinSelected(a.Tools, "agent_workflow_run")
	c.Confirm = c.Run
	if !c.Edit || !c.Run {
		c.Reason = "当前 Agent 尚未启用完整的内部工作流能力；请由有权管理者在 Agent 配置中勾选 agent-workflows 技能。"
	}
	return c
}
func (s *Server) registerAgentWorkflowRoutes() {
	s.registerAgentWorkflowLayoutRoutes()
	s.registerAgentWorkflowActivityRoutes()
	s.mgr.mu.Lock()
	s.mgr.agentWorkflowHost = s
	s.mgr.mu.Unlock()
	s.mux.HandleFunc("GET /api/apps/{aid}/agent-workflows", func(w http.ResponseWriter, r *http.Request) {
		s.handleAgentWorkflow(w, r, "read", []byte(`{"action":"list"}`))
	})
	s.mux.HandleFunc("POST /api/apps/{aid}/agent-workflows/{group}", func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, af.MaxRequestBytes))
		if err != nil {
			writeErr(w, 400, err)
			return
		}
		s.handleAgentWorkflow(w, r, r.PathValue("group"), raw)
	})
}
func (s *Server) handleAgentWorkflow(w http.ResponseWriter, r *http.Request, group string, raw []byte) {
	owner, ok := s.taskCenterOwner(r)
	if !ok {
		writeErr(w, 404, ErrNotFound)
		return
	}
	// Whether the caller reaches the Agent comes first, as on its page
	// (studioApp). Asked of any id, this answered 200 with a capability list
	// to a read and 403 to a write: of a draft, of another account's
	// assistant, of an id that is no Agent. A read took the Agent as it is
	// stored besides, so a candidate flow was checked against a draft's own
	// skills. The conversation tools do not come this way: their Agent is the
	// one their conversation is bound to.
	if _, reached := s.reachableAgent(r, r.PathValue("aid")); !reached {
		writeErr(w, http.StatusNotFound, errAgentUnreached)
		return
	}
	value, err := s.agentWorkflowAction(r.Context(), owner, r.PathValue("aid"), "", group, raw)
	if err != nil {
		writeErr(w, awErrorStatus(err), err)
		return
	}
	writeJSON(w, 200, value)
}

// awErrorStatus is the HTTP status of a workflow action's error.
func awErrorStatus(err error) int {
	var denied *awHTTPError
	switch {
	case errors.As(err, &denied):
		return denied.status
	case errors.Is(err, taskqueue.ErrAWEventStartRequired):
		return http.StatusForbidden
	case errors.Is(err, taskqueue.ErrNotFound) || errors.Is(err, ErrNotFound):
		return http.StatusNotFound
	case errors.Is(err, taskqueue.ErrConflict) || errors.Is(err, af.ErrConflict):
		return http.StatusConflict
	}
	return http.StatusBadRequest
}

type awHTTPError struct {
	status  int
	message string
}

func (e *awHTTPError) Error() string { return e.message }
func awDenied(message string) error  { return &awHTTPError{403, message} }
func awDecode(raw []byte, dst any) error {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(dst); err != nil {
		return err
	}
	if d.Decode(new(any)) != io.EOF {
		return errors.New("请求只能包含一个 JSON 对象")
	}
	return nil
}
func awFingerprint(a studioAgent) string {
	raw, _ := json.Marshal(struct {
		Instructions, Model string
		Models, Skills, MCP *[]string
		Tools               *[]string
		SkillBinding        json.RawMessage
		SkillToolBindings   []string `json:"SkillToolBindings,omitempty"`
	}{a.Instructions, a.Model, a.Models, a.Skills, a.MCPServers, a.Tools, a.SkillBinding, a.SkillToolBindings})
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}
func awPublicRun(run af.Run) af.Run {
	run.ResumeFrom = taskqueue.AWResumeFrom(run)
	run.OwnerID = ""
	run.AgentSnapshot = nil
	run.Workspace = ""
	run.Definition = awPublicDefinition(run.Definition)
	return run
}
func awRequestedStartMode(raw json.RawMessage) bool {
	var value string
	return json.Unmarshal(raw, &value) == nil && (value == af.StartManual || value == af.StartDataflow)
}

func awPublicDefinition(d af.Definition) af.Definition {
	d.OwnerID = ""
	d.StartMode = d.EffectiveStartMode()
	return d
}

// The editor needs both the draft's start mode and the mode of the immutable
// version its bindings are listening to. Keep this view out of stored records.
func awDraftResponse(db *taskqueue.Store, out map[string]any, draft af.Definition) (map[string]any, error) {
	var enabledMode string
	if draft.EnabledVersion != "" {
		enabled := draft
		if draft.EnabledVersion != draft.DefinitionHash {
			var err error
			enabled, err = db.AWVersion(draft.OwnerID, draft.AgentID, draft.ID, draft.EnabledVersion)
			if err != nil {
				return nil, err
			}
		}
		enabledMode = enabled.EffectiveStartMode()
	}
	out["workflow"] = struct {
		af.Definition
		EnabledStartMode string `json:"enabled_start_mode,omitempty"`
	}{awPublicDefinition(draft), enabledMode}
	return out, nil
}

func (s *Server) agentWorkflowAction(ctx context.Context, owner *identity.Scope, aid, source, group string, raw []byte) (result map[string]any, actionErr error) {
	if !validID(aid) {
		return nil, ErrNotFound
	}
	if active, _ := s.mgr.releaseMaintenance(); active && group != "read" {
		return nil, &awHTTPError{503, "服务维护中，请稍后操作"}
	}
	a, available := s.mgr.studio.get(aid)
	available = available && a.Status == "ready"
	capAgent := a
	capAgent.Tools = s.mgr.studioNativeSelection(a)
	caps := awCaps(capAgent, available)
	if group != "read" && (!available || group == "edit" && !caps.Edit || group == "enable" && !caps.Enable || (group == "run" || group == "confirm") && !caps.Run) {
		return nil, awDenied("当前 Agent 未授权此内部工作流操作")
	}
	if group != "read" && group != "edit" && group != "enable" && group != "run" && group != "confirm" {
		return nil, errors.New("未知内部工作流操作")
	}
	s.mgr.mu.Lock()
	valid := s.mgr.scheduleOwnerValid
	s.mgr.mu.Unlock()
	if valid == nil || !valid(owner) {
		return nil, awDenied("当前账号不可用")
	}
	var q agentWorkflowRequest
	if err := awDecode(raw, &q); err != nil {
		return nil, err
	}
	var fields map[string]json.RawMessage
	_ = json.Unmarshal(raw, &fields)
	if _, supplied := fields["template_json"]; supplied && (group != "edit" || q.Action != "import_template") {
		return nil, errors.New("template_json 仅用于导入工作流模板")
	}
	if _, supplied := fields["path"]; supplied && (group != "edit" || q.Action != "import_template") {
		return nil, errors.New("path 仅用于从对话工作区的文件导入工作流模板")
	}
	for _, name := range awEventFields {
		if _, supplied := fields[name]; supplied && !awEventAction(group, q.Action) {
			return nil, fmt.Errorf("%s 仅用于 MCP 事件触发的操作", name)
		}
	}
	if mode, supplied := fields["start_mode"]; supplied {
		if group != "edit" || q.Action != "create" || !awRequestedStartMode(mode) {
			return nil, errors.New("start_mode 仅用于创建流程，取值为 manual 或 dataflow；修改请使用 set_metadata")
		}
	}
	if mode, supplied := fields["tool_approval_mode"]; supplied {
		var value string
		if group != "edit" || q.Action != "create" || json.Unmarshal(mode, &value) != nil || value == "" || !af.ValidToolApprovalMode(value) {
			return nil, errors.New("tool_approval_mode仅用于创建，且仅支持standard、strict或auto；修改请使用set_metadata")
		}
	}
	if value, supplied := fields["operations"]; supplied {
		var operations []map[string]json.RawMessage
		if json.Unmarshal(value, &operations) == nil {
			for _, operation := range operations {
				if mode, supplied := operation["start_mode"]; supplied {
					var op string
					_ = json.Unmarshal(operation["op"], &op)
					if group != "edit" || q.Action != "patch" || op != "set_metadata" || !awRequestedStartMode(mode) {
						return nil, errors.New("仅可通过 set_metadata 设置开始方式为 manual 或 dataflow")
					}
				}
				if mode, supplied := operation["tool_approval_mode"]; supplied {
					var value, op string
					_ = json.Unmarshal(operation["op"], &op)
					if op != "set_metadata" || json.Unmarshal(mode, &value) != nil || value == "" || !af.ValidToolApprovalMode(value) {
						return nil, errors.New("tool_approval_mode仅能在set_metadata中设置standard、strict或auto")
					}
				}
			}
		}
	}
	if q.IncludeDeleted && (group != "read" || q.Action != "list") {
		return nil, errors.New("include_deleted仅用于读取流程列表")
	}
	if _, supplied := fields["workflows"]; supplied && (group != "edit" || q.Action != "purge_removed") {
		return nil, errors.New("workflows 仅用于清空「已移除」")
	}
	if q.ItemIndex != nil && (group != "read" || q.Action != "artifact" || *q.ItemIndex < 0 || *q.ItemIndex >= af.MaxRepeatItems) {
		return nil, errors.New("item_index仅用于读取0–99号迭代项的真实产物")
	}
	if source != "" {
		if q.SourceSessionID != "" && q.SourceSessionID != source {
			return nil, awDenied("来源会话不匹配")
		}
		q.SourceSessionID = source
	}
	if q.SourceSessionID != "" && !s.mgr.backgroundTaskSessionOwned(q.SourceSessionID, aid, sessionResultOwnerKey(owner)) {
		return nil, ErrNotFound
	}
	if q.SourceSessionID != "" && s.mgr.agentWorkflowMarker(q.SourceSessionID) != nil {
		return nil, awDenied("执行会话不能再次创建或调用内部流程")
	}
	db, err := s.mgr.taskRuns.database(true)
	if err != nil {
		return nil, err
	}
	if q.RunID != "" {
		if err := s.mgr.eventRunAllowed(db, owner, q.RunID, group != "read" && q.Action != "cancel"); err != nil {
			return nil, err
		}
	}
	key := sessionResultOwnerKey(owner)
	out := map[string]any{"ok": true, "agent_id": aid, "capabilities": caps}
	if group != "read" {
		defer func() {
			if actionErr == nil {
				run, _ := result["run"].(af.Run)
				s.mgr.assistantWorkChanged(owner, aid, run.SourceSessionID)
			}
		}()
	}
	if awEventAction(group, q.Action) {
		return s.agentWorkflowEvent(ctx, owner, aid, q, fields, out)
	}
	switch group {
	case "read":
		switch q.Action {
		case "run_status":
			rows, e := db.AWActiveRunStatus(key, aid)
			if e != nil {
				return nil, e
			}
			out["run_status"] = rows
		case "resources":
			resources, e := s.agentWorkflowResources(ctx, owner, a, q.SourceSessionID)
			if e != nil {
				return nil, e
			}
			out["resources"] = resources
		case "capabilities":
			out["capabilities"] = caps
			out["code_runtimes"] = awCodeRuntimes()
		case "list":
			rows, e := db.AWList(key, aid, q.IncludeDeleted)
			if e != nil {
				return nil, e
			}
			for i := range rows {
				rows[i] = awPublicDefinition(rows[i])
			}
			out["workflows"] = rows
		case "get":
			d, e := db.AWGet(key, aid, q.WorkflowID)
			if e != nil {
				return nil, e
			}
			return awDraftResponse(db, out, d)
		case "export_template":
			if len(fields) > 2 || q.WorkflowID == "" {
				return nil, errors.New("导出需要一个已保存的工作流")
			}
			template, e := db.AWExportTemplate(key, aid, q.WorkflowID)
			if e != nil {
				return nil, e
			}
			if e = s.mgr.awNameTemplateSkills(owner, a, &template); e != nil {
				return nil, e
			}
			raw, e := json.Marshal(template)
			if e != nil {
				return nil, e
			}
			templateJSON := string(raw)
			encoded, e := json.Marshal(templateJSON)
			if e != nil {
				return nil, e
			}
			// The client transports the original JSON as a string so code
			// constants never pass through a JavaScript number. Leave room
			// for the import envelope and its escaped idempotency key.
			if len(encoded) > af.MaxRequestBytes-1024 {
				return nil, errors.New("流程模板超过 4 MiB 的导入请求限制")
			}
			out["template_json"] = templateJSON
		case "versions":
			page, e := db.AWVersions(key, aid, q.WorkflowID, q.BeforeRevision)
			if e != nil {
				return nil, e
			}
			out["versions"], out["has_more"] = page.Versions, page.HasMore
			if page.NextBeforeRevision > 0 {
				out["next_before_revision"] = page.NextBeforeRevision
			}
			if page.EnabledVersion != nil {
				out["enabled_version"] = page.EnabledVersion
			}
		case "version":
			d, version, e := db.AWDefinitionVersion(key, aid, q.WorkflowID, q.VersionID, q.TargetRevision)
			if e != nil {
				return nil, e
			}
			out["workflow"], out["version"] = awPublicDefinition(d), version
		case "validate":
			var d af.Definition
			if q.Definition != nil {
				d = *q.Definition
				if d.OwnerID != "" || d.AgentID != "" || d.ID != "" {
					return nil, errors.New("候选定义不能指定归属身份")
				}
				if d.Revision == 0 {
					d.Revision = 1
				}
				// Match the defaults persisted by a new workflow so the reviewed
				// candidate and its first saved version have the same hash.
				if q.WorkflowID == "" {
					d.CanonicalizeStartMode()
					if d.Inputs == nil {
						d.Inputs = []af.Input{}
					}
					if d.Steps == nil {
						d.Steps = []af.Step{}
					}
				}
			} else {
				var e error
				d, e = db.AWGet(key, aid, q.WorkflowID)
				if e != nil {
					return nil, e
				}
				if q.ExpectedRevision > 0 && q.ExpectedRevision != d.Revision {
					return nil, taskqueue.ErrConflict
				}
			}
			ds := af.Validate(d)
			if e := s.validateAgentWorkflowResources(ctx, owner, a, d); e != nil {
				ds = append(ds, af.Diagnostic{Code: "invalid_resources", Severity: "error", Message: e.Error()})
			}
			if len(q.Inputs) > 0 {
				inputs, err := af.DecodeInputs(d, q.Inputs)
				if err != nil {
					return nil, err
				}
				if err := awInputs(d, inputs); err != nil {
					ds = append(ds, af.Diagnostic{Code: "invalid_inputs", Severity: "error", Message: err.Error()})
				}
			}
			out["diagnostics"] = ds
			counts := map[string]int{}
			for _, diagnostic := range ds {
				counts[diagnostic.Code]++
			}
			out["diagnostic_count"] = len(ds)
			out["diagnostic_counts"] = counts
			out["valid"] = len(ds) == 0
			out["definition_hash"] = af.Hash(d)
		case "runs":
			rows, e := db.AWRuns(key, aid, q.WorkflowID)
			if e != nil {
				return nil, e
			}
			visible := rows[:0]
			for _, row := range rows {
				if s.mgr.eventRunAllowed(db, owner, row.ID, false) == nil {
					visible = append(visible, awPublicRun(row))
				}
			}
			out["runs"] = visible
		case "run", "artifact":
			run, e := db.AWRun(key, aid, q.WorkflowID, q.RunID)
			if e != nil {
				return nil, e
			}
			if q.Action == "run" {
				out["run"] = awPublicRun(run)
			} else {
				var path, expectedSHA string
				artifactStepID := q.StepID
				for _, st := range run.Steps {
					if st.StepID == q.StepID {
						if q.ItemIndex == nil {
							path, expectedSHA = st.Artifact, st.ArtifactSHA256
						} else if st.Repeat != nil && *q.ItemIndex >= 0 && *q.ItemIndex < len(st.Repeat.Items) {
							item := st.Repeat.Items[*q.ItemIndex]
							if item.Index == *q.ItemIndex {
								path, expectedSHA = item.Artifact, item.ArtifactSHA256
								artifactStepID = awRepeatArtifactID(st.StepID, st.Resumed, item.Index)
							}
						}
					}
				}
				if path == "" {
					return nil, ErrNotFound
				}
				b, e := s.mgr.awReadArtifact(run.ID, artifactStepID)
				if e != nil {
					return nil, e
				}
				sum := sha256.Sum256(b)
				if expectedSHA == "" || hex.EncodeToString(sum[:]) != expectedSHA {
					return nil, errors.New("历史产物校验失败")
				}
				if !utf8.Valid(b) {
					return nil, errors.New("产物不是可预览文本")
				}
				out["text"] = string(b)
				out["path"] = path
			}
		default:
			return nil, errors.New("未知读取操作")
		}
	case "edit":
		if awPurgeAction(q.Action) {
			return s.agentWorkflowPurge(owner, aid, source, q, fields, out)
		}
		if q.RequestID == "" {
			return nil, errors.New("编辑需要 request_id")
		}
		ensureWorkspace := func() error { return s.mgr.ensureWorkflowDirectory(owner, aid) }
		if q.Action == "import_template" {
			_, inline := fields["template_json"]
			_, file := fields["path"]
			_, named := fields["source_session_id"]
			most := 3
			if named {
				most++
			}
			if len(fields) > most || inline == file || inline && q.TemplateJSON == "" || file && q.Path == "" {
				return nil, errors.New("导入需要一份工作流模板：template_json，或对话工作区里模板文件的 path，二选一")
			}
			text := []byte(q.TemplateJSON)
			if file {
				if q.SourceSessionID == "" {
					return nil, errors.New("path 是对话工作区里的文件，要在对话里导入")
				}
				if !af.SafePath(q.Path) {
					return nil, errors.New("path 必须是对话工作区里的相对路径")
				}
				dir, e := s.awSourceDir(owner, aid, q.SourceSessionID)
				if e != nil {
					return nil, e
				}
				if text, e = s.mgr.awReadOwned(owner, filepath.Join(dir, filepath.FromSlash(q.Path)), af.MaxRequestBytes); e != nil {
					return nil, fmt.Errorf("模板文件 %s: %w", q.Path, e)
				}
			}
			var template af.WorkflowTemplate
			if err := awDecode(text, &template); err != nil {
				return nil, fmt.Errorf("无法读取工作流模板: %w", err)
			}
			var unresolved []awTemplateUnresolvedSkill
			if template.Format == af.WorkflowTemplateFormat && af.ValidateTemplateVersion(template) == nil {
				var err error
				if unresolved, err = s.mgr.awMatchTemplateSkills(owner, a, &template); err != nil {
					return nil, err
				}
			}
			d, reused, e := db.AWImportTemplateWithWorkspace(key, aid, q.RequestID, template, ensureWorkspace)
			if errors.Is(e, af.ErrInvalid) {
				return nil, &awHTTPError{http.StatusBadRequest, e.Error()}
			}
			if e != nil {
				return nil, e
			}
			out["reused"] = reused
			if len(unresolved) > 0 {
				out["unresolved_skills"] = unresolved
			}
			return awDraftResponse(db, out, d)
		}
		var inputs []af.Input
		if len(q.Inputs) > 0 && json.Unmarshal(q.Inputs, &inputs) != nil {
			return nil, errors.New("流程输入定义必须为参数列表")
		}
		edit := af.EditRequest{Action: q.Action, WorkflowID: q.WorkflowID, RequestID: q.RequestID, Name: q.Name, Description: q.Description, ExpectedRevision: q.ExpectedRevision, Inputs: inputs, Steps: q.Steps, Graph: q.Graph, ToolApprovalMode: q.ToolApprovalMode, StartMode: q.StartMode, Operations: q.Operations, VersionID: q.VersionID, TargetRevision: q.TargetRevision}
		d, reused, e := db.AWEditWithWorkspace(key, aid, edit, ensureWorkspace)
		if e != nil {
			return nil, e
		}
		out["reused"] = reused
		return awDraftResponse(db, out, d)
	case "enable":
		if q.Action != "enable" && q.Action != "disable" {
			return nil, errors.New("仅支持启用或停用")
		}
		d, e := db.AWEnable(key, aid, q.WorkflowID, q.ExpectedRevision, q.ExpectedHash, q.Action == "enable", q.RunID)
		if e != nil {
			return nil, e
		}
		return awDraftResponse(db, out, d)
	case "confirm":
		if q.StepID == "" || q.RequestID == "" || len(q.RequestID) > 128 || len(q.Feedback) > 16384 {
			return nil, errors.New("确认请求缺少有效标识或意见过长")
		}
		current, e := db.AWRun(key, aid, q.WorkflowID, q.RunID)
		if e != nil {
			return nil, e
		}
		if e = s.mgr.checkAgentWorkflowResources(ctx, owner, a, current); e != nil {
			return nil, e
		}
		run, _, reused, e := db.AWConfirm(key, aid, q.WorkflowID, q.RunID, q.RequestID, q.Feedback, q.StepID)
		if e != nil {
			return nil, e
		}
		out["run"] = awPublicRun(run)
		out["reused"] = reused
		s.mgr.taskRuns.wake()
	case "run":
		if q.RequestID == "" || len(q.RequestID) > 128 {
			return nil, errors.New("运行控制需要有效 request_id")
		}
		if q.Action == "cancel" {
			run, e := db.AWCancel(key, aid, q.WorkflowID, q.RunID)
			if e != nil {
				return nil, e
			}
			segments, e := db.AWExecutions(key, aid, q.WorkflowID, q.RunID)
			if e != nil {
				return nil, e
			}
			for _, seg := range segments {
				if seg.Status == taskqueue.Queued || seg.Status == taskqueue.Running {
					_, _ = s.mgr.taskRuns.cancel(seg.ID, seg.Revision)
				}
			}
			out["run"] = awPublicRun(run)
			return out, nil
		}
		if q.Action == "test_node" {
			return s.agentWorkflowTestCodeNode(ctx, owner, a, db, q, out)
		}
		if q.Action != "run_saved" && q.Action != "trial" && q.Action != "start" && q.Action != "retry" && q.Action != "resume" {
			return nil, errors.New("未知执行操作")
		}
		d, e := db.AWGet(key, aid, q.WorkflowID)
		if e != nil {
			return nil, e
		}
		if d.Deleted {
			return nil, fmt.Errorf("%w: 流程已删除，只能查看历史", taskqueue.ErrConflict)
		}
		if d.Archived {
			return nil, errors.New("流程已归档")
		}
		if q.Action == "resume" {
			// "retry" makes a new run from the first node; "resume" goes on
			// with this one from the node where it stopped (AWResume).
			old, e := db.AWRun(key, aid, q.WorkflowID, q.RunID)
			if e != nil {
				return nil, e
			}
			if e = s.mgr.checkPreviousWorkflow(ctx, owner, a, &old); e != nil {
				return nil, e
			}
			run, _, reused, e := db.AWResume(key, aid, q.WorkflowID, q.RunID, q.RequestID)
			if e != nil {
				return nil, e
			}
			out["run"] = awPublicRun(run)
			out["reused"] = reused
			s.mgr.taskRuns.wake()
			return out, nil
		}
		trial := q.Action == "trial"
		fromSaved := q.Action == "run_saved"
		if (fromSaved || q.Action == "start") && d.EffectiveStartMode() == af.StartDataflow {
			return nil, taskqueue.ErrAWEventStartRequired
		}
		var retry string
		var inputs map[string]string
		var nodeTest *af.NodeTest
		if q.Action == "retry" {
			old, e := db.AWRun(key, aid, q.WorkflowID, q.RunID)
			if e != nil {
				return nil, e
			}
			if old.Status != af.Failed && old.Status != af.Cancelled && old.Status != af.Interrupted {
				return nil, taskqueue.ErrConflict
			}
			d, inputs, trial, retry = old.Definition, old.Inputs, old.Trial, old.ID
			fromSaved = old.FromSaved
			nodeTest = old.NodeTest
			q.Files = nil
		}
		if (trial || fromSaved) && q.Action != "retry" {
			if q.ExpectedRevision != d.Revision || q.ExpectedHash != af.Hash(d) {
				return nil, taskqueue.ErrConflict
			}
		} else if q.Action != "retry" {
			if d.EnabledVersion == "" || q.VersionID != "" && q.VersionID != d.EnabledVersion {
				return nil, taskqueue.ErrConflict
			}
			d, e = db.AWVersion(key, aid, d.ID, d.EnabledVersion)
			if e != nil {
				return nil, e
			}
			if d.EffectiveStartMode() == af.StartDataflow {
				return nil, taskqueue.ErrAWEventStartRequired
			}
		}
		if inputs == nil {
			inputs, e = af.DecodeInputs(d, q.Inputs)
			if e != nil {
				return nil, e
			}
		}
		if nodeTest == nil {
			inputs, e = af.NormalizeInputs(d, inputs)
		}
		if e != nil {
			return nil, e
		}
		if ds := af.Validate(d); len(ds) > 0 {
			return nil, errors.New(ds[0].Message)
		}
		run, e := s.prepareAgentWorkflowRun(ctx, owner, a, d, q.SourceSessionID, inputs, q.Files, trial, retry)
		if e != nil {
			return nil, e
		}
		run.FromSaved = fromSaved
		keepWorkspace := false
		defer func() {
			if !keepWorkspace {
				s.mgr.awRemoveWorkspace(owner, run.Workspace)
			}
		}()
		if retry != "" {
			run.NodeTest = nodeTest
			old, e := db.AWRun(key, aid, q.WorkflowID, retry)
			if e != nil {
				return nil, e
			}
			if e = s.mgr.checkPreviousWorkflow(ctx, owner, a, &old); e != nil {
				return nil, e
			}
			run.AgentSnapshot = old.AgentSnapshot
			run.AgentFingerprint = old.AgentFingerprint
			if e = s.copyAgentWorkflowRetryFiles(owner, &run, old); e != nil {
				return nil, e
			}
			if e = s.copyAgentWorkflowRetryResources(owner, &run, old); e != nil {
				return nil, e
			}
		}
		accepted, _, reused, e := db.AWAdmit(run, q.RequestID)
		if e != nil {
			return nil, e
		}
		keepWorkspace = !reused
		out["run"] = awPublicRun(accepted)
		out["reused"] = reused
		s.mgr.taskRuns.wake()
	}
	return out, nil
}
func awInputs(d af.Definition, values map[string]string) error {
	return af.ValidateInputs(d, values)
}
func awReadFile(dir, relative string, limit int64) ([]byte, error) {
	if !af.SafePath(relative) {
		return nil, errors.New("文件路径不合法")
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	f, err := root.Open(relative)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Size() > limit {
		return nil, errors.New("文件须为大小受限的普通文件")
	}
	b, err := io.ReadAll(io.LimitReader(f, limit+1))
	if int64(len(b)) > limit {
		return nil, errors.New("文件过大")
	}
	return b, err
}

// awSourceDir is the folder a call's file names are relative to: the
// workspace of the conversation it came from, or the Agent's own folder.
func (s *Server) awSourceDir(owner *identity.Scope, aid, source string) (string, error) {
	base := s.mgr.cfg.Cwd
	if owner != nil {
		base = s.mgr.UserRoot(*owner)
	}
	if source == "" {
		return filepath.Join(base, "agents", aid), nil
	}
	sess, err := s.mgr.Get(source)
	if err != nil {
		return "", err
	}
	return sess.cwd, nil
}

func (s *Server) prepareAgentWorkflowRun(ctx context.Context, owner *identity.Scope, a studioAgent, d af.Definition, source string, inputs map[string]string, files []string, trial bool, retry string) (af.Run, error) {
	return s.prepareAgentWorkflowRunAt(ctx, owner, a, d, source, inputs, files, trial, retry, "afr_"+rand.Text(), true)
}

func (s *Server) prepareAgentWorkflowRunAt(ctx context.Context, owner *identity.Scope, a studioAgent, d af.Definition, source string, inputs map[string]string, files []string, trial bool, retry, id string, cleanupOnError bool) (af.Run, error) {
	if len(files) > 16 {
		return af.Run{}, errors.New("一次最多选择16份材料")
	}
	base := s.mgr.cfg.Cwd
	if owner != nil {
		base = s.mgr.UserRoot(*owner)
	}
	sourceDir, err := s.awSourceDir(owner, a.ID, source)
	if err != nil {
		return af.Run{}, err
	}
	workspace := filepath.Join(base, "agents", a.ID, awRunDirectory, id)
	relative, err := s.mgr.awRelative(owner, filepath.Join(workspace, "inputs"))
	if err != nil {
		return af.Run{}, err
	}
	root, err := s.mgr.awRoot(owner)
	if err != nil {
		return af.Run{}, err
	}
	defer root.Close()
	if err = root.MkdirAll(relative, 0700); err != nil {
		return af.Run{}, err
	}
	success := false
	defer func() {
		if !success && cleanupOnError {
			s.mgr.awRemoveWorkspace(owner, workspace)
		}
	}()
	run := af.Run{ID: id, OwnerID: sessionResultOwnerKey(owner), AgentID: a.ID, WorkflowID: d.ID, VersionID: af.Hash(d), Definition: d, SourceSessionID: source, Workspace: workspace, Inputs: inputs, Trial: trial, RetryOf: retry, Status: af.Queued, CreatedAt: time.Now().UnixMilli(), Steps: []af.StepRun{}}
	total := 0
	for i, path := range files {
		if !af.SafePath(path) {
			return af.Run{}, errors.New("材料必须为当前工作目录内的相对路径")
		}
		if err := ctx.Err(); err != nil {
			return af.Run{}, err
		}
		data, err := s.mgr.awReadOwned(owner, filepath.Join(sourceDir, filepath.FromSlash(path)), 4<<20)
		if err != nil {
			return af.Run{}, fmt.Errorf("材料 %s: %w", path, err)
		}
		total += len(data)
		if total > 16<<20 {
			return af.Run{}, errors.New("材料总计不能超过16MiB")
		}
		dest := fmt.Sprintf("inputs/%02d-%s", i+1, filepath.Base(path))
		if err := s.mgr.awWriteOwned(owner, filepath.Join(workspace, filepath.FromSlash(dest)), data); err != nil {
			return af.Run{}, err
		}
		sum := sha256.Sum256(data)
		run.Files = append(run.Files, af.InputFile{Source: path, Path: dest, SHA256: hex.EncodeToString(sum[:])})
	}
	if retry == "" {
		if err = s.mgr.refreshWorkflowCatalogs(ctx, owner, a); err != nil {
			return af.Run{}, err
		}
		seal := s.mgr.workflowFingerprintInputs(a, owner)
		run.AgentFingerprint = seal.digest()
		run.AgentSnapshot = seal.snapshot(a, owner)
		if err = s.freezeAgentWorkflowResources(ctx, owner, a, &run); err != nil {
			return af.Run{}, err
		}
	}
	success = true
	return run, nil
}
func (s *Server) copyAgentWorkflowRetryFiles(owner *identity.Scope, run *af.Run, old af.Run) error {
	for _, f := range old.Files {
		data, e := s.mgr.awReadOwned(owner, filepath.Join(old.Workspace, filepath.FromSlash(f.Path)), 4<<20)
		if e != nil {
			return e
		}
		sum := sha256.Sum256(data)
		if hex.EncodeToString(sum[:]) != f.SHA256 {
			return errors.New("历史输入材料已改变，不能无提示重试")
		}
		if e = s.mgr.awWriteOwned(owner, filepath.Join(run.Workspace, filepath.FromSlash(f.Path)), data); e != nil {
			return e
		}
		run.Files = append(run.Files, f)
	}
	return nil
}
