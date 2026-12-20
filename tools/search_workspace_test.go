package tools

import (
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestWorkspaceSearchSkipsOnlyInternalDirectories(t *testing.T) {
	root := t.TempDir()
	project := filepath.Join(root, "custom", "project")
	visible := []string{
		".github/workflows/test.md", ".pogo/skills/pack/SKILL.md", ".pogo/memory.md",
		".pogo/other/data.md", ".pogo/uploads/attachment.md", ".pogo/uploads/foo/.cache/bar.md",
		"uploads/legacy.md", "uploads/.cache/user.md", "src/memory/note.md", "src/.cache/test.md",
	}
	internal := []string{
		".pogo/memory/note.md", ".pogo/doc-updates/draft.md", ".pogo/uploads/.cache/session.md",
		"src/memory/.pogo/memory/old.md",
	}
	all := slices.Concat(visible, internal)
	for _, name := range all {
		write(t, project, name, "needle")
	}
	write(t, project, ".git/git.md", "needle")
	write(t, project, "node_modules/library/package.md", "needle")
	slices.Sort(visible)
	slices.Sort(all)
	for _, handles := range []bool{false, true} {
		access := &FileAccess{Root: root, Confine: true, Workspace: &WorkspaceContext{}}
		find := &Find{Cwd: project, FileAccess: access, handles: handles}
		grep := &Grep{Cwd: project, FileAccess: access, handles: handles}
		check := func(path, pattern string, system bool, expected []string) {
			t.Helper()
			for _, tool := range []Tool{find, grep} {
				var args any = findArgs{Pattern: pattern, Path: path, IncludeSystem: system}
				if tool == grep {
					args = grepArgs{Pattern: "needle", Include: pattern, Path: path, IncludeSystem: system}
				}
				res, err := runTool(t, tool, args)
				if err != nil {
					t.Fatalf("%s failed: %v", tool.Name(), err)
				}
				got := lines(filepath.ToSlash(res.Text))
				for i := range got {
					got[i] = strings.TrimSuffix(got[i], ":1:needle")
				}
				slices.Sort(got)
				if !slices.Equal(got, expected) {
					t.Errorf("%s(%+v), handles=%t: got %q, want %q", tool.Name(), args, handles, got, expected)
				}
			}
		}
		check("", "*.md", false, visible)
		check(".", "**/*.md", true, all)
		check("", "src/memory/**", false, []string{"src/memory/note.md"})
		check(".pogo/memory", "*.md", false, internal[:1])
		check(".pogo/doc-updates/draft.md", "*.md", false, internal[1:2])
		check("", "**/.pogo/memory/*.md", false, []string{internal[0], internal[3]})
		check("", ".pogo/doc-updates/**", false, internal[1:2])
		check("", ".pogo/uploads/.cache/**", false, internal[2:3])
		check("", ".pogo/uploads/**", false, []string{".pogo/uploads/attachment.md", ".pogo/uploads/foo/.cache/bar.md"})
		access.Workspace = nil
		check("", "*.md", false, all)
	}
}

func TestWorkspaceSearchRespectsMemoryFence(t *testing.T) {
	root := t.TempDir()
	dir := "agents/b/.pogo/memory"
	name := dir + "/private.md"
	write(t, root, name, "needle")
	access := &FileAccess{Root: root, Confine: true, Workspace: &WorkspaceContext{}, FullAccess: func() bool { return true }}
	access.Fence = func() MemoryFence { return MemoryFence{Hidden: []string{filepath.Join(root, dir)}} }
	for _, handles := range []bool{false, true} {
		for _, tool := range []Tool{&Find{Cwd: root, FileAccess: access, handles: handles}, &Grep{Cwd: root, FileAccess: access, handles: handles}} {
			args := map[string]any{"pattern": "**/.pogo/memory/*.md", "include_system": true}
			if tool.Name() == "grep" {
				args["pattern"], args["include"] = "needle", args["pattern"]
			}
			result, err := runTool(t, tool, args)
			if err != nil || strings.Contains(result.Text, "private.md") {
				t.Fatalf("%s did not honor hidden memory: %q, %v", tool.Name(), result.Text, err)
			}
			args["path"] = dir
			if _, err := runTool(t, tool, args); !errors.Is(err, ErrMemoryFenced) {
				t.Fatalf("%s expected a fenced root, got %v", tool.Name(), err)
			}
		}
	}
}

func TestWorkspaceSearchSchema(t *testing.T) {
	for _, a := range []*FileAccess{nil, {}, {Workspace: &WorkspaceContext{}}} {
		for _, tool := range []Tool{&Find{FileAccess: a}, &Grep{FileAccess: a}} {
			schema := tool.InputSchema()
			if !schemasEqual(schema, tool.(SchemaProvider).Schema()) {
				t.Fatalf("%s schema mismatch", tool.Name())
			}
			props, _ := schemaProps(schema)
			if _, ok := props["include_system"]; ok != (a != nil && a.Workspace != nil) {
				t.Fatalf("%s include_system exposed in the wrong environment", tool.Name())
			}
		}
	}
}
