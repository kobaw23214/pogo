package tools

import (
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"
	"syscall"
)

// Show the session-relative lookup that actually failed. Granting access to
// another directory never makes it a second base for relative paths.
func projectPathError(tool, cwd, requested string, err error) error {
	if err == nil || errors.Is(err, ErrMemoryFenced) || errors.Is(err, ErrWorkspaceOutside) {
		return err
	}
	if requested == "" {
		requested = "."
	}
	lookup := requested
	if !filepath.IsAbs(lookup) {
		lookup = filepath.Join(cwd, lookup)
	}
	lookup = filepath.Clean(lookup)
	var hint string
	switch {
	case errors.Is(err, fs.ErrNotExist):
		if strings.HasPrefix(requested, "~") || strings.Contains(requested, "$HOME") {
			hint = `Path not found. ~ and $HOME are literal here. Check ls(path=".") and use a relative path.`
		} else {
			hint = fmt.Sprintf("Path not found. Check the spelling and parent with ls(path=%q).", relTo(cwd, filepath.Dir(lookup)))
		}
	case errors.Is(err, fs.ErrPermission):
		hint = "Access denied. The contents are unknown. Check the directory permissions or choose an accessible path."
	case errors.Is(err, syscall.ENOTDIR):
		hint = "A path component is a file. Check its parent with ls and use read for a file."
	case strings.Contains(err.Error(), "outside the working directory"):
		return fmt.Errorf("%s: %w. This path was not inspected. Check ls(path=\".\") and use the file's exact relative path within this workspace", tool, err)
	default:
		return err
	}
	return fmt.Errorf("%s: %s Requested %q from working directory %q, resolved to %q: %w", tool, hint, requested, cwd, lookup, err)
}

// maxWalkEntries bounds how many filesystem entries one search visits.
//
// The limits on results are not enough on their own: a search that matches
// nothing still has to walk everything, and a stray `find` at the filesystem root
// would sit there for minutes with no output to show it was working. This turns
// that into a bounded walk with a note saying it was cut short.
const maxWalkEntries = 200_000

// prunedDirs are skipped by both search tools.
//
// Deliberately just these two rather than "every dotted directory": .git and
// node_modules are the ones that make a walk pathological, while .github,
// .pogo and friends hold files a coding agent has real reason to search. No
// .gitignore support — that would need a parser and would surprise anyone
// searching for a build artefact on purpose.
var prunedDirs = map[string]bool{
	".git":         true,
	"node_modules": true,
}

// workspaceInternalDir recognizes only Pogo's known housekeeping directories.
// In particular, uploads/.cache outside .pogo can belong to a user project.
func workspaceInternalDir(path string) bool {
	switch filepath.Base(path) {
	case "memory", "doc-updates":
		return filepath.Base(filepath.Dir(path)) == ".pogo"
	case ".cache":
		parent := filepath.Dir(path)
		return filepath.Base(parent) == "uploads" && filepath.Base(filepath.Dir(parent)) == ".pogo"
	}
	return false
}

func searchSchema(schema map[string]any, access *FileAccess) map[string]any {
	props := schema["properties"].(map[string]any)
	if access == nil || access.Workspace == nil {
		delete(props, "include_system")
	} else {
		props["include_system"] = prop("boolean", "Include accessible Pogo memory, upload caches and document history. By default, name the directory explicitly in path or in a glob.")
		if _, ok := props["include"]; ok {
			props["include"] = prop("string", "Filename or relative glob as in find, e.g. '*.go' or 'src/**/*.go'")
		}
	}
	return schema
}

// Naming an internal directory in a glob opts in to that directory. A broad
// search for .pogo/uploads/** still skips cached metadata. Access checks are
// always performed by fileOps, including for explicit roots and patterns.
func workspaceSearchPruner(access *FileAccess, root string, includeSystem bool, glob findGlob) func(string) bool {
	if access == nil || access.Workspace == nil || includeSystem {
		return nil
	}
	dirs := glob[:max(0, len(glob)-1)]
	return func(path string) bool {
		if !workspaceInternalDir(path) {
			return false
		}
		// A project folder called memory in src/memory/** does not opt in
		// to src/memory/.pogo/memory. Match the full prefix at this depth.
		name := filepath.Base(path)
		for i, part := range dirs {
			if part == name && (i > 0 || filepath.Dir(path) == root) && dirs[:i+1].matches(root, path, name) {
				return false
			}
		}
		return true
	}
}

// searchRoot resolves the directory a search starts from, applying the same
// read-only widening as read and ls.
func searchRoot(cwd, path string, roots []string) (string, error) {
	return searchRootWith(pathOps{}, cwd, path, roots)
}

// searchRootWith is searchRoot through an execution's fileOps.
func searchRootWith(ops fileOps, cwd, path string, roots []string) (string, error) {
	if path == "" {
		path = "."
	}
	dir, err := resolve(cwd, path, roots...)
	if err != nil {
		return "", err
	}
	// Both a single file and a directory are valid search roots.
	_, err = ops.Stat(dir)
	return dir, err
}

// walkFiles visits regular files under root, pruning noisy directories and
// stopping at maxWalkEntries. visit returns false to stop early.
//
// Symlinks are not followed: WalkDir hands back the link itself, which keeps the
// walk finite without needing cycle detection.
func walkFiles(root string, visit func(path string, d fs.DirEntry) bool) (visited int, truncated bool) {
	stats, _ := scanFiles(pathOps{}, root, nil, visit)
	return stats.visited, stats.truncated
}

type scanStats struct {
	visited, skipped, denied int
	truncated                bool
}

// A failure at the search root is an error. Below it keep usable results and
// report how much of the search was inaccessible, without naming private paths.
func scanFiles(ops fileOps, root string, prune func(string) bool, visit func(path string, d fs.DirEntry) bool) (stats scanStats, err error) {
	// A single file as the root is walked as itself, which is what makes
	// "grep this one file" work without a special case at the call site.
	st, err := ops.Stat(root)
	if err != nil {
		return stats, err
	}
	if !st.IsDir() {
		stats.visited = 1
		visit(root, fs.FileInfoToDirEntry(st))
		return stats, nil
	}

	err = ops.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if path == root {
				return err
			}
			stats.skipped++
			if errors.Is(err, fs.ErrPermission) {
				stats.denied++
			}
			if d != nil && d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if stats.visited >= maxWalkEntries {
			stats.truncated = true
			return filepath.SkipAll
		}
		stats.visited++
		if path == root && d.Type()&fs.ModeSymlink != 0 {
			return fmt.Errorf("search directory %q is a symbolic link. Searches do not follow links. Set path to an accessible directory directly", root)
		}
		if d.IsDir() {
			if path != root && (prunedDirs[d.Name()] || prune != nil && prune(path)) {
				return fs.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		if !visit(path, d) {
			return filepath.SkipAll
		}
		return nil
	})
	return stats, err
}

// relTo renders a path for output: relative to base when it is underneath it,
// absolute otherwise. Relative paths are shorter and are what the model should
// pass to read next.
func relTo(base, path string) string {
	rel, err := filepath.Rel(base, path)
	if err != nil || strings.HasPrefix(rel, "..") {
		return path
	}
	return rel
}
