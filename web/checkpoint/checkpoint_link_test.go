package checkpoint

import (
	"os"
	"path/filepath"
	"testing"
)

// The preview does not measure an untracked link. git lists one as a file
// created since the checkpoint, and counting its lines went through it: the
// dialog then showed how many lines a file outside the work tree has.
func TestPreviewDoesNotCountLinesThroughALink(t *testing.T) {
	r, root := shadowHarness(t)
	writeRootFile(t, root, "kept.md", "x\n")
	if err := r.Checkpoint("rec1"); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "elsewhere.txt")
	if err := os.WriteFile(outside, []byte("1\n2\n3\n4\n5\n6\n7\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "peek")); err != nil {
		t.Fatal(err)
	}
	writeRootFile(t, root, "new.md", "a\nb\n")

	changes, ok := r.Preview("rec1")
	if !ok {
		t.Fatal("preview says there is no checkpoint")
	}
	byPath := make(map[string]FileChange, len(changes))
	for _, c := range changes {
		byPath[c.Path] = c
	}
	if c, ok := byPath["peek"]; !ok || c.Removed != -1 {
		t.Errorf("the untracked link = %+v (listed: %v), want no line count", c, ok)
	}
	// An ordinary new file is still measured.
	if c := byPath["new.md"]; c.Status != "A" || c.Removed != 2 {
		t.Errorf("the untracked file = %+v, want A -2", c)
	}
}
