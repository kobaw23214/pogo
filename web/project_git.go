package web

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/yosukeno/pogo/tools"
	"github.com/yosukeno/pogo/web/projectgit"
)

type projectGitView struct {
	*projectgit.State
	Enabled       bool   `json:"enabled"`
	Existing      bool   `json:"existing"`
	CanWrite      bool   `json:"canWrite"`
	Folder        string `json:"folder"`
	Parent        string `json:"parent,omitempty"`
	Unavailable   string `json:"unavailable,omitempty"`
	CommittedHash string `json:"committedHash,omitempty"`
	Warning       string `json:"warning,omitempty"`
}

func (s *Server) registerProjectGit() {
	const route = "/api/sessions/{sid}/project-git"
	s.mux.HandleFunc("GET "+route, s.projectGitHandler("state"))
	s.mux.HandleFunc("PUT "+route, s.projectGitHandler("settings"))
	s.mux.HandleFunc("GET "+route+"/history", s.projectGitHandler("history"))
	s.mux.HandleFunc("GET "+route+"/diff", s.projectGitHandler("diff"))
	s.mux.HandleFunc("POST "+route+"/commit", s.projectGitHandler("commit"))
}

// A project is reachable through an ordinary authenticated conversation. The
// room and delegated-session boundaries apply to reads as well as writes.
func (s *Server) projectGitSession(w http.ResponseWriter, r *http.Request) (*Session, bool) {
	caller, hasIdentity := identityFrom(r)
	if (s.multiuser() && (!hasIdentity || !caller.Local)) ||
		(hasIdentity && !caller.Local && *caller != (requestIdentity{})) {
		writeErr(w, http.StatusForbidden, errors.New("local account required"))
		return nil, false
	}
	sess, ok := s.session(w, r)
	if !ok {
		return nil, false
	}
	if sess.held != "" || (sess.studioID != "" && !sess.studioWeb) {
		writeErr(w, http.StatusForbidden, errors.New("this session does not provide project Git access"))
		return nil, false
	}
	if binding, bound := s.mgr.studio.binding(sess.ID); bound && binding.MCPExport {
		writeErr(w, http.StatusForbidden, errors.New("this session does not provide project Git access"))
		return nil, false
	}
	room, role := s.roomRole(r, sess.ID)
	requestedRoom := r.URL.Query().Get("room")
	if (room.ID != "" && role == "") || (requestedRoom != "" && requestedRoom != room.ID) {
		writeErr(w, http.StatusNotFound, ErrNotFound)
		return nil, false
	}
	if s.multiuser() {
		owner := caller.Scope
		if room.ID != "" {
			owner = room.scope()
		}
		rel, ok := s.mgr.UserRootRel(owner)
		if !ok || sess.owner == nil || *sess.owner != owner || filepath.Join(s.mgr.cfg.Cwd, rel) != sess.trunk() {
			writeErr(w, http.StatusNotFound, ErrNotFound)
			return nil, false
		}
	}
	canWrite := room.ID == "" || role == roomRoleOwner || role == roomRoleMember
	if sess.store != nil {
		if meta := sess.store.Meta(); meta != nil && (meta.BackgroundTask != nil || meta.Sentinel != nil || meta.AgentWorkflow != nil) {
			canWrite = false
		}
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		if !canWrite {
			writeErr(w, http.StatusForbidden, errors.New("project is read-only"))
			return nil, false
		}
		if s.rejectBackgroundTaskWrite(w, sess.ID) {
			return nil, false
		}
	}
	return sess, canWrite
}

func readProjectGitBody(w http.ResponseWriter, r *http.Request, dst any) bool {
	// A selection may contain 1,000 paths up to 4 KiB long.
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<20))
	dec.DisallowUnknownFields()
	if dec.Decode(dst) != nil || dec.Decode(new(json.RawMessage)) != io.EOF {
		return false
	}
	return true
}

type projectGitRequest struct {
	dir           string
	path          string
	scope         string
	hash          string
	revision      string
	summary       bool
	enabled       *bool
	ignoreDotDirs *bool
	commit        struct {
		Paths    []string `json:"paths"`
		Message  string   `json:"message"`
		Revision string   `json:"revision"`
	}
}

func parseProjectGitRequest(w http.ResponseWriter, r *http.Request, action string) (*projectGitRequest, error) {
	query := r.URL.Query()
	req := &projectGitRequest{dir: query.Get("dir"), summary: query.Get("summary") == "1", hash: query.Get("hash"), revision: query.Get("revision")}
	if req.dir == "" {
		req.dir = "."
	}
	if !validProjectGitPath(req.dir) {
		return nil, projectgit.ErrInvalid
	}
	switch action {
	case "settings":
		var body struct {
			Enabled       *bool `json:"enabled"`
			IgnoreDotDirs *bool `json:"ignoreDotDirectories"`
		}
		if !readProjectGitBody(w, r, &body) || (body.Enabled == nil && body.IgnoreDotDirs == nil) || (body.Enabled != nil && !*body.Enabled && body.IgnoreDotDirs != nil) {
			return nil, projectgit.ErrInvalid
		}
		req.enabled, req.ignoreDotDirs = body.Enabled, body.IgnoreDotDirs
	case "diff":
		req.path, req.scope = query.Get("path"), query.Get("scope")
		if !validProjectGitPath(req.path) || req.path == "." || (req.scope != "staged" && req.scope != "working" && req.scope != "combined" && req.scope != "commit") {
			return nil, projectgit.ErrInvalid
		}
	case "commit":
		if !readProjectGitBody(w, r, &req.commit) || len(req.commit.Paths) == 0 ||
			req.commit.Revision == "" || strings.TrimSpace(req.commit.Message) == "" {
			return nil, projectgit.ErrInvalid
		}
		for _, p := range req.commit.Paths {
			if !validProjectGitPath(p) || p == "." {
				return nil, projectgit.ErrInvalid
			}
		}
	}
	return req, nil
}

func (s *Server) projectGitHandler(action string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		sess, canWrite := s.projectGitSession(w, r)
		if sess == nil {
			return
		}
		req, err := parseProjectGitRequest(w, r, action)
		if err != nil {
			writeProjectGitError(w, err)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
		defer cancel()
		result, err := s.lockedProjectGit(ctx, sess, req, action, func() (bool, error) { return canWrite, nil })
		if err != nil {
			writeProjectGitError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, result)
	}
}

// Serialize overlapping enables, including parent/child folders. For
// mutations join the file-panel's rename queue and Agent file saves.
func (s *Server) lockedProjectGit(ctx context.Context, sess *Session, req *projectGitRequest, action string, authorize func() (bool, error)) (any, error) {
	mutates := action == "settings" || action == "commit"
	run := func() (any, error) {
		// Access may change while a mutation waits behind another client or
		// file save. Recheck after both locks, immediately before opening Git.
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		canWrite, err := authorize()
		if err != nil {
			return nil, err
		}
		if mutates && !canWrite {
			return nil, fs.ErrPermission
		}
		return s.runProjectGit(ctx, sess, req, action, canWrite)
	}
	hash := sha256.Sum256([]byte(sess.trunk()))
	lock := &s.projectGitLocks[int(hash[0])%len(s.projectGitLocks)]
	if !mutates {
		lock.RLock()
		defer lock.RUnlock()
		return run()
	}
	lock.Lock()
	defer lock.Unlock()
	var result any
	err := tools.WithFileMutationLock(filepath.Join(sess.cwd, filepath.FromSlash(req.dir)), func() error {
		var err error
		result, err = run()
		return err
	})
	return result, err
}

func (s *Server) runProjectGit(ctx context.Context, sess *Session, req *projectGitRequest, action string, canWrite bool) (any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	folder, err := s.openProjectGitFolder(sess, req.dir)
	if err != nil {
		return nil, err
	}
	if folder.root != nil {
		defer folder.root.Close()
	}
	enabled, err := folder.enabled()
	if err != nil {
		return nil, err
	}
	view := projectGitView{Enabled: enabled && folder.existing, Existing: folder.existing, Folder: folder.name,
		CanWrite: canWrite, Parent: folder.parent, Unavailable: folder.unavailable}
	switch action {
	case "settings":
		if req.enabled == nil && !view.Enabled {
			return nil, projectgit.ErrConflict
		}
		return folder.configure(ctx, view, req.enabled == nil || *req.enabled, req.ignoreDotDirs)
	case "state":
		// Opening Files only needs folder layout and opt-in. Scan the
		// index and working tree when the user opens the Git tab.
		if req.summary || !view.Enabled || view.Unavailable != "" || view.Parent != "" {
			return view, nil
		}
		return folder.inspect(ctx, view, nil)
	}
	if !view.Enabled || view.Unavailable != "" || view.Parent != "" {
		return nil, projectgit.ErrConflict
	}
	if action == "diff" {
		return projectgit.ReviewDiff(ctx, folder.root, req.path, req.scope, req.hash, req.revision)
	}
	if action == "history" {
		if req.hash == "" {
			return projectgit.RecentCommits(ctx, folder.root)
		}
		return projectgit.InspectCommit(ctx, folder.root, req.hash)
	}
	hash, err := projectgit.Commit(ctx, folder.root, req.commit.Paths, req.commit.Message, req.commit.Revision)
	if err != nil && hash == "" {
		return nil, err
	}
	// The commit is durable once the ref is published. A subsequent index
	// write or display refresh can fail independently; never suggest a retry.
	view.CommittedHash = hash
	if err != nil {
		view.Warning = "index_refresh_failed"
	}
	if refreshed, err := folder.inspect(ctx, view, nil); err == nil {
		view = refreshed
	}
	return view, nil
}

func (f *projectGitFolder) configure(ctx context.Context, view projectGitView, enable bool, ignoreDots *bool) (projectGitView, error) {
	if !enable {
		if f.marker != "" {
			if err := os.Remove(f.marker); err != nil && !os.IsNotExist(err) {
				return view, err
			}
		}
		view.Enabled = false
		return view, nil
	}
	if view.Parent != "" || view.Unavailable != "" {
		return view, projectgit.ErrUnsupported
	}
	if !view.Existing {
		if err := projectgit.Init(ctx, f.root); err != nil {
			return view, err
		}
		view.Existing = true
	}
	wasEnabled := view.Enabled
	view, err := f.inspect(ctx, view, ignoreDots)
	if err != nil {
		return view, err
	}
	if view.Unavailable == "unsupported" {
		return view, projectgit.ErrUnsupported
	}
	if !wasEnabled {
		if err := writePrivateFileAtomic(f.marker, []byte(f.identity)); err != nil {
			return view, err
		}
	}
	view.Enabled = true
	return view, nil
}

// Excess working-tree data prevents a review, but the repository and its
// opt-in are still valid. A later refresh can recover after an ignore edit.
func (f *projectGitFolder) inspect(ctx context.Context, view projectGitView, ignoreDots *bool) (projectGitView, error) {
	var state projectgit.State
	var err error
	if view.CanWrite {
		state, err = projectgit.InspectManaged(ctx, f.root, ignoreDots)
	} else {
		state, err = projectgit.Inspect(ctx, f.root)
	}
	switch {
	case errors.Is(err, projectgit.ErrTooLarge):
		view.Unavailable = "too_large"
		if len(state.TrackedSystemFiles)+len(state.PossibleLegacyUploads) > 0 {
			view.State = &state
		}
	case errors.Is(err, projectgit.ErrUnsupported):
		view.Unavailable = "unsupported"
	case err != nil:
		return view, err
	default:
		view.State = &state
	}
	return view, nil
}

func writeProjectGitError(w http.ResponseWriter, err error) {
	status, code, message := projectGitError(err)
	writeJSON(w, status, map[string]string{"error": message, "code": code})
}

func projectGitError(err error) (int, string, string) {
	status, code, message := http.StatusInternalServerError, "git_error", "Could not access local Git data."
	switch {
	case errors.Is(err, fs.ErrInvalid), errors.Is(err, projectgit.ErrInvalid):
		status, code, message = http.StatusBadRequest, "invalid", "Invalid Git folder or request."
	case errors.Is(err, projectgit.ErrUnmerged):
		status, code, message = http.StatusConflict, "unmerged", "Resolve outstanding Git index conflicts before committing."
	case errors.Is(err, projectgit.ErrInProgress):
		status, code, message = http.StatusConflict, "in_progress", "Finish the Git operation in progress before committing."
	case errors.Is(err, projectgit.ErrDetached):
		status, code, message = http.StatusConflict, "detached", "Check out a branch before committing."
	case errors.Is(err, projectgit.ErrConflict):
		status, code, message = http.StatusConflict, "conflict", "Repository changed or the selection cannot be committed. Refresh changes."
	case errors.Is(err, projectgit.ErrTooLarge):
		status, code, message = http.StatusRequestEntityTooLarge, "too_large", "Repository exceeds the local review limit."
	case errors.Is(err, projectgit.ErrNeedsStaging):
		status, code, message = http.StatusUnprocessableEntity, "stage_required", "Stage the files with Git, then refresh and select their staged versions."
	case errors.Is(err, projectgit.ErrUnsupported):
		status, code, message = http.StatusUnprocessableEntity, "unsupported", "This folder or repository layout does not support local Git management."
	case errors.Is(err, fs.ErrPermission):
		status, code, message = http.StatusForbidden, "forbidden", "Project folder access denied."
	case errors.Is(err, fs.ErrNotExist):
		status, code, message = http.StatusNotFound, "not_found", "Project folder or file does not exist."
	case errors.Is(err, context.DeadlineExceeded):
		status, code, message = http.StatusGatewayTimeout, "timeout", "Local Git operation timed out."
	}
	return status, code, message
}
