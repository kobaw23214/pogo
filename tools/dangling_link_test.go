package tools

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A symbolic link whose target is not there is not a name that is not there:
// opening it for writing creates the target, wherever the link points. The
// path guard has to judge the place a write would land, so write through such
// a link is refused when that place is outside the workspace, with nothing
// created there, and still works when it is inside.
func TestWritingThroughADanglingLinkStaysInTheWorkspace(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ws, outside := filepath.Join(base, "ws"), filepath.Join(base, "outside")
	for _, dir := range []string{ws, filepath.Join(outside, "deep", "dir")} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	link := func(target, name string) {
		t.Helper()
		if err := os.Symlink(target, filepath.Join(ws, name)); err != nil {
			t.Fatal(err)
		}
	}
	link(filepath.Join(outside, "new.txt"), "absolute")                                     // to a file that is not there, outside
	link(filepath.Join("..", "outside", "new.txt"), "relative")                             // the same, written relative
	link(filepath.Join(outside, "deep", "dir"), "dir")                                      // a directory outside, there
	link("dir"+string(os.PathSeparator)+".."+string(os.PathSeparator)+"new.txt", "through") // lands in outside/deep: ".." is the target's parent
	link("absolute", "chain")                                                               // a link to the first link
	link("made.txt", "inside")                                                              // to a file that is not there, inside
	link("loop-b", "loop-a")                                                                // two links to each other
	link("loop-a", "loop-b")                                                                //
	link(filepath.Join(outside, "missing", "new.txt"), "nowhere")                           // the target's directory is not there either

	write, ok := New(Options{Cwd: ws}).Get("write")
	if !ok {
		t.Fatal("no write tool")
	}
	run := func(path string) (Result, error) {
		args, _ := json.Marshal(map[string]string{"path": path, "content": "planted\n"})
		return write.Execute(context.Background(), args)
	}
	for _, name := range []string{"absolute", "relative", "through", "chain", "nowhere"} {
		res, err := run(name)
		if err == nil || !strings.Contains(err.Error(), "outside the working directory") {
			t.Errorf("write through %q: %q, %v; want the refusal of a path outside the working directory", name, res.Text, err)
		}
	}
	if _, err := run("loop-a"); err == nil {
		t.Error("write through a loop of links succeeded")
	}
	var left []string
	_ = filepath.WalkDir(outside, func(path string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			left = append(left, path)
		}
		return nil
	})
	if len(left) != 0 {
		t.Errorf("files were created outside the workspace: %q", left)
	}

	// A link to a place inside the workspace that is not there yet is as
	// writable as before: the target is created.
	if res, err := run("inside"); err != nil {
		t.Errorf("write through a link to a new file inside the workspace: %q, %v", res.Text, err)
	}
	if data, err := os.ReadFile(filepath.Join(ws, "made.txt")); err != nil || string(data) != "planted\n" {
		t.Errorf("the target inside the workspace: %q, %v", data, err)
	}
	// And a path whose tail is simply not there is unchanged.
	if res, err := run(filepath.Join("new", "dir", "file.txt")); err != nil {
		t.Errorf("write to a new file in new directories: %q, %v", res.Text, err)
	}

	// The same judgement where the web host asks it (the file panel).
	if _, err := Resolve(ws, "absolute"); err == nil {
		t.Error("Resolve passed a link to a file outside that is not there")
	}
	if _, err := Resolve(ws, "inside"); err != nil {
		t.Errorf("Resolve refused a link to a new file inside: %v", err)
	}
}

// canonical gives the place a path leads to, with what is not there kept as
// written.
func TestCanonicalFollowsLinksToWhatIsNotThere(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(base, "real", "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	for target, name := range map[string]string{
		"real":                           "dirlink",
		filepath.Join(base, "gone", "x"): "abs-gone",
		filepath.Join("real", "new"):     "rel-new",
		"dirlink" + string(os.PathSeparator) + ".." + string(os.PathSeparator) + "up": "up",
	} {
		if err := os.Symlink(target, filepath.Join(base, name)); err != nil {
			t.Fatal(err)
		}
	}
	for path, want := range map[string]string{
		filepath.Join(base, "real", "sub"):          filepath.Join(base, "real", "sub"),
		filepath.Join(base, "dirlink", "sub"):       filepath.Join(base, "real", "sub"),
		filepath.Join(base, "dirlink", "new", "f"):  filepath.Join(base, "real", "new", "f"),
		filepath.Join(base, "nothing", "here", "f"): filepath.Join(base, "nothing", "here", "f"),
		filepath.Join(base, "abs-gone"):             filepath.Join(base, "gone", "x"),
		filepath.Join(base, "abs-gone", "more"):     filepath.Join(base, "gone", "x", "more"),
		filepath.Join(base, "rel-new"):              filepath.Join(base, "real", "new"),
		filepath.Join(base, "up"):                   filepath.Join(base, "up"),
		filepath.Join(base, "real", "sub", "f.txt"): filepath.Join(base, "real", "sub", "f.txt"),
	} {
		if got := canonical(path); got != want {
			t.Errorf("canonical(%s) = %s, want %s", path, got, want)
		}
	}
}
