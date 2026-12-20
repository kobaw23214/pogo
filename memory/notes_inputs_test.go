package memory

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The mark round-trips through the file, is written only when set, and a
// file a session wrote by hand (no such line) reads as unmarked.
func TestExternalInputMarkRoundTrips(t *testing.T) {
	dir := t.TempDir()
	if _, err := SaveNote(dir, Note{Path: "a.md", Type: NoteProject, Content: "x\n", ExternalInput: true, Origin: OriginDistill}, true); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(filepath.Join(dir, "a.md"))
	if !strings.Contains(string(raw), "\ninputs: external\n") {
		t.Errorf("frontmatter lacks the mark:\n%s", raw)
	}
	if note, err := ReadNote(dir, "a.md"); err != nil || !note.ExternalInput {
		t.Errorf("read back %+v, %v", note, err)
	}
	if _, err := SaveNote(dir, Note{Path: "b.md", Type: NoteProject, Content: "y\n", Origin: OriginDistill}, true); err != nil {
		t.Fatal(err)
	}
	raw, _ = os.ReadFile(filepath.Join(dir, "b.md"))
	if strings.Contains(string(raw), "inputs:") {
		t.Errorf("an unmarked note carries an inputs line:\n%s", raw)
	}
	if err := os.WriteFile(filepath.Join(dir, "c.md"), []byte("hand written\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if note, err := ReadNote(dir, "c.md"); err != nil || note.ExternalInput {
		t.Errorf("a hand-written file read as %+v, %v", note, err)
	}
}
