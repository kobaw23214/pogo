package tools

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A conversation held to an account's workspace does nothing through a
// working directory that leads out of it.
//
// resolve measures a path against the working directory with its symbolic
// links followed, so a working directory that is a link moves the guard to
// the link's target: everything there is "inside". FileAccess.Confine is the
// check that the working directory itself still resolves inside the
// account's workspace, made on every execution of every file tool.
func TestFileToolsRefuseAWorkingDirectoryThatLeadsOutOfItsWorkspace(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	account, other := filepath.Join(base, "users", "a"), filepath.Join(base, "users", "b")
	for _, dir := range []string{filepath.Join(account, "proj"), other} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(other, "secret.txt"), []byte("OTHER_ACCOUNT\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(account, "proj", "own.txt"), []byte("own\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(account, "esc")
	if err := os.Symlink(other, link); err != nil {
		t.Fatal(err)
	}
	run := func(name, cwd string, access *FileAccess, args string) (Result, error) {
		t.Helper()
		tool, ok := New(Options{Cwd: cwd, FileAccess: access}).Get(name)
		if !ok {
			t.Fatalf("no %s tool", name)
		}
		return tool.Execute(context.Background(), json.RawMessage(args))
	}
	held := &FileAccess{Root: account, Confine: true}

	// Through the link: every file tool refuses, and nothing is written.
	for name, args := range map[string]string{
		"read":  `{"path":"secret.txt"}`,
		"ls":    `{"path":"."}`,
		"find":  `{"pattern":"*.txt"}`,
		"grep":  `{"pattern":"OTHER"}`,
		"write": `{"path":"planted.txt","content":"x"}`,
		"edit":  `{"path":"secret.txt","edits":[{"oldText":"OTHER_ACCOUNT","newText":"changed"}]}`,
	} {
		res, err := run(name, link, held, args)
		if !errors.Is(err, ErrWorkspaceOutside) {
			t.Errorf("%s through a link out of the workspace: %v, want the refusal", name, err)
		}
		if strings.Contains(res.Text, "OTHER_ACCOUNT") || strings.Contains(res.Text, "secret.txt") {
			t.Errorf("%s returned something of the other account: %q", name, res.Text)
		}
	}
	if _, err := os.Stat(filepath.Join(other, "planted.txt")); err == nil {
		t.Error("write left a file outside the workspace")
	}
	if data, _ := os.ReadFile(filepath.Join(other, "secret.txt")); string(data) != "OTHER_ACCOUNT\n" {
		t.Errorf("edit changed a file outside the workspace: %q", data)
	}

	// A real directory inside the workspace is untouched by the check, and so
	// is a link that stays inside it.
	if res, err := run("read", filepath.Join(account, "proj"), held, `{"path":"own.txt"}`); err != nil || !strings.Contains(res.Text, "own") {
		t.Errorf("read in a real directory of the workspace: %q, %v", res.Text, err)
	}
	alias := filepath.Join(account, "alias")
	if err := os.Symlink(filepath.Join(account, "proj"), alias); err != nil {
		t.Fatal(err)
	}
	if res, err := run("read", alias, held, `{"path":"own.txt"}`); err != nil || !strings.Contains(res.Text, "own") {
		t.Errorf("read through a link that stays inside the workspace: %q, %v", res.Text, err)
	}

	// Not held to a workspace (no accounts on the host), the linked directory
	// is the operator's own and reads as before.
	if res, err := run("read", link, &FileAccess{Root: account}, `{"path":"secret.txt"}`); err != nil || !strings.Contains(res.Text, "OTHER_ACCOUNT") {
		t.Errorf("read through a link on a host without accounts: %q, %v", res.Text, err)
	}

	// The check travels to a subagent's process with the workspace it is held to.
	env := fileAccessChildEnv([]string{envFileAccessConfine + "=false", "KEEP=1"}, account, false, true, "")
	if !containsEnv(env, envFileAccessConfine+"=true") || containsEnv(env, envFileAccessConfine+"=false") || !containsEnv(env, "KEEP=1") {
		t.Errorf("the child's environment: %v", env)
	}
	if env := fileAccessChildEnv([]string{envFileAccessConfine + "=true"}, account, false, false, ""); containsEnv(env, envFileAccessConfine+"=true") {
		t.Errorf("a parent that is not held handed the check on: %v", env)
	}
	// And a subagent is not started from such a directory at all.
	sub := &Subagent{Cwd: link, FileAccess: held}
	if _, err := sub.Execute(context.Background(), json.RawMessage(`{"task":"look around","mode":"explore"}`)); !errors.Is(err, ErrWorkspaceOutside) {
		t.Errorf("a subagent started in a link out of the workspace: %v, want the refusal", err)
	}
}

func containsEnv(env []string, entry string) bool {
	for _, e := range env {
		if e == entry {
			return true
		}
	}
	return false
}

// A conversation held to an account's workspace is given no writable root
// outside it.
//
// The writable roots are the memory directories, paths in the account's own
// workspace that a command of the account's can replace with a symbolic link.
// A root is taken with its links followed, so the linked directory — another
// account's workspace, the server's own files — was one write, edit and the
// reading tools worked in.
func TestWriteRootsOfAHeldConversationStayInsideItsWorkspace(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	account, other := filepath.Join(base, "users", "a"), filepath.Join(base, "users", "b")
	for _, dir := range []string{filepath.Join(account, "proj"), filepath.Join(account, ".pogo"), filepath.Join(account, "notes"), other} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(other, "secret.txt"), []byte("OTHER_ACCOUNT\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	memory := filepath.Join(account, ".pogo", "memory")
	if err := os.Symlink(other, memory); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(account, ".pogo", "alias")
	if err := os.Symlink(filepath.Join(account, "notes"), alias); err != nil {
		t.Fatal(err)
	}
	run := func(reg *Registry, name, args string) (Result, error) {
		t.Helper()
		tool, ok := reg.Get(name)
		if !ok {
			t.Fatalf("no %s tool", name)
		}
		return tool.Execute(context.Background(), json.RawMessage(args))
	}
	held := New(Options{Cwd: filepath.Join(account, "proj"), FileAccess: &FileAccess{Root: account, Confine: true}, WriteRoots: []string{memory, alias}})

	// Through the root that is a link out of the workspace: nothing is read,
	// listed or written, by either spelling of the path.
	for name, args := range map[string]string{
		"read":  `{"path":"` + filepath.Join(other, "secret.txt") + `"}`,
		"ls":    `{"path":"` + memory + `"}`,
		"grep":  `{"pattern":"OTHER","path":"` + other + `"}`,
		"write": `{"path":"` + filepath.Join(other, "planted.txt") + `","content":"x"}`,
		"edit":  `{"path":"` + filepath.Join(memory, "secret.txt") + `","edits":[{"oldText":"OTHER_ACCOUNT","newText":"changed"}]}`,
	} {
		res, err := run(held, name, args)
		if err == nil {
			t.Errorf("%s through a writable root that is a link out of the workspace: no error", name)
		}
		if strings.Contains(res.Text, "OTHER_ACCOUNT") || strings.Contains(res.Text, "secret.txt") {
			t.Errorf("%s returned something of the other account: %q", name, res.Text)
		}
	}
	if _, err := run(held, "write", `{"path":"`+filepath.Join(memory, "planted2.txt")+`","content":"x"}`); err == nil {
		t.Errorf("write by the link's own name: no error")
	}
	for _, name := range []string{"planted.txt", "planted2.txt"} {
		if _, err := os.Lstat(filepath.Join(other, name)); err == nil {
			t.Errorf("write left %s outside the workspace", name)
		}
	}
	if data, _ := os.ReadFile(filepath.Join(other, "secret.txt")); string(data) != "OTHER_ACCOUNT\n" {
		t.Errorf("edit changed a file outside the workspace: %q", data)
	}

	// A root that is a link staying inside the workspace is still granted.
	if _, err := run(held, "write", `{"path":"`+filepath.Join(alias, "kept.md")+`","content":"x"}`); err != nil {
		t.Errorf("write through a writable root linked inside the workspace: %v", err)
	}
	if _, err := os.Stat(filepath.Join(account, "notes", "kept.md")); err != nil {
		t.Errorf("the note did not land in the workspace: %v", err)
	}

	// Not held to a workspace (no accounts on the host), the linked directory
	// is the operator's own memory and is granted as before.
	free := New(Options{Cwd: filepath.Join(account, "proj"), FileAccess: &FileAccess{Root: account}, WriteRoots: []string{memory}})
	if res, err := run(free, "read", `{"path":"`+filepath.Join(other, "secret.txt")+`"}`); err != nil || !strings.Contains(res.Text, "OTHER_ACCOUNT") {
		t.Errorf("read through a linked writable root on a host without accounts: %q, %v", res.Text, err)
	}
}
