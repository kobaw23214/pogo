package web

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	af "github.com/yosukeno/pogo/agentworkflow"
	"github.com/yosukeno/pogo/identity"
	"github.com/yosukeno/pogo/tools"
)

const (
	awRunDirectory       = ".pogo-workflows"
	awLegacyRunDirectory = "workflow-runs"
)

func (m *Manager) ensureWorkflowDirectory(owner *identity.Scope, aid string) error {
	if !validAgentDirName(aid) {
		return ErrNotFound
	}
	root, err := m.awRoot(owner)
	if err != nil {
		return err
	}
	defer root.Close()
	if err := root.MkdirAll(filepath.Join("agents", aid, awRunDirectory), 0700); err != nil {
		return fmt.Errorf("无法创建工作流目录 %s: %w", awRunDirectory, err)
	}
	return nil
}

// Older versions created the directory only when a workflow ran. Repair it
// when its owner opens that Agent's workspace, including before the first run.
func (s *Server) backfillWorkflowDirectory(r *http.Request, files *tools.Files, abs string) error {
	rel := filepath.Clean(s.panelRelativePath(r, r.URL.Query().Get("path")))
	aid := filepath.Base(rel)
	if filepath.Dir(rel) != "agents" || !validAgentDirName(aid) {
		return nil
	}
	if _, err := files.Lstat(filepath.Join(abs, awRunDirectory)); !errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if _, room := s.roomAddressed(r); room {
		return nil
	}
	owner, ok := s.taskCenterOwner(r)
	if !ok {
		return nil
	}
	db, err := s.mgr.taskRuns.database(false)
	if err != nil || db == nil {
		return err
	}
	exists, err := db.AWHasSavedWorkflow(r.Context(), sessionResultOwnerKey(owner), aid)
	if err != nil || !exists {
		return err
	}
	return s.mgr.ensureWorkflowDirectory(owner, aid)
}

// Older runs retain their original workspace, including after a restart or a
// retry. Classify the folder for display only if every child belongs to a
// recorded run there. An unrelated or mixed user folder must stay visible.
func (s *Server) legacyWorkflowFolder(r *http.Request, root, dir string) bool {
	parent := filepath.Dir(dir)
	aid := filepath.Base(parent)
	if filepath.Base(filepath.Dir(parent)) != "agents" || !validAgentDirName(aid) {
		return false
	}
	expected := filepath.Join(root, "agents", aid, awLegacyRunDirectory)
	if dir != expected {
		canonical, err := tools.Resolve(root, expected)
		if err != nil || canonical != dir {
			return false
		}
	}
	owner, ok := s.taskCenterOwner(r)
	if !ok {
		return false
	}
	files := s.requestFiles(r, root)
	defer files.Close()
	children, err := files.ReadDir(dir)
	if err != nil || len(children) == 0 {
		return false
	}
	workspaces := make(map[string]string, len(children))
	for _, child := range children {
		if !child.IsDir() || !strings.HasPrefix(child.Name(), "afr_") {
			return false
		}
		workspaces[child.Name()] = filepath.Join(expected, child.Name(), "workspace")
	}
	db, err := s.mgr.taskRuns.database(false)
	if err != nil || db == nil {
		return false
	}
	matched, err := db.AWMatchRunWorkspaces(r.Context(), sessionResultOwnerKey(owner), aid, workspaces)
	return err == nil && matched
}

// Resolve from the authenticated user's root, never by opening a mutable
// workspace path as a fresh root. os.Root prevents ancestor-symlink escapes.
func (m *Manager) awRoot(owner *identity.Scope) (*os.Root, error) {
	base := m.cfg.Cwd
	if owner != nil {
		base = m.UserRoot(*owner)
	}
	return os.OpenRoot(base)
}
func (m *Manager) awRelative(owner *identity.Scope, absolute string) (string, error) {
	base := m.cfg.Cwd
	if owner != nil {
		base = m.UserRoot(*owner)
	}
	rel, e := filepath.Rel(base, absolute)
	rel = filepath.ToSlash(rel)
	if e != nil || !af.SafePath(rel) {
		return "", errors.New("工作流文件不属于当前用户目录")
	}
	return rel, nil
}
func awReadRoot(root *os.Root, path string, limit int64) ([]byte, error) {
	if !af.SafePath(filepath.ToSlash(path)) {
		return nil, errors.New("文件路径无效")
	}
	f, e := root.Open(path)
	if e != nil {
		return nil, e
	}
	defer f.Close()
	st, e := f.Stat()
	if e != nil || !st.Mode().IsRegular() || st.Size() > limit {
		return nil, errors.New("文件须为大小受限的普通文件")
	}
	b, e := io.ReadAll(io.LimitReader(f, limit+1))
	if int64(len(b)) > limit {
		return nil, errors.New("文件过大")
	}
	return b, e
}
func (m *Manager) awReadOwned(owner *identity.Scope, absolute string, limit int64) ([]byte, error) {
	rel, e := m.awRelative(owner, absolute)
	if e != nil {
		return nil, e
	}
	root, e := m.awRoot(owner)
	if e != nil {
		return nil, e
	}
	defer root.Close()
	return awReadRoot(root, rel, limit)
}
func (m *Manager) awWriteOwned(owner *identity.Scope, absolute string, data []byte) error {
	rel, e := m.awRelative(owner, absolute)
	if e != nil {
		return e
	}
	root, e := m.awRoot(owner)
	if e != nil {
		return e
	}
	defer root.Close()
	return awWriteRoot(root, rel, data)
}
func awWriteRoot(root *os.Root, rel string, data []byte) error {
	if !af.SafePath(filepath.ToSlash(rel)) {
		return errors.New("写入路径无效")
	}
	if e := root.MkdirAll(filepath.Dir(rel), 0700); e != nil {
		return e
	}
	f, e := root.OpenFile(rel, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if e != nil {
		return e
	}
	if _, e = f.Write(data); e == nil {
		e = f.Sync()
	}
	closeErr := f.Close()
	if e != nil {
		return e
	}
	return closeErr
}
func (m *Manager) awRemoveWorkspace(owner *identity.Scope, absolute string) {
	rel, e := m.awRelative(owner, absolute)
	if e != nil {
		return
	}
	root, e := m.awRoot(owner)
	if e == nil {
		defer root.Close()
		_ = root.RemoveAll(rel)
	}
}
func (m *Manager) awArtifactPath(rid, step string) string {
	return filepath.Join("agent-workflow-artifacts", rid, step)
}
func (m *Manager) awSaveArtifact(rid, step string, data []byte) error {
	if !validID(rid) || !af.ValidID(step) {
		return errors.New("产物身份无效")
	}
	root, e := os.OpenRoot(m.cfg.SessionDir)
	if e != nil {
		return e
	}
	defer root.Close()
	return awWriteRoot(root, m.awArtifactPath(rid, step), data)
}
func (m *Manager) awReadArtifact(rid, step string) ([]byte, error) {
	if !validID(rid) || !af.ValidID(step) {
		return nil, errors.New("产物身份无效")
	}
	root, e := os.OpenRoot(m.cfg.SessionDir)
	if e != nil {
		return nil, e
	}
	defer root.Close()
	return awReadRoot(root, m.awArtifactPath(rid, step), 2<<20)
}
