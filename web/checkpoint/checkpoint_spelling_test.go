//go:build unix

package checkpoint

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/yosukeno/pogo/tools"
)

// A path spelled through a link outside the work tree that leads into it —
// /tmp for /private/tmp, or a model's absolute path from `pwd -P` — names a
// file in the tree, and is put back like any other. Named as spelled, git was
// asked for a path outside its tree, found none in the checkpoint, and the
// file a turn had changed was removed instead of restored.
func TestRestorePathsThroughAnOutsideSpelling(t *testing.T) {
	for _, handles := range []bool{false, true} {
		t.Run(map[bool]string{false: "by path", true: "beneath a handle"}[handles], func(t *testing.T) {
			t.Setenv(tools.EnvFileHandles, map[bool]string{false: "0", true: ""}[handles])
			root, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			alias := filepath.Join(t.TempDir(), "alias")
			if err := os.Symlink(root, alias); err != nil {
				t.Fatal(err)
			}
			repo, err := NewShadowRepo(t.TempDir(), root)
			if err != nil {
				t.Skipf("no git: %v", err)
			}
			writeRootFile(t, root, "A/a.txt", "v1")
			writeRootFile(t, root, "A/gone/g.txt", "g1")
			if err := repo.Checkpoint("before"); err != nil {
				t.Fatal(err)
			}
			writeRootFile(t, root, "A/a.txt", "v2")
			writeRootFile(t, root, "A/new.txt", "new")
			if err := os.RemoveAll(filepath.Join(root, "A", "gone")); err != nil {
				t.Fatal(err)
			}
			err = repo.RestorePaths("before", []string{
				filepath.Join(alias, "A", "a.txt"),
				filepath.Join(alias, "A", "new.txt"),
				filepath.Join(alias, "A", "gone", "g.txt"), // its directory is gone too
			})
			if err != nil {
				t.Fatal(err)
			}
			if got := readRootFile(t, root, "A/a.txt"); got != "v1" {
				t.Errorf("a.txt = %q, want v1 put back", got)
			}
			if got := readRootFile(t, root, "A/gone/g.txt"); got != "g1" {
				t.Errorf("gone/g.txt = %q, want g1 put back", got)
			}
			if _, err := os.Lstat(filepath.Join(root, "A", "new.txt")); !os.IsNotExist(err) {
				t.Errorf("new.txt, made after the checkpoint, is still there (%v)", err)
			}
		})
	}
}
