package webservice

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// dataConfig is what the programs that work on data are told, here.
func dataConfig(more map[string]any) map[string]any {
	config := map[string]any{"max_bytes": 1 << 20, "max_files": 100, "max_depth": 32, "max_path": 500, "max_manifest": 1 << 20, "reserve": 0, "owner": []int{os.Getuid(), os.Getgid()}}
	maps.Copy(config, more)
	return config
}

// runData runs a program of pythonData. It may print a line before its last.
func runData(t *testing.T, before string, config map[string]any) (result map[string]any, lines []string, code int) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute) // one that hangs is ended
	defer cancel()
	command := exec.CommandContext(ctx, pythonForNetworkTest(t), "-I", "-c", before+pythonData, mustJSON(t, dataConfig(config)))
	command.Env = []string{"LC_ALL=C"}
	out, err := command.Output()
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		code = exit.ExitCode()
		if len(exit.Stderr) > 0 {
			t.Fatalf("%s", exit.Stderr)
		}
	} else if err != nil {
		t.Fatal(err)
	}
	lines = strings.Split(strings.TrimSuffix(string(out), "\n"), "\n")
	_ = json.Unmarshal([]byte(lines[len(lines)-1]), &result)
	return result, lines, code
}

var someData = map[string]string{
	"app.db": "database", "a/b/c.txt": "x", "a-b": "x run", "a/empty/": "", "ä ö.txt": "y", "zero": "", ".hidden/x": "h", "a/.tmp/kept": "k",
}

// What a backup has of it.
func someDataBackedUp() map[string]string {
	kept := maps.Clone(someData)
	kept[".hidden/"], kept["a/"], kept["a/b/"], kept["a/.tmp/"] = "", "", "", ""
	for name := range kept {
		if strings.HasSuffix(name, "/") && name != "a/empty/" {
			delete(kept, name)
		}
	}
	return kept
}

func TestDataIsCopiedAsAResultIs(t *testing.T) {
	data, out := t.TempDir(), t.TempDir()
	buildTree(t, data, someData)
	buildTree(t, data, map[string]string{".tmp/tomcat/x": "not kept", ".pogo-restore-1/new/x": "not kept", "a/link": "→ b/c.txt", "outside": "→ /etc/passwd", "gone": "→ nowhere", "z1": "→ nowhere", "z2": "→ nowhere"})
	if err := syscall.Mkfifo(filepath.Join(data, "a/pipe"), 0600); err != nil {
		t.Fatal(err)
	}
	when := time.Date(2020, 2, 3, 4, 5, 6, 7000, time.UTC)
	if err := os.Chtimes(filepath.Join(data, "app.db"), when, when); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(data, "app.db"), 0600); err != nil {
		t.Fatal(err)
	}
	summary, lines, code := runData(t, "", map[string]any{"action": "backup", "live": true, "source": data, "result": out})
	if code != 0 || len(lines) != 2 || lines[0] != `{"copied": true}` {
		t.Fatalf("%d %q", code, lines)
	}
	if got := treeOf(t, filepath.Join(out, treeFiles)); !maps.Equal(got, someDataBackedUp()) {
		t.Errorf("got  %q\nwant %q", got, someDataBackedUp())
	}
	text, err := os.ReadFile(filepath.Join(out, treeManifest))
	if err != nil {
		t.Fatal(err)
	}
	if entries, _ := os.ReadDir(out); len(entries) != 2 {
		t.Errorf("%v", entries)
	}
	parsed, err := parseManifest(text)
	if err != nil || parsed.digest() != summary["digest"] || sha(string(text)) != summary["digest"] || len(parsed.files) != 7 || !slices.Equal(parsed.directories, []string{".hidden", "a", "a/.tmp", "a/b", "a/empty"}) {
		t.Errorf("%v %s %v", err, text, summary)
	}
	if fmt.Sprint(summary["files"], summary["bytes"], summary["skipped"], summary["skipped_names"]) != "7 15 6 [a/link a/pipe gone outside z1]" {
		t.Errorf("%v", summary)
	}
	info, err := os.Stat(filepath.Join(out, treeFiles, "app.db"))
	if err != nil || !info.ModTime().Equal(when) || info.Mode() != 0644 {
		t.Errorf("%v %v", info, err)
	}
	// Collected as a result it would have the same digest.
	for _, name := range []string{"a/link", "a/pipe", "gone", "outside", "z1", "z2"} {
		if err := os.Remove(filepath.Join(data, name)); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{".tmp", ".pogo-restore-1"} {
		if err := os.RemoveAll(filepath.Join(data, name)); err != nil {
			t.Fatal(err)
		}
	}
	collected, code := runHelper(t, pythonCollect, map[string]any{"source": data, "result": t.TempDir(), "include": []string{"."}, "entry": "", "max_bytes": 1 << 20, "max_files": 50, "max_depth": 32})
	if code != 0 || collected["digest"] != summary["digest"] {
		t.Errorf("%v", collected)
	}
	// So it has if it is looked at where it is.
	if err := os.Remove(filepath.Join(out, treeManifest)); err != nil {
		t.Fatal(err)
	}
	again, _, code := runData(t, "", map[string]any{"action": "backup", "result": out})
	if code != 0 || again["digest"] != summary["digest"] {
		t.Errorf("%v", again)
	}
}

// Nothing is a backup that has no manifest.
func TestDataThatCannotBeCopiedLeavesNoManifest(t *testing.T) {
	deep := strings.Repeat("d/", 33) + "x"
	for name, tc := range map[string]struct {
		data   map[string]string
		config map[string]any
		before string
		code   string
		says   string
		path   any
	}{
		"too large":           {map[string]string{"a": "123", "b": "45678"}, map[string]any{"max_bytes": 7}, "", "STORAGE_LIMIT_EXCEEDED", "more than the 0 MiB", "b"},
		"one too large":       {map[string]string{"a": strings.Repeat("x", 3<<20)}, nil, "", "STORAGE_LIMIT_EXCEEDED", "more than the 1 MiB", "a"},
		"too many files":      {map[string]string{"a": "", "b/c": "", "d": ""}, map[string]any{"max_files": 3}, "", "BACKUP_INVALID", "more than 3 files: d", "d"},
		"too deep":            {map[string]string{deep: ""}, nil, "", "BACKUP_INVALID", "nested too deep", strings.TrimSuffix(strings.Repeat("d/", 33), "/")},
		"too long":            {map[string]string{"dir/name": ""}, map[string]any{"max_path": 7}, "", "BACKUP_INVALID", "too long: dir/name", "dir/name"},
		"no room":             {map[string]string{"a": "123"}, map[string]any{"reserve": 1 << 60}, "", "STORAGE_LIMIT_EXCEEDED", "the disk of this machine", nil},
		"the disk is full":    {map[string]string{"a": "123"}, nil, "import errno, os\ndef full(*a): raise OSError(errno.ENOSPC, 'full')\nos.write = full\n", "STORAGE_LIMIT_EXCEEDED", "the disk of this machine", nil},
		"too long a manifest": {map[string]string{"a": "123"}, map[string]any{"max_manifest": 100}, "", "BACKUP_INVALID", "too many files, with too long names", nil},
		"nobody asks for it":  {map[string]string{"a": "123"}, map[string]any{"go": "/nowhere/go", "patience": 0.05}, "", "RUNNER_UNAVAILABLE", "never asked for", nil},
	} {
		t.Run(name, func(t *testing.T) {
			data, out := t.TempDir(), t.TempDir()
			buildTree(t, data, tc.data)
			config := map[string]any{"action": "backup", "live": true, "source": data, "result": out}
			maps.Copy(config, tc.config)
			result, _, code := runData(t, tc.before, config)
			says := refusedWith(t, result, code, tc.code)
			details, _ := result["error"].(map[string]any)["details"].(map[string]any)
			if !strings.Contains(says, tc.says) || details["path"] != tc.path {
				t.Errorf("%s %v", says, details)
			}
			if _, err := os.Lstat(filepath.Join(out, treeManifest)); !errors.Is(err, fs.ErrNotExist) {
				t.Error("there is a manifest")
			}
		})
	}
	// An error of any other kind is none of the data's.
	data, out := t.TempDir(), t.TempDir()
	buildTree(t, data, someData)
	if result, _, code := runData(t, "import os\ndef fail(*a): raise OSError(5, 'I/O')\nos.write = fail\n", map[string]any{"action": "backup", "live": true, "source": data, "result": out}); code != 3 {
		t.Errorf("%d %v", code, result)
	}
}

// A copy begins when it is asked for, which is when the service is paused.
// What the copy found to be a file may be something else when it opens it. A
// paused service cannot do that, but the copy does not count on it.
func TestEntriesThatChangeUnderTheCopyAreNotFollowed(t *testing.T) {
	data, out := t.TempDir(), t.TempDir()
	buildTree(t, data, map[string]string{"a": "plain"})
	outside := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(outside, []byte("not of the data"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(data, "link")); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(data, "pipe"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"link", "pipe"} {
		t.Run(name, func(t *testing.T) {
			// It is a plain file when it is looked at.
			before := "import os\n_stat = os.stat\ndef _as_found(name, *a, **k):\n    if name == " + strconv.Quote(name) + ":\n        return _stat(" + strconv.Quote(filepath.Join(data, "a")) + ")\n    return _stat(name, *a, **k)\nos.stat = _as_found\n"
			result := filepath.Join(out, name)
			if err := os.Mkdir(result, 0755); err != nil {
				t.Fatal(err)
			}
			_, lines, code := runData(t, before, map[string]any{"action": "backup", "live": true, "source": data, "result": result})
			if code == -1 {
				t.Fatal("it hangs")
			}
			for file, content := range treeOf(t, result) {
				if strings.Contains(content, "not of the data") {
					t.Errorf("%s has what %s points to: %d %q", file, name, code, lines)
				}
			}
		})
	}
}

func TestDataIsCopiedWhenItIsAskedFor(t *testing.T) {
	data, out := t.TempDir(), t.TempDir()
	buildTree(t, data, map[string]string{"a": "before"})
	ended := make(chan []string, 1)
	go func() {
		_, lines, _ := runData(t, "", map[string]any{"action": "backup", "live": true, "source": data, "result": out, "go": filepath.Join(out, "go"), "patience": 30})
		ended <- lines
	}()
	time.Sleep(300 * time.Millisecond)
	buildTree(t, data, map[string]string{"a": "after"})
	if err := os.WriteFile(filepath.Join(out, "go"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if lines := <-ended; len(lines) != 2 {
		t.Fatalf("%q", lines)
	}
	if got := treeOf(t, out); got["files/a"] != "after" || len(got) != 3 {
		t.Errorf("%q", got)
	}
}

// makeBackup makes one of a tree, and returns where, and its digest.
func makeBackup(t *testing.T, tree map[string]string) (dir, digest string) {
	t.Helper()
	data, out := t.TempDir(), t.TempDir()
	buildTree(t, data, tree)
	summary, lines, code := runData(t, "", map[string]any{"action": "backup", "live": true, "source": data, "result": out})
	if code != 0 {
		t.Fatalf("%q", lines)
	}
	return out, fmt.Sprint(summary["digest"])
}

var oldData = map[string]string{"app.db": "old database", "a": "a file of before", "only/before": "x", "link": "→ app.db", "empty/": ""}

const stageName = ".pogo-restore-0123"

func TestBackupTakesThePlaceOfData(t *testing.T) {
	for name, before := range map[string]map[string]string{"some": oldData, "none": {}, "the same": someData, "its remains": {".pogo-restore-9/new/x": "y", "b": "z"}} {
		t.Run(name, func(t *testing.T) {
			backup, digest := makeBackup(t, someData)
			data := t.TempDir()
			buildTree(t, data, before)
			config := map[string]any{"action": "stage", "data": data, "backup": backup, "digest": digest, "stage": stageName}
			// Whatever the umask of the helper is.
			result, lines, code := runData(t, "import os\nos.umask(0o077)\n", config)
			if code != 0 || result["staged"] != true {
				t.Fatalf("%q", lines)
			}
			// Not a thing of the data has changed.
			now := treeOf(t, data)
			maps.DeleteFunc(now, func(name, _ string) bool { return strings.HasPrefix(name, stageName) })
			if want := treeOfTree(t, before); !maps.Equal(now, want) {
				t.Errorf("got  %q\nwant %q", now, want)
			}
			for range 2 { // as often as it takes
				if result, lines, code := runData(t, "", map[string]any{"action": "swap", "data": data, "stage": stageName}); code != 0 || result["done"] != true {
					t.Fatalf("%q", lines)
				}
				if got := treeOf(t, data); !maps.Equal(got, someDataBackedUp()) {
					t.Errorf("got  %q\nwant %q", got, someDataBackedUp())
				}
			}
			info, err := os.Stat(filepath.Join(data, "a"))
			if err != nil || info.Mode() != fs.ModeDir|0755 {
				t.Errorf("%v %v", info, err)
			}
			if entries, _ := os.ReadDir(data); slices.ContainsFunc(entries, func(e fs.DirEntry) bool { return strings.HasPrefix(e.Name(), ".pogo") }) {
				t.Errorf("%v", entries)
			}
		})
	}
}

// treeOfTree is what treeOf would find of a tree that was built.
func treeOfTree(t *testing.T, tree map[string]string) map[string]string {
	t.Helper()
	dir := t.TempDir()
	buildTree(t, dir, tree)
	return treeOf(t, dir)
}

func TestStagedBackupIsDiscarded(t *testing.T) {
	backup, digest := makeBackup(t, someData)
	data := t.TempDir()
	buildTree(t, data, oldData)
	want := treeOf(t, data)
	if _, lines, code := runData(t, "", map[string]any{"action": "stage", "data": data, "backup": backup, "digest": digest, "stage": stageName}); code != 0 {
		t.Fatalf("%q", lines)
	}
	// What a service may have put beside what was staged, when an old runner
	// started it on data that was half swapped.
	if err := os.WriteFile(filepath.Join(data, stageName, "written"), []byte("x"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(data, filepath.Join(data, stageName, "link")); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, lines, code := runData(t, "", map[string]any{"action": "discard", "data": data, "stage": stageName}); code != 0 {
			t.Fatalf("%q", lines)
		}
		if got := treeOf(t, data); !maps.Equal(got, want) {
			t.Errorf("got  %q\nwant %q", got, want)
		}
	}
}

func TestBackupThatIsNotWholeIsNotStaged(t *testing.T) {
	for name, tc := range map[string]struct {
		damage func(dir string) error
		config map[string]any
		before string
		code   string
	}{
		"another content":  {func(dir string) error { return os.WriteFile(filepath.Join(dir, "files/a/b/c.txt"), []byte("y"), 0644) }, nil, "", "BACKUP_INVALID"},
		"another mode":     {func(dir string) error { return os.Chmod(filepath.Join(dir, "files/a-b"), 0644) }, nil, "", "BACKUP_INVALID"},
		"a file too few":   {func(dir string) error { return os.Remove(filepath.Join(dir, "files/zero")) }, nil, "", "BACKUP_INVALID"},
		"a file too many":  {func(dir string) error { return os.WriteFile(filepath.Join(dir, "files/more"), nil, 0644) }, nil, "", "BACKUP_INVALID"},
		"no directory":     {func(dir string) error { return os.Remove(filepath.Join(dir, "files/a/empty")) }, nil, "", "BACKUP_INVALID"},
		"another manifest": {func(dir string) error { return os.WriteFile(filepath.Join(dir, treeManifest), []byte("{}"), 0644) }, nil, "", "BACKUP_INVALID"},
		"another digest":   {nil, map[string]any{"digest": sha("x")}, "", "BACKUP_INVALID"},
		"no room":          {nil, map[string]any{"reserve": 1 << 60}, "", "STORAGE_LIMIT_EXCEEDED"},
		"the disk is full": {nil, nil, "import errno, os\ndef full(*a): raise OSError(errno.ENOSPC, 'full')\nos.write = full\n", "STORAGE_LIMIT_EXCEEDED"},
	} {
		t.Run(name, func(t *testing.T) {
			backup, digest := makeBackup(t, someData)
			if tc.damage != nil {
				if err := tc.damage(backup); err != nil {
					t.Fatal(err)
				}
			}
			data := t.TempDir()
			buildTree(t, data, oldData)
			want := treeOf(t, data)
			config := map[string]any{"action": "stage", "data": data, "backup": backup, "digest": digest, "stage": stageName}
			maps.Copy(config, tc.config)
			result, _, code := runData(t, tc.before, config)
			refusedWith(t, result, code, tc.code)
			if _, lines, code := runData(t, "", map[string]any{"action": "discard", "data": data, "stage": stageName}); code != 0 {
				t.Fatalf("%q", lines)
			}
			if got := treeOf(t, data); !maps.Equal(got, want) {
				t.Errorf("got  %q\nwant %q", got, want)
			}
		})
	}
}

// pythonDeaths ends a program at every place where it changes something, twice,
// and looks at what the next one makes of that. It runs the programs itself, each
// in a process of its own: there are too many of them to be started one by one.
const pythonDeaths = `
import json, os, shutil, sys, tempfile
settings = json.loads(sys.argv[2])
scope = {'__name__': 'program'}
exec(sys.argv[1].replace('run(act)', ''), scope)
act = scope['act']

CHANGES = ('rename', 'mkdir', 'rmdir', 'unlink', 'fsync', 'sync', 'write')

def play(config, deaths):
    # Returns whether it came to its end.
    child = os.fork()
    if child == 0:
        left = [deaths]
        def deadly(name):
            real = getattr(os, name)
            def call(*args, **kwargs):
                if left[0] == 0:
                    os._exit(9)
                left[0] -= 1
                return real(*args, **kwargs)
            setattr(os, name, call)
        for name in CHANGES if deaths is not None else ():
            deadly(name)
        try:
            act(dict(settings['config'], **config))
        except BaseException as error:
            print('raised', type(error).__name__, error, flush=True)
            os._exit(1)
        os._exit(0)
    status = os.waitstatus_to_exitcode(os.waitpid(child, 0)[1])
    if status not in (0, 9):
        sys.exit('it ended with %d' % status)
    return status == 0

def look(root):
    found = {}
    for path, directories, files in os.walk(root):
        for name in directories + files:
            whole = os.path.join(path, name)
            relative = os.path.relpath(whole, root)
            if os.path.islink(whole):
                found[relative] = 'link ' + os.readlink(whole)
            elif os.path.isdir(whole):
                found[relative] = 'directory'
            else:
                with open(whole) as reader:
                    found[relative] = reader.read()
    return found

def fresh():
    data = tempfile.mkdtemp(dir=settings['room'])
    shutil.rmtree(data)
    shutil.copytree(settings['old'], data, symlinks=True)
    return data

old = look(settings['old'])
new = look(os.path.join(settings['config']['backup'], 'files'))
counts = {}
for action, finish, want in (('swap', 'swap', new), ('stage', 'discard', old)):
    place = 0
    while True:
        data = fresh()
        config = {'data': data}
        if action == 'swap' and not play(dict(config, action='stage'), None):
            sys.exit('not staged')
        ended = play(dict(config, action=action), place)
        if ended:
            break
        for again in (place // 2, place // 3):
            play(dict(config, action=finish), again)
        play(dict(config, action=finish), None)
        if look(data) != want:
            sys.exit('%s ended at %d: %r' % (action, place, look(data)))
        shutil.rmtree(data)
        place += 1
    counts[action] = place
print(json.dumps(counts))
`

// Wherever a swap is ended, the next one goes on to the whole of the backup; and
// wherever staging is ended, the data is as it was.
func TestSwapGoesOnWhereverItEnded(t *testing.T) {
	backup, digest := makeBackup(t, someData)
	old := t.TempDir()
	buildTree(t, old, oldData)
	settings := map[string]any{"old": old, "room": t.TempDir(), "config": dataConfig(map[string]any{"backup": backup, "digest": digest, "stage": stageName})}
	out, err := exec.Command(pythonForNetworkTest(t), "-I", "-c", pythonDeaths, pythonData, mustJSON(t, settings)).CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	var places map[string]int
	if err := json.Unmarshal(out, &places); err != nil || places["swap"] < 20 || places["stage"] < 10 {
		t.Errorf("%v %s", err, out)
	}
	t.Logf("ended at %s", out)
}

// Data may be nested deeper than any program can go.
func TestDataIsRemovedHoweverDeepItIs(t *testing.T) {
	backup, digest := makeBackup(t, someData)
	data := t.TempDir()
	depth := 5000
	if runtime.GOOS == "darwin" {
		depth = 300 // which takes as long as the rest together
	}
	make := exec.Command(pythonForNetworkTest(t), "-c", `
import os, sys
os.chdir(sys.argv[1])
for i in range(int(sys.argv[2])):
    os.mkdir('d')
    open('f', 'w').close()
    os.chdir('d')
`, data, strconv.Itoa(depth))
	if out, err := make.CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	for _, action := range []string{"stage", "swap"} {
		if _, lines, code := runData(t, "", map[string]any{"action": action, "data": data, "backup": backup, "digest": digest, "stage": stageName}); code != 0 {
			t.Fatalf("%s: %q", action, lines)
		}
	}
	if got := treeOf(t, data); !maps.Equal(got, someDataBackedUp()) {
		t.Errorf("%q", got)
	}
}

func TestDataSpace(t *testing.T) {
	result, _, code := runData(t, "", map[string]any{"action": "space", "path": t.TempDir()})
	if free, _ := result["free"].(float64); code != 0 || free < 1<<20 {
		t.Errorf("%v", result)
	}
}
