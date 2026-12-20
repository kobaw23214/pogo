package agent

import (
	"fmt"
	"os"
	"runtime"
	"strings"
	"time"
)

// SystemPrompt builds the system prompt: a short role statement plus the
// environment facts the model cannot discover without spending a tool call.
// Kept deliberately short. Long prompts crowd out the actual task. Both system
// prompts and tool schemas cost tokens on every single turn. Tool schemas are
// ~5.8x larger than system prompts and should be optimized first.
//
// sections are appended verbatim, for things this package should not know how to
// build. skills.PromptSection is the first of them; keeping it a plain string is
// what keeps the agent package unaware that skills exist.
func SystemPrompt(cwd string, sections ...string) string {
	labeled := make([]PromptPart, len(sections))
	for i, s := range sections {
		labeled[i] = PromptPart{Key: PromptPartOther, Text: s}
	}
	return JoinPromptParts(SystemPromptParts(cwd, labeled...))
}

// PromptPart is one labeled share of a system prompt, kept so the fixed
// per-request cost can be itemized (see OverheadBreakdown). Text is exactly
// the bytes the part contributes, so the parts of a prompt concatenate to it.
// Key is a stable identifier that interfaces localize.
type PromptPart struct {
	Key  string
	Text string
}

// Stable prompt part keys. The first group is what SystemPromptParts and the
// web host label; the second is what the agent appends itself (mcpguide.go).
const (
	PromptPartBase      = "base"
	PromptPartProject   = "project"
	PromptPartUI        = "ui"
	PromptPartSkills    = "skills"
	PromptPartMemory    = "memory"
	PromptPartCitations = "citations"
	PromptPartAgent     = "agent"
	PromptPartRuntime   = "runtime"
	PromptPartOther     = "other"

	PromptPartMCPDeferred = "mcp_deferred"
	PromptPartSkillTools  = "skill_tools"

	// What a host attaches to one tool (ToolPrompt).
	PromptPartWebService = "web_service"
)

// ToolPrompt is guidance that belongs to one tool and is too long for that
// tool's description. The agent sends the part only while the tool is
// declared to the model (see systemPromptHints), so a session is never told
// the rules of a tool it cannot call, and does not pay for them on every
// request either.
type ToolPrompt struct {
	// Tool is the tool's registered name.
	Tool string
	// Also names further tools any one of which also makes the part apply:
	// guidance about a kind of result more than one tool produces. The part
	// is sent once however many of them are declared.
	Also []string
	Part PromptPart
}

// JoinPromptParts is the prompt a list of parts describes.
func JoinPromptParts(parts []PromptPart) string {
	var b strings.Builder
	for _, p := range parts {
		b.WriteString(p.Text)
	}
	return b.String()
}

// SystemPromptParts is SystemPrompt with its labeled shares: the role and
// environment, the project conventions file, then each non-empty section in
// order. JoinPromptParts of the result is byte-for-byte SystemPrompt of the
// same texts; empty sections contribute nothing and get no part.
//
// That edit is preferred over write is not said here: write's declaration
// says it, with why (tools/write.go), and only a conversation that has write
// has the choice to make.
func SystemPromptParts(cwd string, sections ...PromptPart) []PromptPart {
	var b strings.Builder
	b.WriteString(`You are pogo. Use the available tools to carry out requested actions.
When reporting a tool action, say it started or completed only after the tool confirms that state.

Read files before changing them.
For files under the current working directory, use relative paths by default.
Keep explicit paths required by the user, a tool or a skill. Never guess an absolute path.
Verify with the project's build, tests or lint when available.

Each tool call is a round trip, so make independent calls together in one message.
Anything whose arguments depend on another call's output has to wait for it.

Be concise and answer in the user's language, with enough detail for the requested
deliverable. Your final answer must stand on its own: include the requested report
or result, or a direct link to an artifact you actually saved. An earlier progress
message or "see above" is not the final deliverable. Summarize code changes and
checks without repeating the diff.

Reuse successful results already obtained. Repeat a call only for a stated need,
such as a changed scope or a required freshness check. A tool failure is evidence:
read it and choose a justified next step; do not blindly retry or replay a call
that may have side effects. Respect the user's total sample, page, cost and action
limits across the task, including retries. When a limit or unsupported scope
prevents more evidence, report the gap instead of silently widening the request.
Edit in place. Ordinary edits need no Git steps or suggestions. Delete files
or work outside the working directory only if asked.

Mid-run input supplements work unless it cancels or replaces it. Answer questions,
apply corrections, then resume unfinished work.
`)
	// The batching paragraph is about the loop, which is why it is here and not in a
	// tool description: it is the one instruction that no single tool owns, and a
	// session's tools can all be present without anything telling the model that a
	// turn may carry more than one call. What belongs to a tool stays with the tool —
	// read's paths, and bash's non-persistent shell, are documented on those two and
	// nowhere else, so a session without them is never told about them.
	//
	// Costed rather than assumed, because this file's own header says tool schemas
	// are ~5.8x the system prompt and are what to optimise first: the paragraph is
	// 226 bytes on a prompt of ~1.1KB, against 4785 bytes of schemas. Three sentences
	// is the budget; the third one exists because "batch everything" is worse advice
	// than none — a call whose arguments come from another call's output cannot be
	// batched, and a model that tries produces a turn's worth of wrong arguments.
	//
	// Nothing here mentions the task list on purpose. That guidance lives in the
	// todo tool's own description, which is loaded only when the tool is registered
	// — so a subagent child, which does not get the tool, is never told to keep a
	// list it has no way to write. A line here would have to be made conditional on
	// the registry, which this function deliberately knows nothing about.
	fmt.Fprintf(&b, "\n<env>\nworking directory: %s\nplatform: %s/%s\ndate: %s\n",
		cwd, runtime.GOOS, runtime.GOARCH, time.Now().Format("2006-01-02"))
	if shell := os.Getenv("SHELL"); shell != "" {
		fmt.Fprintf(&b, "shell: %s\n", shell)
	}
	b.WriteString("</env>\n")
	parts := []PromptPart{{Key: PromptPartBase, Text: b.String()}}

	// Project conventions, same idea as pi reading AGENTS.md: the first of the
	// two names that exists in the working directory, up to a limit and marked as
	// what it is. See project_instructions.go for the limit, the marking, and why
	// nothing in the file can widen what the session is permitted to do.
	var budget ProjectInstructionBudget
	for _, name := range projectInstructionNames {
		text, found := budget.Load(cwd, name)
		if !found {
			continue
		}
		if text != "" {
			parts = append(parts, PromptPart{Key: PromptPartProject, Text: text})
		}
		break
	}

	for _, s := range sections {
		if text := strings.TrimSpace(s.Text); text != "" {
			key := s.Key
			if key == "" {
				key = PromptPartOther
			}
			parts = append(parts, PromptPart{Key: key, Text: "\n" + text + "\n"})
		}
	}
	return parts
}

// labeledSystemPrompt keeps a caller's labels only when they describe this
// exact prompt. Anything else, including no labels at all, is one base part:
// a stale label must never itemize text it does not cover.
func labeledSystemPrompt(prompt string, parts []PromptPart) []PromptPart {
	if len(parts) > 0 && JoinPromptParts(parts) == prompt {
		out := make([]PromptPart, 0, len(parts))
		for _, p := range parts {
			if p.Text != "" {
				out = append(out, p)
			}
		}
		return out
	}
	if prompt == "" {
		return nil
	}
	return []PromptPart{{Key: PromptPartBase, Text: prompt}}
}
