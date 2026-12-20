package tools

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// metadataWorkspace is a workspace with a repository, a submodule's git
// directory, a nested repository without a hooks directory, and an
// instruction file.
func metadataWorkspace(t *testing.T) string {
	t.Helper()
	ws := filepath.Join(commandScopeCanonical(t, t.TempDir()), "ws")
	for name, body := range map[string]string{
		".git/HEAD":                         "ref: refs/heads/main\n",
		".git/config":                       "[core]\n",
		".git/hooks/pre-commit":             "#!/bin/sh\n",
		".git/modules/lib/HEAD":             "ref: refs/heads/main\n",
		".git/modules/lib/config":           "[core]\n",
		".git/modules/lib/hooks/post-merge": "#!/bin/sh\n",
		"sub/.git/HEAD":                     "ref: refs/heads/main\n",
		"sub/.git/config":                   "[core]\n",
		"AGENTS.md":                         "# rules\n",
		"src/main.go":                       "package main\n",
	} {
		path := filepath.Join(ws, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return ws
}

// The strict scope keeps a repository's hooks and configuration, its
// submodules', and the instruction files read-only, and pins the directories
// above them so they cannot be renamed away.
func TestCommandScopeProtectsRepositoryMetadata(t *testing.T) {
	ws := metadataWorkspace(t)
	spec, err := normalizedCommandScope(&CommandScope{Cwd: ws}, "")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		filepath.Join(ws, ".git", "config"),
		filepath.Join(ws, ".git", "hooks"),
		filepath.Join(ws, ".git", "modules", "lib", "config"),
		filepath.Join(ws, ".git", "modules", "lib", "hooks"),
		filepath.Join(ws, "AGENTS.md"),
		filepath.Join(ws, "sub", ".git", "config"),
		filepath.Join(ws, "sub", ".git", "hooks"),
	}
	slices.Sort(want)
	if !slices.Equal(spec.metadata, want) {
		t.Fatalf("protected:\n got %q\nwant %q", spec.metadata, want)
	}
	// The nested repository had no hooks directory: it now has an empty one,
	// bound read-only like the rest.
	if info, err := os.Stat(filepath.Join(ws, "sub", ".git", "hooks")); err != nil || !info.IsDir() {
		t.Fatalf("missing hooks directory was not created: %v", err)
	}
	for _, parent := range []string{".git", ".git/modules", ".git/modules/lib", "sub", "sub/.git"} {
		if !slices.Contains(spec.protectedParents, filepath.Join(ws, parent)) {
			t.Errorf("%s is not pinned (parents %q)", parent, spec.protectedParents)
		}
	}
	args := strings.Join(scopedBwrapArgs(spec, nil, []string{"true"}), "\x00")
	for _, entry := range want {
		if !strings.Contains(args, "--ro-bind\x00"+entry+"\x00"+entry+"\x00") {
			t.Errorf("%s is not bound read-only", entry)
		}
	}
	// The read-only binds come after the writable workspace and the pinned
	// parents, or the later writable bind would cover them.
	if strings.Index(args, "--ro-bind\x00"+want[0]) < strings.Index(args, "--bind\x00"+filepath.Join(ws, ".git")+"\x00") {
		t.Error("a protected entry is bound before its pinned parent")
	}
}

// A workdir deeper than the scan from the workspace still has its own
// repository protected.
func TestCommandScopeProtectsTheWorkdirsRepository(t *testing.T) {
	ws := metadataWorkspace(t)
	deep := filepath.Join(ws, "a", "b", "c", "d")
	for _, name := range []string{".git/HEAD", ".git/config"} {
		path := filepath.Join(deep, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("x\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	spec, err := normalizedCommandScope(&CommandScope{Cwd: ws}, deep)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(spec.metadata, filepath.Join(deep, ".git", "config")) {
		t.Fatalf("the workdir's repository is not protected: %q", spec.metadata)
	}
}

// Hooks or configuration that are a symbolic link stop the command: binding
// over the link would protect its target, not the repository.
func TestCommandScopeRefusesLinkedRepositoryMetadata(t *testing.T) {
	ws := metadataWorkspace(t)
	hooks := filepath.Join(ws, ".git", "hooks")
	if err := os.RemoveAll(hooks); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(ws, "src"), hooks); err != nil {
		t.Fatal(err)
	}
	if _, err := normalizedCommandScope(&CommandScope{Cwd: ws}, ""); err == nil || !strings.Contains(err.Error(), "symbolic link") {
		t.Fatalf("a linked hooks directory was accepted: %v", err)
	}
	// A linked instruction file is not bound and does not stop the command.
	ws2 := metadataWorkspace(t)
	if err := os.Remove(filepath.Join(ws2, "AGENTS.md")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(ws2, "src", "main.go"), filepath.Join(ws2, "AGENTS.md")); err != nil {
		t.Fatal(err)
	}
	spec, err := normalizedCommandScope(&CommandScope{Cwd: ws2}, "")
	if err != nil || slices.Contains(spec.metadata, filepath.Join(ws2, "AGENTS.md")) {
		t.Fatalf("linked AGENTS.md: err=%v metadata=%q", err, spec.metadata)
	}
}

// A read-only workspace needs none of this.
func TestCommandScopeReadOnlyWorkspaceHasNoMetadataBinds(t *testing.T) {
	ws := metadataWorkspace(t)
	spec, err := normalizedCommandScope(&CommandScope{Cwd: ws, ReadOnlyWorkspace: true}, "")
	if err != nil || len(spec.metadata) != 0 {
		t.Fatalf("err=%v metadata=%q", err, spec.metadata)
	}
}

// The generic sandbox's scan now reaches submodules' git directories too.
func TestFindGitDirsIncludesSubmoduleGitDirs(t *testing.T) {
	ws := metadataWorkspace(t)
	got := findGitDirs(ws, 3)
	for _, want := range []string{".git", ".git/modules/lib", "sub/.git"} {
		if !slices.Contains(got, filepath.Join(ws, want)) {
			t.Errorf("%s not found in %q", want, got)
		}
	}
}
