package checkpoint

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/yosukeno/pogo/internal/workspacepaths"
	"github.com/yosukeno/pogo/tools"
)

var errGitlink = fmt.Errorf("%w: Git repository pointer has no saved file contents", ErrNoCheckpoint)

func nulPaths(out string) []string {
	if out == "" {
		return nil
	}
	return strings.Split(strings.TrimSuffix(out, "\x00"), "\x00")
}

func inputPaths(paths []string) *strings.Reader {
	return strings.NewReader(strings.Join(paths, "\x00") + "\x00")
}

func checkpointMetadata(path string) bool {
	for _, part := range strings.Split(filepath.ToSlash(path), "/") {
		if strings.EqualFold(part, ".git") || workspacepaths.IsSystemComponent(part) {
			return true
		}
	}
	return false
}

// Index and tree output both start with the octal mode and separate the
// literal name from the metadata with a tab.
func gitlinks(out string) []string {
	var links []string
	for _, entry := range nulPaths(out) {
		if strings.HasPrefix(entry, "160000 ") {
			_, path, ok := strings.Cut(entry, "\t")
			if ok {
				links = append(links, path)
			}
		}
	}
	return links
}

func (r *ShadowRepo) indexGitlinks() ([]string, error) {
	out, err := r.git("ls-files", "--stage", "-z")
	return gitlinks(out), err
}

// Git's outer untracked scan reports an embedded repository as one directory.
// Scan each such directory as a work tree of the shadow repository with an
// empty private index. This reads working files and ignores from disk; the
// project's branches, index, ignore config and hooks are never used.
func (r *ShadowRepo) untrackedFiles(legacyLinks []string, scope ...string) ([]string, error) {
	// --killed includes a working directory that has replaced a tracked
	// blob. The occupied index name otherwise hides all its new children.
	limit := int64(0)
	if len(scope) > 0 {
		limit = maxReviewListing
	}
	args := []string{"--git-dir=" + r.dir, "--work-tree=" + r.root, "--literal-pathspecs", "ls-files", "--others", "--killed", "--exclude-standard", "-z", "--"}
	out, err := runShadowGitLimited(nil, "", limit, append(args, scope...)...)
	if err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(r.root)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	legacy := workspacepaths.NewLegacyFilter(root)
	var nested, leaves []string
	found := make(map[string]bool)
	classify := func(raw string) error {
		name := strings.TrimSuffix(raw, "/")
		if found[name] || checkpointMetadata(name) {
			return nil
		}
		if !fs.ValidPath(name) || name == "." || !filepath.IsLocal(filepath.FromSlash(name)) {
			return fmt.Errorf("invalid path in shadow index: %q", name)
		}
		if owned, err := legacy.Contains(name); err != nil {
			return err
		} else if owned {
			return nil
		}
		if limit > 0 && len(found) >= maxReviewCandidates {
			return errListingLimit
		}
		found[name] = true
		info, err := root.Lstat(filepath.FromSlash(name))
		if os.IsNotExist(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if info.IsDir() {
			nested = append(nested, name)
		} else if info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
			leaves = append(leaves, name)
		}
		return nil
	}
	for _, path := range append(nulPaths(out), legacyLinks...) {
		if err := classify(path); err != nil {
			return nil, err
		}
	}
	if len(nested) == 0 {
		return leaves, nil
	}
	temp, err := os.MkdirTemp(r.dir, "scan-index-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(temp)
	emptyIndex := filepath.Join(temp, "index")
	outerCount := len(leaves)
	for len(nested) > 0 {
		dir := nested[0]
		nested = nested[1:]
		out, err := runShadowGitLimited(nil, emptyIndex, limit, "--git-dir="+r.dir,
			"--work-tree="+filepath.Join(r.root, filepath.FromSlash(dir)),
			"ls-files", "--others", "--exclude-standard", "-z")
		if err != nil {
			return nil, err
		}
		for _, path := range nulPaths(out) {
			if err := classify(dir + "/" + path); err != nil {
				return nil, err
			}
		}
	}
	// A rule in an ancestor .gitignore or the shadow repo's info/exclude
	// still applies below the embedded root. Ask about the exact leaf names.
	inner := leaves[outerCount:]
	if len(inner) == 0 {
		return leaves, nil
	}
	// check-ignore rejects literal pathspec magic. A "./" prefix keeps a
	// leading colon in a real filename from being interpreted as magic.
	queries := make([]string, len(inner))
	for i, path := range inner {
		queries[i] = "./" + path
	}
	ignored, err := runShadowGit(inputPaths(queries), emptyIndex, "--git-dir="+r.dir,
		"--work-tree="+r.root, "check-ignore", "--no-index", "-z", "--stdin")
	if err != nil {
		var status *exec.ExitError
		if !errors.As(err, &status) || status.ExitCode() != 1 {
			return nil, err
		}
	}
	skip := make(map[string]bool)
	for _, path := range nulPaths(ignored) {
		skip[strings.TrimPrefix(path, "./")] = true
	}
	for _, path := range inner {
		if !skip[path] {
			leaves[outerCount] = path
			outerCount++
		}
	}
	return leaves[:outerCount], nil
}

func (r *ShadowRepo) updateIndex(paths []string, opts ...string) error {
	if len(paths) == 0 {
		return nil
	}
	args := append([]string{"--git-dir=" + r.dir, "--work-tree=" + r.root, "update-index"}, opts...)
	_, err := runShadowGit(inputPaths(paths), "", append(args, "-z", "--stdin")...)
	return err
}

func (r *ShadowRepo) stageData(newFiles, legacyLinks []string) error {
	if err := r.updateIndex(legacyLinks, "--force-remove"); err != nil {
		return err
	}
	if _, err := r.git("add", "-u"); err != nil {
		return err
	}
	// Exact file names avoid add -A's implicit conversion of a directory to
	// a gitlink. The final index check also catches a concurrent file swap.
	if err := r.updateIndex(newFiles, "--add", "--remove", "--replace"); err != nil {
		return err
	}
	links, err := r.indexGitlinks()
	if err == nil && len(links) != 0 {
		return errGitlink
	}
	return err
}

func (r *ShadowRepo) restorableTree(commit string, scope []string) error {
	tree, err := r.git("ls-tree", "-r", "-z", commit)
	if err != nil {
		return err
	}
	links, err := r.indexGitlinks()
	if err != nil {
		return err
	}
	for _, link := range append(gitlinks(tree), links...) {
		if len(scope) == 0 {
			return errGitlink
		}
		for _, path := range scope {
			if path == "." || path == link || strings.HasPrefix(path, link+"/") || strings.HasPrefix(link, path+"/") {
				return errGitlink
			}
		}
	}
	return nil
}

// reset --hard can replace an entire untracked directory if an older
// snapshot has a blob at that location. An embedded repository in its way
// must survive the rewind, including its uncommitted index and refs.
func (r *ShadowRepo) guardReplacements(commit string, scope []string) error {
	args := []string{"--literal-pathspecs", "ls-tree", "-r", "--name-only", "-z", commit, "--"}
	out, err := r.git(append(args, scope...)...)
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(r.root)
	if err != nil {
		return err
	}
	defer root.Close()
	legacy := workspacepaths.NewLegacyFilter(root)
	for _, path := range nulPaths(out) {
		dir := filepath.Join(r.root, filepath.FromSlash(path))
		info, err := os.Lstat(dir)
		if err != nil || !info.IsDir() {
			continue
		}
		if err := filepath.WalkDir(dir, func(item string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if strings.EqualFold(entry.Name(), ".git") {
				return fmt.Errorf("restoring %q would overwrite a Git repository", path)
			}
			itemPath, err := filepath.Rel(r.root, item)
			if err != nil {
				return err
			}
			owned, err := legacy.Contains(filepath.ToSlash(itemPath))
			if err != nil {
				return err
			}
			if owned || workspacepaths.IsSystemComponent(entry.Name()) {
				return fmt.Errorf("restoring %q would overwrite Pogo system files", path)
			}
			return nil
		}); err != nil {
			return err
		}
	}
	return nil
}

// Remove only enumerated workspace leaves and their emptied parents. A broad
// git clean would also delete legacy attachments beside untracked project files.
func (r *ShadowRepo) cleanData(dir string) error {
	paths, err := r.untrackedFiles(nil)
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(r.root)
	if err != nil {
		return err
	}
	defer root.Close()
	legacy := workspacepaths.NewLegacyFilter(root)
	files := tools.FilesIn(r.root, r.root, false)
	defer files.Close()
	for _, p := range paths {
		if dir != "" && p != dir && !strings.HasPrefix(p, dir+"/") {
			continue
		}
		absolute := filepath.Join(r.root, filepath.FromSlash(p))
		real, err := realRel(r.root, absolute)
		if err != nil || checkpointMetadata(real) {
			return fmt.Errorf("cannot clean %q outside checkpoint data", p)
		}
		owned, err := legacy.Contains(filepath.ToSlash(real))
		if err != nil {
			return err
		}
		if owned {
			continue
		}
		if err := files.Remove(absolute); err != nil && !os.IsNotExist(err) {
			return err
		}
		for parent := filepath.Dir(p); parent != "." && parent != dir; parent = filepath.Dir(parent) {
			if err := root.Remove(parent); err != nil {
				break
			}
		}
	}
	return nil
}
