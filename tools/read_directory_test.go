package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A read whose path names a directory gets the listing ls would give, headed by a
// line saying what happened, where it used to fail with the system's "is a
// directory". Both ways to the files (held directory handles and plain paths)
// give the same answer.
func TestReadOfADirectoryGivesItsEntries(t *testing.T) {
	for _, handles := range []bool{false, true} {
		t.Run(fmt.Sprintf("handles=%v", handles), func(t *testing.T) {
			dir := t.TempDir()
			write(t, dir, "world/World.java", "class World {}\n")
			write(t, dir, "world/scope.java", "class Scope {}\n")
			write(t, dir, "world/inner/deep.txt", "")

			res, err := (&Read{Cwd: dir, handles: handles}).Execute(context.Background(), args(t, readArgs{Path: "world"}))
			if err != nil {
				t.Fatalf("read of a directory failed: %v", err)
			}
			if want := directoryNote + "\ninner/\nscope.java\nWorld.java"; res.Text != want {
				t.Fatalf("text = %q, want %q", res.Text, want)
			}
			d, ok := res.Details.(ReadDirectoryDetails)
			if !ok || !d.Directory || d.Path != "world" || d.Entries != 3 || d.Dirs != 1 || d.Files != 2 || d.Total != 3 || d.Truncated {
				t.Fatalf("details = %#v", res.Details)
			}
			// One level, as ls: nothing below inner/ is named.
			if strings.Contains(res.Text, "deep.txt") {
				t.Fatalf("listing went below one level: %q", res.Text)
			}

			// The same through an absolute path and through a link to the directory.
			if err := os.Symlink("world", filepath.Join(dir, "link")); err != nil {
				t.Fatal(err)
			}
			for _, p := range []string{filepath.Join(dir, "world"), "link"} {
				again, err := (&Read{Cwd: dir, handles: handles}).Execute(context.Background(), args(t, readArgs{Path: p}))
				if err != nil || again.Text != res.Text {
					t.Fatalf("read %s = %q, %v", p, again.Text, err)
				}
			}
		})
	}
}

// What the details look like on the wire is what the web UI keys on: entries
// (and no total_lines) with directory set.
func TestReadOfADirectoryIsMarkedForTheInterface(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "world/a.txt", "a\n")
	res, err := (&Read{Cwd: dir}).Execute(context.Background(), args(t, readArgs{Path: "world"}))
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(res.Details)
	if err != nil {
		t.Fatal(err)
	}
	var wire map[string]any
	if err := json.Unmarshal(raw, &wire); err != nil {
		t.Fatal(err)
	}
	if wire["directory"] != true || wire["entries"] != float64(1) || wire["path"] != "world" {
		t.Fatalf("details on the wire = %s", raw)
	}
	if _, ok := wire["total_lines"]; ok {
		t.Fatalf("a directory's details must not look like a file's: %s", raw)
	}
}

func TestReadOfAnEmptyDirectorySaysSo(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "nothing"), 0o755); err != nil {
		t.Fatal(err)
	}
	res, err := (&Read{Cwd: dir}).Execute(context.Background(), args(t, readArgs{Path: "nothing"}))
	if err != nil {
		t.Fatal(err)
	}
	if res.Text != directoryNote+"\n"+emptyDirectoryNote {
		t.Fatalf("text = %q", res.Text)
	}
}

// offset and limit count lines in a file. With a directory they are not applied
// to the entries, and the model is told so rather than left to wonder.
func TestReadOfADirectorySaysOffsetAndLimitWereNotUsed(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "world/a.txt", "a\n")
	write(t, dir, "world/b.txt", "b\n")
	res, err := (&Read{Cwd: dir}).Execute(context.Background(), args(t, readArgs{Path: "world", Offset: 2, Limit: 1}))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res.Text, "offset and limit count lines in a file, so they were not used") ||
		!strings.HasSuffix(res.Text, "\na.txt\nb.txt") {
		t.Fatalf("text = %q", res.Text)
	}
}

// In a batch the directory is one section like any other: its entries are the
// section's body, the files beside it read as before, and the call does not fail.
func TestReadManyListsTheDirectoryAmongTheFiles(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "a.go", "package a\n")
	write(t, dir, "world/World.java", "class World {}\n")
	write(t, dir, "world/sub/x.txt", "")

	res, err := (&Read{Cwd: dir}).Execute(context.Background(), args(t, readArgs{Paths: []string{"a.go", "world"}}))
	if err != nil {
		t.Fatalf("the call failed: %v", err)
	}
	details, ok := res.Details.(ReadManyDetails)
	if !ok || len(details.Files) != 2 {
		t.Fatalf("details = %#v", res.Details)
	}
	file, folder := details.Files[0], details.Files[1]
	if file.Directory || file.Error != "" || file.TotalLines == 0 {
		t.Fatalf("the file's section = %+v", file)
	}
	if !folder.Directory || folder.Error != "" || folder.Entries != 2 || folder.Truncated {
		t.Fatalf("the directory's section = %+v", folder)
	}
	if body := res.Text[folder.BodyOffset : folder.BodyOffset+folder.BodyLength]; body != "sub/\nWorld.java" {
		t.Fatalf("the directory's body = %q", body)
	}
	if !strings.Contains(res.Text, "==> world <==\n"+directoryNote+"\nsub/\nWorld.java") || !strings.Contains(res.Text, "package a") {
		t.Fatalf("text = %q", res.Text)
	}

	// Only directories is not a failed call either: every section has something in it.
	if _, err := (&Read{Cwd: dir}).Execute(context.Background(), args(t, readArgs{Paths: []string{"world", "world/sub"}})); err != nil {
		t.Fatalf("a batch of directories failed: %v", err)
	}
}

// A directory's entries take a file's share of a batch, and say so when cut.
func TestReadManyCutsADirectoryToItsShare(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "a.go", "package a\n")
	for i := 0; i < MaxLines; i++ {
		write(t, dir, fmt.Sprintf("many/f%05d.txt", i), "")
	}
	res, err := (&Read{Cwd: dir}).Execute(context.Background(), args(t, readArgs{Paths: []string{"a.go", "many"}}))
	if err != nil {
		t.Fatal(err)
	}
	folder := res.Details.(ReadManyDetails).Files[1]
	share := MaxLines / 2
	if !folder.Truncated || folder.Entries > share {
		t.Fatalf("the directory's section = %+v, share %d", folder, share)
	}
	if !strings.Contains(res.Text, fmt.Sprintf("[%d of %d entries shown.", folder.Entries, MaxLines)) {
		t.Fatalf("no note on the cut: %q", res.Text[len(res.Text)-200:])
	}
}

// A directory read through no further than ls would list it: past the entry cap
// it stops and says how to see more.
func TestReadOfADirectoryStopsAtTheEntryCap(t *testing.T) {
	dir := t.TempDir()
	for i := 0; i <= DefaultLsLimit; i++ {
		write(t, dir, fmt.Sprintf("many/f%04d", i), "")
	}
	res, err := (&Read{Cwd: dir}).Execute(context.Background(), args(t, readArgs{Path: "many"}))
	if err != nil {
		t.Fatal(err)
	}
	d := res.Details.(ReadDirectoryDetails)
	if d.Entries != DefaultLsLimit || !d.EntryLimited || !d.Truncated || d.Total != DefaultLsLimit+1 {
		t.Fatalf("details = %#v", d)
	}
	if !strings.HasSuffix(res.Text, fmt.Sprintf("[%d of %d entries shown. ls with limit=%d lists more.]", DefaultLsLimit, DefaultLsLimit+1, DefaultLsLimit*2)) {
		t.Fatalf("text ends %q", res.Text[len(res.Text)-120:])
	}
}

// Seeing a directory's names is no wider than reading its files: a directory
// outside what read may reach is refused exactly as before.
func TestReadOfADirectoryOutsideTheWorkspaceIsStillRefused(t *testing.T) {
	for _, handles := range []bool{false, true} {
		t.Run(fmt.Sprintf("handles=%v", handles), func(t *testing.T) {
			base := t.TempDir()
			ws, outside := filepath.Join(base, "ws"), filepath.Join(base, "outside")
			write(t, outside, "secret.txt", "secret\n")
			if err := os.MkdirAll(ws, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(outside, filepath.Join(ws, "out-dir")); err != nil {
				t.Fatal(err)
			}
			for _, p := range []string{outside, "out-dir", "../outside"} {
				res, err := (&Read{Cwd: ws, handles: handles}).Execute(context.Background(), args(t, readArgs{Path: p}))
				if err == nil || strings.Contains(res.Text, "secret.txt") {
					t.Fatalf("read %s = %q, %v", p, res.Text, err)
				}
				if strings.Contains(err.Error(), "secret.txt") {
					t.Fatalf("read %s error names what is inside: %v", p, err)
				}
			}
		})
	}
}
