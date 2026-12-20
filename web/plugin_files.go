package web

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"

	af "github.com/yosukeno/pogo/agentworkflow"
)

// The model names a relative path in a single turn's allowlist. No transcript,
// prior tool output, or model-supplied session identifier can introduce a file.
type pluginRunKey struct{}
type pluginRun struct {
	session *Session
	files   map[string]string // exact relative path -> approved content hash
}

func (r *pluginRun) current(binding *sessionPlugins) bool {
	if r == nil || r.session == nil || r.session.plugins != binding {
		return false
	}
	s := r.session
	s.mu.Lock()
	defer s.mu.Unlock()
	return !s.closing && s.active != nil && s.active.pluginInput == r
}

func (s *Session) pluginAttachments(paths []string) map[string]string {
	if s.plugins == nil || len(paths) == 0 || !s.mgr.plugins.hasFileTools() {
		return nil
	}
	// An administrator can grant file access later in this message. Seal
	// only the user's original selection now, before any tool can change it.
	// Hashes grant no access: the caller checks the current grant and digest.
	files := make(map[string]string, len(paths))
	for _, rel := range paths {
		if _, ok := files[rel]; ok {
			continue
		}
		if data, err := s.readPluginFile(rel); err == nil {
			files[rel] = awResourceHash(data)
		}
	}
	return files
}

func (r *pluginRun) bindWorkflowFiles(run af.Run) {
	if r == nil || r.session.studioID != run.AgentID || sessionResultOwnerKey(r.session.owner) != run.OwnerID {
		return
	}
	r.files = make(map[string]string, len(run.Files))
	for _, f := range run.Files {
		if strings.HasPrefix(f.Path, "inputs/") && af.SafePath(f.Path) && af.ValidHash(f.SHA256) {
			r.files[f.Path] = f.SHA256
		}
	}
}

var errPluginFileUnavailable = errors.New("插件无权读取该文件")

// Open from the host's trusted base, checking each directory handle against
// the entry we inspected. os.Root alone accepts symlinks to siblings within
// its root; even those must not substitute another upload or conversation.
func (s *Session) readPluginFile(rel string) ([]byte, error) {
	if !af.SafePath(rel) || s.held != "" || s.root == "" || !insideRoot(s.root, s.cwd) {
		return nil, errPluginFileUnavailable
	}
	base := s.mgr.cfg.Cwd
	expected := base
	if s.owner != nil {
		owner, ok := s.mgr.UserRootRel(*s.owner)
		if !ok || !s.owner.Valid() || s.owner.IsRoom() {
			return nil, errPluginFileUnavailable
		}
		expected = filepath.Join(base, owner)
	} else if s.mgr.Isolation() {
		return nil, errPluginFileUnavailable
	}
	if expected != s.root {
		return nil, errPluginFileUnavailable
	}
	name, err := filepath.Rel(base, filepath.Join(s.cwd, filepath.FromSlash(rel)))
	if err != nil || !filepath.IsLocal(name) {
		return nil, errPluginFileUnavailable
	}
	root, err := os.OpenRoot(base)
	if err != nil {
		return nil, errPluginFileUnavailable
	}
	defer func() { root.Close() }()
	parts := strings.Split(filepath.ToSlash(name), "/")
	for _, part := range parts[:len(parts)-1] {
		info, err := root.Lstat(part)
		if err != nil || !info.IsDir() {
			return nil, errPluginFileUnavailable
		}
		child, err := root.OpenRoot(part)
		if err != nil {
			return nil, errPluginFileUnavailable
		}
		root.Close()
		root = child
		if opened, err := root.Stat("."); err != nil || !os.SameFile(info, opened) {
			return nil, errPluginFileUnavailable
		}
	}
	leaf := parts[len(parts)-1]
	info, err := root.Lstat(leaf)
	if err != nil || !info.Mode().IsRegular() || info.Size() > pluginFileLimit {
		return nil, errPluginFileUnavailable
	}
	// Reject a hard link on systems where FileInfo exposes the link count.
	if st := reflect.Indirect(reflect.ValueOf(info.Sys())); st.IsValid() && st.Kind() == reflect.Struct {
		if n := st.FieldByName("Nlink"); n.IsValid() && n.CanUint() && n.Uint() != 1 {
			return nil, errPluginFileUnavailable
		}
	}
	f, err := root.Open(leaf)
	if err != nil {
		return nil, errPluginFileUnavailable
	}
	defer f.Close()
	if opened, err := f.Stat(); err != nil || !os.SameFile(info, opened) {
		return nil, errPluginFileUnavailable
	}
	data, err := io.ReadAll(io.LimitReader(f, pluginFileLimit+1))
	if err != nil || int64(len(data)) != info.Size() {
		return nil, errPluginFileUnavailable
	}
	return data, nil
}
