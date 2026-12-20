package webservice

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

// runHelper runs a helper's program under the local Python.
func runHelper(t *testing.T, program string, config map[string]any) (map[string]any, int) {
	t.Helper()
	command := exec.Command(pythonForNetworkTest(t), "-I", "-c", program, mustJSON(t, config))
	command.Env = []string{"LC_ALL=C"}
	out, err := command.Output()
	code := 0
	if exit, ok := err.(*exec.ExitError); ok {
		code = exit.ExitCode()
		if len(exit.Stderr) > 0 {
			t.Fatalf("%s", exit.Stderr)
		}
	} else if err != nil {
		t.Fatal(err)
	}
	var result map[string]any
	if err := json.Unmarshal(out, &result); err != nil || strings.Count(string(out), "\n") != 1 {
		t.Fatalf("%v: %s", err, out)
	}
	return result, code
}

func refusedWith(t *testing.T, result map[string]any, exit int, code string) string {
	t.Helper()
	refusal, _ := result["error"].(map[string]any)
	if exit != 2 || refusal["code"] != code {
		t.Fatalf("exit %d: %v", exit, result)
	}
	return fmt.Sprint(refusal["message"])
}

// buildTree makes files from path → content; a path that ends in / is an empty
// directory, a content that begins with "→ " is a link, and one that begins
// with "x " an executable file.
func buildTree(t *testing.T, root string, tree map[string]string) {
	t.Helper()
	for name, content := range tree {
		p := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
			t.Fatal(err)
		}
		var err error
		if target, ok := strings.CutPrefix(content, "→ "); ok {
			err = os.Symlink(target, p)
		} else if strings.HasSuffix(name, "/") {
			err = os.MkdirAll(p, 0755)
		} else if text, ok := strings.CutPrefix(content, "x "); ok {
			err = os.WriteFile(p, []byte(text), 0755)
		} else {
			err = os.WriteFile(p, []byte(content), 0644)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
}

// treeOf is what buildTree would be given.
func treeOf(t *testing.T, root string) map[string]string {
	t.Helper()
	tree := map[string]string{}
	err := filepath.WalkDir(root, func(p string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name, _ := filepath.Rel(root, p)
		info, err := entry.Info()
		switch {
		case err != nil || name == ".":
			return err
		case entry.IsDir():
			if children, _ := os.ReadDir(p); len(children) == 0 {
				tree[name+"/"] = ""
			}
		case info.Mode().IsRegular():
			data, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			tree[name] = string(data)
			if info.Mode()&0111 != 0 {
				tree[name] = "x " + tree[name]
			}
		default:
			tree[name] = info.Mode().String()
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return tree
}

type collected struct {
	t      *testing.T
	source string
	result string
}

func newCollected(t *testing.T, tree map[string]string) *collected {
	t.Helper()
	c := &collected{t: t, source: t.TempDir(), result: t.TempDir()}
	buildTree(t, c.source, tree)
	return c
}

func (c *collected) run(entry string, include ...string) (map[string]any, int) {
	c.t.Helper()
	if err := os.RemoveAll(filepath.Join(c.result, "files")); err != nil {
		c.t.Fatal(err)
	}
	return runHelper(c.t, pythonCollect, map[string]any{"source": c.source, "result": c.result, "include": include, "entry": entry, "max_bytes": 1 << 20, "max_files": 50, "max_depth": 32})
}

func (c *collected) ok(entry string, include ...string) map[string]any {
	c.t.Helper()
	result, exit := c.run(entry, include...)
	if exit != 0 {
		c.t.Fatalf("exit %d: %v", exit, result)
	}
	return result
}

// files are those kept, and, from the manifest, the directories without any.
func (c *collected) files() map[string]string {
	c.t.Helper()
	tree := treeOf(c.t, filepath.Join(c.result, "files"))
	data, err := os.ReadFile(filepath.Join(c.result, "manifest.json"))
	if err != nil {
		c.t.Fatal(err)
	}
	var manifest struct{ Directories []string }
	if err := json.Unmarshal(data, &manifest); err != nil {
		c.t.Fatal(err)
	}
	all := slices.Concat(slices.Collect(maps.Keys(tree)), manifest.Directories)
	for _, dir := range manifest.Directories {
		if !slices.ContainsFunc(all, func(other string) bool { return strings.HasPrefix(other, dir+"/") }) {
			tree[dir+"/"] = ""
		}
	}
	return tree
}

func TestCollectorKeepsWhatIncludeNames(t *testing.T) {
	tree := map[string]string{
		"app": "x binary", "app.go": "1", "go.mod": "2", "target/a.jar": "3", "target/b.jar": "4", "target/classes/A.class": "5", "target/classes/deep/B.class": "6",
		"dist/index.html": "7", "dist/assets/x.js": "8", "dist/empty/": "", "deps/pkg/__init__.py": "9", "a[1].txt": "10", "star*name": "11", "other/dist/index.html": "12",
	}
	pick := func(names ...string) map[string]string {
		picked := map[string]string{}
		for _, name := range names {
			picked[name] = tree[name]
		}
		return picked
	}
	c := newCollected(t, tree)
	for include, want := range map[string]map[string]string{
		"app":                        pick("app"),
		"./app":                      pick("app"),
		"app*":                       pick("app", "app.go"), // also no character
		"*app*":                      pick("app", "app.go"),
		"**/a*.jar":                  pick("target/a.jar"),
		"*.go go.mod":                pick("app.go", "go.mod"),
		"target/*.jar":               pick("target/a.jar", "target/b.jar"),
		"target/?.jar":               pick("target/a.jar", "target/b.jar"),
		"*/a.jar":                    pick("target/a.jar"),
		"**/*.class":                 pick("target/classes/A.class", "target/classes/deep/B.class"),
		"target/**/B.class":          pick("target/classes/deep/B.class"),
		"target/**/a.jar":            pick("target/a.jar"), // no directory is also a number of them
		"target/classes/**":          pick("target/classes/A.class", "target/classes/deep/B.class"),
		"dist/**":                    pick("dist/index.html", "dist/assets/x.js", "dist/empty/"),
		"dist":                       pick("dist/index.html", "dist/assets/x.js", "dist/empty/"),
		"dist/":                      pick("dist/index.html", "dist/assets/x.js", "dist/empty/"),
		"dist/empty app":             pick("dist/empty/", "app"),
		"**/dist app":                pick("app", "dist/index.html", "dist/assets/x.js", "dist/empty/", "other/dist/index.html"),
		"*":                          pick("app", "app.go", "go.mod", "a[1].txt", "star*name"),
		"d*/index.html":              pick("dist/index.html"),
		"a[1].txt":                   pick("a[1].txt"), // brackets stand for themselves
		"star*name":                  pick("star*name"),
		"**":                         tree,
		".":                          tree,
		"**/**/**/**/**/**/**/x.js":  pick("dist/assets/x.js"),
		"target/a.jar target/*.jar":  pick("target/a.jar", "target/b.jar"),
		"app nothing-of-this-name/*": pick("app"),
	} {
		t.Run(include, func(t *testing.T) {
			c := &collected{t: t, source: c.source, result: t.TempDir()}
			result := c.ok("", strings.Fields(include)...)
			if got := c.files(); !maps.Equal(got, want) {
				t.Fatalf("got  %v\nwant %v", got, want)
			}
			count, bytes := 0, 0
			for name, content := range want {
				if !strings.HasSuffix(name, "/") {
					count, bytes = count+1, bytes+len(strings.TrimPrefix(content, "x "))
				}
			}
			if result["files"] != float64(count) || result["bytes"] != float64(bytes) || result["entry"] != "" || result["left"] != float64(0) {
				t.Fatalf("%v, want %d files of %d bytes", result, count, bytes)
			}
		})
	}
	for _, include := range []string{"nothing/**", "app/**", "target/*/a.jar", "dist/index.html/*", "APP"} {
		result, exit := c.run("", include)
		if message := refusedWith(t, result, exit, "ARTIFACT_INVALID"); !strings.Contains(message, include) {
			t.Errorf("%s: %s", include, message)
		}
	}
}

func TestCollectorNeedsExactlyOneEntry(t *testing.T) {
	c := newCollected(t, map[string]string{"target/app-1.jar": "a", "target/app-2.jar": "b", "target/lib/app-1.jar": "c", "other.jar": "d", "new\nline": "e"})
	for entry, want := range map[string]string{"target/app-1.jar": "target/app-1.jar", "target/*-2.jar": "target/app-2.jar", "**/lib/*.jar": "target/lib/app-1.jar", "./target/app-1.jar": "target/app-1.jar"} {
		if result := c.ok(entry, "target/**"); result["entry"] != want {
			t.Errorf("%s: %v", entry, result)
		}
	}
	for entry, want := range map[string]string{
		"target/*.jar": "matches 2", "**/*.jar": "matches 3", "nothing": "matches 0",
		"other.jar": "matches 0", // exists, but is not kept
		"target":    "matches 0", // a directory
	} {
		result, exit := c.run(entry, "target/**")
		if message := refusedWith(t, result, exit, "ARTIFACT_INVALID"); !strings.Contains(message, want) {
			t.Errorf("%s: %s", entry, message)
		}
	}
	result, exit := c.run("new*", "**")
	refusedWith(t, result, exit, "ARTIFACT_INVALID")
}

func TestCollectorFollowsNoLinkAndTakesNothingSpecial(t *testing.T) {
	outside := t.TempDir()
	buildTree(t, outside, map[string]string{"secret": "not yours", "dir/inner": "nor this"})
	c := newCollected(t, map[string]string{
		"out/app": "x fine", "out/dir/plain": "fine", "out/link-file": "→ " + outside + "/secret", "out/link-dir": "→ " + outside + "/dir", "out/link-up": "→ ../../..",
		"out/dangling": "→ nowhere", "out/to-app": "→ app", "linked-root": "→ " + outside,
	})
	if err := syscall.Mkfifo(filepath.Join(c.source, "out/pipe"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(c.source, "out/dir/plain"), os.ModeSetuid|os.ModeSetgid|os.ModeSticky|0644); err != nil {
		t.Fatal(err)
	}
	result := c.ok("out/app", "out/**")
	if got := c.files(); !maps.Equal(got, map[string]string{"out/app": "x fine", "out/dir/plain": "fine"}) {
		t.Fatalf("%v", got)
	}
	if result["left"] != float64(6) || len(result["left_names"].([]any)) != 5 || !strings.Contains(fmt.Sprint(result["left_names"]), "out/dangling") {
		t.Fatalf("%v", result)
	}
	if info, err := os.Stat(filepath.Join(c.result, "files/out/dir/plain")); err != nil || info.Mode() != 0644 {
		t.Fatal(info.Mode(), err)
	}
	for _, include := range []string{"linked-root/**", "linked-root", "out/link-dir/**", "out/link-file", "out/pipe", "out/link-up/**"} {
		result, exit := c.run("", include)
		refusedWith(t, result, exit, "ARTIFACT_INVALID")
		if files := treeOf(t, c.result); strings.Contains(fmt.Sprint(files), "yours") || strings.Contains(fmt.Sprint(files), "inner") {
			t.Fatalf("%s: %v", include, files)
		}
	}
}

func TestCollectorIsBounded(t *testing.T) {
	c := newCollected(t, map[string]string{"big": "x", "small": "y"})
	// A sparse file takes no room where it is, but would in a copy.
	if err := os.Truncate(filepath.Join(c.source, "big"), 1<<40); err != nil {
		t.Fatal(err)
	}
	result, exit := c.run("", "*")
	refusedWith(t, result, exit, "BUILD_LIMIT_EXCEEDED")
	if details := result["error"].(map[string]any)["details"].(map[string]any); details["limit"] != "disk" {
		t.Fatalf("%v", result)
	}
	c.ok("", "small")
	many := newCollected(t, map[string]string{})
	for i := range 51 {
		buildTree(t, many.source, map[string]string{fmt.Sprintf("f%d", i): "x"})
	}
	result, exit = many.run("", "*")
	if message := refusedWith(t, result, exit, "ARTIFACT_INVALID"); !strings.Contains(message, "more than 50 files") {
		t.Fatal(message)
	}
	many.ok("", "f1*")
	deep := newCollected(t, map[string]string{strings.Repeat("d/", 40) + "x": "x", "top": "y"})
	result, exit = deep.run("", "**")
	refusedWith(t, result, exit, "ARTIFACT_INVALID")
	deep.ok("", "top")
	// A pattern cannot make it work for ever.
	slow := newCollected(t, map[string]string{strings.Repeat("a", 200): "x", strings.Repeat("a/", 20) + "b": "y"})
	began := time.Now()
	result, exit = slow.run("", strings.Repeat("*a", 60)+"*c", strings.Repeat("**/a/", 15)+"c")
	refusedWith(t, result, exit, "ARTIFACT_INVALID")
	if took := time.Since(began); took > 10*time.Second {
		t.Fatalf("took %s", took)
	}
}

// A build may have made what its own user cannot read. That is no fault of the
// runner's, and matters only where something is looked for.
func TestWhatABuildMadeUnreadable(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root can read everything")
	}
	lock := func(t *testing.T, mode fs.FileMode, names ...string) {
		t.Helper()
		for _, name := range names {
			if err := os.Chmod(name, mode); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(name, 0755) })
		}
	}
	for name, mode := range map[string]fs.FileMode{"a file": 0, "a directory": 0, "only listed": 0444, "only entered": 0111, "the project": 0} {
		t.Run(name, func(t *testing.T) {
			c := newCollected(t, map[string]string{"out/app": "x", "out/locked": "x", "other": "y"})
			want, rest := "cannot read out/locked", true
			switch name {
			case "a file":
			case "the project":
				lock(t, mode, c.source)
				want, rest = "cannot read the project", false
			default:
				_ = os.Remove(filepath.Join(c.source, "out/locked"))
				buildTree(t, c.source, map[string]string{"out/locked/inner": "x"})
			}
			if rest {
				lock(t, mode, filepath.Join(c.source, "out/locked"))
			}
			result, exit := c.run("", "out/**")
			if message := refusedWith(t, result, exit, "ARTIFACT_INVALID"); !strings.Contains(message, want) {
				t.Fatal(message)
			}
			if rest {
				c.ok("out/app", "out/app", "other")
			}
		})
	}
	source, result := t.TempDir(), t.TempDir()
	buildTree(t, source, map[string]string{"a/TEST-1.xml": "1", "b/locked/TEST-2.xml": "2", "c/listed/TEST-3.xml": "3", "d/TEST-4.xml": "4", "e/TEST-5.xml": "5"})
	lock(t, 0, filepath.Join(source, "b/locked"), filepath.Join(source, "e/TEST-5.xml"))
	lock(t, 0444, filepath.Join(source, "c/listed"))
	steps := []map[string]any{{"step": 0, "workdir": "b/locked", "report": "*.xml"}, {"step": 1, "workdir": "", "report": "**/TEST-*.xml"}}
	out, exit := runHelper(t, pythonReports, map[string]any{"source": source, "result": result, "steps": steps, "max_bytes": 1000, "max_files": 100, "max_name": maxReportName, "max_depth": 32})
	if got := treeOf(t, result); exit != 0 || !maps.Equal(got, map[string]string{"1/a/TEST-1.xml": "1", "1/d/TEST-4.xml": "4"}) || out["files"] != float64(2) || out["left"] != float64(1) {
		t.Fatalf("%d %v %v", exit, got, out)
	}
}

// The same content has the same digest, whenever and however it was made, and
// nothing else has it.
func TestCollectorDigestIsOfTheContent(t *testing.T) {
	base := map[string]string{"bin/app": "x one", "lib/a": "two", "empty/": ""}
	digest := func(tree map[string]string, change func(root string)) string {
		t.Helper()
		c := newCollected(t, tree)
		if change != nil {
			change(c.source)
		}
		return c.ok("", "**")["digest"].(string)
	}
	first := digest(base, nil)
	if len(first) != 64 || digest(base, nil) != first {
		t.Fatal("not stable")
	}
	if digest(base, func(root string) {
		past := time.Now().Add(-time.Hour)
		_ = os.Chtimes(filepath.Join(root, "lib/a"), past, past)
		_ = os.Chmod(filepath.Join(root, "lib/a"), 0600)
	}) != first {
		t.Error("times and other permissions are part of it")
	}
	seen := map[string]string{first: "itself"}
	for name, change := range map[string]func(map[string]string){
		"content":    func(m map[string]string) { m["lib/a"] = "twO" },
		"executable": func(m map[string]string) { m["lib/a"] = "x two" },
		"name":       func(m map[string]string) { delete(m, "lib/a"); m["lib/b"] = "two" },
		"more":       func(m map[string]string) { m["lib/b"] = "" },
		"less":       func(m map[string]string) { delete(m, "lib/a") },
		"directory":  func(m map[string]string) { delete(m, "empty/"); m["empty"] = "" },
	} {
		tree := maps.Clone(base)
		change(tree)
		got := digest(tree, nil)
		if seen[got] != "" {
			t.Errorf("%s has the digest of %s", name, seen[got])
		}
		seen[got] = name
	}
}

func TestCollectorResultStartsAgain(t *testing.T) {
	c := newCollected(t, map[string]string{"bin/app": "x one", "lib/a": "two", "lib/ü": "three", "empty/inner/": ""})
	when := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	if err := os.Chtimes(filepath.Join(c.source, "lib/a"), when, when); err != nil {
		t.Fatal(err)
	}
	result := c.ok("bin/app", "**")
	before := treeOf(t, c.result)
	launch := func(work string, change map[string]any) (map[string]any, int) {
		config := map[string]any{"result": c.result, "work": work, "digest": result["digest"], "entry": "bin/app"}
		maps.Copy(config, change)
		return runHelper(t, pythonLaunch, config)
	}
	work := t.TempDir()
	for range 2 { // a start that failed later is tried again
		out, exit := launch(work, nil)
		if exit != 0 || out["files"] != float64(3) {
			t.Fatalf("%d %v", exit, out)
		}
	}
	if got := treeOf(t, work); !maps.Equal(got, map[string]string{"bin/app": "x one", "lib/a": "two", "lib/ü": "three", "empty/inner/": ""}) {
		t.Fatalf("%v", got)
	}
	// Compiled Python is only used if its source has the time it remembers.
	if info, err := os.Stat(filepath.Join(work, "lib/a")); err != nil || !info.ModTime().Equal(when) {
		t.Fatal(info.ModTime(), err)
	}
	// What a service does to its own copy does not reach the result.
	buildTree(t, work, map[string]string{"lib/a": "changed", "new": "file"})
	if after := treeOf(t, c.result); !maps.Equal(before, after) {
		t.Fatalf("%v", after)
	}
	for name, change := range map[string]map[string]any{
		"another digest": {"digest": strings.Repeat("0", 64)},
		"no such entry":  {"entry": "lib/b"},
		"a directory":    {"entry": "lib"},
	} {
		out, exit := launch(t.TempDir(), change)
		t.Log(name, refusedWith(t, out, exit, "ARTIFACT_INVALID"))
	}
	for name, damage := range map[string]func(root string){
		"changed":     func(root string) { buildTree(t, root, map[string]string{"files/lib/a": "twO"}) },
		"longer":      func(root string) { buildTree(t, root, map[string]string{"files/lib/a": "two and more"}) },
		"missing":     func(root string) { _ = os.Remove(filepath.Join(root, "files/lib/a")) },
		"not runable": func(root string) { _ = os.Chmod(filepath.Join(root, "files/bin/app"), 0644) },
		"not readable": func(root string) {
			if _ = os.Chmod(filepath.Join(root, "files/lib/a"), 0); os.Getuid() == 0 {
				_ = os.Remove(filepath.Join(root, "files/lib/a"))
			}
		},
		"a link": func(root string) {
			_ = os.Remove(filepath.Join(root, "files/lib/a"))
			_ = os.Symlink("/etc/hosts", filepath.Join(root, "files/lib/a"))
		},
		"a link to the same": func(root string) {
			_ = os.Rename(filepath.Join(root, "files/lib/a"), filepath.Join(root, "aside"))
			_ = os.Symlink("../../aside", filepath.Join(root, "files/lib/a"))
		},
		"manifest": func(root string) {
			buildTree(t, root, map[string]string{"manifest.json": `{"directories":[],"files":[]}`})
		},
	} {
		t.Run(name, func(t *testing.T) {
			stored := t.TempDir()
			if err := os.CopyFS(stored, os.DirFS(c.result)); err != nil {
				t.Fatal(err)
			}
			_ = os.Chmod(filepath.Join(stored, "files/bin/app"), 0755)
			out, exit := launch(t.TempDir(), map[string]any{"result": stored})
			if exit != 0 {
				t.Fatalf("fixture: %v", out)
			}
			damage(stored)
			out, exit = launch(t.TempDir(), map[string]any{"result": stored})
			t.Log(refusedWith(t, out, exit, "ARTIFACT_INVALID"))
		})
	}
	out, exit := launch(t.TempDir(), map[string]any{"result": t.TempDir()})
	if exit != 3 || out["exception"] != "FileNotFoundError" {
		t.Fatalf("%d %v", exit, out)
	}
}

func TestReportsAreCollectedByStep(t *testing.T) {
	outside := t.TempDir()
	buildTree(t, outside, map[string]string{"reports/TEST-secret.xml": "not yours"})
	source := t.TempDir()
	buildTree(t, source, map[string]string{
		"target/surefire-reports/TEST-a.xml": "<a/>", "target/surefire-reports/TEST-b.xml": "<b/>", "target/surefire-reports/a.txt": "no", "target/surefire-reports/sub/TEST-c.xml": "no",
		"frontend/reports/junit.xml": "<f/>", "frontend/reports/link.xml": "→ " + outside + "/reports/TEST-secret.xml", "elsewhere": "→ " + outside, "reports/junit.xml": "no",
	})
	run := func(bytes int, steps ...map[string]any) (map[string]string, map[string]any) {
		t.Helper()
		result := t.TempDir()
		out, exit := runHelper(t, pythonReports, map[string]any{"source": source, "result": result, "steps": steps, "max_bytes": bytes, "max_files": 100, "max_name": maxReportName, "max_depth": 32})
		if exit != 0 {
			t.Fatalf("%d %v", exit, out)
		}
		return treeOf(t, result), out
	}
	got, out := run(1000,
		map[string]any{"step": 0, "workdir": "frontend", "report": "reports/*.xml"},
		map[string]any{"step": 1, "workdir": "", "report": "target/surefire-reports/*.xml"},
		map[string]any{"step": 2, "workdir": "elsewhere", "report": "reports/*.xml"}, // a link
		map[string]any{"step": 3, "workdir": "nowhere", "report": "**"},
		map[string]any{"step": 4, "workdir": "./target/", "report": "**/TEST-c.xml"},
	)
	want := map[string]string{"0/reports/junit.xml": "<f/>", "1/target/surefire-reports/TEST-a.xml": "<a/>", "1/target/surefire-reports/TEST-b.xml": "<b/>", "4/surefire-reports/sub/TEST-c.xml": "no"}
	if !maps.Equal(got, want) || out["files"] != float64(4) || out["left"] != float64(0) {
		t.Fatalf("%v %v", got, out)
	}
	if got, out = run(5, map[string]any{"step": 0, "workdir": "", "report": "target/surefire-reports/*.xml"}); len(got) != 1 || out["left"] != float64(1) {
		t.Fatalf("too much: %v %v", got, out)
	}
	if got, out = run(1000, map[string]any{"step": 0, "workdir": "", "report": "nothing/*.xml"}); len(got) != 0 || out["files"] != float64(0) {
		t.Fatalf("%v %v", got, out)
	}
	// Names are part of the answer too.
	long := strings.Repeat(strings.Repeat("n", 100)+"/", 5)
	buildTree(t, source, map[string]string{"names/" + long + strings.Repeat("m", 7): "fits", "names/" + long + strings.Repeat("m", 8): "does not"})
	if got, out = run(1000, map[string]any{"step": 0, "workdir": "names", "report": "**"}); len(got) != 1 || got["0/"+long+strings.Repeat("m", 7)] != "fits" || out["left"] != float64(1) {
		t.Fatalf("%v %v", got, out)
	}
}

func TestWatcherMeasuresWhatIsReallyThere(t *testing.T) {
	root := t.TempDir()
	dirs := map[string]string{}
	for _, name := range []string{"src", "tmp", "cache"} {
		dirs[name] = filepath.Join(root, name)
		if err := os.Mkdir(dirs[name], 0755); err != nil {
			t.Fatal(err)
		}
	}
	buildTree(t, dirs["src"], map[string]string{"a": strings.Repeat("x", 300_000), "sub/b": strings.Repeat("y", 200_000), "up": "→ /"})
	if err := os.Link(filepath.Join(dirs["src"], "a"), filepath.Join(dirs["src"], "again")); err != nil {
		t.Fatal(err)
	}
	config := mustJSON(t, map[string]any{"paths": []string{dirs["src"], dirs["tmp"], dirs["cache"]}, "pause": 0.02, "max_depth": 32})
	command := exec.Command(pythonForNetworkTest(t), "-I", "-c", pythonWatch, config)
	out, err := command.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = command.Process.Kill(); _ = command.Wait() }()
	lines := bufio.NewScanner(out)
	last := 0
	next := func() watchReading {
		t.Helper()
		if !lines.Scan() {
			t.Fatal("no reading")
		}
		var r watchReading
		if err := json.Unmarshal(lines.Bytes(), &r); err != nil || len(r.Used) != 3 || r.Free <= 0 || r.Reading != last+1 {
			t.Fatalf("%s %v", lines.Bytes(), err)
		}
		last = r.Reading
		return r
	}
	// The watcher goes on measuring while the test writes, and its readings
	// wait in the pipe: the next one may be from before the files were there.
	// So read on until one has seen them all, and judge that one.
	settled := func(seen func(watchReading) bool) watchReading {
		t.Helper()
		deadline := time.Now().Add(20 * time.Second)
		for {
			r := next()
			if seen(r) || time.Now().After(deadline) {
				return r
			}
		}
	}
	first := next()
	if first.Used[0] < 500_000 || first.Used[0] > 700_000 || first.Used[1] != 0 {
		t.Fatalf("%+v", first)
	}
	buildTree(t, dirs["tmp"], map[string]string{"x": strings.Repeat("z", 400_000)})
	buildTree(t, dirs["cache"], map[string]string{"c/d/e": strings.Repeat("z", 100_000)})
	before := settled(func(r watchReading) bool { return r.Used[1] >= 400_000 && r.Used[2] >= 100_000 })
	if before.Used[1] < 400_000 || before.Used[2] < 100_000 || before.Used[0] != first.Used[0] {
		t.Fatalf("%+v", before)
	}
	// Files with nothing in them take room too.
	empty := map[string]string{}
	for i := range 200 {
		empty[fmt.Sprintf("empty/%d", i)] = ""
	}
	buildTree(t, dirs["tmp"], empty)
	if r := settled(func(r watchReading) bool { return r.Used[1] >= before.Used[1]+200*4096 }); r.Used[1] < before.Used[1]+200*4096 || r.Used[1] > before.Used[1]+250*4096 {
		t.Fatalf("%+v, before %+v", r, before)
	}
	buildTree(t, dirs["tmp"], map[string]string{strings.Repeat("d/", 40) + "x": "x"})
	for lines.Scan() {
		if strings.Contains(lines.Text(), `"deep"`) {
			return
		}
	}
	t.Fatal("ended without saying why")
}

func TestHelpersAreASCII(t *testing.T) {
	for i, program := range []string{pythonOwnVolumes, pythonCollect, pythonReports, pythonLaunch, pythonWatch} {
		if at := slices.IndexFunc([]rune(program), func(r rune) bool { return r > 126 }); at >= 0 {
			t.Errorf("program %d has another character at %d", i, at)
		}
	}
}
