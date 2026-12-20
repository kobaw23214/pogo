package web

import (
	"context"
	"crypto/sha1"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yosukeno/pogo/web/checkpoint"
	"github.com/yosukeno/pogo/web/projectgit"
)

// A user commit and a turn checkpoint are different baselines. Exercise both
// on the same project, including a turn before the project's first commit.
func TestProjectGitCommitAndTurnUndo(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is required for turn checkpoints")
	}
	parent := t.TempDir()
	project := filepath.Join(parent, "project")
	if err := os.Mkdir(project, 0755); err != nil {
		t.Fatal(err)
	}
	dir, err := os.OpenRoot(project)
	if err != nil {
		t.Fatal(err)
	}
	defer dir.Close()
	ctx := context.Background()
	write := func(name, data string) {
		t.Helper()
		if err := dir.WriteFile(name, []byte(data), 0644); err != nil {
			t.Fatal(err)
		}
	}
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = project
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %s: %v (%s)", args[0], err, out)
		}
		return strings.TrimSpace(string(out))
	}
	if err := projectgit.Init(ctx, dir); err != nil {
		t.Fatal(err)
	}
	write("note.txt", "first version\n")
	write("draft.txt", "leave this out\n")
	shadow, err := checkpoint.NewShadowRepo(filepath.Join(t.TempDir(), "snapshots"), parent)
	if err != nil {
		t.Fatal(err)
	}
	// Desktop integrations and Git hooks may supply a project index in the
	// process environment. Checkpointing must always use its private index.
	t.Setenv("GIT_INDEX_FILE", filepath.Join(project, ".git", "index"))
	if err := shadow.Checkpoint("before-turn"); err != nil {
		t.Fatal(err)
	}
	if _, err := dir.Stat(".git/index"); !os.IsNotExist(err) {
		t.Fatalf("checkpoint staged files in an unborn project: %v", err)
	}
	write("note.txt", "second version\n")
	state, err := projectgit.Inspect(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	commit, err := projectgit.Commit(ctx, dir, []string{"note.txt"}, "Save note", state.Revision)
	if err != nil {
		t.Fatal(err)
	}
	if got := git("ls-tree", "-r", "--name-only", "HEAD"); got != "note.txt" {
		t.Fatalf("unexpected files in commit: %q", got)
	}
	if err := shadow.RestorePaths("before-turn", []string{"project/note.txt"}); err != nil {
		t.Fatal(err)
	}
	if got, err := dir.ReadFile("note.txt"); err != nil || string(got) != "first version\n" {
		t.Fatalf("restored note = %q, error = %v", got, err)
	}
	if got := git("rev-parse", "HEAD"); got != commit {
		t.Fatalf("turn undo moved the project branch: %s", got)
	}
	if got := git("show", ":note.txt"); got != "second version" {
		t.Fatalf("turn undo changed the project index: %q", got)
	}
	if got, err := dir.ReadFile("draft.txt"); err != nil || string(got) != "leave this out\n" {
		t.Fatalf("turn undo changed unrelated draft: %q, error = %v", got, err)
	}

	// A new turn begins with both a staged edit and an unstaged edit in the
	// same file. Its review, undo and redo all work from the working copy.
	write("note.txt", "staged by user\n")
	git("add", "--", "note.txt")
	index, err := dir.ReadFile(".git/index")
	if err != nil {
		t.Fatal(err)
	}
	before := "staged by user\nunstaged by user\n"
	after := before + "agent edit\n"
	write("note.txt", before)
	if err := shadow.Checkpoint("mixed-base"); err != nil {
		t.Fatal(err)
	}
	write("note.txt", after)
	blob := func(s string) string {
		return fmt.Sprintf("%x", sha1.Sum([]byte(fmt.Sprintf("blob %d\x00%s", len(s), s))))
	}
	const path = "project/note.txt"
	review, err := shadow.CaptureReview("mixed-base", "mixed-result", "project",
		map[string]checkpoint.Receipt{path: {Before: blob(before), After: blob(after)}}, false,
		func(p string) bool { return p == path })
	if err != nil || len(review.Files) != 1 || !review.Files[0].CanUndo {
		t.Fatalf("review with pre-existing edits = %+v, %v", review, err)
	}
	for _, action := range []struct {
		point, want string
		redo        bool
	}{{"mixed-base", before, false}, {"mixed-result", after, true}} {
		if err := shadow.RestoreReview(action.point, review.Files, action.redo, nil); err != nil {
			t.Fatal(err)
		}
		got, err := dir.ReadFile("note.txt")
		if err != nil || string(got) != action.want {
			t.Fatalf("workspace after %s = %q, %v", action.point, got, err)
		}
		current, err := dir.ReadFile(".git/index")
		if err != nil || string(current) != string(index) || git("rev-parse", "HEAD") != commit {
			t.Fatalf("review or restore changed the project index or HEAD: %v", err)
		}
	}
}
