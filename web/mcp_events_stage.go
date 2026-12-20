package web

import (
	"context"
	"crypto/rand"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	af "github.com/yosukeno/pogo/agentworkflow"
	"github.com/yosukeno/pogo/taskqueue"
)

// The protected witness contains the OS identity of the directory exclusively
// created by this admission. An untrusted workspace marker is insufficient.
func (r *mcpEventRuntime) witness(id string) string {
	return filepath.Join(r.s.mgr.cfg.SessionDir, "task-runs", "mcp-stage-witness", id)
}
func (r *mcpEventRuntime) prepare(ctx context.Context, db *taskqueue.Store, sub taskqueue.MCPEventSubscription, owner mcpEventOwner, a studioAgent, d af.Definition, inputs map[string]string) (af.Run, error) {
	m := r.s.mgr
	id := "afr_" + rand.Text()
	base := m.cfg.Cwd
	if owner.Scope != nil {
		base = m.UserRoot(*owner.Scope)
	}
	relative := filepath.Join("agents", a.ID, awRunDirectory, id)
	path := filepath.Join(base, relative)
	root, err := m.awRoot(owner.Scope)
	if err != nil {
		return af.Run{}, err
	}
	defer root.Close()
	if err = root.MkdirAll(filepath.Dir(relative), 0700); err != nil {
		return af.Run{}, err
	}
	if err = db.MCPStageEventRun(sub, id, path); err != nil {
		return af.Run{}, err
	}
	if err = root.Mkdir(relative, 0700); err != nil {
		_ = db.MCPForgetEventStage(id)
		return af.Run{}, err
	}
	prepared := false
	defer func() {
		if !prepared {
			r.cleanStage(db, owner, sub, id, path)
		}
	}()
	dir, err := root.OpenRoot(relative)
	if err != nil {
		return af.Run{}, err
	}
	defer dir.Close()
	token, err := projectGitDirID(dir)
	if err != nil {
		return af.Run{}, err
	}
	if token == "" {
		return af.Run{}, errors.New("无法验证运行目录归属")
	}
	wpath := r.witness(id)
	wdir := filepath.Dir(wpath)
	if err = os.MkdirAll(wdir, 0700); err != nil {
		return af.Run{}, err
	}
	witness, err := os.OpenFile(wpath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return af.Run{}, err
	}
	_, err = witness.WriteString(token)
	if err == nil {
		err = witness.Sync()
	}
	cl := witness.Close()
	if err == nil {
		err = cl
	}
	if err == nil {
		err = syncEventDir(wdir)
	}
	if err != nil {
		return af.Run{}, err
	}
	run, err := r.s.prepareAgentWorkflowRunAt(ctx, owner.Scope, a, d, "", inputs, nil, false, "", id, false)
	if err != nil {
		return af.Run{}, err
	}
	// Newly frozen files are synced by the workflow writer. Persist the
	// directory entries too before committing the queue and cursor.
	err = fs.WalkDir(dir.FS(), ".", func(name string, entry fs.DirEntry, e error) error {
		if e != nil {
			return e
		}
		if !entry.IsDir() {
			return nil
		}
		f, e := dir.Open(name)
		if e != nil {
			return e
		}
		defer f.Close()
		return syncEventDirectoryHandle(f)
	})
	if err != nil {
		return af.Run{}, err
	}
	for p := filepath.Dir(relative); p != "."; p = filepath.Dir(p) {
		f, e := root.Open(p)
		if e != nil {
			return af.Run{}, e
		}
		e = syncEventDirectoryHandle(f)
		ce := f.Close()
		if e != nil {
			return af.Run{}, e
		}
		if ce != nil {
			return af.Run{}, ce
		}
	}
	prepared = true
	return run, nil
}

// On Windows os.File.Sync invokes FlushFileBuffers, which requires a
// GENERIC_WRITE handle and has no portable directory-fsync contract. All
// regular run files, the witness file and the SQLite commit are still synced.
func syncEventDirectoryHandle(dir *os.File) error {
	if runtime.GOOS == "windows" {
		info, err := dir.Stat()
		if err != nil {
			return err
		}
		if !info.IsDir() {
			return errors.New("expected an MCP event directory")
		}
		return nil
	}
	return dir.Sync()
}

func (r *mcpEventRuntime) cleanupStages(db *taskqueue.Store) error {
	rows, err := db.MCPEventStages()
	if err != nil {
		return err
	}
	witnesses, err := os.ReadDir(filepath.Dir(r.witness("placeholder")))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	pending := map[string]bool{}
	for _, st := range rows {
		pending[st.RunID] = true
		g, e := db.MCPEventGrant(st.GrantID)
		if e != nil {
			continue
		}
		owner, e := r.s.grantOwner(g)
		if e != nil {
			continue
		}
		sub, e := db.MCPEventSubscription(st.OwnerID, st.AccountID, st.SubscriptionID)
		if e == nil {
			r.removeStage(db, owner, sub, st.RunID, st.Path)
		}
	}
	for _, entry := range witnesses {
		if !entry.IsDir() && !pending[entry.Name()] && strings.HasPrefix(entry.Name(), "afr_") {
			_ = os.Remove(r.witness(entry.Name()))
		}
	}
	return nil
}
func (r *mcpEventRuntime) cleanStage(db *taskqueue.Store, owner mcpEventOwner, sub taskqueue.MCPEventSubscription, id, path string) {
	stages, e := db.MCPEventStages()
	if e != nil {
		return
	}
	for _, st := range stages {
		if st.RunID == id && st.Path == path && st.SubscriptionID == sub.ID {
			r.removeStage(db, owner, sub, id, path)
			return
		}
	}
	// Its private row was removed by the successful admission transaction.
	_ = os.Remove(r.witness(id))
}
func (r *mcpEventRuntime) removeStage(db *taskqueue.Store, owner mcpEventOwner, sub taskqueue.MCPEventSubscription, id, path string) {
	if !validID(id) || !strings.HasPrefix(id, "afr_") || !validAgentDirName(sub.AgentID) {
		return
	}
	rel, e := r.s.mgr.awRelative(owner.Scope, path)
	if e != nil || rel != filepath.Join("agents", sub.AgentID, awRunDirectory, id) {
		return
	}
	root, e := r.s.mgr.awRoot(owner.Scope)
	if e != nil {
		return
	}
	defer root.Close()
	finish := func() {
		if db.MCPForgetEventStage(id) == nil {
			_ = os.Remove(r.witness(id))
		}
	}
	quarantine := filepath.Join(filepath.Dir(rel), ".event-clean-"+id)
	original, orgErr := root.Lstat(rel)
	moved, movedErr := root.Lstat(quarantine)
	if errors.Is(orgErr, os.ErrNotExist) && errors.Is(movedErr, os.ErrNotExist) {
		finish()
		return
	}
	want, e := os.ReadFile(r.witness(id))
	if e != nil || len(want) == 0 {
		return
	}
	owned := func(p string) bool {
		dir, err := root.OpenRoot(p)
		if err != nil {
			return false
		}
		defer dir.Close()
		got, err := projectGitDirID(dir)
		return err == nil && got == string(want)
	}
	switch {
	case orgErr == nil && original.IsDir() && errors.Is(movedErr, os.ErrNotExist):
		if !owned(rel) || root.Rename(rel, quarantine) != nil {
			return
		}
	case errors.Is(orgErr, os.ErrNotExist) && movedErr == nil && moved.IsDir():
		// Recover a process killed between the quarantine rename and deletion.
	default:
		return
	}
	if owned(quarantine) && root.RemoveAll(quarantine) == nil {
		finish()
	}
}
