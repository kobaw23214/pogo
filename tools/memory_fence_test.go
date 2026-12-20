package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// The last directory must be protected even if more than a command sandbox's
// mount limit are visible. All paths belong to this temporary workspace.
func largeMemoryFence(t *testing.T) (string, []string) {
	t.Helper()
	root := commandScopeMkdir(t, filepath.Join(commandScopeTempDir(t), "workspace"))
	var dirs []string
	for i := range maxPinnedDirs + 1 {
		dirs = append(dirs, commandScopeMkdir(t, filepath.Join(root, fmt.Sprintf("agent-%03d", i))))
	}
	return root, dirs
}

func TestMemoryFenceOverMountLimit(t *testing.T) {
	root, dirs := largeMemoryFence(t)
	own := commandScopeMkdir(t, filepath.Join(root, "own"))
	last := dirs[len(dirs)-1]
	note := write(t, last, "note.md", "original")
	outside := commandScopeTempDir(t)
	fence := MemoryFence{Hidden: dirs}
	access := &FileAccess{Root: root, Confine: true, Fence: func() MemoryFence { return fence }}
	childSnapshot := func() MemoryFence {
		t.Helper()
		t.Setenv(envMemoryFence, memoryFenceEnv(access))
		child, ok := memoryFenceFromEnv()
		if !ok {
			t.Fatal("child could not decode the complete fence")
		}
		return child
	}
	for _, handles := range []bool{false, true} {
		fence = MemoryFence{Hidden: dirs}
		if roots := access.ReadOnlyMemoryRoots(); len(roots) != 0 {
			t.Fatal("hidden memory became a read grant")
		}
		_, err := runFenced(t, &Read{Cwd: root, FileAccess: access, handles: handles}, readArgs{Path: note})
		wantFenced(t, "hidden memory after the mount limit", err)
		wantFenced(t, "hidden memory in a child's snapshot", childSnapshot().readable(note))

		fence = MemoryFence{ReadOnly: append(slices.Clone(dirs), outside, last)}
		roots := access.ReadOnlyMemoryRoots()
		if !slices.Equal(roots, dirs) {
			t.Fatal("shared memory list was truncated, duplicated or left the account")
		}
		roots[0] = "mutated"
		if !slices.Equal(access.ReadOnlyMemoryRoots(), dirs) {
			t.Fatal("caller changed the shared memory grant")
		}
		out, err := runFenced(t, &Read{Cwd: own, FileAccess: access, handles: handles}, readArgs{Path: note})
		if err != nil || !strings.Contains(out, "original") {
			t.Fatalf("permitted read missing: %q, %v", out, err)
		}
		_, err = runFenced(t, &Write{Cwd: root, FileAccess: access, handles: handles}, writeArgs{Path: note, Content: "modified"})
		wantFenced(t, "read-only memory after the mount limit", err)
		wantFenced(t, "read-only memory in a child's snapshot", childSnapshot().writable(note))
		if got := read(t, note); got != "original" {
			t.Fatal("read-only file changed")
		}
	}
	fence = MemoryFence{ReadOnly: []string{last}, Hidden: []string{last}}
	if len(access.ReadOnlyMemoryRoots()) != 0 {
		t.Fatal("hidden directory was included in readable roots")
	}
}

func TestCommandScopeRejectsPartialMemoryMounts(t *testing.T) {
	root, dirs := largeMemoryFence(t)
	for _, tc := range []struct {
		name  string
		fence MemoryFence
		pins  []string
	}{
		{"hidden", MemoryFence{Hidden: dirs}, nil},
		{"shared", MemoryFence{ReadOnly: dirs}, nil},
		{"mixed", MemoryFence{Hidden: dirs[:1], ReadOnly: dirs[1:]}, nil},
		{"pinned", MemoryFence{}, dirs},
	} {
		scope := &CommandScope{Cwd: root, Fence: func() MemoryFence { return tc.fence }, Pinned: tc.pins}
		if _, err := normalizedCommandScope(scope, ""); !errors.Is(err, errPinnedDirLimit) {
			t.Errorf("%s: expected refusal of partial protection, got %v", tc.name, err)
		}
		t.Setenv(EnvCommandScope, CommandScopeEnv(scope))
		if _, err := normalizedCommandScope(CommandScopeFromEnvironment(), ""); !errors.Is(err, errPinnedDirLimit) {
			t.Errorf("%s: child lost protection: %v", tc.name, err)
		}
	}
	// Exactly the limit is supported. A duplicate is not another mount.
	list := append(slices.Clone(dirs[:maxPinnedDirs]), dirs[0])
	scope := &CommandScope{Cwd: root, Fence: func() MemoryFence { return MemoryFence{Hidden: list} }}
	if spec, err := normalizedCommandScope(scope, ""); err != nil || len(spec.fenceHidden) != maxPinnedDirs {
		t.Fatalf("at limit: mounts=%d err=%v", len(spec.fenceHidden), err)
	}
	// A narrow workspace need not mount any sibling paths. The last entry
	// in the original list can still be the only directory it needs to hide.
	scope.Cwd = commandScopeMkdir(t, filepath.Join(root, "own"))
	last := commandScopeMkdir(t, filepath.Join(scope.Cwd, "memory"))
	list = append(dirs, last)
	if spec, err := normalizedCommandScope(scope, ""); err != nil || !slices.Equal(spec.fenceHidden, []string{last}) {
		t.Fatalf("narrow workspace: mounts=%v err=%v", spec.fenceHidden, err)
	}
}

// fenceWorld is an account workspace with an Agent's own memory, another
// Agent's, the account's, and an ordinary file, each saying "needle".
type fenceWorld struct {
	ws, own, other, account string
}

func plantFenceWorld(t *testing.T) fenceWorld {
	t.Helper()
	ws := canonical(t.TempDir())
	w := fenceWorld{
		ws:      ws,
		own:     filepath.Join(ws, "agents", "ag_own", ".pogo", "memory"),
		other:   filepath.Join(ws, "agents", "ag_other", ".pogo", "memory"),
		account: filepath.Join(ws, ".pogo", "memory"),
	}
	for dir, name := range map[string]string{w.own: "own.md", w.other: "secret.md", w.account: "shared.md"} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte("needle in "+name+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(ws, "notes.txt"), []byte("needle in notes\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return w
}

func runFenced(t *testing.T, tool Tool, args any) (string, error) {
	t.Helper()
	raw, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	res, err := tool.Execute(context.Background(), raw)
	return res.Text, err
}

func fencedTools(w fenceWorld, access *FileAccess, handles bool) map[string]Tool {
	return map[string]Tool{
		"read":  &Read{Cwd: w.ws, FileAccess: access, handles: handles},
		"ls":    &Ls{Cwd: w.ws, FileAccess: access, handles: handles},
		"find":  &Find{Cwd: w.ws, FileAccess: access, handles: handles},
		"grep":  &Grep{Cwd: w.ws, FileAccess: access, handles: handles},
		"write": &Write{Cwd: w.ws, FileAccess: access, handles: handles},
		"edit":  &Edit{Cwd: w.ws, FileAccess: access, handles: handles},
	}
}

func wantFenced(t *testing.T, what string, err error) {
	t.Helper()
	if err == nil || !errors.Is(err, ErrMemoryFenced) {
		t.Fatalf("%s: want the memory fence's refusal, got %v", what, err)
	}
}

// Off, an Agent's file tools read only its own memory: another Agent's and
// the account's are refused by path, through a link, and left out of every
// listing and search. By path and beneath handles alike.
func TestMemoryFenceHidesOtherMemoryFromTheFileTools(t *testing.T) {
	for _, handles := range []bool{false, true} {
		w := plantFenceWorld(t)
		access := &FileAccess{Root: w.ws, Confine: true, Fence: func() MemoryFence {
			return MemoryFence{Hidden: []string{w.other, w.account}}
		}}
		tools := fencedTools(w, access, handles)

		if out, err := runFenced(t, tools["read"], map[string]any{"path": "agents/ag_own/.pogo/memory/own.md"}); err != nil || !strings.Contains(out, "needle in own.md") {
			t.Fatalf("handles=%v: own note: %q %v", handles, out, err)
		}
		for _, path := range []string{"agents/ag_other/.pogo/memory/secret.md", filepath.Join(w.account, "shared.md")} {
			_, err := runFenced(t, tools["read"], map[string]any{"path": path})
			wantFenced(t, "read "+path, err)
		}
		if err := os.Symlink(filepath.Join(w.other, "secret.md"), filepath.Join(w.ws, "alias.md")); err != nil {
			t.Fatal(err)
		}
		_, err := runFenced(t, tools["read"], map[string]any{"path": "alias.md"})
		wantFenced(t, "read through a link", err)
		_, err = runFenced(t, tools["ls"], map[string]any{"path": "agents/ag_other/.pogo/memory"})
		wantFenced(t, "ls inside", err)

		out, err := runFenced(t, tools["ls"], map[string]any{"path": "agents/ag_other/.pogo"})
		if err != nil || strings.Contains(out, "memory") {
			t.Fatalf("handles=%v: the parent's listing shows the hidden directory: %q %v", handles, out, err)
		}
		out, err = runFenced(t, tools["grep"], map[string]any{"pattern": "needle", "path": "."})
		if err != nil || !strings.Contains(out, "notes.txt") || !strings.Contains(out, "own.md") ||
			strings.Contains(out, "secret.md") || strings.Contains(out, "shared.md") {
			t.Fatalf("handles=%v: grep over the workspace: %q %v", handles, out, err)
		}
		out, err = runFenced(t, tools["find"], map[string]any{"pattern": "*.md"})
		if err != nil || !strings.Contains(out, "own.md") || strings.Contains(out, "secret.md") || strings.Contains(out, "shared.md") {
			t.Fatalf("handles=%v: find over the workspace: %q %v", handles, out, err)
		}
		_, err = runFenced(t, tools["grep"], map[string]any{"pattern": "needle", "path": "agents/ag_other"})
		if err != nil {
			t.Fatalf("handles=%v: grep beside the hidden directory: %v", handles, err)
		}
		_, err = runFenced(t, tools["write"], map[string]any{"path": "agents/ag_other/.pogo/memory/new.md", "content": "x"})
		wantFenced(t, "write into another Agent's memory", err)
		_, err = runFenced(t, tools["edit"], map[string]any{"path": "agents/ag_other/.pogo/memory/secret.md",
			"edits": []map[string]string{{"oldText": "needle", "newText": "pin"}}})
		wantFenced(t, "edit another Agent's note", err)
		if _, err := os.Stat(filepath.Join(w.other, "new.md")); !os.IsNotExist(err) {
			t.Fatalf("handles=%v: a refused write left a file: %v", handles, err)
		}
		if _, err := runFenced(t, tools["write"], map[string]any{"path": "agents/ag_own/.pogo/memory/mine.md", "content": "kept"}); err != nil {
			t.Fatalf("handles=%v: own memory is writable: %v", handles, err)
		}
	}
}

// On, the others' memory is read and searched like any file, and still
// cannot be changed.
func TestMemoryFenceKeepsOtherMemoryReadOnly(t *testing.T) {
	w := plantFenceWorld(t)
	access := &FileAccess{Root: w.ws, Confine: true, Fence: func() MemoryFence {
		return MemoryFence{ReadOnly: []string{w.other, w.account}}
	}}
	tools := fencedTools(w, access, false)
	if out, err := runFenced(t, tools["read"], map[string]any{"path": "agents/ag_other/.pogo/memory/secret.md"}); err != nil || !strings.Contains(out, "needle in secret.md") {
		t.Fatalf("read another Agent's note: %q %v", out, err)
	}
	if out, err := runFenced(t, tools["grep"], map[string]any{"pattern": "needle", "path": "."}); err != nil || !strings.Contains(out, "secret.md") || !strings.Contains(out, "shared.md") {
		t.Fatalf("grep: %q %v", out, err)
	}
	_, err := runFenced(t, tools["write"], map[string]any{"path": filepath.Join(w.account, "shared.md"), "content": "x"})
	wantFenced(t, "write the account's note", err)
	if err == nil || !strings.Contains(err.Error(), "can be read from here but not changed") {
		t.Fatalf("the read-only refusal says what is allowed: %v", err)
	}
	_, err = runFenced(t, tools["edit"], map[string]any{"path": "agents/ag_other/.pogo/memory/secret.md",
		"edits": []map[string]string{{"oldText": "needle", "newText": "pin"}}})
	wantFenced(t, "edit another Agent's note", err)
	if raw, _ := os.ReadFile(filepath.Join(w.other, "secret.md")); string(raw) != "needle in secret.md\n" {
		t.Fatalf("the note changed: %q", raw)
	}
}

// A read-only memory directory outside the working directory is reachable
// for reading — the personal assistant works in its Agent's folder and reads
// every Agent's notes — but only inside the workspace the conversation is held
// to, and never for writing.
func TestReadOnlyMemoryOutsideTheWorkingDirectory(t *testing.T) {
	w := plantFenceWorld(t)
	cwd := filepath.Dir(filepath.Dir(w.own)) // agents/ag_own: the Agent's folder
	foreign := filepath.Join(canonical(t.TempDir()), "elsewhere", ".pogo", "memory")
	if err := os.MkdirAll(foreign, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(foreign, "x.md"), []byte("needle elsewhere\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	access := &FileAccess{Root: w.ws, Confine: true, Fence: func() MemoryFence {
		return MemoryFence{ReadOnly: []string{w.other, w.account, foreign}}
	}}
	read := &Read{Cwd: cwd, FileAccess: access}
	if out, err := runFenced(t, read, map[string]any{"path": filepath.Join(w.other, "secret.md")}); err != nil || !strings.Contains(out, "needle in secret.md") {
		t.Fatalf("another Agent's note from the Agent's folder: %q %v", out, err)
	}
	if _, err := runFenced(t, read, map[string]any{"path": filepath.Join(foreign, "x.md")}); err == nil {
		t.Fatal("a read-only directory outside the held workspace became readable")
	}
	write := &Write{Cwd: cwd, FileAccess: access}
	_, err := runFenced(t, write, map[string]any{"path": filepath.Join(w.other, "planted.md"), "content": "x"})
	wantFenced(t, "write into read-only memory outside the working directory", err)
	// Without a fence nothing outside the folder is reachable, as before.
	plain := &Read{Cwd: cwd, FileAccess: &FileAccess{Root: w.ws, Confine: true}}
	if _, err := runFenced(t, plain, map[string]any{"path": filepath.Join(w.other, "secret.md")}); err == nil {
		t.Fatal("no fence, yet another Agent's note was readable from the Agent's folder")
	}
}

// The fence is asked at every execution: a tool built before the switch moved
// follows it.
func TestMemoryFenceIsAskedOnEveryExecution(t *testing.T) {
	w := plantFenceWorld(t)
	hidden := true
	access := &FileAccess{Root: w.ws, Fence: func() MemoryFence {
		if hidden {
			return MemoryFence{Hidden: []string{w.other}}
		}
		return MemoryFence{ReadOnly: []string{w.other}}
	}}
	read := &Read{Cwd: w.ws, FileAccess: access}
	_, err := runFenced(t, read, map[string]any{"path": "agents/ag_other/.pogo/memory/secret.md"})
	wantFenced(t, "before", err)
	hidden = false
	if _, err := runFenced(t, read, map[string]any{"path": "agents/ag_other/.pogo/memory/secret.md"}); err != nil {
		t.Fatalf("after the switch: %v", err)
	}
}

// A subagent's process starts behind the fence its parent stood behind; a
// value that does not decode is not taken for no fence.
func TestMemoryFenceTravelsToSubagents(t *testing.T) {
	w := plantFenceWorld(t)
	access := &FileAccess{Root: w.ws, Fence: func() MemoryFence { return MemoryFence{Hidden: []string{w.other}} }}
	env := fileAccessChildEnv([]string{envMemoryFence + "=stale", "KEEP=1"}, w.ws, false, true, memoryFenceEnv(access))
	var value string
	for _, entry := range env {
		if v, ok := strings.CutPrefix(entry, envMemoryFence+"="); ok {
			if value != "" {
				t.Fatalf("two fences in %v", env)
			}
			value = v
		}
	}
	t.Setenv(envMemoryFence, value)
	fence, ok := memoryFenceFromEnv()
	if !ok || !slices.Equal(fence.Hidden, []string{w.other}) {
		t.Fatalf("child fence = %+v %v from %q", fence, ok, value)
	}
	if env := fileAccessChildEnv([]string{envMemoryFence + "=stale"}, "", false, false, ""); slices.ContainsFunc(env, func(e string) bool { return strings.HasPrefix(e, envMemoryFence) }) {
		t.Fatalf("a child without a gate kept an inherited fence: %v", env)
	}
	t.Setenv(envMemoryFence, "{not json")
	if _, ok := memoryFenceFromEnv(); ok {
		t.Fatal("a fence that does not decode was taken for none")
	}
}

// In a command's boundary another conversation's memory is an empty
// directory that cannot be written in, or its notes read-only; a command does
// not start inside a hidden one, and a child's scope carries the fence.
func TestCommandScopeMasksFencedMemory(t *testing.T) {
	base := commandScopeTempDir(t)
	cwd := commandScopeMkdir(t, filepath.Join(base, "workspace"))
	other := commandScopeMkdir(t, filepath.Join(cwd, "agents", "ag_other", ".pogo", "memory"))
	account := commandScopeMkdir(t, filepath.Join(cwd, ".pogo", "memory"))
	outside := commandScopeMkdir(t, filepath.Join(base, "elsewhere", ".pogo", "memory"))
	fence := MemoryFence{Hidden: []string{other, outside}, ReadOnly: []string{account}}
	scope := &CommandScope{Cwd: cwd, Fence: func() MemoryFence { return fence }}
	spec, err := normalizedCommandScope(scope, "")
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{commandScopeCanonical(t, other)}; !slices.Equal(spec.fenceHidden, want) {
		t.Fatalf("hidden = %v, want %v (only what is inside the workspace)", spec.fenceHidden, want)
	}
	args := strings.Join(scopedBwrapArgs(spec, nil, []string{"true"}), " ")
	hidden, shared := commandScopeCanonical(t, other), commandScopeCanonical(t, account)
	if !strings.Contains(args, "--tmpfs "+hidden+" --remount-ro "+hidden) || !strings.Contains(args, "--ro-bind "+shared+" "+shared) {
		t.Fatalf("bwrap args do not hold the fence: %s", args)
	}
	if strings.Index(args, "--tmpfs "+hidden) < strings.Index(args, "--bind "+spec.cwd+" "+spec.cwd) {
		t.Fatalf("the mask is mounted before the workspace it covers: %s", args)
	}
	if _, err := normalizedCommandScope(scope, filepath.Join("agents", "ag_other", ".pogo", "memory")); err == nil {
		t.Fatal("a command started inside another conversation's memory")
	}

	var wire commandScopeWire
	if err := json.Unmarshal([]byte(CommandScopeEnv(scope)), &wire); err != nil || wire.MemoryFence == nil {
		t.Fatalf("the child's scope lost the fence: %+v %v", wire, err)
	}
	t.Setenv(EnvCommandScope, CommandScopeEnv(scope))
	child := CommandScopeFromEnvironment()
	if child == nil || child.Fence == nil || !slices.Equal(child.Fence().Hidden, fence.canonical().Hidden) {
		t.Fatalf("child scope fence = %+v", child)
	}
	// Without a fence nothing changes.
	plain, err := normalizedCommandScope(&CommandScope{Cwd: cwd}, "")
	if err != nil || len(plain.fenceHidden)+len(plain.fenceReadOnly) != 0 {
		t.Fatalf("no fence: %+v %v", plain, err)
	}
}
