package agent

import (
	"encoding/json"
	"strings"
	"unicode/utf8"

	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/tools"
)

// Whose exit status is it?
//
// "A command succeeded after the change" is what the completion audit and the
// reviewer take for a check having been run. The shell reports one status for
// a whole line, and it is the last command's: `go test ./... | tail -5` exits
// with tail's status, `python3 -m unittest; echo done` with echo's, and
// `pytest || true` with true's. All three exit 0 whatever the tests did.
// Models write exactly these lines: on one model's real runs, sixty of the
// commands after a change ended in a filter, thirty-seven of them with a
// failure in their output and a status of 0, and the audit was never sent.
//
// So a status of 0 is taken for a check that passed only when it is the
// status of something that could be one. This reads the line's structure
// (tools.ParseCommandLine) and nothing else: no output is parsed, and a line
// that is not a plain chain of commands is left as it was rather than guessed
// at.

// statusSaysNothing are the commands whose success is not a check of anything:
// printers, filters, and getting about. A line made only of these counts as it
// always did (re-reading a file is what the audit asks for when nothing can be
// run); what matters is one of them standing between a real command and the
// line's exit status.
var statusSaysNothing = map[string]bool{
	"echo": true, "printf": true, "true": true, ":": true, "exit": true,
	"tail": true, "head": true, "cat": true, "tee": true, "grep": true, "egrep": true, "fgrep": true,
	"sed": true, "awk": true, "sort": true, "uniq": true, "wc": true, "cut": true, "tr": true,
	"less": true, "more": true, "column": true, "nl": true, "tac": true,
	"cd": true, "pushd": true, "popd": true, "ls": true, "pwd": true, "date": true, "sleep": true,
	"set": true, "unset": true, "export": true, "which": true, "type": true,
}

// checkRunners are programs that are a check whatever their arguments; the
// maps after it are programs that are one under certain subcommands, and the
// modules `python -m` runs as one. A check named here that the line's status
// does not speak for hides its result even when something else on the line is
// known to have succeeded: `go build ./... && go test ./... | tail` says the
// build passed and nothing about the tests.
var checkRunners = map[string]bool{
	"pytest": true, "tox": true, "nox": true, "jest": true, "vitest": true, "mocha": true, "tsc": true,
	"eslint": true, "ruff": true, "mypy": true, "flake8": true, "pylint": true, "ctest": true, "phpunit": true,
	"rspec": true, "make": true, "mvn": true, "gradle": true, "bazel": true, "playwright": true,
}

var checkSubcommands = map[string][]string{
	"go":     {"test", "vet", "build"},
	"cargo":  {"test", "check", "build", "clippy"},
	"npm":    {"test", "build", "lint", "check", "typecheck"},
	"yarn":   {"test", "build", "lint", "check", "typecheck"},
	"pnpm":   {"test", "build", "lint", "check", "typecheck"},
	"bun":    {"test", "build", "lint", "check", "typecheck"},
	"dotnet": {"test", "build"},
	"deno":   {"test", "check", "lint"},
	"swift":  {"test", "build"},
	"mix":    {"test"},
}

var checkModules = map[string]bool{
	"unittest": true, "pytest": true, "py_compile": true, "compileall": true, "mypy": true, "ruff": true, "flake8": true,
}

// checkWrappers run the command that follows them.
var checkWrappers = map[string]bool{"timeout": true, "time": true, "env": true, "nice": true, "stdbuf": true, "npx": true, "bunx": true, "uv": true, "poetry": true}

// checkLike reports a command that is, by its name, a test run or a build.
func checkLike(c *tools.SimpleCommand) bool {
	words := make([]string, 0, len(c.Words))
	for _, w := range c.Words {
		if !w.Literal {
			// A word the shell rewrites: what it becomes is not known here.
			words = append(words, "")
			continue
		}
		words = append(words, w.Value)
	}
	// Past the wrappers and their own options, to the program they run.
	for len(words) > 1 && checkWrappers[baseName(words[0])] {
		words = words[1:]
		for len(words) > 1 && (strings.HasPrefix(words[0], "-") || strings.Contains(words[0], "=") ||
			words[0] == "run" || isDuration(words[0])) {
			words = words[1:]
		}
	}
	if len(words) == 0 {
		return false
	}
	name := baseName(words[0])
	switch {
	case checkRunners[name]:
		return true
	case name == "python" || name == "python3":
		for i := 1; i+1 < len(words); i++ {
			if words[i] == "-m" {
				return checkModules[words[i+1]]
			}
		}
		return false
	}
	for _, sub := range checkSubcommands[name] {
		for _, w := range words[1:] {
			// "test", and "test:unit" or "run test" the way package scripts are named.
			if w == sub || strings.HasPrefix(w, sub+":") {
				return true
			}
		}
	}
	return false
}

func baseName(word string) string {
	if i := strings.LastIndexByte(word, '/'); i >= 0 {
		return word[i+1:]
	}
	return word
}

// isDuration reports a word like 60, 60s or 5m: timeout's first argument.
func isDuration(word string) bool {
	word = strings.TrimRight(word, "smhd")
	if word == "" {
		return false
	}
	for _, r := range word {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// maskedCheck reports a line that ran something its own exit status does not
// speak for, and names the command whose status the line has instead. False
// for a line whose status says that what it ran succeeded, for one that only
// looks around, and for anything this cannot read as a plain chain.
//
// The status speaks for a command when it is the last of its pipeline (any
// member, under pipefail), in the last list of the line, and not followed by
// an `||` that would succeed in its place. A line is masked when the status
// speaks for no real command at all, or when a test run or a build on it is
// one of those it does not speak for.
func maskedCheck(command string) (masker string, masked bool) {
	line := tools.ParseCommandLine(command)
	if line.Err != nil {
		return "", false
	}
	for _, kind := range []tools.UnsplitKind{tools.UnsplitSubstitution, tools.UnsplitControlFlow, tools.UnsplitGrouping,
		tools.UnsplitBackground, tools.UnsplitSyntax} {
		if line.Has(kind) {
			return "", false
		}
	}
	var top []*tools.SimpleCommand
	real, pipefail := false, false
	// pipefailAt is whether pipefail is on where each command starts: a
	// `set -o pipefail` counts from where it is, and `set +o pipefail`
	// switches it off again.
	pipefailAt := map[*tools.SimpleCommand]bool{}
	captured := map[string]bool{} // variables assigned from $?
	for _, c := range line.Commands {
		if c.Depth != 0 {
			continue
		}
		for _, w := range c.Assigns {
			if name, value, ok := strings.Cut(c.Text(w.Start, w.End), "="); ok && strings.Contains(value, "$?") {
				captured[name] = true
			}
		}
		if len(c.Words) == 0 {
			continue
		}
		name := c.Name()
		if name == "" {
			// A program named by an expansion: not something to reason about.
			return "", false
		}
		top = append(top, c)
		pipefailAt[c] = pipefail
		if !statusSaysNothing[name] {
			real = true
		}
		if name == "set" {
			pipefail = pipefailAfter(c, pipefail)
		}
	}
	if !real {
		return "", false
	}
	// A line that ends by handing on a status it kept on purpose, `exit
	// ${PIPESTATUS[0]}` or `status=$?; …; exit $status`, has the check's
	// status after all.
	if handsOnKeptStatus(top[len(top)-1], captured) {
		return "", false
	}
	// The last list of the line: `;` and a newline forget what came before.
	start := 0
	for i, c := range top[:len(top)-1] {
		if c.Next == ";" || c.Next == "\n" {
			start = i + 1
		}
	}
	last := top[start:]
	// Pipelines joined by && and ||, left to right. spoken holds the real
	// commands a status of 0 speaks for.
	spoken := map[*tools.SimpleCommand]bool{}
	joined := ""
	for i := 0; i < len(last); {
		j := i
		for j < len(last)-1 && (last[j].Next == "|" || last[j].Next == "|&") {
			j++
		}
		// A pipeline's status is its last command's, unless pipefail is set,
		// when any member's failure is the pipeline's.
		var speaks []*tools.SimpleCommand
		for k := i; k <= j; k++ {
			if (k == j || pipefailAt[last[i]]) && !statusSaysNothing[last[k].Name()] {
				speaks = append(speaks, last[k])
			}
		}
		if joined == "||" && len(speaks) == 0 {
			// `|| true`, `|| echo failed`: the list succeeds whatever came
			// before, so the status speaks for none of it.
			spoken = map[*tools.SimpleCommand]bool{}
		}
		for _, c := range speaks {
			spoken[c] = true
		}
		joined = last[j].Next
		i = j + 1
	}
	masked = len(spoken) == 0
	for _, c := range top {
		if !spoken[c] && checkLike(c) {
			masked = true
		}
	}
	if !masked {
		return "", false
	}
	return top[len(top)-1].Name(), true
}

// pipefailAfter is whether pipefail is on after a `set` command: `-o
// pipefail` (or `-euo pipefail`) switches it on, `+o pipefail` off, and
// anything else leaves it as it was.
func pipefailAfter(set *tools.SimpleCommand, on bool) bool {
	for i := 1; i < len(set.Words); i++ {
		if !set.Words[i].Literal || set.Words[i].Value != "pipefail" || !set.Words[i-1].Literal {
			continue
		}
		switch flags := set.Words[i-1].Value; {
		case strings.HasPrefix(flags, "-") && strings.HasSuffix(flags, "o"):
			on = true
		case strings.HasPrefix(flags, "+") && strings.HasSuffix(flags, "o"):
			on = false
		}
	}
	return on
}

// statusCarriers end a line with a status they are given rather than one of
// their own.
var statusCarriers = map[string]bool{"exit": true, "return": true, "test": true, "[": true}

// handsOnKeptStatus reports a final command that carries a kept status: one
// of statusCarriers whose arguments name $?, PIPESTATUS, or a variable that
// was assigned from $? earlier on the line.
func handsOnKeptStatus(c *tools.SimpleCommand, captured map[string]bool) bool {
	if !statusCarriers[c.Name()] {
		return false
	}
	for _, w := range c.Words[1:] {
		text := c.Text(w.Start, w.End)
		if strings.Contains(text, "$?") || strings.Contains(text, "PIPESTATUS") {
			return true
		}
		for name := range captured {
			if strings.Contains(text, "${"+name+"}") || strings.Contains(text, "${"+name+":") || refersTo(text, name) {
				return true
			}
		}
	}
	return false
}

// refersTo reports $name in text, not as the start of a longer name.
func refersTo(text, name string) bool {
	for i := strings.Index(text, "$"+name); i >= 0; {
		end := i + 1 + len(name)
		if end == len(text) || !isNameByte(text[end]) {
			return true
		}
		next := strings.Index(text[end:], "$"+name)
		if next < 0 {
			return false
		}
		i = end + next
	}
	return false
}

func isNameByte(b byte) bool {
	return b == '_' || b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9'
}

// commandLineOf is the command a bash call was asked to run.
func commandLineOf(call llm.Block) string {
	var args struct {
		Command string `json:"command"`
	}
	if json.Unmarshal(call.Input, &args) != nil {
		return ""
	}
	return args.Command
}

// shownCommand is a command on one line, bounded, for a notice.
func shownCommand(command string) string {
	command = strings.Join(strings.Fields(command), " ")
	if utf8.RuneCountInString(command) > verifyFinishPathRunes {
		command = string([]rune(command)[:verifyFinishPathRunes]) + "…"
	}
	return command
}
