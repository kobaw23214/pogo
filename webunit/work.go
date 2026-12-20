package webunit

import (
	"context"
	"errors"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sync"
	"time"
)

// A version runs from a directory: the manager reads it when a generation is
// started and for as long as a build may still ask for its source, over a
// restart of the host included. Each order gets a directory of its own, with
// the content flushed to the disk before the order is given, and it stays
// until nothing of the unit is being built or started.

func (s *Store) workRoot() string { return filepath.Join(s.dir, "work") }

var workName = regexp.MustCompile(`^wu_[a-z0-9]+$`)

// materialize lays a version out as a directory. It is removed with dropWork
// once it is not needed.
func (s *Store) materialize(ctx context.Context, unit string, tree Tree) (string, error) {
	if !workName.MatchString(unit) {
		return "", notFound()
	}
	parent := filepath.Join(s.workRoot(), unit)
	if err := os.MkdirAll(parent, 0o700); err != nil {
		return "", err
	}
	dir, err := os.MkdirTemp(parent, "v-")
	if err != nil {
		return "", err
	}
	done := false
	defer func() {
		if !done {
			_ = os.RemoveAll(dir)
		}
	}()
	root, err := os.OpenRoot(dir)
	if err != nil {
		return "", err
	}
	defer root.Close()
	dirs := map[string]bool{".": true}
	for _, f := range tree {
		for d := path.Dir(f.Path); !dirs[d]; d = path.Dir(d) {
			dirs[d] = true
		}
	}
	for d := range dirs {
		if d != "." {
			if err = root.MkdirAll(filepath.FromSlash(d), 0o755); err != nil {
				return "", err
			}
		}
	}
	err = each(ctx, tree, func(f File) error { return s.lay(ctx, root, f) })
	if err != nil {
		return "", err
	}
	for d := range dirs {
		if err = syncDir(filepath.Join(dir, filepath.FromSlash(d))); err != nil {
			return "", err
		}
	}
	if err = errors.Join(syncDir(parent), syncDir(s.workRoot())); err != nil {
		return "", err
	}
	done = true
	return dir, nil
}

// lay writes one file of a version, with its time and whether it is
// executable: a build needs both.
func (s *Store) lay(ctx context.Context, root *os.Root, f File) error {
	mode := os.FileMode(0o644)
	if f.Exec {
		mode = 0o755
	}
	name := filepath.FromSlash(f.Path)
	out, err := root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	if err = s.objects.copyTo(ctx, out, f); err == nil {
		err = out.Chmod(mode) // whatever the umask made of it
	}
	if err == nil {
		err = out.Sync()
	}
	if closeErr := out.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = root.Chtimes(name, f.Time, f.Time)
	}
	return err
}

// dropWork removes every directory of a unit but the ones that are kept.
func (s *Store) dropWork(unit string, keep ...string) {
	if !workName.MatchString(unit) {
		return
	}
	parent := filepath.Join(s.workRoot(), unit)
	entries, err := os.ReadDir(parent)
	if err != nil {
		return
	}
	left := false
	for _, entry := range entries {
		dir := filepath.Join(parent, entry.Name())
		kept := false
		for _, k := range keep {
			kept = kept || k == dir
		}
		if kept || os.RemoveAll(dir) != nil {
			left = true
		}
	}
	if !left {
		_ = os.Remove(parent)
	}
}

// removeDir removes one directory of a unit.
func (s *Store) removeDir(unit, dir string) {
	parent := filepath.Join(s.workRoot(), unit)
	if workName.MatchString(unit) && filepath.Dir(dir) == parent {
		_ = os.RemoveAll(dir)
		_ = os.Remove(parent) // if it was the last
	}
}

// hasWork reports that a unit has a directory.
func (s *Store) hasWork(unit string) bool {
	_, err := os.Stat(filepath.Join(s.workRoot(), unit))
	return workName.MatchString(unit) && err == nil
}

// workUnits lists the units that have directories.
func (s *Store) workUnits() []string {
	entries, err := os.ReadDir(s.workRoot())
	if err != nil {
		return nil
	}
	units := []string{}
	for _, entry := range entries {
		if entry.IsDir() && workName.MatchString(entry.Name()) {
			units = append(units, entry.Name())
		}
	}
	return units
}

// unitLocks gives each unit its turn: what changes what a unit runs is done
// one thing at a time, and waiting for it ends with the request.
type unitLocks struct {
	mu   sync.Mutex
	held map[string]chan struct{}
}

func (l *unitLocks) lock(ctx context.Context, unit string) (unlock func(), err error) {
	for {
		l.mu.Lock()
		if l.held == nil {
			l.held = map[string]chan struct{}{}
		}
		busy := l.held[unit]
		if busy == nil {
			done := make(chan struct{})
			l.held[unit] = done
			l.mu.Unlock()
			return func() {
				l.mu.Lock()
				delete(l.held, unit)
				l.mu.Unlock()
				close(done)
			}, nil
		}
		l.mu.Unlock()
		select {
		case <-busy:
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(time.Minute):
			return nil, fail(CodeUnitBusy, "something else is being done with this service; try again in a moment")
		}
	}
}
