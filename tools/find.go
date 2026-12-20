package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
)

// DefaultFindLimit caps how many paths one search returns.
const DefaultFindLimit = 200

// Find locates files by name pattern.
//
// Its reason to exist is the same as ls's: it is read-only, so it does not have
// to go through the approval gate that bash rightly triggers. Without it,
// "where is the config for X" costs the user an approval click, and a gate that
// fires on harmless reads becomes a dialog people dismiss without reading.
type Find struct {
	Cwd string
	// Roots are extra directories this tool may search outside Cwd, already
	// canonical. See tools.CanonicalRoots.
	Roots      []string
	FileAccess *FileAccess
	// handles: work beneath directory handles (file_ops.go). Set by New.
	handles bool
}

type findArgs struct {
	Pattern       string `json:"pattern" required:"true" description:"Filename or relative glob, e.g. '*.go', 'cmd/*/main.go' or '**/deploy.sh'"`
	Path          string `json:"path,omitempty" description:"Search directory (default working directory)"`
	Limit         int    `json:"limit,omitempty" description:"Maximum paths (default 200)"`
	IncludeSystem bool   `json:"include_system,omitempty"`
}

func (*Find) Name() string { return "find" }

func (*Find) Description() string {
	return "Find files recursively. A bare name or glob matches filenames at any depth. With '/', match relative to path: * stays in one segment and ** as a whole segment spans zero or more directories. Skips .git, node_modules and symlinks. Results are relative to the working directory when inside it." + literalPathNote
}

// ExecutionMode is Parallel: searching is read-only and cannot interfere with a
// sibling call.
func (*Find) ExecutionMode() ExecutionMode { return Parallel }

func (t *Find) InputSchema() map[string]any {
	return searchSchema(object([]string{"pattern"}, map[string]any{
		"pattern": prop("string", "Filename or relative glob, e.g. '*.go', 'cmd/*/main.go' or '**/deploy.sh'"),
		"path":    prop("string", "Search directory (default working directory)"),
		"limit":   prop("number", fmt.Sprintf("Maximum paths (default %d)", DefaultFindLimit)),
	}), t.FileAccess)
}

// Schema returns the JSON schema for find tool using reflection.
func (t *Find) Schema() map[string]any {
	return searchSchema(GenerateSchema(reflect.TypeOf(findArgs{})), t.FileAccess)
}

// A slashless pattern keeps find's recursive basename semantics. Only a
// complete ** segment can consume separators. Other stars, character classes
// and escapes keep filepath.Match semantics within each component.
type findGlob []string

func parseFindGlob(pattern string) (findGlob, error) {
	if strings.TrimSpace(pattern) == "" {
		return nil, fmt.Errorf("pattern must not be empty. Use '*' for all filenames")
	}
	if filepath.IsAbs(pattern) {
		return nil, fmt.Errorf("invalid pattern %q. Put the search directory in path and use a relative pattern such as '**/deploy.sh'", pattern)
	}
	parts := strings.Split(filepath.ToSlash(pattern), "/")
	for index, part := range parts {
		if index == 0 && part == "." && len(parts) > 1 {
			continue
		}
		if part == "" || part == "." || part == ".." {
			return nil, fmt.Errorf("invalid pattern %q. Put the directory in path and use a filename or relative glob in pattern", pattern)
		}
		// Match can stop at the first mismatch. Validate even the chunks
		// following a wildcard so a malformed suffix cannot look like a miss.
		start, inClass := 0, false
		for i := 0; i < len(part); i++ {
			switch part[i] {
			case '\\':
				i++
			case '[':
				inClass = true
			case ']':
				inClass = false
			case '*':
				if !inClass {
					if _, err := filepath.Match(part[start:i], ""); err != nil {
						return nil, fmt.Errorf("invalid pattern %q: %w", pattern, err)
					}
					start = i + 1
				}
			}
		}
		if _, err := filepath.Match(part[start:], ""); err != nil {
			return nil, fmt.Errorf("invalid pattern %q: %w", pattern, err)
		}
	}
	// A trailing /** denotes all files below the named directory.
	if len(parts) > 1 && parts[len(parts)-1] == "**" {
		parts = append(parts, "*")
	}
	return parts, nil
}

func (g findGlob) matches(root, path, name string) bool {
	if len(g) == 1 || (len(g) == 2 && g[0] == "**") {
		ok, _ := filepath.Match(g[len(g)-1], name)
		return ok
	}
	// ./file is rooted at the search directory, unlike bare file.
	if g[0] == "." {
		g = g[1:]
	}
	parts := strings.Split(filepath.ToSlash(relTo(root, path)), "/")
	// Match ** as zero components first. On mismatch, extend only the
	// most recent ** by one component. No recursive backtracking.
	p, star, next := 0, -1, 0
	for i := 0; i < len(parts); {
		if p < len(g) {
			if g[p] == "**" {
				star, next = p, i
				p++
				continue
			}
			if ok, _ := filepath.Match(g[p], parts[i]); ok {
				i++
				p++
				continue
			}
		}
		if star < 0 {
			return false
		}
		next++
		i, p = next, star+1
	}
	return p == len(g)
}

func (t *Find) Execute(ctx context.Context, raw json.RawMessage) (Result, error) {
	var a findArgs
	if err := unmarshal(raw, &a); err != nil {
		return Result{}, err
	}
	glob, err := parseFindGlob(a.Pattern)
	if err != nil {
		return Result{}, err
	}

	roots, err := fileAccessRoots(t.Cwd, t.Roots, t.FileAccess)
	if err != nil {
		return Result{}, err
	}
	ops := fileOpsFor(t.handles, t.Cwd, roots, t.FileAccess)
	defer ops.Close()
	root, err := searchRootWith(ops, t.Cwd, a.Path, roots)
	if err != nil {
		return Result{}, projectPathError("find", t.Cwd, a.Path, err)
	}
	limit := a.Limit
	if limit <= 0 {
		limit = DefaultFindLimit
	}
	var hits []string
	limited := false
	prune := workspaceSearchPruner(t.FileAccess, root, a.IncludeSystem, glob)
	stats, err := scanFiles(ops, root, prune, func(path string, d fs.DirEntry) bool {
		if ctx.Err() != nil {
			return false
		}
		if !glob.matches(root, path, d.Name()) {
			return true
		}
		hits = append(hits, relTo(t.Cwd, path))
		if len(hits) >= limit {
			limited = true
			return false
		}
		return true
	})
	if ctx.Err() != nil {
		return Result{}, ctx.Err()
	}
	if err != nil {
		return Result{}, projectPathError("find", t.Cwd, a.Path, err)
	}
	return findResult(a, root, hits, stats, limited, limit), nil
}

func findResult(a findArgs, root string, hits []string, stats scanStats, limited bool, limit int) Result {
	details := FindDetails{
		Pattern: a.Pattern, Path: a.Path, Matches: len(hits),
		Scanned: stats.visited, Truncated: limited || stats.truncated || stats.skipped > 0, LimitHit: limited,
	}
	sort.Strings(hits)
	tr := TruncateHead(strings.Join(hits, "\n"))
	out := tr.Content
	if len(hits) == 0 {
		out = fmt.Sprintf("No files matching %q among %d entries scanned at %q. Searches skip .git, node_modules and symlinks.", a.Pattern, stats.visited, root)
	}
	if notes := searchNotes(limited, stats.truncated, tr.Truncated, limit, "paths"); notes != "" {
		out += "\n\n" + notes
	}
	if stats.skipped > 0 {
		out += fmt.Sprintf("\n\n[Search incomplete. Skipped %d unreadable entries (%d permission denied). Check access or narrow path.]", stats.skipped, stats.denied)
	}
	details.Truncated = details.Truncated || tr.Truncated
	return Result{Text: out, Details: details}
}

// searchNotes renders the "there is more than this" footer shared by find and
// grep. An unqualified truncation is worse than useless: the model needs to know
// whether it is looking at everything.
func searchNotes(limitHit, walkCut, byteCut bool, limit int, unit string) string {
	var notes []string
	if limitHit {
		notes = append(notes, fmt.Sprintf("%d %s limit reached, use limit=%d for more", limit, unit, limit*2))
	}
	if walkCut {
		notes = append(notes, fmt.Sprintf("stopped after %d entries, narrow the search path", maxWalkEntries))
	}
	if byteCut {
		notes = append(notes, formatSize(MaxBytes)+" limit reached")
	}
	if len(notes) == 0 {
		return ""
	}
	return "[" + strings.Join(notes, ". ") + "]"
}
