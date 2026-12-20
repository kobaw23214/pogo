package tagfence

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// How the content of an element is kept from closing it.
const (
	// held: the content goes through a Fence of this package.
	held = "held"
	// pattern: the content goes through a pattern of the file's own that
	// does what a Fence does (the workspace's instruction file, which came
	// first).
	pattern = "pattern"
	// escaped: every angle bracket in the content is escaped, by
	// html.EscapeString, an escapeXML of the package's own, or a replacer
	// that the host reverses when it reads the text back.
	escaped = "escaped"
	// encoded: the content is written with encoding/json, which escapes
	// angle brackets.
	encoded = "encoded"
	// hostText: the host wrote the content itself; nothing in it comes from
	// a model, a tool or a file.
	hostText = "host text"
	// names: the string only names the element — in an instruction, a
	// comment for the model, or a parser that looks for it — and wraps
	// nothing.
	names = "names it"
	// wire: the element belongs to a tool-call protocol or to a page the
	// host serves, not to a prompt's framing of data.
	wire = "wire"
	// open: the content is not held. Each of these says why it is left so.
	open = "open"
)

// elements records, for every string in the scanned packages that holds a
// closing tag, how that element's content is kept from closing it.
//
// It is a list to be read as much as a check. Adding an element to a prompt is
// one line of code, and whether its content can end it early is a question
// that line does not ask. The test below does: a closing tag in a string this
// table does not know fails, and the fix is an entry here that says which of
// the kinds above applies — after looking at where the content comes from.
var elements = map[string]map[string]string{
	"agent/compact.go": {
		"transcript":       held,
		"previous-summary": held,
		"compaction-focus": held,
		// The message a compaction leaves. The host reads <summary> and
		// <original_request> back out of it by these tags (previousSummary,
		// pinRequest), so holding their content needs the reader changed with
		// it; the content is the person's own first message and a summary a
		// model wrote.
		"original_request": open,
		"summary":          open,
	},
	"agent/compact_inplace.go": {"compaction-focus": held},
	// The same message as compact.go leaves, for a compaction of one part.
	"agent/compact_at.go": {"summary": open},
	"agent/compact_rehydrate.go": {
		"message":       escaped,
		"user_messages": escaped,
		// Read back by the host like <summary> above; the plan is one a
		// person approved.
		"restored_state":   open,
		"approved_plan":    open,
		"original_request": names,
		"summary":          names,
	},
	"agent/context_details.go": {"skill": names, "name": names, "description": names, "location": names},
	// The one element whose tag is written with a format verb: its name is a
	// constant of that file.
	"agent/project_instructions.go":     {"%s": pattern},
	"agent/prompt.go":                   {"env": hostText},
	"agent/retired_background_skill.go": {"skill": names},
	"agent/runtime_prompt.go":           {"env": names},

	"llm/compaction.go":           {"summary": names},
	"llm/toolprotocol.go":         {"tool_call": wire, "tool_action": wire, "function_calls": wire, "invoke": wire, "parameter": wire, "tool_result": encoded},
	"llm/toolprotocol_preview.go": {"tool_call": wire, "invoke": wire, "parameter": wire, "parameters": wire},
	"llm/toolprotocol_qwen.go":    {"function": wire, "invoke": wire, "parameter": wire, "think": wire},
	"llm/toolprotocol_xml.go":     {"tool_call": wire},

	"memory/prompt.go": {"memory": escaped, "directory": escaped},

	// The catalogue escapes every field. The same file also puts the text of
	// a loaded Skill inside <skill> as it is, and the host reads that block
	// back by its closing tag (agent/retired_background_skill.go,
	// agent/context_details.go): holding it needs the readers changed too.
	"skills/prompt.go":        {"available_skills": escaped, "skill": open, "name": escaped, "description": escaped, "location": escaped, "revision": escaped},
	"skills/starter_parts.go": {"page-element": names},

	// The report tool's parameter says where a report goes in the template
	// (<main> to </main>), and a check that a whole page reaches </html>:
	// both only name the elements.
	"tools/report_page.go":    {"main": names, "html": names},
	"tools/subagent.go":       {"your-role": hostText, "your-directory": hostText},
	"tools/subagent_store.go": {"continued-task": hostText},

	"web/agent_workflow_resources.go": {"bound_skill": held, "bound_shortcut": held},
	"web/assistant.go":                {"task-notification": encoded},
	"web/background.go":               {"task-notification": held},
	"web/diagram_repair.go":           {"drawing_block": held, "problem": held},
	"web/dive_semantic.go":            {"earlier": encoded},
	"web/followups.go":                {"chat_history": held},
	"web/html_preview_live.go":        {"script": wire},
	"web/memory_consolidate.go":       {"memory": held, "transcript": held},
	"web/memory_distill.go":           {"memory_index": held, "chat_history": held},
	"web/panel_compat.go":             {"script": wire},
	"web/recap.go":                    {"chat_history": held, "outcome": held},
	"web/room_log.go":                 {"msg": escaped, "agent": escaped, "imported": escaped, "you_said": escaped, "room_events": escaped},
	"web/sentinel_wake.go":            {"sentinel_observations": encoded},
	"web/server.go":                   {"body": wire, "code": wire, "h1": wire, "p": wire, "pre": wire, "title": wire},
	"web/sessionmd.go":                {"details": wire, "summary": wire},
	"web/sessionmd_import.go":         {"details": wire},
	"web/shell_job_notifications.go":  {"task-notification": encoded},
	"web/side_question.go":            {"progress": held, "earlier": held, "side_question": held},
	"web/super_assistant_work.go":     {"task-notification": encoded},
	// A report page's title, written into the template with html.EscapeString.
	"web/super_report_page.go": {"title": escaped},
	"web/user_input_store.go":  {"task-notification": encoded},
	"web/web_units_wake.go":    {"task-notification": encoded},
}

// roots are the packages whose strings can reach a model, relative to this
// package's directory.
var roots = []string{"../../agent", "../../llm", "../../memory", "../../session", "../../skills", "../../tools", "../../web"}

// closingTag also takes a tag whose name is a format verb ("</%s>"), so that an
// element built that way is on the list like the rest.
var closingTag = regexp.MustCompile(`</([A-Za-z][A-Za-z0-9_-]*|%[a-z])\s*>`)

// found is every closing tag in a string literal of the scanned packages, as
// file -> element name (lower case).
func found(t *testing.T) map[string]map[string]bool {
	t.Helper()
	out := map[string]map[string]bool{}
	for _, root := range roots {
		err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				switch d.Name() {
				case "ui", "node_modules", "testdata", "dist":
					return filepath.SkipDir
				}
				return nil
			}
			if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.SkipObjectResolution)
			if err != nil {
				// A file that does not parse is someone's work in progress, and
				// the build says so better than this test would.
				return nil
			}
			rel := filepath.ToSlash(strings.TrimPrefix(filepath.ToSlash(path), "../../"))
			ast.Inspect(file, func(n ast.Node) bool {
				lit, ok := n.(*ast.BasicLit)
				if !ok || lit.Kind != token.STRING {
					return true
				}
				text, err := strconv.Unquote(lit.Value)
				if err != nil {
					return true
				}
				for _, m := range closingTag.FindAllStringSubmatch(text, -1) {
					if out[rel] == nil {
						out[rel] = map[string]bool{}
					}
					out[rel][strings.ToLower(m[1])] = true
				}
				return true
			})
			return nil
		})
		if err != nil {
			t.Fatalf("scanning %s: %v", root, err)
		}
	}
	return out
}

func TestEveryElementInAPromptIsAccountedFor(t *testing.T) {
	got := found(t)
	var missing, stale []string
	for file, tags := range got {
		for tag := range tags {
			if _, ok := elements[file][tag]; !ok {
				missing = append(missing, fmt.Sprintf("%s: </%s>", file, tag))
			}
		}
	}
	for file, tags := range elements {
		for tag := range tags {
			if !got[file][tag] {
				stale = append(stale, fmt.Sprintf("%s: </%s>", file, tag))
			}
		}
	}
	sort.Strings(missing)
	sort.Strings(stale)
	if len(missing) > 0 {
		t.Errorf("these strings close an element this package's inventory does not know:\n  %s\n\n"+
			"If the element wraps text that a model, a tool, a file or a page could have written, that text can end the element "+
			"early unless something holds it: put it through a tagfence.Fence (or write it with encoding/json). Then record the "+
			"element in the elements table in internal/tagfence/inventory_test.go with the kind that applies; the kinds are "+
			"explained at the top of that file.", strings.Join(missing, "\n  "))
	}
	if len(stale) > 0 {
		t.Errorf("the elements table lists elements that are no longer in the code; remove them:\n  %s", strings.Join(stale, "\n  "))
	}
}

// The kinds are a closed set: a typo in the table must not read as a new one.
func TestTheInventoryUsesKnownKinds(t *testing.T) {
	known := map[string]bool{held: true, pattern: true, escaped: true, encoded: true, hostText: true, names: true, wire: true, open: true}
	for file, tags := range elements {
		for tag, kind := range tags {
			if !known[kind] {
				t.Errorf("%s: </%s> is recorded as %q, which is not a kind", file, tag, kind)
			}
		}
	}
}
