package projectgit

import (
	"bytes"
	"compress/zlib"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/filemode"
	"github.com/go-git/go-git/v5/plumbing/format/index"
	"github.com/go-git/go-git/v5/plumbing/object"
)

// lockFile uses the same exclusive lock names as external Git clients.
// Ownership transfers at Rename; cleanup must not unlink a subsequent lock.
type lockFile struct {
	root      *os.Root
	name      string
	f         *os.File
	published bool
}

func lock(root *os.Root, name string) (*lockFile, error) {
	f, err := root.OpenFile(name+".lock", os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0644)
	if errors.Is(err, fs.ErrExist) {
		return nil, conflict("another Git operation holds a lock")
	}
	if err != nil {
		return nil, err
	}
	return &lockFile{root: root, name: name, f: f}, nil
}
func (l *lockFile) release() {
	if l.f != nil {
		l.f.Close()
	}
	if !l.published {
		l.root.Remove(l.name + ".lock")
	}
}
func (l *lockFile) prepare() error {
	if err := l.f.Sync(); err != nil {
		return err
	}
	err := l.f.Close()
	l.f = nil
	return err
}
func (l *lockFile) publish() error {
	if err := l.root.Rename(l.name+".lock", l.name); err != nil {
		return err
	}
	l.published = true
	return nil
}
func Commit(ctx context.Context, dir *os.Root, paths []string, message, revision string) (string, error) {
	message = strings.TrimSpace(message)
	if len(paths) == 0 || len(paths) > maxListed || len(revision) != 64 || message == "" || len(message) > 8192 || !utf8.ValidString(message) || strings.ContainsRune(message, 0) {
		return "", ErrInvalid
	}
	seen := map[string]bool{}
	for _, p := range paths {
		if !validPath(p) || seen[p] {
			return "", ErrInvalid
		}
		seen[p] = true
	}
	r, err := openRepo(ctx, dir)
	if err != nil {
		return "", err
	}
	defer r.meta.Close()
	for _, p := range paths {
		class, err := r.classify(p)
		if err != nil {
			return "", err
		}
		if class != projectPath {
			return "", ErrInvalid
		}
	}
	il, err := lock(r.meta, "index")
	if err != nil {
		return "", err
	}
	defer il.release()
	hl, err := lock(r.meta, "HEAD")
	if err != nil {
		return "", err
	}
	defer hl.release()
	if err := r.readHead(); err != nil {
		return "", err
	}
	if r.branch == "" {
		return "", ErrDetached
	}
	for _, name := range []string{"MERGE_HEAD", "CHERRY_PICK_HEAD", "REVERT_HEAD", "rebase-merge", "rebase-apply", "sequencer", "BISECT_START"} {
		if _, err := r.meta.Lstat(name); err == nil {
			return "", ErrInProgress
		} else if !errors.Is(err, fs.ErrNotExist) {
			return "", err
		}
	}
	ref := r.branch.String()
	if err := r.meta.MkdirAll(path.Dir(ref), 0755); err != nil {
		return "", err
	}
	rl, err := lock(r.meta, ref)
	if err != nil {
		return "", err
	}
	defer rl.release()
	if err := r.readHead(); err != nil {
		return "", err
	}
	if r.branch.String() != ref {
		return "", ErrConflict
	}
	s, err := r.snapshot()
	if err != nil {
		return "", err
	}
	if s.state.Truncated {
		return "", ErrTooLarge
	}
	if s.state.Revision != revision {
		return "", ErrConflict
	}
	if len(s.conflicts) > 0 {
		return "", ErrUnmerged
	}
	treeFiles := s.head
	var workingPaths []string
	for _, p := range paths {
		if s.staged[p] != treeFiles[p] {
			continue
		}
		if s.working[p] == treeFiles[p] {
			return "", ErrInvalid
		}
		workingPaths = append(workingPaths, p)
	}
	if len(workingPaths) > 0 {
		if !s.rewritable {
			return "", ErrNeedsStaging
		}
		if err := r.checkAttributes(workingPaths); err != nil {
			return "", err
		}
	}
	for _, p := range paths {
		// A partially staged file contributes exactly its reviewed staged
		// version; its additional working changes remain for a later commit.
		if staged := s.staged[p]; staged != treeFiles[p] {
			if staged.mode == 0 {
				delete(treeFiles, p)
			} else {
				if _, err := r.object(plumbing.BlobObject, staged.hash, maxBlob); err != nil {
					return "", err
				}
				treeFiles[p] = staged
			}
			continue
		}
		want := s.working[p]
		_, err := s.index.Remove(p)
		if err != nil && !errors.Is(err, index.ErrEntryNotFound) {
			return "", err
		}
		if want.mode == 0 {
			delete(treeFiles, p)
			continue
		}
		got, data, err := r.selectedFile(p)
		if err != nil {
			return "", err
		}
		got = r.workMode(got, s.staged[p])
		if got != want {
			return "", ErrConflict
		}
		if err := r.writeObject(plumbing.BlobObject, got.hash, data); err != nil {
			return "", err
		}
		e := s.index.Add(p)
		e.Hash = got.hash
		e.Mode = got.mode
		e.Size = uint32(len(data))
		treeFiles[p] = got
	}
	// Inherit protected files and subtrees from HEAD, never from the index
	// or worktree. writeTree detects file/directory conflicts with them.
	maps.Copy(treeFiles, s.protectedHead)
	tree, err := r.writeTree(treeFiles)
	if err != nil {
		return "", err
	}
	author := object.Signature{Name: "Pogo", Email: "pogo@localhost", When: time.Now()}
	c := &object.Commit{Author: author, Committer: author, TreeHash: tree, Message: message + "\n"}
	if !r.head.IsZero() {
		c.ParentHashes = []plumbing.Hash{r.head}
	}
	hash, err := r.encode(c)
	if err != nil {
		return "", err
	}
	updateIndex := len(workingPaths) > 0
	if updateIndex {
		names := make(map[string]bool, len(s.index.Entries))
		for _, e := range s.index.Entries {
			names[e.Name] = true
		}
		for _, e := range s.index.Entries {
			for parent := path.Dir(e.Name); parent != "."; parent = path.Dir(parent) {
				if names[parent] {
					return "", conflict("index contains a conflicting file path")
				}
			}
		}
		if err := index.NewEncoder(il.f).Encode(s.index); err != nil {
			return "", err
		}
		if err := il.prepare(); err != nil {
			return "", err
		}
	}
	if _, err := fmt.Fprintln(rl.f, hash.String()); err != nil {
		return "", err
	}
	if err := rl.prepare(); err != nil {
		return "", err
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	// As in Git's normal commit flow, the ref is the publication point.
	// Until here, even a canceled request has touched only immutable objects.
	if err := rl.publish(); err != nil {
		return "", err
	}
	if updateIndex {
		if err := il.publish(); err != nil {
			return hash.String(), fmt.Errorf("%w: commit %s recorded, updating the index failed", ErrConflict, hash)
		}
	}
	return hash.String(), nil
}

// Native Git can transform bytes via attributes and autocrlf. V1 commits raw
// workspace bytes, so refuse affected repositories rather than silently store
// a different blob from git add, or execute a filter program.
func (r *repo) checkAttributes(paths []string) error {
	cfg, err := r.store.Config()
	if err != nil {
		return err
	}
	if value := cfg.Raw.Section("core").Option("autocrlf"); value != "" && !strings.EqualFold(value, "false") {
		return ErrNeedsStaging
	}
	if cfg.Raw.Section("core").Option("attributesfile") != "" {
		return ErrNeedsStaging
	}
	if _, err := r.meta.Lstat("info/attributes"); err == nil {
		return ErrNeedsStaging
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	dirs := map[string]bool{}
	for _, p := range paths {
		for parent := path.Dir(p); ; parent = path.Dir(parent) {
			dirs[parent] = true
			if parent == "." {
				break
			}
		}
	}
	for dir := range dirs {
		if _, err := r.dir.Lstat(path.Join(dir, ".gitattributes")); err == nil {
			return ErrNeedsStaging
		} else if !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}

// Publish content-addressed objects without ever opening an existing object
// for writing. Git and Pogo may safely create the same hash concurrently.
func (r *repo) writeObject(kind plumbing.ObjectType, h plumbing.Hash, data []byte) error {
	if err := r.ctx.Err(); err != nil {
		return err
	}
	hex := h.String()
	bucket := "objects/" + hex[:2]
	name := bucket + "/" + hex[2:]
	if err := r.meta.MkdirAll(bucket, 0755); err != nil {
		return err
	}
	tmp := bucket + "/tmp_" + randomName()
	f, err := r.meta.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0444)
	if err != nil {
		return err
	}
	defer r.meta.Remove(tmp)
	w := zlib.NewWriter(f)
	_, err = fmt.Fprintf(w, "%s %d\x00", kind, len(data))
	if err == nil {
		_, err = w.Write(data)
	}
	closeErr := w.Close()
	if err == nil {
		err = closeErr
	}
	if err == nil {
		err = f.Sync()
	}
	closeErr = f.Close()
	if err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	err = r.meta.Link(tmp, name)
	if errors.Is(err, fs.ErrExist) {
		// Refuse malformed/colliding existing objects instead of publishing
		// a commit that points at different bytes.
		existing, e := r.object(kind, h, int64(len(data)))
		if e != nil {
			return e
		}
		if existing.Size() != int64(len(data)) {
			return ErrConflict
		}
		reader, e := existing.Reader()
		if e != nil {
			return e
		}
		defer reader.Close()
		raw, e := io.ReadAll(io.LimitReader(reader, int64(len(data))+1))
		if e != nil {
			return e
		}
		if !bytes.Equal(raw, data) {
			return ErrConflict
		}
		return nil
	}
	return err
}

type encodable interface {
	Encode(plumbing.EncodedObject) error
}

func (r *repo) encode(obj encodable) (plumbing.Hash, error) {
	mem := &plumbing.MemoryObject{}
	if err := obj.Encode(mem); err != nil {
		return plumbing.ZeroHash, err
	}
	reader, err := mem.Reader()
	if err != nil {
		return plumbing.ZeroHash, err
	}
	defer reader.Close()
	data, err := io.ReadAll(reader)
	if err != nil {
		return plumbing.ZeroHash, err
	}
	h := mem.Hash()
	return h, r.writeObject(mem.Type(), h, data)
}
func (r *repo) writeTree(items files) (plumbing.Hash, error) {
	children := map[string][]object.TreeEntry{}
	dirs := map[string]bool{".": true}
	for name, e := range items {
		parent := path.Dir(name)
		children[parent] = append(children[parent], object.TreeEntry{Name: path.Base(name), Mode: e.mode, Hash: e.hash})
		for dir := parent; dir != "." && !dirs[dir]; dir = path.Dir(dir) {
			if _, collision := items[dir]; collision {
				return plumbing.ZeroHash, conflict("select both sides of the file/directory replacement")
			}
			dirs[dir] = true
		}
	}
	order := make([]string, 0, len(dirs))
	for dir := range dirs {
		order = append(order, dir)
	}
	sort.Slice(order, func(i, j int) bool { return len(order[i]) > len(order[j]) })
	var root plumbing.Hash
	for _, dir := range order {
		if dir == "." {
			continue
		}
		rows := children[dir]
		sort.Sort(object.TreeEntrySorter(rows))
		h, err := r.encode(&object.Tree{Entries: rows})
		if err != nil {
			return root, err
		}
		parent := path.Dir(dir)
		children[parent] = append(children[parent], object.TreeEntry{Name: path.Base(dir), Mode: filemode.Dir, Hash: h})
	}
	rows := children["."]
	sort.Sort(object.TreeEntrySorter(rows))
	return r.encode(&object.Tree{Entries: rows})
}
