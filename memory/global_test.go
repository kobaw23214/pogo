package memory

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func writeGlobalNote(t *testing.T, dir, name, body string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// Another conversation's memory is listed after the conversation's own, says
// whose it is and that it is read-only, and is never a root the tools may
// write. A listing without any reads exactly as before.
func TestWithGlobalListsOtherMemoryReadOnly(t *testing.T) {
	ws := t.TempDir()
	own, _ := LoadAgent(filepath.Join(ws, "agents", "ag_own"))
	ownDir := ProjectDir(filepath.Join(ws, "agents", "ag_own"))
	writeGlobalNote(t, ownDir, "mine.md", "mine")
	own, _ = LoadAgent(filepath.Join(ws, "agents", "ag_own"))
	before := own.promptSectionAt(time.Now())

	other := ProjectDir(filepath.Join(ws, "agents", "ag_other"))
	writeGlobalNote(t, other, "theirs.md", "theirs")
	missing := ProjectDir(filepath.Join(ws, "agents", "ag_gone"))
	linked := ProjectDir(filepath.Join(ws, "agents", "ag_link"))
	if err := os.MkdirAll(filepath.Dir(linked), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(other, linked); err != nil {
		t.Fatal(err)
	}
	store, diags := own.WithGlobal([]GlobalDir{
		{Path: other, Label: `Agent "Code <tour>"`},
		{Path: missing, Label: "gone"},
		{Path: linked, Label: "link"},
		{Path: "relative/dir", Label: "relative"},
	})
	if len(diags) != 0 {
		t.Fatalf("diags = %v", diags)
	}
	if _, err := os.Stat(missing); !os.IsNotExist(err) {
		t.Fatalf("a missing directory of another conversation's was made: %v", err)
	}
	if !slices.Equal(store.Roots(), []string{ownDir}) {
		t.Fatalf("roots = %v, want the conversation's own only", store.Roots())
	}
	section := store.promptSectionAt(time.Now())
	ownAt, otherAt := strings.Index(section, "mine.md"), strings.Index(section, "theirs.md")
	if ownAt < 0 || otherAt < ownAt {
		t.Fatalf("own notes first, then the others':\n%s", section)
	}
	if !strings.Contains(section, `scope="global" from="Agent &quot;Code &lt;tour&gt;&quot;"`) {
		t.Fatalf("the global directory does not say whose it is, escaped:\n%s", section)
	}
	if !strings.Contains(section, `Directories with scope="global" are not yours`) || strings.Contains(section, "gone") || strings.Contains(section, "link") {
		t.Fatalf("listing:\n%s", section)
	}
	if strings.Contains(before, "global") {
		t.Fatalf("a listing without other memory mentions it:\n%s", before)
	}
	// An empty directory of another's adds nothing, the sentence included.
	empty := ProjectDir(filepath.Join(ws, "agents", "ag_empty"))
	if err := os.MkdirAll(empty, 0o755); err != nil {
		t.Fatal(err)
	}
	quiet, _ := own.WithGlobal([]GlobalDir{{Path: empty, Label: "empty"}})
	if got := quiet.promptSectionAt(time.Now()); strings.Contains(got, "global") {
		t.Fatalf("an empty global directory changed the listing:\n%s", got)
	}
	// A refresh keeps the directory and whose it is.
	refreshed, _ := store.Refresh()
	if got := refreshed.promptSectionAt(time.Now()); !strings.Contains(got, `from="Agent &quot;Code &lt;tour&gt;&quot;"`) {
		t.Fatalf("refresh lost the label:\n%s", got)
	}
	// A nil store still takes the others' memory.
	var none *Store
	if got, _ := none.WithGlobal([]GlobalDir{{Path: other, Label: "x"}}); got.Count() != 1 || len(got.Roots()) != 0 {
		t.Fatalf("nil store: count=%d roots=%v", got.Count(), got.Roots())
	}
}
