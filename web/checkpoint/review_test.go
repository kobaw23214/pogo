package checkpoint

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yosukeno/pogo/session"
)

func TestReviewObservedScopedFrozenAndGuarded(t *testing.T) {
	r, root := shadowHarness(t)
	write := func(p, text string) { t.Helper(); writeRootFile(t, root, p, text) }
	write("project/ours", "old\n")
	write("project/delete", "gone\n")
	write("another/hidden", "private\n")
	write("project/.gitignore", "ignored\n")
	if err := r.Checkpoint("before"); err != nil {
		t.Fatal(err)
	}
	write("project/ours", "new\n")
	write("project/opaque", "shell\n")
	write("another/hidden", "not in review\n")
	write("project/ignored", "ignored\n")
	if err := os.Remove(filepath.Join(root, "project/delete")); err != nil {
		t.Fatal(err)
	}
	rev, err := r.CaptureReview("before", "after", "project", map[string]Receipt{"project/ours": {blobHash([]byte("old\n")), blobHash([]byte("new\n"))}}, true, func(p string) bool { return strings.HasPrefix(p, "project/") })
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]session.ReviewFile{}
	for _, f := range rev.Files {
		files[f.Path] = f
	}
	if len(files) != 3 || !files["project/ours"].CanUndo || files["project/delete"].Status != "D" || files["project/opaque"].Source != "workspace" || files["project/opaque"].CanUndo {
		t.Fatalf("bad capture: %+v", rev)
	}
	write("project/ours", "later!\n")
	f := files["project/ours"]
	patch, err := r.ReviewPatch("before", "after", f.Path, f)
	if err != nil || !strings.Contains(patch.Patch, "+new") || strings.Contains(patch.Patch, "later!") {
		t.Fatalf("diff changed: %+v %v", patch, err)
	}
	if err := r.RestoreReview("before", []session.ReviewFile{f}, false, nil); !errors.Is(err, ErrChanged) {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(filepath.Join(root, f.Path))
	if string(data) != "later!\n" {
		t.Fatal("external work overwritten")
	}
}

func TestReviewLimitAndInterleavedEdits(t *testing.T) {
	r, root := shadowHarness(t)
	writeRootFile(t, root, "note", "A")
	if err := r.Checkpoint("start"); err != nil {
		t.Fatal(err)
	}
	writeRootFile(t, root, "note", "Z")
	// The first and last bytes happen to match the snapshots, but there
	// was a third party's edit between the two calls.
	first := Receipt{blobHash([]byte("A")), blobHash([]byte("B"))}
	receipt := first.Then(Receipt{blobHash([]byte("X")), blobHash([]byte("Z"))})
	for i := 0; i < maxReviewFiles+8; i++ {
		writeRootFile(t, root, fmt.Sprintf("files/%04d", i), "small")
	}
	rev, err := r.CaptureReview("start", "end", "", map[string]Receipt{"note": receipt}, true, func(string) bool { return true })
	if err != nil {
		t.Fatal(err)
	}
	if !rev.Truncated || len(rev.Files) != maxReviewFiles {
		t.Fatalf("invalid limit %d %v", len(rev.Files), rev.Truncated)
	}
	for _, f := range rev.Files {
		if f.CanUndo {
			t.Fatalf("unproven undo: %s", f.Path)
		}
	}
}

func TestReviewRecordFailureRollsBackOnlyUnchangedPublishedFiles(t *testing.T) {
	r, root := shadowHarness(t)
	files := []string{"a", "b"}
	for _, p := range files {
		writeRootFile(t, root, p, "before")
	}
	if err := r.Checkpoint("base"); err != nil {
		t.Fatal(err)
	}
	receipts := map[string]Receipt{}
	for _, p := range files {
		writeRootFile(t, root, p, "after")
		receipts[p] = Receipt{blobHash([]byte("before")), blobHash([]byte("after"))}
	}
	rev, err := r.CaptureReview("base", "end", "", receipts, false, func(string) bool { return true })
	if err != nil {
		t.Fatal(err)
	}
	fail := errors.New("transcript unavailable")
	err = r.RestoreReview("base", rev.Files, false, func() error {
		for _, p := range files {
			data, _ := os.ReadFile(filepath.Join(root, p))
			if string(data) != "before" {
				t.Fatalf("restore not staged: %s", p)
			}
		}
		writeRootFile(t, root, "b", "external")
		return fail
	})
	if !errors.Is(err, fail) {
		t.Fatalf("restore returned %v", err)
	}
	for p, want := range map[string]string{"a": "after", "b": "external"} {
		data, _ := os.ReadFile(filepath.Join(root, p))
		if string(data) != want {
			t.Fatalf("%s = %s; want %s", p, data, want)
		}
	}
	if names, _ := filepath.Glob(filepath.Join(root, ".pogo-restore-*")); len(names) != 0 {
		t.Fatal("restore left temporary files", names)
	}
}

func TestReviewIgnoredAndLinkedFiles(t *testing.T) {
	r, root := shadowHarness(t)
	writeRootFile(t, root, ".gitignore", "ignored/\n")
	if err := r.Checkpoint("before"); err != nil {
		t.Fatal(err)
	}
	writeRootFile(t, root, "ignored/note", "secret")
	external := t.TempDir()
	writeRootFile(t, external, "x", "private")
	if err := os.Symlink(external, filepath.Join(root, "linked")); err != nil {
		t.Skip(err)
	}
	receipts := map[string]Receipt{"ignored/note": {noBlob, blobHash([]byte("secret"))}, "linked/x": {noBlob, blobHash([]byte("private"))}}
	rev, err := r.CaptureReview("before", "after", "", receipts, false, func(string) bool { return true })
	// Literal symlink descendants are unavailable, including when git rejects
	// check-ignore on them. Neither file may leak into a review.
	if err == nil && len(rev.Files) != 0 {
		t.Fatalf("private path escaped: %+v", rev)
	}
}

func TestReviewOversizeDoesNotReportCleanOrReadOutsideBudget(t *testing.T) {
	r, root := shadowHarness(t)
	if err := r.Checkpoint("base"); err != nil {
		t.Fatal(err)
	}
	name := filepath.Join(root, "large.dat")
	file, err := os.Create(name)
	if err != nil {
		t.Fatal(err)
	}
	file.Close()
	if err := os.Truncate(name, maxReviewFile+1); err != nil {
		t.Fatal(err)
	}
	rev, err := r.CaptureReview("base", "end", "", nil, true, func(string) bool { return true })
	if err != nil || !rev.Truncated || len(rev.Files) != 0 {
		t.Fatalf("large change falsely clean: %+v %v", rev, err)
	}
}

func TestReviewContentValidatesBothTreesAndSize(t *testing.T) {
	r, root := shadowHarness(t)
	writeRootFile(t, root, "changed", "old")
	writeRootFile(t, root, "unrelated", "hidden")
	writeRootFile(t, root, "over", strings.Repeat("a", maxReviewFile+1))
	if err := os.Symlink("unrelated", filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	if err := r.Checkpoint("base"); err != nil {
		t.Fatal(err)
	}
	writeRootFile(t, root, "changed", "new")
	writeRootFile(t, root, "over", "small now")
	if err := r.Checkpoint("end"); err != nil {
		t.Fatal(err)
	}
	f := session.ReviewFile{Path: "changed", OldMode: "100644", NewMode: "100644", OldBlob: blobHash([]byte("old")), NewBlob: blobHash([]byte("new"))}
	if data, err := r.ReviewContent("base", "end", f, true); err != nil || string(data) != "new" {
		t.Fatalf("valid snapshot: %q %v", data, err)
	}
	if _, err := r.ReviewContent("expired", "end", f, true); !errors.Is(err, ErrNoCheckpoint) {
		t.Fatalf("expired checkpoint: %v", err)
	}
	deny := func(f session.ReviewFile, post bool) {
		t.Helper()
		if _, err := r.ReviewContent("base", "end", f, post); !errors.Is(err, ErrNoCheckpoint) {
			t.Fatalf("invalid snapshot accepted for %s: %v", f.Path, err)
		}
	}
	// A valid object id belonging to a different path is never enough.
	bad := f
	bad.OldBlob = blobHash([]byte("hidden"))
	deny(bad, false)
	deny(bad, true)
	bad = f
	bad.NewBlob = blobHash([]byte("hidden"))
	deny(bad, false)
	deny(bad, true)
	bad = f
	bad.Path = "link"
	bad.OldBlob, bad.NewBlob = blobHash([]byte("unrelated")), blobHash([]byte("unrelated"))
	deny(bad, true)
	bad.OldMode, bad.NewMode = "120000", "120000"
	deny(bad, true)
	bad = f
	bad.Path = "over"
	bad.OldBlob, bad.NewBlob = blobHash([]byte(strings.Repeat("a", maxReviewFile+1))), blobHash([]byte("small now"))
	deny(bad, false)
	if data, err := r.ReviewContent("base", "end", bad, true); err != nil || string(data) != "small now" {
		t.Fatalf("bounded newer side: %q %v", data, err)
	}
}
