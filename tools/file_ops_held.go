//go:build unix

package tools

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
)

// heldOps is fileOps beneath directory handles (os.Root).
//
// Every operation starts as the path guard does: the path is made canonical
// (links followed as far as it exists) and must lie in one of the directories
// this execution may use. Then it is not opened by that path. It is opened
// beneath a handle on that directory, the anchor, as the canonical path
// relative to it. A canonical path has no link left in it, so beneath the
// handle it leads where the look said, unless something on the way was
// changed in between, and then the system decides: a link that stays beneath
// the anchor is followed, which changes nothing about what the guard lets
// this execution reach, and one that leads out of it is refused. There is no
// moment between a look and an open in which a swapped directory leads the
// open somewhere the look did not see.
//
// The anchor is the widest directory this execution may use that holds the
// path: the working directory, a memory directory, in full access the whole
// account workspace. Not the account workspace whenever the path is inside
// it: a link swapped in that leads beside the working directory, to another
// Agent's files or the account's own, is the same account's but not this
// execution's, and is refused like one that leads out of the account.
//
// An anchor inside the account workspace (FileAccess.Root) is opened from a
// handle on the workspace, one name at a time, and a name that is a link, or
// became one between its look and its open, is refused: the anchor is
// canonical too, so a link on the way to it is one put there since. That is
// the tree a conversation's commands can write in, so its inside cannot be
// trusted to hold still; the path to it is the operator's. A directory
// outside it (a skill, the spill directory, a deployment's read root, or
// without accounts a project or memory directory the operator linked
// elsewhere) is opened by its path: commands cannot write on the way to it.
//
// Because the path given is resolved before it is opened, a link in it works
// as it did by path, an absolute one included: os.Root never sees it.
type heldOps struct {
	allowed []string            // canonical: the working directory, then this execution's roots
	trunk   string              // canonical account workspace, "" where there is none
	roots   map[string]*os.Root // anchors (and the trunk), by canonical path
	// refused, when set, is the answer to everything: a conversation held to
	// a workspace whose working directory no longer leads into it.
	refused error
}

func newHeldOps(cwd string, roots []string, access *FileAccess) fileOps {
	if !filepath.IsAbs(cwd) {
		return nil
	}
	h := &heldOps{allowed: append([]string{canonical(filepath.Clean(cwd))}, roots...), roots: map[string]*os.Root{}}
	if access != nil && filepath.IsAbs(access.Root) {
		h.trunk = canonical(filepath.Clean(access.Root))
	}
	// The working directory is looked at afresh here, a moment after the
	// tool's own check that it is inside the workspace (FileAccess.confine),
	// and it is itself inside the tree commands write in. Whatever it has
	// become in between, a held conversation gets no anchor outside its
	// workspace: only a directory that is not held to one may be its own
	// anchor (the operator's linked project, where there are no accounts).
	if access != nil && access.Confine && (h.trunk == "" || !within(h.allowed[0], h.trunk)) {
		h.refused = ErrWorkspaceOutside
	}
	return h
}

// errLeftTheRoots is the refusal of a path the guard passed and that no longer
// leads into any directory this execution may use: it was changed in between.
var errLeftTheRoots = errors.New("the path no longer leads inside the working directory or its roots; nothing was opened")

// place finds where path is to be opened: a handle and the name beneath it.
func (h *heldOps) place(op, path string) (*os.Root, string, error) {
	return h.placeIn(op, path, false, 0)
}

// placeIn is place; with create, an anchor that does not exist yet is made,
// as os.MkdirAll would make it, before it is opened.
func (h *heldOps) placeIn(op, path string, create bool, perm fs.FileMode) (*os.Root, string, error) {
	if h.refused != nil {
		return nil, "", h.refused
	}
	real := canonical(filepath.Clean(path))
	anchor, rel := "", ""
	for _, dir := range h.allowed {
		if !within(real, dir) || (anchor != "" && len(dir) >= len(anchor)) {
			continue
		}
		if r, ok := beneath(dir, real); ok {
			anchor, rel = dir, r
		}
	}
	if anchor == "" {
		return nil, "", &fs.PathError{Op: op, Path: path, Err: errLeftTheRoots}
	}
	// The look is over; what follows opens.
	probeFileOp(op, path)
	root, err := h.root(anchor, create, perm)
	if errors.Is(err, syscall.ENOTDIR) && rel == "." {
		// A root that is one file (a kept legacy result): from its directory.
		anchor, rel = filepath.Dir(anchor), filepath.Base(anchor)
		root, err = h.root(anchor, false, 0)
	}
	if err != nil {
		var pe *fs.PathError
		if create && errors.As(err, &pe) && pe.Op == "mkdir" {
			// os.MkdirAll names the directory it could not make.
			return nil, "", err
		}
		return nil, "", &fs.PathError{Op: op, Path: path, Err: innerErr(err)}
	}
	return root, rel, nil
}

// innerErr is what failed, without the operation and name around it.
func innerErr(err error) error {
	var pe *fs.PathError
	if errors.As(err, &pe) {
		return pe.Err
	}
	return err
}

// beneath is real as a name under anchor. within has already said it is
// inside; on a volume that folds case the two may be spelled differently.
func beneath(anchor, real string) (string, bool) {
	if rel, err := filepath.Rel(anchor, real); err == nil && (rel == "." || filepath.IsLocal(rel)) {
		return rel, true
	}
	if len(real) >= len(anchor) && strings.EqualFold(real[:len(anchor)], anchor) {
		if rel := strings.TrimLeft(real[len(anchor):], string(os.PathSeparator)); rel == "" {
			return ".", true
		} else if filepath.IsLocal(rel) {
			return rel, true
		}
	}
	return "", false
}

// root is the handle on anchor, opened once per execution: from the account
// workspace's handle when anchor is inside it (openBeneath), by its path
// when it is not.
func (h *heldOps) root(anchor string, create bool, perm fs.FileMode) (*os.Root, error) {
	if root, ok := h.roots[anchor]; ok {
		return root, nil
	}
	var root *os.Root
	var err error
	if rel, ok := h.inTrunk(anchor); ok && rel == "." {
		return h.trunkRoot()
	} else if ok {
		top, terr := h.trunkRoot()
		if terr != nil {
			return nil, terr
		}
		root, err = openBeneath(top, h.trunk, rel, create, perm)
	} else {
		if create {
			if _, serr := os.Stat(anchor); errors.Is(serr, fs.ErrNotExist) {
				if err := os.MkdirAll(anchor, perm); err != nil {
					return nil, err
				}
			}
		}
		root, err = os.OpenRoot(anchor)
	}
	if err != nil {
		return nil, err
	}
	h.roots[anchor] = root
	return root, nil
}

// inTrunk is dir as a name beneath the account workspace, when it is inside.
func (h *heldOps) inTrunk(dir string) (string, bool) {
	if h.trunk == "" || !within(dir, h.trunk) {
		return "", false
	}
	return beneath(h.trunk, dir)
}

func (h *heldOps) trunkRoot() (*os.Root, error) {
	if root, ok := h.roots[h.trunk]; ok {
		return root, nil
	}
	root, err := os.OpenRoot(h.trunk)
	if err != nil {
		return nil, err
	}
	h.roots[h.trunk] = root
	return root, nil
}

// openBeneath opens dir, rel beneath the handle top (on topPath), one name at
// a time, and refuses where a name is a link or became one between its look
// and its open: dir is canonical, so a link on the way is one put there since
// the look. With create, a name that does not exist is made with perm first,
// as os.MkdirAll makes it, and an error names the directory it was making.
func openBeneath(top *os.Root, topPath, rel string, create bool, perm fs.FileMode) (*os.Root, error) {
	if rel == "." {
		return top.OpenRoot(".")
	}
	cur, at := top, topPath
	for _, name := range strings.Split(rel, string(os.PathSeparator)) {
		at = filepath.Join(at, name)
		next, err := openOneBeneath(cur, at, name, create, perm)
		if cur != top {
			_ = cur.Close()
		}
		if err != nil {
			return nil, err
		}
		cur = next
	}
	return cur, nil
}

func openOneBeneath(dir *os.Root, at, name string, create bool, perm fs.FileMode) (*os.Root, error) {
	before, err := dir.Lstat(name)
	if create && errors.Is(err, fs.ErrNotExist) {
		if err := dir.Mkdir(name, perm); err != nil && !errors.Is(err, fs.ErrExist) {
			return nil, &fs.PathError{Op: "mkdir", Path: at, Err: innerErr(err)}
		}
		before, err = dir.Lstat(name)
	}
	switch {
	case err != nil:
		return nil, &fs.PathError{Op: "lstat", Path: at, Err: innerErr(err)}
	case before.Mode()&fs.ModeSymlink != 0:
		return nil, &fs.PathError{Op: "open", Path: at, Err: errLeftTheRoots}
	case !before.IsDir():
		op := "open"
		if create {
			op = "mkdir"
		}
		return nil, &fs.PathError{Op: op, Path: at, Err: syscall.ENOTDIR}
	}
	next, err := dir.OpenRoot(name)
	if err != nil {
		return nil, &fs.PathError{Op: "open", Path: at, Err: innerErr(err)}
	}
	// What was opened is what was looked at: a directory moved in its place
	// in between, or a link the open followed, is another one.
	if after, err := next.Stat("."); err != nil || !os.SameFile(before, after) {
		_ = next.Close()
		return nil, &fs.PathError{Op: "open", Path: at, Err: errLeftTheRoots}
	}
	return next, nil
}

func (h *heldOps) Close() {
	for anchor, root := range h.roots {
		_ = root.Close()
		delete(h.roots, anchor)
	}
}

// shownErr gives an error from beneath a handle the shape the same failure
// has by path: the standard library's name for the operation, and the path
// the tool asked about instead of a name relative to the handle.
func shownErr(err error, op, path string) error {
	pe, ok := err.(*fs.PathError)
	if !ok {
		return err
	}
	switch pe.Op {
	case "read", "write", "readdirent", "fdopendir", "close":
		op = pe.Op
	}
	return &fs.PathError{Op: op, Path: path, Err: pe.Err}
}

// namedInfo reports the name the tool asked about: beneath a handle the
// anchor itself is ".".
type namedInfo struct {
	fs.FileInfo
	name string
}

func (n namedInfo) Name() string { return n.name }

// shownFile gives an open file the name the tool asked about, so that a
// failure while reading it names that path, as it does by path.
func shownFile(f *os.File, path string) *os.File {
	if f.Name() == path {
		return f
	}
	// A duplicate must not be inherited by a command started meanwhile.
	syscall.ForkLock.RLock()
	fd, err := syscall.Dup(int(f.Fd()))
	if err == nil {
		syscall.CloseOnExec(fd)
	}
	syscall.ForkLock.RUnlock()
	if err != nil {
		return f
	}
	_ = f.Close()
	return os.NewFile(uintptr(fd), path)
}

func (h *heldOps) Open(path string) (*os.File, error) {
	root, rel, err := h.place("open", path)
	if err != nil {
		return nil, err
	}
	f, err := root.Open(rel)
	if err != nil {
		return nil, shownErr(err, "open", path)
	}
	return shownFile(f, path), nil
}

func (h *heldOps) OpenFile(path string, flag int, perm fs.FileMode) (*os.File, error) {
	root, rel, err := h.place("open", path)
	if err != nil {
		return nil, err
	}
	f, err := root.OpenFile(rel, flag, perm)
	if err != nil {
		return nil, shownErr(err, "open", path)
	}
	return shownFile(f, path), nil
}

// placeName is place for the directory that holds path, with path's last
// name kept as it is: what Lstat, Remove, Mkdir and Rename act on is that
// name, a link included, never what it leads to.
func (h *heldOps) placeName(op, path string) (*os.Root, string, error) {
	path = filepath.Clean(path)
	name := filepath.Base(path)
	if name == "." || name == ".." || name == string(os.PathSeparator) {
		return nil, "", &fs.PathError{Op: op, Path: path, Err: syscall.EINVAL}
	}
	root, dir, err := h.place(op, filepath.Dir(path))
	if err != nil {
		return nil, "", err
	}
	return root, filepath.Join(dir, name), nil
}

func (h *heldOps) Lstat(path string) (fs.FileInfo, error) {
	root, rel, err := h.placeName("lstat", path)
	if err != nil {
		return nil, err
	}
	info, err := root.Lstat(rel)
	if err != nil {
		return nil, shownErr(err, "lstat", path)
	}
	return namedInfo{info, filepath.Base(path)}, nil
}

func (h *heldOps) Remove(path string) error {
	root, rel, err := h.placeName("remove", path)
	if err != nil {
		return err
	}
	return shownErr(root.Remove(rel), "remove", path)
}

func (h *heldOps) Mkdir(path string, perm fs.FileMode) error {
	root, rel, err := h.placeName("mkdir", path)
	if err != nil {
		return err
	}
	return shownErr(root.Mkdir(rel, perm), "mkdir", path)
}

func (h *heldOps) Rename(oldpath, newpath string) error {
	if filepath.Dir(filepath.Clean(oldpath)) != filepath.Dir(filepath.Clean(newpath)) {
		return &os.LinkError{Op: "rename", Old: oldpath, New: newpath, Err: syscall.EXDEV}
	}
	root, rel, err := h.placeName("rename", newpath)
	if err != nil {
		return err
	}
	if err := root.Rename(filepath.Join(filepath.Dir(rel), filepath.Base(oldpath)), rel); err != nil {
		inner := err
		if le, ok := err.(*os.LinkError); ok {
			inner = le.Err
		}
		return &os.LinkError{Op: "rename", Old: oldpath, New: newpath, Err: inner}
	}
	return nil
}

func (h *heldOps) Stat(path string) (fs.FileInfo, error) {
	root, rel, err := h.place("stat", path)
	if err != nil {
		return nil, err
	}
	info, err := root.Stat(rel)
	if err != nil {
		return nil, shownErr(err, "stat", path)
	}
	return namedInfo{info, filepath.Base(path)}, nil
}

// heldReadDir is os.ReadDir beneath a handle: every entry, sorted by name.
func heldReadDir(root *os.Root, rel, path string) ([]fs.DirEntry, error) {
	f, err := root.Open(rel)
	if err != nil {
		return nil, shownErr(err, "open", path)
	}
	defer f.Close()
	entries, err := f.ReadDir(-1)
	slices.SortFunc(entries, func(a, b fs.DirEntry) int { return strings.Compare(a.Name(), b.Name()) })
	return entries, shownErr(err, "open", path)
}

func (h *heldOps) ReadDir(path string) ([]fs.DirEntry, error) {
	root, rel, err := h.place("open", path)
	if err != nil {
		return nil, err
	}
	return heldReadDir(root, rel, path)
}

func (h *heldOps) ReadFile(path string) ([]byte, error) {
	root, rel, err := h.place("open", path)
	if err != nil {
		return nil, err
	}
	data, err := root.ReadFile(rel)
	return data, shownErr(err, "open", path)
}

func (h *heldOps) WriteFile(path string, data []byte, perm fs.FileMode) error {
	root, rel, err := h.place("open", path)
	if err != nil {
		return err
	}
	// os.WriteFile: truncated in place, created when missing.
	f, err := root.OpenFile(rel, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, perm)
	if err != nil {
		return shownErr(err, "open", path)
	}
	_, err = f.Write(data)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	return shownErr(err, "write", path)
}

func (h *heldOps) MkdirAll(path string, perm fs.FileMode) error {
	// An allowed directory that does not exist yet (a memory directory before
	// its first note) is made too, as by path.
	root, rel, err := h.placeIn("mkdir", path, true, perm)
	if err != nil {
		return err
	}
	return heldMkdirAll(root, rel, perm)
}

// heldMkdirAll is os.MkdirAll step for step, so that it fails where that
// fails and with the same error; a directory it names is spelled from the
// anchor.
func heldMkdirAll(root *os.Root, rel string, perm fs.FileMode) error {
	shown := filepath.Join(root.Name(), rel)
	if dir, err := root.Stat(rel); err == nil {
		if dir.IsDir() {
			return nil
		}
		return &fs.PathError{Op: "mkdir", Path: shown, Err: syscall.ENOTDIR}
	}
	if parent := filepath.Dir(rel); parent != rel && parent != "." {
		if err := heldMkdirAll(root, parent, perm); err != nil {
			return err
		}
	}
	if err := root.Mkdir(rel, perm); err != nil {
		if dir, statErr := root.Lstat(rel); statErr == nil && dir.IsDir() {
			return nil
		}
		return shownErr(err, "mkdir", shown)
	}
	return nil
}

// heldEntry is a directory entry a walk beneath a handle found. What it says
// about itself, and its content, come through the handle.
type heldEntry struct {
	fs.DirEntry
	root  *os.Root
	rel   string
	shown string
}

func (e heldEntry) Info() (fs.FileInfo, error) {
	info, err := e.root.Lstat(e.rel)
	if err != nil {
		return nil, shownErr(err, "lstat", e.shown)
	}
	return namedInfo{info, e.DirEntry.Name()}, nil
}

func (e heldEntry) open() (*os.File, error) {
	probeFileOp("open", e.shown)
	f, err := e.root.Open(e.rel)
	if err != nil {
		return nil, shownErr(err, "open", e.shown)
	}
	return shownFile(f, e.shown), nil
}

// WalkDir is filepath.WalkDir, call for call, with the directories read
// beneath the handle and the paths reported as they are spelled from root.
func (h *heldOps) WalkDir(root string, fn fs.WalkDirFunc) error {
	// filepath.WalkDir looks at its root without following it, so a search
	// path that is itself a link is reported as the link and nothing under
	// it. Only what kind of thing the name is gets asked by path here;
	// whatever is read comes through the handle.
	info, err := os.Lstat(root)
	switch {
	case err != nil:
		err = fn(root, nil, err)
	case !info.IsDir():
		err = fn(root, fs.FileInfoToDirEntry(info), nil)
	default:
		d := fs.FileInfoToDirEntry(info)
		if osRoot, rel, perr := h.place("open", root); perr != nil {
			if err = fn(root, d, nil); err == nil {
				err = fn(root, d, perr)
			}
		} else {
			err = h.walk(osRoot, rel, root, d, fn)
		}
	}
	if err == filepath.SkipDir || err == filepath.SkipAll {
		return nil
	}
	return err
}

func (h *heldOps) walk(root *os.Root, rel, shown string, d fs.DirEntry, fn fs.WalkDirFunc) error {
	if err := fn(shown, d, nil); err != nil || !d.IsDir() {
		if err == filepath.SkipDir && d.IsDir() {
			err = nil
		}
		return err
	}
	entries, err := heldReadDir(root, rel, shown)
	if err != nil {
		// A second call, to report the directory that could not be read.
		if err = fn(shown, d, err); err != nil {
			if err == filepath.SkipDir && d.IsDir() {
				err = nil
			}
			return err
		}
	}
	for _, entry := range entries {
		childRel, childShown := filepath.Join(rel, entry.Name()), filepath.Join(shown, entry.Name())
		child := heldEntry{DirEntry: entry, root: root, rel: childRel, shown: childShown}
		if err := h.walk(root, childRel, childShown, child, fn); err != nil {
			if err == filepath.SkipDir {
				break
			}
			return err
		}
	}
	return nil
}

// beneathTrunk is where dir is to be opened from: trunk's handle, its
// canonical path, and dir's canonical path beneath it; or no handle for a dir
// outside trunk that is not held (opened by its path).
func beneathTrunk(dir, trunk string, held bool) (*os.Root, string, string, error) {
	if trunk != "" && filepath.IsAbs(trunk) {
		top, real := canonical(filepath.Clean(trunk)), canonical(filepath.Clean(dir))
		if rel, ok := beneath(top, real); ok && within(real, top) {
			root, err := os.OpenRoot(top)
			if err != nil {
				return nil, "", "", err
			}
			return root, top, rel, nil
		}
	}
	if held {
		return nil, "", "", ErrWorkspaceOutside
	}
	return nil, "", "", nil
}

func openDirBeneath(dir, trunk string, held bool) (*os.Root, error) {
	top, topPath, rel, err := beneathTrunk(dir, trunk, held)
	if err != nil {
		return nil, err
	}
	probeFileOp("open", dir)
	if top == nil {
		return os.OpenRoot(dir)
	}
	defer top.Close()
	opened, err := openBeneath(top, topPath, rel, false, 0)
	if err != nil {
		return nil, &fs.PathError{Op: "open", Path: dir, Err: innerErr(err)}
	}
	return opened, nil
}

func mkdirAllBeneath(dir, trunk string, held bool, perm fs.FileMode) error {
	top, topPath, rel, err := beneathTrunk(dir, trunk, held)
	if err != nil {
		return err
	}
	probeFileOp("mkdir", dir)
	if top == nil {
		return os.MkdirAll(dir, perm)
	}
	defer top.Close()
	made, err := openBeneath(top, topPath, rel, true, perm)
	if err != nil {
		return err
	}
	return made.Close()
}
