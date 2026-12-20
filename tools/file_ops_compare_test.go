//go:build unix

package tools

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// The comparison between the file tools by path and beneath directory
// handles: two copies of one workspace, the same calls made on each in the
// same order, and everything the model or the host gets back set side by
// side: the text, the note for an empty result, the error, the details the
// page renders, what the journal was told, and at the end the two trees.
//
// The tools' logic is one piece of code in both, so what can differ is what
// the filesystem layer answers. compareExpected lists every case where it
// does and why; a difference that is not listed fails the test, and so does
// a listed one that no longer shows.

type compareWorld struct {
	base, acct, ws, mem, skill, outside string
	// newMem is a memory directory that was there when the conversation
	// began and has been removed since, with the directories above it up to
	// the account's (a command cleaned up): writing a note makes it again.
	newMem  string
	reg     *Registry
	journal *compareJournal
}

type compareJournal struct {
	base  string
	calls []string
}

func (j *compareJournal) BeforeChange(abs string, original []byte, existed bool) {
	sum := sha256.Sum256(original)
	j.calls = append(j.calls, fmt.Sprintf("%s %x %v", strings.ReplaceAll(abs, j.base, "<BASE>"), sum[:6], existed))
}

// plantCompareWorld builds one copy of the workspace under base.
func plantCompareWorld(t *testing.T, base string, handles bool, full *bool) *compareWorld {
	t.Helper()
	w := &compareWorld{base: base, acct: filepath.Join(base, "acct"), outside: filepath.Join(base, "outside"),
		skill: filepath.Join(base, "skills", "demo")}
	w.ws, w.mem = filepath.Join(w.acct, "proj"), filepath.Join(w.acct, ".pogo", "memory")
	w.newMem = filepath.Join(w.acct, "agents", "x", ".pogo", "memory")
	write := func(path, content string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var big strings.Builder
	for i := 1; i <= 5000; i++ {
		fmt.Fprintf(&big, "line %d of the big file\n", i)
	}
	write(filepath.Join(w.ws, "a.txt"), "alpha\nbeta\ngamma\n")
	write(filepath.Join(w.ws, "empty.txt"), "")
	write(filepath.Join(w.ws, "blank.txt"), "\n\n  \n")
	write(filepath.Join(w.ws, "crlf.txt"), "one\r\ntwo\r\nthree\r\n")
	write(filepath.Join(w.ws, "bom.txt"), "\xef\xbb\xbfhello\nworld\n")
	write(filepath.Join(w.ws, "big.txt"), big.String())
	write(filepath.Join(w.ws, "bin.dat"), "PK\x03\x04\x00\x00binary\x00\x00alpha\x00")
	write(filepath.Join(w.ws, "long.txt"), strings.Repeat("wide ", 2000)+"\nalpha at the end\n")
	write(filepath.Join(w.ws, "noperm.txt"), "alpha behind a mode\n")
	write(filepath.Join(w.ws, "src", "main.go"), "package main\n\nfunc main() {}\n")
	write(filepath.Join(w.ws, "src", "util", "helper.go"), "package util\n\nfunc Helper() string { return \"alpha\" }\n")
	write(filepath.Join(w.ws, "src", "util", "data.json"), "{\"alpha\": 1}\n")
	write(filepath.Join(w.ws, "docs", "readme.md"), "# Readme\n\nalpha and beta.\n")
	write(filepath.Join(w.ws, ".git", "config"), "[core]\n\talpha = true\n")
	write(filepath.Join(w.ws, "node_modules", "pkg", "index.js"), "module.exports = 'alpha'\n")
	write(filepath.Join(w.acct, "sibling", "s.txt"), "sibling alpha\n")
	write(filepath.Join(w.mem, "note.md"), "# Note\n\nremember alpha.\n")
	write(filepath.Join(w.skill, "SKILL.md"), "---\nname: demo\n---\n\nThe demo skill mentions alpha.\n")
	write(filepath.Join(w.skill, "ref.md"), "reference\n")
	write(filepath.Join(w.outside, "secret.txt"), "secret alpha\n")
	for _, dir := range []string{filepath.Join(w.ws, "emptydir"), filepath.Join(base, "spill"), w.newMem} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chmod(filepath.Join(w.ws, "noperm.txt"), 0); err != nil {
		t.Fatal(err)
	}
	for name, target := range map[string]string{
		"rel-file":     "a.txt",
		"rel-dir":      "src",
		"abs-file":     filepath.Join(w.ws, "a.txt"),
		"abs-dir":      filepath.Join(w.ws, "src"),
		"out-file":     filepath.Join(w.outside, "secret.txt"),
		"out-dir":      w.outside,
		"dangling-in":  "newly.txt",
		"dangling-out": filepath.Join(w.outside, "nothing.txt"),
		"chain":        "rel-file",
		"up-link":      filepath.Join("..", "sibling", "s.txt"),
	} {
		if err := os.Symlink(target, filepath.Join(w.ws, name)); err != nil {
			t.Fatal(err)
		}
	}
	w.journal = &compareJournal{base: base}
	o := Options{
		Cwd:        w.ws,
		FileAccess: &FileAccess{Root: w.acct, FullAccess: func() bool { return *full }, Confine: true},
		ReadRoots:  []string{w.skill},
		WriteRoots: []string{w.mem, w.newMem},
		SpillDir:   filepath.Join(base, "spill"),
		Journal:    w.journal,
		// One name for both copies: the spill directory is named after it, and
		// a refusal lists the readable roots.
		ResultScope: "compare",
	}
	if handles {
		o.Scope = &CommandScope{Cwd: w.ws}
	}
	w.reg = New(o)
	if read, _ := w.reg.Get("read"); read.(*Read).handles != handles {
		t.Fatalf("the registry was built with handles=%v, want %v", read.(*Read).handles, handles)
	}
	if err := os.RemoveAll(filepath.Join(w.acct, "agents")); err != nil {
		t.Fatal(err)
	}
	return w
}

func (w *compareWorld) fill(s string) string {
	return strings.NewReplacer("{WS}", w.ws, "{ACCT}", w.acct, "{MEM}", w.mem, "{NEWMEM}", w.newMem, "{SKILL}", w.skill, "{OUTSIDE}", w.outside).Replace(s)
}

// run makes one call and renders everything that comes back, with this
// copy's own location taken out.
func (w *compareWorld) run(t *testing.T, tool, args string) string {
	t.Helper()
	impl, ok := w.reg.Get(tool)
	if !ok {
		t.Fatalf("no %s tool", tool)
	}
	res, err := impl.Execute(context.Background(), json.RawMessage(w.fill(args)))
	details, _ := json.Marshal(res.Details)
	errText := ""
	if err != nil {
		errText = err.Error()
	}
	out := fmt.Sprintf("text: %s\nempty: %s\nerror: %s\ndetails: %s", res.Text, res.Empty, errText, details)
	return strings.ReplaceAll(out, w.base, "<BASE>")
}

// tree renders every entry under the copy: kind, mode, and content or target.
func (w *compareWorld) tree(t *testing.T) []string {
	t.Helper()
	var out []string
	err := filepath.WalkDir(w.base, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(w.base, path)
		info, err := d.Info()
		if err != nil {
			return err
		}
		line := fmt.Sprintf("%s %v", rel, info.Mode())
		switch {
		case info.Mode()&os.ModeSymlink != 0:
			target, _ := os.Readlink(path)
			line += " -> " + strings.ReplaceAll(target, w.base, "<BASE>")
		case info.Mode().IsRegular() && info.Mode().Perm() != 0:
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			sum := sha256.Sum256(data)
			line += fmt.Sprintf(" %d %x", len(data), sum[:6])
		}
		out = append(out, line)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(out)
	return out
}

type compareCase struct{ tool, args string }

var compareCases = []compareCase{
	// read
	{"read", `{"path":"a.txt"}`},
	{"read", `{"path":"{WS}/a.txt"}`},
	{"read", `{"path":"empty.txt"}`},
	{"read", `{"path":"blank.txt"}`},
	{"read", `{"path":"big.txt"}`},
	{"read", `{"path":"big.txt","offset":4000,"limit":50}`},
	{"read", `{"path":"big.txt","offset":999999}`},
	{"read", `{"path":"long.txt"}`},
	{"read", `{"path":"bin.dat"}`},
	{"read", `{"path":"missing.txt"}`},
	{"read", `{"path":"src"}`},
	{"read", `{"path":"noperm.txt"}`},
	{"read", `{"path":"rel-file"}`},
	{"read", `{"path":"abs-file"}`},
	{"read", `{"path":"chain"}`},
	{"read", `{"path":"rel-dir/main.go"}`},
	{"read", `{"path":"abs-dir/util/helper.go"}`},
	{"read", `{"path":"rel-dir"}`},
	{"read", `{"path":"out-file"}`},
	{"read", `{"path":"out-dir/secret.txt"}`},
	{"read", `{"path":"{OUTSIDE}/secret.txt"}`},
	{"read", `{"path":"dangling-in"}`},
	{"read", `{"path":"dangling-out"}`},
	{"read", `{"path":"../sibling/s.txt"}`},
	{"read", `{"path":"up-link"}`},
	{"read", `{"path":"{SKILL}/SKILL.md"}`},
	{"read", `{"path":"{MEM}/note.md"}`},
	{"read", `{"paths":["a.txt","missing.txt","src/main.go","bin.dat","empty.txt","rel-file","out-file"]}`},
	{"read", `{"paths":["missing-1","missing-2"]}`},
	{"read", `{"path":"a.txt","paths":["b"]}`},
	{"read", `{}`},
	// ls
	{"ls", `{}`},
	{"ls", `{"path":"."}`},
	{"ls", `{"path":"src"}`},
	{"ls", `{"path":"src/util","limit":1}`},
	{"ls", `{"path":"emptydir"}`},
	{"ls", `{"path":"a.txt"}`},
	{"ls", `{"path":"missing"}`},
	{"ls", `{"path":"rel-dir"}`},
	{"ls", `{"path":"abs-dir"}`},
	{"ls", `{"path":"abs-dir/util"}`},
	{"ls", `{"path":"out-dir"}`},
	{"ls", `{"path":".."}`},
	{"ls", `{"path":"{SKILL}"}`},
	{"ls", `{"path":"{MEM}"}`},
	{"ls", `{"path":"{ACCT}/.pogo"}`},
	// find
	{"find", `{"pattern":"*.go"}`},
	{"find", `{"pattern":"*.go","path":"src"}`},
	{"find", `{"pattern":"util/*.go","path":"src"}`},
	{"find", `{"pattern":"*.txt","limit":2}`},
	{"find", `{"pattern":"*.js"}`},
	{"find", `{"pattern":"config"}`},
	{"find", `{"pattern":"["}`},
	{"find", `{"pattern":"a.txt","path":"a.txt"}`},
	{"find", `{"pattern":"*","path":"rel-file"}`},
	{"find", `{"pattern":"*.go","path":"rel-dir"}`},
	{"find", `{"pattern":"*.go","path":"abs-dir/util"}`},
	{"find", `{"pattern":"*","path":"out-dir"}`},
	{"find", `{"pattern":"*","path":"missing"}`},
	{"find", `{"pattern":"*.md","path":"{SKILL}"}`},
	{"find", `{"pattern":"*","path":"{MEM}"}`},
	{"find", `{"pattern":"*","path":"emptydir"}`},
	{"find", `{"pattern":"  "}`},
	// grep
	{"grep", `{"pattern":"alpha"}`},
	{"grep", `{"pattern":"alpha","limit":2}`},
	{"grep", `{"pattern":"func","include":"*.go"}`},
	{"grep", `{"pattern":"func","path":"src/util"}`},
	{"grep", `{"pattern":"beta","path":"a.txt"}`},
	{"grep", `{"pattern":"beta","path":"rel-file"}`},
	{"grep", `{"pattern":"func","path":"rel-dir"}`},
	{"grep", `{"pattern":"func","path":"abs-dir/util"}`},
	{"grep", `{"pattern":"line 42 "}`},
	{"grep", `{"pattern":"wide"}`},
	{"grep", `{"pattern":"("}`},
	{"grep", `{"pattern":"x","include":"["}`},
	{"grep", `{"pattern":"secret"}`},
	{"grep", `{"pattern":"secret","path":"out-dir"}`},
	{"grep", `{"pattern":"zzz-none"}`},
	{"grep", `{"pattern":"x","path":"missing"}`},
	{"grep", `{"pattern":"remember","path":"{MEM}"}`},
	{"grep", `{"pattern":"demo","path":"{SKILL}"}`},
	{"grep", `{"pattern":"alpha","path":"bin.dat"}`},
	{"grep", `{"pattern":"alpha","path":"noperm.txt"}`},
	{"grep", `{"pattern":""}`},
	// write
	{"write", `{"path":"new.txt","content":"fresh\n"}`},
	{"write", `{"path":"a.txt","content":"alpha\nBETA\ngamma\n"}`},
	{"write", `{"path":"deep/er/dir/x.txt","content":"x"}`},
	{"write", `{"path":"rel-file","content":"alpha\nBETA\ngamma\nvia the link\n"}`},
	{"write", `{"path":"abs-dir/added.go","content":"package main\n"}`},
	{"write", `{"path":"rel-dir/newdir/added.go","content":"package newdir\n"}`},
	{"write", `{"path":"dangling-in","content":"made\n"}`},
	{"write", `{"path":"dangling-out","content":"x"}`},
	{"write", `{"path":"out-file","content":"x"}`},
	{"write", `{"path":"out-dir/planted.txt","content":"x"}`},
	{"write", `{"path":"{OUTSIDE}/planted.txt","content":"x"}`},
	{"write", `{"path":"{MEM}/new-note.md","content":"a new note\n"}`},
	{"ls", `{"path":"{NEWMEM}"}`},
	{"read", `{"path":"{NEWMEM}/first.md"}`},
	{"write", `{"path":"{NEWMEM}/first.md","content":"the first note\n"}`},
	{"write", `{"path":"{NEWMEM}/sub/second.md","content":"the second note\n"}`},
	{"read", `{"path":"{NEWMEM}/first.md","offset":1}`},
	{"write", `{"path":"{SKILL}/hack.md","content":"x"}`},
	{"write", `{"path":"../sibling/w.txt","content":"x"}`},
	{"write", `{"path":"src","content":"x"}`},
	{"write", `{"path":"a.txt/under","content":"x"}`},
	{"write", `{"path":"noperm.txt","content":"x"}`},
	{"write", `{"path":"empty.txt","content":""}`},
	{"write", `{"path":"","content":"x"}`},
	// edit
	{"edit", `{"path":"a.txt","edits":[{"oldText":"BETA","newText":"beta-2"}]}`},
	{"edit", `{"path":"a.txt","edits":[{"oldText":"alpha","newText":"ALPHA"},{"oldText":"gamma","newText":"GAMMA"}]}`},
	{"edit", `{"path":"crlf.txt","oldText":"two","newText":"TWO"}`},
	{"edit", `{"path":"bom.txt","oldText":"hello","newText":"HELLO"}`},
	{"edit", `{"path":"a.txt","oldText":"nope","newText":"x"}`},
	{"edit", `{"path":"big.txt","oldText":"line","newText":"x"}`},
	{"edit", `{"path":"missing.txt","oldText":"a","newText":"b"}`},
	{"edit", `{"path":"src","oldText":"a","newText":"b"}`},
	{"edit", `{"path":"rel-dir/main.go","oldText":"package main","newText":"package main // edited"}`},
	{"edit", `{"path":"chain","oldText":"via the link","newText":"through two links"}`},
	{"edit", `{"path":"out-file","oldText":"secret","newText":"x"}`},
	{"edit", `{"path":"{MEM}/note.md","oldText":"remember","newText":"recall"}`},
	{"edit", `{"path":"{SKILL}/SKILL.md","oldText":"demo","newText":"x"}`},
	{"edit", `{"path":"noperm.txt","oldText":"a","newText":"b"}`},
	{"edit", `{"path":"a.txt","edits":[]}`},
	// after the changes
	{"read", `{"path":"a.txt"}`},
	{"ls", `{}`},
	{"grep", `{"pattern":"alpha|ALPHA"}`},
	{"find", `{"pattern":"*.go"}`},
}

// compareFullCases run with full access switched on: the whole account
// workspace, and still nothing outside it.
var compareFullCases = []compareCase{
	{"read", `{"path":"../sibling/s.txt"}`},
	{"read", `{"path":"up-link"}`},
	{"ls", `{"path":".."}`},
	{"find", `{"pattern":"*.txt","path":".."}`},
	{"grep", `{"pattern":"sibling","path":"{ACCT}"}`},
	{"write", `{"path":"../sibling/w.txt","content":"written beside\n"}`},
	{"edit", `{"path":"../sibling/s.txt","oldText":"sibling","newText":"SIBLING"}`},
	{"read", `{"path":"out-file"}`},
	{"write", `{"path":"{OUTSIDE}/planted.txt","content":"x"}`},
	{"ls", `{"path":"{ACCT}/.."}`},
}

// compareExpected are the calls whose answer differs beneath handles, with
// what differs. Keyed as the test names a case: tool, a space, the arguments.
var compareExpected = map[string]string{
	`ls {}`:           lsOutsideLink,
	`ls {"path":"."}`: lsOutsideLink,
}

const lsOutsideLink = "a link to a directory outside the working directory and its roots is listed without the directory mark: " +
	"by path ls asks what the link points at, wherever that is; beneath a handle nothing outside is looked at"

func TestFileToolsAnswerTheSameByPathAndBeneathHandles(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("running as root: the file without permissions reads, and the two copies stop matching what the cases expect")
	}
	t.Setenv(EnvFileHandles, "1")
	tmp, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	full := false
	byPath := plantCompareWorld(t, filepath.Join(tmp, "A"), false, &full)
	held := plantCompareWorld(t, filepath.Join(tmp, "B"), true, &full)
	seen := map[string]bool{}
	check := func(c compareCase) {
		t.Helper()
		key := c.tool + " " + c.args
		if full {
			key = "full: " + key
		}
		a, b := byPath.run(t, c.tool, c.args), held.run(t, c.tool, c.args)
		why, expected := compareExpected[key]
		switch {
		case a == b && expected && !seen[key]:
			t.Errorf("%s\n  is listed as differing (%s) and does not", key, why)
		case a != b && !expected:
			t.Errorf("%s\n--- by path\n%s\n--- beneath handles\n%s", key, a, b)
		case a != b:
			t.Logf("differs as listed: %s\n  %s\n--- by path\n%s\n--- beneath handles\n%s", key, why, a, b)
		}
		seen[key] = true
	}
	for _, c := range compareCases {
		check(c)
	}
	full = true
	for _, c := range compareFullCases {
		check(c)
	}
	for key := range compareExpected {
		if !seen[key] {
			t.Errorf("compareExpected lists a call that is not made: %s", key)
		}
	}
	if a, b := strings.Join(byPath.journal.calls, "\n"), strings.Join(held.journal.calls, "\n"); a != b {
		t.Errorf("the journal was told different things\n--- by path\n%s\n--- beneath handles\n%s", a, b)
	} else if len(byPath.journal.calls) == 0 {
		t.Error("the journal was told nothing")
	}
	treeA, treeB := byPath.tree(t), held.tree(t)
	if a, b := strings.Join(treeA, "\n"), strings.Join(treeB, "\n"); a != b {
		t.Errorf("the two workspaces ended up different\n--- by path\n%s\n--- beneath handles\n%s", a, b)
	}
	// Nothing either set of tools did reached the directory outside.
	for _, w := range []*compareWorld{byPath, held} {
		entries, _ := os.ReadDir(w.outside)
		if len(entries) != 1 || entries[0].Name() != "secret.txt" {
			t.Errorf("%s: the directory outside changed: %v", filepath.Base(w.base), entries)
		}
		if data, _ := os.ReadFile(filepath.Join(w.outside, "secret.txt")); string(data) != "secret alpha\n" {
			t.Errorf("%s: the file outside changed: %q", filepath.Base(w.base), data)
		}
	}
}
