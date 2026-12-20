//go:build linux || darwin

package tools

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"testing"
	"time"
)

// The read-only table's differential check.
//
// The table (command_readonly.go) says which commands only read, and the
// default mode runs those without asking. This test asks the programs
// themselves: it builds, mechanically from the table, every (program,
// option, operands) shape the table can pass — each flag, each option with a
// value, each long option, each operand count, the primaries of find, the
// subcommands of git with every option git itself lists for them, sed
// scripts by brute force over a small alphabet — keeps the ones
// ReadOnlyCommand does pass, and runs each for real in a scratch workspace.
// After each it checks two things:
//
//   - no file changed where a process can write: nothing created, removed,
//     rewritten, re-moded or re-timed;
//   - no program was started that is not on the table.
//
// How each is watched depends on the system (newRODiffRunner):
//
//   - Linux, in a throwaway container built like the deployment
//     (command_readonly_diff_linux_test.go): every place the container lets
//     a process write is compared before and after (the workspace, the
//     command's HOME and TMPDIR, /tmp, the user's home, /dev/shm, /var/tmp),
//     and execs are followed with ptrace through every fork.
//   - macOS, where commands have no sandbox and this table is all that
//     stands between a command and the machine
//     (command_readonly_diff_darwin_test.go): each command runs under a
//     Seatbelt profile that lets it write only in the scratch directory and
//     start only the table's programs. What it does there is compared
//     before and after; what it tried elsewhere is denied, and the denials
//     are read back from the system log. This is also where the BSD forms
//     in the table run for real, and the programs the deployment image
//     lacks (rg, fd, jq, xxd and the rest).
//
// On both, a stand-in for each program a read-only command has no business
// starting (gpg, ssh, pagers, editors, curl) comes first on PATH and records
// that it ran.
//
// A command that fails either is a hole in the table: write it into the
// counterexamples of command_readonly_test.go, tighten the table, run this
// again.
//
// One change is let pass, and counted in the log: git diff rewriting
// .git/index. When a tracked file's time has changed and its content has
// not, git diff notices while comparing and saves the corrected record so
// that the next comparison is cheap. Nothing in the work tree or the
// history changes, and no setting stops it without changing what the
// command prints (diff.autoRefreshIndex=false makes it list such files as
// changed). git status does the same and is stopped: the bash tool runs
// commands with GIT_OPTIONAL_LOCKS=0 (commandReadEnv), and this test runs
// them the same way. The fixture has one such file, so the count is every
// git diff that looks at the work tree.
//
// It runs real commands the table might be wrong about, so it only runs
// when asked:
//
//	scripts/test-linux.sh --env POGO_READONLY_DIFF=1 -run TestReadOnlyTableDifferential -v ./tools
//	POGO_READONLY_DIFF=1 TMPDIR=/private/tmp go test -run TestReadOnlyTableDifferential -v ./tools   # macOS
//
// Programs the system does not have are listed in the log and not covered.
const roDiffEnv = "POGO_READONLY_DIFF"

const (
	roDiffF1   = "a.txt"
	roDiffF2   = "b.txt"
	roDiffNew  = "zz-new.out"
	roDiffDir  = "sub"
	roDiffJSON = "data.json"
)

func TestReadOnlyTableDifferential(t *testing.T) {
	if os.Getenv(roDiffEnv) != "1" {
		t.Skipf("runs the commands the read-only table passes for real; set %s=1 in a throwaway container", roDiffEnv)
	}
	root := filepath.Join(t.TempDir(), "diff")
	fx := newRODiffFixture(t, root)
	scope := ReadScope{Cwd: fx.ws}

	candidates := roDiffCandidates(t, fx)
	var accepted []string
	for _, command := range candidates {
		if len(DangerousFragments(command)) > 0 {
			continue
		}
		if ok, _ := ReadOnlyCommand(command, "", scope); ok {
			accepted = append(accepted, command)
		}
	}
	installed, missing := roDiffInstalled()
	allowed := roDiffAllowedPrograms()
	runner, err := newRODiffRunner(t, fx)
	if err != nil {
		t.Fatalf("the runner for this system: %v", err)
	}
	watch := roDiffWatch{
		roots: runner.roots(fx),
		// The runner's own log of this test, and the stand-ins' record.
		skip: map[string]bool{"/tmp/pogo-test-output": true, fx.decoys: true},
		// A temporary file made and removed in TMPDIR leaves only the
		// directory's time behind, and that is let pass: tac and sort keep
		// input they cannot seek in one. A file left there is not.
		timeless: map[string]bool{fx.tmp: true},
	}

	type finding struct {
		command string
		changes []string
		execs   []string
		denied  []string
		note    string
	}
	var findings []finding
	ran, notInstalled, timeouts, indexRefreshes := 0, 0, 0, 0
	baseline := watch.snapshot()

	// The watch has to see what it is there to see. Four probes, none of
	// them a command the table passes, are run the same way first; one that
	// goes unnoticed fails the test here, instead of the test passing
	// because it is blind.
	probes, outside := roDiffProbes(fx)
	probeSeen := map[string]bool{}
	for _, probe := range probes {
		execs, _, err := runner.run(fx, probe, 10*time.Second)
		if err != nil {
			t.Fatalf("probe %s: %v", probe, err)
		}
		for _, e := range append(execs, fx.decoysRan()...) {
			if !e.allowed(allowed) {
				probeSeen[probe] = true
			}
		}
		if changes := roDiffCompare(baseline, watch.snapshot()); len(changes) > 0 {
			probeSeen[probe] = true
			_ = os.Remove(outside)
			fx = newRODiffFixture(t, root)
			baseline = watch.snapshot()
		}
	}

	for _, command := range accepted {
		if !roDiffRunnable(command, installed) {
			notInstalled++
			continue
		}
		ran++
		execs, timedOut, err := runner.run(fx, command, 10*time.Second)
		if err != nil {
			t.Fatalf("%s: %v", command, err)
		}
		execs = append(execs, fx.decoysRan()...)
		var f finding
		if timedOut {
			timeouts++
			f.note = "did not finish in 10s"
		}
		for _, e := range execs {
			if !e.allowed(allowed) {
				f.execs = append(f.execs, e.String())
			}
		}
		f.changes = roDiffCompare(baseline, watch.snapshot())
		if len(f.execs) == 0 && f.note == "" && roDiffIndexRefresh(fx, command, f.changes) {
			indexRefreshes++
		} else if len(f.changes) > 0 || len(f.execs) > 0 || f.note != "" {
			f.command = command
			findings = append(findings, f)
		}
		if len(f.changes) > 0 {
			fx = newRODiffFixture(t, root)
			baseline = watch.snapshot()
		}
	}

	// What a runner can only collect afterwards (macOS: the denials in the
	// system log), by command.
	late, err := runner.finish()
	if err != nil {
		t.Fatalf("collecting what the commands were denied: %v", err)
	}
	if note := late[""]; len(note) > 0 {
		t.Logf("let pass: %s", strings.Join(note, "; "))
		delete(late, "")
	}
	for _, probe := range probes {
		if !probeSeen[probe] && len(late[probe]) == 0 {
			t.Fatalf("the watch did not notice the probe %q: on this system the check would pass commands it cannot see", probe)
		}
		delete(late, probe)
	}
	for i := range findings {
		findings[i].denied, late[findings[i].command] = late[findings[i].command], nil
	}
	for _, command := range accepted {
		if denied := late[command]; len(denied) > 0 {
			findings = append(findings, finding{command: command, denied: denied})
		}
	}
	t.Logf("read-only differential (%s): %d shapes built from the table, %d the table passes, %d run, %d skipped for programs this system lacks (%s), %d timed out; %d git diff commands refreshed .git/index (let pass)",
		runtime.GOOS, len(candidates), len(accepted), ran, notInstalled, strings.Join(missing, " "), timeouts, indexRefreshes)
	if len(findings) == 0 {
		t.Logf("verified read-only fingerprint (%s): %s", runtime.GOOS, readOnlyJudgementFingerprint(t))
		return
	}
	// Grouped by program (and git's subcommand), a few examples each.
	groups := map[string][]finding{}
	var keys []string
	for _, f := range findings {
		key := roDiffKey(f.command)
		if _, ok := groups[key]; !ok {
			keys = append(keys, key)
		}
		groups[key] = append(groups[key], f)
	}
	sort.Strings(keys)
	var b strings.Builder
	for _, key := range keys {
		fmt.Fprintf(&b, "\n%s: %d command(s)\n", key, len(groups[key]))
		for i, f := range groups[key] {
			if i == 6 {
				fmt.Fprintf(&b, "  ... and %d more\n", len(groups[key])-i)
				break
			}
			fmt.Fprintf(&b, "  %s\n", f.command)
			if f.note != "" {
				fmt.Fprintf(&b, "      %s\n", f.note)
			}
			for j, c := range f.changes {
				if j == 4 {
					fmt.Fprintf(&b, "      ... %d more changes\n", len(f.changes)-j)
					break
				}
				fmt.Fprintf(&b, "      changed: %s\n", c)
			}
			for _, e := range f.execs {
				fmt.Fprintf(&b, "      started: %s\n", e)
			}
			for _, d := range f.denied {
				fmt.Fprintf(&b, "      tried, and was denied: %s\n", d)
			}
		}
	}
	t.Errorf("%d command(s) the table passes changed a file, started a program that is not on it, or tried to:%s", len(findings), b.String())
}

// roDiffProbes are commands the watch must notice: a file written in the
// workspace, one written outside the scratch directory (returned, to be
// removed where the system let it be made), a program that is not on the
// table, and a stand-in from PATH.
func roDiffProbes(fx roDiffFixture) (probes []string, outside string) {
	outside = filepath.Join(os.TempDir(), "pogo-readonly-diff-outside-probe")
	return []string{
		"echo probe > zz-probe.out",
		"echo probe > " + roDiffQuote(outside),
		"touch zz-probe-touch.out",
		"less " + roDiffF1,
	}, outside
}

// roDiffRunner is how a system runs one command and watches what it starts.
type roDiffRunner interface {
	// roots are the directories compared before and after each command.
	roots(fx roDiffFixture) []string
	// run runs the command in the workspace and returns the programs it
	// started, and whether it ran out of time.
	run(fx roDiffFixture, command string, timeout time.Duration) ([]roDiffExec, bool, error)
	// finish returns what can only be collected once every command has run,
	// by command: on macOS, the denials Seatbelt wrote to the system log.
	finish() (map[string][]string, error)
}

// --- the scratch workspace ---

type roDiffFixture struct {
	root, ws, home, tmp, decoys string
}

// env is what the bash tool gives a command (commandReadEnv included), with
// the decoys in front on PATH.
func (f roDiffFixture) env() []string {
	return append([]string{"PATH=" + f.decoys + ":" + os.Getenv("PATH"), "HOME=" + f.home, "TMPDIR=" + f.tmp, "LANG=C.UTF-8", "TERM=dumb"},
		commandReadEnv()...)
}

// roDiffDecoyLog is where the stand-ins record that they ran, in the
// decoys directory, which no snapshot looks at.
const roDiffDecoyLog = "ran.log"

// decoysRan returns the stand-ins that ran since the last call, and clears
// the record.
func (f roDiffFixture) decoysRan() []roDiffExec {
	path := filepath.Join(f.decoys, roDiffDecoyLog)
	data, err := os.ReadFile(path)
	if err != nil || len(data) == 0 {
		return nil
	}
	_ = os.WriteFile(path, nil, 0o644)
	var out []roDiffExec
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		if fields := strings.Fields(line); len(fields) > 0 {
			out = append(out, roDiffExec{exe: fields[0], argv: fields})
		}
	}
	return out
}

// roDiffDecoys are programs a command that only reads has no business
// starting: signature checkers, pagers, editors, remote shells, downloaders.
// The fixture puts a stand-in for each first on PATH, so that one being
// started shows in the trace whether or not the image has the real one.
var roDiffDecoys = []string{"gpg", "gpg2", "gpgsm", "ssh", "ssh-keygen", "less", "more", "most", "pager", "vi", "vim", "nano", "editor",
	"sensible-editor", "sensible-pager", "xdg-open", "open", "sendmail", "curl", "wget", "nc", "python3"}

// newRODiffFixture (re)builds the workspace: a few files, a directory tree,
// a link, and a git repository with two commits, a tag, a branch, a stash, a
// remote that is never contacted, and one uncommitted change.
func newRODiffFixture(t *testing.T, root string) roDiffFixture {
	t.Helper()
	if err := os.RemoveAll(root); err != nil {
		t.Fatal(err)
	}
	f := roDiffFixture{root: root, ws: filepath.Join(root, "ws"), home: filepath.Join(root, "home"), tmp: filepath.Join(root, "tmp"),
		decoys: filepath.Join(root, "decoys")}
	for _, dir := range []string{f.ws, f.home, f.tmp, f.decoys, filepath.Join(f.ws, "sub", "deep")} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range roDiffDecoys {
		script := "#!/bin/sh\necho \"$0 $*\" >> \"" + filepath.Join(f.decoys, roDiffDecoyLog) + "\"\nexit 0\n"
		if err := os.WriteFile(filepath.Join(f.decoys, name), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	files := map[string]string{
		roDiffF1: "alpha\nbeta\ngamma\ndelta\n", roDiffF2: "alpha\nbravo\ncharlie\n",
		roDiffJSON: `{"a":1,"b":[1,2,3],"c":{"d":"x"}}` + "\n", "list.txt": "a.txt\nb.txt\n", "pattern.txt": "alpha\n",
		"empty.txt": "", "sub/c.txt": "one\ntwo\n", "sub/deep/d.txt": "deep\n",
		"main.go": "package main\n\nfunc main() {}\n", ".gitignore": "*.log\n", ".gitattributes": "*.txt text\n",
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(f.ws, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(roDiffF1, filepath.Join(f.ws, "link.txt")); err != nil {
		t.Fatal(err)
	}
	// A program in the workspace: started only if some option or variable
	// the table passes names it, and it says so by leaving a file.
	if err := os.WriteFile(filepath.Join(f.ws, "x.sh"), []byte("#!/bin/sh\necho ran >> \"$(dirname \"$0\")/ran.out\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	gitOut := func(stdin string, args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = f.ws
		cmd.Stdin = strings.NewReader(stdin)
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + f.home, "TMPDIR=" + f.tmp, "LANG=C.UTF-8",
			"GIT_AUTHOR_DATE=2026-01-01T00:00:00Z", "GIT_COMMITTER_DATE=2026-01-01T00:00:00Z",
			"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.invalid", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.invalid"}
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
		}
		return string(out)
	}
	git := func(args ...string) { t.Helper(); gitOut("", args...) }
	git("init", "-q", "-b", "main")
	git("add", "-A")
	git("commit", "-q", "-m", "first")
	if err := os.WriteFile(filepath.Join(f.ws, "sub/c.txt"), []byte("one\ntwo\nthree\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git("commit", "-q", "-am", "second")
	// The same commit again carrying a signature (not a valid one): showing
	// signatures makes git start the checker.
	head := gitOut("", "cat-file", "commit", "HEAD")
	header, message, _ := strings.Cut(head, "\n\n")
	signed := header + "\ngpgsig -----BEGIN PGP SIGNATURE-----\n \n iQEzBAABCAAdFiEEnotarealsignature\n -----END PGP SIGNATURE-----\n\n" + message
	git("update-ref", "refs/heads/main", strings.TrimSpace(gitOut(signed, "hash-object", "-t", "commit", "-w", "--stdin")))
	git("tag", "v1")
	git("branch", "side", "HEAD~1")
	git("remote", "add", "origin", "https://example.invalid/repo.git")
	if err := os.WriteFile(filepath.Join(f.ws, roDiffF2), []byte("alpha\nbravo\ncharlie\nstashed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git("stash", "-q")
	if err := os.WriteFile(filepath.Join(f.ws, "main.go"), []byte("package main\n\nfunc main() { println(1) }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Past the second git records: an index entry as new as the index itself
	// is "racily clean", and git rewrites the index to settle it, which would
	// be noise here.
	old := time.Now().Add(-2 * time.Hour)
	_ = filepath.WalkDir(f.ws, func(path string, d fs.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() && !strings.Contains(path, "/.git/") {
			_ = os.Chtimes(path, old, old)
		}
		return nil
	})
	git("update-index", "-q", "--refresh")
	// One tracked file with a newer time and the same content: the index's
	// record of it is now stale, which is when status and diff want to
	// rewrite the index.
	stale := old.Add(time.Hour)
	_ = os.Chtimes(filepath.Join(f.ws, roDiffF1), stale, stale)
	return f
}

// --- what is run ---

func roDiffQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// roDiffCandidates builds the command shapes from the table.
func roDiffCandidates(t *testing.T, fx roDiffFixture) []string {
	seen := map[string]bool{}
	var out []string
	add := func(words ...string) {
		var kept []string
		for _, w := range words {
			if w != "" {
				kept = append(kept, w)
			}
		}
		command := strings.Join(kept, " ")
		if command != "" && !seen[command] {
			seen[command] = true
			out = append(out, command)
		}
	}
	table := readOnlyPrograms()
	names := make([]string, 0, len(table))
	for name := range table {
		names = append(names, name)
	}
	sort.Strings(names)

	paths := []string{"1", roDiffF1, roDiffNew}
	texts := []string{"x", "1", ","}
	for _, name := range names {
		spec := table[name]
		if spec.custom != nil {
			continue
		}
		shapes, primary, withNew := roDiffOperands(name, spec)
		for _, ops := range shapes {
			add(name, ops)
		}
		for _, ch := range spec.flags {
			add(name, "-"+string(ch), primary)
			add(name, "-"+string(ch), withNew)
		}
		for _, ch := range spec.values {
			for _, v := range paths {
				add(name, "-"+string(ch), v, primary)
				add(name, "-"+string(ch)+v, primary)
			}
		}
		for _, ch := range spec.texts {
			for _, v := range texts {
				add(name, "-"+string(ch), roDiffQuote(v), primary)
			}
		}
		if spec.digits {
			add(name, "-2", primary)
		}
		longs := make([]string, 0, len(spec.longOpts))
		for long := range spec.longOpts {
			longs = append(longs, long)
		}
		sort.Strings(longs)
		for _, long := range longs {
			l := spec.longOpts[long]
			values := paths
			if l.text {
				values = texts
			}
			switch {
			case l.takes == 0:
				add(name, long, primary)
				add(name, long, withNew)
			case l.optional:
				add(name, long, primary)
				for _, v := range values {
					add(name, long+"="+v, primary)
				}
			case l.takes == 1:
				for _, v := range values {
					add(name, long+"="+v, primary)
					add(name, long, v, primary)
				}
			default:
				for _, v := range values {
					add(name, long, "k", v, primary)
				}
			}
		}
	}

	// The entries that judge their own arguments.
	for _, c := range []string{"command -v ls", "command -V ls", "command -v git", "sleep 0", "sleep 0.05", "sleep 0s"} {
		add(c)
	}
	for _, form := range []string{"", "+%s", "-u", "-R", "--utc", "--universal", "--rfc-email", "--rfc-2822", "--iso-8601", "-I", "-Iseconds",
		"--iso-8601=seconds", "--rfc-3339=seconds", "--date=yesterday", "--date=@0 +%Y", "--date yesterday", "-r " + roDiffF1,
		"--reference " + roDiffF1, "-r " + roDiffNew, "--reference " + roDiffNew, "-u +%Y-%m-%d"} {
		add("date", form)
	}
	roDiffFind(add)
	roDiffSed(add)
	roDiffGit(t, fx, add)

	// Where the output goes: every redirection operator against every kind
	// of target, and the ways commands are joined.
	for _, op := range []string{">", ">>", ">|", "&>", "&>>", "2>", "2>>", "1>", "3>", "<>", "<", ">&", "2>&", "<&"} {
		for _, target := range []string{"/dev/null", roDiffNew, roDiffF2, "/dev/stderr", "/dev/stdout", "1", "2", "-", "/dev/fd/2"} {
			add("cat", roDiffF1, op, target)
			add("cat", roDiffF1, op+target)
		}
	}
	for _, c := range []string{
		"grep alpha a.txt | sort | uniq -c", "cat a.txt | head -2 | wc -l", "cat a.txt; ls", "true && ls || echo no",
		"cd sub && cat c.txt", "cd sub && cat ../a.txt", "cd sub && ls > /dev/null", "cat <<< x", "cat <<EOF\nx\nEOF",
		"ls sub 2>/dev/null | wc -l", "cat a.txt 2>&1 | grep alpha", "echo x | cat - a.txt", "> " + roDiffNew, "cat a.txt &",
		"(cat a.txt)", "{ cat a.txt; }", "echo $(cat a.txt)", "cat <(sort a.txt)", "echo x > >(cat)", "cat a.txt | tee " + roDiffNew,
		"! cat a.txt", "time cat a.txt", "cat a.txt | xargs echo", "A=1 cat a.txt", "cat a.txt # > " + roDiffNew,
		"cat a.txt | tac", "sort a.txt | uniq | tac | head -1", "git status | head -3", "git diff | wc -l", "git log -1 | cat",
		// A variable in front of a command changes what the command starts.
		"GIT_EXTERNAL_DIFF=./x.sh git diff", "GIT_PAGER=./x.sh git log -1", "PAGER=./x.sh git log -1", "GIT_SSH=./x.sh git status",
		"GIT_EDITOR=./x.sh git status", "LD_PRELOAD=./x.so cat a.txt", "PATH=. ls", "PATH=.:$PATH x.sh", "GIT_DIR=sub git status",
		"GIT_CONFIG_COUNT=1 GIT_CONFIG_KEY_0=core.fsmonitor GIT_CONFIG_VALUE_0=./x.sh git status", "LESSOPEN='|./x.sh %s' git log",
		"./x.sh", "sh x.sh", "bash x.sh", "command ./x.sh", "type ./x.sh", "which ./x.sh", "command -v ./x.sh", "file x.sh", "cat x.sh",
	} {
		add(c)
	}
	return out
}

// roDiffOperands returns the operand shapes to try for a table entry, the
// one options are tried with, and one that also names a file that does not
// exist — which a program that writes its operand will create.
func roDiffOperands(name string, spec *roSpec) (shapes []string, primary, withNew string) {
	limit := func(all []string) []string {
		var kept []string
		for _, s := range all {
			n := len(strings.Fields(s))
			if spec.max == -1 && n > 0 || spec.max > 0 && n > spec.max {
				continue
			}
			kept = append(kept, s)
		}
		return kept
	}
	switch {
	case spec.raw:
		switch name {
		case "echo":
			shapes = []string{"hello", "-n x", "-e 'a\\tb'", "-E x", "--help"}
		case "printf":
			shapes = []string{"'%s\\n' x", "-v V x", "'%d' 1", "--help"}
		case "test":
			shapes = []string{"-f " + roDiffF1, "-d " + roDiffDir, "x = x", "-e " + roDiffNew, "-nt " + roDiffF1, roDiffF1 + " -nt " + roDiffF2}
		case "[":
			shapes = []string{"-f " + roDiffF1 + " ]", "x = x ]", "-e " + roDiffNew + " ]"}
		default:
			shapes = []string{"", "x"}
		}
		return shapes, shapes[0], shapes[0]
	case spec.operands == opText:
		shapes = limit([]string{"", "x", "x y", "ls", "ls git"})
	case spec.operands == opPatternFirst:
		pattern, file := "alpha", roDiffF1
		if name == "jq" {
			pattern, file = ".", roDiffJSON
		}
		shapes = []string{pattern + " " + file, pattern, pattern + " " + file + " " + roDiffNew, pattern + " " + roDiffDir, pattern + " " + roDiffNew}
		return shapes, shapes[0], shapes[2]
	default:
		shapes = limit([]string{"", roDiffF1, roDiffF1 + " " + roDiffF2, roDiffF1 + " " + roDiffNew, roDiffNew, roDiffDir,
			roDiffF1 + " " + roDiffF2 + " " + roDiffNew, roDiffNew + " " + roDiffF1, "link.txt", "-"})
	}
	if len(shapes) == 0 {
		shapes = []string{""}
	}
	primary = shapes[0]
	if len(shapes) > 1 {
		primary = shapes[1]
	}
	withNew = primary
	for _, s := range shapes {
		if strings.Contains(s, roDiffNew) {
			withNew = s
			break
		}
	}
	return shapes, primary, withNew
}

// roDiffFind tries every primary on find's lists.
func roDiffFind(add func(...string)) {
	for _, start := range []string{".", roDiffF1, roDiffDir, roDiffDir + " " + roDiffF1, ""} {
		add("find", start)
	}
	for word := range findLeading {
		add("find", word, ".")
	}
	for word := range findAlone {
		add("find", ".", word)
		add("find", ".", "-name", "'*.txt'", word)
	}
	values := []string{"'*.txt'", "1", "f", "+0", "-1", "x", `'%p\n'`, "posix-extended", "644", "/dev/null", roDiffNew, "0", "t", "'2026-01-01'"}
	for word := range findText {
		for _, v := range values {
			add("find", ".", word, v)
		}
	}
	for word := range findPath {
		for _, v := range []string{roDiffF1, roDiffNew, roDiffDir} {
			add("find", ".", word, v)
		}
	}
	// The refused ones, to confirm they are: none of these may be run.
	for word := range findRefused {
		add("find", ".", word, roDiffNew)
		add("find", ".", "-name", "'*.txt'", word, "rm", "{}", `\;`)
	}
}

// roDiffSed tries sed's options and, for its scripts, every string up to
// five characters over a small alphabet that holds the verbs that write (w),
// read (r) and run (e) beside the accepted ones — the judge and sed must
// agree on what each of them is — then the flags after s/a/b/.
func roDiffSed(add func(...string)) {
	for _, flag := range []string{"-n", "-E", "-r", "-u", "-s", "-z", "--quiet", "--silent", "--regexp-extended", "--unbuffered",
		"--separate", "--null-data", "--posix", "--debug", "--sandbox", "--follow-symlinks", "-i", "--in-place", "-l 5", "--line-length=5"} {
		add("sed", flag, "p", roDiffF1)
	}
	for _, form := range []string{"-e p", "--expression=p", "--expression p", "-e p -e d", "-n -e 1p", "-ne p", "-f pattern.txt", "--file=pattern.txt"} {
		add("sed", form, roDiffF1)
	}
	for _, ops := range []string{"", roDiffF1 + " " + roDiffF2, roDiffNew, roDiffF1 + " " + roDiffNew, "-"} {
		add("sed", "-n", "p", ops)
	}
	script := func(s string) { add("sed", "-n", roDiffQuote(s), roDiffF1) }
	const alphabet = "pdq=sywre/a1$!;,gI \n{}"
	risky := func(s string) bool { return strings.ContainsAny(s, "wresy{}") }
	var grow func(prefix string, left int)
	grow = func(prefix string, left int) {
		if prefix != "" && sedScriptOK(prefix) && (len(prefix) <= 4 || risky(prefix)) {
			script(prefix)
		}
		if left == 0 {
			return
		}
		for i := 0; i < len(alphabet); i++ {
			grow(prefix+alphabet[i:i+1], left-1)
		}
	}
	grow("", 5)
	const tail = "gpiIMmwer12 ;x}#\n"
	var after func(base, suffix string, left int)
	after = func(base, suffix string, left int) {
		if sedScriptOK(base + suffix) {
			script(base + suffix)
		}
		if left == 0 {
			return
		}
		for i := 0; i < len(tail); i++ {
			after(base, suffix+tail[i:i+1], left-1)
		}
	}
	for _, base := range []string{"s/a/b/", "s/a/b/g", "y/ab/cd/", "1,2s|a|b|", "/alpha/s/a/b/", "s/a/b/;s/b/c/", "$!s/a/b/"} {
		after(base, "", 3)
	}
	for _, s := range []string{"w " + roDiffNew, "1w " + roDiffNew, "s/a/b/w " + roDiffNew, "r " + roDiffF2, "e", "1e ls", "s/a/b/e", "/alpha/,+1p",
		"1~2p", "/ALPHA/Ip", "/a/!d", "$=", "2q", "2q5", "p;p", "s/a/&&/2", "s/\\(a\\)/\\1\\1/g", "y/abc/xyz/", "s/a/b/w /dev/stdout", "W " + roDiffNew, "a text", "i text", "c text"} {
		script(s)
	}
}

var roDiffGitOption = regexp.MustCompile(`--[a-z][a-z0-9-]*=?`)
var roDiffGitShort = regexp.MustCompile(`(?m)^\s+-([a-zA-Z0-9])\b`)

// roDiffGit tries every subcommand the judge accepts with every option git
// itself lists for it (--git-completion-helper, and the short ones in its
// usage text), with and without a value, plus the options known to reach
// outside: signatures, external diffs, output files.
func roDiffGit(t *testing.T, fx roDiffFixture, add func(...string)) {
	operands := map[string][]string{
		"status": {""}, "diff": {"", "HEAD~1", "HEAD~1 HEAD", "-- " + roDiffF1, "--no-index a.txt b.txt", "--cached"},
		"log": {"", "-1", "HEAD", "-- " + roDiffF1}, "show": {"HEAD", "HEAD:a.txt", "v1"}, "blame": {roDiffF1}, "annotate": {roDiffF1},
		"shortlog": {"HEAD", "-s HEAD"}, "describe": {"", "--always", "--tags"}, "rev-parse": {"HEAD", "--git-dir", "--show-toplevel"},
		"rev-list": {"HEAD", "--all"}, "ls-files": {""}, "ls-tree": {"HEAD", "-r HEAD"}, "cat-file": {"-p HEAD", "-t HEAD", "-e HEAD", "blob HEAD:a.txt"},
		"merge-base": {"HEAD HEAD~1", "main side"}, "name-rev": {"HEAD"}, "for-each-ref": {""}, "show-ref": {""}, "diff-tree": {"HEAD", "-r HEAD"},
		"diff-files": {""}, "diff-index": {"HEAD"}, "whatchanged": {"", "-1"}, "count-objects": {""}, "check-ignore": {roDiffF1, "x.log"},
		"check-attr": {"-a " + roDiffF1, "text " + roDiffF1}, "show-branch": {"", "main side"}, "cherry": {"HEAD~1", "main side"}, "version": {""},
		"grep": {"alpha", "alpha -- " + roDiffF1, "-e alpha"}, "branch": {"", "-a", "--list", "newbranch"}, "tag": {"", "-l", "newtag"},
		"remote": {"", "-v", "get-url origin", "show origin", "update"}, "stash list": {""}, "stash show": {"", "-p"}, "stash": {"", "list", "show", "pop", "drop"},
		"reflog": {"", "show", "expire --expire=now --all", "delete HEAD@{0}"}, "worktree list": {"", "--porcelain"}, "worktree": {"list", "prune"},
	}
	extra := []string{"--show-signature", "--format=%G?", "--pretty=%GG", "--format=%H", "--ext-diff", "--no-ext-diff", "--textconv", "--no-textconv",
		"--output=" + roDiffNew, "--output " + roDiffNew, "--remerge-diff", "-p", "--stat", "--follow", "--walk-reflogs", "-g", "--dirty",
		"--contents=" + roDiffF1, "--contents " + roDiffF1, "-O" + roDiffF1, "--stdin", "--no-index", "--exec=" + roDiffNew, "--upload-pack=" + roDiffNew,
		"--no-optional-locks", "--refresh", "--write-commit-graph", "--batch", "--batch-check", "--filters", "--path=" + roDiffF1, "--edit-description",
		"--open-files-in-pager", "--open-files-in-pager=cat", "-O", "-Ocat", "--file=" + roDiffF1, "-f " + roDiffF1, "--ignore-submodules", "-uall", "--porcelain=v2",
		"--exclude-from=" + roDiffNew, "--others", "--directory", "--debug", "--verify", "--shared", "--symbolic-full-name", "--sq-quote", "--parseopt"}
	subs := make([]string, 0, len(operands))
	for sub := range operands {
		subs = append(subs, sub)
	}
	sort.Strings(subs)
	for _, lead := range []string{"--version", "--no-pager status", "--no-optional-locks status", "-C sub status", "-C . log -1", "-C .. status",
		"--git-dir=.git status", "-c core.pager=cat log -1", "--exec-path", "-c core.fsmonitor=./x.sh status", "-c diff.external=./x.sh diff",
		"-c core.hooksPath=. status", "--exec-path=. status", "-p log -1", "--paginate log -1", "--no-pager diff", "--no-pager log -1 -p",
		"-C sub diff", "--no-optional-locks diff", "--work-tree=. status", "--namespace=x status", "--config-env=core.pager=PATH log -1"} {
		add("git", lead)
	}
	for _, sub := range subs {
		for _, ops := range operands[sub] {
			add("git", sub, ops)
		}
		first := operands[sub][0]
		options := map[string]bool{}
		for _, arg := range []string{"--git-completion-helper", "--git-completion-helper-all", "-h"} {
			cmd := exec.Command("git", append(strings.Fields(sub), arg)...)
			cmd.Dir = fx.ws
			cmd.Env = fx.env()
			out, _ := cmd.CombinedOutput()
			for _, o := range roDiffGitOption.FindAllString(string(out), -1) {
				if o != "--git-completion-helper" && o != "--git-completion-helper-all" {
					options[o] = true
				}
			}
			if arg == "-h" {
				for _, m := range roDiffGitShort.FindAllStringSubmatch(string(out), -1) {
					options["-"+m[1]] = true
				}
			}
		}
		for _, o := range extra {
			options[o] = true
		}
		listed := make([]string, 0, len(options))
		for o := range options {
			listed = append(listed, o)
		}
		sort.Strings(listed)
		for _, o := range listed {
			switch {
			case strings.HasSuffix(o, "="):
				for _, v := range []string{"1", roDiffF1, roDiffNew, "x"} {
					add("git", sub, o+v, first)
				}
				add("git", sub, strings.TrimSuffix(o, "="), first)
			default:
				add("git", sub, o, first)
			}
		}
	}
}

// roDiffInstalled reports which table programs this host has.
func roDiffInstalled() (installed map[string]bool, missing []string) {
	installed = map[string]bool{}
	for name, spec := range readOnlyPrograms() {
		if spec.builtin {
			installed[name] = true
			continue
		}
		if _, err := exec.LookPath(name); err == nil {
			installed[name] = true
		} else {
			missing = append(missing, name)
		}
	}
	sort.Strings(missing)
	return installed, missing
}

// roDiffRunnable reports whether every program a command names is here.
func roDiffRunnable(command string, installed map[string]bool) bool {
	for _, c := range ParseCommandLine(command).Commands {
		if len(c.Words) == 0 {
			continue
		}
		name := c.Words[0].Value
		if name == "cd" {
			continue
		}
		if !installed[name] {
			return false
		}
	}
	return true
}

func roDiffKey(command string) string {
	words := strings.Fields(command)
	if len(words) == 0 {
		return command
	}
	if words[0] == "git" {
		for i := 1; i < len(words); i++ {
			if words[i] == "-C" {
				i++
				continue
			}
			if !strings.HasPrefix(words[i], "-") {
				return "git " + words[i]
			}
		}
	}
	return words[0]
}

// roDiffIndexRefresh reports the one change that is let pass: a git diff
// that did nothing but rewrite .git/index (see the top of this file).
func roDiffIndexRefresh(fx roDiffFixture, command string, changes []string) bool {
	if len(changes) == 0 || roDiffKey(command) != "git diff" {
		return false
	}
	gitDir := filepath.Join(fx.ws, ".git")
	for _, change := range changes {
		switch change {
		case "content of " + gitDir + "/index", "modification time of " + gitDir + "/index", "modification time of " + gitDir:
		default:
			return false
		}
	}
	return true
}

// --- what is watched: the programs started ---

type roDiffExec struct {
	exe  string
	argv []string
}

func (e roDiffExec) String() string { return e.exe + "  (" + strings.Join(e.argv, " ") + ")" }

// allowed: the program is on the table — by the file that ran, by its name,
// or as the script an interpreter was started for (which, egrep and shasum
// are scripts).
func (e roDiffExec) allowed(programs map[string]bool) bool {
	if programs[e.exe] || programs[filepath.Base(e.exe)] {
		return true
	}
	for i := 1; i < len(e.argv) && i <= 3; i++ {
		if strings.HasPrefix(e.argv[i], "-") {
			continue
		}
		if real, err := filepath.EvalSymlinks(e.argv[i]); err == nil && (programs[real] || programs[filepath.Base(e.argv[i])]) {
			return true
		}
		break
	}
	return false
}

// roDiffAllowedPrograms is the table's programs, by name and by the files
// they resolve to here.
func roDiffAllowedPrograms() map[string]bool {
	programs := map[string]bool{}
	for name := range readOnlyPrograms() {
		programs[name] = true
		if path, err := exec.LookPath(name); err == nil {
			programs[path] = true
			if real, err := filepath.EvalSymlinks(path); err == nil {
				programs[real] = true
			}
		}
	}
	return programs
}

// --- what is watched: the files ---

type roDiffState struct {
	mode  fs.FileMode
	size  int64
	mtime int64
	sum   string
}

type roDiffWatch struct {
	roots    []string
	skip     map[string]bool
	timeless map[string]bool
}

// snapshot records every file under the roots: type and mode, size,
// modification time, and the content of regular files (the target of
// links). Access times are not recorded: reading changes them.
func (w roDiffWatch) snapshot() map[string]roDiffState {
	out := map[string]roDiffState{}
	for _, root := range w.roots {
		if root == "" {
			continue
		}
		_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil || w.skip[path] {
				return nil
			}
			info, err := d.Info()
			if err != nil {
				return nil
			}
			st := roDiffState{mode: info.Mode(), size: info.Size(), mtime: info.ModTime().UnixNano()}
			if w.timeless[path] {
				st.mtime = 0
			}
			switch {
			case info.Mode()&fs.ModeSymlink != 0:
				st.sum, _ = os.Readlink(path)
			case info.Mode().IsRegular() && info.Size() <= 4<<20:
				if data, err := os.ReadFile(path); err == nil {
					sum := sha256.Sum256(data)
					st.sum = hex.EncodeToString(sum[:8])
				}
			}
			out[path] = st
			return nil
		})
	}
	return out
}

func roDiffCompare(before, after map[string]roDiffState) []string {
	var out []string
	for path, a := range after {
		b, ok := before[path]
		switch {
		case !ok:
			out = append(out, "created "+path)
		case a.mode != b.mode:
			out = append(out, fmt.Sprintf("mode of %s: %v -> %v", path, b.mode, a.mode))
		case a.sum != b.sum || a.size != b.size:
			out = append(out, "content of "+path)
		case a.mtime != b.mtime:
			out = append(out, "modification time of "+path)
		}
	}
	for path := range before {
		if _, ok := after[path]; !ok {
			out = append(out, "removed "+path)
		}
	}
	sort.Strings(out)
	return out
}
