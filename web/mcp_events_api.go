package web

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/yosukeno/pogo/mcpclient"
	"github.com/yosukeno/pogo/taskqueue"
)

const eventAccountPath = "/api/me/mcp-events"
const eventAdminPath = "/api/mcp/events"

type eventHandler func(*http.Request, *taskqueue.Store, mcpEventOwner) (any, error)

// Return only stable categories and a known workflow input name. Validation
// errors can contain user-entered JSON, upstream messages and local paths.
type eventAPIProblem struct {
	status int
	code   string
}

func (p eventAPIProblem) Error() string { return p.code }

var eventAPIMessage = map[string]string{
	"arguments":   "Invalid event subscription arguments",
	"payload":     "Invalid sample event payload",
	"mapping":     "Invalid workflow input mapping",
	"version":     "Published workflow version unavailable or changed",
	"rebind":      "The binding names an earlier workflow version than the enabled one",
	"unavailable": "Event source, binding or target unavailable",
	"forbidden":   "Event access denied",
	"conflict":    "Event configuration changed or conflicting",
	"invalid":     "Invalid event request",
	"network":     "Event service temporarily unavailable",
}

func writeEventAPIError(w http.ResponseWriter, err error) {
	problem := eventAPIProblem{http.StatusBadRequest, "invalid"}
	field := ""
	var specific eventAPIProblem
	var input *eventFieldError
	switch {
	case errors.As(err, &specific):
		problem = specific
	case errors.As(err, &input):
		problem.code, field = "mapping", input.key
	case errors.Is(err, taskqueue.ErrNotFound), errors.Is(err, ErrNotFound):
		problem = eventAPIProblem{http.StatusNotFound, "unavailable"}
	case errors.Is(err, taskqueue.ErrConflict):
		problem = eventAPIProblem{http.StatusConflict, "conflict"}
	case errors.Is(err, errEventSource):
		problem.code = "unavailable"
	}
	response := map[string]string{"error": eventAPIMessage[problem.code], "code": "mcp_event_" + problem.code}
	if field != "" {
		response["field"] = field
	}
	writeJSON(w, problem.status, response)
}

func eventTargetProblem(err error) error {
	if errors.Is(err, taskqueue.ErrConflict) {
		return eventAPIProblem{http.StatusConflict, "version"}
	}
	return err
}

func (s *Server) registerMCPEventRoutes(mux *http.ServeMux) {
	account := func(handler eventHandler) http.HandlerFunc {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			owner, err := s.eventOwner(r)
			if err != nil {
				writeEventAPIError(w, eventAPIProblem{http.StatusForbidden, "forbidden"})
				return
			}
			db, err := s.mgr.taskRuns.database(true)
			if err != nil {
				writeEventAPIError(w, eventAPIProblem{http.StatusServiceUnavailable, "network"})
				return
			}
			value, err := handler(r, db, owner)
			if err != nil {
				writeEventAPIError(w, err)
				return
			}
			writeJSON(w, http.StatusOK, value)
		})
	}
	admin := func(handler eventHandler) http.HandlerFunc {
		next := account(handler)
		return func(w http.ResponseWriter, r *http.Request) {
			if !s.adminRequest(r) {
				writeEventAPIError(w, eventAPIProblem{http.StatusForbidden, "forbidden"})
				return
			}
			next(w, r)
		}
	}
	mux.HandleFunc("GET "+eventAdminPath+"/settings", admin(s.eventAdminSettings))
	mux.HandleFunc("PUT "+eventAdminPath+"/settings", admin(s.eventAdminSettings))
	mux.HandleFunc("POST "+eventAdminPath+"/grants", admin(s.eventAdminGrant))
	mux.HandleFunc("PUT "+eventAdminPath+"/grants/{id}/replay", admin(s.eventRecordEvidence))
	mux.HandleFunc("DELETE "+eventAdminPath+"/grants/{id}", admin(s.eventAdminGrant))
	mux.HandleFunc("GET "+eventAccountPath+"/sources", account(s.eventSources))
	mux.HandleFunc("GET "+eventAccountPath+"/sources/{id}/types", account(s.eventTypes))
	mux.HandleFunc("GET "+eventAccountPath+"/target", account(s.eventTargetInfo))
	mux.HandleFunc("GET "+eventAccountPath+"/subscriptions", account(s.eventSubscriptions))
	mux.HandleFunc("POST "+eventAccountPath+"/subscriptions", account(s.eventSaveBinding))
	mux.HandleFunc("PUT "+eventAccountPath+"/subscriptions/{id}", account(s.eventSaveBinding))
	mux.HandleFunc("POST "+eventAccountPath+"/preview", account(s.eventSaveBinding))
	mux.HandleFunc("POST "+eventAccountPath+"/subscriptions/{id}/enable", account(s.eventControlBinding("enable")))
	mux.HandleFunc("POST "+eventAccountPath+"/subscriptions/{id}/resume", account(s.eventControlBinding("resume")))
	mux.HandleFunc("POST "+eventAccountPath+"/subscriptions/{id}/pause", account(s.eventControlBinding("pause")))
	mux.HandleFunc("POST "+eventAccountPath+"/subscriptions/{id}/archive", account(s.eventControlBinding("archive")))
	mux.HandleFunc("POST "+eventAccountPath+"/subscriptions/{id}/skip", account(s.eventSkipBinding))
	mux.HandleFunc("GET "+eventAccountPath+"/subscriptions/{id}/history", account(s.eventHistory))
}

func readEventBody(r *http.Request, v any) error {
	b, err := io.ReadAll(io.LimitReader(r.Body, (1<<20)+1))
	if err != nil {
		return err
	}
	if len(b) > 1<<20 {
		return errors.New("request exceeds 1 MiB")
	}
	return awDecode(b, v)
}

func eventGrantView(g taskqueue.MCPEventGrant) map[string]any {
	return map[string]any{"id": g.ID, "source_name": g.SourceName, "identity_mode": g.IdentityMode, "revoked": g.Revoked, "source_disabled": g.SourceDisabled, "username": g.Label}
}

func eventGrantList(db *taskqueue.Store, grants []taskqueue.MCPEventGrant) ([]map[string]any, error) {
	items := make([]map[string]any, 0, len(grants))
	for _, g := range grants {
		if g.Revoked {
			continue
		}
		evidence, err := db.MCPReplayEvidence(g.ID)
		if err != nil {
			return nil, err
		}
		view := eventGrantView(g)
		view["replay"] = evidence
		items = append(items, view)
	}
	return items, nil
}

func (s *Server) eventAdminSettings(r *http.Request, db *taskqueue.Store, owner mcpEventOwner) (any, error) {
	if r.Method == http.MethodPut {
		var q struct {
			Enabled *bool `json:"enabled"`
		}
		if err := readEventBody(r, &q); err != nil {
			return nil, err
		}
		if q.Enabled == nil {
			return nil, errors.New("enabled is required")
		}
		if _, err := db.MCPSetEventEnabled(*q.Enabled, eventOperator(owner)); err != nil {
			return nil, err
		}
		if !*q.Enabled {
			s.events.cancelCatalogs("", "")
		}
		s.events.wake()
	}
	settings, err := db.MCPEventSettings()
	if err != nil {
		return nil, err
	}
	grants, err := db.MCPEventGrants("", "")
	if err != nil {
		return nil, err
	}
	items, err := eventGrantList(db, grants)
	if err != nil {
		return nil, err
	}
	history, err := db.MCPEventAdminHistory()
	if err != nil {
		return nil, err
	}
	counts, err := db.MCPEventSourceImpacts()
	if err != nil {
		return nil, err
	}
	return map[string]any{"enabled": settings.Enabled, "grants": items, "multi_account": s.auth.Enabled(), "history": history, "source_bindings": counts}, nil
}

func (s *Server) eventRecordEvidence(r *http.Request, db *taskqueue.Store, owner mcpEventOwner) (any, error) {
	var q struct {
		Retention string `json:"retention"`
	}
	if err := readEventBody(r, &q); err != nil {
		return nil, err
	}
	if err := db.MCPRecordReplayEvidence(r.PathValue("id"), q.Retention, eventOperator(owner)); err != nil {
		return nil, err
	}
	return map[string]bool{"ok": true}, nil
}
func eventOperator(owner mcpEventOwner) string {
	if owner.Username != "" {
		return owner.Username
	}
	return owner.OwnerID
}

func (s *Server) eventAdminGrant(r *http.Request, db *taskqueue.Store, owner mcpEventOwner) (any, error) {
	if r.Method == http.MethodDelete {
		if err := db.MCPRevokeEventGrant(r.PathValue("id"), eventOperator(owner)); err != nil {
			return nil, err
		}
		s.events.cancelCatalogs(r.PathValue("id"), "")
		s.events.wake()
		return map[string]bool{"ok": true}, nil
	}
	var q struct {
		Username string `json:"username"`
		Source   string `json:"source_name"`
		Mode     string `json:"identity_mode"`
	}
	if err := readEventBody(r, &q); err != nil {
		return nil, err
	}
	g, err := s.newMCPEventGrant(q.Username, q.Source, q.Mode)
	if err != nil {
		return nil, err
	}
	g.Label = q.Username
	g, err = db.MCPCreateEventGrant(g, eventOperator(owner))
	if err != nil {
		return nil, err
	}
	s.events.wake()
	return eventGrantView(g), nil
}

func (s *Server) eventSources(_ *http.Request, db *taskqueue.Store, owner mcpEventOwner) (any, error) {
	enabled, items, err := eventSourceList(db, owner)
	if err != nil {
		return nil, err
	}
	return map[string]any{"enabled": enabled, "sources": items}, nil
}

// eventSourceList is what an account may bind: whether events are on at all,
// and the sources an administrator granted it. The panel and the workflow
// tools read the same list.
func eventSourceList(db *taskqueue.Store, owner mcpEventOwner) (bool, []map[string]any, error) {
	settings, err := db.MCPEventSettings()
	if err != nil {
		return false, nil, err
	}
	grants, err := db.MCPEventGrants(owner.OwnerID, owner.AccountID)
	if err != nil {
		return false, nil, err
	}
	items, err := eventGrantList(db, grants)
	if err != nil {
		return false, nil, err
	}
	return settings.Enabled, items, nil
}

func (s *Server) ownedEventTypes(ctx context.Context, db *taskqueue.Store, owner mcpEventOwner, id string) ([]mcpclient.EventDescriptor, error) {
	g, err := db.MCPEventGrant(id)
	if err != nil {
		return nil, err
	}
	if g.Revoked || g.OwnerID != owner.OwnerID || g.AccountID != owner.AccountID {
		return nil, taskqueue.ErrNotFound
	}
	settings, err := db.MCPEventSettings()
	if err != nil {
		return nil, err
	}
	if !settings.Enabled || g.SourceDisabled {
		return nil, eventAPIProblem{http.StatusConflict, "unavailable"}
	}
	types, err := s.events.catalog(ctx, g)
	if err != nil {
		if errors.Is(err, mcpclient.ErrEventsUnsupported) {
			return nil, eventAPIProblem{http.StatusConflict, "unavailable"}
		}
		if errors.Is(err, errEventSource) {
			return nil, eventAPIProblem{http.StatusConflict, "unavailable"}
		}
		var upstream *mcpclient.EventHTTPError
		var rpc *mcpclient.EventRPCError
		if errors.As(err, &upstream) && (upstream.StatusCode == http.StatusUnauthorized || upstream.StatusCode == http.StatusForbidden) || errors.As(err, &rpc) && rpc.Code == -32024 {
			return nil, eventAPIProblem{http.StatusBadGateway, "forbidden"}
		}
		return nil, eventAPIProblem{http.StatusBadGateway, "network"}
	}
	return types, nil
}
func (s *Server) eventTypes(r *http.Request, db *taskqueue.Store, owner mcpEventOwner) (any, error) {
	types, err := s.ownedEventTypes(r.Context(), db, owner, r.PathValue("id"))
	if err != nil {
		return nil, err
	}
	return map[string]any{"types": types}, nil
}
func (s *Server) eventTargetInfo(r *http.Request, _ *taskqueue.Store, owner mcpEventOwner) (any, error) {
	q := r.URL.Query()
	_, d, err := s.eventPublishedTarget(owner, q.Get("agent_id"), q.Get("workflow_id"), "")
	if err != nil {
		return nil, eventTargetProblem(err)
	}
	return map[string]any{"version_id": d.DefinitionHash, "start_mode": d.EffectiveStartMode(), "inputs": d.Inputs, "tool_approval_mode": d.ToolApprovalMode}, nil
}
func (s *Server) eventSubscriptions(r *http.Request, db *taskqueue.Store, owner mcpEventOwner) (any, error) {
	q := r.URL.Query()
	rows, err := db.MCPEventSubscriptions(owner.OwnerID, owner.AccountID)
	if err != nil {
		return nil, err
	}
	// Keep the original numeric literals available to the browser's JSON editor.
	type bindingView struct {
		taskqueue.MCPEventSubscription
		ArgumentsText string `json:"arguments_text"`
	}
	out := make([]bindingView, 0, len(rows))
	for _, row := range rows {
		if (q.Get("agent_id") == "" || q.Get("agent_id") == row.AgentID) && (q.Get("workflow_id") == "" || q.Get("workflow_id") == row.WorkflowID) {
			out = append(out, bindingView{row, string(row.Arguments)})
		}
	}
	return map[string]any{"subscriptions": out}, nil
}

type eventBindingForm struct {
	RequestID        string            `json:"request_id"`
	ExpectedRevision int64             `json:"expected_revision"`
	GrantID          string            `json:"grant_id"`
	EventName        string            `json:"event_name"`
	AgentID          string            `json:"agent_id"`
	WorkflowID       string            `json:"workflow_id"`
	VersionID        string            `json:"version_id"`
	Arguments        json.RawMessage   `json:"arguments"`
	ArgumentsText    *string           `json:"arguments_text"`
	Mapping          map[string]string `json:"mapping"`
	Sample           *eventSampleForm  `json:"sample"`
}

// eventSampleForm is a sample event a binding's mapping is tried on.
type eventSampleForm struct {
	ID        *string         `json:"eventId"`
	Name      string          `json:"name"`
	Timestamp string          `json:"timestamp"`
	Data      json.RawMessage `json:"data"`
	DataText  *string         `json:"data_text"`
}

// JSON editors submit their text verbatim so large numeric identifiers survive
// the browser. API clients can pass the equivalent native JSON object.
func eventFormJSON(raw json.RawMessage, editor *string) (json.RawMessage, error) {
	if editor == nil {
		return raw, nil
	}
	if len(raw) != 0 || !json.Valid([]byte(*editor)) {
		return nil, errors.New("provide one valid JSON value")
	}
	return json.RawMessage(*editor), nil
}

func (s *Server) eventSaveBinding(r *http.Request, db *taskqueue.Store, owner mcpEventOwner) (any, error) {
	var q eventBindingForm
	if err := readEventBody(r, &q); err != nil {
		return nil, err
	}
	mode := eventBindingCreate
	if r.URL.Path == eventAccountPath+"/preview" {
		mode = eventBindingPreview
	} else if r.Method == http.MethodPut {
		mode = eventBindingUpdate
	}
	return s.saveEventBindingForm(r.Context(), db, owner, q, r.PathValue("id"), mode)
}

// What a binding form is used for: saved as a new binding, saved over one, or
// only mapped onto a sample event.
type eventBindingMode int

const (
	eventBindingCreate eventBindingMode = iota
	eventBindingUpdate
	eventBindingPreview
)

// saveEventBindingForm checks a binding against the source's event catalog and
// the workflow's enabled version, and saves it or maps a sample with it. The
// panel and the workflow tools share it, so both refuse the same forms.
func (s *Server) saveEventBindingForm(ctx context.Context, db *taskqueue.Store, owner mcpEventOwner, q eventBindingForm, id string, mode eventBindingMode) (any, error) {
	if q.VersionID == "" {
		return nil, eventAPIProblem{http.StatusBadRequest, "version"}
	}
	_, d, err := s.eventTarget(owner, q.AgentID, q.WorkflowID, q.VersionID)
	if err != nil {
		return nil, eventTargetProblem(err)
	}
	types, err := s.ownedEventTypes(ctx, db, owner, q.GrantID)
	if err != nil {
		return nil, err
	}
	var desc *mcpclient.EventDescriptor
	for i := range types {
		if types[i].Name == q.EventName {
			desc = &types[i]
			break
		}
	}
	if desc == nil {
		return nil, eventAPIProblem{http.StatusBadRequest, "unavailable"}
	}
	if !slices.Contains(desc.Delivery, "push") {
		return nil, eventAPIProblem{http.StatusBadRequest, "unavailable"}
	}
	rawArgs, err := eventFormJSON(q.Arguments, q.ArgumentsText)
	if err != nil {
		return nil, eventAPIProblem{http.StatusBadRequest, "arguments"}
	}
	args, err := eventArguments(rawArgs)
	if err != nil {
		return nil, eventAPIProblem{http.StatusBadRequest, "arguments"}
	}
	if err = desc.ValidateArguments(args); err != nil {
		return nil, eventAPIProblem{http.StatusBadRequest, "arguments"}
	}
	if err = validateMCPEventMapping(d, q.Mapping); err != nil {
		return nil, err
	}
	if err = checkEventMappingSchema(d, q.Mapping, desc.PayloadSchema); err != nil {
		return nil, err
	}
	if mode == eventBindingPreview {
		if q.Sample == nil || q.Sample.Name != q.EventName || q.Sample.ID == nil {
			return nil, eventAPIProblem{http.StatusBadRequest, "payload"}
		}
		data, err := eventFormJSON(q.Sample.Data, q.Sample.DataText)
		if err != nil {
			return nil, eventAPIProblem{http.StatusBadRequest, "payload"}
		}
		if err = desc.ValidatePayload(data); err != nil {
			return nil, eventAPIProblem{http.StatusBadRequest, "payload"}
		}
		inputs, err := mapMCPEventInputs(d, q.Mapping, mcpclient.EventFrame{EventID: *q.Sample.ID, Name: q.Sample.Name, Timestamp: q.Sample.Timestamp, Data: data})
		if err != nil {
			return nil, err
		}
		return map[string]any{"inputs": inputs}, nil
	}
	if q.Sample != nil {
		return nil, eventAPIProblem{http.StatusBadRequest, "payload"}
	}
	raw, err := json.Marshal(args)
	if err != nil {
		return nil, err
	}
	sub := taskqueue.MCPEventSubscription{ID: id, OwnerID: owner.OwnerID, AccountID: owner.AccountID, GrantID: q.GrantID, EventName: q.EventName, AgentID: q.AgentID, WorkflowID: q.WorkflowID, VersionID: q.VersionID, Arguments: raw, Mapping: q.Mapping}
	if mode == eventBindingUpdate {
		sub, err = db.MCPUpdateSubscription(sub, q.ExpectedRevision)
	} else {
		sub, err = db.MCPCreateSubscription(sub, q.RequestID)
	}
	if err == nil {
		s.events.wake()
	}
	return sub, err
}

func (s *Server) eventControlBinding(action string) eventHandler {
	return func(r *http.Request, db *taskqueue.Store, owner mcpEventOwner) (any, error) {
		var q struct {
			Revision int64 `json:"expected_revision"`
		}
		if err := readEventBody(r, &q); err != nil {
			return nil, err
		}
		return s.controlEventBinding(db, owner, r.PathValue("id"), action, q.Revision)
	}
}

// controlEventBinding enables, resumes, pauses or archives a binding. One that
// is to listen again needs its workflow's version to be the enabled one still.
func (s *Server) controlEventBinding(db *taskqueue.Store, owner mcpEventOwner, id, action string, revision int64) (taskqueue.MCPEventSubscription, error) {
	if action == "enable" || action == "resume" {
		sub, err := db.MCPEventSubscription(owner.OwnerID, owner.AccountID, id)
		if err != nil {
			return sub, err
		}
		if _, _, err = s.eventTarget(owner, sub.AgentID, sub.WorkflowID, sub.VersionID); err != nil {
			// Saved with an earlier version, while the enabled one can take
			// bindings: the account is to rebind it, not to enable a version
			// that already is. (Enabling a version pauses only bindings that
			// listen; one that was stopped keeps its state and its version.)
			if errors.Is(err, errEventVersionMoved) {
				if _, _, current := s.eventTarget(owner, sub.AgentID, sub.WorkflowID, ""); current == nil {
					return sub, eventAPIProblem{http.StatusConflict, "rebind"}
				}
			}
			return sub, eventTargetProblem(err)
		}
	}
	sub, err := db.MCPControlSubscription(owner.OwnerID, owner.AccountID, id, action, revision)
	if err == nil {
		s.events.wake()
	}
	return sub, err
}

func (s *Server) eventSkipBinding(r *http.Request, db *taskqueue.Store, owner mcpEventOwner) (any, error) {
	var q struct {
		Revision int64   `json:"expected_revision"`
		EventID  *string `json:"event_id"`
		Reason   string  `json:"reason"`
	}
	if err := readEventBody(r, &q); err != nil {
		return nil, err
	}
	if q.EventID == nil {
		return nil, errEventSkipForm
	}
	return s.skipEventOccurrence(db, owner, r.PathValue("id"), *q.EventID, q.Reason, q.Revision)
}

var errEventSkipForm = errors.New("expected_revision, event_id and a reason of up to 512 bytes are required")

// skipEventOccurrence lets a binding that is stuck on one event go on past it.
// The event is recorded as skipped, with who skipped it and why.
func (s *Server) skipEventOccurrence(db *taskqueue.Store, owner mcpEventOwner, id, eventID, reason string, revision int64) (taskqueue.MCPEventSubscription, error) {
	if revision <= 0 || strings.TrimSpace(reason) == "" || len(reason) > 512 {
		return taskqueue.MCPEventSubscription{}, errEventSkipForm
	}
	sub, err := db.MCPEventSubscription(owner.OwnerID, owner.AccountID, id)
	if err != nil {
		return sub, err
	}
	if _, _, err = s.eventTarget(owner, sub.AgentID, sub.WorkflowID, sub.VersionID); err != nil {
		return sub, eventTargetProblem(err)
	}
	sub, err = db.MCPSkipEvent(owner.OwnerID, owner.AccountID, sub.ID, eventID, reason, eventOperator(owner), revision)
	if err == nil {
		s.events.wake()
	}
	return sub, err
}

func (s *Server) eventHistory(r *http.Request, db *taskqueue.Store, owner mcpEventOwner) (any, error) {
	q := r.URL.Query()
	var before int64
	if v := q.Get("before"); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n <= 0 {
			return nil, errors.New("invalid history cursor")
		}
		before = n
	}
	rows, err := db.MCPEventHistory(owner.OwnerID, owner.AccountID, r.PathValue("id"), before, 50)
	if err != nil {
		return nil, err
	}
	return map[string]any{"history": rows}, nil
}
