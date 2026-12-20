package checkpoint

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/yosukeno/pogo/internal/workspacepaths"
)

// Filter the private shadow index, including entries indexed before system
// paths were excluded. The workspace project's index and refs are untouched.
func (r *ShadowRepo) excludedPaths(names string) ([]string, error) {
	root, err := os.OpenRoot(r.root)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	legacy := workspacepaths.NewLegacyFilter(root)
	var excluded []string
	for _, name := range nulPaths(names) {
		if checkpointMetadata(name) {
			excluded = append(excluded, name)
			continue
		}
		owned, err := legacy.Contains(name)
		if err != nil {
			return nil, err
		}
		if owned {
			excluded = append(excluded, name)
		}
	}
	return excluded, nil
}

func (r *ShadowRepo) excludeSystemIndex() error {
	names, err := r.git("ls-files", "-z")
	if err != nil {
		return err
	}
	paths, err := r.excludedPaths(names)
	if err != nil {
		return err
	}
	return r.updateIndex(paths, "--force-remove")
}

// A saved pre-upgrade tree may itself contain attachments. Restore a filtered
// tree through a private temporary index while retaining the original ref.
func (r *ShadowRepo) workspaceTree(commit string) (string, error) {
	names, err := r.git("ls-tree", "-r", "--name-only", "-z", commit)
	if err != nil {
		return "", err
	}
	excluded, err := r.excludedPaths(names)
	if err != nil || len(excluded) == 0 {
		return commit, err
	}
	tmp, err := os.MkdirTemp(r.dir, "restore-tree-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmp)
	index := filepath.Join(tmp, "index")
	gitdir := "--git-dir=" + r.dir
	worktree := "--work-tree=" + r.root
	if _, err = runShadowGit(nil, index, gitdir, worktree, "read-tree", commit); err != nil {
		return "", err
	}
	if _, err = runShadowGit(inputPaths(excluded), index, gitdir, worktree, "update-index", "--force-remove", "-z", "--stdin"); err != nil {
		return "", err
	}
	tree, err := runShadowGit(nil, index, gitdir, worktree, "write-tree")
	return strings.TrimSpace(tree), err
}
