package projectgit

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"

	"github.com/go-git/go-billy/v5"
)

var ErrInvalid = errors.New("invalid repository request")
var ErrConflict = errors.New("repository changed; refresh before committing")
var ErrUnmerged = conflict("resolve index conflicts before committing")
var ErrInProgress = conflict("finish the in-progress Git operation first")
var ErrDetached = conflict("check out a branch before committing")
var ErrUnsupported = errors.New("unsupported repository layout or operation")
var ErrNeedsStaging = errors.New("stage these paths with Git before committing through Pogo")
var ErrTooLarge = errors.New("repository exceeds the local review limit")

type readFS struct {
	root *os.Root
	ctx  context.Context
}

type file struct {
	*os.File
	relative string
	ctx      context.Context
}

func (f *file) Name() string { return f.relative }
func (f *file) Read(buf []byte) (int, error) {
	if err := f.ctx.Err(); err != nil {
		return 0, err
	}
	return f.File.Read(buf)
}
func (f *file) ReadAt(buf []byte, off int64) (int, error) {
	if err := f.ctx.Err(); err != nil {
		return 0, err
	}
	return f.File.ReadAt(buf, off)
}
func (*file) Lock() error               { return fs.ErrPermission }
func (*file) Unlock() error             { return fs.ErrPermission }
func (*file) Write([]byte) (int, error) { return 0, fs.ErrPermission }
func (*file) Truncate(int64) error      { return fs.ErrPermission }

func (b readFS) Open(name string) (billy.File, error) {
	if err := b.ctx.Err(); err != nil {
		return nil, err
	}
	fi, err := b.root.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() || fi.Size() > 256<<20 {
		return nil, ErrUnsupported
	}
	f, err := b.root.OpenFile(name, readFlags, 0)
	if err != nil {
		return nil, err
	}
	current, err := f.Stat()
	if err != nil || !current.Mode().IsRegular() || !os.SameFile(fi, current) {
		f.Close()
		return nil, ErrConflict
	}
	return &file{f, name, b.ctx}, nil
}
func (b readFS) OpenFile(name string, flags int, perm os.FileMode) (billy.File, error) {
	if flags != os.O_RDONLY {
		return nil, fs.ErrPermission
	}
	return b.Open(name)
}
func (b readFS) Stat(name string) (os.FileInfo, error)  { return b.root.Lstat(name) }
func (b readFS) Lstat(name string) (os.FileInfo, error) { return b.root.Lstat(name) }
func (b readFS) ReadDir(name string) ([]os.FileInfo, error) {
	if err := b.ctx.Err(); err != nil {
		return nil, err
	}
	if name == "" {
		name = "."
	}
	dir, err := b.root.OpenFile(name, readFlags, 0)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	entries, err := dir.Readdir(24001)
	if err != nil && err != io.EOF {
		return nil, err
	}
	if len(entries) > 24000 {
		return nil, ErrTooLarge
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	return entries, nil
}
func (readFS) Join(names ...string) string                 { return filepath.Join(names...) }
func (readFS) Root() string                                { return "." }
func (readFS) Create(string) (billy.File, error)           { return nil, fs.ErrPermission }
func (readFS) TempFile(string, string) (billy.File, error) { return nil, fs.ErrPermission }
func (readFS) MkdirAll(string, os.FileMode) error          { return fs.ErrPermission }
func (readFS) Rename(string, string) error                 { return fs.ErrPermission }
func (readFS) Remove(string) error                         { return fs.ErrPermission }
func (readFS) Symlink(string, string) error                { return fs.ErrPermission }
func (readFS) Readlink(string) (string, error)             { return "", ErrUnsupported }
func (readFS) Chroot(string) (billy.Filesystem, error)     { return nil, ErrUnsupported }
