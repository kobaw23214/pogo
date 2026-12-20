package tools

import (
	"fmt"
	"strings"
)

// A call to a tool the conversation does not have (2026-12-04).
//
// Models call tools they were never given. On server 24 an Agent with write
// and without bash was asked for an HTML page; its model ran `mkdir -p` for
// the page's folder first — the habit of every harness whose shell tool is
// called bash — and read only `Tool "bash" not found`. That says neither that
// this is how the Agent was set up nor what to do instead, and the page drew
// the step as a failed command in red, which read as a fault. The model now
// reads why, what does the same job here, and what to tell the user; the
// result carries MissingToolDetails so the page can say it in one line.
//
// The text is sent only after such a call, so it costs nothing on any other
// request: what a conversation is told on every request about the tools it
// does not have stays nothing (rules follow the tool).

// MissingToolDetails is the receipt of a call to a tool this conversation does
// not have: nothing ran. Reason is one of the MissingTool* values; the pages
// word it (web/ui agent/toolPresentation.ts).
type MissingToolDetails struct {
	Reason string `json:"missing_tool"`
}

const (
	// MissingToolNotEnabled is a tool the host has for this conversation that
	// the Agent's tool selection leaves out: its settings can turn it on.
	MissingToolNotEnabled = "not_enabled"
	// MissingToolUnavailable is one of pogo's tools that this conversation
	// cannot have whatever its Agent selects: a read-only conversation or
	// subagent, one where commands cannot run, a capability the deployment
	// has not configured, or one only a sentinel's event batch gets.
	MissingToolUnavailable = "unavailable"
	// MissingToolRetired is a tool that was retired (RetiredToolNotice).
	MissingToolRetired = "retired"
	// MissingToolUnknown is a name no tool of pogo's has.
	MissingToolUnknown = "unknown"
)

// MissingTool is what a call to name reads when this registry has no tool of
// that name, and the receipt that goes with it.
func (r *Registry) MissingTool(name string) (string, MissingToolDetails) {
	if notice, retired := RetiredToolNotice(name); retired {
		return notice, MissingToolDetails{Reason: MissingToolRetired}
	}
	reason := MissingToolUnknown
	switch {
	case r.withheldBySelection(name):
		reason = MissingToolNotEnabled
	case knownToolName(name):
		reason = MissingToolUnavailable
	}
	var b strings.Builder
	switch reason {
	case MissingToolNotEnabled:
		fmt.Fprintf(&b, "The %s tool is not enabled for this Agent, so this call did nothing", name)
	case MissingToolUnavailable:
		fmt.Fprintf(&b, "The %s tool is not available in this conversation, so this call did nothing", name)
	default:
		fmt.Fprintf(&b, "There is no tool named %q in this conversation, so this call did nothing", name)
	}
	b.WriteString("; do not call it again unless it appears among your tools.")
	if instead := r.missingToolAlternatives(name); instead != "" {
		b.WriteString(" Instead: " + instead + ".")
	}
	if reason == MissingToolNotEnabled {
		// The settings list bash, not what comes with it (BuiltinSelected).
		setting := name
		if commandToolName(name) {
			setting = "bash"
		}
		if setting == name {
			fmt.Fprintf(&b, " If the task cannot be done without %s, say so in your answer: the user can turn it on in this Agent's settings.", name)
		} else {
			fmt.Fprintf(&b, " If the task cannot be done without it, say so in your answer: it comes with %s, which the user can turn on in this Agent's settings.", setting)
		}
	}
	return b.String(), MissingToolDetails{Reason: reason}
}

// withheldBySelection reports a tool the host issued for this conversation
// (nativeTools keeps every one, the withheld ones included) that is not in it
// because the Agent's selection leaves it out. The two the host leaves out
// for another reason are not: commands where the conversation may run none,
// and the decision verb only a sentinel's event batch has.
func (r *Registry) withheldBySelection(name string) bool {
	if _, here := r.byName[name]; here {
		return false
	}
	if _, issued := r.nativeTools[name]; !issued {
		return false
	}
	switch {
	case name == WatchDecideName:
		return false
	case commandToolName(name) && r.commandScope.Refuses():
		return false
	}
	return true
}

// commandToolName is the command tool and what comes with it (BuiltinSelected).
func commandToolName(name string) bool {
	return name == "bash" || name == ShellDescribeName || name == ProjectGitName || hostShellJobName(name)
}

// knownToolName reports a name that is one of pogo's own tools, whether or not
// this conversation has it.
func knownToolName(name string) bool {
	return BuiltinNameSet()[name] || hostReservedName(name) || hostPolicyName(name) || hostSkillAuthorName(name) || name == MCPDescribeName
}

// missingToolAlternatives names the tools of this conversation that do what a
// call to name was most likely for, as a clause; "" when there are none.
// Only tools the registry has are named.
func (r *Registry) missingToolAlternatives(name string) string {
	has := func(tool string) bool { _, ok := r.byName[tool]; return ok }
	var parts []string
	switch {
	case name == "bash" || hostShellJobName(name):
		// The call on server 24 was a mkdir before a write: write makes the
		// folders a file needs (Write.Execute), so nothing has to come first.
		// (project_git commits; nothing here does that instead.)
		if has("write") {
			parts = append(parts, "write creates a file together with any missing directories, so no mkdir is needed")
		}
		if has("edit") {
			parts = append(parts, "edit changes part of a file")
		}
		var look []string
		for _, tool := range []string{"read", "ls", "find", "grep"} {
			if has(tool) {
				look = append(look, tool)
			}
		}
		switch len(look) {
		case 0:
		case 1:
			parts = append(parts, look[0]+" looks at files")
		default:
			parts = append(parts, joinNames(look)+" look at files")
		}
	case name == "write":
		if has("edit") {
			parts = append(parts, "edit changes part of an existing file")
		}
	case name == "browser":
		if has(WebFetchName) {
			parts = append(parts, WebFetchName+" reads the text of a public page")
		}
	}
	return strings.Join(parts, "; ")
}

// joinNames is "a", "a and b", "a, b and c".
func joinNames(names []string) string {
	if len(names) < 2 {
		return strings.Join(names, "")
	}
	return strings.Join(names[:len(names)-1], ", ") + " and " + names[len(names)-1]
}
