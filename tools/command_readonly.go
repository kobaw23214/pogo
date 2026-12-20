package tools

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
)

// The read-only table: which commands the default approval mode runs without a
// confirmation card.
//
// It exists to cut interruptions — `ls`, `git status`, `grep -rn` are most of
// what a card is raised for and none of what a person wants to be asked about.
// It is not a security measure and nothing should describe it as one: a static
// reading of a command cannot say what the command will do, only what it is
// written to do. What a command can reach is the sandbox's business.
//
// So the table is built to fail towards asking. A line passes only when all of
// this holds:
//
//   - it is a plain chain (command_parse.go): no substitution, no redirection
//     to a file, no variable, no glob, no control flow, no assignment;
//   - every command in it is a bare program name found in the table, and the
//     file that name resolves to on PATH is outside everything the session's
//     own file tools can write;
//   - every option is one the table lists for that program — an option it has
//     not heard of is a no;
//   - every other word, option values included, stays inside the directories
//     the session's `read` tool may already open, after symbolic links are
//     followed. The words a table entry marks as text (a pattern, a delimiter)
//     are the only exception.
//
// The last rule is what keeps the exemption from widening what the Agent can
// see: a command that runs unasked reaches no file `read` would have refused.
// Anything in doubt is "not read-only", and the cost of that answer is the
// card the user would have seen anyway.

// ReadScope is where a session's read-only file tools may look.
type ReadScope struct {
	// Cwd is the session's working directory.
	Cwd string
	// Roots are the other readable directories, canonical.
	Roots []string
}

// ReadScopeOf is the boundary of a registry's read tool, taken at the moment
// of asking: full access widens it the same way it widens the tool.
func ReadScopeOf(t Tool) (ReadScope, bool) {
	r, ok := t.(*Read)
	if !ok || r == nil || !filepath.IsAbs(r.Cwd) {
		return ReadScope{}, false
	}
	roots, err := fileAccessRoots(r.Cwd, r.Roots, r.FileAccess)
	if err != nil {
		return ReadScope{}, false
	}
	return ReadScope{Cwd: r.Cwd, Roots: roots}, true
}

// ReadOnlyCommand reports whether a bash call only reads, and only inside
// scope. workdir is the call's own workdir argument. The second result says
// why not, for the audit trail and for measuring what the table misses; it is
// "kind:detail" and not meant for people.
func ReadOnlyCommand(command, workdir string, scope ReadScope) (bool, string) {
	if !filepath.IsAbs(scope.Cwd) {
		return false, "scope"
	}
	line := ParseCommandLine(command)
	if !line.PlainChain() {
		if len(line.Reasons) > 0 {
			return false, "unsplit:" + string(line.Reasons[0].Kind)
		}
		return false, "empty"
	}
	// The workdir is resolved the way Bash.workdir does: by text first, then
	// wherever that leads.
	e, ok := scopeEval(workdir, scope)
	if !ok {
		return false, "path:workdir"
	}
	// moved: a cd has run. orBefore: the and-or list the current command is
	// in has an || before it, so a cd here may be skipped while what follows
	// it still runs.
	moved, orBefore := false, false
	for _, c := range line.Commands {
		if len(c.Words) == 0 {
			continue // only harmless redirections, or the line would not be plain
		}
		if moved && c.Next != "&&" && c.Next != "|" && c.Next != "|&" && c.Next != "" {
			// After a cd, "a; b" and "a || b" run b whether or not the cd
			// worked, so where b runs is no longer known.
			return false, "rule:cd"
		}
		args := make([]string, 0, len(c.Words)-1)
		for _, w := range c.Words[1:] {
			args = append(args, w.Value)
		}
		name := c.Words[0].Value
		if name == "cd" {
			if orBefore || !e.changeDir(c, args) {
				return false, "rule:cd"
			}
			moved = true
		} else if ok, why := e.command(name, args); !ok {
			return false, why
		}
		switch c.Next {
		case "||":
			orBefore = true
		case ";", "\n":
			orBefore = false
		}
	}
	return true, ""
}

// ProgramOutside reports that a bare program name, run from workdir (relative
// to the scope's directory, or empty), resolves to a file outside everything
// the scope covers — so the session's own file tools cannot have put it there.
// A name with a slash in it is a file, not a program, and is never outside.
func ProgramOutside(name, workdir string, scope ReadScope) bool {
	e, ok := scopeEval(workdir, scope)
	if !ok || name == "" || strings.ContainsRune(name, filepath.Separator) {
		return false
	}
	return e.programOutside(name)
}

// WorkdirInside reports that a bash workdir argument (empty for the session's
// own directory) stays inside the scope.
func WorkdirInside(workdir string, scope ReadScope) bool {
	_, ok := scopeEval(workdir, scope)
	return ok
}

func scopeEval(workdir string, scope ReadScope) (*roEval, bool) {
	if !filepath.IsAbs(scope.Cwd) {
		return nil, false
	}
	e := &roEval{cwd: canonical(filepath.Clean(scope.Cwd)), roots: scope.Roots}
	e.dir = e.cwd
	if w := strings.TrimSpace(workdir); w != "" {
		if !filepath.IsAbs(w) {
			w = filepath.Join(scope.Cwd, w)
		}
		e.dir = canonical(filepath.Clean(w))
		if !e.within(e.dir) {
			return nil, false
		}
	}
	return e, true
}

// roEval carries what one line's judgement needs.
type roEval struct {
	cwd   string
	roots []string
	// dir is where the command being judged runs: the session's directory,
	// the call's workdir, or wherever a cd in the line has led.
	dir string
}

func (e *roEval) within(path string) bool {
	if within(path, e.cwd) {
		return true
	}
	for _, root := range e.roots {
		if within(path, root) {
			return true
		}
	}
	return false
}

// physical is where the kernel ends up for a path a program is handed: each
// component in turn, links followed as they are met, ".." taken from the
// directory actually reached. filepath.Clean cannot answer this — it removes
// "link/.." as text, and the two disagree exactly when the link points out of
// the workspace.
func physical(dir, path string) string {
	cur := dir
	if filepath.IsAbs(path) {
		cur = string(filepath.Separator)
	}
	for _, part := range strings.Split(path, string(filepath.Separator)) {
		switch part {
		case "", ".":
			continue
		case "..":
			cur = filepath.Dir(cur)
			continue
		}
		next := filepath.Join(cur, part)
		if real, err := filepath.EvalSymlinks(next); err == nil {
			cur = real
		} else {
			// Not there (or a dangling link): the program will fail on it, and
			// what is left of the path cannot cross a link that does not exist.
			cur = next
		}
	}
	return cur
}

// inside reports whether a word, read as a path, stays in the scope.
func (e *roEval) inside(word string) bool {
	if word == "" || word == "-" {
		return true
	}
	return e.within(physical(e.dir, word))
}

// changeDir follows a cd. It is accepted only where its effect is certain:
// joined to what follows by &&, not in a pipeline (where it runs in a subshell
// and moves nothing), one plain target with no link on the way — bash moves by
// the text of the path and programs open files by the real one, and the two
// are the same place only then.
//
// CDPATH would send a relative cd somewhere this cannot see, and a target
// with ".." is taken by bash from the logical directory, which differs from
// the physical one exactly when a link was crossed; both are refused.
func (e *roEval) changeDir(c *SimpleCommand, args []string) bool {
	if c.Piped || c.Next != "&&" || len(args) != 1 || os.Getenv("CDPATH") != "" {
		return false
	}
	target := args[0]
	if target == "" || strings.HasPrefix(target, "-") {
		return false
	}
	for _, part := range strings.Split(target, string(filepath.Separator)) {
		if part == ".." {
			return false
		}
	}
	if !filepath.IsAbs(target) {
		target = filepath.Join(e.dir, target)
	}
	target = filepath.Clean(target)
	real, err := filepath.EvalSymlinks(target)
	if err != nil || real != target || !e.within(target) {
		return false
	}
	e.dir = target
	return true
}

func (e *roEval) command(name string, args []string) (bool, string) {
	// A bare name only. "./ls" and "/tmp/ls" are files, and which file is the
	// whole question.
	if name == "" || strings.ContainsRune(name, filepath.Separator) {
		return false, "program:" + name
	}
	spec, ok := readOnlyPrograms()[name]
	if !ok {
		return false, "program:" + name
	}
	if !spec.builtin && !e.programOutside(name) {
		return false, "binary:" + name
	}
	if spec.custom != nil {
		if !spec.custom(e, args) {
			return false, "rule:" + name
		}
		return true, ""
	}
	call, why := spec.walk(e, args)
	if why != "" {
		return false, why + ":" + name
	}
	if spec.max < 0 && len(call.operands) > 0 || spec.max > 0 && len(call.operands) > spec.max {
		return false, "operands:" + name
	}
	paths := call.operands
	switch spec.operands {
	case opText:
		paths = nil
	case opPatternFirst:
		if !call.patternGiven && len(paths) > 0 {
			call.pattern, paths = paths[0], paths[1:]
		}
	}
	for _, p := range paths {
		if !e.inside(p) {
			return false, "path:" + name
		}
	}
	if spec.check != nil && !spec.check(e, call) {
		return false, "rule:" + name
	}
	return true, ""
}

// commandLookPath finds the file a bare program name runs, the way bash will:
// the first executable of that name along PATH. A variable so tests can stand
// in a PATH of their own.
var commandLookPath = func(name, dir string) string {
	for _, entry := range filepath.SplitList(os.Getenv("PATH")) {
		if entry == "" {
			entry = "."
		}
		if !filepath.IsAbs(entry) {
			entry = filepath.Join(dir, entry)
		}
		candidate := filepath.Join(entry, name)
		if info, err := os.Stat(candidate); err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0o111 != 0 {
			return candidate
		}
	}
	return ""
}

// programOutside reports that the file a name resolves to is not somewhere the
// session can write. `write` and `edit` are not reviewed in the default mode;
// if the Agent could replace the `rg` this table is about to wave through, the
// table would be a way to run anything. A name that resolves to nothing is
// fine: it will fail to start.
func (e *roEval) programOutside(name string) bool {
	found := commandLookPath(name, e.dir)
	if found == "" {
		return true
	}
	return !e.within(canonical(found))
}

type roOperands int

const (
	opPaths        roOperands = iota // every operand is a file or directory
	opText                           // no operand is opened
	opPatternFirst                   // the first is a pattern, the rest are files
)

// roSpec is one entry of the table.
type roSpec struct {
	// flags are the single-letter options that take no value.
	flags string
	// values are the single-letter options that take one. The value is
	// checked as a path, like every word not marked as text.
	values string
	// texts are the single-letter options whose value is text — a pattern, a
	// delimiter — and is not checked. Keep this list short and exact: a path
	// mistaken for one of these values is a path nobody looked at.
	texts string
	// long lists the long options, space separated. "--name" takes no value;
	// "--name=" takes one, attached or as the next word; "--name=?" may have
	// one attached; "--name==" takes two words. A trailing "~" marks the
	// value as text.
	long string
	// digits accepts -N (head -20).
	digits bool
	// operands says what the words that are not options are.
	operands roOperands
	// max is the most operands accepted: 0 for any number, -1 for none.
	max int
	// builtin marks what the shell runs itself; nothing is looked up on PATH.
	builtin bool
	// raw switches option parsing off: every word after the name is an
	// operand.
	raw bool
	// pattern lists the options after which the first operand is no longer a
	// pattern (grep -e, rg --files).
	pattern []string
	// check is one more condition on the call.
	check func(e *roEval, call *roCall) bool
	// custom judges the arguments by itself (find, git, sed).
	custom func(e *roEval, args []string) bool

	longOpts map[string]roLong
}

type roLong struct {
	takes    int // words of value: 0, 1 or 2
	optional bool
	text     bool
}

type roCall struct {
	seen         map[string]bool
	operands     []string
	pattern      string
	patternGiven bool
}

func (s *roSpec) compile() {
	s.longOpts = map[string]roLong{}
	for _, item := range strings.Fields(s.long) {
		var l roLong
		if strings.HasSuffix(item, "~") {
			l.text = true
			item = strings.TrimSuffix(item, "~")
		}
		if strings.HasSuffix(item, "?") {
			l.optional = true
			item = strings.TrimSuffix(item, "?")
		}
		for strings.HasSuffix(item, "=") {
			l.takes++
			item = strings.TrimSuffix(item, "=")
		}
		s.longOpts[item] = l
	}
}

// walk sorts a command's words into options and operands, refusing anything
// the entry does not list. The empty reason means it passed.
func (s *roSpec) walk(e *roEval, args []string) (*roCall, string) {
	call := &roCall{seen: map[string]bool{}}
	if s.raw {
		call.operands = args
		return call, ""
	}
	mark := func(opt string) {
		call.seen[opt] = true
		for _, p := range s.pattern {
			if p == opt {
				call.patternGiven = true
			}
		}
	}
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--":
			call.operands = append(call.operands, args[i+1:]...)
			return call, ""
		case a == "-" || !strings.HasPrefix(a, "-"):
			call.operands = append(call.operands, a)
		case strings.HasPrefix(a, "--"):
			name, value, attached := strings.Cut(a, "=")
			l, ok := s.longOpts[name]
			if !ok {
				return nil, "option"
			}
			mark(name)
			switch {
			case l.takes == 0 || l.optional:
				if attached && l.takes == 0 {
					return nil, "option"
				}
				if attached && !l.text && !e.inside(value) {
					return nil, "path"
				}
			case attached:
				if l.takes != 1 {
					return nil, "option"
				}
				if !l.text && !e.inside(value) {
					return nil, "path"
				}
			default:
				for n := 0; n < l.takes; n++ {
					i++
					if i >= len(args) {
						return nil, "option"
					}
					if !l.text && !e.inside(args[i]) {
						return nil, "path"
					}
				}
			}
		default:
			if s.digits && isDigits(a[1:]) {
				continue
			}
			// A cluster: -la, -n5, -n 5.
			for j := 1; j < len(a); j++ {
				ch := a[j]
				opt := "-" + string(ch)
				switch {
				case strings.IndexByte(s.flags, ch) >= 0:
					mark(opt)
				case strings.IndexByte(s.values, ch) >= 0 || strings.IndexByte(s.texts, ch) >= 0:
					mark(opt)
					value := a[j+1:]
					if value == "" {
						i++
						if i >= len(args) {
							return nil, "option"
						}
						value = args[i]
					}
					if strings.IndexByte(s.texts, ch) < 0 && !e.inside(value) {
						return nil, "path"
					}
					j = len(a)
				default:
					return nil, "option"
				}
			}
		}
	}
	return call, ""
}

var (
	roTableOnce sync.Once
	roTable     map[string]*roSpec
)

func readOnlyPrograms() map[string]*roSpec {
	roTableOnce.Do(func() {
		roTable = readOnlyTable()
		for _, s := range roTable {
			s.compile()
		}
	})
	return roTable
}

// ReadOnlyProgramNames lists the table's programs, for documentation and
// tests.
func ReadOnlyProgramNames() []string {
	var names []string
	for name := range readOnlyPrograms() {
		names = append(names, name)
	}
	return names
}

// readOnlyTable is the table. Options that write, run another program, follow
// links out of a directory tree, or never return are left out of an entry, and
// an option left out is an option refused — which is why the notable absences
// are named in comments rather than in a deny list.
//
// Why an entry is here at all is the same for every one without a comment of
// its own: the program, with the options listed, prints what it reads (its
// operands, standard input, the system's state) to standard output and does
// nothing else. That claim is checked against the programs themselves, not
// taken on trust: TestReadOnlyTableDifferential runs every shape this table
// passes, in the deployment's image and on macOS, and fails on any file it
// changes and any program it starts. TestReadOnlyTableRefusesWhatItDoesNotList
// holds each entry to refusing what it does not list.
func readOnlyTable() map[string]*roSpec {
	hash := func() *roSpec {
		// -c checks the files named inside a list, wherever they are.
		return &roSpec{flags: "btz", long: "--binary --text --zero --tag"}
	}
	grep := func() *roSpec {
		// -R, -S and -O follow links met while descending.
		return &roSpec{
			flags: "EFGPiyvwxclLnbHhoqsrIaUzTZ", values: "mABCdDf", texts: "e", digits: true,
			long: "--extended-regexp --fixed-strings --basic-regexp --perl-regexp --ignore-case --no-ignore-case " +
				"--invert-match --word-regexp --line-regexp --count --color=? --colour=? --files-with-matches " +
				"--files-without-match --max-count= --only-matching --quiet --silent --no-messages --byte-offset " +
				"--with-filename --no-filename --label=~ --line-number --initial-tab --null --text --binary-files= " +
				"--after-context= --before-context= --context= --directories= --devices= --recursive --include=~ " +
				"--exclude=~ --exclude-dir=~ --exclude-from= --regexp=~ --file= --null-data --line-buffered --binary",
			operands: opPatternFirst, pattern: []string{"-e", "-f", "--regexp", "--file"},
		}
	}
	return map[string]*roSpec{
		// The shell's own.
		"echo":    {builtin: true, raw: true, operands: opText},
		"printf":  {builtin: true, raw: true, operands: opText},
		"true":    {builtin: true, raw: true, operands: opText},
		"false":   {builtin: true, raw: true, operands: opText},
		":":       {builtin: true, raw: true, operands: opText},
		"pwd":     {builtin: true, flags: "LP", max: -1},
		"test":    {builtin: true, raw: true},
		"[":       {builtin: true, raw: true},
		"type":    {builtin: true, flags: "afptP", operands: opText},
		"command": {builtin: true, custom: roCommandBuiltin},
		"which":   {flags: "as", operands: opText},

		// What machine this is. No env and no printenv: without the sandbox
		// the command inherits the server's environment.
		"uname":    {flags: "asnrvmpio", long: "--all --kernel-name --nodename --kernel-release --kernel-version --machine --processor --hardware-platform --operating-system", max: -1},
		"hostname": {flags: "s", long: "--short", max: -1}, // an operand sets the name; -f and -i ask the resolver
		"whoami":   {max: -1},
		"id":       {flags: "ugGnrz", long: "--user --group --groups --name --real --zero", operands: opText},
		"groups":   {operands: opText},
		"uptime":   {flags: "ps", long: "--pretty --since", max: -1},
		"nproc":    {long: "--all --ignore=", max: -1},
		"arch":     {max: -1},
		"date":     {custom: roDate},
		"sleep":    {custom: roSleep},

		// Reading files.
		"cat":  {flags: "AbeEnstTuv", long: "--show-all --number-nonblank --show-ends --number --squeeze-blank --show-tabs --show-nonprinting"},
		"head": {flags: "qvz", values: "nc", digits: true, long: "--lines= --bytes= --quiet --silent --verbose --zero-terminated"},
		// -f and -F never return.
		"tail":    {flags: "qvzr", values: "ncb", digits: true, long: "--lines= --bytes= --quiet --silent --verbose --zero-terminated"},
		"wc":      {flags: "clmwL", long: "--bytes --chars --lines --words --max-line-length"},
		"nl":      {flags: "p", values: "bdfhilnsvw", long: "--body-numbering= --number-format= --number-width= --no-renumber --starting-line-number= --line-increment= --number-separator=~"},
		"tac":     {flags: "br", texts: "s", long: "--before --regex --separator=~"},
		"rev":     {},
		"strings": {flags: "afow", values: "nte", digits: true, long: "--all --print-file-name --bytes= --radix= --encoding="},
		"od":      {flags: "bcdfilosxv", values: "AjNtwS", long: "--address-radix= --skip-bytes= --read-bytes= --format= --width=? --output-duplicates --strings=? --endian="},
		// -r turns a dump back into a file, and a second operand is where
		// the output goes.
		"xxd":     {flags: "abCeEipu", values: "cglos", max: 1},
		"hexdump": {flags: "bcCdovx", values: "nsef"},
		// -C compiles a magic file next to its source; -m loads one; -p puts
		// the access time back afterwards, which rewrites the file's times.
		"file": {flags: "bikhNnr0I", long: "--brief --mime --mime-type --mime-encoding --keep-going --no-dereference --no-pad --raw --print0 --extension"},
		"stat": {flags: "fltnqrsxF", values: "c", long: "--format= --printf= --terse --file-system"},

		// Filters. They read their operands or standard input and write
		// standard output.
		"cut": {flags: "nsz", values: "bcf", texts: "d", long: "--bytes= --characters= --fields= --delimiter=~ --output-delimiter=~ --complement --only-delimited --zero-terminated"},
		"tr":  {flags: "cCdstu", long: "--complement --delete --squeeze-repeats --truncate-set1", operands: opText},
		// -o writes a file, -T picks where temporary ones go, and
		// --compress-program runs one.
		"sort": {flags: "bdfghiMnRrVcCmsuz", values: "kS", texts: "t",
			long: "--ignore-leading-blanks --dictionary-order --ignore-case --general-numeric-sort --human-numeric-sort " +
				"--ignore-nonprinting --month-sort --numeric-sort --random-sort --reverse --version-sort --check=? --merge " +
				"--stable --unique --zero-terminated --key= --field-separator=~ --buffer-size= --parallel= --sort="},
		// A second operand is the output file.
		"uniq":   {flags: "cdDiuz", values: "fsw", long: "--count --repeated --all-repeated=? --group=? --ignore-case --unique --zero-terminated --skip-fields= --skip-chars= --check-chars=", max: 1},
		"comm":   {flags: "123iz", long: "--check-order --nocheck-order --total --zero-terminated --output-delimiter=~"},
		"paste":  {flags: "sz", texts: "d", long: "--serial --zero-terminated --delimiters=~"},
		"join":   {flags: "iz", values: "12aejov", texts: "t", long: "--ignore-case --check-order --nocheck-order --header --zero-terminated"},
		"column": {flags: "txn", values: "c", texts: "so", long: "--table --fillrows --separator=~ --output-separator=~"},
		"fold":   {flags: "bs", values: "w", digits: true, long: "--bytes --spaces --width="},
		"expand": {flags: "i", values: "t", long: "--initial --tabs="},
		"cmp":    {flags: "blsz", values: "in", long: "--print-bytes --verbose --quiet --silent --ignore-initial= --bytes="},
		// -r descends, and diff opens whatever a link in either tree points
		// at; -l pipes through pr. Given a directory even without -r, it
		// compares the files inside — so no operand may be one.
		"diff": {flags: "abBcdeEfinNpqstTuwyZ", values: "CUWLFIx", digits: true,
			long: "--brief --report-identical-files --unified=? --context=? --ignore-case --ignore-space-change " +
				"--ignore-all-space --ignore-blank-lines --ignore-tab-expansion --ignore-trailing-space --strip-trailing-cr " +
				"--text --minimal --side-by-side --suppress-common-lines --width= --label= --color=? --no-color " +
				"--ignore-matching-lines= --show-c-function --show-function-line= --expand-tabs --initial-tab --new-file " +
				"--unidirectional-new-file --left-column --normal --ed --rcs --no-dereference --speed-large-files " +
				"--tabsize= --suppress-blank-empty",
			check: roNoDirectoryOperand},
		"md5sum": hash(), "sha1sum": hash(), "sha224sum": hash(), "sha256sum": hash(), "sha384sum": hash(), "sha512sum": hash(), "b2sum": hash(),
		"shasum": {flags: "bt01pU", values: "a", long: "--algorithm= --binary --text --tag --portable --UNIVERSAL"},
		"md5":    {flags: "qrnp", texts: "s"},
		"cksum":  {values: "a", long: "--algorithm= --base64 --raw --tag --untagged"},

		// Names and places.
		"basename": {flags: "az", texts: "s", long: "--multiple --zero --suffix=~", operands: opText},
		"dirname":  {flags: "z", long: "--zero", operands: opText},
		"realpath": {flags: "emLPqsz", long: "--canonicalize-existing --canonicalize-missing --logical --physical --quiet --strip --no-symlinks --zero --relative-to= --relative-base="},
		"readlink": {flags: "femnqsvz", long: "--canonicalize --canonicalize-existing --canonicalize-missing --no-newline --quiet --silent --verbose --zero"},
		// -L, -H and -D follow links.
		"du": {flags: "abchkmsSx0lPg", values: "dBt", texts: "I",
			long: "--all --apparent-size --bytes --total --human-readable --si --summarize --separate-dirs --one-file-system " +
				"--null --max-depth= --block-size= --threshold= --time=? --time-style= --exclude=~ --inodes --count-links --no-dereference"},
		"df": {flags: "ahHkmgilPT", values: "xtB", long: "--all --human-readable --si --inodes --local --portability --print-type --total --type= --exclude-type= --output=? --block-size= --no-sync"},
		// -L and -H follow links.
		// -I is a pattern to GNU ls and a flag to BSD ls, where the word after it
		// would be a directory to list; it is left out.
		"ls": {flags: "1aAbBcCdeFfgGhiklmnNopqQrRsStTuUvxXZ@OPWy", values: "w",
			long: "--all --almost-all --author --escape --block-size= --ignore-backups --color=? --directory --classify=? " +
				"--file-type --format= --full-time --group-directories-first --no-group --human-readable --si --hide=~ " +
				"--hyperlink=? --indicator-style= --inode --ignore=~ --kibibytes --literal --hide-control-chars " +
				"--show-control-chars --quote-name --quoting-style= --reverse --recursive --size --sort= --time= " +
				"--time-style= --tabsize= --width= --context --zero --numeric-uid-gid"},
		// Not tree, for now: neither the deployment's image nor the macOS
		// machine the differential check ran on has it, so its entry was the
		// one never checked against the program, and entries written from
		// the manual alone were wrong for three programs out of seventy. The
		// entry to bring back once TestReadOnlyTableDifferential has run it
		// (-o writes a file, -R writes one in every directory, -l follows
		// links — none of them listed):
		//
		//	"tree": {flags: "adfishDpugqNQCnFrtUvcxAJX", values: "LHT", texts: "PI",
		//		long: "--dirsfirst --filesfirst --noreport --prune --gitignore --du --si --sort= --filelimit= --timefmt= " +
		//			"--matchdirs --ignore-case --inodes --device --metafirst --charset= --gitfile="},

		// Searching.
		"grep": grep(), "egrep": grep(), "fgrep": grep(),
		// --pre and --hostname-bin run a program, -z runs decompressors, -L
		// follows links.
		"rg": {flags: "iSsFwxvclnNHIoqpUPau.0b", values: "ABCmjMdEtTf", texts: "egr",
			long: "--ignore-case --smart-case --case-sensitive --fixed-strings --word-regexp --line-regexp --invert-match " +
				"--count --count-matches --files-with-matches --files-without-match --files --line-number --no-line-number " +
				"--with-filename --no-filename --only-matching --quiet --pretty --multiline --multiline-dotall --pcre2 --text " +
				"--unrestricted --hidden --no-ignore --no-ignore-vcs --no-ignore-parent --no-ignore-dot --no-ignore-global " +
				"--null --byte-offset --column --no-column --heading --no-heading --json --stats --trim --vimgrep " +
				"--no-messages --no-config --color= --colors= --context= --after-context= --before-context= --max-count= " +
				"--max-depth= --maxdepth= --max-columns= --max-columns-preview --max-filesize= --threads= --encoding= " +
				"--replace=~ --regexp=~ --glob=~ --iglob=~ --type= --type-not= --type-list --sort= --sortr= --file= " +
				"--ignore-file= --passthru --line-buffered --crlf --engine= --one-file-system --no-unicode " +
				"--field-match-separator=~ --field-context-separator=~ --path-separator=~ --context-separator=~",
			operands: opPatternFirst, pattern: []string{"-e", "-f", "--regexp", "--file", "--files", "--type-list"}},
		// -x and -X run a command per match, -L follows links.
		"fd": {flags: "HIusigFalp0q1", values: "dtecjS", texts: "E",
			long: "--hidden --no-ignore --no-ignore-vcs --unrestricted --case-sensitive --ignore-case --glob --regex " +
				"--fixed-strings --absolute-path --list-details --full-path --print0 --max-depth= --min-depth= --exact-depth= " +
				"--type= --extension= --exclude=~ --color= --threads= --size= --changed-within= --changed-before= --owner= " +
				"--max-results= --quiet --show-errors --base-directory= --search-path= --and=~ --prune --one-file-system",
			operands: opPatternFirst},
		"find": {custom: roFind},

		// Small languages, held to the part of them that cannot write, run
		// anything, or read the environment.
		"sed": {custom: roSed},
		// -f and -L load code, --rawfile and --slurpfile name files in a
		// position this walk does not track, --args turns operands into
		// values.
		"jq": {flags: "rcesnSjaCMRhV",
			long: "--raw-output --raw-output0 --compact-output --exit-status --slurp --null-input --sort-keys --join-output " +
				"--ascii-output --color-output --monochrome-output --raw-input --tab --indent= --arg==~ --argjson==~ --seq --stream --unbuffered",
			operands: opPatternFirst, check: roJQFilter},

		"git": {custom: roGit},
		// Not gofmt: whatever its options, it records Go's telemetry counters
		// in the user's configuration directory on every run (found by
		// TestReadOnlyTableDifferential on macOS, 2026-11-13).
	}
}

// roNoDirectoryOperand refuses a call when any operand is a directory.
func roNoDirectoryOperand(e *roEval, call *roCall) bool {
	for _, op := range call.operands {
		if op == "-" {
			continue
		}
		if info, err := os.Stat(physical(e.dir, op)); err == nil && info.IsDir() {
			return false
		}
	}
	return true
}

// command -v and command -V look a name up. Without them, command runs it.
func roCommandBuiltin(_ *roEval, args []string) bool {
	return len(args) >= 2 && (args[0] == "-v" || args[0] == "-V") && !strings.HasPrefix(args[1], "-")
}

var roSleepArg = regexp.MustCompile(`^\d+(\.\d+)?[smhd]?$`)

func roSleep(_ *roEval, args []string) bool {
	if len(args) == 0 {
		return false
	}
	for _, a := range args {
		if !roSleepArg.MatchString(a) {
			return false
		}
	}
	return true
}

// roDate accepts the forms of date that print. An operand that is not a
// +FORMAT sets the clock on BSD, and -s does on GNU.
func roDate(e *roEval, args []string) bool {
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case strings.HasPrefix(a, "+"):
		case a == "-u" || a == "-R" || a == "--utc" || a == "--universal" || a == "--rfc-email" || a == "--rfc-2822" || a == "--iso-8601":
		case strings.HasPrefix(a, "-I") && !strings.ContainsAny(a[2:], "/."):
		case strings.HasPrefix(a, "--iso-8601=") || strings.HasPrefix(a, "--rfc-3339="):
		case strings.HasPrefix(a, "--date="):
			// GNU: the date to print. Short -d is left out: older BSDs read it
			// as "set the kernel's daylight saving value".
		case a == "--date" || a == "-r" || a == "--reference":
			// The date to print, or (GNU -r) the file whose time to print.
			i++
			if i >= len(args) || !e.inside(args[i]) {
				return false
			}
		default:
			return false
		}
	}
	return true
}

// jqUnsafe matches the parts of jq that reach outside its input: the
// environment (env, $ENV) and module loading. A field called .env is not the
// builtin; the pattern keeps the two apart by what stands in front.
var jqUnsafe = regexp.MustCompile(`(^|[^.\w$"])env\b|\$ENV\b|\$__prog|\b(import|include)\b|input_filename|get_search_list`)

func roJQFilter(_ *roEval, call *roCall) bool {
	return !jqUnsafe.MatchString(call.pattern)
}

// roSed accepts sed as a filter: printing, deleting and substituting lines on
// the way to standard output. -i edits in place, -f loads a script, and inside
// a script w, r and e (and the w and e flags of s) write, read and run.
func roSed(e *roEval, args []string) bool {
	var operands []string
	scripts := 0
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--":
			operands = append(operands, args[i+1:]...)
			i = len(args)
		case a == "--quiet" || a == "--silent" || a == "--regexp-extended" || a == "--unbuffered" || a == "--separate" || a == "--null-data" || a == "--posix":
		case a == "--expression":
			i++
			if i >= len(args) || !sedScriptOK(args[i]) {
				return false
			}
			scripts++
		case strings.HasPrefix(a, "--expression="):
			if !sedScriptOK(strings.TrimPrefix(a, "--expression=")) {
				return false
			}
			scripts++
		case a == "-" || !strings.HasPrefix(a, "-"):
			operands = append(operands, a)
		case strings.HasPrefix(a, "--"):
			return false
		default:
			for j := 1; j < len(a); j++ {
				switch ch := a[j]; {
				case strings.IndexByte("nErusz", ch) >= 0:
				case ch == 'e':
					script := a[j+1:]
					if script == "" {
						i++
						if i >= len(args) {
							return false
						}
						script = args[i]
					}
					if !sedScriptOK(script) {
						return false
					}
					scripts++
					j = len(a)
				default:
					return false
				}
			}
		}
	}
	if scripts == 0 {
		if len(operands) == 0 || !sedScriptOK(operands[0]) {
			return false
		}
		operands = operands[1:]
	}
	for _, op := range operands {
		if !e.inside(op) {
			return false
		}
	}
	return true
}

// sedScriptOK reads a sed script made only of p, d, q, =, s and y, each with
// an optional address. Anything else — and any flag of s beyond g, p, i, m
// and a number — is refused, which is where w, r and e live.
func sedScriptOK(s string) bool {
	i, n, commands := 0, len(s), 0
	blanks := func() {
		for i < n && (s[i] == ' ' || s[i] == '\t') {
			i++
		}
	}
	digits := func() bool {
		start := i
		for i < n && s[i] >= '0' && s[i] <= '9' {
			i++
		}
		return i > start
	}
	// part reads up to and over the next delimiter. In a regular expression a
	// delimiter inside [...] is text, which is how sed reads it too.
	part := func(delim byte, brackets bool) bool {
		for i < n && s[i] != delim {
			switch {
			case s[i] == '\\':
				i++
			case brackets && s[i] == '[':
				i++
				if i < n && s[i] == '^' {
					i++
				}
				if i < n && s[i] == ']' {
					i++
				}
				for i < n && s[i] != ']' && s[i] != '\n' {
					i++
				}
			}
			if i >= n || s[i] == '\n' {
				return false
			}
			i++
		}
		if i >= n {
			return false
		}
		i++
		return true
	}
	regex := func(delim byte) bool { return part(delim, true) }
	address := func() bool {
		switch {
		case i < n && s[i] == '$':
			i++
		case i < n && s[i] >= '0' && s[i] <= '9':
			digits()
			if i < n && s[i] == '~' {
				i++
				if !digits() {
					return false
				}
			}
		case i < n && s[i] == '/':
			i++
			if !regex('/') {
				return false
			}
			for i < n && (s[i] == 'I' || s[i] == 'M') {
				i++
			}
		}
		return true
	}
	for {
		for i < n && (s[i] == ' ' || s[i] == '\t' || s[i] == ';' || s[i] == '\n') {
			i++
		}
		if i >= n {
			return commands > 0
		}
		if !address() {
			return false
		}
		blanks()
		if i < n && s[i] == ',' {
			i++
			blanks()
			if i < n && s[i] == '+' {
				i++
				if !digits() {
					return false
				}
			} else if !address() {
				return false
			}
			blanks()
		}
		if i < n && s[i] == '!' {
			i++
			blanks()
		}
		if i >= n {
			return false
		}
		switch verb := s[i]; verb {
		case 'p', 'd', '=':
			i++
		case 'q':
			i++
			blanks()
			digits()
		case 's', 'y':
			i++
			if i >= n {
				return false
			}
			delim := s[i]
			if delim == '\\' || delim == '\n' || delim == ' ' || isNameChar(delim) {
				return false
			}
			i++
			if !part(delim, verb == 's') || !part(delim, false) {
				return false
			}
			if verb == 's' {
				for i < n && strings.IndexByte("gpiIMm0123456789", s[i]) >= 0 {
					i++
				}
			}
		default:
			return false
		}
		commands++
		blanks()
		if i < n && s[i] != ';' && s[i] != '\n' {
			return false
		}
	}
}

// The primaries of find. The ones that run a command, delete or write a file
// are refused wherever they stand, value position included: a mistake in the
// arity below must not be able to hide one.
var (
	findRefused = roWords("-exec -execdir -ok -okdir -delete -fprint -fprint0 -fprintf -fls -files0-from -L -H -follow")
	findLeading = roWords("-P -E -X -s -x")
	findAlone   = roWords("-print -print0 -ls -prune -quit -depth -d -empty -nouser -nogroup -readable -writable " +
		"-executable -true -false -daystart -mount -xdev -noleaf -a -and -o -or -not -nowarn -warn " +
		"-ignore_readdir_race -noignore_readdir_race")
	findText = roWords("-name -iname -path -ipath -wholename -iwholename -regex -iregex -lname -ilname -printf -perm " +
		"-type -xtype -size -maxdepth -mindepth -mtime -mmin -atime -amin -ctime -cmin -user -group -uid -gid -links " +
		"-inum -regextype -used -fstype -newermt -newerat -newerct -newerBt")
	findPath = roWords("-newer -anewer -cnewer -samefile -newermm -newerma -newermc -neweram -neweraa -newerac -newercm -newerca -newercc")
)

func roWords(list string) map[string]bool {
	out := map[string]bool{}
	for _, w := range strings.Fields(list) {
		out[w] = true
	}
	return out
}

func roFind(e *roEval, args []string) bool {
	for _, a := range args {
		if findRefused[a] {
			return false
		}
	}
	i := 0
	for i < len(args) && findLeading[args[i]] {
		i++
	}
	// Where to start: the words in front of the expression.
	for ; i < len(args); i++ {
		a := args[i]
		if strings.HasPrefix(a, "-") && a != "-" || a == "(" || a == "!" {
			break
		}
		if !e.inside(a) {
			return false
		}
	}
	for ; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "(" || a == ")" || a == "!" || a == "," || findAlone[a]:
		case findText[a]:
			i++
			if i >= len(args) {
				return false
			}
		case findPath[a]:
			i++
			if i >= len(args) || !e.inside(args[i]) {
				return false
			}
		default:
			return false
		}
	}
	return true
}

// Git.
//
// Only subcommands that report, and only as long as the repository they would
// report on is an ordinary one inside the scope. Two things are refused for
// every subcommand: --output, which writes a file, and the options of git
// itself (-c, --git-dir, --work-tree, --exec-path) that change what "git"
// means for one call; -C and --no-pager are the two let through.

// The options whose value is free text and may well begin with a slash: a
// pattern, a format, a date. Their values are not read as paths. Which options
// those are depends on the subcommand — -S is a search string to log and a
// file of revisions to blame — so the set that applies travels with the call,
// and a subcommand not named here has none.
var (
	gitPickaxe      = roWords("-S -G --grep --author --committer")
	gitGrepPattern  = roWords("-e")
	gitNoText       = map[string]bool{}
	gitHistory      = roWords("log show diff whatchanged shortlog rev-list diff-tree diff-files diff-index")
	gitTextAttached = roWords("--grep --author --committer --format --pretty --since --until --after --before --date")
)

// gitRefused are options no accepted subcommand may carry: the ones that
// write a file (--output), run a program (--ext-diff, --exec, and
// --show-signature, which starts gpg), or write into the repository
// (--remerge-diff redoes merges into temporary objects there).
func gitRefused(a string) bool {
	return a == "--output" || strings.HasPrefix(a, "--output=") || strings.HasPrefix(a, "--output-") ||
		a == "--ext-diff" || a == "--exec" || strings.HasPrefix(a, "--exec=") ||
		strings.HasPrefix(a, "--upload-pack") || strings.HasPrefix(a, "--receive-pack") ||
		a == "--show-signature" || a == "--remerge-diff"
}

// gitFormatRunsAProgram reports a --format or --pretty value that makes git
// check signatures, for which it starts gpg: the %G placeholders of the log
// family, the signature atoms of for-each-ref.
func gitFormatRunsAProgram(value string) bool {
	return strings.Contains(value, "%G") || strings.Contains(value, "signature")
}

// gitWords checks the words after a subcommand: no refused option, and every
// word that is not an option or a text value stays in the scope. Revisions
// pass as the relative paths they look like, which is all that is asked of
// them.
func gitWords(e *roEval, dir string, words []string, text map[string]bool) bool {
	at := *e
	at.dir = dir
	for i := 0; i < len(words); i++ {
		a := words[i]
		switch {
		case a == "--":
			for _, p := range words[i+1:] {
				if !at.inside(p) {
					return false
				}
			}
			return true
		case gitRefused(a):
			return false
		case text[a]:
			i++
		case strings.HasPrefix(a, "--") && strings.Contains(a, "="):
			name, value, _ := strings.Cut(a, "=")
			if (name == "--format" || name == "--pretty") && gitFormatRunsAProgram(value) {
				return false
			}
			if !gitTextAttached[name] && !at.inside(value) {
				return false
			}
		case strings.HasPrefix(a, "-"):
		default:
			if !at.inside(a) {
				return false
			}
		}
	}
	return true
}

// gitHasAny reports whether any word is, or as a short cluster contains, one
// of the options.
func gitHasAny(words []string, long []string, short string) bool {
	for _, a := range words {
		if a == "--" {
			return false
		}
		for _, l := range long {
			if a == l || strings.HasPrefix(a, l+"=") {
				return true
			}
		}
		if len(a) > 1 && a[0] == '-' && a[1] != '-' && strings.ContainsAny(a[1:], short) {
			return true
		}
	}
	return false
}

func gitOperands(words []string) (out []string) {
	for i, a := range words {
		if a == "--" {
			return append(out, words[i+1:]...)
		}
		if !strings.HasPrefix(a, "-") {
			out = append(out, a)
		}
	}
	return out
}

var gitReports = roWords("status diff log show blame annotate shortlog describe rev-parse rev-list ls-files ls-tree " +
	"cat-file merge-base name-rev for-each-ref show-ref diff-tree diff-files diff-index whatchanged count-objects " +
	"check-ignore check-attr show-branch cherry version")

func roGit(e *roEval, args []string) bool {
	if len(args) == 1 && args[0] == "--version" {
		return true
	}
	dir := e.dir
	i := 0
	for i < len(args) {
		switch args[i] {
		case "--no-pager", "--no-optional-locks":
			i++
			continue
		case "-C":
			if i+1 >= len(args) {
				return false
			}
			dir = physical(dir, args[i+1])
			if !e.within(dir) {
				return false
			}
			i += 2
			continue
		}
		break
	}
	if i >= len(args) {
		return false
	}
	sub, words := args[i], args[i+1:]
	if !gitRepositoryOrdinary(e, dir) {
		return false
	}
	switch {
	case gitReports[sub]:
		// --dirty and --broken refresh the index to see whether the tree is
		// clean, and write it back.
		if sub == "describe" && gitHasAny(words, []string{"--dirty", "--broken"}, "") {
			return false
		}
		text := gitNoText
		if gitHistory[sub] {
			text = gitPickaxe
		}
		return gitWords(e, dir, words, text)
	case sub == "grep":
		// -O opens the matches in a pager of the caller's choosing; -f names
		// a file of patterns.
		if gitHasAny(words, []string{"--open-files-in-pager", "--file"}, "Of") {
			return false
		}
		// The first operand is the pattern unless -e gave one.
		given := false
		for _, a := range words {
			if a == "-e" {
				given = true
			}
		}
		if !given {
			for k, a := range words {
				if a == "--" {
					break
				}
				if !strings.HasPrefix(a, "-") {
					words = append(append([]string{}, words[:k]...), words[k+1:]...)
					break
				}
			}
		}
		return gitWords(e, dir, words, gitGrepPattern)
	case sub == "branch":
		// With a name and no listing option, branch creates one.
		if gitHasAny(words, []string{"--delete", "--move", "--copy", "--force", "--set-upstream-to", "--unset-upstream", "--edit-description", "--track", "--no-track", "--create-reflog"}, "dDmMcCfut") {
			return false
		}
		listing := gitHasAny(words, []string{"--list", "--contains", "--no-contains", "--merged", "--no-merged", "--points-at"}, "l")
		return (listing || len(gitOperands(words)) == 0) && gitWords(e, dir, words, gitNoText)
	case sub == "tag":
		if gitHasAny(words, []string{"--delete", "--annotate", "--sign", "--force", "--message", "--file", "--edit", "--local-user", "--create-reflog", "--verify"}, "dasfmFeuv") {
			return false
		}
		listing := gitHasAny(words, []string{"--list", "--contains", "--no-contains", "--merged", "--no-merged", "--points-at"}, "ln")
		return (listing || len(gitOperands(words)) == 0) && gitWords(e, dir, words, gitNoText)
	case sub == "remote":
		// "remote show" and "remote update" talk to the remote.
		switch {
		case len(words) == 0:
			return true
		case len(words) == 1:
			return words[0] == "-v" || words[0] == "--verbose"
		case len(words) == 2:
			return words[0] == "get-url" && !strings.HasPrefix(words[1], "-")
		}
		return false
	case sub == "stash":
		return len(words) > 0 && (words[0] == "list" || words[0] == "show") && gitWords(e, dir, words[1:], gitPickaxe)
	case sub == "reflog":
		if len(words) > 0 && !strings.HasPrefix(words[0], "-") && words[0] != "show" {
			return false
		}
		return gitWords(e, dir, words, gitPickaxe)
	case sub == "worktree":
		return len(words) >= 1 && words[0] == "list" && gitWords(e, dir, words[1:], gitNoText)
	}
	return false
}

// gitRepositoryOrdinary reports that the repository git would find from dir is
// one whose configuration the session could not have rewritten unreviewed.
//
// Git runs what its configuration names — core.fsmonitor on status, a diff
// driver on diff — so "git status" is read-only only while the configuration
// is not the Agent's to write. The policy reviews every file-tool write that
// lands under a directory named .git (web/policy.go); this is the other half:
// the repository found must be one of those, and inside the scope.
//
//   - walking up from dir, the first directory with a .git entry is the
//     repository, and it must be inside the scope: one that starts above the
//     workspace has history the workspace does not;
//   - a directory on the way that itself looks like a git directory (HEAD,
//     objects, refs) is refused. Git would take it for a bare repository and
//     read the config file lying in it, which any `write` could have put there;
//   - .git must be a real directory, or a file pointing at a git directory
//     that is in the scope and under a .git.
//
// No repository at all is fine: git will say so and stop.
func gitRepositoryOrdinary(e *roEval, dir string) bool {
	for cur := dir; ; cur = filepath.Dir(cur) {
		entry := filepath.Join(cur, ".git")
		if info, err := os.Lstat(entry); err == nil {
			if !e.within(cur) {
				return false
			}
			switch {
			case info.IsDir():
				return true
			case info.Mode().IsRegular():
				raw, err := os.ReadFile(entry)
				if err != nil {
					return false
				}
				target, ok := strings.CutPrefix(strings.TrimSpace(string(raw)), "gitdir:")
				if !ok {
					return false
				}
				gitDir := physical(cur, strings.TrimSpace(target))
				return e.within(gitDir) && underGitDir(gitDir)
			}
			return false // a link, a socket: not something to reason about
		}
		if looksLikeGitDir(cur) {
			return false
		}
		if filepath.Dir(cur) == cur {
			return true
		}
	}
}

func looksLikeGitDir(dir string) bool {
	for _, name := range []string{"HEAD", "objects", "refs"} {
		if _, err := os.Lstat(filepath.Join(dir, name)); err != nil {
			return false
		}
	}
	return true
}

// GitMetadataPath reports whether a file tool's path argument lands in git's
// own files: a component named .git, as written or after links are followed
// from cwd. Those files decide what git runs (hooks, core.fsmonitor, diff
// drivers), which is why the read-only table can only wave git through while
// writing them still takes a confirmation. cwd may be empty, and then only
// the text is looked at.
func GitMetadataPath(cwd, path string) bool {
	if underGitDir(path) {
		return true
	}
	if cwd == "" || path == "" {
		return false
	}
	return underGitDir(physical(canonical(filepath.Clean(cwd)), path))
}

// underGitDir reports a path with a component named .git, in any case.
func underGitDir(path string) bool {
	for _, part := range strings.Split(filepath.ToSlash(path), "/") {
		if strings.EqualFold(part, ".git") {
			return true
		}
	}
	return false
}
