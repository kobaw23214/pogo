package tools

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// What a scope asks to pin becomes a mount of its own, with every directory
// between the workspace and it: a mount point cannot be renamed or removed,
// so a command cannot put something else under that path. Left out: what is
// outside the workspace, what is missing, and anything that is a link or
// lies behind one.
func TestCommandScopePinsDirectoriesInPlace(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ws, elsewhere := filepath.Join(base, "ws"), filepath.Join(base, "elsewhere")
	for _, dir := range []string{
		filepath.Join(ws, ".pogo", "memory"),
		filepath.Join(ws, "agents", "a1", ".pogo", "memory"),
		filepath.Join(ws, "linked", ".pogo"),
		filepath.Join(elsewhere, "a2", ".pogo", "memory"),
	} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// An Agent directory that is a link, and a memory directory that is one.
	if err := os.Symlink(filepath.Join(elsewhere, "a2"), filepath.Join(ws, "agents", "a2")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(elsewhere, filepath.Join(ws, "linked", ".pogo", "memory")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws, "file"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	asked := []string{
		filepath.Join(ws, ".pogo", "memory"),
		filepath.Join(ws, "agents", "a1", ".pogo", "memory"),
		filepath.Join(ws, "agents", "a2", ".pogo", "memory"), // behind a link
		filepath.Join(ws, "linked", ".pogo", "memory"),       // a link itself
		filepath.Join(ws, "agents", "a3", ".pogo", "memory"), // not there
		filepath.Join(elsewhere, "a2", ".pogo", "memory"),    // outside the workspace
		filepath.Join(ws, "file"),                            // not a directory
		ws, "relative/path", "",
	}
	want := []string{
		filepath.Join(ws, ".pogo"),
		filepath.Join(ws, "agents"),
		filepath.Join(ws, ".pogo", "memory"),
		filepath.Join(ws, "agents", "a1"),
		filepath.Join(ws, "agents", "a1", ".pogo"),
		filepath.Join(ws, "agents", "a1", ".pogo", "memory"),
	}
	sortProtectionParents(want) // outer directories are mounted first
	for name, scope := range map[string]*CommandScope{
		"the list":     {Cwd: ws, Pinned: asked},
		"the function": {Cwd: ws, Pinned: []string{filepath.Join(ws, "file")}, PinnedFunc: func() []string { return asked }},
	} {
		spec, err := normalizedCommandScope(scope, "")
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if !slices.Equal(spec.protectedParents, want) {
			t.Errorf("%s: pinned %q\nwant %q", name, spec.protectedParents, want)
		}
		args := scopedBwrapArgs(spec, nil, []string{"true"})
		for _, dir := range want {
			found := false
			for i := 0; i+2 < len(args); i++ {
				if args[i] == "--bind" && args[i+1] == dir && args[i+2] == dir {
					found = true
				}
			}
			if !found {
				t.Errorf("%s: %s is not mounted at its own path", name, dir)
			}
		}
	}
	// A read-only workspace has nothing to hold.
	spec, err := normalizedCommandScope(&CommandScope{Cwd: ws, ReadOnlyWorkspace: true, Pinned: asked}, "")
	if err != nil || len(spec.protectedParents) != 0 {
		t.Errorf("a read-only workspace: %q, %v", spec.protectedParents, err)
	}
	// Only the wider root holds what is beside the conversation's own directory.
	narrow := &CommandScope{Cwd: filepath.Join(ws, "agents", "a1"), WideCwd: ws, Wide: func() bool { return false }, Pinned: asked}
	spec, err = normalizedCommandScope(narrow, "")
	if wantNarrow := []string{filepath.Join(ws, "agents", "a1", ".pogo"), filepath.Join(ws, "agents", "a1", ".pogo", "memory")}; err != nil || !slices.Equal(spec.protectedParents, wantNarrow) {
		t.Errorf("the conversation's own directory: %q, %v", spec.protectedParents, err)
	}
	narrow.Wide = func() bool { return true }
	if spec, err = normalizedCommandScope(narrow, ""); err != nil || !slices.Equal(spec.protectedParents, want) {
		t.Errorf("widened to the account workspace: %q, %v", spec.protectedParents, err)
	}
	// The list travels to a subagent's process as it stands; the function does not.
	t.Setenv(EnvCommandScope, CommandScopeEnv(&CommandScope{Cwd: ws, PinnedFunc: func() []string { return asked[:2] }}))
	if got := CommandScopeFromEnvironment(); got == nil || !slices.Equal(got.Pinned, asked[:2]) || got.PinnedFunc != nil {
		t.Errorf("the scope a subagent gets: %+v", got)
	}
}
