package tools

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestFindRecursiveSegmentsAcrossSessionRoots(t *testing.T) {
	account := t.TempDir()
	project := filepath.Join(account, "agents", "ag_a")
	all := []string{
		"agents/ag_a/deploy.sh", "agents/ag_a/project/release/bin/deploy.sh",
		"agents/ag_a/release/deploy.sh", "agents/ag_b/deploy.sh", "deploy.sh", "site/deploy.sh",
	}
	for _, name := range append(slices.Clone(all), ".git/deploy.sh", "node_modules/lib/deploy.sh") {
		write(t, account, name, "")
	}
	for _, tc := range []struct {
		cwd, path, glob string
		want            []string
	}{
		{account, "", "**/deploy.sh", all},
		{account, "", "deploy.sh", all},
		{account, "", "./deploy.sh", []string{"deploy.sh"}},
		{account, "", "./**/deploy.sh", all},
		{account, "", "*/deploy.sh", []string{"site/deploy.sh"}},
		{account, "", "s**e/deploy.sh", []string{"site/deploy.sh"}},
		{account, "", "agents/ag_[ab]/deploy.sh", []string{all[0], all[3]}},
		{account, "", "agents/**/release/**/deploy.sh", all[1:3]},
		{account, "", "agents/**/**/deploy.sh", all[:4]},
		{account, "agents/ag_a", "**/deploy.sh", all[:3]},
		{account, "agents/ag_a", "release/**", []string{all[2]}},
		{project, "", "**/deploy.sh", []string{"deploy.sh", "project/release/bin/deploy.sh", "release/deploy.sh"}},
		{project, "", "**/release/**/deploy.sh", []string{"project/release/bin/deploy.sh", "release/deploy.sh"}},
		{project, "", "*/deploy.sh", []string{"release/deploy.sh"}},
	} {
		for _, handles := range []bool{false, true} {
			res, err := runTool(t, &Find{Cwd: tc.cwd, handles: handles}, findArgs{Pattern: tc.glob, Path: tc.path})
			if err != nil {
				t.Fatal(err)
			}
			if got := lines(filepath.ToSlash(res.Text)); !slices.Equal(got, tc.want) {
				t.Errorf("find %q from %q path=%q (handles=%t) got %q, want %q", tc.glob, tc.cwd, tc.path, handles, got, tc.want)
			}
		}
	}
}

func TestFindFullAccessDoesNotRebasePaths(t *testing.T) {
	root := t.TempDir()
	worker := filepath.Join(root, "agents", "ag_a")
	write(t, worker, "bin/deploy.sh", "")
	other := write(t, root, "agents/ag_b/deploy.sh", "")
	access := &FileAccess{Root: root, FullAccess: func() bool { return true }, Confine: true}
	find := &Find{Cwd: worker, FileAccess: access}
	for _, tc := range []struct{ path, want string }{
		{".", "bin/deploy.sh"},
		{filepath.Dir(other), other},
	} {
		res, err := runTool(t, find, findArgs{Pattern: "**/deploy.sh", Path: tc.path})
		if err != nil || filepath.ToSlash(res.Text) != filepath.ToSlash(tc.want) {
			t.Errorf("path=%q: %q, %v", tc.path, res.Text, err)
		}
	}
	_, err := runTool(t, find, findArgs{Pattern: "**/deploy.sh", Path: "agents/ag_b"})
	if !errors.Is(err, fs.ErrNotExist) || !strings.Contains(err.Error(), filepath.Join(worker, "agents/ag_b")) {
		t.Fatalf("missing relative path did not explain the lookup: %v", err)
	}
	access.FullAccess = func() bool { return false }
	if _, err := runTool(t, find, findArgs{Pattern: "**/deploy.sh", Path: root}); err == nil || !strings.Contains(err.Error(), "outside") {
		t.Fatalf("search boundary was lost: %v", err)
	}
}

func TestFindRejectsMalformedSuffixesBeforeWalking(t *testing.T) {
	for _, glob := range []string{"**/[", "unmatched*/file*[", "dir/**/prefix*[a-]", "../*.go", "/tmp/*.go", "dir/"} {
		_, err := runTool(t, &Find{Cwd: t.TempDir()}, findArgs{Pattern: glob, Path: "missing"})
		if err == nil || !strings.Contains(err.Error(), "invalid pattern") {
			t.Errorf("glob %q: %v", glob, err)
		}
	}
}

func TestFindCompleteMissNamesTheSearchRoot(t *testing.T) {
	root := t.TempDir()
	write(t, root, "site/readme.md", "")
	res, err := runTool(t, &Find{Cwd: root}, findArgs{Pattern: "**/deploy.sh", Path: "site"})
	if err != nil || !strings.Contains(res.Text, filepath.Join(root, "site")) || res.Details.(FindDetails).Truncated {
		t.Fatalf("complete search: %+v, %v", res, err)
	}
	if err := os.Symlink("site", filepath.Join(root, "alias")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	_, err = runTool(t, &Find{Cwd: root}, findArgs{Pattern: "**/deploy.sh", Path: "alias"})
	if err == nil || !strings.Contains(err.Error(), "symbolic link") {
		t.Fatalf("unsearched link looked like a miss: %v", err)
	}
}

// Faults from WalkDir are deterministic here even for tests running as root.
type findWalkFixture struct {
	pathOps
	walk func(string, fs.WalkDirFunc) error
}

func (o findWalkFixture) WalkDir(root string, fn fs.WalkDirFunc) error { return o.walk(root, fn) }

func TestFindDistinguishesInaccessibleAndIncompleteSearches(t *testing.T) {
	root := t.TempDir()
	visit := func(string, fs.DirEntry) bool { return true }
	ops := findWalkFixture{walk: func(path string, fn fs.WalkDirFunc) error {
		return fn(path, nil, fs.ErrPermission)
	}}
	if _, err := scanFiles(ops, root, nil, visit); !errors.Is(err, fs.ErrPermission) {
		t.Fatalf("a denied root looked like a successful search: %v", err)
	}
	ops.walk = func(path string, fn fs.WalkDirFunc) error {
		return fn(filepath.Join(path, "skipped-name"), nil, fs.ErrPermission)
	}
	stats, err := scanFiles(ops, root, nil, visit)
	if err != nil || stats.denied != 1 {
		t.Fatalf("skipped subtree: %+v, %v", stats, err)
	}
	for _, hits := range [][]string{nil, {"deploy.sh"}} {
		res := findResult(findArgs{Pattern: "deploy.sh"}, root, hits, stats, false, DefaultFindLimit)
		if !res.Details.(FindDetails).Truncated || !strings.Contains(res.Text, "permission denied") || strings.Contains(res.Text, "skipped-name") {
			t.Errorf("incomplete results: %q", res.Text)
		}
	}
	ops.walk = func(path string, fn fs.WalkDirFunc) error {
		info, err := os.Stat(path)
		if err != nil {
			return err
		}
		d := fs.FileInfoToDirEntry(info)
		for i := 0; i <= maxWalkEntries; i++ {
			if err := fn(path, d, nil); err == filepath.SkipAll {
				return nil
			} else if err != nil {
				return err
			}
		}
		return nil
	}
	stats, err = scanFiles(ops, root, nil, visit)
	if err != nil || !stats.truncated || stats.visited != maxWalkEntries {
		t.Fatalf("entry cap: %+v, %v", stats, err)
	}
	res := findResult(findArgs{Pattern: "deploy.sh"}, root, nil, stats, false, DefaultFindLimit)
	if !res.Details.(FindDetails).Truncated || !strings.Contains(res.Text, "narrow the search path") {
		t.Errorf("missing cap warning: %q", res.Text)
	}
}

func TestLsPathFailuresKeepTheReasonAndContext(t *testing.T) {
	root := t.TempDir()
	write(t, root, "src/a.md", "")
	ls := &Ls{Cwd: root}
	if _, err := runTool(t, ls, lsArgs{Path: "src/missing"}); !errors.Is(err, fs.ErrNotExist) || !strings.Contains(err.Error(), "ls(path=") || !strings.Contains(err.Error(), filepath.Join(root, "src/missing")) {
		t.Fatalf("missing directory: %v", err)
	}
	if _, err := runTool(t, ls, lsArgs{Path: "src/a.md"}); err == nil || !strings.Contains(err.Error(), "Use read") {
		t.Fatalf("ordinary file: %v", err)
	}
	if err := projectPathError("ls", root, "private", fs.ErrPermission); !errors.Is(err, fs.ErrPermission) || !strings.Contains(err.Error(), "Access denied") {
		t.Fatalf("permission failure: %v", err)
	}
	if err := projectPathError("read", root, "secret", ErrMemoryFenced); err != ErrMemoryFenced {
		t.Fatalf("unexpected change to memory refusal: %v", err)
	}
	res, err := ls.Execute(context.Background(), args(t, lsArgs{Path: "src"}))
	if err != nil || res.Text != "a.md" {
		t.Fatalf("listing changed: %q %v", res.Text, err)
	}
}

func TestWorkspacePathHintsPreferRelativePaths(t *testing.T) {
	cwd := t.TempDir()
	for _, tool := range []Tool{&Read{}, &Ls{}, &Find{}, &Grep{}, &Write{}, &Edit{}} {
		if !strings.Contains(tool.Description(), "Prefer paths relative to the working directory") {
			t.Errorf("%s missing relative path guidance", tool.Name())
		}
	}
	external := t.TempDir()
	for _, tc := range []struct{ requested, parent string }{
		{"missing.txt", "."},
		{"src/missing.txt", "src"},
		{filepath.Join(cwd, ".pogo", "uploads", "missing.txt"), filepath.Join(".pogo", "uploads")},
		{"$HOME/wrong/file.txt", "."},
		{filepath.Join(external, "missing.txt"), external},
	} {
		err := projectPathError("read", cwd, tc.requested, fs.ErrNotExist)
		if !errors.Is(err, fs.ErrNotExist) || !strings.Contains(err.Error(), fmt.Sprintf("ls(path=%q)", tc.parent)) {
			t.Errorf("request %q: %v", tc.requested, err)
		}
	}
}
