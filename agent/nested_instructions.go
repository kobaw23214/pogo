package agent

import (
	"encoding/json"
	"path/filepath"
	"strings"

	"github.com/yosukeno/pogo/llm"
)

// Instruction files in subdirectories, loaded when the work gets there. A
// trial (Experiments.NestedInstructions), off by default.
//
// # What it is
//
// The instruction file at the top of the working directory is part of the
// system prompt (project_instructions.go). A large repository also keeps such
// files further down — web/ui/AGENTS.md saying how the front end is built and
// tested — and those say nothing until someone reads them. Loading all of them
// up front is the wrong answer: most are about parts of the tree the task
// never touches, and the system prompt is paid for on every request.
//
// So they are loaded when the agent first reads or writes a file under the
// directory that holds one: every directory between the working directory and
// the file, outermost first, the same two names in the same order as at the
// top. Each file is given once.
//
// # How it reaches the model
//
// At the end of the result of the call that got there, in the copy the model
// reads — after the file's contents for a read, after the confirmation for a
// write. Not as a message of its own: a message from the host that arrives
// after tool results is the last thing in the request, and a model answers the
// last thing it reads (the lesson of runtime_prompt.go). In the result it is
// read as part of what the call found, which is what it is.
//
// It is rendered exactly as the top-level file is: named, with where it is,
// said to come with the workspace and to change nothing about what is
// permitted, inside its own element, cut on a line boundary with the rest
// pointed to. It has to resolve inside the working directory; a link out of it
// is treated as absent. All of them together are bounded by
// nestedInstructionTotal.
//
// # What a trial leaves undone
//
//   - A first touch that is a write learns the rules from the write's result,
//     which is after that write. Reading first is the common order, and a
//     refusal that forced it would be a policy, not a trial.
//   - The file is given with one result, and a result can be cleared from the
//     model's view when it is old (contextedit.go) or shortened when it is
//     large. A file whose result has been cleared is given again at the next
//     touch; one that was shortened away is not noticed.
//   - A compaction replaces the results that carried the files. They are given
//     again at the next touch rather than carried across.
type nestedInstructions struct {
	// given maps an instruction file, as a slash-separated path from the
	// working directory, to the id of the call whose result carried it. A
	// file that exists but is empty is recorded too, so it is not read again.
	given map[string]string
	// budget is what is left of nestedInstructionTotal.
	budget ProjectInstructionBudget
}

// nestedInstructionTotal bounds the nested instruction files of one
// conversation, between compactions. Half of what the files at the top may
// take: these arrive in the middle of the work, on top of whatever the call
// that brought them returned.
const nestedInstructionTotal = 16 << 10

// nestedInstructionsFor is what to add to the result of a successful call:
// the instruction files of the directories its paths are under that the
// conversation does not hold yet, or "".
func (a *Agent) nestedInstructionsFor(call llm.Block, args json.RawMessage) string {
	if !a.experiments.NestedInstructions || a.cwd == "" {
		return ""
	}
	switch call.Name {
	case "read", "write", "edit":
	default:
		return ""
	}
	var in struct {
		Path  string   `json:"path"`
		Paths []string `json:"paths"`
	}
	if json.Unmarshal(args, &in) != nil {
		return ""
	}
	var out strings.Builder
	for _, path := range append([]string{in.Path}, in.Paths...) {
		for _, dir := range dirsBelow(a.cwd, path) {
			for _, name := range projectInstructionNames {
				file := dir + "/" + name
				if id, held := a.nested.given[file]; held && (id == call.ID || !a.cleared[id]) {
					// Already in view (or found empty). The first name that
					// exists is the directory's file, as at the top.
					break
				}
				a.nested.budget.total = nestedInstructionTotal
				text, found := a.nested.budget.Load(a.cwd, filepath.FromSlash(file))
				if !found {
					continue
				}
				if a.nested.given == nil {
					a.nested.given = map[string]string{}
				}
				a.nested.given[file] = call.ID
				if text != "" {
					out.WriteString("\n\nThis call reached " + dir + "/, which has instructions of its own.")
					out.WriteString(text)
				}
				break
			}
		}
	}
	return strings.TrimRight(out.String(), "\n")
}

// dirsBelow lists the directories between the working directory and the file
// at path, outermost first and without the working directory itself, as
// slash-separated paths from it. A path outside the working directory has none.
func dirsBelow(cwd, path string) []string {
	if strings.TrimSpace(path) == "" {
		return nil
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(cwd, path)
	}
	rel, err := filepath.Rel(filepath.Clean(cwd), filepath.Dir(filepath.Clean(path)))
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return nil
	}
	parts := strings.Split(filepath.ToSlash(rel), "/")
	dirs := make([]string, 0, len(parts))
	for i := range parts {
		dirs = append(dirs, strings.Join(parts[:i+1], "/"))
	}
	return dirs
}

// resetNestedInstructions forgets what was given. For whoever replaces the
// history: the results that carried the files are gone with it.
func (a *Agent) resetNestedInstructions() { a.nested = nestedInstructions{} }
