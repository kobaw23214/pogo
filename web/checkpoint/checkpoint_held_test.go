//go:build unix

package checkpoint

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/yosukeno/pogo/tools"
)

// Restoring a path the checkpoint did not have removes it. With a directory
// on the way swapped for a link after the guard looked, the removal by path
// lands outside (the control); beneath a handle it does not.
func TestRestoreRemovesNothingThroughASwappedDirectory(t *testing.T) {
	for _, handles := range []bool{false, true} {
		t.Run(map[bool]string{false: "by path", true: "beneath a handle"}[handles], func(t *testing.T) {
			t.Setenv(tools.EnvFileHandles, map[bool]string{false: "0", true: ""}[handles])
			root, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			outside, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			repo, err := NewShadowRepo(t.TempDir(), root)
			if err != nil {
				t.Skipf("no git: %v", err)
			}
			if err := os.WriteFile(filepath.Join(root, "kept.txt"), []byte("kept\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := repo.Checkpoint("before"); err != nil {
				t.Fatal(err)
			}
			dir := filepath.Join(root, "late")
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			for _, d := range []string{dir, outside} {
				if err := os.WriteFile(filepath.Join(d, "new.txt"), []byte("made after\n"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			done := false
			restore := tools.SetFileOpProbeForTest(func(string, string) {
				if done {
					return
				}
				done = true
				if err := os.Rename(dir, dir+".moved"); err != nil {
					t.Errorf("the swap: %v", err)
				}
				if err := os.Symlink(outside, dir); err != nil {
					t.Errorf("the swap: %v", err)
				}
			})
			err = repo.RestorePaths("before", []string{"late/new.txt"})
			restore()
			_, statErr := os.Stat(filepath.Join(outside, "new.txt"))
			removedOutside := os.IsNotExist(statErr)
			switch {
			case !done:
				t.Fatal("the removal did not reach the moment of the swap")
			case !handles && !removedOutside:
				t.Errorf("the control did not remove the file outside (%v): this case no longer shows what the handle is for", err)
			case handles && removedOutside:
				t.Error("beneath a handle the removal followed the swapped directory")
			case handles && err == nil:
				t.Error("beneath a handle the restore reported success after the swap")
			}
		})
	}
}
