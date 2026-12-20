package projectgit

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"sort"
	"strings"

	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/filemode"
	"github.com/go-git/go-git/v5/plumbing/format/gitignore"
	"github.com/go-git/go-git/v5/plumbing/format/index"
)

const maxBlob = 32 << 20
const maxScanBytes = 256 << 20
const maxListed = 1000

type snapshot struct {
	state                 State
	head, staged, working files
	protectedHead         files
	index                 *index.Index
	rewritable            bool
	conflicts             map[string]bool
}

func (r *repo) snapshot() (*snapshot, error) {
	r.trackedSystem, r.possibleUploads = map[string]bool{}, map[string]bool{}
	protected := files{}
	h, err := r.commitFiles(r.head, protected)
	if err != nil {
		return nil, err
	}
	idx, rewritable, err := r.readIndex()
	if err != nil {
		return nil, err
	}
	s := &snapshot{head: h, protectedHead: protected, staged: files{}, working: files{}, index: idx, rewritable: rewritable, conflicts: map[string]bool{}}
	s.state.Changes = []Change{}
	s.state.ProtectedTracked = len(protected) != 0
	if r.branch != "" {
		s.state.Branch = r.branch.Short()
	}
	if !r.head.IsZero() {
		s.state.Head = r.head.String()
	}
	trackedDirs := map[string]bool{}
	for _, e := range idx.Entries {
		class, err := r.classify(e.Name)
		if err != nil {
			return nil, err
		}
		r.track(e.Name)
		if class == invalidPath || e.Hash.IsZero() || (class == projectPath && e.SkipWorktree) {
			return nil, ErrUnsupported
		}
		switch e.Mode {
		case filemode.Regular, filemode.Executable, filemode.Symlink:
		default:
			return nil, ErrUnsupported
		}
		if e.Stage != 0 || (class == projectPath && e.IntentToAdd) {
			s.conflicts[e.Name] = true
			s.state.HasConflicts = true
		}
		// Keep the original index entry when another file is committed.
		// Protected worktree content never participates in hashing or review.
		if class == protectedPath {
			s.state.ProtectedTracked = true
			continue
		}
		s.staged[e.Name] = entry{e.Mode, e.Hash}
		for parent := path.Dir(e.Name); parent != "."; parent = path.Dir(parent) {
			trackedDirs[parent] = true
		}
	}
	r.inventoryReady = true
	patterns, err := r.patterns(r.meta, "info/exclude", "", nil)
	if err != nil {
		return nil, err
	}
	entries := 0
	var total int64
	var walk func(*os.Root, string, []gitignore.Pattern, int) error
	walk = func(dir *os.Root, prefix string, inherited []gitignore.Pattern, level int) error {
		if level > 64 {
			return ErrTooLarge
		}
		pats, err := r.patterns(dir, ".gitignore", prefix, inherited)
		if err != nil {
			return err
		}
		matcher := gitignore.NewMatcher(pats)
		items, err := (readFS{dir, r.ctx}).ReadDir(".")
		if err != nil {
			return err
		}
		for _, fi := range items {
			if err := r.ctx.Err(); err != nil {
				return err
			}
			name := path.Join(prefix, fi.Name())
			class, err := r.classify(name)
			if err != nil {
				return err
			}
			if class != projectPath {
				continue
			}
			entries++
			if entries > maxEntries {
				return ErrTooLarge
			}
			_, tracked := s.staged[name]
			if !tracked && !trackedDirs[name] && matcher.Match(strings.Split(name, "/"), fi.IsDir()) {
				continue
			}
			if fi.IsDir() {
				child, err := dir.OpenRoot(fi.Name())
				if err != nil {
					return err
				}
				err = func() error {
					defer child.Close()
					pinned, err := child.Stat(".")
					if err != nil {
						return err
					}
					if !os.SameFile(fi, pinned) {
						return ErrConflict
					}
					if _, err := child.Lstat(".git"); err == nil {
						if trackedDirs[name] {
							return ErrUnsupported
						}
						return nil
					} else if !errors.Is(err, fs.ErrNotExist) {
						return err
					}
					return walk(child, name, pats, level+1)
				}()
				if err != nil {
					return err
				}
				continue
			}
			if !fi.Mode().IsRegular() && fi.Mode()&os.ModeSymlink == 0 {
				if tracked {
					return ErrUnsupported
				}
				continue
			}
			total += fi.Size()
			if fi.Size() > maxBlob || total > maxScanBytes {
				return ErrTooLarge
			}
			item, _, err := r.workFile(dir, fi.Name(), fi, false)
			if err != nil {
				return err
			}
			item = r.workMode(item, s.staged[name])
			s.working[name] = item
		}
		return nil
	}
	if err := walk(r.dir, "", patterns, 0); err != nil {
		return nil, err
	}
	all := map[string]bool{}
	for _, source := range []files{h, s.staged, s.working} {
		for p := range source {
			all[p] = true
		}
	}
	names := make([]string, 0, len(all))
	for name := range all {
		names = append(names, name)
	}
	sort.Strings(names)
	revision := sha256.New()
	fmt.Fprintf(revision, "%s\x00%s\x00", r.branch, r.head)
	for _, name := range names {
		old, st, work := h[name], s.staged[name], s.working[name]
		x, y := statusCode(old, st), statusCode(st, work)
		if st.mode == 0 && work.mode != 0 && old.mode == 0 {
			x, y = "?", "?"
		}
		if s.conflicts[name] {
			x, y = "U", "U"
		}
		if x == " " && y == " " {
			continue
		}
		fmt.Fprintf(revision, "%s\x00%s%s:%o:%s:%o:%s:%o:%s\x00", name, x, y, old.mode, old.hash, st.mode, st.hash, work.mode, work.hash)
		if len(s.state.Changes) < maxListed {
			s.state.Changes = append(s.state.Changes, Change{Path: name, Index: x, Worktree: y, Combined: statusCode(old, work)})
		} else {
			s.state.Truncated = true
		}
	}
	s.state.Revision = hex.EncodeToString(revision.Sum(nil))
	return s, nil
}
func (r *repo) workMode(work, staged entry) entry {
	if !r.filemode && (work.mode == filemode.Regular || work.mode == filemode.Executable) {
		work.mode = filemode.Regular
		if staged.mode == filemode.Executable {
			work.mode = filemode.Executable
		}
	}
	return work
}
func statusCode(old, new entry) string {
	switch {
	case old == new:
		return " "
	case old.mode == 0:
		return "A"
	case new.mode == 0:
		return "D"
	case (old.mode == filemode.Symlink) != (new.mode == filemode.Symlink):
		return "T"
	default:
		return "M"
	}
}

func (r *repo) patterns(dir *os.Root, name, prefix string, inherited []gitignore.Pattern) ([]gitignore.Pattern, error) {
	fi, err := dir.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) {
		return inherited, nil
	}
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return inherited, nil
	}
	if fi.Size() > 128<<10 {
		return nil, ErrTooLarge
	}
	f, err := (readFS{dir, r.ctx}).Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, (128<<10)+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > 128<<10 {
		return nil, ErrTooLarge
	}
	result := inherited[:len(inherited):len(inherited)]
	var domain []string
	if prefix != "" {
		domain = strings.Split(prefix, "/")
	}
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSuffix(line, "\r")
		if line != "" && line[0] != '#' {
			result = append(result, gitignore.ParsePattern(line, domain))
			if len(result) > 4096 {
				return nil, ErrTooLarge
			}
		}
	}
	return result, nil
}

// Hash exactly the bytes captured for the commit. A symlink contributes its
// link text, including a dangling target, just as it does in native Git.
func (r *repo) workFile(dir *os.Root, name string, fi fs.FileInfo, keep bool) (entry, []byte, error) {
	if fi.Mode()&os.ModeSymlink != 0 {
		target, err := dir.Readlink(name)
		if err != nil {
			return entry{}, nil, err
		}
		data := []byte(target)
		return entry{filemode.Symlink, plumbing.ComputeHash(plumbing.BlobObject, data)}, data, nil
	}
	if !fi.Mode().IsRegular() {
		return entry{}, nil, ErrUnsupported
	}
	if fi.Size() > maxBlob {
		return entry{}, nil, ErrTooLarge
	}
	f, err := (readFS{dir, r.ctx}).Open(name)
	if err != nil {
		return entry{}, nil, err
	}
	defer f.Close()
	before, err := dir.Lstat(name)
	if err != nil {
		return entry{}, nil, err
	}
	if !os.SameFile(fi, before) {
		return entry{}, nil, ErrConflict
	}
	hash := plumbing.NewHasher(plumbing.BlobObject, fi.Size())
	var buf bytes.Buffer
	var sink io.Writer = &hash
	if keep {
		sink = io.MultiWriter(sink, &buf)
	}
	n, err := io.Copy(sink, io.LimitReader(f, fi.Size()+1))
	if err != nil {
		return entry{}, nil, err
	}
	if n != fi.Size() {
		return entry{}, nil, ErrConflict
	}
	mode := filemode.Regular
	if fi.Mode().Perm()&0100 != 0 {
		mode = filemode.Executable
	}
	return entry{mode, hash.Sum()}, buf.Bytes(), nil
}

// Re-open each ancestor as a directory and reject symlink traversal on a path
// selected earlier. Writes never use a worktree pathname.
func (r *repo) selectedFile(name string) (entry, []byte, error) {
	return r.selectedFileLimit(name, maxBlob)
}

func (r *repo) selectedFileLimit(name string, limit int64) (entry, []byte, error) {
	dir := r.dir
	var child *os.Root
	defer func() {
		if child != nil {
			child.Close()
		}
	}()
	parts := strings.Split(name, "/")
	for _, part := range parts[:len(parts)-1] {
		fi, err := dir.Lstat(part)
		if err != nil {
			return entry{}, nil, err
		}
		if !fi.IsDir() {
			return entry{}, nil, ErrConflict
		}
		next, err := dir.OpenRoot(part)
		if err != nil {
			return entry{}, nil, err
		}
		current, err := next.Stat(".")
		if err != nil || !os.SameFile(fi, current) {
			next.Close()
			return entry{}, nil, ErrConflict
		}
		if child != nil {
			child.Close()
		}
		dir, child = next, next
	}
	base := parts[len(parts)-1]
	fi, err := dir.Lstat(base)
	if err != nil {
		return entry{}, nil, err
	}
	if fi.Size() > limit {
		return entry{}, nil, ErrTooLarge
	}
	return r.workFile(dir, base, fi, true)
}
