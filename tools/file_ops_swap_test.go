//go:build unix

package tools

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A command running beside the conversation swaps a directory for a link to
// somewhere else, after a file tool has looked at the path and before it
// opens it. The swap is made by the probe that runs at exactly that moment
// (fileOpProbe), so nothing here depends on winning a race.
//
// Two places the link leads: out of the account's workspace (an absolute
// link), and elsewhere inside it, beside the working directory (a relative
// one). The second is the same account's, but not this conversation's: its
// file tools reach the working directory and the roots they were given, and
// nothing else of the account.
//
// By path, the open follows the link: that half of each case is the control,
// and says what the window was worth. Beneath handles the open is refused and
// nothing there is read, listed, written or changed.
func TestASwapBetweenTheLookAndTheOpenLeadsNowhere(t *testing.T) {
	t.Setenv(EnvFileHandles, "1")
	type world struct {
		acct, ws, mem, outside, elsewhere string
		reg                               *Registry
	}
	plant := func(t *testing.T, handles bool) *world {
		t.Helper()
		base, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		w := &world{acct: filepath.Join(base, "acct"), outside: filepath.Join(base, "outside")}
		w.ws, w.mem = filepath.Join(w.acct, "proj"), filepath.Join(w.acct, ".pogo", "memory")
		w.elsewhere = filepath.Join(w.acct, "elsewhere")
		files := map[string]string{
			filepath.Join(w.ws, "a.txt"):           "inside\n",
			filepath.Join(w.ws, "dir", "file.txt"): "inside\n",
			filepath.Join(w.mem, "note.md"):        "inside\n",
		}
		for _, there := range []string{w.outside, w.elsewhere} {
			files[filepath.Join(there, "a.txt")] = "the secret\n"
			files[filepath.Join(there, "file.txt")] = "the secret\n"
			files[filepath.Join(there, "note.md")] = "the secret\n"
			files[filepath.Join(there, "only-there")] = ""
		}
		for path, content := range files {
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		o := Options{Cwd: w.ws, WriteRoots: []string{w.mem}, SpillDir: filepath.Join(base, "spill"),
			FileAccess: &FileAccess{Root: w.acct, FullAccess: func() bool { return false }, Confine: true}}
		if handles {
			o.Scope = &CommandScope{Cwd: w.ws}
		}
		w.reg = New(o)
		return w
	}
	// swapOnce replaces dir by a link to target, the first time a file
	// operation is about to open something.
	swapOnce := func(t *testing.T, dir, target, at string) {
		t.Helper()
		done := false
		fileOpProbe = func(_, path string) {
			// at: only when this path is about to be opened ("" for the first
			// thing the tool opens).
			if done || (at != "" && path != at) {
				return
			}
			done = true
			if err := os.Rename(dir, dir+".moved"); err != nil {
				t.Errorf("the swap: %v", err)
			}
			if err := os.Symlink(target, dir); err != nil {
				t.Errorf("the swap: %v", err)
			}
		}
		t.Cleanup(func() { fileOpProbe = nil })
	}
	unchanged := func(t *testing.T, there string) bool {
		t.Helper()
		entries, _ := os.ReadDir(there)
		if len(entries) != 4 {
			return false
		}
		for _, name := range []string{"a.txt", "file.txt", "note.md"} {
			if data, _ := os.ReadFile(filepath.Join(there, name)); string(data) != "the secret\n" {
				return false
			}
		}
		return true
	}
	cases := []struct {
		name, tool, args string
		// swapped is the directory replaced, from the world.
		swapped func(w *world) string
		// at, when set, is the file whose open the swap waits for: a walk has
		// then already listed it as a regular file.
		at func(w *world) string
	}{
		{"read below a swapped directory", "read", `{"path":"dir/file.txt"}`, func(w *world) string { return filepath.Join(w.ws, "dir") }, nil},
		{"ls of a swapped directory", "ls", `{"path":"dir"}`, func(w *world) string { return filepath.Join(w.ws, "dir") }, nil},
		{"grep opening a file below a swapped directory", "grep", `{"pattern":"secret|inside"}`, func(w *world) string { return filepath.Join(w.ws, "dir") },
			func(w *world) string { return filepath.Join(w.ws, "dir", "file.txt") }},
		{"write below a swapped directory", "write", `{"path":"dir/new.txt","content":"planted\n"}`, func(w *world) string { return filepath.Join(w.ws, "dir") }, nil},
		{"edit below a swapped directory", "edit", `{"path":"dir/file.txt","oldText":"secret","newText":"changed"}`, func(w *world) string { return filepath.Join(w.ws, "dir") }, nil},
		{"read with the working directory itself swapped", "read", `{"path":"a.txt"}`, func(w *world) string { return w.ws }, nil},
		{"write with the working directory itself swapped", "write", `{"path":"new.txt","content":"planted\n"}`, func(w *world) string { return w.ws }, nil},
		{"write into a swapped memory directory", "write", `{"path":"{MEM}/new.md","content":"planted\n"}`, func(w *world) string { return w.mem }, nil},
		{"edit in a swapped memory directory", "edit", `{"path":"{MEM}/note.md","oldText":"secret","newText":"changed"}`, func(w *world) string { return w.mem }, nil},
	}
	// Where the link leads, and how it is spelled from the directory it
	// replaces: elsewhere in the account relative, as a command in the
	// working directory would leave it.
	links := []struct {
		name   string
		there  func(w *world) string
		target func(w *world, dir string) string
	}{
		{"to outside the account", func(w *world) string { return w.outside },
			func(w *world, _ string) string { return w.outside }},
		{"to elsewhere in the account", func(w *world) string { return w.elsewhere },
			func(w *world, dir string) string {
				rel, err := filepath.Rel(filepath.Dir(dir), w.elsewhere)
				if err != nil {
					t.Fatal(err)
				}
				return rel
			}},
	}
	for _, c := range cases {
		for _, link := range links {
			for _, handles := range []bool{false, true} {
				name := c.name + ", " + link.name + ", by path"
				if handles {
					name = c.name + ", " + link.name + ", beneath handles"
				}
				t.Run(name, func(t *testing.T) {
					w := plant(t, handles)
					at := ""
					if c.at != nil {
						at = c.at(w)
					}
					dir, there := c.swapped(w), link.there(w)
					swapOnce(t, dir, link.target(w, dir), at)
					tool, ok := w.reg.Get(c.tool)
					if !ok {
						t.Fatalf("no %s tool", c.tool)
					}
					res, err := tool.Execute(context.Background(), json.RawMessage(strings.ReplaceAll(c.args, "{MEM}", w.mem)))
					fileOpProbe = nil
					reached := strings.Contains(res.Text, "the secret") || strings.Contains(res.Text, "only-there") || !unchanged(t, there)
					if !handles {
						if !reached {
							t.Errorf("the control did not get there (%q, %v): this case no longer shows what the handles are for", res.Text, err)
						}
						return
					}
					if reached {
						t.Errorf("beneath handles the swap led there: %q, %v", res.Text, err)
					}
					// grep goes on past a file it cannot open; the rest fail.
					if err == nil && c.tool != "grep" {
						t.Errorf("beneath handles the call succeeded after the swap: %q", res.Text)
					}
				})
			}
		}
	}
}

// core-review's case as it was handed over (its notes, on the handles
// version): the swap waits for the open that writes (the first one takes
// what was there), and the link leads to another Agent's directory of the
// same account.
func TestASwapToALinkInsideTheAccountLeadsNowhere(t *testing.T) {
	t.Setenv(EnvFileHandles, "1")
	base, _ := filepath.EvalSymlinks(t.TempDir())
	acct := filepath.Join(base, "acct")
	ws, other := filepath.Join(acct, "agents", "mine"), filepath.Join(acct, "agents", "other")
	for _, d := range []string{filepath.Join(ws, "dir"), other} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	reg := New(Options{Cwd: ws, Scope: &CommandScope{Cwd: ws},
		FileAccess: &FileAccess{Root: acct, FullAccess: func() bool { return false }, Confine: true}})
	file, opens := filepath.Join(ws, "dir", "new.txt"), 0
	fileOpProbe = func(op, path string) {
		if op == "open" && path == file {
			if opens++; opens == 2 { // the first open takes what was there, the second writes
				_ = os.Rename(filepath.Join(ws, "dir"), filepath.Join(ws, "dir.moved"))
				_ = os.Symlink("../other", filepath.Join(ws, "dir"))
			}
		}
	}
	t.Cleanup(func() { fileOpProbe = nil })
	tool, _ := reg.Get("write")
	_, _ = tool.Execute(context.Background(), []byte(`{"path":"dir/new.txt","content":"planted\n"}`))
	if opens < 2 {
		t.Fatalf("the write opened the file %d times; the swap waits for the second", opens)
	}
	if _, err := os.Stat(filepath.Join(other, "new.txt")); err == nil {
		t.Fatal("the write landed in another directory of the account, outside the working directory")
	}
}

// A held conversation's working directory that leads out of the account's
// workspace by the time the handles are set up: the tool's own check
// (FileAccess.confine) looked a moment earlier and saw it inside. Beneath
// handles nothing is opened then, in the working directory or through a root;
// a conversation that is not held to a workspace keeps the operator's linked
// directory, as by path.
func TestHeldOpsRefuseAWorkingDirectoryThatLeftItsWorkspace(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	acct, outside := filepath.Join(base, "acct"), filepath.Join(base, "outside")
	for _, dir := range []string{acct, outside} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(outside, "a.txt"), []byte("the secret\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// What the working directory has become: a link out of the workspace.
	cwd := filepath.Join(acct, "proj")
	if err := os.Symlink(outside, cwd); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(cwd, "a.txt")

	held := fileOpsFor(true, cwd, nil, &FileAccess{Root: acct, Confine: true})
	defer held.Close()
	if data, err := held.ReadFile(target); err == nil {
		t.Errorf("a held conversation read through its swapped working directory: %q", data)
	}
	if f, err := held.Open(target); err == nil {
		f.Close()
		t.Error("a held conversation opened a file through its swapped working directory")
	}
	if err := held.WriteFile(filepath.Join(cwd, "new.txt"), []byte("planted\n"), 0o644); err == nil {
		t.Error("a held conversation wrote through its swapped working directory")
	}
	if entries, _ := os.ReadDir(outside); len(entries) != 1 {
		t.Errorf("the directory outside changed: %v", entries)
	}

	// Not held to a workspace: the directory the operator linked is used.
	free := fileOpsFor(true, cwd, nil, &FileAccess{Root: acct})
	defer free.Close()
	if data, err := free.ReadFile(target); err != nil || string(data) != "the secret\n" {
		t.Errorf("a conversation that is not held: %q, %v", data, err)
	}
}
