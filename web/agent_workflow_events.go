package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/yosukeno/pogo/identity"
	"github.com/yosukeno/pogo/taskqueue"
)

// The MCP event triggers of an Agent's internal workflows, as a conversation
// with the Agent reaches them: agent_workflow_read reads them (event_sources,
// event_types, event_bindings, event_preview, event_history) and
// agent_workflow_enable changes them (bind_event, update_binding,
// enable_binding, pause_binding, archive_binding, skip_event). They act for
// the conversation's account on this Agent's workflows only, through the
// functions the account's panel uses (mcp_events_api.go), so both refuse the
// same things. Turning events on and granting sources stay with an
// administrator, in the MCP settings.

var (
	awEventReads  = []string{"event_sources", "event_types", "event_bindings", "event_preview", "event_history"}
	awEventWrites = []string{"bind_event", "update_binding", "enable_binding", "pause_binding", "archive_binding", "skip_event"}
)

// awEventAction reports one of the trigger actions.
func awEventAction(group, action string) bool {
	return group == "read" && slices.Contains(awEventReads, action) || group == "enable" && slices.Contains(awEventWrites, action)
}

// awEventFields are the request fields only the trigger actions take.
var awEventFields = []string{"source_id", "event_name", "arguments", "mapping", "sample", "binding_id", "binding_revision", "event_id", "reason", "before"}

// awEventAccepts is what each trigger action takes besides its action.
var awEventAccepts = map[string][]string{
	"event_sources":   {},
	"event_types":     {"source_id"},
	"event_bindings":  {"workflow_id"},
	"event_history":   {"binding_id", "before"},
	"event_preview":   {"binding_id", "source_id", "event_name", "workflow_id", "version_id", "arguments", "mapping", "sample"},
	"bind_event":      {"request_id", "source_id", "event_name", "workflow_id", "version_id", "arguments", "mapping"},
	"update_binding":  {"binding_id", "binding_revision", "version_id", "mapping"},
	"enable_binding":  {"binding_id", "binding_revision"},
	"pause_binding":   {"binding_id", "binding_revision"},
	"archive_binding": {"binding_id", "binding_revision"},
	"skip_event":      {"binding_id", "binding_revision", "event_id", "reason"},
}

// awEventSample is a sample event to try a mapping on.
type awEventSample struct {
	EventID   *string         `json:"event_id,omitempty"`
	Name      string          `json:"name,omitempty"`
	Timestamp string          `json:"timestamp,omitempty"`
	Data      json.RawMessage `json:"data"`
}

func (s *Server) agentWorkflowEvent(ctx context.Context, scope *identity.Scope, aid string, q agentWorkflowRequest, fields map[string]json.RawMessage, out map[string]any) (map[string]any, error) {
	accepts := awEventAccepts[q.Action]
	for name := range fields {
		if name != "action" && name != "source_session_id" && !slices.Contains(accepts, name) {
			return nil, fmt.Errorf("%s 不接受 %s", q.Action, name)
		}
	}
	owner, err := s.eventOwnerScope(scope)
	if err != nil {
		return nil, awDenied("这个账号用不了 MCP 事件触发")
	}
	db, err := s.mgr.taskRuns.database(true)
	if err != nil {
		return nil, err
	}
	if err = s.awEvent(ctx, db, owner, aid, q, out); err != nil {
		return nil, awEventError(q.Action, err)
	}
	return out, nil
}

func (s *Server) awEvent(ctx context.Context, db *taskqueue.Store, owner mcpEventOwner, aid string, q agentWorkflowRequest, out map[string]any) error {
	switch q.Action {
	case "event_sources":
		enabled, items, err := eventSourceList(db, owner)
		if err != nil {
			return err
		}
		sources := make([]map[string]any, 0, len(items))
		for _, item := range items {
			disabled, _ := item["source_disabled"].(bool)
			source := map[string]any{"source_id": item["id"], "source_name": item["source_name"], "identity_mode": item["identity_mode"], "available": enabled && !disabled}
			if replay, ok := item["replay"].(*taskqueue.MCPReplayEvidence); ok && replay != nil {
				source["replay_verified"] = replay
			}
			sources = append(sources, source)
		}
		out["events_enabled"], out["sources"] = enabled, sources
		switch {
		case !enabled:
			out["next"] = "MCP event triggers are off on this deployment. An administrator turns them on (Settings > MCP client > MCP event triggers) and grants this account a source; you cannot."
		case len(sources) == 0:
			out["next"] = "No event source is granted to this account. An administrator grants one in the MCP settings; you cannot."
		}
	case "event_types":
		if q.SourceID == "" {
			return errors.New("event_types 需要 source_id（event_sources 返回的）")
		}
		types, err := s.ownedEventTypes(ctx, db, owner, q.SourceID)
		if err != nil {
			return err
		}
		views := make([]map[string]any, 0, len(types))
		for _, t := range types {
			view := map[string]any{"event_name": t.Name, "bindable": slices.Contains(t.Delivery, "push"), "arguments_schema": t.InputSchema, "payload_schema": t.PayloadSchema}
			if t.Description != "" {
				view["description"] = t.Description
			}
			views = append(views, view)
		}
		out["source_id"], out["types"] = q.SourceID, views
	case "event_bindings":
		rows, err := db.MCPEventSubscriptions(owner.OwnerID, owner.AccountID)
		if err != nil {
			return err
		}
		bindings := []map[string]any{}
		for _, row := range rows {
			if row.AgentID == aid && (q.WorkflowID == "" || row.WorkflowID == q.WorkflowID) {
				bindings = append(bindings, awEventBindingView(db, owner, row))
			}
		}
		out["bindings"] = bindings
	case "event_history":
		sub, err := awEventBinding(db, owner, aid, q.BindingID)
		if err != nil {
			return err
		}
		if q.Before < 0 {
			return errors.New("before 是上一页最后一条的 id")
		}
		const page = 50
		rows, err := db.MCPEventHistory(owner.OwnerID, owner.AccountID, sub.ID, q.Before, page)
		if err != nil {
			return err
		}
		out["binding_id"], out["history"] = sub.ID, rows
		if len(rows) == page {
			out["next_before"] = rows[len(rows)-1].ID
		}
	case "event_preview", "bind_event", "update_binding":
		return s.awEventForm(ctx, db, owner, aid, q, out)
	case "enable_binding", "pause_binding", "archive_binding":
		sub, err := awEventBinding(db, owner, aid, q.BindingID)
		if err != nil {
			return err
		}
		action := strings.TrimSuffix(q.Action, "_binding")
		// Already so: an order repeated after its answer was lost changes nothing.
		if action == "enable" && sub.Enabled || action == "pause" && !sub.Enabled && sub.State == "paused" || action == "archive" && sub.State == "archived" {
			out["binding"], out["unchanged"] = awEventBindingView(db, owner, sub), true
			return nil
		}
		if action == "enable" && sub.State != "draft" {
			action = "resume"
		}
		if q.BindingRevision < 1 {
			return errors.New(q.Action + " 需要 binding_revision（event_bindings 返回的）")
		}
		sub, err = s.controlEventBinding(db, owner, sub.ID, action, q.BindingRevision)
		if err != nil {
			return err
		}
		out["binding"] = awEventBindingView(db, owner, sub)
	case "skip_event":
		sub, err := awEventBinding(db, owner, aid, q.BindingID)
		if err != nil {
			return err
		}
		if q.EventID == "" || strings.TrimSpace(q.Reason) == "" {
			return errors.New("skip_event 需要 event_id（绑定的 blocked_event_id）和一句 reason")
		}
		if sub, err = s.skipEventOccurrence(db, owner, sub.ID, q.EventID, q.Reason, q.BindingRevision); err != nil {
			return err
		}
		out["binding"] = awEventBindingView(db, owner, sub)
	default:
		return errors.New("未知的事件触发操作")
	}
	return nil
}

// awEventForm previews, creates or updates a binding of this Agent.
func (s *Server) awEventForm(ctx context.Context, db *taskqueue.Store, owner mcpEventOwner, aid string, q agentWorkflowRequest, out map[string]any) error {
	form := eventBindingForm{RequestID: q.RequestID, GrantID: q.SourceID, EventName: q.EventName, AgentID: aid, WorkflowID: q.WorkflowID, VersionID: q.VersionID, Arguments: q.Arguments, Mapping: q.Mapping}
	mode, id := eventBindingCreate, ""
	if q.BindingID != "" {
		sub, err := awEventBinding(db, owner, aid, q.BindingID)
		if err != nil {
			return err
		}
		// A preview of a saved binding takes what it leaves out from it; an
		// update changes only its mapping and version.
		if form.GrantID == "" {
			form.GrantID = sub.GrantID
		}
		if form.EventName == "" {
			form.EventName = sub.EventName
		}
		if form.WorkflowID == "" {
			form.WorkflowID = sub.WorkflowID
		}
		if form.VersionID == "" {
			form.VersionID = sub.VersionID
		}
		if len(form.Arguments) == 0 {
			form.Arguments = sub.Arguments
		}
		if form.Mapping == nil {
			form.Mapping = maps.Clone(sub.Mapping)
		}
		if q.Action == "update_binding" {
			if q.BindingRevision < 1 {
				return errors.New("update_binding 需要 binding_revision（event_bindings 返回的）")
			}
			if form.VersionID == sub.VersionID && maps.Equal(form.Mapping, sub.Mapping) {
				out["binding"], out["unchanged"] = awEventBindingView(db, owner, sub), true
				return nil
			}
			mode, id, form.ExpectedRevision = eventBindingUpdate, sub.ID, q.BindingRevision
		}
	} else if q.Action == "update_binding" {
		return errors.New("update_binding 需要 binding_id（event_bindings 返回的）")
	}
	switch q.Action {
	case "event_preview":
		if q.Sample == nil || len(q.Sample.Data) == 0 {
			return errors.New("event_preview 需要 sample：{event_id?, name?, timestamp?, data}，data 是事件的 data 对象")
		}
		eventID := "preview"
		if q.Sample.EventID != nil {
			eventID = *q.Sample.EventID
		}
		name := q.Sample.Name
		if name == "" {
			name = form.EventName
		}
		form.Sample, mode = &eventSampleForm{ID: &eventID, Name: name, Timestamp: q.Sample.Timestamp, Data: q.Sample.Data}, eventBindingPreview
	case "bind_event":
		if q.RequestID == "" {
			return errors.New("bind_event 需要 request_id")
		}
	}
	if form.GrantID == "" || form.EventName == "" || form.WorkflowID == "" {
		return errors.New(q.Action + " 需要 source_id、event_name 和 workflow_id")
	}
	if form.VersionID == "" {
		return errors.New(q.Action + " 需要 version_id：工作流现在启用的版本（get 返回的 enabled_version）")
	}
	saved, err := s.saveEventBindingForm(ctx, db, owner, form, id, mode)
	if err != nil {
		return err
	}
	switch value := saved.(type) {
	case map[string]any:
		maps.Copy(out, value)
	case taskqueue.MCPEventSubscription:
		out["binding"] = awEventBindingView(db, owner, value)
		if !value.Enabled && value.State == "draft" {
			out["next"] = "Saved as a draft that does not listen yet: enable_binding starts it once the user wants it to."
		}
	}
	return nil
}

// awEventBinding reads a binding of this Agent's workflows. Another Agent's is
// not there.
func awEventBinding(db *taskqueue.Store, owner mcpEventOwner, aid, id string) (taskqueue.MCPEventSubscription, error) {
	if id == "" {
		return taskqueue.MCPEventSubscription{}, errors.New("需要 binding_id（event_bindings 返回的）")
	}
	sub, err := db.MCPEventSubscription(owner.OwnerID, owner.AccountID, id)
	if err == nil && sub.AgentID != aid {
		err = taskqueue.ErrNotFound
	}
	return sub, err
}

// awEventBindingView is a binding as the model reads it: without the account's
// keys, and with the workflow's enabled version where the binding still
// listens to an older one.
func awEventBindingView(db *taskqueue.Store, owner mcpEventOwner, sub taskqueue.MCPEventSubscription) map[string]any {
	arguments := sub.Arguments
	if len(arguments) == 0 {
		arguments = json.RawMessage("{}")
	}
	mapping := sub.Mapping
	if mapping == nil {
		mapping = map[string]string{}
	}
	view := map[string]any{"binding_id": sub.ID, "source_id": sub.GrantID, "event_name": sub.EventName, "arguments": arguments, "workflow_id": sub.WorkflowID, "version_id": sub.VersionID,
		"mapping": mapping, "enabled": sub.Enabled, "state": sub.State, "binding_revision": sub.Revision, "updated_at": sub.UpdatedAt}
	if sub.LastReason != "" {
		view["reason"] = sub.LastReason
	}
	if sub.BlockedEventID != nil {
		view["blocked_event_id"] = *sub.BlockedEventID
	}
	if sub.State != "archived" {
		if d, err := db.AWGet(owner.OwnerID, sub.AgentID, sub.WorkflowID); err == nil && d.EnabledVersion != sub.VersionID {
			view["workflow_enabled_version"] = d.EnabledVersion
		}
	}
	return view
}

// awEventError says what a refusal means and what to do about it. The panel
// shows stable categories only; a conversation's model needs the way out.
func awEventError(action string, err error) error {
	var field *eventFieldError
	var problem eventAPIProblem
	// A new binding has no revision to be stale: its conflict is a request_id
	// already used for another binding, or a source no longer granted.
	if action == "bind_event" && (errors.Is(err, taskqueue.ErrConflict) || errors.As(err, &problem) && problem.code == "conflict") {
		return fmt.Errorf("%w: 这个 request_id 已经用在内容不同的另一个绑定上，或者来源的授权已被撤销。新的绑定换一个没用过的 request_id；只有重发同一件事才用原来的", taskqueue.ErrConflict)
	}
	switch {
	case errors.As(err, &field):
		return fmt.Errorf("mapping 有误：%s。mapping 的键是工作流已声明的输入名，值是 /data/… 或 /eventId、/name、/timestamp 这样的 JSON Pointer；必填输入要有映射", field.Error())
	case errors.As(err, &problem):
		switch problem.code {
		case "arguments":
			return errors.New("arguments 不符合这个事件类型的参数要求：先用 event_types 读它的 arguments_schema")
		case "payload":
			return errors.New("sample 不符合这个事件类型的 payload_schema，或 sample.name 和 event_name 不一致")
		case "mapping":
			return errors.New("mapping 有误：键是工作流已声明的输入名，值是 /data/… 这样的 JSON Pointer")
		case "version":
			return fmt.Errorf("%w: version_id 必须是这个工作流现在启用的版本，并且启用版本的开始方式是数据流（dataflow）。用 get 读 enabled_version；草稿改过要先启用", taskqueue.ErrConflict)
		case "unavailable":
			return errors.New("事件来源、事件类型或绑定现在用不了：来源可能被停用或撤销了授权，或者这个事件类型不能推送（bindable=false）。用 event_sources、event_types 重新看")
		case "forbidden":
			return awDenied("事件来源拒绝了这个账号的身份：请管理员检查这个来源给这个账号的凭据")
		case "conflict":
			return fmt.Errorf("%w: 绑定已经变了（binding_revision 不对），或者要改的不只是映射和版本。先用 event_bindings 读最新的；改来源、事件、参数或目标流程要新建绑定，再归档旧的", taskqueue.ErrConflict)
		case "network":
			return errors.New("事件来源暂时连不上，稍后再试")
		}
	case errors.Is(err, taskqueue.ErrNotFound), errors.Is(err, ErrNotFound):
		return fmt.Errorf("%w: 没找到：source_id、binding_id、workflow_id 要用 event_sources、event_bindings、list 返回的，并且只能是这个 Agent 的工作流", taskqueue.ErrNotFound)
	case errors.Is(err, taskqueue.ErrConflict):
		return fmt.Errorf("%w: 绑定已经变了（binding_revision 不对），或这样改不行。先用 event_bindings 读最新的再决定", taskqueue.ErrConflict)
	}
	return err
}
