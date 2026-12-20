package projectgit

import (
	"bytes"
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
)

func TestManagedExcludesAndTrackedInventory(t *testing.T) {
	root, git, write := protectedFixture(t)
	write(".pogo/uploads/removed", "tracked in HEAD")
	write("uploads/user-document", "archived by Pogo")
	write("uploads/business", "project data")
	write("public/uploads/assets/app.js", "script")
	write(".github/workflows/ci.yml", "tests")
	git("add", "-A")
	git("commit", "-m", "legacy repo")
	git("rm", ".pogo/uploads/removed")
	write("uploads/.cache/sessions/test.json", `["uploads/user-document","uploads/a [1]*?.md"]`)
	write("uploads/a [1]*?.md", "untracked legacy file")
	write(".pogo-new/pending", "only in index")
	git("add", "--", ".pogo-new/pending")
	write("public/uploads/assets/app.js", "updated script")
	write("uploads/business", "new project data")
	write("nested/uploads/work", "another old session")
	write("nested/uploads/.cache/sessions/x.json", `["uploads/work"]`)
	write("nested/.config/setting", "project preference")
	write(".pogo/cache/x", "host data")
	write("old.tmp", "ignored by owner")
	const own = "# Repository owner rules\r\n*.tmp\r\n"
	write(".git/info/exclude", own)
	beforeTree := git("rev-parse", "HEAD")
	beforeIndex, _ := root.ReadFile(".git/index")
	ctx := context.Background()
	state, err := InspectManaged(ctx, root, nil)
	if err != nil {
		t.Fatal(err)
	}
	expect := []string{".pogo-new/pending", ".pogo/uploads/removed", "uploads/user-document"}
	if !slices.Equal(state.TrackedSystemFiles, expect) || !slices.Equal(state.PossibleLegacyUploads, []string{"uploads/business"}) || state.IgnoreDotDirectories {
		t.Fatalf("unexpected inventory %+v", state)
	}
	if len(state.Changes) != 3 {
		t.Fatalf("expected ordinary dot folder and both project uploads: %+v", state.Changes)
	}
	if got := git("check-ignore", "--", "old.tmp", ".pogo/cache/x", "nested/uploads/work", "uploads/a [1]*?.md", "nested/.config/setting", "uploads/business", "public/uploads/assets/app.js"); got != "old.tmp\n.pogo/cache/x\nnested/uploads/work\nuploads/a [1]*?.md\n" {
		t.Fatalf("native ignores %q", got)
	}
	excludes, _ := root.ReadFile(".git/info/exclude")
	if !strings.HasPrefix(string(excludes), own) {
		t.Fatalf("changed owner rules: %q", excludes)
	}
	fi, _ := root.Stat(".git/info/exclude")
	if _, err := InspectManaged(ctx, root, nil); err != nil {
		t.Fatal(err)
	}
	fi2, _ := root.Stat(".git/info/exclude")
	if !os.SameFile(fi, fi2) {
		t.Fatal("idempotent policy sync rewrote exclude")
	}
	if afterIndex, _ := root.ReadFile(".git/index"); !bytes.Equal(beforeIndex, afterIndex) || git("rev-parse", "HEAD") != beforeTree {
		t.Fatal("inventory modified index or HEAD")
	}
	if _, err := ReviewDiff(ctx, root, "uploads/user-document", "combined", "", ""); !errors.Is(err, ErrInvalid) {
		t.Fatalf("legacy diff: %v", err)
	}
	if _, err := Commit(ctx, root, []string{"uploads/user-document"}, "bad selection", state.Revision); !errors.Is(err, ErrInvalid) {
		t.Fatalf("legacy commit: %v", err)
	}
	if _, err := Commit(ctx, root, []string{"public/uploads/assets/app.js", "uploads/business"}, "project uploads", state.Revision); err != nil {
		t.Fatal(err)
	}
	if got := git("diff-tree", "--no-commit-id", "--name-only", "-r", "HEAD"); got != "public/uploads/assets/app.js\nuploads/business\n" {
		t.Fatal(got)
	}
}

func TestLegacyDotPreferenceMigration(t *testing.T) {
	root, git, write := protectedFixture(t)
	original := "# before\r\n" + previousDots + "\r\n.*/\r\n# own\r\n*.bin\r\n"
	write(".git/info/exclude", original)
	write(".github/workflows/ci", "workflow")
	write(".pogo/uploads/asset", "host")
	write("a.bin", "binary")
	ctx := context.Background()
	state, err := InspectManaged(ctx, root, nil)
	if err != nil || !state.IgnoreDotDirectories || len(state.Changes) != 0 {
		t.Fatalf("migration %+v %v", state, err)
	}
	no := false
	state, err = InspectManaged(ctx, root, &no)
	if err != nil || state.IgnoreDotDirectories || len(state.Changes) != 1 || state.Changes[0].Path != ".github/workflows/ci" {
		t.Fatalf("opt out %+v %v", state, err)
	}
	if got := git("check-ignore", "--", ".github/workflows/ci", ".pogo/uploads/asset", "a.bin"); got != ".pogo/uploads/asset\na.bin\n" {
		t.Fatalf("native selection: %q", got)
	}
	content, _ := root.ReadFile(".git/info/exclude")
	if !strings.HasPrefix(string(content), "# before\r\n") || !strings.HasSuffix(string(content), "# own\r\n*.bin\r\n") {
		t.Fatal(string(content))
	}
	write(".git/info/exclude", ".*/\n# custom")
	if _, err = InspectManaged(ctx, root, &no); err != nil {
		t.Fatal(err)
	}
	if got := git("check-ignore", "--", ".github/workflows/ci"); got != ".github/workflows/ci\n" {
		t.Fatalf("removed user-owned .*/ rule: %q", got)
	}
}

func TestManagedExcludesHonorsExternalLock(t *testing.T) {
	root, _, write := protectedFixture(t)
	original, _ := root.ReadFile(".git/info/exclude")
	write(".git/info/exclude.lock", "native writer")
	if _, err := InspectManaged(context.Background(), root, nil); !errors.Is(err, ErrConflict) {
		t.Fatal(err)
	}
	got, _ := root.ReadFile(".git/info/exclude")
	lock, _ := root.ReadFile(".git/info/exclude.lock")
	if !bytes.Equal(original, got) || string(lock) != "native writer" {
		t.Fatal("replaced externally locked rules")
	}
}

func TestTrackedInventorySurvivesOversizedWorkingFile(t *testing.T) {
	root, git, write := protectedFixture(t)
	write(".pogo/uploads/staged", "host")
	git("add", "--", ".pogo/uploads/staged")
	f, err := root.OpenFile("large", os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		t.Fatal(err)
	}
	if err = f.Truncate(maxBlob + 1); err != nil {
		t.Fatal(err)
	}
	f.Close()
	s, err := InspectManaged(context.Background(), root, nil)
	if !errors.Is(err, ErrTooLarge) || !slices.Equal(s.TrackedSystemFiles, []string{".pogo/uploads/staged"}) {
		t.Fatalf("audit on limited review: %+v %v", s, err)
	}
}
