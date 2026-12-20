package agent

import (
	"fmt"
	"path"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/yosukeno/pogo/llm"
)

// The completion audit: one reminder at the moment the model tries to finish,
// when this run changed files and ran nothing afterwards.
//
// A model that edits a file and stops has only its own word that the edit does
// what was asked. Self-correction without outside feedback does not work, and it
// works much better with a reliable check to run; so the one moment the host can
// usefully speak is the last one, when the change is made and nothing has looked
// at it yet.
//
// The trigger is two facts the host has, not a reading of the answer: a write or
// edit succeeded in this run, and no command has succeeded since. The text asks
// for an audit rather than "run the tests": treat completion as unproven, find
// evidence for each requirement, match the check to the claim, do not pass by
// editing the test, and say what could not be verified. The host adds what it
// knows for certain: which files changed and which of them are test files.
//
// It is a reminder and not a gate. Nothing is blocked, the answer is not parsed,
// and a model that answers "nothing here can be run, I re-read it" has done what
// was asked. A rule that a command must have run before a run may end both
// misfires (prose, notes, a config nobody can execute here) and stops nothing (a
// model can run `true`). It is sent once per run, and it tells the model to keep
// the check proportionate: models do what a notice says, and "verify" read
// without that limit turns into new tests nobody asked for.
//
// Sessions with no command tool are left alone: the trigger could never clear.
//
// "No command has succeeded since" means a command whose exit status is its
// own. `go test ./... | tail -5` and `python3 -m unittest; echo done` exit 0
// whatever the tests did, and one model wrote nearly every test run that way:
// such a line is not taken for a check that passed, and the notice says what
// was run and why it settled nothing (checkstatus.go).
//
// Two things hold it back, both measured on real runs. It is not sent where
// nothing near the change could be run as a check (runnablecheck.go): on a
// note or a stand-alone script it bought a re-reading and nothing else, every
// time. And it is not sent while a message from the user waits behind the run
// (Config.InputWaiting): the extra round made the person who had just written
// wait ten to twenty seconds longer for an answer to something else.

// commandTool is the tool whose successful result counts as "something was run".
const commandTool = "bash"

// verifyFinishMaxFiles bounds the file list in the notice; the count is still
// exact. verifyFinishPathRunes bounds one path.
const (
	verifyFinishMaxFiles  = 20
	verifyFinishPathRunes = 200
)

// verifyFinish is one run's record of what it changed and whether anything was
// run afterwards.
type verifyFinish struct {
	changed   []string // paths changed with write or edit in this run, in first-change order
	seen      map[string]bool
	unchecked []string // the ones changed since the last command that succeeded
	commands  int      // commands that succeeded in this run
	reminded  bool
	// masked counts the commands run since the last change whose exit status
	// was not the check's own (checkstatus.go); lastMasked is the newest of
	// them and masker the command whose status it was.
	masked     int
	lastMasked string
	masker     string
}

// observe records one batch in call order, which is the order the model meant:
// an edit followed by a command in the same batch has been run against, a
// command followed by an edit has not.
func (v *verifyFinish) observe(calls, results []llm.Block) {
	byID := make(map[string]llm.Block, len(results))
	failed := map[string]bool{}
	for _, r := range results {
		byID[r.ToolUseID] = r
		if r.IsError {
			failed[r.ToolUseID] = true
		}
	}
	for _, c := range calls {
		result, ok := byID[c.ID]
		if !ok {
			continue
		}
		if c.Name == commandTool {
			// A background launch is a receipt, not a result, and a timeout or a
			// non-zero exit checked nothing.
			if status := commandStatus(result); status == "exit 0" || status == "ran" {
				// A line whose status is `tail`'s or `echo`'s ran, and settled
				// nothing: it is remembered for the notice and not counted.
				if masker, masked := maskedCheck(commandLineOf(c)); masked {
					if len(v.unchecked) > 0 {
						v.masked++
						v.lastMasked, v.masker = commandLineOf(c), masker
					}
					continue
				}
				v.commands++
				v.unchecked = nil
				v.masked, v.lastMasked, v.masker = 0, "", ""
			}
			continue
		}
		p, ok := modifiedPath(c, failed)
		if !ok {
			continue
		}
		if !v.seen[p] {
			if v.seen == nil {
				v.seen = map[string]bool{}
			}
			v.seen[p] = true
			v.changed = append(v.changed, p)
		}
		if !slices.Contains(v.unchecked, p) {
			v.unchecked = append(v.unchecked, p)
		}
		// What ran before this change says nothing about it.
		v.masked, v.lastMasked, v.masker = 0, "", ""
	}
}

// notice returns the audit reminder, and false when there is nothing to say:
// nothing changed since the last successful command, or the reminder is spent.
// The caller marks it spent when it delivers it.
func (v *verifyFinish) notice() (string, bool) {
	if v.reminded || len(v.unchecked) == 0 {
		return "", false
	}
	var sb strings.Builder
	sb.WriteString(NoticePrefix + "Completion audit: you are about to finish, and this run changed files without " +
		"running anything afterwards. Before you finish, treat completion as not yet proven.\n" +
		"1. List the concrete requirements of the request, including every stated constraint, and for each one point " +
		"to evidence that it holds in the files as they are now.\n" +
		"2. Match the check to the claim. A narrow check does not support a broad claim, and a check that did not " +
		"cover a requirement is not evidence for it.\n" +
		"3. Do not make a check pass by editing the test or the check itself, unless changing it is what was asked.\n" +
		"4. Keep it proportionate. Run what the project already has that exercises the change (its tests, a build, " +
		"the command itself), or re-read what you wrote against the request when nothing can be run. Do not write " +
		"new tests for a small, reversible change, and once a check passes do not add more.\n" +
		"5. If something cannot be verified here, say so in your answer: what was not verified and why. If the task " +
		"cannot be done as asked, say that instead of working around it.\n\n" +
		"Facts recorded by the host for this run:\n")
	tests := 0
	fmt.Fprintf(&sb, "Files changed with write or edit (%d):\n", len(v.changed))
	for i, p := range v.changed {
		test := looksLikeTestFile(p)
		if test {
			tests++
		}
		if i >= verifyFinishMaxFiles {
			continue
		}
		sb.WriteString("- " + shownPath(p))
		if test {
			sb.WriteString(" (test file)")
		}
		sb.WriteString("\n")
	}
	if more := len(v.changed) - verifyFinishMaxFiles; more > 0 {
		fmt.Fprintf(&sb, "- and %d more\n", more)
	}
	switch tests {
	case 0:
		sb.WriteString("Test files among them, going by their names: none.\n")
	default:
		fmt.Fprintf(&sb, "Test files among them, going by their names: %d.\n", tests)
	}
	switch {
	case v.commands == 0 && v.masked > 0:
		sb.WriteString("No command whose exit status is a check's own has completed successfully in this run.\n")
	case v.commands == 0:
		sb.WriteString("No command has completed successfully in this run.\n")
	default:
		fmt.Fprintf(&sb, "Changed since the last command that completed successfully: %s.\n", shownPaths(v.unchecked))
	}
	if v.masked > 0 {
		// Something was run. Say so, and say why it settled nothing, or the
		// model is told it ran nothing right after running its tests.
		fmt.Fprintf(&sb, "Run since the last change, without settling it: %d command(s) whose exit status is not the check's "+
			"own. The most recent was `%s`: its exit status was that of `%s`, which runs after the check on that line, so "+
			"it is 0 whether the check passed or not. If you rely on that run, say in your answer what its output showed. "+
			"To put a check's result on record, run it so that its own exit status is the line's: nothing piped after it "+
			"and nothing chained after it with `;`, or `set -o pipefail` first.\n", v.masked, shownCommand(v.lastMasked), v.masker)
	}
	sb.WriteString("\nThis notice is sent once per run and blocks nothing. When you are done, give your final answer " +
		"in full, and say in it what you verified and what you did not. Do not answer with only an acknowledgement " +
		"or a pointer to an earlier message.")
	return sb.String(), true
}

// looksLikeTestFile reports whether a path is a test file by the naming
// conventions of the common toolchains. It reads the name only: the point is a
// fact the host can state without opening anything, and "by their names" is how
// the notice words it.
func looksLikeTestFile(p string) bool {
	p = strings.ToLower(strings.ReplaceAll(p, "\\", "/"))
	for _, dir := range strings.Split(path.Dir(p), "/") {
		switch dir {
		case "test", "tests", "__tests__", "spec", "specs", "e2e":
			return true
		}
	}
	base := path.Base(p)
	ext := path.Ext(base)
	stem := strings.TrimSuffix(base, ext)
	switch {
	case strings.HasSuffix(stem, "_test"), strings.HasSuffix(stem, "_spec"),
		strings.HasSuffix(stem, ".test"), strings.HasSuffix(stem, ".spec"),
		strings.HasPrefix(stem, "test_"):
		// foo_test.go, foo_spec.rb, foo.test.ts, foo.spec.js, test_foo.py
		return true
	case base == "conftest.py":
		return true
	}
	switch ext {
	case ".java", ".kt", ".cs", ".scala", ".groovy", ".swift", ".php":
		// FooTest.java, FooTests.cs, FooSpec.scala. The stem is lowered, so a
		// name that merely ends in these letters ("Latest.java") also matches;
		// the notice says the list goes by names.
		return strings.HasSuffix(stem, "test") || strings.HasSuffix(stem, "tests") || strings.HasSuffix(stem, "spec")
	}
	return false
}

func shownPath(p string) string {
	p = strings.Join(strings.Fields(p), " ")
	if utf8.RuneCountInString(p) > verifyFinishPathRunes {
		r := []rune(p)
		// The tail names the file; the head is the part worth losing.
		p = "…" + string(r[len(r)-verifyFinishPathRunes:])
	}
	return p
}

func shownPaths(paths []string) string {
	shown := make([]string, 0, len(paths))
	for i, p := range paths {
		if i >= verifyFinishMaxFiles {
			shown = append(shown, fmt.Sprintf("and %d more", len(paths)-verifyFinishMaxFiles))
			break
		}
		shown = append(shown, shownPath(p))
	}
	return strings.Join(shown, ", ")
}

// Reminders at the finish have a ceiling.
//
// The finish branch of the loop can ask for one more round for several
// reasons: an unsaved document, an unsettled task list, the completion audit
// above, a partial read behind a broad claim, a quotation that is not in the
// source, a citation that is wrong, a report that repeats a read. Each is right
// on its own. Together they can keep a finished answer going round after round,
// and more than three or four instructions injected into one ending start to
// contradict each other.
//
// So: one reminder per attempt to finish (each one sends the loop round again
// before the next is considered), in the fixed order they stand in the loop, and
// at most maxFinishReminders in one run. After that the answer stands as given.
//
// The count is of reminders, not of the rounds the model then chooses to spend
// acting on one. The notice for an empty reply and the tool-protocol correction
// are not in it: they answer a reply that is not an answer at all, and each is
// already limited to once per run. Nor are the optional reviewer's findings
// (finishreview.go): it is limited to its own two rounds, and it is there
// because someone turned it on.
const maxFinishReminders = 3

// finishReminders is how many reminders one run has been given at its finish.
type finishReminders struct{ sent int }

// room reports whether this run may be given another.
func (f *finishReminders) room() bool { return f.sent < maxFinishReminders }

// completionAuditCheck is the completion audit: this run changed files and ran
// nothing since. After the task list, whose settling can itself be the missing
// work; before the checks on the answer's text, which belong on the answer
// given after any verification. Only where there is a turn and a budget left
// to act on it, so that a finished answer is never turned into a budget
// failure. Not while a message from the user waits behind this run, which the
// audit would keep waiting, and not where nothing near the change could be run
// as a check.
func completionAuditCheck(a *Agent, f *finishAttempt) (string, finishStep) {
	if !a.verifyFinish || f.stop != llm.StopEndTurn || f.repairing ||
		!a.hasTurnCapacity(f.turn+1) || !a.hasSchema(commandTool) {
		return "", finishPass
	}
	v := &f.run.verify
	notice, ok := v.notice()
	if !ok || a.someoneWaiting() || !runnableCheckNear(a.cwd, v.unchecked) {
		return "", finishPass
	}
	if reason, _ := a.checkBudgets(); reason != "" {
		return "", finishPass
	}
	v.reminded = true
	return notice, finishAgain
}
