package web

import (
	"context"
	"crypto/rand"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/yosukeno/pogo/identity"
	"github.com/yosukeno/pogo/tools"
	"github.com/yosukeno/pogo/webservice"
	"github.com/yosukeno/pogo/webunit"
)

func (s *Server) webUnitWorkspaceRoutes() {
	// A session retains the account scope, while editing grants belong to a
	// particular account incarnation. Cache only the reverse lookup of the
	// scope's name; re-read its current instance on each operation.
	var names sync.Map
	s.mgr.workspaceActor = func(scope *identity.Scope) (string, string) {
		if scope == nil || scope.IsRoom() || s.auth == nil || !s.multiuser() {
			return "", ""
		}
		s.auth.mu.RLock()
		defer s.auth.mu.RUnlock()
		if value, ok := names.Load(*scope); ok {
			rec := s.auth.users[value.(string)]
			return rec.Username, rec.EventAccountID
		}
		for name, rec := range s.auth.users {
			if identity.LocalScope(name) == *scope {
				names.Store(*scope, name)
				return name, rec.EventAccountID
			}
		}
		return "", ""
	}
	const prefix = "/api/web-units/{id}"
	s.mux.HandleFunc("GET "+prefix+"/editors", s.handleWebUnitEditors)
	s.mux.HandleFunc("PUT "+prefix+"/editors", s.handleWebUnitEditors)
	s.mux.HandleFunc("POST "+prefix+"/workspace/open", s.handleWebUnitWorkspaceOpen)
	s.mux.HandleFunc("POST "+prefix+"/workspace/builds", s.handleWebUnitWorkspaceBuild)
	s.mux.HandleFunc("POST "+prefix+"/workspace/versions", s.handleWebUnitWorkspaceVersion)
	s.mux.HandleFunc("GET /api/sessions/{sid}/web-service-copy", s.handleWebUnitWorkspaceCopy)
	s.mux.HandleFunc("GET "+prefix+"/workspace/preview", s.handleWorkspacePreview)
	s.mux.HandleFunc("POST "+prefix+"/workspace/preview", s.handleWorkspacePreview)
	s.mux.HandleFunc("DELETE "+prefix+"/workspace/preview", s.handleWorkspacePreview)
	s.mux.HandleFunc("GET /api/web-service-previews/{previewID}/authorize", s.handleAuthorizeWorkspacePreview)
	s.agentPreviewRoutes()
}

// Account instances survive password and token changes, but not deletion and
// re-registration of the same name. The caller supplies neither identity key.
func (s *Server) webUnitEditContext(r *http.Request, c webUnitCaller) context.Context {
	id := ""
	if c.name != "" && s.auth != nil {
		s.auth.mu.RLock()
		id = s.auth.users[c.name].EventAccountID
		s.auth.mu.RUnlock()
	}
	return webunit.WithWorkspaceAccount(r.Context(), c.owner, id)
}

type editorAccountView struct {
	ID       string `json:"id"`
	Username string `json:"username"`
}

// The owner's picker exposes only local account names and their instance IDs.
// Allocate missing legacy IDs in one durable write before accepting grants.
func (s *Server) editorChoices(caller webUnitCaller) ([]editorAccountView, error) {
	result := []editorAccountView{}
	if !s.multiuser() || caller.name == "" {
		return result, nil
	}
	s.auth.mu.Lock()
	defer s.auth.mu.Unlock()
	var allocated []string
	for name, user := range s.auth.users {
		if name == caller.name {
			continue
		}
		if user.EventAccountID == "" {
			user.EventAccountID = rand.Text()
			s.auth.users[name] = user
			allocated = append(allocated, name)
		}
		result = append(result, editorAccountView{ID: user.EventAccountID, Username: name})
	}
	if len(allocated) > 0 {
		if err := s.auth.save(); err != nil {
			for _, n := range allocated {
				rec := s.auth.users[n]
				rec.EventAccountID = ""
				s.auth.users[n] = rec
			}
			return nil, err
		}
	}
	slices.SortFunc(result, func(a, b editorAccountView) int { return strings.Compare(a.Username, b.Username) })
	return result, nil
}

func (s *Server) handleWebUnitEditors(w http.ResponseWriter, r *http.Request) {
	c, ok := s.webUnitCaller(w, r)
	if !ok {
		return
	}
	id := r.PathValue("id")
	list, err := c.host.Editors(r.Context(), c.owner, id)
	if err != nil {
		writeWebUnitErr(w, err)
		return
	}
	available, err := s.editorChoices(c)
	if err != nil {
		writeWebUnitErr(w, err)
		return
	}
	if r.Method == http.MethodPut {
		previous := list.Accounts
		var body struct {
			Revision *int     `json:"revision"`
			Editors  []string `json:"editors"`
		}
		if !webUnitBody(w, r, 64<<10, &body) {
			return
		}
		if body.Revision == nil || *body.Revision < 0 || body.Editors == nil {
			writeWebUnitErr(w, webservice.Fail(webunit.CodeInvalidArgument, "revision and editor accounts are required"))
			return
		}
		known := map[string]bool{}
		for _, a := range available {
			known[a.ID] = true
		}
		for _, e := range body.Editors {
			if !known[e] {
				writeWebUnitErr(w, webservice.Fail(webunit.CodeInvalidArgument, "unknown editor account"))
				return
			}
		}
		list, err = c.host.SetEditors(r.Context(), c.owner, id, *body.Revision, body.Editors, c.name)
		if err != nil {
			writeWebUnitErr(w, err)
			return
		}
		s.nudgeUnitEditors(append(slices.Clone(previous), list.Accounts...))
	}
	selected := map[string]bool{}
	for _, id := range list.Accounts {
		selected[id] = true
	}
	editors := []editorAccountView{}
	for _, a := range available {
		if selected[a.ID] {
			editors = append(editors, a)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"revision": list.Revision, "editors": editors, "available": available})
}

// Editors only receive an instruction to refetch their authorized view. Live
// health, logs, approval cards and service configuration remain owner events.
func (s *Server) nudgeUnitEditors(accounts []string) {
	if len(accounts) == 0 || s.auth == nil {
		return
	}
	wanted := make(map[string]bool, len(accounts))
	for _, a := range accounts {
		wanted[a] = true
	}
	var recipients []string
	s.auth.mu.RLock()
	for name, rec := range s.auth.users {
		if rec.EventAccountID != "" && wanted[rec.EventAccountID] {
			recipients = append(recipients, name)
		}
	}
	s.auth.mu.RUnlock()
	s.activity.publish(recipients, activityNudge{Kind: nudgeWebUnit, What: "changed"})
}

// workspaceWork resolves the actual account-owned conversation. Paths supplied
// by the client can only select a folder inside this conversation's workspace.
func (s *Server) workspaceWork(w http.ResponseWriter, r *http.Request, c webUnitCaller, sid, op string) (webunit.Work, string, bool) {
	if !validID(sid) {
		writeWebUnitErr(w, webservice.Fail("NOT_FOUND", "conversation not found"))
		return webunit.Work{}, "", false
	}
	r.SetPathValue("sid", sid)
	sess, ok := s.session(w, r)
	if !ok {
		return webunit.Work{}, "", false
	}
	sess.mu.Lock()
	cwd, eligible := sess.cwd, !sess.closing && sess.personalWebUnits && sessionResultOwnerKey(sess.owner) == c.owner
	sess.mu.Unlock()
	if meta := sess.store.Meta(); meta != nil && (meta.AgentWorkflow != nil || meta.BackgroundTask != nil || meta.Sentinel != nil) {
		eligible = false
	}
	if !eligible || sess.workspaceOutside() {
		writeWebUnitErr(w, webservice.Fail("NOT_FOUND", "conversation not found"))
		return webunit.Work{}, "", false
	}
	root, err := tools.Resolve(s.requestRoot(r), ".")
	if err == nil {
		cwd, err = tools.Resolve(root, cwd)
	}
	if err != nil {
		writeWebUnitErr(w, webservice.Fail("NOT_FOUND", "workspace not found"))
		return webunit.Work{}, "", false
	}
	return webunit.Work{Owner: c.owner, Session: sid, Workspace: cwd, Agent: sess.studioID, Operation: op, By: c.name}, root, true
}

type copyResponse struct {
	webunit.WorkspaceCopy
	PanelPath string `json:"panel_path,omitempty"`
}

func writeWorkspaceCopy(w http.ResponseWriter, view webunit.WorkspaceCopy, root, cwd string) {
	out := copyResponse{WorkspaceCopy: view}
	if view.Found {
		relative, err := filepath.Rel(root, filepath.Join(cwd, filepath.FromSlash(view.ProjectRoot)))
		if err != nil || !filepath.IsLocal(relative) {
			writeWebUnitErr(w, webservice.Fail("NOT_FOUND", "workspace not found"))
			return
		}
		out.PanelPath = filepath.ToSlash(relative)
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleWebUnitWorkspaceCopy(w http.ResponseWriter, r *http.Request) {
	c, ok := s.webUnitCaller(w, r)
	if !ok {
		return
	}
	work, root, ok := s.workspaceWork(w, r, c, r.PathValue("sid"), "")
	if !ok {
		return
	}
	query := r.URL.Query()
	path := query.Get("path")
	if query.Has("panel_path") {
		if query.Has("path") {
			writeWebUnitErr(w, webservice.Fail(webunit.CodeInvalidArgument, "choose one workspace path"))
			return
		}
		rel := s.panelRelativePath(r, query.Get("panel_path"))
		if rel == "" {
			rel = "."
		}
		if !filepath.IsLocal(rel) {
			writeWebUnitErr(w, webservice.Fail(webunit.CodeInvalidArgument, "invalid panel path"))
			return
		}
		abs, err := tools.Resolve(root, rel)
		if err != nil {
			writeWebUnitErr(w, webservice.Fail(webunit.CodeInvalidArgument, "invalid panel path"))
			return
		}
		path, err = filepath.Rel(work.Workspace, abs)
		if err != nil || !filepath.IsLocal(path) {
			writeJSON(w, http.StatusOK, map[string]bool{"found": false})
			return
		}
		path = filepath.ToSlash(path)
	}
	if path == "" {
		path = "."
	}
	view, err := c.host.WorkspaceCopy(s.webUnitEditContext(r, c), work, path)
	if err != nil {
		writeWebUnitErr(w, err)
		return
	}
	if !s.multiuser() && s.opts.Token == "" {
		view.CanPreview = false
	}
	writeWorkspaceCopy(w, view, root, work.Workspace)
}

type workspaceRequest struct {
	Session   string `json:"session_id"`
	Operation string `json:"operation_id"`
	Root      string `json:"project_root"`
}

func (s *Server) workspaceOperation(w http.ResponseWriter, r *http.Request, c webUnitCaller, body workspaceRequest) (context.Context, webunit.Work, string, func(), bool) {
	if body.Operation == "" {
		writeWebUnitErr(w, webservice.Fail(webunit.CodeInvalidArgument, "operation_id is required"))
		return nil, webunit.Work{}, "", nil, false
	}
	work, root, ok := s.workspaceWork(w, r, c, body.Session, body.Operation)
	if !ok {
		return nil, webunit.Work{}, "", nil, false
	}
	ctx := s.webUnitEditContext(r, c)
	// An unrelated account should not queue behind an in-progress write on
	// another user's service. The operation checks again after taking the lock.
	if _, err := c.host.EditableUnit(ctx, c.owner, r.PathValue("id")); err != nil {
		writeWebUnitErr(w, err)
		return nil, webunit.Work{}, "", nil, false
	}
	unlock, err := c.host.HoldWorkspaceAccess(ctx, r.PathValue("id"))
	if err != nil {
		writeWebUnitErr(w, err)
		return nil, webunit.Work{}, "", nil, false
	}
	return ctx, work, root, unlock, true
}

func (s *Server) handleWebUnitWorkspaceOpen(w http.ResponseWriter, r *http.Request) {
	c, ok := s.webUnitCaller(w, r)
	if !ok {
		return
	}
	var body workspaceRequest
	if !webUnitBody(w, r, 8<<10, &body) {
		return
	}
	ctx, work, root, unlock, ok := s.workspaceOperation(w, r, c, body)
	if !ok {
		return
	}
	defer unlock()
	view, err := c.host.OpenWorkspace(ctx, work, r.PathValue("id"), body.Root)
	if err != nil {
		writeWebUnitErr(w, err)
		return
	}
	if !s.multiuser() && s.opts.Token == "" {
		view.CanPreview = false
	}
	writeWorkspaceCopy(w, view, root, work.Workspace)
}

func (s *Server) handleWebUnitWorkspaceBuild(w http.ResponseWriter, r *http.Request) {
	c, ok := s.webUnitCaller(w, r)
	if !ok {
		return
	}
	var body struct {
		workspaceRequest
		Purpose string `json:"purpose"`
	}
	if !webUnitBody(w, r, 8<<10, &body) {
		return
	}
	ctx, work, _, unlock, ok := s.workspaceOperation(w, r, c, body.workspaceRequest)
	if !ok {
		return
	}
	defer unlock()
	purpose := webservice.PurposeArtifact
	switch body.Purpose {
	case "build":
	case "test":
		purpose = webservice.PurposeTest
	default:
		writeWebUnitErr(w, webservice.Fail(webunit.CodeInvalidArgument, "purpose must be build or test"))
		return
	}
	_, run, err := c.host.BuildWorkspace(ctx, work, r.PathValue("id"), body.Root, purpose)
	if err != nil {
		writeWebUnitBuildErr(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"build_id": run.ID, "state": run.State, "build": run})
}

func (s *Server) handleWebUnitWorkspaceVersion(w http.ResponseWriter, r *http.Request) {
	c, ok := s.webUnitCaller(w, r)
	if !ok {
		return
	}
	var body struct {
		Session   string `json:"session_id"`
		Operation string `json:"operation_id"`
		webunit.WorkspaceVersionOrder
	}
	if !webUnitBody(w, r, 18<<10, &body) {
		return
	}
	ctx, work, _, unlock, ok := s.workspaceOperation(w, r, c, workspaceRequest{Session: body.Session, Operation: body.Operation, Root: body.ProjectRoot})
	if !ok {
		return
	}
	defer unlock()
	result, err := c.host.SaveWorkspaceVersion(ctx, work, r.PathValue("id"), body.WorkspaceVersionOrder)
	if err != nil {
		writeWebUnitErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, result)
}
