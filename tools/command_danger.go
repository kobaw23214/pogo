package tools

import (
	"path/filepath"
	"strings"
)

// The danger table: which commands turn a confirmation card red.
//
// It is a prompt for the person reading the card, not a control. It blocks
// nothing and it does not decide which calls are reviewed; its effects are
// that the card says so, that Enter refuses instead of allowing, and that the
// answer cannot be remembered or saved as a rule.
//
// It used to be twenty-five substrings matched against the whole command. That
// missed `rm -r -f x` and `rm --force -r x`, and it flagged `git add .` (which
// contains "dd "), `ls > /dev/null` (which contains "> /dev/") and any commit
// message that mentioned rm -rf. Reading the command by structure fixes both
// directions: a rule here looks at one program and its arguments, wherever in
// the line that program is run from — behind sudo or xargs, in a substitution,
// inside the string handed to `bash -c` — and at nothing that is only text.
//
// What it cannot see stays unseen: a script it is not shown, a program name
// that comes out of a variable. A red card means "look twice"; a card that is
// not red does not mean "safe".

// DangerousFragments returns the parts of a command line the table matches,
// each as written in the command so the card can mark it.
func DangerousFragments(command string) []string {
	d := &dangerScan{seen: map[string]bool{}}
	line := ParseCommandLine(command)
	d.line(line, 0)
	if line.Err != nil {
		// The text ended inside a quote or a substitution, so some of it was
		// never read as commands. Read it again the crude way — words between
		// operators, quotes ignored — rather than let a stray quote switch
		// the table off.
		d.line(lenientCommandLine(command), 0)
	}
	return d.hits
}

// DangerousArgv is the same for a command given as an argument vector.
func DangerousArgv(argv []string) []string {
	if len(argv) == 0 {
		return nil
	}
	d := &dangerScan{seen: map[string]bool{}}
	d.line(argvCommandLine(argv, false), 0)
	return d.hits
}

// maxDangerDepth bounds how far wrappers and re-read strings are followed.
const maxDangerDepth = 8

type dangerScan struct {
	hits []string
	seen map[string]bool
}

func (d *dangerScan) add(fragment string) {
	fragment = strings.TrimSpace(fragment)
	if fragment == "" || d.seen[fragment] {
		return
	}
	d.seen[fragment] = true
	d.hits = append(d.hits, fragment)
}

func (d *dangerScan) line(l *CommandLine, depth int) {
	if depth > maxDangerDepth {
		return
	}
	for _, f := range l.Functions {
		// :(){ :|:& };: — a function named ":" has one use.
		if f.Value == ":" {
			d.add(":()")
		}
	}
	for _, c := range l.Commands {
		d.command(l, c, c.Words, c.Piped, depth)
		for _, r := range c.Redirs {
			// Writing to a device node. /dev/null and the standard streams
			// are where output goes to be discarded or shown.
			if !r.WritesFile() || !r.Target.Literal {
				continue
			}
			t := r.Target.Value
			if strings.HasPrefix(t, "/dev/") && !harmlessDevice(t) {
				d.add(c.Text(r.Start, r.End))
			}
		}
	}
}

func harmlessDevice(path string) bool {
	switch path {
	case "/dev/null", "/dev/stdout", "/dev/stderr", "/dev/tty", "/dev/zero", "/dev/full":
		return true
	}
	return strings.HasPrefix(path, "/dev/fd/")
}

var (
	dangerShells       = roWords("sh bash zsh dash ksh ash fish csh tcsh")
	dangerInterpreters = roWords("python python2 python3 perl ruby node php")
	dangerDownloaders  = roWords("curl wget fetch")
	// dangerWrappers run the command that follows them. The value is the
	// single-letter options that take a value of their own.
	dangerWrappers = map[string]string{
		"sshpass": "pfdP",
		"sudo":    "ughpCDRTUrt", "doas": "uC", "env": "uC", "nice": "n", "ionice": "cnp", "nohup": "", "setsid": "",
		"stdbuf": "ioe", "command": "", "builtin": "", "exec": "a", "time": "fo", "chronic": "", "caffeinate": "tw",
		"xargs": "IinPLdEsa", "watch": "nd", "timeout": "sk", "unbuffer": "", "strace": "eopsa", "flock": "wE",
	}
)

// command applies the table to one program invocation: words[0] is the
// program, the rest its arguments. c is the simple command the words belong
// to, for quoting them back as written.
func (d *dangerScan) command(l *CommandLine, c *SimpleCommand, words []Word, piped bool, depth int) {
	if len(words) == 0 || depth > maxDangerDepth || !words[0].Literal {
		return
	}
	name := filepath.Base(words[0].Value)
	args := words[1:]
	upTo := func(last Word) string { return c.Text(words[0].Start, last.End) }

	if valueOpts, ok := dangerWrappers[name]; ok {
		if name == "sudo" || name == "doas" {
			d.add(upTo(words[0]))
		}
		if name == "command" && len(args) > 0 && (args[0].Value == "-v" || args[0].Value == "-V") {
			return // a lookup, not a run
		}
		rest := skipLeadingOptions(args, valueOpts)
		if name == "timeout" && len(rest) > 0 {
			rest = rest[1:] // the duration
		}
		if name == "flock" && len(rest) > 0 {
			rest = rest[1:] // the lock file
		}
		// `watch 'rm -rf x'`: one word holding a whole command line.
		if len(rest) == 1 && rest[0].Literal && strings.ContainsAny(rest[0].Value, " \t") {
			d.line(ParseCommandLine(rest[0].Value), depth+1)
			return
		}
		d.command(l, c, rest, piped, depth+1)
		return
	}

	switch {
	case dangerShells[name]:
		d.shell(l, c, words, piped, depth)
	case dangerInterpreters[name]:
		// Fed from a pipe with no script named, the program is whatever
		// arrives.
		if piped && (len(args) == 0 || len(args) == 1 && args[0].Value == "-") {
			d.add(c.Text(pipeStart(c, words[0]), words[0].End))
		}
	case name == "eval" || name == "source" || name == ".":
		d.downloaded(l, c, words)
		if name == "eval" {
			var text []string
			for _, a := range args {
				text = append(text, a.Value)
			}
			d.line(ParseCommandLine(strings.Join(text, " ")), depth+1)
		}
	case name == "trap":
		rest := args
		if len(rest) > 0 && rest[0].Value == "--" {
			rest = rest[1:]
		}
		if len(rest) > 0 && !strings.HasPrefix(rest[0].Value, "-") {
			d.line(ParseCommandLine(rest[0].Value), depth+1)
		}
	case name == "su":
		for i, a := range args {
			if (a.Value == "-c" || a.Value == "--command") && i+1 < len(args) {
				d.line(ParseCommandLine(args[i+1].Value), depth+1)
			}
		}
	case name == "ssh":
		if remote := sshRemoteCommand(c, words); remote != nil {
			d.line(remote, depth+1)
		}
	case name == "rm":
		recursive, last := false, -1
		for i, a := range args {
			v := a.Value
			if !a.Literal {
				continue
			}
			if v == "--" {
				break
			}
			switch {
			case v == "--recursive" || v == "--no-preserve-root":
				recursive, last = true, i
			case v == "--force":
				last = i
			case len(v) > 1 && v[0] == '-' && v[1] != '-':
				if strings.ContainsAny(v[1:], "rR") {
					recursive, last = true, i
				} else if strings.ContainsRune(v[1:], 'f') {
					last = i
				}
			}
		}
		if recursive {
			d.add(upTo(args[last]))
		}
	case name == "find":
		for i, a := range args {
			switch a.Value {
			case "-delete":
				d.add(upTo(a))
			case "-exec", "-execdir", "-ok", "-okdir":
				end := i + 1
				for end < len(args) && args[end].Value != ";" && args[end].Value != "+" {
					end++
				}
				d.command(l, c, args[i+1:end], false, depth+1)
			}
		}
	case name == "git":
		d.git(c, words)
	case name == "dd":
		for _, a := range args {
			if strings.HasPrefix(a.Value, "of=") {
				d.add(upTo(a))
				break
			}
		}
	case strings.HasPrefix(name, "mkfs") || name == "wipefs" || name == "shred":
		d.add(upTo(words[0]))
	case name == "chmod":
		for _, a := range args {
			switch a.Value {
			case "777", "0777", "1777", "a+rwx", "a=rwx", "ugo+rwx", "ugo=rwx":
				d.add(upTo(a))
			}
		}
	case name == "chown":
		d.add(upTo(words[0]))
	case name == "shutdown" || name == "reboot" || name == "halt" || name == "poweroff":
		d.add(upTo(words[0]))
	case name == "systemctl":
		for _, a := range args {
			switch a.Value {
			case "reboot", "poweroff", "halt", "kexec":
				d.add(upTo(a))
			}
		}
	case name == "init" || name == "telinit":
		if len(args) == 1 && (args[0].Value == "0" || args[0].Value == "6") {
			d.add(upTo(args[0]))
		}
	case name == "truncate":
		for i, a := range args {
			v := a.Value
			switch {
			case v == "-s0" || v == "--size=0":
				d.add(upTo(a))
			case (v == "-s" || v == "--size") && i+1 < len(args) && args[i+1].Value == "0":
				d.add(upTo(args[i+1]))
			}
		}
	case name == "npm" || name == "pnpm" || name == "yarn" || name == "bun" || name == "cargo":
		for _, a := range firstOperands(args, 2) {
			if a.Value == "publish" {
				d.add(upTo(a))
			}
		}
	case name == "docker" || name == "podman":
		ops := firstOperands(args, 2)
		switch {
		case len(ops) > 0 && (ops[0].Value == "rm" || ops[0].Value == "rmi"):
			d.add(upTo(ops[0]))
		case len(ops) > 1 && (ops[1].Value == "rm" || ops[1].Value == "prune" || ops[1].Value == "remove"):
			switch ops[0].Value {
			case "container", "image", "volume", "network", "system", "builder":
				d.add(upTo(ops[1]))
			}
		}
		d.inlineShell(l, c, args, depth)
	case name == "kubectl":
		// The verb comes after any -n namespace or --context name.
		for _, a := range firstOperands(args, 3) {
			if a.Value == "delete" {
				d.add(upTo(a))
				break
			}
		}
		d.inlineShell(l, c, args, depth)
	case name == "echo" || name == "printf":
		// What these are handed is text.
	default:
		d.inlineShell(l, c, args, depth)
	}
}

// pipeStart is where the "| name" in front of a piped command begins.
func pipeStart(c *SimpleCommand, name Word) int {
	if c.OpStart >= 0 && c.OpStart <= name.Start {
		return c.OpStart
	}
	return name.Start
}

// shell handles sh, bash and the rest: the string after -c is a command line,
// a here-document is a script, and with neither and a pipe in front the script
// is whatever arrives.
func (d *dangerScan) shell(l *CommandLine, c *SimpleCommand, words []Word, piped bool, depth int) {
	d.downloaded(l, c, words)
	args := words[1:]
	// stdin is -s: the script comes from standard input and the operands are
	// its arguments, not a file to run.
	wantScript, ran, stdin, operands := false, false, false, 0
	for i := 0; i < len(args); i++ {
		v := args[i].Value
		switch {
		case wantScript && !strings.HasPrefix(v, "-"):
			d.line(ParseCommandLine(v), depth+1)
			wantScript, ran = false, true
			i = len(args) // what follows are the script's own arguments
		case operands > 0:
			operands++
		case v == "--rcfile" || v == "--init-file" || v == "-o" || v == "-O" || v == "+o" || v == "+O":
			i++
		case v == "--":
			operands += len(args) - i - 1
			i = len(args)
		case strings.HasPrefix(v, "--"):
		case len(v) > 1 && (v[0] == '-' || v[0] == '+'):
			if strings.ContainsRune(v[1:], 'c') {
				wantScript = true
			}
			if strings.ContainsRune(v[1:], 's') {
				stdin = true
			}
		default:
			operands++
		}
	}
	if ran {
		return
	}
	fed := false
	for _, r := range c.Redirs {
		switch r.Op {
		case "<<", "<<-":
			d.line(ParseCommandLine(r.Body), depth+1)
			fed = true
		case "<<<":
			d.line(ParseCommandLine(r.Target.Value), depth+1)
			fed = true
		}
	}
	if piped && (operands == 0 || stdin) && !fed {
		d.add(c.Text(pipeStart(c, words[0]), words[0].End))
	}
}

// downloaded flags a shell, eval or source whose input is fetched on the spot:
// bash -c "$(curl …)", bash <(curl …), eval "$(wget -qO- …)".
func (d *dangerScan) downloaded(l *CommandLine, c *SimpleCommand, words []Word) {
	for _, w := range words[1:] {
		if !w.Subst {
			continue
		}
		for _, inner := range l.Commands {
			if inner.Depth > c.Depth && dangerDownloaders[filepath.Base(inner.Name())] {
				d.add(c.Text(words[0].Start, w.End))
				return
			}
		}
	}
}

// inlineShell finds `sh -c '…'` further along a command this table has no
// entry for: docker exec box sh -c '…', kubectl exec pod -- bash -c '…'.
func (d *dangerScan) inlineShell(l *CommandLine, c *SimpleCommand, args []Word, depth int) {
	for i, a := range args {
		if a.Literal && dangerShells[filepath.Base(a.Value)] && i+1 < len(args) {
			d.shell(l, c, args[i:], false, depth+1)
			return
		}
	}
}

// git: the three that discard work without a way back. push by force rewrites
// what others have; reset --hard and clean -f delete what was never committed.
func (d *dangerScan) git(c *SimpleCommand, words []Word) {
	args := words[1:]
	// The options of git itself, in front of the subcommand.
	i := 0
	for i < len(args) {
		v := args[i].Value
		if v == "-C" || v == "-c" || v == "--git-dir" || v == "--work-tree" || v == "--namespace" {
			i += 2
			continue
		}
		if strings.HasPrefix(v, "-") {
			i++
			continue
		}
		break
	}
	if i >= len(args) {
		return
	}
	sub, rest := args[i], args[i+1:]
	upTo := func(last Word) string { return c.Text(words[0].Start, last.End) }
	short := func(w Word, letters string) bool {
		v := w.Value
		return len(v) > 1 && v[0] == '-' && v[1] != '-' && strings.ContainsAny(v[1:], letters)
	}
	switch sub.Value {
	case "push":
		for _, a := range rest {
			v := a.Value
			if v == "--force" || strings.HasPrefix(v, "--force-with-lease") || v == "--force-if-includes" ||
				v == "--mirror" || short(a, "f") || len(v) > 1 && v[0] == '+' {
				d.add(upTo(a))
				return
			}
		}
	case "reset":
		for _, a := range rest {
			if a.Value == "--hard" {
				d.add(upTo(a))
				return
			}
		}
	case "clean":
		var force *Word
		for k, a := range rest {
			if a.Value == "--dry-run" || short(a, "n") {
				return
			}
			if force == nil && (a.Value == "--force" || short(a, "f")) {
				force = &rest[k]
			}
		}
		if force != nil {
			d.add(upTo(*force))
		}
	}
}

// skipLeadingOptions drops the options a wrapper takes for itself (and the
// NAME=value words of env and sudo), leaving the command it runs.
func skipLeadingOptions(args []Word, valueOpts string) []Word {
	i := 0
	for i < len(args) {
		v := args[i].Value
		switch {
		case v == "--":
			return args[i+1:]
		case len(v) > 1 && v[0] == '-':
			// -u root: the value is the next word unless it is attached.
			if len(v) == 2 && strings.IndexByte(valueOpts, v[1]) >= 0 {
				i++
			}
			i++
		case isAssignmentWord(v):
			i++
		default:
			return args[i:]
		}
	}
	return nil
}

// firstOperands returns up to n leading words that are not options.
func firstOperands(args []Word, n int) []Word {
	var out []Word
	for _, a := range args {
		if strings.HasPrefix(a.Value, "-") {
			continue
		}
		out = append(out, a)
		if len(out) == n {
			break
		}
	}
	return out
}

// argvCommandLine presents an argument vector as one parsed command.
func argvCommandLine(argv []string, piped bool) *CommandLine {
	var src strings.Builder
	cmd := &SimpleCommand{Piped: piped, OpStart: -1}
	for i, a := range argv {
		if i > 0 {
			src.WriteByte(' ')
		}
		start := src.Len()
		src.WriteString(a)
		cmd.Words = append(cmd.Words, Word{Value: a, Start: start, End: src.Len(), Literal: true})
	}
	cmd.source = src.String()
	return &CommandLine{Source: cmd.source, Commands: []*SimpleCommand{cmd}}
}

// lenientCommandLine splits text into commands at ; | & ( ) and newlines and
// into words at blanks, with quote characters dropped. It is wrong about
// anything subtle and is only used on text the real parser could not finish.
func lenientCommandLine(src string) *CommandLine {
	line := &CommandLine{Source: src}
	piped := false
	var words []string
	flush := func(nextPiped bool) {
		if len(words) > 0 {
			line.Commands = append(line.Commands, argvCommandLine(words, piped).Commands[0])
		}
		words, piped = nil, nextPiped
	}
	var cur strings.Builder
	end := func() {
		if cur.Len() > 0 {
			words = append(words, cur.String())
			cur.Reset()
		}
	}
	for i := 0; i < len(src); i++ {
		switch c := src[i]; c {
		case '\'', '"', '`', '\\':
		case ' ', '\t':
			end()
		case '|':
			end()
			flush(true)
		case ';', '&', '(', ')', '\n', '$', '{', '}':
			end()
			flush(false)
		default:
			cur.WriteByte(c)
		}
	}
	end()
	flush(false)
	return line
}
