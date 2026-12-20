package checkpoint

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// Drop deletes the named restore points' refs: a deleted conversation's
// checkpoints, named after its transcript's records. Their commits stay
// reachable through the chain until a prune rewrites it (Prune); nothing
// names them any more, so no rewind can reach them. Names the repository does
// not have are skipped, so the call can be repeated.
func (r *ShadowRepo) Drop(names []string) error {
	want := map[string]bool{}
	for _, name := range names {
		if validCheckpointName(name) {
			want["refs/checkpoints/"+name] = true
		}
	}
	if len(want) == 0 {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	out, err := r.git("for-each-ref", "--format=%(refname)", "refs/checkpoints/")
	if err != nil {
		return err
	}
	var stdin strings.Builder
	for _, ref := range strings.Fields(out) {
		if want[ref] {
			stdin.WriteString("delete " + ref + "\n")
		}
	}
	if stdin.Len() == 0 {
		return nil
	}
	_, err = runShadowGit(strings.NewReader(stdin.String()), "", "--git-dir="+r.dir, "--work-tree="+r.root, "update-ref", "--stdin")
	return err
}

// Untrack takes a folder of the work tree out of the shadow index: a deleted
// Agent's folder, whose files the next checkpoint would drop anyway. The
// commits that hold them stay until a prune; the index, which lists the
// names, no longer does.
func (r *ShadowRepo) Untrack(rel string) error {
	rel = filepath.ToSlash(filepath.Clean(rel))
	if rel == "." || rel == "" || filepath.IsAbs(rel) || strings.HasPrefix(rel, "../") || rel == ".." {
		return errors.New("checkpoint: invalid folder")
	}
	if _, err := os.Stat(filepath.Join(r.dir, "index")); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, err := r.git("rm", "-r", "-q", "-f", "--cached", "--ignore-unmatch", "--", ":(literal)"+rel); err != nil {
		return err
	}
	// The index's tree cache keeps the folder's name, marked out of date,
	// until a tree is written from the index; that drops it.
	_, _ = r.git("write-tree")
	return nil
}

// Exists reports whether a workspace has a shadow repository at all, without
// making one: a deletion has nothing to clean in a workspace that never had a
// checkpoint, and must not create one to find out.
func Exists(sessionDir, cwd string) bool {
	_, err := os.Stat(filepath.Join(Dir(sessionDir, cwd), "HEAD"))
	return err == nil
}

// validCheckpointName is what a transcript record id can be: the names are
// written into a git ref, so nothing that could step out of refs/checkpoints/.
func validCheckpointName(name string) bool {
	if name == "" || len(name) > 128 {
		return false
	}
	for _, c := range name {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
			return false
		}
	}
	return true
}
