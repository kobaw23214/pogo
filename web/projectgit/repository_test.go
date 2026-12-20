package projectgit

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestSelectedCommitsInteroperateWithGit(t *testing.T) {
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git unavailable")
	}
	location := t.TempDir()
	dir, err := os.OpenRoot(location)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { dir.Close() })
	ctx := context.Background()
	write := func(path, content string) {
		t.Helper()
		if err := dir.WriteFile(path, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
	native := func(args ...string) string {
		t.Helper()
		cmd := exec.Command(git, args...)
		cmd.Dir = location
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir(), "GIT_CONFIG_NOSYSTEM=1", "LC_ALL=C"}
		b, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v: %s", args, err, b)
		}
		return string(b)
	}
	state := func() State {
		t.Helper()
		v, err := Inspect(ctx, dir)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	check := func(v string) {
		t.Helper()
		if got := native("status", "--porcelain"); got != v {
			t.Errorf("status %q, want %q", got, v)
		}
	}
	write("a", "initial\n")
	write("b", "other\n")
	write(".gitignore", "ignored\n")
	write("ignored", "hidden")
	for _, sub := range []string{".cache", "assets/.scratch"} {
		if err := dir.MkdirAll(sub, 0755); err != nil {
			t.Fatal(err)
		}
		write(sub+"/generated", "local data")
	}
	if err := Init(ctx, dir); err != nil {
		t.Fatal(err)
	}
	s := state()
	if native("check-ignore", "--", ".cache/generated", "assets/.scratch/generated") != ".cache/generated\nassets/.scratch/generated\n" {
		t.Fatal("new repository failed to ignore dot-directories")
	}
	if s.Branch != "main" || s.Head != "" || len(s.History) != 0 || len(s.Changes) != 3 {
		t.Fatalf("unborn: %+v", s)
	}
	patch, err := Diff(ctx, dir, "a", "working")
	if err != nil || !strings.Contains(patch.Patch, "+initial") {
		t.Fatalf("new file diff %+v %v", patch, err)
	}
	if _, err := Commit(ctx, dir, []string{"a", ".gitignore"}, "start", s.Revision); err != nil {
		t.Fatal(err)
	}
	check("?? b\n")
	write("a", "staged A\n")
	native("add", "--", "a", "b")
	write("a", "later A\n")
	write("b", "later B\n")
	write("c", "selected\n")
	s = state()
	patch, err = Diff(ctx, dir, "a", "staged")
	if err != nil || !strings.Contains(patch.Patch, "+staged A") || strings.Contains(patch.Patch, "later A") {
		t.Fatalf("staged diff %+v %v", patch, err)
	}
	patch, err = Diff(ctx, dir, "a", "working")
	if err != nil || !strings.Contains(patch.Patch, "+later A") {
		t.Fatalf("working diff %+v %v", patch, err)
	}
	patch, err = ReviewDiff(ctx, dir, "a", "combined", "", s.Revision)
	if err != nil || !strings.Contains(patch.Patch, "-initial") || !strings.Contains(patch.Patch, "+later A") || strings.Contains(patch.Patch, "staged A") {
		t.Fatalf("combined patch %+v %v", patch, err)
	}
	if got := s.Changes[0].Stats["combined"]; got != (LineStat{Added: 1, Removed: 1}) {
		t.Fatalf("wrong net line total for a mixed staged edit: %+v", got)
	}
	write("a", "initial\n")
	reverted := state()
	if st, ok := reverted.Changes[0].Stats["combined"]; !ok || st != (LineStat{}) {
		t.Fatalf("working tree matches HEAD; staged changes should not be double-counted: %+v", st)
	}
	patch, err = ReviewDiff(ctx, dir, "a", "combined", "", reverted.Revision)
	if err != nil || patch.Patch != "" {
		t.Fatalf("no net change: %+v %v", patch, err)
	}
	if _, err := ReviewDiff(ctx, dir, "a", "combined", "", s.Revision); !errors.Is(err, ErrConflict) {
		t.Fatal("stale review", err)
	}
	write("a", "later A\n")
	write("c", "same status, different bytes\n")
	if _, err := Commit(ctx, dir, []string{"a", "c"}, "stale", s.Revision); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale commit: %v", err)
	}
	before := native("rev-parse", ":b")
	s = state()
	hash, err := Commit(ctx, dir, []string{"a", "c"}, "selected", s.Revision)
	if err != nil {
		t.Fatal(err)
	}
	if native("show", "HEAD:a") != "staged A\n" || native("rev-parse", ":b") != before || native("show", "HEAD:c") != "same status, different bytes\n" {
		t.Fatal("chosen tree or unrelated staging changed")
	}
	check(" M a\nAM b\n")
	if got := state(); len(got.History) != 2 || got.History[0].Hash != hash || got.History[0].Subject != "selected" {
		t.Fatalf("history %+v", got.History)
	}
	selectedChanges, err := InspectCommit(ctx, dir, hash)
	if err != nil || len(selectedChanges.Changes) != 2 || selectedChanges.Changes[0].Path != "a" || selectedChanges.Changes[0].Stats["commit"] != (LineStat{Added: 1, Removed: 1}) {
		t.Fatalf("commit changes %+v %v", selectedChanges, err)
	}
	patch, err = ReviewDiff(ctx, dir, "a", "commit", hash, hash)
	if err != nil || !strings.Contains(patch.Patch, "-initial") || !strings.Contains(patch.Patch, "+staged A") {
		t.Fatalf("commit patch %+v %v", patch, err)
	}
	if _, err := InspectCommit(ctx, dir, strings.Repeat("0", 40)); !errors.Is(err, ErrInvalid) {
		t.Fatalf("unlisted commit: %v", err)
	}
	native("fsck", "--strict")
	native("gc", "--quiet")
	if got := state(); len(got.History) != 2 || got.History[0].Hash != hash {
		t.Fatalf("packed history %+v", got.History)
	}

	native("rm", "--cached", "--", "a")
	idxBefore, err := dir.ReadFile(".git/index")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Commit(ctx, dir, []string{"a"}, "remove", state().Revision); err != nil {
		t.Fatal(err)
	}
	idxAfter, err := dir.ReadFile(".git/index")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(idxAfter, idxBefore) {
		t.Fatal("staged-only commit rewrote index")
	}
	check("AM b\n?? a\n")
	write(".gitignore", "ignored\n!.cache/\n")
	reopened := state()
	if !slices.ContainsFunc(reopened.Changes, func(item Change) bool { return item.Path == ".cache/generated" }) ||
		!strings.Contains(native("status", "--porcelain", "--untracked-files=all"), "?? .cache/generated") {
		t.Fatal("an explicit project rule should allow a dot-directory")
	}
}

func TestBinaryDiffAndExistingGitLocks(t *testing.T) {
	dir, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer dir.Close()
	ctx := context.Background()
	if err := Init(ctx, dir); err != nil {
		t.Fatal(err)
	}
	if err := dir.WriteFile("raw.bin", []byte{0, 1, 2, 255}, 0600); err != nil {
		t.Fatal(err)
	}
	patch, err := Diff(ctx, dir, "raw.bin", "working")
	if err != nil || !patch.Binary || patch.Patch != "" {
		t.Fatalf("binary diff %+v %v", patch, err)
	}
	s, err := Inspect(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Changes[0].Stats) != 0 {
		t.Fatalf("binary file got line stats: %+v", s.Changes[0].Stats)
	}
	if err := dir.WriteFile(".git/index.lock", []byte("native git"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Commit(ctx, dir, []string{"raw.bin"}, "binary", s.Revision); !errors.Is(err, ErrConflict) {
		t.Fatalf("existing lock: %v", err)
	}
	if b, err := dir.ReadFile(".git/index.lock"); err != nil || string(b) != "native git" {
		t.Fatal("foreign lock was overwritten")
	}
}

func TestProtectedWorkspaceFilesAreNotOffered(t *testing.T) {
	dir, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer dir.Close()
	ctx := context.Background()
	if err := Init(ctx, dir); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{".pogo", ".pogo/uploads", ".ssh", "nested"} {
		if err := dir.Mkdir(name, 0700); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{".pogo/private", ".pogo/uploads/u", ".ssh/id", "nested/.env", "visible"} {
		if err := dir.WriteFile(name, []byte("data"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	s, err := Inspect(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	if s.ProtectedTracked || len(s.Changes) != 1 || s.Changes[0].Path != "visible" {
		t.Fatalf("unexpected changes %+v", s.Changes)
	}
	if _, err := Diff(ctx, dir, ".ssh/id", "working"); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	if err := dir.WriteFile(".git/objects/info/alternates", []byte("another object directory"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Inspect(ctx, dir); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("alternate objects should be unsupported: %v", err)
	}
}
