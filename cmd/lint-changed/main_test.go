package main

import (
	"strings"
	"testing"
)

// The changed lines come from git diff -U0: the new side of each hunk, a
// count of 0 being a pure deletion and an absent count being 1; a new file is
// whole and a deleted one absent.
func TestParseDiffTakesTheNewSideOfEachHunk(t *testing.T) {
	diff := strings.Join([]string{
		"diff --git a/pogo/web/a.go b/pogo/web/a.go",
		"index 1111111..2222222 100644",
		"--- a/pogo/web/a.go",
		"+++ b/pogo/web/a.go",
		"@@ -10,2 +10,3 @@ func f() {",
		"+x",
		"@@ -40 +42 @@",
		"+y",
		"@@ -50,4 +55,0 @@",
		"diff --git a/pogo/web/new.go b/pogo/web/new.go",
		"new file mode 100644",
		"--- /dev/null",
		"+++ b/pogo/web/new.go",
		"@@ -0,0 +1,5 @@",
		"diff --git a/pogo/web/gone.go b/pogo/web/gone.go",
		"deleted file mode 100644",
		"--- a/pogo/web/gone.go",
		"+++ /dev/null",
		"@@ -1,3 +0,0 @@",
	}, "\n")
	got := parseDiff([]byte(diff))
	a := got["pogo/web/a.go"]
	for line, want := range map[int]bool{9: false, 10: true, 12: true, 13: false, 42: true, 43: false, 55: false} {
		if a.has(line) != want {
			t.Errorf("a.go line %d changed = %v, want %v", line, a.has(line), want)
		}
	}
	if !got["pogo/web/new.go"].whole || !got["pogo/web/new.go"].has(400) {
		t.Error("a new file should count as changed throughout")
	}
	if _, ok := got["pogo/web/gone.go"]; ok {
		t.Error("a deleted file has no lines to check")
	}
}

func TestDiagnosticsAreReadAsRepositoryPaths(t *testing.T) {
	root = "/repo"
	vet := []byte("# github.com/yosukeno/pogo/web\nweb/a.go:12:3: unreachable code\n./tools/b.go:7:1: result of fmt.Sprintf call not used\nvet: web/c.go:3:9: something\nnot a diagnostic\n")
	fs := parseGoDiagnostics(vet, "pogo", "vet")
	want := []string{"pogo/web/a.go:12:3: [vet] unreachable code", "pogo/tools/b.go:7:1: [vet] result of fmt.Sprintf call not used", "pogo/web/c.go:3:9: [vet] something"}
	if len(fs) != len(want) {
		t.Fatalf("parsed %d go diagnostics, want %d: %v", len(fs), len(want), fs)
	}
	for i, f := range fs {
		if f.String() != want[i] {
			t.Errorf("go diagnostic %d = %q, want %q", i, f.String(), want[i])
		}
	}
	ts := []byte("src/agent/x.ts(3,49): error TS7030: Not all code paths return a value.\nsrc/views/Y.vue(10,2): error TS7027: Unreachable code detected.\n  continuation line\n")
	tf := parseTSDiagnostics(ts, "pogo/web/ui")
	if len(tf) != 2 || tf[0].String() != "pogo/web/ui/src/agent/x.ts:3:49: [ts TS7030] Not all code paths return a value." || tf[1].Path != "pogo/web/ui/src/views/Y.vue" || tf[1].Line != 10 {
		t.Fatalf("frontend diagnostics read wrong: %v", tf)
	}
	if got := repoPath("pogo", "/repo/pogo/web/z.go"); got != "pogo/web/z.go" {
		t.Errorf("absolute path under the repository became %q", got)
	}
}

// Only findings on changed lines count; the rest are counted apart, and the
// same finding reported twice (go vet and the extra analyzers overlap on
// nothing today, but a later analyzer might) counts once.
func TestOnlyFindingsOnChangedLinesCount(t *testing.T) {
	changed := map[string]*lineSet{
		"pogo/web/a.go":   {ranges: [][2]int{{10, 12}}},
		"pogo/web/new.go": {whole: true},
	}
	fs := []finding{
		{Path: "pogo/web/a.go", Line: 11, Source: "vet", Text: "on a changed line"},
		{Path: "pogo/web/a.go", Line: 11, Source: "vet", Text: "on a changed line"},
		{Path: "pogo/web/a.go", Line: 30, Source: "vet", Text: "older"},
		{Path: "pogo/web/new.go", Line: 400, Source: "analysis", Text: "in a new file"},
		{Path: "pogo/web/other.go", Line: 1, Source: "vet", Text: "in an unchanged file"},
		{Path: "pogo/web/a.go", Line: 90, Source: "gofmt", Text: "this branch unformatted the file", New: true},
	}
	on, off := split(fs, changed)
	if len(on) != 3 || len(off) != 2 {
		t.Fatalf("on changed lines %v, elsewhere %v", on, off)
	}
}
