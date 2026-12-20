package web

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/yosukeno/pogo/memory"
	"github.com/yosukeno/pogo/tools"
)

// memoryAccountRoots discovers even accounts that never opened a conversation
// during this process. Rooms have their own workspace roots as well.
func (m *Manager) memoryAccountRoots() []string {
	roots := []string{m.cfg.Cwd}
	for _, kind := range []string{"users", "rooms"} {
		parent := filepath.Join(m.cfg.Cwd, kind)
		handle, err := tools.OpenDirIn(parent, m.cfg.Cwd, true)
		if err != nil {
			continue
		}
		entries, err := memoryEntries(handle)
		handle.Close()
		if err != nil {
			memoryLog("", fmt.Sprintf("cannot scan memory account roots in %s: %v", parent, err))
			continue
		}
		for _, e := range entries {
			if e.IsDir() {
				roots = append(roots, filepath.Join(parent, e.Name()))
			}
		}
	}
	sort.Strings(roots)
	return roots
}

func memoryEntries(root *os.Root) ([]os.DirEntry, error) {
	f, err := root.Open(".")
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return f.ReadDir(-1)
}

// openMemoryParent opens every ancestor beneath the server root without
// following links (the leaf itself may be a link and is only ever unlinked).
func (m *Manager) openMemoryParent(path string) (*os.Root, error) {
	if !tools.RealAt(m.cfg.Cwd, filepath.Dir(path)) {
		return nil, errMemoryOutside
	}
	return tools.OpenDirIn(filepath.Dir(path), m.cfg.Cwd, true)
}

func (m *Manager) removeAgentMemory(agentID string) {
	if !validAgentDirName(agentID) {
		return
	}
	for _, root := range m.memoryAccountRoots() {
		dir := memory.ProjectDir(filepath.Join(root, "agents", agentID))
		unlock := memory.LockNoteRoot(dir)
		m.forgetReviewedRoot(dir)
		parent, err := m.openMemoryParent(dir)
		if err == nil {
			// Root.RemoveAll never follows a leaf or descendant symlink.
			err = parent.RemoveAll(filepath.Base(dir))
			parent.Close()
		}
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			memoryLog("", fmt.Sprintf("cannot delete Agent memory %s: %v", dir, err))
		}
		unlock()
	}
	// State writers use these same locks and check studio.get before saving.
	m.consolidation.file.Lock()
	defer m.consolidation.file.Unlock()
	m.assistant.mu.Lock()
	defer m.assistant.mu.Unlock()
	for _, path := range m.agentMemorySidecars(map[string]bool{agentID: true}) {
		parent, err := tools.OpenDirIn(filepath.Dir(path), m.cfg.SessionDir, true)
		if err == nil {
			err = parent.Remove(filepath.Base(path))
			parent.Close()
		}
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			memoryLog("", fmt.Sprintf("cannot delete Agent memory state %s: %v", path, err))
		}
		m.assistant.catalogs.Delete(path + "\x00list")
		m.assistant.catalogs.Delete(path + "\x00work")
	}
}

func (m *Manager) agentMemorySidecars(ids map[string]bool) []string {
	base := filepath.Join(m.cfg.SessionDir, "assistant")
	handle, err := tools.OpenDirIn(base, m.cfg.SessionDir, true)
	if err != nil {
		return nil
	}
	defer handle.Close()
	entries, err := memoryEntries(handle)
	if err != nil {
		return nil
	}
	var paths []string
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		if ids == nil {
			// Include sidecars left by an earlier move that backed up memory
			// successfully but could not move its state files.
			dir, err := tools.OpenDirIn(filepath.Join(base, e.Name()), m.cfg.SessionDir, true)
			if err != nil {
				continue
			}
			files, _ := memoryEntries(dir)
			dir.Close()
			for _, file := range files {
				id := memorySidecarAgent(file.Name())
				if id == "" || file.IsDir() {
					continue
				}
				if _, exists := m.studio.get(id); !exists {
					paths = append(paths, filepath.Join(base, e.Name(), file.Name()))
				}
			}
			continue
		}
		for id := range ids {
			for _, suffix := range []string{".memory.json", ".prefs.json"} {
				rel := filepath.Join(e.Name(), id+suffix)
				if _, err := handle.Lstat(rel); err == nil {
					paths = append(paths, filepath.Join(base, rel))
				}
			}
		}
	}
	sort.Strings(paths)
	return paths
}

func memorySidecarAgent(name string) string {
	for _, suffix := range []string{".memory.json", ".prefs.json"} {
		if strings.HasSuffix(name, suffix) {
			id := strings.TrimSuffix(name, suffix)
			if validAgentDirName(id) {
				return id
			}
		}
	}
	return ""
}

// sweepOrphanMemory runs once, after the studio loaded and before background
// work starts. The on-disk layout stays compatible with older releases.
func (m *Manager) sweepOrphanMemory() {
	if m.studio == nil {
		memoryLog("", "memory sweep skipped: studio did not load")
		return
	}
	m.studio.mu.RLock()
	loaded := m.studio.data.Agents != nil
	empty := len(m.studio.data.Agents) == 0
	m.studio.mu.RUnlock()
	if !loaded {
		memoryLog("", "memory sweep skipped: studio did not load")
		return
	}
	// An Agent being deleted (agent_purge.go) has its memory deleted with
	// it when its deletion goes on; it is not an orphan to keep a copy of.
	purging := map[string]bool{}
	if ids, _, err := newAgentPurgeLog(m.cfg.SessionDir).pending(); err == nil {
		for _, id := range ids {
			purging[id] = true
		}
	}
	var dirs []string
	hasMemory := false
	for _, root := range m.memoryAccountRoots() {
		base := filepath.Join(root, "agents")
		handle, err := tools.OpenDirIn(base, m.cfg.Cwd, true)
		if err != nil {
			continue
		}
		entries, _ := memoryEntries(handle)
		handle.Close()
		for _, e := range entries {
			if !e.IsDir() || !validAgentDirName(e.Name()) {
				continue
			}
			dir := memory.ProjectDir(filepath.Join(base, e.Name()))
			parent, err := m.openMemoryParent(dir)
			if err != nil {
				continue
			}
			info, err := parent.Lstat(filepath.Base(dir))
			parent.Close()
			if err != nil || (!info.IsDir() && info.Mode()&os.ModeSymlink == 0) {
				continue
			}
			hasMemory = true
			if _, exists := m.studio.get(e.Name()); !exists && !purging[e.Name()] {
				dirs = append(dirs, dir)
			}
		}
	}
	sidecars := slices.DeleteFunc(m.agentMemorySidecars(nil), func(path string) bool {
		return purging[memorySidecarAgent(filepath.Base(path))]
	})
	if empty && (hasMemory || len(sidecars) > 0) {
		memoryLog("", "memory sweep skipped: studio is empty but memory directories exist")
		return
	}
	if len(dirs) == 0 && len(sidecars) == 0 {
		return
	}
	backup := filepath.Join(m.cfg.SessionDir, "memory-backup", time.Now().Format("20060102-150405"))
	failedIDs := map[string]bool{}
	sort.Strings(dirs)
	for _, dir := range dirs {
		unlock := memory.LockNoteRoot(dir)
		id := filepath.Base(filepath.Dir(filepath.Dir(dir)))
		rel, err := filepath.Rel(m.cfg.Cwd, dir)
		if err == nil && filepath.IsLocal(rel) {
			err = m.moveMemoryBackup(dir, filepath.Join(backup, rel), m.cfg.Cwd)
		}
		if err != nil {
			failedIDs[id] = true
			memoryLog("", fmt.Sprintf("cannot back up orphan memory %s; left in place: %v", dir, err))
		} else {
			memoryLog("", fmt.Sprintf("backed up orphan memory %s to %s", dir, filepath.Join(backup, rel)))
		}
		unlock()
	}
	// Keep the state beside any memory whose move failed; retry it on startup.
	for _, path := range sidecars {
		if failedIDs[memorySidecarAgent(filepath.Base(path))] {
			continue
		}
		rel, err := filepath.Rel(m.cfg.SessionDir, path)
		if err == nil && filepath.IsLocal(rel) {
			err = m.moveMemoryBackup(path, filepath.Join(backup, rel), m.cfg.SessionDir)
		}
		if err != nil {
			memoryLog("", fmt.Sprintf("cannot back up orphan memory state %s; left in place: %v", path, err))
		} else {
			memoryLog("", fmt.Sprintf("backed up orphan memory state %s to %s", path, filepath.Join(backup, rel)))
		}
	}
}

func (m *Manager) moveMemoryBackup(src, dst, trunk string) error {
	return m.moveMemoryBackupWithRename(src, dst, trunk, os.Rename)
}

func (m *Manager) moveMemoryBackupWithRename(src, dst, trunk string, rename func(string, string) error) error {
	parent, err := tools.OpenDirIn(filepath.Dir(src), trunk, true)
	if err != nil {
		return err
	}
	defer parent.Close()
	// Create the destination only for an existing source; never overwrite a
	// previous backup made in the same second.
	if _, err := parent.Lstat(filepath.Base(src)); err != nil {
		return err
	}
	if _, err := os.Lstat(dst); !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("backup destination already exists or is unavailable: %s", dst)
	}
	if err := tools.MkdirAllIn(filepath.Dir(dst), m.cfg.SessionDir, true, 0o700); err != nil {
		return err
	}
	// Rename moves a leaf symlink itself; it never traverses its target.
	if err := rename(src, dst); err == nil {
		return nil
	} else if !errors.Is(err, syscall.EXDEV) {
		return err
	}
	destination, err := tools.OpenDirIn(filepath.Dir(dst), m.cfg.SessionDir, true)
	if err != nil {
		return err
	}
	defer destination.Close()
	stage, err := os.MkdirTemp(filepath.Dir(dst), ".memory-backup-*")
	if err != nil {
		return err
	}
	defer destination.RemoveAll(filepath.Base(stage))
	copy := filepath.Join(stage, "entry")
	if err := copyMemoryBackup(parent, filepath.Base(src), copy); err != nil {
		// A partial copy is discarded; a retry can still move the intact source.
		return err
	}
	if _, err := os.Lstat(copy); errors.Is(err, os.ErrNotExist) {
		// A leaf symlink was skipped, as opposed to one within a copied tree.
		return parent.Remove(filepath.Base(src))
	} else if err != nil {
		return err
	}
	if err := os.Rename(copy, dst); err != nil {
		return err
	}
	return parent.RemoveAll(filepath.Base(src))
}

// copyMemoryBackup follows no links. Links are logged and skipped; any other
// failure leaves the entire source in place.
func copyMemoryBackup(src *os.Root, rel, dst string) error {
	info, err := src.Lstat(rel)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		memoryLog("", "memory backup copy skipped symbolic link: "+filepath.Join(src.Name(), rel))
		return nil
	}
	if info.IsDir() {
		if err := os.Mkdir(dst, info.Mode().Perm()); err != nil {
			return err
		}
		dir, err := tools.OpenDirIn(filepath.Join(src.Name(), rel), src.Name(), true)
		if err != nil {
			return err
		}
		defer dir.Close()
		entries, err := memoryEntries(dir)
		if err != nil {
			return err
		}
		var failures []error
		for _, entry := range entries {
			if err := copyMemoryBackup(dir, entry.Name(), filepath.Join(dst, entry.Name())); err != nil {
				failures = append(failures, err)
			}
		}
		if len(failures) > 0 {
			return errors.Join(failures...)
		}
		return os.Chtimes(dst, info.ModTime(), info.ModTime())
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("memory backup requires a regular file: %s", rel)
	}
	in, err := src.Open(rel)
	if err != nil {
		return err
	}
	defer in.Close()
	actual, err := in.Stat()
	if err != nil || !actual.Mode().IsRegular() || !os.SameFile(info, actual) {
		return fmt.Errorf("memory backup source changed: %s", rel)
	}
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, info.Mode().Perm())
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	if err == nil {
		err = out.Sync()
	}
	if closeErr := out.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Chtimes(dst, info.ModTime(), info.ModTime())
	}
	return err
}
