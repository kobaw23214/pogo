// Package projectgit inspects and commits local workspace files. Git metadata is
// parsed as data. Repository configuration never selects an executable or a
// filesystem outside the two directory handles supplied to the implementation.
package projectgit

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/yosukeno/pogo/internal/workspacepaths"

	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/cache"
	"github.com/go-git/go-git/v5/plumbing/filemode"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/go-git/go-git/v5/storage/filesystem"
)

type State struct {
	TrackedSystemFiles    []string      `json:"trackedSystemFiles,omitempty"`
	PossibleLegacyUploads []string      `json:"possibleLegacyUploads,omitempty"`
	IgnoreDotDirectories  bool          `json:"ignoreDotDirectories"`
	Branch                string        `json:"branch"`
	Head                  string        `json:"head"`
	Revision              string        `json:"revision"`
	Changes               []Change      `json:"changes"`
	History               []CommitEntry `json:"history"`
	Truncated             bool          `json:"truncated"`
	ProtectedTracked      bool          `json:"protectedTracked,omitempty"`
	HasConflicts          bool          `json:"hasConflicts,omitempty"`
}
type Change struct {
	Path     string              `json:"path"`
	Index    string              `json:"index"`
	Worktree string              `json:"worktree"`
	Combined string              `json:"combined,omitempty"`
	Stats    map[string]LineStat `json:"stats,omitempty"`
}
type LineStat struct {
	Added   int `json:"added"`
	Removed int `json:"removed"`
}
type CommitEntry struct {
	Hash    string `json:"hash"`
	Subject string `json:"subject"`
	Author  string `json:"author"`
	Date    string `json:"date"`
}
type Patch struct {
	Patch     string `json:"patch"`
	Truncated bool   `json:"truncated"`
	Binary    bool   `json:"binary"`
}

// A protected path can already be in a native repository. Its metadata
// may be carried forward in a commit, but it is never a selectable path.
type pathClass uint8

const (
	invalidPath pathClass = iota
	projectPath
	protectedPath
)

func classifyPath(name string) pathClass {
	if !fs.ValidPath(name) || name == "." || len(name) > 4096 || strings.ContainsAny(name, "\\:") || strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return invalidPath
	}
	class := projectPath
	for part := range strings.SplitSeq(name, "/") {
		switch componentClass(part) {
		case invalidPath:
			return invalidPath
		case protectedPath:
			class = protectedPath
		}
	}
	return class
}

func validPath(name string) bool { return classifyPath(name) == projectPath }

// ReservedPathComponent reports whether a single project path component is protected.
func ReservedPathComponent(part string) bool { return componentClass(part) != projectPath }

func componentClass(part string) pathClass {
	part = strings.ToLower(strings.TrimRight(part, ". "))
	switch part {
	case ".git":
		// Repository control files can never be tracked, including below
		// protected directories in malformed trees and indexes.
		return invalidPath
	case ".ssh", ".gnupg", ".env":
		return protectedPath
	}
	if workspacepaths.IsSystemComponent(part) {
		return protectedPath
	}
	return projectPath
}

func randomName() string {
	var b [16]byte
	rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// Init publishes a complete unborn repository with no files staged.
func Init(ctx context.Context, dir *os.Root) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if _, err := dir.Lstat(".git"); err == nil {
		return ErrConflict
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	tmp := ".pogo-git-init-" + randomName()
	if err := dir.Mkdir(tmp, 0700); err != nil {
		return err
	}
	meta, err := dir.OpenRoot(tmp)
	if err != nil {
		return err
	}
	defer meta.Close()
	// Remove only entries created by this call if publication fails.
	// Never recursively remove a directory another client might have renamed.
	var cleanup []string
	published := false
	defer func() {
		if published {
			return
		}
		for i := len(cleanup) - 1; i >= 0; i-- {
			meta.Remove(cleanup[i])
		}
		dir.Remove(tmp)
	}()
	for _, name := range []string{"objects", "objects/info", "objects/pack", "refs", "refs/heads", "refs/tags", "info"} {
		if err := meta.Mkdir(name, 0755); err != nil {
			return err
		}
		cleanup = append(cleanup, name)
	}
	for name, content := range map[string]string{
		"HEAD":         "ref: refs/heads/main\n",
		"config":       "[core]\n\trepositoryformatversion = 0\n\tfilemode = true\n\tbare = false\n",
		"info/exclude": managedExcludes(true, nil),
	} {
		f, err := meta.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0644)
		if err != nil {
			return err
		}
		cleanup = append(cleanup, name)
		_, err = f.WriteString(content)
		closeErr := f.Close()
		if err != nil {
			return err
		}
		if closeErr != nil {
			return closeErr
		}
	}
	if err := dir.Rename(tmp, ".git"); err != nil {
		return err
	}
	published = true
	return nil
}

type repo struct {
	inventoryReady                 bool
	legacyDirs                     map[string]bool
	legacyFiles                    map[string]bool
	trackedSystem, possibleUploads map[string]bool
	ctx                            context.Context
	dir, meta                      *os.Root
	store                          *filesystem.Storage
	branch                         plumbing.ReferenceName
	head                           plumbing.Hash
	filemode                       bool
	packs                          []packIndex
}

func openRepo(ctx context.Context, dir *os.Root) (*repo, error) {
	fi, err := dir.Lstat(".git")
	if err != nil {
		return nil, err
	}
	if !fi.IsDir() {
		return nil, ErrUnsupported
	}
	meta, err := dir.OpenRoot(".git")
	if err != nil {
		return nil, err
	}
	repo := &repo{ctx: ctx, dir: dir, meta: meta, legacyDirs: map[string]bool{}, legacyFiles: map[string]bool{}}
	if err := repo.open(fi); err != nil {
		meta.Close()
		return nil, err
	}
	return repo, nil
}

func (r *repo) open(fi fs.FileInfo) error {
	current, err := r.meta.Stat(".")
	if err != nil {
		return err
	}
	if !os.SameFile(fi, current) {
		return ErrConflict
	}
	for _, name := range []string{"commondir", "objects/info/alternates", "objects/info/http-alternates"} {
		if _, err := r.meta.Lstat(name); err == nil {
			return ErrUnsupported
		} else if !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	for _, name := range []string{"objects", "refs"} {
		fi, err := r.meta.Lstat(name)
		if err != nil {
			return err
		}
		if !fi.IsDir() {
			return ErrUnsupported
		}
	}
	for name, limit := range map[string]int64{"HEAD": 4096, "config": 256 << 10, "packed-refs": 4 << 20} {
		if err := r.metaFile(name, limit); err != nil {
			return err
		}
	}
	r.store = filesystem.NewStorageWithOptions(readFS{r.meta, r.ctx}, cache.NewObjectLRUDefault(), filesystem.Options{LargeObjectThreshold: 1 << 20})
	cfg, err := r.store.Config()
	if err != nil {
		return err
	}
	core := cfg.Raw.Section("core")
	if ver := core.Option("repositoryformatversion"); ver != "" && ver != "0" {
		return ErrUnsupported
	}
	if cfg.Core.IsBare || cfg.Core.Worktree != "" || core.Option("excludesfile") != "" || core.Option("sparsecheckout") == "true" {
		return ErrUnsupported
	}
	r.filemode = !strings.EqualFold(core.Option("filemode"), "false")
	return r.readHead()
}
func (r *repo) metaFile(name string, limit int64) error {
	fi, err := r.meta.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !fi.Mode().IsRegular() {
		return ErrUnsupported
	}
	if fi.Size() > limit {
		return ErrTooLarge
	}
	return nil
}
func (r *repo) readHead() error {
	ref, err := r.store.Reference(plumbing.HEAD)
	if err != nil {
		return err
	}
	r.branch = ""
	r.head = plumbing.ZeroHash
	if ref.Type() == plumbing.SymbolicReference {
		r.branch = ref.Target()
		// Ref names live under .git/refs, outside the managed worktree.
		if !r.branch.IsBranch() || r.branch.Validate() != nil || classifyPath(r.branch.String()) == invalidPath {
			return ErrUnsupported
		}
		if err := r.metaFile(r.branch.String(), 4096); err != nil {
			return err
		}
		ref, err = r.store.Reference(r.branch)
		if errors.Is(err, plumbing.ErrReferenceNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
	}
	if ref.Type() != plumbing.HashReference || ref.Hash().IsZero() {
		return ErrUnsupported
	}
	r.head = ref.Hash()
	return nil
}
func (r *repo) history() ([]CommitEntry, error) {
	out := make([]CommitEntry, 0)
	for h := r.head; !h.IsZero() && len(out) < 25; {
		c, err := r.commitObject(h)
		if err != nil {
			return nil, err
		}
		subject, _, _ := strings.Cut(c.Message, "\n")
		out = append(out, CommitEntry{h.String(), boundedText(subject, 300), boundedText(c.Author.Name, 160), c.Author.When.UTC().Format(time.RFC3339)})
		if len(c.ParentHashes) == 0 {
			break
		}
		h = c.ParentHashes[0]
	}
	return out, nil
}
func boundedText(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

type entry struct {
	mode filemode.FileMode
	hash plumbing.Hash
}
type files map[string]entry

const maxEntries = 20000

// Only visible leaves go into the returned map. When preparing a commit,
// retain each protected root as its exact HEAD tree entry (mode and object
// ID). Still validate tree metadata below it without reading blob contents.
func (r *repo) commitFiles(hash plumbing.Hash, retained files) (files, error) {
	out := files{}
	if hash.IsZero() {
		return out, nil
	}
	c, err := r.commitObject(hash)
	if err != nil {
		return nil, err
	}
	count := 0
	var walk func(plumbing.Hash, string, int, bool) error
	walk = func(hash plumbing.Hash, prefix string, depth int, hidden bool) error {
		if depth > 64 {
			return ErrTooLarge
		}
		mem, err := r.object(plumbing.TreeObject, hash, 2<<20)
		if err != nil {
			return err
		}
		t := &object.Tree{}
		if err := t.Decode(mem); err != nil {
			return err
		}
		seen := make(map[string]bool, len(t.Entries))
		for _, e := range t.Entries {
			count++
			if count > maxEntries {
				return ErrTooLarge
			}
			name := prefix + e.Name
			class, err := r.classify(name)
			if err != nil {
				return err
			}
			if strings.Contains(e.Name, "/") || class == invalidPath || seen[e.Name] || e.Hash.IsZero() {
				return ErrUnsupported
			}
			seen[e.Name] = true
			if class == protectedPath && !hidden && retained != nil {
				retained[name] = entry{e.Mode, e.Hash}
			}
			switch e.Mode {
			case filemode.Dir:
				if err := walk(e.Hash, name+"/", depth+1, class == protectedPath); err != nil {
					return err
				}
			case filemode.Regular, filemode.Executable, filemode.Symlink:
				if retained != nil {
					r.track(name)
				}
				if class == projectPath {
					out[name] = entry{e.Mode, e.Hash}
				}
			default:
				return ErrUnsupported
			}
		}
		return nil
	}
	return out, walk(c.TreeHash, "", 0, false)
}

func Inspect(ctx context.Context, dir *os.Root) (State, error) {
	return inspect(ctx, dir, false, nil)
}

// InspectManaged synchronizes repository-local ignore policy for an opted-in, writable project.
func InspectManaged(ctx context.Context, dir *os.Root, ignoreDotDirs *bool) (State, error) {
	return inspect(ctx, dir, true, ignoreDotDirs)
}

func inspect(ctx context.Context, dir *os.Root, manage bool, preference *bool) (State, error) {
	r, err := openRepo(ctx, dir)
	if err != nil {
		return State{}, err
	}
	defer r.meta.Close()
	dots, err := r.excludePolicy(manage, preference)
	if err != nil {
		return State{}, err
	}
	known := len(r.legacyFiles)
	s, scanErr := r.snapshot()
	if scanErr != nil && (!r.inventoryReady || !errors.Is(scanErr, ErrTooLarge)) {
		return State{}, scanErr
	}
	if manage && len(r.legacyFiles) > known {
		if _, err := r.excludePolicy(true, nil); err != nil {
			return State{}, err
		}
	}
	audit := State{IgnoreDotDirectories: dots, TrackedSystemFiles: slices.Sorted(maps.Keys(r.trackedSystem)), PossibleLegacyUploads: slices.Sorted(maps.Keys(r.possibleUploads))}
	if scanErr != nil {
		return audit, scanErr
	}
	s.state.IgnoreDotDirectories = dots
	s.state.TrackedSystemFiles = audit.TrackedSystemFiles
	s.state.PossibleLegacyUploads = audit.PossibleLegacyUploads
	if err := r.fillStats(s, false); err != nil {
		return audit, err
	}
	s.state.History, err = r.history()
	return s.state, err
}
func conflict(message string) error { return fmt.Errorf("%w: %s", ErrConflict, message) }
