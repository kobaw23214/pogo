//go:build unix

package agent

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// A named pipe under an instruction file's name is not waited on. Opening one
// for reading holds the caller until something opens the other end, and the
// caller here is whoever builds a conversation's system prompt: one `mkfifo
// AGENTS.md` in a workspace would hang every conversation started in it, each
// attempt holding a thread of the server for good. The pipe is not a regular
// file, so it is treated as absent and the next name is tried.
func TestProjectInstructionsDoNotWaitOnANamedPipe(t *testing.T) {
	dir := t.TempDir()
	pipe := filepath.Join(dir, "AGENTS.md")
	if err := syscall.Mkfifo(pipe, 0o600); err != nil {
		t.Skipf("no named pipes here: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "CLAUDE.md"), []byte("use tabs\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	type loaded struct {
		text  string
		found bool
	}
	done := make(chan loaded, 1)
	go func() {
		var budget ProjectInstructionBudget
		text, found := budget.Load(dir, "AGENTS.md")
		done <- loaded{text, found}
	}()
	select {
	case got := <-done:
		if got.found || got.text != "" {
			t.Fatalf("a named pipe was loaded as an instruction file: found %v, text %q", got.found, got.text)
		}
	case <-time.After(3 * time.Second):
		// Open the other end so the reader that is stuck can go and the test
		// binary can finish.
		if w, err := os.OpenFile(pipe, os.O_RDWR|syscall.O_NONBLOCK, 0); err == nil {
			defer w.Close()
		}
		t.Fatal("loading an instruction file waited on a named pipe")
	}

	if prompt := JoinPromptParts(SystemPromptParts(dir)); !strings.Contains(prompt, "use tabs") {
		t.Errorf("the prompt did not fall through to CLAUDE.md:\n%s", prompt)
	}
}

// A link that stays inside the workspace still loads, written either way:
// AGENTS.md checked in as a link to CLAUDE.md is common, and holding the open
// to the directory must not cost that.
func TestProjectInstructionsFollowALinkInsideTheWorkspace(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "CLAUDE.md"), []byte("use tabs\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "AGENTS.md")
	for _, target := range []string{"CLAUDE.md", filepath.Join(dir, "CLAUDE.md")} {
		os.Remove(link)
		if err := os.Symlink(target, link); err != nil {
			t.Skipf("no symlinks here: %v", err)
		}
		var budget ProjectInstructionBudget
		if text, found := budget.Load(dir, "AGENTS.md"); !found || !strings.Contains(text, "use tabs") {
			t.Errorf("a link to %s was not loaded: found %v, text %q", target, found, text)
		}
	}
}

// The open is held to the directory as well as the check before it. Between
// the two a command running in the workspace can put a link where the file
// was; what is then opened must still be a file under the directory, or
// nothing.
func TestProjectInstructionsAreOpenedBeneathTheDirectory(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dir, outside := filepath.Join(base, "ws"), filepath.Join(base, "outside")
	for _, d := range []string{filepath.Join(dir, "sub"), outside} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	secret := filepath.Join(outside, "secret.txt")
	if err := os.WriteFile(secret, []byte("not the workspace's\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "sub", "AGENTS.md"), []byte("inside\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// What the check hands on: a path under the directory, already resolved.
	f, _, ok := openRegularBeneath(dir, filepath.Join("sub", "AGENTS.md"))
	if !ok {
		t.Fatal("a regular file under the directory was not opened")
	}
	f.Close()

	// The same path after the file was swapped for a link that leaves.
	if err := os.Remove(filepath.Join(dir, "sub", "AGENTS.md")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secret, filepath.Join(dir, "sub", "AGENTS.md")); err != nil {
		t.Skipf("no symlinks here: %v", err)
	}
	if f, _, ok := openRegularBeneath(dir, filepath.Join("sub", "AGENTS.md")); ok {
		f.Close()
		t.Error("a link out of the directory, put there after the check, was opened")
	}

	// And after a directory on the way was swapped for one.
	if err := os.RemoveAll(filepath.Join(dir, "sub")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "sub")); err != nil {
		t.Fatal(err)
	}
	if f, _, ok := openRegularBeneath(dir, filepath.Join("sub", "secret.txt")); ok {
		f.Close()
		t.Error("a directory swapped for a link out of the workspace was followed")
	}
	// A directory under the name is not a file to load either.
	if f, _, ok := openRegularBeneath(dir, "."); ok {
		f.Close()
		t.Error("the directory itself was opened as an instruction file")
	}
}
