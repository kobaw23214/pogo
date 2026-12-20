package checkpoint

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestShadowCheckpointTracksNestedWorkingFiles(t *testing.T) {
	for _, state := range []string{"unborn", "committed"} {
		t.Run(state, func(t *testing.T) {
			r, root := shadowHarness(t)
			project := filepath.Join(root, "project")
			if _, err := r.gitPlain("init", "-q", project); err != nil {
				t.Fatal(err)
			}
			writeRootFile(t, root, ".gitignore", "/project/outer-ignore\n")
			writeRootFile(t, root, "project/.gitignore", "cache/\n")
			writeRootFile(t, root, "project/outer-ignore", "ignored")
			writeRootFile(t, root, "project/cache/large", "ignored")
			writeRootFile(t, root, "project/app.go", "staged")
			if _, err := r.gitPlain("-C", project, "add", "--", "app.go"); err != nil {
				t.Fatal(err)
			}
			if state == "committed" {
				if _, err := r.gitPlain("-C", project, "-c", "user.name=local", "-c", "user.email=local@example.com", "commit", "-qm", "project history"); err != nil {
					t.Fatal(err)
				}
			}
			index := readRootFile(t, project, ".git/index")
			head := readRootFile(t, project, ".git/HEAD")
			writeRootFile(t, root, "project/app.go", "working")
			if err := r.Checkpoint("before"); err != nil {
				t.Fatal(err)
			}
			tree, err := r.git("ls-tree", "-r", "refs/checkpoints/before")
			if err != nil || strings.Contains(tree, "160000") || !strings.Contains(tree, "project/app.go") ||
				strings.Contains(tree, ".git/") || strings.Contains(tree, "outer-ignore") || strings.Contains(tree, "cache/") {
				t.Fatalf("shadow tree = %s, %v", tree, err)
			}
			writeRootFile(t, root, "project/app.go", "edited")
			writeRootFile(t, root, "project/new.txt", "created")
			changes, ok := r.Preview("before")
			list := changeSet(changes)
			if !ok || list["project/app.go"] != "M" || list["project/new.txt"] != "A" || len(list) != 2 {
				t.Fatalf("preview = %v, %v", list, ok)
			}
			if err := r.RestoreUnder("before", "project"); err != nil {
				t.Fatal(err)
			}
			if got := readRootFile(t, root, "project/app.go"); got != "working" {
				t.Fatalf("restored %q", got)
			}
			if _, err := os.Stat(filepath.Join(project, "new.txt")); !os.IsNotExist(err) {
				t.Fatal("created file survived rewind")
			}
			if readRootFile(t, project, ".git/index") != index || readRootFile(t, project, ".git/HEAD") != head {
				t.Fatal("shadow checkpoint changed project Git metadata")
			}
			if err := r.RestorePaths("before", []string{"project/.git/HEAD"}); err == nil {
				t.Fatal("metadata is not a restorable file")
			}
			if err := r.Restore("before"); err != nil {
				t.Fatal(err)
			}
			if readRootFile(t, project, "cache/large") != "ignored" {
				t.Fatal("rewind changed ignored data")
			}
		})
	}
}

func TestLegacyGitlinkRequiresFreshCheckpoint(t *testing.T) {
	r, root := shadowHarness(t)
	project := filepath.Join(root, "nested")
	if _, err := r.gitPlain("init", "-q", project); err != nil {
		t.Fatal(err)
	}
	if _, err := r.gitPlain("-C", project, "-c", "user.name=local", "-c", "user.email=local@example.com",
		"commit", "--allow-empty", "-qm", "first"); err != nil {
		t.Fatal(err)
	}
	writeRootFile(t, root, "other/safe", "saved")
	if _, err := r.git("add", "-A"); err != nil {
		t.Fatal(err)
	}
	if _, err := r.git("-c", "user.name=pogo", "-c", "user.email=pogo@local", "commit", "-qm", "legacy"); err != nil {
		t.Fatal(err)
	}
	if _, err := r.git("update-ref", "refs/checkpoints/legacy", "HEAD"); err != nil {
		t.Fatal(err)
	}
	writeRootFile(t, project, "file", "important")
	if _, ok := r.Preview("legacy"); ok {
		t.Fatal("a gitlink is not a complete file snapshot")
	}
	if err := r.RestorePaths("legacy", []string{"nested/file"}); !errors.Is(err, errGitlink) {
		t.Fatalf("legacy restore = %v", err)
	}
	writeRootFile(t, root, "other/safe", "edited")
	if err := r.RestorePaths("legacy", []string{"other/safe"}); err != nil || readRootFile(t, root, "other/safe") != "saved" {
		t.Fatalf("unrelated file restore = %v", err)
	}
	writeRootFile(t, root, "other/added", "new")
	if err := r.RestoreUnder("legacy", "other"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "other", "added")); !os.IsNotExist(err) {
		t.Fatalf("unrelated folder restore left a new file")
	}
	if err := r.Checkpoint("current"); err != nil {
		t.Fatal(err)
	}
	if err := r.Restore("legacy"); !errors.Is(err, errGitlink) {
		t.Fatalf("historic restore = %v", err)
	}
	data, err := r.git("show", "refs/checkpoints/current:nested/file")
	if err != nil || data != "important" {
		t.Fatalf("fresh snapshot = %q, %v", data, err)
	}
}

func TestRestoreDoesNotOverwriteNestedRepositoryWithBlob(t *testing.T) {
	r, root := shadowHarness(t)
	writeRootFile(t, root, "project", "previous file")
	if err := r.Checkpoint("before"); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "project")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if _, err := r.gitPlain("init", "-q", path); err != nil {
		t.Fatal(err)
	}
	if err := r.Restore("before"); err == nil {
		t.Fatal("reset must not destroy a repository to make room for a blob")
	}
	if _, err := os.Stat(filepath.Join(path, ".git", "HEAD")); err != nil {
		t.Fatal(err)
	}
	writeRootFile(t, path, "app", "new project")
	if err := r.Checkpoint("after"); err != nil {
		t.Fatal(err)
	}
	if data, err := r.git("show", "refs/checkpoints/after:project/app"); err != nil || data != "new project" {
		t.Fatalf("replacement project snapshot = %q, %v", data, err)
	}
}

func TestProjectInitializedBetweenCheckpoints(t *testing.T) {
	r, root := shadowHarness(t)
	const dir = ":project"
	writeRootFile(t, root, dir+"/tracked.txt", "first")
	if err := r.Checkpoint("before-init"); err != nil {
		t.Fatal(err)
	}
	project := filepath.Join(root, dir)
	if _, err := r.gitPlain("init", "-q", project); err != nil {
		t.Fatal(err)
	}
	writeRootFile(t, root, dir+"/tracked.txt", "second")
	const path = dir + "/新 文件[*].txt"
	writeRootFile(t, root, path, "added")
	if err := r.Checkpoint("after-init"); err != nil {
		t.Fatal(err)
	}
	writeRootFile(t, root, path, "third")
	if err := r.RestorePaths("after-init", []string{path}); err != nil {
		t.Fatal(err)
	}
	if readRootFile(t, root, path) != "added" {
		t.Fatal("selected path was not restored")
	}
	if err := r.Restore("before-init"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(project, ".git", "HEAD")); err != nil {
		t.Fatal(err)
	}
	if readRootFile(t, root, dir+"/tracked.txt") != "first" {
		t.Fatal("pre-init file was not restored")
	}
	if _, err := os.Stat(filepath.Join(root, path)); !os.IsNotExist(err) {
		t.Fatal("file created after initialization survived rewind")
	}
}

func TestNestedWorkingFilesCountTowardBudget(t *testing.T) {
	r, root := shadowHarness(t)
	r.maxBytes = 16
	project := filepath.Join(root, "project")
	if _, err := r.gitPlain("init", "-q", project); err != nil {
		t.Fatal(err)
	}
	writeRootFile(t, project, "large", strings.Repeat("x", 1024))
	if err := r.Checkpoint("too-large"); !errors.Is(err, errTooLarge) {
		t.Fatalf("budget = %v", err)
	}
}
