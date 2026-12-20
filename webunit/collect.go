package webunit

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/yosukeno/pogo/internal/workspacepaths"
	"github.com/yosukeno/pogo/webservice"
)

// collected is the source of a project in a conversation's workspace, as its
// directory has it.
type collected struct {
	tree     Tree
	skipped  []Skipped
	warnings []Problem
	// snapshot is the source digest the manager computes of the same directory
	// for a start from it as it is: equal to a record's, the source is what that
	// generation runs. source is the one it computes for a build: equal to a
	// build run's, the source is what was built, or tested. Each is empty when
	// the directory holds more than that would take.
	snapshot string
	source   string
	// exact is set when what a build sees of the directory is what it would see
	// of the tree.
	exact bool
}

// hiddenFromRun is the manager's own list of what a service does not see
// (webservice.excludedSource). It only serves to compute the same digests; that
// the two agree is tested against the manager.
func hiddenFromRun(name string) bool {
	if workspacepaths.IsSystemComponent(name) {
		return true
	}
	name = strings.ToLower(name)
	if slices.Contains([]string{".git", ".hg", ".svn", ".ssh", ".aws", "node_modules", ".venv", "venv", "__pycache__", "providers.json", "users.json", "users.json.secret", "mcp.json", "id_rsa", "id_ed25519"}, name) {
		return true
	}
	return name == ".env" || strings.HasPrefix(name, ".env.") || strings.HasSuffix(name, ".pem") || strings.HasSuffix(name, ".key")
}

var errNoProject = errors.New("the project directory is not there")

// openWorkspace opens a directory that is reached through real directories
// only, and stays the one it is: an Agent can put a link in the place of any
// directory of its own at any moment.
func openWorkspace(dir string) (*os.Root, error) {
	if !filepath.IsAbs(dir) {
		return nil, errNoProject
	}
	before, err := realDirectory(dir)
	if err != nil {
		return nil, errNoProject
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, errNoProject
	}
	opened, err := root.Stat(".")
	after, afterErr := realDirectory(dir)
	if err != nil || afterErr != nil || !os.SameFile(before, opened) || !os.SameFile(before, after) {
		_ = root.Close()
		return nil, errNoProject
	}
	return root, nil
}

func realDirectory(dir string) (os.FileInfo, error) {
	var first os.FileInfo
	for p := filepath.Clean(dir); ; p = filepath.Dir(p) {
		info, err := os.Lstat(p)
		if err != nil || !info.IsDir() {
			return nil, errors.Join(err, errNoProject)
		}
		if first == nil {
			first = info
		}
		if filepath.Dir(p) == p {
			return first, nil
		}
	}
}

// projectDir is a directory of a workspace, reached through real directories
// only.
type projectDir struct{ workspace, dir *os.Root }

func openProject(workspace, project string) (*projectDir, error) {
	if project == "" || !fs.ValidPath(project) {
		return nil, errNoProject
	}
	root, err := openWorkspace(workspace)
	if err != nil {
		return nil, err
	}
	at := ""
	for _, part := range strings.Split(project, "/") {
		at = path.Join(at, part)
		if info, err := root.Lstat(filepath.FromSlash(at)); err != nil || !info.IsDir() {
			_ = root.Close()
			return nil, errNoProject
		}
	}
	dir, err := root.OpenRoot(filepath.FromSlash(project))
	if err != nil {
		_ = root.Close()
		return nil, errNoProject
	}
	return &projectDir{workspace: root, dir: dir}, nil
}

func (p *projectDir) Close() {
	_ = p.dir.Close()
	_ = p.workspace.Close()
}

// sourceDigest is the digest the manager computes of a directory, as far as the
// directory is within what is taken from it.
type sourceDigest struct {
	sum        hash.Hash
	executable bool // says which files can be executed, as a build's does
	files      int
	bytes      int64
	maxFiles   int
	maxBytes   int64
}

// within counts a file and reports whether the digest is still of use.
func (d *sourceDigest) within(size int64) bool {
	d.files, d.bytes = d.files+1, d.bytes+size
	return d.files <= d.maxFiles && d.bytes <= d.maxBytes
}

func (d *sourceDigest) add(name string, size int64, content string, executable bool) {
	fmt.Fprintf(d.sum, "%s\x00%d\x00%s", name, size, content)
	if d.executable && executable {
		_, _ = io.WriteString(d.sum, "\x00x")
	}
	_, _ = io.WriteString(d.sum, "\n")
}

func (d *sourceDigest) String() string {
	if d.files > d.maxFiles || d.bytes > d.maxBytes {
		return ""
	}
	return hex.EncodeToString(d.sum.Sum(nil))
}

// collectProject reads a project out of a conversation's workspace into the
// stage. The directory is an Agent's to write, so it is read beneath a handle:
// no link in it, or in front of it, leads anywhere else.
func (s *Store) collectProject(ctx context.Context, workspace, project string, into *staged) (*collected, error) {
	opened, err := openProject(workspace, project)
	if err != nil {
		return nil, err
	}
	defer opened.Close()
	dir, legacy := opened.dir, workspacepaths.NewLegacyFilter(opened.workspace)
	out := &collected{skipped: []Skipped{}, warnings: []Problem{}}
	snapshot := &sourceDigest{sum: sha256.New(), maxFiles: plainSourceFiles, maxBytes: plainSourceBytes}
	source := &sourceDigest{sum: sha256.New(), executable: true, maxFiles: builtSourceFiles, maxBytes: builtSourceBytes}
	out.exact = true
	left := map[string]*Skipped{}
	leave := func(part, why string, file bool) {
		if left[part] == nil {
			left[part] = &Skipped{Path: part, Reason: why}
		}
		if file {
			left[part].Files++
		}
	}
	var total int64
	// A file of the source, when there is room for it in either digest.
	seen := func(name string, info fs.FileInfo, size int64, content func() (string, error)) error {
		plain, built := snapshot.within(size), source.within(size)
		if !plain && !built {
			return nil // what a build can hold bounds what is read for a digest alone
		}
		sum, err := content()
		if err != nil {
			return err
		}
		if plain {
			snapshot.add(name, size, sum, false)
		}
		if built {
			source.add(name, size, sum, info.Mode().Perm()&0o111 != 0)
		}
		return nil
	}
	err = fs.WalkDir(dir.FS(), ".", func(name string, d fs.DirEntry, err error) error {
		if err == nil {
			err = ctx.Err()
		}
		if err != nil || name == "." {
			return err
		}
		hidden := hiddenFromRun(d.Name())
		part, why := skipPath(name, d.IsDir())
		// Status compares only files that could be saved in a version.
		// Build-only outputs and dependency caches need no reads or writes.
		if into == nil && why != "" {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			if why != "" {
				leave(part, why, false)
			}
			if hidden && why != "" {
				return fs.SkipDir
			}
			return nil
		}
		// What is under a directory the run does not see is not seen either.
		for _, p := range strings.Split(path.Dir(name), "/") {
			hidden = hidden || p != "." && hiddenFromRun(p)
		}
		if hidden && why != "" {
			leave(part, why, true)
			return nil
		}
		if owned, err := legacy.Contains(path.Join(project, name)); err != nil || owned {
			return err
		}
		if !d.Type().IsRegular() {
			if why == "" {
				out.warnings = append(out.warnings, Problem{Code: "LINK", File: name, Message: "links and special files are not kept"})
			}
			return nil
		}
		clean, problem := checkPath(name)
		if problem != nil && why == "" {
			return rejected(problem.Code, problem.File, problem.Message, 0)
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		f, err := openPlain(dir, filepath.FromSlash(name))
		if err != nil {
			return err
		}
		defer f.Close()
		if opened, err := f.Stat(); err != nil || !opened.Mode().IsRegular() {
			return errors.Join(err, errors.New("a file of the project was replaced while it was read"))
		}
		if why != "" {
			// Not kept, but part of what runs: it counts for the digests.
			leave(part, why, true)
			out.exact = false
			return seen(name, info, info.Size(), func() (string, error) {
				sum := sha256.New()
				n, err := io.Copy(sum, &ctxReader{ctx, f})
				if err == nil && n != info.Size() {
					err = errors.New("a file of the project changed while it was read")
				}
				return hex.EncodeToString(sum.Sum(nil)), err
			})
		}
		c, err := into.add(ctx, f, s.limits.UnpackedBytes-total)
		if errors.Is(err, errTooMuch) {
			return rejected("UNPACKED_TOO_LARGE", name, "the project holds more than "+size(s.limits.UnpackedBytes), s.limits.UnpackedBytes)
		}
		if err != nil {
			return err
		}
		if total += c.Size; len(out.tree) >= s.limits.Files {
			return rejected("TOO_MANY_FILES", name, fmt.Sprintf("the project has more than %d files", s.limits.Files), int64(s.limits.Files))
		}
		exec := info.Mode().Perm()&0o100 != 0
		out.tree = append(out.tree, File{Path: clean, Hash: c.Hash, Size: c.Size, Text: c.Text, Exec: exec, Time: info.ModTime().UTC().Truncate(time.Second)})
		if hidden {
			return nil
		}
		if clean != name || exec != (info.Mode().Perm()&0o111 != 0) {
			out.exact = false
		}
		return seen(name, info, c.Size, func() (string, error) { return c.Hash.String(), nil })
	})
	var refused *webservice.Error
	if err != nil && ctx.Err() == nil && !errors.As(err, &refused) {
		err = &webservice.Error{Code: "SOURCE_CHANGED", Message: "the project's directory changed while it was read; try again", Retryable: true}
	}
	if err != nil {
		return nil, err
	}
	for _, skipped := range left {
		out.skipped = append(out.skipped, *skipped)
	}
	sort.Slice(out.skipped, func(i, j int) bool { return out.skipped[i].Path < out.skipped[j].Path })
	out.tree.sort()
	out.snapshot, out.source = snapshot.String(), source.String()
	return out, nil
}
