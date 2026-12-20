package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"time"

	"github.com/yosukeno/pogo/identity"
	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/mcpobserve"
	"github.com/yosukeno/pogo/tools"
)

// A private run-bound principal. Scheduled continuations run in ordinary
// conversations too, so checking the conversation's stored role alone would
// let them inherit an interactive user's host capability.
type projectGitRunKey struct{}
type projectGitRun struct {
	session  *Session
	username string
}

func (s *Session) withProjectGitRun(ctx context.Context, source mcpobserve.Metadata, author *llm.Author) context.Context {
	run := projectGitRun{}
	if (source.Entrypoint == "" || source.Entrypoint == "pogo") && source.TaskID == "" {
		run.session = s
		run.username = projectGitUsername(author)
	}
	return context.WithValue(ctx, projectGitRunKey{}, run)
}

func projectGitUsername(author *llm.Author) string {
	if author != nil && author.Name != "" && *author == *authorFor(author.Name) {
		return author.Name
	}
	return ""
}

// projectGitAccess rechecks ownership and group membership at dispatch, after
// any approval wait. The tool never accepts a target account or session ID.
func (s *Server) projectGitAccess(ctx context.Context, sess *Session) (bool, error) {
	run, _ := ctx.Value(projectGitRunKey{}).(projectGitRun)
	if run.session != sess || sess.held != "" || sess.store == nil {
		return false, fs.ErrPermission
	}
	meta := sess.store.Meta()
	if meta == nil || meta.BackgroundTask != nil || meta.Sentinel != nil || meta.AgentWorkflow != nil {
		return false, fs.ErrPermission
	}
	if b, bound := s.mgr.studio.binding(sess.ID); bound {
		if !sess.studioWeb || b.MCPExport || (b.Assistant != nil && (b.Assistant.Role == assistantRoleRouter || b.Assistant.Role == assistantRoleSuper)) {
			return false, fs.ErrPermission
		}
	} else if sess.studioID != "" {
		return false, fs.ErrPermission
	}
	canWrite := true
	room, grouped := s.roomOf(sess.ID)
	if grouped || (sess.owner != nil && sess.owner.IsRoom()) {
		if !grouped || sess.owner == nil || room.scope() != *sess.owner {
			return false, fs.ErrPermission
		}
		// A steering message may have transferred control while approval was
		// pending. Neither the original caller nor the current driver lends
		// their authority to a viewer, removed member or missing author.
		for _, name := range []string{run.username, projectGitUsername(sess.runDriver())} {
			role := room.role(name)
			actor := identity.LocalScope(name)
			if name == "" || role == "" || !s.accountUsable(&actor) {
				return false, fs.ErrPermission
			}
			canWrite = canWrite && (role == roomRoleMember || role == roomRoleOwner)
		}
	} else if !s.accountUsable(sess.owner) {
		return false, fs.ErrPermission
	}
	if sess.owner != nil {
		rel, ok := s.mgr.UserRootRel(*sess.owner)
		if !ok || filepath.Join(s.mgr.cfg.Cwd, rel) != sess.trunk() || s.mgr.cfg.Catalog == nil {
			return false, fs.ErrPermission
		}
		if _, err := s.mgr.cfg.Catalog.Get(ctx, *sess.owner, sess.ID); err != nil {
			return false, fs.ErrPermission
		}
	}
	if err := s.mgr.rejectBackgroundConversation(sess.ID); err != nil {
		return false, fs.ErrPermission
	}
	return canWrite, nil
}

func (s *Server) projectGitBackend(sess *Session) tools.ProjectGitBackend {
	return func(ctx context.Context, input tools.ProjectGitRequest) (tools.Result, error) {
		ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		req := &projectGitRequest{dir: input.Dir}
		if req.dir == "" {
			req.dir = "."
		}
		if !validProjectGitPath(req.dir) {
			return tools.Result{}, errors.New("dir must be a folder relative to this session's workspace")
		}
		action := "state"
		switch input.Action {
		case "status":
		case "commit":
			action = "commit"
			for _, p := range input.Paths {
				if !validProjectGitPath(p) || p == "." {
					return tools.Result{}, errors.New("paths must be exact project files from status")
				}
			}
			req.commit.Paths, req.commit.Message, req.commit.Revision = input.Paths, input.Message, input.Revision
		default:
			return tools.Result{}, errors.New("unknown project Git action")
		}
		result, err := s.lockedProjectGit(ctx, sess, req, action, func() (bool, error) {
			return s.projectGitAccess(ctx, sess)
		})
		if err != nil {
			_, code, message := projectGitError(err)
			switch code {
			case "conflict":
				message = "Run project_git status again. Verify that Git management is enabled and review the current revision and selected paths before committing."
			case "stage_required":
				message = "These files require staging outside this tool. Report the limitation and leave selection to the user."
			}
			return tools.Result{}, fmt.Errorf("%s: %s", code, message)
		}
		return projectGitToolResult(result.(projectGitView), input.Action)
	}
}

func projectGitToolResult(view projectGitView, action string) (tools.Result, error) {
	type changedFile struct {
		Path     string `json:"path"`
		Index    string `json:"index"`
		Worktree string `json:"worktree"`
	}
	// Keep the receipt and revision before the potentially long path list.
	// Listing history or diff statistics here would crowd out selectable files.
	reply := struct {
		Action           string         `json:"action"`
		Folder           string         `json:"folder"`
		Enabled          bool           `json:"enabled"`
		Existing         bool           `json:"existing"`
		CanWrite         bool           `json:"canWrite"`
		Parent           string         `json:"parent,omitempty"`
		Unavailable      string         `json:"unavailable,omitempty"`
		Hint             string         `json:"hint,omitempty"`
		CommittedHash    string         `json:"committedHash,omitempty"`
		Warning          string         `json:"warning,omitempty"`
		Revision         string         `json:"revision,omitempty"`
		Branch           string         `json:"branch,omitempty"`
		Head             string         `json:"head,omitempty"`
		Truncated        bool           `json:"truncated,omitempty"`
		ProtectedTracked bool           `json:"protectedTracked,omitempty"`
		HasConflicts     bool           `json:"hasConflicts,omitempty"`
		Changes          *[]changedFile `json:"changes,omitempty"`
	}{
		Action: action, Folder: view.Folder, Enabled: view.Enabled, Existing: view.Existing,
		CanWrite: view.CanWrite, Parent: view.Parent, Unavailable: view.Unavailable,
		CommittedHash: view.CommittedHash, Warning: view.Warning,
	}
	switch {
	case view.CommittedHash != "" && view.Warning != "":
		reply.Hint = "Local commit saved. The index refresh failed afterwards. Report the hash and warning; do not retry the commit."
	case view.CommittedHash != "":
		reply.Hint = "Local commit saved."
	case view.State != nil && view.HasConflicts:
		reply.Hint = "Resolve the existing Git index conflicts before requesting a commit. Refreshing alone cannot resolve conflicts."
	case view.State != nil && view.Truncated:
		reply.Hint = "The file list is incomplete and cannot be committed as the full selection. Report the review limit; do not switch to Bash."
	case view.Parent != "":
		reply.Hint = "Inspect the containing project folder returned in parent."
	case view.Unavailable == "reserved":
		reply.Hint = "Select the specific project subfolder under Files; the workspace container and host data are not Git projects."
	case view.Unavailable != "":
		reply.Hint = "Git management is unavailable for this folder. Report the reason and avoid a shell fallback."
	case !view.Enabled:
		reply.Hint = "Ask the user to enable Git management on this folder in Files, then run status again."
	}
	if view.State != nil {
		reply.Revision, reply.Branch, reply.Head = view.Revision, view.Branch, view.Head
		reply.Truncated, reply.ProtectedTracked, reply.HasConflicts = view.Truncated, view.ProtectedTracked, view.HasConflicts
		if action == "status" {
			changes := make([]changedFile, 0, len(view.Changes))
			for _, c := range view.Changes {
				changes = append(changes, changedFile{c.Path, c.Index, c.Worktree})
			}
			reply.Changes = &changes
		}
	}
	body, err := json.Marshal(reply)
	if err != nil {
		return tools.Result{}, err
	}
	return tools.Result{Text: string(body), Details: reply}, nil
}
