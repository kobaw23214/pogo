package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
)

// DefaultLsLimit caps how many entries one listing returns. Same number pi uses.
//
// An entry cap rather than only a byte cap because the failure mode worth
// guarding is `ls node_modules`: tens of thousands of short names would pass a
// byte limit only after filling the context with noise.
const DefaultLsLimit = 500

// Ls lists one directory. It exists as its own tool rather than leaving the job
// to bash for two reasons: it is read-only, so it can skip the approval gate that
// bash rightly triggers, and its output is a list the UI can render instead of
// raw shell text.
type Ls struct {
	Cwd string
	// Roots are extra directories this tool may list outside Cwd, already
	// canonical. See tools.CanonicalRoots.
	Roots      []string
	FileAccess *FileAccess
	// handles: work beneath directory handles (file_ops.go). Set by New.
	handles bool
}

type lsArgs struct {
	Path  string `json:"path,omitempty" description:"Directory or ZIP path (default working directory)"`
	Limit int    `json:"limit,omitempty" description:"Maximum entries (default 500)"`
}

func (*Ls) Name() string { return "ls" }

func (*Ls) Description() string {
	return fmt.Sprintf("List one directory level alphabetically, including dotfiles. Directories end in '/'. An empty directory exists and has no visible entries. Missing or inaccessible directories return errors. Browse ZIP archives without extracting: ls(path=\"docs.zip\") or ls(path=\"docs.zip/subdir\"). Use read for a text member. Use find for recursive searches on disk. Output stops at the entry limit or %dKB.", MaxBytes/1024) + literalPathNote
}

// ExecutionMode is Parallel: listing is pure I/O and cannot interfere with a
// sibling call.
func (*Ls) ExecutionMode() ExecutionMode { return Parallel }

func (*Ls) InputSchema() map[string]any {
	return object(nil, map[string]any{
		"path":  prop("string", "Directory or ZIP path (default working directory)"),
		"limit": prop("number", fmt.Sprintf("Maximum entries (default %d)", DefaultLsLimit)),
	})
}

// Schema returns the JSON schema for ls tool using reflection.
func (*Ls) Schema() map[string]any {
	return GenerateSchema(reflect.TypeOf(lsArgs{}))
}

func (t *Ls) Execute(ctx context.Context, raw json.RawMessage) (Result, error) {
	var a lsArgs
	if err := unmarshal(raw, &a); err != nil {
		return Result{}, err
	}
	if a.Path == "" {
		a.Path = "."
	}
	roots, err := fileAccessRoots(t.Cwd, t.Roots, t.FileAccess)
	if err != nil {
		return Result{}, err
	}
	ops := fileOpsFor(t.handles, t.Cwd, roots, t.FileAccess)
	defer ops.Close()
	limit := a.Limit
	if limit <= 0 {
		limit = DefaultLsLimit
	}
	view, err := lookupZIP(ctx, ops, t.Cwd, roots, a.Path, limit, true, nil)
	if err != nil {
		return Result{}, projectPathError("ls", t.Cwd, a.Path, err)
	}
	if view != nil {
		return lsResult(a.Path, *view.dir, limit), nil
	}
	dir, err := resolve(t.Cwd, a.Path, roots...)
	if err != nil {
		return Result{}, projectPathError("ls", t.Cwd, a.Path, err)
	}
	info, err := ops.Stat(dir)
	if err != nil {
		return Result{}, suggestZIP(ops, t.Cwd, roots, a.Path, projectPathError("ls", t.Cwd, a.Path, err))
	}
	if !info.IsDir() {
		return Result{}, fmt.Errorf("ls: not a directory: %q (resolved to %q). Use read for a file or ls(path=%q) for its parent", a.Path, dir, relTo(t.Cwd, filepath.Dir(dir)))
	}

	l, err := listDir(ops, dir, limit)
	if err != nil {
		return Result{}, projectPathError("ls", t.Cwd, a.Path, err)
	}

	l.describeWorkspace(ops, t.Cwd, dir, t.FileAccess)
	return l.withNote(lsResult(a.Path, l, limit)), nil
}

func lsResult(path string, l dirListing, limit int) Result {
	if len(l.names) == 0 {
		return Result{
			Text:    emptyDirectoryNote,
			Details: LsDetails{Path: path, Entries: 0},
		}
	}

	tr := TruncateHead(strings.Join(l.names, "\n"))
	out := tr.Content
	var notes []string
	if l.limited {
		notes = append(notes, fmt.Sprintf("%d entries limit reached, use limit=%d for more", limit, limit*2))
	}
	if tr.Truncated {
		notes = append(notes, formatSize(MaxBytes)+" limit reached")
	}
	if len(notes) > 0 {
		out += fmt.Sprintf("\n\n[%s]", strings.Join(notes, ". "))
	}

	return Result{Text: out, Details: LsDetails{
		Path:         path,
		Entries:      tr.OutputLines,
		Dirs:         l.dirs,
		Files:        l.files,
		Total:        l.total,
		Truncated:    l.limited || tr.Truncated,
		EntryLimited: l.limited,
	}}
}

// emptyDirectoryNote is the whole listing of a directory with nothing in it.
const emptyDirectoryNote = "(empty directory)"

// dirListing is one directory level as ls shows it.
type dirListing struct {
	note string // Workspace guidance outside the raw directory entry lines.
	// names is in listing order, a directory's name ending in '/'.
	names []string
	// dirs and files count what names holds; total counts the whole directory.
	dirs, files, total int
	// limited: the directory holds more than the entry limit let through.
	limited bool
}

// listDir reads one level of dir the way ls shows it, at most limit entries.
// read uses it too, for a path that names a directory, so the two list a
// directory the same way and through the same file operations.
func listDir(ops fileOps, dir string, limit int) (dirListing, error) {
	entries, err := ops.ReadDir(dir)
	if err != nil {
		return dirListing{}, err
	}

	return sortedListing(entries, limit, ops, dir), nil
}

func sortedListing(entries []os.DirEntry, limit int, ops fileOps, dir string) dirListing {
	// Case-insensitive so that a mixed-case directory reads the way a person
	// would list it, with a case-sensitive tiebreak to keep the order stable.
	sort.Slice(entries, func(i, j int) bool {
		a, b := strings.ToLower(entries[i].Name()), strings.ToLower(entries[j].Name())
		if a == b {
			return entries[i].Name() < entries[j].Name()
		}
		return a < b
	})

	l := dirListing{names: make([]string, 0, min(len(entries), limit)), total: len(entries)}
	for _, e := range entries {
		if len(l.names) >= limit {
			l.limited = true
			break
		}
		name := e.Name()
		// Follow symlinks for the type marker only. A link to a directory is a
		// directory as far as the next call is concerned, and a broken link is
		// still worth listing, so a failed stat is not a reason to skip it.
		isDir := e.IsDir()
		if ops != nil && e.Type()&os.ModeSymlink != 0 {
			if st, err := ops.Stat(filepath.Join(dir, name)); err == nil {
				isDir = st.IsDir()
			}
		}
		if isDir {
			name += "/"
			l.dirs++
		} else {
			l.files++
		}
		l.names = append(l.names, name)
	}
	return l
}
