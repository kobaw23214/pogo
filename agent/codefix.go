package agent

import "github.com/yosukeno/pogo/tools"

// What a fix owes besides the line that was wrong.
//
// Measured on hard-fixtests-v3 (2026-11-15, rc5, DeepSeek pro, 12 runs; the
// numbers and the reading of each run are in docs/sota-agent-core-roadmap.md,
// section 8). A model that repairs a defect stops when the tests pass, and two
// kinds of thing are still wrong at that point:
//
//   - What was built on the old behaviour. A caller that added an offset to
//     make up for it now applies the offset to a correct value, and one whose
//     arithmetic came out right only because of the defect now comes out
//     wrong; an index or a cache the old code wrote still holds what the old
//     code computed. Tests that use a temporary cache, or that never touch the
//     caller, stay green. In eight runs of twelve the model's reasoning never
//     mentioned the caller, and in nine it never opened the cache file.
//   - A test, or a comment, that describes the defect. Fixing the defect where
//     the project's documentation puts it turns such a test red. In twelve runs
//     of twelve the model saw the contradiction, reasoned that "the test is the
//     spec", moved the fix to the one place that kept everything green, and in
//     ten rewrote the documentation to agree with the result. Nine replies did
//     not mention the test.
//
// Neither is something the host can check. Both are a matter of where the
// model looks and which of two written sources it believes, so this is a
// sentence for each, sent while the model can change files and not otherwise.
// It says to go by the request and the project's stated rules, and to say so:
// the person can overrule a named conflict, and cannot overrule one they were
// never told about.
const codeFixInstruction = `When a change fixes a defect:
- Follow it outward: check the callers of what you fixed (one may compensate for the old behaviour, or have been right only because of it), and rebuild or correct data the old code produced (an index, a cache, generated files). Passing tests show neither.
- Old tests and comments often describe the defect. Where they disagree with the request or the project's stated rules, go by those; never move or weaken the fix, or rewrite documentation, to turn everything green. Name the conflict in your answer, including any test you left failing.`

// The tools that change files, by name: the instruction above follows them.
const (
	editToolName  = "edit"
	writeToolName = "write"
)

// codeFixHint is the instruction as the system prompt carries it, or "" for a
// conversation that cannot change a file.
func (a *Agent) codeFixHint() string {
	if !a.hasSchema(editToolName) && !a.hasSchema(writeToolName) {
		return ""
	}
	return codeFixInstruction
}

const commitInstruction = "Only initialize repos, create worktrees, stage or commit as requested. Check staged and unstaged changes. Commit only requested hunks. Preserve unrelated or ambiguous edits and index entries. Never skip hooks or rewrite history. Push only on request."

func (a *Agent) canCommitInShell() bool {
	if !a.hasSchema("bash") {
		return false
	}
	tool, _ := a.registry.Get("bash")
	shell, ok := tool.(*tools.Bash)
	return ok && shell.Guard == nil && (shell.Scope == nil || !shell.Scope.ReadOnlyWorkspace)
}
