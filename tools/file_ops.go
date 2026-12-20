package tools

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// fileOps is how the six file tools touch the filesystem once the path guard
// (resolve) has passed a path. Paths are the ones resolve returns: absolute,
// as the model spelled them, links not yet followed.
//
// Two implementations and one behaviour. pathOps is the standard library
// called on the path, which is what the tools always did. heldOps
// (file_ops_held.go) does the same work beneath a directory handle. The guard
// looks at a path and then the tool opens it, and between the two a command
// running beside the conversation can swap a directory on the way for a link:
// the look saw a file in the workspace, the open follows the link out of it.
// Beneath a handle the system itself refuses that step, so there is nothing
// between a look and an open to win. The tools' own logic is the same code in
// both, which is why what the model sees does not depend on which is in use.
type fileOps interface {
	Open(path string) (*os.File, error)
	Stat(path string) (fs.FileInfo, error)
	ReadDir(path string) ([]fs.DirEntry, error)
	ReadFile(path string) ([]byte, error)
	WriteFile(path string, data []byte, perm fs.FileMode) error
	MkdirAll(path string, perm fs.FileMode) error
	// OpenFile is os.OpenFile, for the host's own exclusive creates.
	OpenFile(path string, flag int, perm fs.FileMode) (*os.File, error)
	// Lstat, Remove and Mkdir act on the last name of the path itself, a
	// link included, and Rename moves one name to another in the same
	// directory: the host's own bookkeeping, never a model's call.
	Lstat(path string) (fs.FileInfo, error)
	Remove(path string) error
	Mkdir(path string, perm fs.FileMode) error
	Rename(oldpath, newpath string) error
	// WalkDir is filepath.WalkDir: the same order, the same calls.
	WalkDir(root string, fn fs.WalkDirFunc) error
	// Close releases what one tool execution opened.
	Close()
}

// EnvFileHandles switches the handles off: with 0 (or false, off) the file
// tools and the host's own reads and writes go back to opening by path. On
// by default since 2026-11-16; the way back is kept for one release.
const EnvFileHandles = "POGO_FILE_HANDLES"

// FileHandlesEnabled reports whether file operations work beneath directory
// handles: unless POGO_FILE_HANDLES switches them off. The file tools use
// them in a conversation that has a command boundary (New).
func FileHandlesEnabled() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(EnvFileHandles))) {
	case "0", "false", "off", "no":
		return false
	}
	return true
}

// fileOpsFor is one execution's fileOps: beneath handles where the tool was
// built to (New), by path otherwise. cwd and roots are what the execution
// hands resolve; access names the account workspace that holds them.
func fileOpsFor(handles bool, cwd string, roots []string, access *FileAccess) fileOps {
	var ops fileOps = pathOps{}
	if handles {
		if held := newHeldOps(cwd, roots, access); held != nil {
			ops = held
		}
	}
	// Other conversations' memory, where the host fences it (MemoryFence):
	// every path the tool touches passes the fence first.
	if fence := access.fence(); !fence.empty() {
		return fencedOps{inner: ops, fence: fence}
	}
	return ops
}

// fileOpProbe, in tests, runs after an operation's look at its path and before
// its open: the moment a command beside the conversation would have to hit
// to lead the open somewhere the look did not see.
var fileOpProbe func(op, path string)

func probeFileOp(op, path string) {
	if fileOpProbe != nil {
		fileOpProbe(op, path)
	}
}

type pathOps struct{}

func (pathOps) Open(path string) (*os.File, error) {
	probeFileOp("open", path)
	return os.Open(path)
}

func (pathOps) Stat(path string) (fs.FileInfo, error) {
	probeFileOp("stat", path)
	return os.Stat(path)
}

func (pathOps) ReadDir(path string) ([]fs.DirEntry, error) {
	probeFileOp("open", path)
	return os.ReadDir(path)
}

func (pathOps) ReadFile(path string) ([]byte, error) {
	probeFileOp("open", path)
	return os.ReadFile(path)
}

func (pathOps) WriteFile(path string, data []byte, perm fs.FileMode) error {
	probeFileOp("open", path)
	return os.WriteFile(path, data, perm)
}

func (pathOps) MkdirAll(path string, perm fs.FileMode) error {
	probeFileOp("mkdir", path)
	return os.MkdirAll(path, perm)
}

func (pathOps) OpenFile(path string, flag int, perm fs.FileMode) (*os.File, error) {
	probeFileOp("open", path)
	return os.OpenFile(path, flag, perm)
}

func (pathOps) Lstat(path string) (fs.FileInfo, error) {
	probeFileOp("lstat", path)
	return os.Lstat(path)
}

func (pathOps) Remove(path string) error {
	probeFileOp("remove", path)
	return os.Remove(path)
}

func (pathOps) Mkdir(path string, perm fs.FileMode) error {
	probeFileOp("mkdir", path)
	return os.Mkdir(path, perm)
}

func (pathOps) Rename(oldpath, newpath string) error {
	probeFileOp("rename", newpath)
	return os.Rename(oldpath, newpath)
}

func (pathOps) WalkDir(root string, fn fs.WalkDirFunc) error { return filepath.WalkDir(root, fn) }
func (pathOps) Close()                                       {}

// entryOpener is a directory entry that can open itself: a walk beneath a
// handle hands these out, so that reading a file it found does not go back to
// the path.
type entryOpener interface {
	open() (*os.File, error)
}

// openEntry opens a file a walk reported.
func openEntry(ops fileOps, path string, d fs.DirEntry) (*os.File, error) {
	if opener, ok := d.(entryOpener); ok {
		return opener.open()
	}
	return ops.Open(path)
}

// FileHandles reports whether a file tool works beneath directory handles.
// Asked of a registry's read tool it speaks for the six, which New builds
// alike.
func FileHandles(t Tool) bool {
	read, ok := t.(*Read)
	return ok && read != nil && read.handles
}

// Files is the file tools' way to the files, for the web host's own reads and
// writes in a workspace: an upload, the file panel, a preview. The host
// guards a path the way the tools do (Resolve) and then opens it; these
// calls open it beneath a directory handle, like the tools, and by path
// with POGO_FILE_HANDLES=0. Paths are the ones Resolve returns.
type Files struct{ ops fileOps }

// FilesIn is the way to the files of dir, the directory the caller measured
// its path against. Beneath handles every call opens beneath dir's handle,
// and nothing outside dir is reached through a link swapped in on the way.
// trunk is the account workspace that holds dir (dir itself when it is that
// workspace): the tree commands write in, so dir is opened from trunk's
// handle one name at a time, refusing a link on the way. held says the
// caller's conversation is held to trunk: nothing is then opened once dir no
// longer leads into it. Close it when done.
func FilesIn(dir, trunk string, held bool) *Files {
	return &Files{ops: fileOpsFor(FileHandlesEnabled(), dir, nil, &FileAccess{Root: trunk, Confine: held})}
}

func (f *Files) Open(path string) (*os.File, error)         { return f.ops.Open(path) }
func (f *Files) Stat(path string) (fs.FileInfo, error)      { return f.ops.Stat(path) }
func (f *Files) ReadDir(path string) ([]fs.DirEntry, error) { return f.ops.ReadDir(path) }
func (f *Files) ReadFile(path string) ([]byte, error)       { return f.ops.ReadFile(path) }
func (f *Files) WriteFile(path string, data []byte, perm fs.FileMode) error {
	return f.ops.WriteFile(path, data, perm)
}
func (f *Files) MkdirAll(path string, perm fs.FileMode) error { return f.ops.MkdirAll(path, perm) }
func (f *Files) OpenFile(path string, flag int, perm fs.FileMode) (*os.File, error) {
	return f.ops.OpenFile(path, flag, perm)
}
func (f *Files) Lstat(path string) (fs.FileInfo, error)    { return f.ops.Lstat(path) }
func (f *Files) Remove(path string) error                  { return f.ops.Remove(path) }
func (f *Files) Mkdir(path string, perm fs.FileMode) error { return f.ops.Mkdir(path, perm) }
func (f *Files) Rename(oldpath, newpath string) error      { return f.ops.Rename(oldpath, newpath) }
func (f *Files) Close()                                    { f.ops.Close() }

// SetFileOpProbeForTest installs a function that runs after a file
// operation's look at its path and before its open, and returns what puts
// the previous one back. For tests that swap a directory at that moment.
func SetFileOpProbeForTest(probe func(op, path string)) (restore func()) {
	previous := fileOpProbe
	fileOpProbe = probe
	return func() { fileOpProbe = previous }
}

// OpenDirIn opens dir as a handle of its own, for a caller that does all its
// work beneath it (the memory notes). Unless POGO_FILE_HANDLES=0 it is
// opened from trunk, the account workspace that holds it, one name at a time, so
// that a directory on the way swapped for a link after the caller checked
// dir leads nowhere, inside the account or out of it; a dir outside trunk is
// refused when held, and opened by its path otherwise. By path without the
// switch.
func OpenDirIn(dir, trunk string, held bool) (*os.Root, error) {
	if !FileHandlesEnabled() {
		probeFileOp("open", dir)
		return os.OpenRoot(dir)
	}
	return openDirBeneath(dir, trunk, held)
}

// MkdirAllIn is os.MkdirAll for dir, made beneath trunk as OpenDirIn opens.
func MkdirAllIn(dir, trunk string, held bool, perm fs.FileMode) error {
	if !FileHandlesEnabled() {
		probeFileOp("mkdir", dir)
		return os.MkdirAll(dir, perm)
	}
	return mkdirAllBeneath(dir, trunk, held, perm)
}
