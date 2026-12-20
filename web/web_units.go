package web

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/yosukeno/pogo/identity"
	"github.com/yosukeno/pogo/webservice"
	"github.com/yosukeno/pogo/webunit"
)

// Service units: an account's standing Web services (package webunit,
// docs/design/web-services.md 4.4). Every route acts for the account that is
// signed in and answers as if nobody else's units existed. None of them is an
// Agent's: the web_service tool has no way here.

func (s *Server) webUnitRoutes() {
	const prefix = "/api/web-units"
	s.mux.HandleFunc("GET "+prefix, s.handleWebUnits)
	s.mux.HandleFunc("POST "+prefix, s.handleCreateWebUnit)
	s.mux.HandleFunc("POST "+prefix+"/import", s.handleCheckWebUnit)
	s.mux.HandleFunc("POST "+prefix+"/import/{token}/confirm", s.handleConfirmWebUnit)
	s.mux.HandleFunc("DELETE "+prefix+"/import/{token}", s.handleDiscardWebUnit)
	s.mux.HandleFunc("GET "+prefix+"/notices", s.handleWebUnitNotices)
	s.mux.HandleFunc("GET "+prefix+"/{id}", s.handleWebUnit)
	s.mux.HandleFunc("PATCH "+prefix+"/{id}", s.handleMoveWebUnit)
	s.mux.HandleFunc("DELETE "+prefix+"/{id}", s.handleDeleteWebUnit)
	s.mux.HandleFunc("GET "+prefix+"/{id}/export", s.handleExportWebUnit)
	for _, action := range []string{"start", "stop", "restart", "open"} {
		s.mux.HandleFunc("POST "+prefix+"/{id}/"+action, s.handleWebUnitAction)
	}
	s.mux.HandleFunc("GET "+prefix+"/{id}/config", s.handleWebUnitConfig)
	s.mux.HandleFunc("PATCH "+prefix+"/{id}/config", s.handleSetWebUnitConfig)
	s.mux.HandleFunc("PUT "+prefix+"/{id}/secrets/{name}", s.handleSetWebUnitSecret)
	s.mux.HandleFunc("DELETE "+prefix+"/{id}/secrets/{name}", s.handleDeleteWebUnitSecret)
	s.mux.HandleFunc("GET "+prefix+"/{id}/versions", s.handleWebUnitVersions)
	s.mux.HandleFunc("POST "+prefix+"/{id}/versions", s.handleEditWebUnit)
	s.mux.HandleFunc("GET "+prefix+"/{id}/versions/{n}", s.handleWebUnitVersion)
	s.mux.HandleFunc("GET "+prefix+"/{id}/versions/{n}/files", s.handleWebUnitFiles)
	s.mux.HandleFunc("GET "+prefix+"/{id}/versions/{n}/diff", s.handleWebUnitDiff)
	s.mux.HandleFunc("POST "+prefix+"/{id}/versions/{n}/copy", s.handleCopyWebUnitVersion)
	s.mux.HandleFunc("POST "+prefix+"/{id}/versions/{n}/activate", s.handleActivateWebUnit)
	s.mux.HandleFunc("GET "+prefix+"/{id}/requests", s.handleWebUnitRequests)
	s.mux.HandleFunc("POST "+prefix+"/{id}/requests/{rid}/accept", s.handleDecideWebUnit)
	s.mux.HandleFunc("POST "+prefix+"/{id}/requests/{rid}/decline", s.handleDecideWebUnit)
	s.mux.HandleFunc("GET "+prefix+"/asks", s.handleWebUnitAsks)
	s.mux.HandleFunc("POST "+prefix+"/asks/{aid}/accept", s.handleDecideWebUnitAsk)
	s.mux.HandleFunc("POST "+prefix+"/asks/{aid}/decline", s.handleDecideWebUnitAsk)
	s.mux.HandleFunc("POST "+prefix+"/asks/{aid}/seen", s.handleDecideWebUnitAsk)
	s.mux.HandleFunc("GET "+prefix+"/{id}/builds", s.handleWebUnitBuilds)
	s.mux.HandleFunc("GET "+prefix+"/{id}/builds/{buildID}", s.handleWebUnitBuilds)
	s.mux.HandleFunc("GET "+prefix+"/{id}/builds/{buildID}/logs", s.handleWebUnitBuilds)
	s.mux.HandleFunc("GET "+prefix+"/{id}/builds/{buildID}/missing", s.handleWebUnitBuilds)
	s.mux.HandleFunc("POST "+prefix+"/{id}/builds/{buildID}/cancel", s.handleWebUnitBuilds)
	s.mux.HandleFunc("GET "+prefix+"/{id}/logs", s.handleWebUnitLogs)
	s.mux.HandleFunc("GET "+prefix+"/{id}/usage", s.handleWebUnitUsage)
	s.mux.HandleFunc("GET "+prefix+"/{id}/usage/history", s.handleWebUnitUsageHistory)
	s.mux.HandleFunc("GET "+prefix+"/{id}/notices", s.handleWebUnitRecent)
	s.mux.HandleFunc("POST "+prefix+"/{id}/notices/{notice}/wake", s.handleWakeWebUnitAgent)
	s.mux.HandleFunc("POST "+prefix+"/{id}/notices/{notice}/dismiss", s.handleDismissWebUnitNotice)
	s.webUnitDataRoutes()
	s.webUnitWorkspaceRoutes()
	s.mux.HandleFunc("POST /api/sessions/{sid}/web-services/{serviceID}/keep", s.handleKeepWebService)
	s.watchWebUnits()
}

// webUnitCaller is whom a request acts for: the account's key as records have
// it, and the name that goes into the version list and the audit trail.
type webUnitCaller struct {
	host  *webunit.Host
	owner string
	name  string
}

func (s *Server) webUnitCaller(w http.ResponseWriter, r *http.Request) (webUnitCaller, bool) {
	w.Header().Set("Cache-Control", "no-store")
	if s.mgr.cfg.WebServices == nil {
		writeWebServiceErr(w, http.StatusServiceUnavailable, webservice.Fail("FEATURE_DISABLED", "Web services are not configured on this deployment"))
		return webUnitCaller{}, false
	}
	var scope *identity.Scope
	if account, ok := s.ownerScope(r); ok {
		scope = &account
	} else if s.multiuser() {
		writeErr(w, http.StatusUnauthorized, errors.New("请先登录"))
		return webUnitCaller{}, false
	}
	host := webunit.Of(s.mgr.cfg.WebServices)
	if host == nil {
		writeWebServiceErr(w, http.StatusServiceUnavailable, webservice.Fail(webunit.CodeUnitsUnavailable, "the service store of this deployment could not be opened; an administrator has to look at it"))
		return webUnitCaller{}, false
	}
	return webUnitCaller{host: host, owner: sessionResultOwnerKey(scope), name: callerName(r)}, true
}

// webUnitAgent checks the Agent something is to be put on: one the caller
// reaches, or their own. Empty is none.
func (s *Server) webUnitAgent(w http.ResponseWriter, r *http.Request, agent string) bool {
	if agent == "" {
		return true
	}
	if _, ok := s.reachableOrOwnAgent(r, agent); !validAgentDirName(agent) || !ok {
		writeErr(w, http.StatusNotFound, errAgentUnreached)
		return false
	}
	return true
}

func webUnitStatus(code string) int {
	switch code {
	case "NOT_FOUND", "PERMISSION_DENIED", webservice.CodeBackupNotFound:
		return http.StatusNotFound
	case webunit.CodePackageTooLarge, "STORAGE_LIMIT_EXCEEDED":
		return http.StatusRequestEntityTooLarge
	case webservice.CodeDataTimeout:
		return http.StatusGatewayTimeout
	case webunit.CodePackageRejected, webservice.CodeBackupInvalid:
		return http.StatusUnprocessableEntity
	case webunit.CodeImportExpired, webunit.CodeVersionRecordOnly:
		return http.StatusGone
	case webunit.CodeDeliveryUnavailable:
		return http.StatusNotImplemented
	case webunit.CodeImportBusy, "RUNNER_CAPACITY":
		return http.StatusTooManyRequests
	case webunit.CodeUnitsUnavailable, webunit.CodeSecretsUnavailable, "FEATURE_DISABLED", "RUNNER_UNAVAILABLE", "GATEWAY_UNAVAILABLE":
		return http.StatusServiceUnavailable
	case webunit.CodeStoreDamaged:
		return http.StatusInternalServerError
	case webunit.CodeInvalidArgument, webunit.CodeInvalidSettings, "INVALID_PROJECT_ROOT", webunit.CodeNotAnUpdate, webunit.CodeUploadInterrupted, webunit.CodeLabelInvalid:
		return http.StatusBadRequest
	}
	return http.StatusConflict
}

func writeWebUnitErr(w http.ResponseWriter, err error) {
	var refused *webservice.Error
	if !errors.As(err, &refused) {
		// Whatever it is, its text is the host's: a path, a statement.
		refused = &webservice.Error{Code: webunit.CodeUnitsUnavailable, Message: "the request could not be completed; try again", Retryable: true}
	}
	writeWebServiceErr(w, webUnitStatus(refused.Code), refused)
}

// webUnitBody reads a JSON object and nothing else.
func webUnitBody(w http.ResponseWriter, r *http.Request, limit int64, into any) bool {
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
	decoder.DisallowUnknownFields()
	err := decoder.Decode(into)
	if errors.Is(err, io.EOF) {
		return true // an empty body is an empty object
	}
	if err == nil && decoder.Decode(new(any)) != io.EOF {
		err = errors.New("expected one JSON object")
	}
	var large *http.MaxBytesError
	switch {
	case errors.As(err, &large):
		writeErr(w, http.StatusRequestEntityTooLarge, errors.New("the request is too large"))
	case err != nil:
		// The decoder's own words can quote what it was given.
		writeErr(w, http.StatusBadRequest, errors.New("invalid request body"))
	}
	return err == nil
}

func webUnitNumber(w http.ResponseWriter, r *http.Request) (int, bool) {
	n, err := strconv.Atoi(r.PathValue("n"))
	if err != nil || n < 1 {
		writeWebServiceErr(w, http.StatusNotFound, webservice.Fail("NOT_FOUND", "version not found"))
		return 0, false
	}
	return n, true
}

func webUnitQuery(w http.ResponseWriter, r *http.Request, name string) (int, bool) {
	value := r.URL.Query().Get(name)
	if value == "" {
		return 0, true
	}
	n, err := strconv.Atoi(value)
	if err != nil || n < 0 {
		writeWebServiceErr(w, http.StatusBadRequest, webservice.Fail(webunit.CodeInvalidArgument, name+" must be a number"))
		return 0, false
	}
	return n, true
}

// ---- units ----

// webUnitView is a unit as its owner sees it. Detached is set when none of the
// Agents they reach shows it: the one it was put on is gone, or is not theirs
// to reach any more. It runs on, and can be put on another.
type webUnitView struct {
	webunit.View
	Detached bool `json:"detached"`
}

func (s *Server) webUnitView(r *http.Request, v webunit.View) webUnitView {
	_, reached := s.reachableOrOwnAgent(r, v.Agent)
	return webUnitView{View: v, Detached: !reached}
}

func (s *Server) handleWebUnits(w http.ResponseWriter, r *http.Request) {
	caller, ok := s.webUnitCaller(w, r)
	if !ok {
		return
	}
	var agent *string
	if r.URL.Query().Has("agent") {
		// The list is the caller's own whatever the Agent: no need to ask
		// whether they still reach it.
		name := r.URL.Query().Get("agent")
		agent = &name
	}
	detached := false
	if value := r.URL.Query().Get("detached"); value != "" {
		var err error
		if detached, err = strconv.ParseBool(value); err != nil {
			writeWebServiceErr(w, http.StatusBadRequest, webservice.Fail(webunit.CodeInvalidArgument, "detached must be 1 or 0"))
			return
		}
	}
	views, err := caller.host.Units(r.Context(), caller.owner, agent)
	if err != nil {
		writeWebUnitErr(w, err)
		return
	}
	units := make([]webUnitView, 0, len(views))
	for _, v := range views {
		if view := s.webUnitView(r, v); view.Detached || !detached {
			units = append(units, view)
		}
	}
	quota, err := caller.host.Quota(r.Context(), caller.owner)
	if err != nil {
		writeWebUnitErr(w, err)
		return
	}
	shared, err := caller.host.SharedUnits(s.webUnitEditContext(r, caller), caller.owner)
	if err != nil {
		writeWebUnitErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"units": units, "shared_units": shared, "quota": quota, "platform": caller.host.Platform()})
}

func (s *Server) handleCreateWebUnit(w http.ResponseWriter, r *http.Request) {
	caller, ok := s.webUnitCaller(w, r)
	if !ok {
		return
	}
	var body struct {
		Name    string `json:"name"`
		Profile string `json:"profile"`
		Version string `json:"version"`
		Agent   string `json:"agent"`
		// Label is what the first version is called (webunit/label.go).
		Label string `json:"label"`
	}
	if !webUnitBody(w, r, 16<<10, &body) || !s.webUnitAgent(w, r, body.Agent) {
		return
	}
	unit, err := caller.host.Create(r.Context(), caller.owner, webunit.New{Agent: body.Agent, Name: body.Name, Profile: body.Profile, Version: body.Version, Label: body.Label, By: caller.name})
	if err != nil {
		writeWebUnitErr(w, err)
		return
	}
	s.writeWebUnit(w, r, caller, http.StatusCreated, unit, nil)
}

// writeWebUnit answers with a unit, and whatever else the request came to.
func (s *Server) writeWebUnit(w http.ResponseWriter, r *http.Request, caller webUnitCaller, status int, unit webunit.Unit, more map[string]any) {
	view, err := caller.host.ViewOf(r.Context(), unit)
	if err != nil {
		writeWebUnitErr(w, err)
		return
	}
	if len(more) == 0 {
		writeJSON(w, status, s.webUnitView(r, view))
		return
	}
	data, _ := json.Marshal(s.webUnitView(r, view))
	answer := map[string]any{}
	_ = json.Unmarshal(data, &answer)
	for name, value := range more {
		answer[name] = value
	}
	writeJSON(w, status, answer)
}

func (s *Server) handleWebUnit(w http.ResponseWriter, r *http.Request) {
	caller, ok := s.webUnitCaller(w, r)
	if !ok {
		return
	}
	view, err := caller.host.View(r.Context(), caller.owner, r.PathValue("id"))
	if err != nil {
		writeWebUnitErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, s.webUnitView(r, view))
}

// handleMoveWebUnit puts a unit on another Agent.
func (s *Server) handleMoveWebUnit(w http.ResponseWriter, r *http.Request) {
	caller, ok := s.webUnitCaller(w, r)
	if !ok {
		return
	}
	var body struct {
		Agent string `json:"agent"`
	}
	if !webUnitBody(w, r, 16<<10, &body) {
		return
	}
	if body.Agent == "" {
		writeWebServiceErr(w, http.StatusBadRequest, webservice.Fail(webunit.CodeInvalidArgument, "agent is missing: the one to put the service on"))
		return
	}
	if !s.webUnitAgent(w, r, body.Agent) {
		return
	}
	unit, err := caller.host.Move(r.Context(), caller.owner, r.PathValue("id"), body.Agent, caller.name)
	if err != nil {
		writeWebUnitErr(w, err)
		return
	}
	s.writeWebUnit(w, r, caller, http.StatusOK, unit, nil)
}

func (s *Server) handleDeleteWebUnit(w http.ResponseWriter, r *http.Request) {
	caller, ok := s.webUnitCaller(w, r)
	if !ok {
		return
	}
	done, err := caller.host.Delete(r.Context(), caller.owner, r.PathValue("id"), caller.name)
	switch {
	case err != nil:
		writeWebUnitErr(w, err)
	case done:
		w.WriteHeader(http.StatusNoContent)
	default:
		writeJSON(w, http.StatusAccepted, map[string]any{"id": r.PathValue("id"), "state": "deleting"})
	}
}

func (s *Server) handleWebUnitAction(w http.ResponseWriter, r *http.Request) {
	caller, ok := s.webUnitCaller(w, r)
	if !ok {
		return
	}
	var none struct{}
	if !webUnitBody(w, r, 16<<10, &none) {
		return
	}
	id := r.PathValue("id")
	var unit webunit.Unit
	var err error
	switch r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:] {
	case "start":
		unit, err = caller.host.Start(r.Context(), caller.owner, id, caller.name)
	case "stop":
		unit, err = caller.host.Stop(r.Context(), caller.owner, id, caller.name)
	case "restart":
		unit, err = caller.host.Restart(r.Context(), caller.owner, id, caller.name)
	case "open":
		grant, err := caller.host.Open(r.Context(), caller.owner, id)
		if err != nil {
			writeWebUnitErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, grant)
		return
	}
	if err != nil {
		writeWebUnitErr(w, err)
		return
	}
	s.writeWebUnit(w, r, caller, http.StatusOK, unit, nil)
}

// ---- packages ----

const (
	// A multipart upload is a little larger than the file in it.
	webUnitFormOverhead = 1 << 20
	// How long a package may take to arrive.
	webUnitUploadTime = 20 * time.Minute
)

// webUnitUpload is the uploaded package as a stream: the first file of a form,
// or the whole body. It never goes through memory.
func webUnitUpload(r *http.Request) (io.Reader, error) {
	kind, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if kind != "multipart/form-data" {
		return r.Body, nil
	}
	form, err := r.MultipartReader()
	if err != nil {
		return nil, err
	}
	for {
		part, err := form.NextPart()
		if err != nil {
			return nil, err
		}
		if part.FileName() != "" || part.FormName() == "file" || part.FormName() == "package" {
			return part, nil
		}
		_ = part.Close()
	}
}

func (s *Server) handleCheckWebUnit(w http.ResponseWriter, r *http.Request) {
	caller, ok := s.webUnitCaller(w, r)
	if !ok {
		return
	}
	agent := r.URL.Query().Get("agent")
	if !s.webUnitAgent(w, r, agent) {
		return
	}
	if limit := caller.host.Limits().PackageBytes; r.ContentLength > limit+webUnitFormOverhead {
		writeWebUnitErr(w, &webservice.Error{Code: webunit.CodePackageTooLarge, Message: "the package is larger than is allowed, nothing was changed", Details: map[string]any{"limit": limit}})
		return
	}
	// The server has no limit of its own on how long a body may take; an upload
	// that stands still would keep its place for ever.
	_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(webUnitUploadTime))
	upload, err := webUnitUpload(r)
	if err != nil {
		writeWebServiceErr(w, http.StatusBadRequest, webservice.Fail(webunit.CodeInvalidArgument, "the form holds no file"))
		return
	}
	imp, err := caller.host.Check(r.Context(), caller.owner, webunit.Upload{Agent: agent, Unit: r.URL.Query().Get("unit"), Content: upload})
	if err != nil {
		writeWebUnitErr(w, err)
		return
	}
	answer, err := webUnitImport(r.Context(), caller.host, imp)
	if err != nil {
		writeWebUnitErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, answer)
}

func webUnitImport(ctx context.Context, host *webunit.Host, imp *webunit.Import) (map[string]any, error) {
	secrets := []string{}
	for _, v := range imp.Manifest.Env {
		if v.Secret {
			secrets = append(secrets, v.Name)
		}
	}
	problem := host.Runnable(imp.Manifest)
	answer := map[string]any{
		"token": imp.Token, "expires_at": imp.ExpiresAt, "mode": imp.Mode, "name": imp.Name, "health": imp.Manifest.Health,
		"manifest": imp.Manifest, "guessed": imp.Guessed, "profile": imp.Manifest.Profile, "profile_version": imp.Manifest.Version,
		"files": imp.Files, "bytes": imp.Bytes, "package_bytes": imp.Packed, "root": imp.Root,
		"skipped": imp.Skipped, "warnings": imp.Warnings, "secrets": secrets, "runnable": problem == nil,
	}
	if problem != nil {
		answer["run_problem"] = problem
	}
	// What the version stored is called unless it is called otherwise: the
	// first of a new service, or the next of the service it updates.
	answer["next_version_label"] = host.NextLabel(webunit.Labels{})
	if imp.Unit != nil {
		labels, err := host.Labels(ctx, *imp.Unit)
		if err != nil {
			return nil, err
		}
		answer["unit"] = map[string]any{"id": imp.Unit.ID, "name": imp.Unit.Name, "current_version": imp.Unit.Current, "latest_version": imp.Unit.Last,
			"current_version_label": labels.Of(imp.Unit.Current), "latest_version_label": labels.Of(imp.Unit.Last), "next_version_label": host.NextLabel(labels)}
		answer["base"], answer["latest"], answer["unchanged"] = imp.Base, imp.Latest, imp.Unchanged
		answer["base_label"], answer["latest_label"] = labels.Of(imp.Base), labels.Of(imp.Latest)
		answer["changes"], answer["behind"], answer["conflicts"] = webUnitChanges(imp.Changes), imp.Behind, imp.Conflicts
	}
	return answer, nil
}

func (s *Server) handleConfirmWebUnit(w http.ResponseWriter, r *http.Request) {
	caller, ok := s.webUnitCaller(w, r)
	if !ok {
		return
	}
	var body struct {
		Mode   string `json:"mode"`
		Name   string `json:"name"`
		Start  bool   `json:"start"`
		Health string `json:"health"`
		// Label is what the version stored is called (webunit/label.go).
		Label string `json:"label"`
	}
	if !webUnitBody(w, r, 16<<10, &body) {
		return
	}
	out, err := caller.host.Confirm(r.Context(), caller.owner, webunit.Confirmation{Token: r.PathValue("token"), Mode: body.Mode, Name: body.Name, Health: body.Health, Label: body.Label, By: caller.name}, body.Start)
	if err != nil {
		writeWebUnitErr(w, err)
		return
	}
	status := http.StatusOK
	if out.New {
		status = http.StatusCreated
	}
	more := map[string]any{"version": out.Version, "version_label": out.Label, "created": out.New, "unchanged": out.Version == 0}
	if out.StartError != nil {
		more["start_error"] = out.StartError
	}
	s.writeWebUnit(w, r, caller, status, out.Unit, more)
}

func (s *Server) handleDiscardWebUnit(w http.ResponseWriter, r *http.Request) {
	caller, ok := s.webUnitCaller(w, r)
	if !ok {
		return
	}
	if err := caller.host.Discard(caller.owner, r.PathValue("token")); err != nil {
		writeWebUnitErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleExportWebUnit(w http.ResponseWriter, r *http.Request) {
	caller, ok := s.webUnitCaller(w, r)
	if !ok {
		return
	}
	number, ok := webUnitQuery(w, r, "version")
	if !ok {
		return
	}
	kind := r.URL.Query().Get("kind")
	if kind == "" {
		kind = webunit.KindSource
	}
	pkg, err := caller.host.Export(r.Context(), caller.owner, r.PathValue("id"), kind, number, caller.name)
	if err != nil {
		writeWebUnitErr(w, err)
		return
	}
	defer pkg.Close()
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Disposition", "attachment; filename=\""+pkg.FileName+"\"; filename*=UTF-8''"+url.PathEscape(pkg.FileName))
	if err = pkg.WriteTo(r.Context(), w); err != nil {
		// Too late for a status: break the connection, so that what arrived is
		// not taken for a package.
		panic(http.ErrAbortHandler)
	}
}

// ---- settings ----

func (s *Server) handleWebUnitConfig(w http.ResponseWriter, r *http.Request) {
	caller, ok := s.webUnitCaller(w, r)
	if !ok {
		return
	}
	view, err := caller.host.Config(r.Context(), caller.owner, r.PathValue("id"))
	if err != nil {
		writeWebUnitErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, webUnitConfigAnswer{view, s.unitEgress(r, caller, r.PathValue("id"))})
}

func (s *Server) handleSetWebUnitConfig(w http.ResponseWriter, r *http.Request) {
	caller, ok := s.webUnitCaller(w, r)
	if !ok {
		return
	}
	var body struct {
		Name      *string             `json:"name"`
		Env       map[string]*string  `json:"env"`
		Resources map[string]*float64 `json:"resources"`
		Restart   *bool               `json:"restart"`
		Swap      *bool               `json:"swap_when_tested"`
		// AgentRestart lets the service's Agent restart it without asking.
		AgentRestart *bool `json:"agent_restart"`
		Wake         *bool `json:"wake_agent"`
		Wakes        *int  `json:"wakes_per_day"`
	}
	if !webUnitBody(w, r, 1<<20, &body) {
		return
	}
	update, err := caller.host.SetConfig(r.Context(), caller.owner, r.PathValue("id"), webunit.ConfigPatch{
		Name: body.Name, Env: body.Env, Resources: body.Resources, Later: body.Restart != nil && !*body.Restart, SwapWhenTested: body.Swap, AgentRestart: body.AgentRestart,
		WakeAgent: body.Wake, WakesPerDay: body.Wakes, By: caller.name,
	})
	if err != nil {
		writeWebUnitErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, webUnitConfigUpdateAnswer{update, s.unitEgress(r, caller, r.PathValue("id"))})
}

// handleSetWebUnitSecret takes a secret's value. It is in the request and
// nowhere else: not in the answer, not in an error, not in a log line.
func (s *Server) handleSetWebUnitSecret(w http.ResponseWriter, r *http.Request) {
	caller, ok := s.webUnitCaller(w, r)
	if !ok {
		return
	}
	var body struct {
		Value string `json:"value"`
	}
	if !webUnitBody(w, r, 1<<20, &body) {
		return
	}
	update, err := caller.host.SetSecret(r.Context(), caller.owner, r.PathValue("id"), r.PathValue("name"), body.Value, caller.name)
	if err != nil {
		writeWebUnitErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, update)
}

func (s *Server) handleDeleteWebUnitSecret(w http.ResponseWriter, r *http.Request) {
	caller, ok := s.webUnitCaller(w, r)
	if !ok {
		return
	}
	update, err := caller.host.DeleteSecret(r.Context(), caller.owner, r.PathValue("id"), r.PathValue("name"), caller.name)
	if err != nil {
		writeWebUnitErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, update)
}

// ---- versions ----

// webUnitVersion is a version as its owner sees it. Beside a number that names
// a version is what that version is called: "label", "base_label". "keeps" says
// what is kept of it (webunit/records.go): of this one, its files.
func webUnitVersion(unit webunit.Unit, v webunit.Version, labels webunit.Labels) map[string]any {
	answer := map[string]any{
		"number": v.Number, "label": v.Label, "base": v.Base, "base_label": labels.Of(v.Base), "source": v.Source, "note": v.Note, "digest": "sha256:" + v.Digest,
		"files": v.Files, "bytes": v.Bytes, "added": v.Added, "modified": v.Modified, "deleted": v.Deleted,
		"created_at": v.CreatedAt, "created_by": v.CreatedBy, "current": unit.Current == v.Number,
		"profile": v.Manifest.Profile, "profile_version": v.Manifest.Version, "builds": len(v.Manifest.Build) > 0,
		"keeps": webunit.KeepsFiles,
	}
	if !v.ReadyAt.IsZero() {
		answer["ready_at"] = v.ReadyAt
	}
	if v.Outcome != nil {
		answer["outcome"] = v.Outcome
		if v.Outcome.Error != nil {
			answer["error"] = v.Outcome.Error
		}
		if v.Outcome.Restored > 0 {
			answer["restored_label"] = labels.Of(v.Outcome.Restored)
		}
	}
	if v.BuildID != "" {
		answer["build_id"] = v.BuildID
	}
	if v.Result != nil {
		answer["result"] = map[string]any{"digest": v.Result.Digest, "entry": v.Result.Entry}
	}
	return answer
}

// webUnitRecord is a version of which only the record is kept, in the words
// of a whole one, as far as it has them; "recorded_at" is since when.
func webUnitRecord(r webunit.Record, labels webunit.Labels) map[string]any {
	answer := map[string]any{
		"number": r.Number, "label": r.Label, "base": r.Base, "base_label": labels.Of(r.Base), "source": r.Source, "note": r.Note, "digest": "sha256:" + r.Digest,
		"files": r.Files, "bytes": r.Bytes, "added": r.Added, "modified": r.Modified, "deleted": r.Deleted,
		"created_at": r.CreatedAt, "created_by": r.CreatedBy, "current": false,
		"profile": r.Profile, "profile_version": r.ProfileVersion, "builds": r.Builds,
		"keeps": webunit.KeepsRecord, "recorded_at": r.RecordedAt,
	}
	if !r.ReadyAt.IsZero() {
		answer["ready_at"] = r.ReadyAt
	}
	if r.Outcome != nil {
		answer["outcome"] = r.Outcome
		if r.Outcome.Error != nil {
			answer["error"] = r.Outcome.Error
		}
		if r.Outcome.Restored > 0 {
			answer["restored_label"] = labels.Of(r.Outcome.Restored)
		}
	}
	return answer
}

// webUnitEntry is one version of a unit's history: whole, a record, or a
// version dropped before records were kept, of which only its label is known.
func webUnitEntry(unit webunit.Unit, e webunit.Entry, labels webunit.Labels) map[string]any {
	switch e.Keeps {
	case webunit.KeepsFiles:
		return webUnitVersion(unit, *e.Version, labels)
	case webunit.KeepsRecord:
		return webUnitRecord(*e.Record, labels)
	}
	return map[string]any{
		"number": e.Number, "label": e.Label, "keeps": webunit.KeepsName, "base": 0, "base_label": "", "source": "", "note": "", "digest": "",
		"files": 0, "bytes": 0, "added": 0, "modified": 0, "deleted": 0, "created_at": "", "created_by": "", "current": false,
		"profile": "", "profile_version": "", "builds": false,
	}
}

func webUnitFile(f webunit.File) map[string]any {
	return map[string]any{"path": f.Path, "size": f.Size, "executable": f.Exec, "text": f.Text, "sha256": f.Hash.String(), "modified_at": f.Time}
}

func webUnitChanges(changes []webunit.Change) []map[string]any {
	rows := make([]map[string]any, 0, len(changes))
	side := func(f *webunit.File) map[string]any {
		if f == nil {
			return nil
		}
		return map[string]any{"size": f.Size, "executable": f.Exec, "text": f.Text, "sha256": f.Hash.String()}
	}
	for _, c := range changes {
		row := map[string]any{"path": c.Path, "status": c.Status}
		if old := side(c.Old); old != nil {
			row["old"] = old
		}
		if now := side(c.New); now != nil {
			row["new"] = now
		}
		rows = append(rows, row)
	}
	return rows
}

func (s *Server) handleWebUnitVersions(w http.ResponseWriter, r *http.Request) {
	caller, ok := s.webUnitCaller(w, r)
	if !ok {
		return
	}
	sourceOwner, err := caller.host.SourceOwner(s.webUnitEditContext(r, caller), caller.owner, r.PathValue("id"))
	if err != nil {
		writeWebUnitErr(w, err)
		return
	}
	unit, history, err := caller.host.History(r.Context(), sourceOwner, r.PathValue("id"))
	if err != nil {
		writeWebUnitErr(w, err)
		return
	}
	labels, err := caller.host.Labels(r.Context(), unit)
	if err != nil {
		writeWebUnitErr(w, err)
		return
	}
	// Every version it was given, newest first; "with_files" of them are whole.
	rows, whole := make([]map[string]any, 0, len(history)), 0
	for _, e := range history {
		rows = append(rows, webUnitEntry(unit, e, labels))
		if e.Keeps == webunit.KeepsFiles {
			whole++
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"versions": rows, "with_files": whole, "total": len(history), "current_version": unit.Current, "latest_version": unit.Last,
		"current_version_label": labels.Of(unit.Current), "latest_version_label": labels.Of(unit.Last), "next_version_label": caller.host.NextLabel(labels)})
}

func (s *Server) handleWebUnitVersion(w http.ResponseWriter, r *http.Request) {
	caller, ok := s.webUnitCaller(w, r)
	if !ok {
		return
	}
	sourceOwner, err := caller.host.SourceOwner(s.webUnitEditContext(r, caller), caller.owner, r.PathValue("id"))
	if err != nil {
		writeWebUnitErr(w, err)
		return
	}
	number, ok := webUnitNumber(w, r)
	if !ok {
		return
	}
	// One that is not whole is said as what is kept of it: no manifest, no changes.
	unit, e, err := caller.host.Entry(r.Context(), sourceOwner, r.PathValue("id"), number)
	if err == nil && e.Keeps != webunit.KeepsFiles {
		labels, err := caller.host.Labels(r.Context(), unit)
		if err != nil {
			writeWebUnitErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, webUnitEntry(unit, e, labels))
		return
	}
	if err != nil {
		writeWebUnitErr(w, err)
		return
	}
	unit, v, err := caller.host.VersionDetail(r.Context(), sourceOwner, r.PathValue("id"), number)
	if err != nil {
		writeWebUnitErr(w, err)
		return
	}
	labels, err := caller.host.Labels(r.Context(), unit)
	if err != nil {
		writeWebUnitErr(w, err)
		return
	}
	answer := webUnitVersion(unit, v.Version, labels)
	answer["manifest"], answer["changes"] = v.Manifest, webUnitChanges(v.Changes)
	// What the version compared with keeps: "record" or "name" where it is not
	// whole, and its files all count as added; nothing where there is none.
	if v.Compared != "" {
		answer["compared_keeps"] = v.Compared
	}
	// What the changes are against: the version it was made from, else the one before it.
	compared := v.Base
	if compared == 0 {
		compared = v.Number - 1
	}
	answer["compared_label"] = labels.Of(compared)
	if problem := caller.host.VersionRunnable(r.Context(), unit, v.Version); problem != nil {
		answer["run_problem"] = problem
	}
	writeJSON(w, http.StatusOK, answer)
}

func (s *Server) handleWebUnitFiles(w http.ResponseWriter, r *http.Request) {
	caller, ok := s.webUnitCaller(w, r)
	if !ok {
		return
	}
	sourceOwner, err := caller.host.SourceOwner(s.webUnitEditContext(r, caller), caller.owner, r.PathValue("id"))
	if err != nil {
		writeWebUnitErr(w, err)
		return
	}
	number, ok := webUnitNumber(w, r)
	if !ok {
		return
	}
	if r.URL.Query().Has("path") {
		file, err := caller.host.File(r.Context(), sourceOwner, r.PathValue("id"), number, r.URL.Query().Get("path"))
		if err != nil {
			writeWebUnitErr(w, err)
			return
		}
		answer := webUnitFile(file.File)
		answer["version"], answer["content"], answer["binary"], answer["too_big"] = number, file.Content, file.Binary, file.TooBig
		answer["version_label"] = file.Label
		writeJSON(w, http.StatusOK, answer)
		return
	}
	v, tree, err := caller.host.Files(r.Context(), sourceOwner, r.PathValue("id"), number)
	if err != nil {
		writeWebUnitErr(w, err)
		return
	}
	rows := make([]map[string]any, 0, len(tree))
	for _, f := range tree {
		rows = append(rows, webUnitFile(f))
	}
	writeJSON(w, http.StatusOK, map[string]any{"version": v.Number, "version_label": v.Label, "digest": "sha256:" + v.Digest, "files": rows})
}

func (s *Server) handleWebUnitDiff(w http.ResponseWriter, r *http.Request) {
	caller, ok := s.webUnitCaller(w, r)
	if !ok {
		return
	}
	sourceOwner, err := caller.host.SourceOwner(s.webUnitEditContext(r, caller), caller.owner, r.PathValue("id"))
	if err != nil {
		writeWebUnitErr(w, err)
		return
	}
	number, ok := webUnitNumber(w, r)
	if !ok {
		return
	}
	base, ok := webUnitQuery(w, r, "base")
	if !ok {
		return
	}
	path := r.URL.Query().Get("path")
	d, err := caller.host.Diff(r.Context(), sourceOwner, r.PathValue("id"), number, base, path)
	if err != nil {
		writeWebUnitErr(w, err)
		return
	}
	answer := map[string]any{"version": d.Version, "version_label": d.VersionLabel, "base": d.Base, "base_label": d.BaseLabel, "changes": webUnitChanges(d.Changes)}
	if path != "" {
		answer["path"], answer["patch"], answer["added"], answer["removed"] = path, d.Patch, d.Added, d.Removed
		answer["binary"], answer["too_big"] = d.Binary, d.TooBig
	}
	writeJSON(w, http.StatusOK, answer)
}

// handleCopyWebUnitVersion stores an earlier version again as the newest one,
// to go on from. Nothing is put into use.
func (s *Server) handleCopyWebUnitVersion(w http.ResponseWriter, r *http.Request) {
	caller, ok := s.webUnitCaller(w, r)
	if !ok {
		return
	}
	number, ok := webUnitNumber(w, r)
	if !ok {
		return
	}
	var body struct {
		Base  int     `json:"base"`
		Note  *string `json:"note"`
		Label string  `json:"label"`
	}
	if !webUnitBody(w, r, 16<<10, &body) {
		return
	}
	unit, v, err := caller.host.Copy(r.Context(), caller.owner, r.PathValue("id"), number, webunit.Copy{Base: body.Base, Note: body.Note, Label: body.Label, By: caller.name})
	if err != nil {
		writeWebUnitErr(w, err)
		return
	}
	labels, err := caller.host.Labels(r.Context(), unit)
	if err != nil {
		writeWebUnitErr(w, err)
		return
	}
	answer := webUnitVersion(unit, v, labels)
	if problem := caller.host.VersionRunnable(r.Context(), unit, v); problem != nil {
		answer["run_problem"] = problem
	}
	writeJSON(w, http.StatusCreated, answer)
}

func (s *Server) handleEditWebUnit(w http.ResponseWriter, r *http.Request) {
	caller, ok := s.webUnitCaller(w, r)
	if !ok {
		return
	}
	var body struct {
		Base  int    `json:"base"`
		Note  string `json:"note"`
		Label string `json:"label"`
		Files []struct {
			Path       string `json:"path"`
			Content    string `json:"content"`
			Encoding   string `json:"encoding"`
			Executable *bool  `json:"executable"`
		} `json:"files"`
		Deleted []string `json:"deleted"`
	}
	// As JSON, or as base64 in it, a file is larger than it is; what counts is
	// what it comes to, which the store checks.
	if !webUnitBody(w, r, 3*webunit.MaxEditBytes, &body) {
		return
	}
	edit := webunit.Edit{Base: body.Base, Note: body.Note, Label: body.Label, Delete: body.Deleted, By: caller.name}
	for _, f := range body.Files {
		content := []byte(f.Content)
		switch f.Encoding {
		case "", "utf-8":
			if !utf8.ValidString(f.Content) {
				writeWebServiceErr(w, http.StatusBadRequest, webservice.Fail(webunit.CodeInvalidArgument, "a file's content is not text"))
				return
			}
		case "base64":
			var err error
			if content, err = base64.StdEncoding.DecodeString(f.Content); err != nil {
				writeWebServiceErr(w, http.StatusBadRequest, webservice.Fail(webunit.CodeInvalidArgument, "a file's content is not base64"))
				return
			}
		default:
			writeWebServiceErr(w, http.StatusBadRequest, webservice.Fail(webunit.CodeInvalidArgument, "encoding must be utf-8 or base64"))
			return
		}
		edit.Put = append(edit.Put, webunit.EditedFile{Path: f.Path, Content: content, Exec: f.Executable})
	}
	v, err := caller.host.Edit(r.Context(), caller.owner, r.PathValue("id"), edit)
	if err != nil {
		writeWebUnitErr(w, err)
		return
	}
	view, err := caller.host.View(r.Context(), caller.owner, r.PathValue("id"))
	if err != nil {
		writeWebUnitErr(w, err)
		return
	}
	labels, err := caller.host.Labels(r.Context(), webunit.Unit{ID: view.ID})
	if err != nil {
		writeWebUnitErr(w, err)
		return
	}
	answer := webUnitVersion(webunit.Unit{Current: view.CurrentVersion}, v, labels)
	if problem := caller.host.Runnable(v.Manifest); problem != nil {
		answer["run_problem"] = problem
	}
	writeJSON(w, http.StatusCreated, answer)
}

func (s *Server) handleActivateWebUnit(w http.ResponseWriter, r *http.Request) {
	caller, ok := s.webUnitCaller(w, r)
	if !ok {
		return
	}
	number, ok := webUnitNumber(w, r)
	if !ok {
		return
	}
	var none struct{}
	if !webUnitBody(w, r, 16<<10, &none) {
		return
	}
	unit, err := caller.host.Activate(r.Context(), caller.owner, r.PathValue("id"), number, caller.name)
	if err != nil {
		writeWebUnitErr(w, err)
		return
	}
	s.writeWebUnit(w, r, caller, http.StatusOK, unit, nil)
}

// ---- requests ----

// webUnitRequest is a request as the owner of the service sees it.
func webUnitRequest(r webunit.Request) map[string]any {
	answer := map[string]any{
		"id": r.ID, "service_version": r.Version, "based_on": r.Base, "current_version": r.Current, "state": r.State, "message": r.Message,
		"service_version_label": r.Label, "based_on_label": r.BaseLabel, "current_version_label": r.CurrentLabel,
		"agent": r.Agent, "session": r.Session, "files": r.Files, "changes": r.Changes,
		"created_at": r.CreatedAt, "created_by": r.CreatedBy,
	}
	if r.Tests != nil {
		answer["tests"] = r.Tests
	}
	if !r.DecidedAt.IsZero() {
		answer["decided_at"], answer["decided_by"] = r.DecidedAt, r.DecidedBy
	}
	if r.Reason != "" {
		answer["reason"] = r.Reason
	}
	if r.BuildID != "" {
		answer["build_id"] = r.BuildID
	}
	if r.Automatic {
		answer["automatic"] = true
	}
	if r.Away {
		answer["away"] = true
	}
	if r.Place != "" {
		answer["place"] = r.Place
	}
	return answer
}

func (s *Server) handleWebUnitRequests(w http.ResponseWriter, r *http.Request) {
	caller, ok := s.webUnitCaller(w, r)
	if !ok {
		return
	}
	requests, err := caller.host.Requests(r.Context(), caller.owner, r.PathValue("id"), r.URL.Query().Get("state"))
	if err != nil {
		writeWebUnitErr(w, err)
		return
	}
	rows := make([]map[string]any, 0, len(requests))
	for _, request := range requests {
		rows = append(rows, webUnitRequest(request))
	}
	// What else its Agent asked for while nobody could be asked (asked.go).
	asks, err := caller.host.KeptAsks(r.Context(), caller.owner, webunit.AskFilter{Unit: r.PathValue("id")})
	if err != nil {
		writeWebUnitErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"requests": rows, "asks": asks, "limit": webunit.RequestsPending})
}

// handleDecideWebUnit decides a request in the panel. The card of the
// conversation it was made in goes with it.
func (s *Server) handleDecideWebUnit(w http.ResponseWriter, r *http.Request) {
	caller, ok := s.webUnitCaller(w, r)
	if !ok {
		return
	}
	var body struct {
		Reason string `json:"reason"`
	}
	if !webUnitBody(w, r, 16<<10, &body) {
		return
	}
	unit, request, err := caller.host.Decide(r.Context(), caller.owner, r.PathValue("id"), r.PathValue("rid"), strings.HasSuffix(r.URL.Path, "/accept"), body.Reason, caller.name)
	if err != nil {
		writeWebUnitErr(w, err)
		return
	}
	s.writeWebUnit(w, r, caller, http.StatusOK, unit, map[string]any{"request": webUnitRequest(request)})
}

// ---- builds ----

// handleWebUnitBuilds answers as the routes of a conversation's builds do
// (handleWebServiceBuilds), with the version a build is about beside it.
func (s *Server) handleWebUnitBuilds(w http.ResponseWriter, r *http.Request) {
	caller, ok := s.webUnitCaller(w, r)
	if !ok {
		return
	}
	id, build := r.PathValue("id"), r.PathValue("buildID")
	var result any
	var err error
	sourceOwner := caller.owner
	if r.Method == http.MethodGet {
		sourceOwner, err = caller.host.SourceOwner(s.webUnitEditContext(r, caller), caller.owner, id)
		if err != nil {
			writeWebUnitErr(w, err)
			return
		}
	}
	switch {
	case build == "":
		var builds []webunit.Build
		if builds, err = caller.host.Builds(r.Context(), sourceOwner, id); err == nil {
			result = map[string]any{"builds": builds}
		}
	case r.Method == http.MethodPost:
		result, err = caller.host.CancelBuild(r.Context(), caller.owner, id, build, caller.name)
	case strings.HasSuffix(r.URL.Path, "/logs"):
		step, stepErr := strconv.Atoi(r.URL.Query().Get("step"))
		if stepErr != nil {
			writeWebServiceErr(w, http.StatusBadRequest, webservice.Fail(webunit.CodeInvalidArgument, "step is the index of a build step"))
			return
		}
		limit, ok := webUnitQuery(w, r, "limit_bytes")
		if !ok {
			return
		}
		result, err = caller.host.BuildLogs(r.Context(), sourceOwner, id, build, step, r.URL.Query().Get("cursor"), limit)
	case strings.HasSuffix(r.URL.Path, "/missing"):
		s.writeWebUnitMissing(w, r, caller.host, sourceOwner, id, build)
		return
	default:
		result, err = caller.host.Build(r.Context(), sourceOwner, id, build)
	}
	if err != nil {
		writeWebUnitBuildErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func writeWebUnitBuildErr(w http.ResponseWriter, err error) {
	var refused *webservice.Error
	if !errors.As(err, &refused) {
		writeWebUnitErr(w, err)
		return
	}
	status := http.StatusBadRequest
	switch refused.Code {
	case "NOT_FOUND", "PERMISSION_DENIED", webservice.CodeBuildNotFound:
		status = http.StatusNotFound
	case webservice.CodeBuildNotCancelled:
		status = http.StatusConflict
	case webunit.CodeUnitsUnavailable, "FEATURE_DISABLED", "RUNNER_UNAVAILABLE":
		status = http.StatusServiceUnavailable
	case webunit.CodeStoreDamaged:
		status = http.StatusInternalServerError
	}
	writeWebServiceErr(w, status, refused)
}

// ---- running ----

func (s *Server) handleWebUnitLogs(w http.ResponseWriter, r *http.Request) {
	caller, ok := s.webUnitCaller(w, r)
	if !ok {
		return
	}
	limit, ok := webUnitQuery(w, r, "limit_bytes")
	if !ok {
		return
	}
	// tail: the last lines of the run, and before: those before that cursor,
	// where the platform reads a log from its end (docs/design/web-services.md §3.11).
	lines, ok := webUnitQuery(w, r, "tail")
	if !ok {
		return
	}
	query := r.URL.Query()
	page, err := caller.host.ReadLogs(r.Context(), caller.owner, r.PathValue("id"), webunit.LogQuery{Start: query.Get("start"), Cursor: query.Get("cursor"), Before: query.Get("before"), Lines: lines, Limit: limit})
	if err != nil {
		writeWebUnitErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, page)
}

func (s *Server) handleWebUnitUsage(w http.ResponseWriter, r *http.Request) {
	caller, ok := s.webUnitCaller(w, r)
	if !ok {
		return
	}
	usage, err := caller.host.Usage(r.Context(), caller.owner, r.PathValue("id"))
	if err != nil {
		writeWebUnitErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, usage)
}

// handleWebUnitUsageHistory is the readings a unit's usage curves are drawn
// from; ?since=<Unix ms> asks only for the newer ones.
func (s *Server) handleWebUnitUsageHistory(w http.ResponseWriter, r *http.Request) {
	caller, ok := s.webUnitCaller(w, r)
	if !ok {
		return
	}
	since, ok := usageSince(w, r)
	if !ok {
		return
	}
	history, err := caller.host.UsageHistory(r.Context(), caller.owner, r.PathValue("id"), since)
	if err != nil {
		writeWebUnitErr(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, history)
}

// usageSince reads ?since=<Unix milliseconds>, 0 when it is not given.
func usageSince(w http.ResponseWriter, r *http.Request) (int64, bool) {
	raw := r.URL.Query().Get("since")
	if raw == "" {
		return 0, true
	}
	since, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || since < 0 {
		writeWebServiceErr(w, http.StatusBadRequest, webservice.Fail("INVALID_ARGUMENT", "since is a time in Unix milliseconds"))
		return 0, false
	}
	return since, true
}

// handleKeepWebService makes a conversation's website a standing service of
// the account the conversation belongs to.
func (s *Server) handleKeepWebService(w http.ResponseWriter, r *http.Request) {
	caller, ok := s.webUnitCaller(w, r)
	if !ok {
		return
	}
	sess, ok := s.session(w, r)
	if !ok {
		return
	}
	if sessionResultOwnerKey(sess.owner) != caller.owner {
		// A group conversation's websites are the group's, and a service is an
		// account's.
		writeWebServiceErr(w, http.StatusConflict, webservice.Fail("ROOM_SERVICE", "a website of a group conversation cannot be kept by one of its members"))
		return
	}
	if s.mgr.webServiceBackend(sess) == nil {
		writeWebServiceErr(w, http.StatusServiceUnavailable, webservice.Fail("FEATURE_DISABLED", "managed Web services are not available in this conversation"))
		return
	}
	var body struct {
		Name string `json:"name"`
		// Label is what its first version is called (webunit/label.go).
		Label string `json:"label"`
	}
	if !webUnitBody(w, r, 16<<10, &body) {
		return
	}
	kept, err := caller.host.Keep(r.Context(), webunit.KeepOrder{
		Scope:     webservice.Scope{Owner: caller.owner, Session: sess.ID, Workspace: sess.cwd},
		ServiceID: r.PathValue("serviceID"), Agent: sess.studioID, Name: body.Name, Label: body.Label, By: caller.name,
	})
	if err != nil {
		writeWebUnitErr(w, err)
		return
	}
	s.writeWebUnit(w, r, caller, http.StatusCreated, kept.Unit, map[string]any{"warnings": kept.Warnings, "skipped": kept.Skipped})
}

// ---- telling pages ----

// nudgeWebUnit is an activity nudge's kind for a service unit.
const nudgeWebUnit = "web_unit"

// watchWebUnits passes the changes of units on to the pages of the account
// they belong to. A unit has no conversation of its own: its record and its
// builds go to the account's open conversations with its Agent, as those of a
// conversation's website do, with the unit's ID in them, and every page of the
// account is nudged to look. What an owner is to be told (webunit.Notice) is a
// nudge that says which kind it is, and goes to their webhook as well when no
// page of theirs would say so itself.
func (s *Server) watchWebUnits() {
	host := webunit.Of(s.mgr.cfg.WebServices)
	if host == nil {
		return
	}
	// The manager tells of a record after every health round. A page only needs
	// to hear what it would show differently. The host calls from one goroutine.
	shown := map[string]string{}
	builds := &webServiceBuildFeed{last: map[string]webServiceBuildMark{}}
	startWebUnitWakes(host, s.mgr.cfg.WakeServiceAgents)
	host.Subscribe(func(e webunit.Event) {
		nudge := activityNudge{Kind: nudgeWebUnit, What: "changed", UnitID: e.Unit}
		switch {
		case e.Wake != nil:
			// The Agent on it is asked to look into it (web_units_wake.go); the
			// owner is told once it is known in which conversation.
			go s.wakeWebUnitAgent(host, e)
			if e.Notice == nil {
				return
			}
			nudge.What = e.Notice.Kind
		case e.Notice != nil:
			nudge.What = e.Notice.Kind
			s.webhooks.observe(e.Owner, webUnitNoticeHook(e, ""))
		case e.Run != nil:
			if e.Run.ServiceID == "" || !builds.pass(*e.Run) {
				return
			}
			s.mgr.publishWebUnit(e, webUnitBuildEvent(e.Unit, *e.Run))
		case e.Record != nil:
			public := webservice.PublicRecord(*e.Record)
			mark := webUnitMark(public)
			if shown[e.Unit] == mark {
				return
			}
			if shown[e.Unit] = mark; e.Record.Phase == "deleted" {
				delete(shown, e.Unit)
			}
			s.mgr.publishWebUnit(e, Event{Type: EvWebServiceChanged, WebService: public})
		default:
			if roster, err := host.Editors(context.Background(), e.Owner, e.Unit); err == nil {
				s.nudgeUnitEditors(roster.Accounts)
			}
		}
		s.activity.publish([]string{"owner\x00" + e.Owner}, nudge)
	})
}

// handleWebUnitNotices is what the account was told of its services lately. A
// page that is out of sight has let go of its nudges: it asks here, and with
// notify=1 while it will show a notification itself, so that the account's
// webhook stays quiet meanwhile (as GET /api/sessions/runs).
func (s *Server) handleWebUnitNotices(w http.ResponseWriter, r *http.Request) {
	caller, ok := s.webUnitCaller(w, r)
	if !ok {
		return
	}
	query := r.URL.Query()
	if query.Get("notify") == "1" {
		s.webhooks.sawWatcher(caller.owner)
	}
	var agent *string
	if query.Has("agent") {
		id := query.Get("agent")
		agent = &id
	}
	notices, err := caller.host.Notices(r.Context(), caller.owner, agent)
	if err != nil {
		writeWebUnitErr(w, err)
		return
	}
	// What an Agent proposed or asked for while nobody was there to ask: it
	// waits for the owner, who has not been told on a card.
	proposed, err := caller.host.WaitingNotices(r.Context(), caller.owner, agent)
	if err != nil {
		writeWebUnitErr(w, err)
		return
	}
	if len(proposed) > 0 {
		notices = append(proposed, notices...)
		slices.SortStableFunc(notices, func(a, b webunit.Notice) int { return b.At.Compare(a.At) })
	}
	writeJSON(w, http.StatusOK, map[string]any{"notices": notices})
}

// webUnitMark is what of a public record a page shows: all of it but when it
// was last looked at.
func webUnitMark(public json.RawMessage) string {
	var record map[string]any
	if json.Unmarshal(public, &record) != nil {
		return string(public)
	}
	for _, name := range []string{"revision", "updated_at", "storage"} {
		delete(record, name)
	}
	if health, ok := record["last_health_check"].(map[string]any); ok {
		delete(health, "checked_at")
	}
	mark, _ := json.Marshal(record)
	return string(mark)
}

// webUnitBuildEvent is the event a conversation's own builds are told by, with
// the unit's ID beside the service's.
func webUnitBuildEvent(unit string, run webservice.BuildRun) Event {
	event := webServiceBuildEvent(run)
	fields := map[string]json.RawMessage{}
	_ = json.Unmarshal(event.WebService, &fields)
	fields["unit"], _ = json.Marshal(unit)
	event.WebService, _ = json.Marshal(fields)
	return event
}

// publishWebUnit tells the account's open conversations with a unit's Agent.
func (m *Manager) publishWebUnit(e webunit.Event, event Event) {
	m.mu.Lock()
	sessions := []*Session{}
	for _, sess := range m.sessions {
		if sess.studioID == e.Agent && sessionResultOwnerKey(sess.owner) == e.Owner {
			sessions = append(sessions, sess)
		}
	}
	closed := m.closed
	m.mu.Unlock()
	if closed {
		return
	}
	for _, sess := range sessions {
		sess.hub.Publish(event)
	}
}
