// Command lint-changed runs pogo's linters and reports only what they find on
// lines changed since the branch left a base (sota/integration by default): the
// merge base of HEAD and the base, compared with the working tree, so it covers
// committed and uncommitted work alike, and untracked files whole.
//
// Go: go vet, then go vet with the extra analyzers of cmd/lint-vet, on the
// packages that hold a changed file; and gofmt on changed files. Frontend:
// vue-tsc with web/ui/tsconfig.lint.json, the project's config plus a few
// stricter checks. Older findings in the same files are counted, not reported,
// so a branch is held only to what it wrote. See docs/lint.md.
//
//	go run ./cmd/lint-changed [-base sota/integration] [-all] [-go=false] [-ui=false]
//
// Exit status: 0 clean, 1 problems on changed lines, 2 a tool failed.
package main

import (
	"bufio"
	"bytes"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// lineSet holds the changed lines of one file; whole marks a file that is new
// or untracked, every line of which counts as changed.
type lineSet struct {
	whole  bool
	ranges [][2]int // inclusive [first, last]
}

func (s *lineSet) has(line int) bool {
	if s == nil {
		return false
	}
	if s.whole {
		return true
	}
	for _, r := range s.ranges {
		if line >= r[0] && line <= r[1] {
			return true
		}
	}
	return false
}

var hunkHeader = regexp.MustCompile(`^@@ -\d+(?:,\d+)? \+(\d+)(?:,(\d+))? @@`)

// parseDiff reads `git diff -U0` output and returns the changed lines of each
// file on the new side, by repository-relative path. A deleted file has no new
// side and is left out; a file that is new in the diff counts as whole.
func parseDiff(diff []byte) map[string]*lineSet {
	out := map[string]*lineSet{}
	var current *lineSet
	newFile := false
	sc := bufio.NewScanner(bytes.NewReader(diff))
	sc.Buffer(make([]byte, 1<<20), 64<<20)
	for sc.Scan() {
		line := sc.Text()
		switch {
		case strings.HasPrefix(line, "diff --git "):
			current, newFile = nil, false
		case strings.HasPrefix(line, "new file mode"):
			newFile = true
		case strings.HasPrefix(line, "+++ "):
			path := strings.TrimPrefix(line, "+++ ")
			if path == "/dev/null" {
				current = nil
				continue
			}
			path = strings.TrimPrefix(path, "b/")
			current = &lineSet{whole: newFile}
			out[path] = current
		case current != nil && strings.HasPrefix(line, "@@"):
			m := hunkHeader.FindStringSubmatch(line)
			if m == nil {
				continue
			}
			first, _ := strconv.Atoi(m[1])
			count := 1
			if m[2] != "" {
				count, _ = strconv.Atoi(m[2])
			}
			if count > 0 {
				current.ranges = append(current.ranges, [2]int{first, first + count - 1})
			}
		}
	}
	return out
}

// finding is one diagnostic at a repository-relative path and line.
type finding struct {
	Path   string
	Line   int
	Col    int
	Source string
	Text   string
	// New marks a finding already established as this branch's own, which
	// counts wherever it is: a file gofmt would change that was formatted at
	// the merge base.
	New bool
}

func (f finding) String() string {
	return fmt.Sprintf("%s:%d:%d: [%s] %s", f.Path, f.Line, f.Col, f.Source, f.Text)
}

var (
	goDiag = regexp.MustCompile(`^(.+?\.go):(\d+):(\d+): (.*)$`)
	tsDiag = regexp.MustCompile(`^(.+?\.(?:ts|tsx|vue))\((\d+),(\d+)\): error (TS\d+): (.*)$`)
)

// parseGoDiagnostics reads go vet's output; dir is the module root relative to
// the repository, which vet's paths are relative to.
func parseGoDiagnostics(out []byte, dir, source string) []finding {
	var fs []finding
	for _, line := range strings.Split(string(out), "\n") {
		line = strings.TrimPrefix(strings.TrimSpace(line), "vet: ")
		m := goDiag.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		n, _ := strconv.Atoi(m[2])
		c, _ := strconv.Atoi(m[3])
		fs = append(fs, finding{Path: repoPath(dir, m[1]), Line: n, Col: c, Source: source, Text: m[4]})
	}
	return fs
}

// parseTSDiagnostics reads vue-tsc's output with --pretty false; dir is the
// frontend root relative to the repository.
func parseTSDiagnostics(out []byte, dir string) []finding {
	var fs []finding
	for _, line := range strings.Split(string(out), "\n") {
		m := tsDiag.FindStringSubmatch(strings.TrimSpace(line))
		if m == nil {
			continue
		}
		n, _ := strconv.Atoi(m[2])
		c, _ := strconv.Atoi(m[3])
		fs = append(fs, finding{Path: repoPath(dir, m[1]), Line: n, Col: c, Source: "ts " + m[4], Text: m[5]})
	}
	return fs
}

// repoPath turns a tool's path (relative to dir, or absolute under the
// repository) into a repository-relative one.
func repoPath(dir, p string) string {
	p = filepath.ToSlash(p)
	if filepath.IsAbs(p) {
		if root != "" {
			if rel, err := filepath.Rel(root, p); err == nil {
				return filepath.ToSlash(rel)
			}
		}
		return p
	}
	return filepath.ToSlash(filepath.Join(dir, strings.TrimPrefix(p, "./")))
}

// split keeps the findings on changed lines and counts the rest.
func split(fs []finding, changed map[string]*lineSet) (onChanged, elsewhere []finding) {
	seen := map[string]bool{}
	for _, f := range fs {
		key := f.String()
		if seen[key] {
			continue
		}
		seen[key] = true
		if f.New || changed[f.Path].has(f.Line) {
			onChanged = append(onChanged, f)
		} else {
			elsewhere = append(elsewhere, f)
		}
	}
	sort.Slice(onChanged, func(i, j int) bool { return onChanged[i].String() < onChanged[j].String() })
	return onChanged, elsewhere
}

var root string // the repository root

func main() {
	base := flag.String("base", "sota/integration", "the branch to compare with: lines changed since HEAD left it are checked")
	all := flag.Bool("all", false, "also list findings outside the changed lines (they never fail the run)")
	checkGo := flag.Bool("go", true, "check Go")
	checkUI := flag.Bool("ui", true, "check the frontend (web/ui)")
	flag.Parse()
	code, err := run(*base, *all, *checkGo, *checkUI)
	if err != nil {
		fmt.Fprintln(os.Stderr, "lint-changed:", err)
		os.Exit(2)
	}
	os.Exit(code)
}

func run(base string, all, checkGo, checkUI bool) (int, error) {
	top, err := output("", "git", "rev-parse", "--show-toplevel")
	if err != nil {
		return 0, fmt.Errorf("not in a git repository: %w", err)
	}
	root = strings.TrimSpace(string(top))
	mergeBase, err := output(root, "git", "merge-base", "HEAD", base)
	if err != nil {
		return 0, fmt.Errorf("no merge base with %s: %w", base, err)
	}
	mb := strings.TrimSpace(string(mergeBase))
	diff, err := output(root, "git", "diff", "-U0", "--no-color", "--no-ext-diff", mb, "--", "pogo")
	if err != nil {
		return 0, err
	}
	changed := parseDiff(diff)
	untracked, err := output(root, "git", "ls-files", "--others", "--exclude-standard", "--", "pogo")
	if err != nil {
		return 0, err
	}
	for _, p := range strings.Fields(string(untracked)) {
		changed[p] = &lineSet{whole: true}
	}

	var goFiles, uiFiles []string
	for p := range changed {
		switch {
		case strings.HasPrefix(p, "pogo/web/ui/src/") && (strings.HasSuffix(p, ".ts") || strings.HasSuffix(p, ".vue")):
			uiFiles = append(uiFiles, p)
		case strings.HasPrefix(p, "pogo/") && strings.HasSuffix(p, ".go") && !strings.Contains(p, "/testdata/"):
			goFiles = append(goFiles, p)
		}
	}
	sort.Strings(goFiles)
	sort.Strings(uiFiles)
	fmt.Printf("lint-changed: compared with %s (merge base %.10s): %d Go and %d frontend files changed\n", base, mb, len(goFiles), len(uiFiles))

	var findings []finding
	var notes []string
	if checkGo && len(goFiles) > 0 {
		fs, n, err := lintGo(goFiles, mb)
		if err != nil {
			return 0, err
		}
		findings = append(findings, fs...)
		notes = append(notes, n...)
	}
	if checkUI && len(uiFiles) > 0 {
		fs, err := lintUI()
		if err != nil {
			return 0, err
		}
		findings = append(findings, fs...)
	}
	onChanged, elsewhere := split(findings, changed)
	for _, f := range onChanged {
		fmt.Println(f)
	}
	for _, n := range notes {
		fmt.Println("note:", n)
	}
	if all {
		for _, f := range elsewhere {
			fmt.Println("(not on a changed line)", f)
		}
	}
	fmt.Printf("lint-changed: %d on changed lines; %d older findings in the checked packages not counted%s\n",
		len(onChanged), len(elsewhere), map[bool]string{true: "", false: " (-all lists them)"}[all])
	if len(onChanged) > 0 {
		return 1, nil
	}
	return 0, nil
}

// lintGo runs go vet and the extra analyzers on the packages of the changed
// files, and gofmt on the files. A file that gofmt would change counts when it
// was formatted at the merge base (or is new); one that already was not is a
// note, not a failure.
func lintGo(files []string, mergeBase string) ([]finding, []string, error) {
	mod := filepath.Join(root, "pogo")
	pkgs := map[string]bool{}
	var present []string
	for _, f := range files {
		if _, err := os.Stat(filepath.Join(root, f)); err != nil {
			continue
		}
		present = append(present, f)
		pkgs["./"+strings.TrimPrefix(filepath.ToSlash(filepath.Dir(f)), "pogo/")] = true
	}
	var list []string
	for p := range pkgs {
		list = append(list, strings.Replace(p, "./pogo", ".", 1))
	}
	sort.Strings(list)
	var findings []finding
	var notes []string
	if len(list) > 0 {
		vet, err := combined(mod, "go", append([]string{"vet"}, list...)...)
		fs := parseGoDiagnostics(vet, "pogo", "vet")
		if err != nil && len(fs) == 0 {
			return nil, nil, fmt.Errorf("go vet failed without diagnostics:\n%s", vet)
		}
		findings = append(findings, fs...)

		tmp, err := os.MkdirTemp("", "lint-vet-")
		if err != nil {
			return nil, nil, err
		}
		defer os.RemoveAll(tmp)
		tool := filepath.Join(tmp, "lint-vet")
		if out, err := combined(mod, "go", "build", "-o", tool, "./cmd/lint-vet"); err != nil {
			return nil, nil, fmt.Errorf("building cmd/lint-vet: %v\n%s", err, out)
		}
		extra, err := combined(mod, "go", append([]string{"vet", "-vettool=" + tool}, list...)...)
		fs = parseGoDiagnostics(extra, "pogo", "analysis")
		if err != nil && len(fs) == 0 {
			return nil, nil, fmt.Errorf("go vet -vettool failed without diagnostics:\n%s", extra)
		}
		findings = append(findings, fs...)
	}
	for _, f := range present {
		out, err := output(root, "gofmt", "-l", f)
		if err != nil {
			return nil, nil, fmt.Errorf("gofmt %s: %w", f, err)
		}
		if strings.TrimSpace(string(out)) == "" {
			continue
		}
		before, err := output(root, "git", "show", mergeBase+":"+f)
		if err == nil && !formatted(before) {
			notes = append(notes, f+" was not gofmt-formatted before this branch either; not counted")
			continue
		}
		findings = append(findings, finding{Path: f, Line: firstUnformattedLine(filepath.Join(root, f)), Col: 1, Source: "gofmt", Text: "not gofmt-formatted; run gofmt -w " + f, New: true})
	}
	return findings, notes, nil
}

// firstUnformattedLine is the first line gofmt would change, from gofmt -d's
// first hunk; 1 when it cannot tell.
func firstUnformattedLine(path string) int {
	out, _ := exec.Command("gofmt", "-d", path).Output()
	for _, line := range strings.Split(string(out), "\n") {
		if m := regexp.MustCompile(`^@@ -(\d+)`).FindStringSubmatch(line); m != nil {
			n, _ := strconv.Atoi(m[1])
			if n > 0 {
				return n
			}
		}
	}
	return 1
}

// formatted reports whether gofmt would leave src as it is.
func formatted(src []byte) bool {
	cmd := exec.Command("gofmt", "-l")
	cmd.Stdin = bytes.NewReader(src)
	out, err := cmd.Output()
	return err == nil && strings.TrimSpace(string(out)) == ""
}

// lintUI runs vue-tsc with the stricter config over the whole frontend (it
// needs the whole program to type-check) and leaves the filtering to split.
func lintUI() ([]finding, error) {
	ui := filepath.Join(root, "pogo", "web", "ui")
	bin := filepath.Join(ui, "node_modules", ".bin", "vue-tsc")
	if _, err := os.Stat(bin); err != nil {
		return nil, errors.New("web/ui/node_modules is missing; in a worktree, link the main checkout's (see scripts/trial/README.md)")
	}
	out, err := combined(ui, bin, "--noEmit", "--pretty", "false", "-p", "tsconfig.lint.json")
	fs := parseTSDiagnostics(out, "pogo/web/ui")
	if err != nil && len(fs) == 0 {
		return nil, fmt.Errorf("vue-tsc failed without diagnostics:\n%s", out)
	}
	return fs, nil
}

func output(dir, name string, args ...string) ([]byte, error) {
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return out, fmt.Errorf("%s %s: %v: %s", name, strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return out, nil
}

func combined(dir, name string, args ...string) ([]byte, error) {
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	return cmd.CombinedOutput()
}
