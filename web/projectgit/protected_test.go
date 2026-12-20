package projectgit

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path"
	"strings"
	"testing"
)

// Native Git creates the protected history and checks exactly which objects
// and index entries survive Pogo's selected commit.
func protectedFixture(t *testing.T) (*os.Root, func(...string) string, func(string, string)) {
	t.Helper()
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git unavailable")
	}
	location := t.TempDir()
	root, err := os.OpenRoot(location)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { root.Close() })
	home := "HOME=" + t.TempDir()
	native := func(args ...string) string {
		t.Helper()
		cmd := exec.Command(git, args...)
		cmd.Dir = location
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), home, "GIT_CONFIG_NOSYSTEM=1", "LC_ALL=C"}
		b, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v: %s", args, err, b)
		}
		return string(b)
	}
	write := func(name, text string) {
		t.Helper()
		if err := root.MkdirAll(path.Dir(name), 0700); err != nil {
			t.Fatal(err)
		}
		if err := root.WriteFile(name, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	native("init", "-b", "main")
	native("config", "user.name", "Test")
	native("config", "user.email", "test@localhost")
	return root, native, write
}

func TestPreviouslyTrackedProtectedPaths(t *testing.T) {
	ctx := context.Background()
	root, git, write := protectedFixture(t)
	private := []string{".pogo/memory/example", ".pogo/uploads/input", ".pogo-backup/data", "nested/.env"}
	for _, name := range private {
		write(name, "in HEAD\n")
	}
	write("code", "original\n")
	git("add", "-A")
	git("commit", "-m", "native import")
	git("checkout", "-b", "feature/uploads")
	importID := strings.TrimSpace(git("rev-parse", "HEAD"))
	firstReview, err := InspectCommit(ctx, root, importID)
	if err != nil || len(firstReview.Changes) != 1 || firstReview.Changes[0].Path != "code" {
		t.Fatalf("visible original commit %+v: %v", firstReview, err)
	}

	write(".pogo/memory/example", "in index\n")
	write(".ssh/new", "added in index\n")
	git("add", "--", ".pogo", ".ssh")
	write(".gnupg/local", "intent to add")
	git("add", "-N", "--", ".gnupg/local")
	git("update-index", "--skip-worktree", ".pogo-backup/data")
	git("rm", "--", ".pogo/uploads/input")
	write(".pogo/memory/example", "worktree only\n")
	// This worktree file exceeds the blob limit. Review and commit must
	// only use its existing HEAD/index metadata.
	f, err := root.OpenFile("nested/.env", os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(maxBlob + 1); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	write("code", "chosen for commit\n")
	before := git("ls-files", "-v", "--stage", "--debug", "--", ".pogo", ".ssh", "uploads", ".pogo-backup", ".gnupg", "nested/.env")
	localConfig := git("config", "--local", "--list")
	s, err := Inspect(ctx, root)
	if err != nil || s.Branch != "feature/uploads" || !s.ProtectedTracked || len(s.Changes) != 1 || s.Changes[0].Path != "code" {
		t.Fatalf("visible working tree %+v: %v", s, err)
	}
	for _, name := range append(private, ".ssh/new") {
		for _, scope := range []string{"combined", "staged", "working", "commit"} {
			if _, err := ReviewDiff(ctx, root, name, scope, importID, ""); !errors.Is(err, ErrInvalid) {
				t.Fatalf("offered protected diff %q %q: %v", scope, name, err)
			}
		}
		if _, err := Commit(ctx, root, []string{name}, "blocked", s.Revision); !errors.Is(err, ErrInvalid) {
			t.Fatalf("offered protected commit %q: %v", name, err)
		}
	}
	if _, err := Commit(ctx, root, []string{"code"}, "reviewed", s.Revision); err != nil {
		t.Fatal(err)
	}
	if changed := git("diff-tree", "--no-commit-id", "-r", "--name-only", "HEAD"); changed != "code\n" {
		t.Fatalf("unexpected commit contents %q", changed)
	}
	if actor := git("show", "-s", "--format=%an <%ae>|%cn <%ce>", "HEAD"); actor != "Pogo <pogo@localhost>|Pogo <pogo@localhost>\n" {
		t.Fatalf("unexpected commit identity %q", actor)
	}
	if got := git("config", "--local", "--list"); got != localConfig {
		t.Fatal("creating a local project commit changed the repository configuration")
	}
	if after := git("ls-files", "-v", "--stage", "--debug", "--", ".pogo", ".ssh", "uploads", ".pogo-backup", ".gnupg", "nested/.env"); before != after {
		t.Fatalf("protected index differs\nbefore %s\nafter %s", before, after)
	}
	git("fsck", "--strict")
	s, err = Inspect(ctx, root)
	if err != nil || !s.ProtectedTracked || len(s.Changes) != 0 {
		t.Fatalf("protected-only changes should be omitted: %+v %v", s, err)
	}
}

func TestIndexOnlyProtectedFileAndHeadCollision(t *testing.T) {
	ctx := context.Background()
	root, git, write := protectedFixture(t)
	write("container/.pogo/uploads/hidden", "staged externally")
	git("add", "--", "container/.pogo/uploads")
	write("readme", "visible")
	state, err := Inspect(ctx, root)
	if err != nil || !state.ProtectedTracked || len(state.Changes) != 1 || state.Changes[0].Path != "readme" {
		t.Fatalf("unborn repository %+v: %v", state, err)
	}
	if _, err := Commit(ctx, root, []string{"readme"}, "first", state.Revision); err != nil {
		t.Fatal(err)
	}
	if got := git("ls-tree", "-r", "--name-only", "HEAD"); got != "readme\n" {
		t.Fatalf("included staged protected file: %q", got)
	}
	git("commit", "-m", "native protected addition")
	head := git("rev-parse", "HEAD")
	if err := root.RemoveAll("container"); err != nil {
		t.Fatal(err)
	}
	write("container", "would replace the old directory")
	git("add", "-A", "--", "container")
	state, err = Inspect(ctx, root)
	if err != nil || len(state.Changes) != 1 || state.Changes[0].Path != "container" {
		t.Fatalf("replacement %+v: %v", state, err)
	}
	idx := git("ls-files", "--stage")
	if _, err := Commit(ctx, root, []string{"container"}, "blocked", state.Revision); !errors.Is(err, ErrConflict) {
		t.Fatalf("replaced parent of protected path: %v", err)
	}
	if git("rev-parse", "HEAD") != head || git("ls-files", "--stage") != idx {
		t.Fatal("ref or index changed after rejection")
	}
}

func TestProtectedClassificationRejectsInvalidMetadata(t *testing.T) {
	for _, name := range []string{"../uploads/name", "uploads/.git/x", ".pogo/NUL\x00", "a/.GIt./b", "uploads/../other", ".pogo/foo:bar"} {
		if classifyPath(name) != invalidPath {
			t.Errorf("%q accepted as repository metadata", name)
		}
	}
}

func TestUnmergedProtectedIndexBlocksCommit(t *testing.T) {
	ctx := context.Background()
	root, git, write := protectedFixture(t)
	write(".pogo/data", "base")
	git("add", "-A")
	git("commit", "-m", "base")
	base := strings.TrimSpace(git("rev-parse", "HEAD"))
	git("checkout", "-b", "topic")
	write(".pogo/data", "topic")
	git("commit", "-am", "topic")
	git("checkout", "main")
	write(".pogo/data", "main")
	git("commit", "-am", "main")
	head := git("rev-parse", "HEAD")
	// Produce unresolved index stages without a MERGE_HEAD marker.
	git("read-tree", "-m", base, "HEAD", "topic")
	conflicted := git("ls-files", "--unmerged")
	if conflicted == "" {
		t.Fatal("expected unresolved native index stages")
	}
	write("public", "review me")
	state, err := Inspect(ctx, root)
	if err != nil || !state.ProtectedTracked || !state.HasConflicts || len(state.Changes) != 1 || state.Changes[0].Path != "public" {
		t.Fatalf("unexpected conflict visibility: %+v %v", state, err)
	}
	if _, err := Commit(ctx, root, []string{"public"}, "blocked", state.Revision); !errors.Is(err, ErrUnmerged) {
		t.Fatalf("expected conflict, got %v", err)
	}
	if git("rev-parse", "HEAD") != head || git("ls-files", "--unmerged") != conflicted {
		t.Fatal("unresolved index or HEAD changed")
	}
}

func TestProtectedGitlinksStillUnsupported(t *testing.T) {
	ctx := context.Background()
	root, git, write := protectedFixture(t)
	write("code", "base")
	git("add", "-A")
	git("commit", "-m", "base")
	base := strings.TrimSpace(git("rev-parse", "HEAD"))
	git("update-index", "--add", "--cacheinfo", "160000,"+base+",.pogo/uploads/dependency")
	if _, err := Inspect(ctx, root); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("accepted protected gitlink in index: %v", err)
	}
	git("commit", "-m", "native gitlink")
	commit := strings.TrimSpace(git("rev-parse", "HEAD"))
	if _, err := InspectCommit(ctx, root, commit); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("accepted protected gitlink in history: %v", err)
	}
}
