package analyze

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/yosukeno/pogo/agent"
	"github.com/yosukeno/pogo/llm"
)

// A baseline of tool errors: how often each tool's calls fail, for each model,
// and in which way.
//
// The number that matters when a tool's declaration is rewritten, shortened or
// merged with another is whether models still call it correctly, and the only
// place that is recorded is the transcripts: every failed call is a tool_result
// with is_error set and a text the model was given. This report counts them.
//
// # Kinds
//
// "The call failed" covers things with nothing in common: a model that wrote
// arguments the schema rejects is a problem with the declaration; a command
// that exited 1 is a Tuesday. So each error is sorted into a kind, by the text
// the harness itself writes for it. Those texts are fixed strings in the loop,
// the gate and the tools (the sources are named beside each matcher below),
// which is what makes the sorting exact for everything but the last kind:
//
//   - invalid_args: the arguments were not valid JSON or did not fit the schema.
//     The declaration's fault, or the model's; the kind a rewrite moves.
//   - truncated_call: the reply hit its output limit, so the call's arguments
//     may be cut off and nothing was run.
//   - unknown_tool: the model named a tool that is not declared.
//   - denied: a person or the policy refused the call, or nobody answered.
//   - timeout: the call ran out of its time limit.
//   - sandbox: the command ran and the sandbox stopped what it tried to do.
//   - aborted: the run was stopped while the call was pending or running.
//   - tool_failed: everything else — the tool ran and reported failure.
//
// One refusal cannot be recognised: a person who rejects a call may type their
// own reason, and then the result is their words and nothing else. Those land
// in tool_failed.
//
// # What is read
//
// Tool names, the error flag, and the text of failed results — the last only
// to sort it into a kind. No text is kept or printed.

// The kinds an error is sorted into.
const (
	ToolErrorInvalidArgs   = "invalid_args"
	ToolErrorTruncatedCall = "truncated_call"
	ToolErrorUnknownTool   = "unknown_tool"
	ToolErrorDenied        = "denied"
	ToolErrorTimeout       = "timeout"
	ToolErrorSandbox       = "sandbox"
	ToolErrorAborted       = "aborted"
	ToolErrorFailed        = "tool_failed"
)

// ClassifyToolError sorts the text of a failed tool result into a kind.
func ClassifyToolError(text string) string {
	// The model-facing text of a result starts with its citation stamp.
	text = strings.TrimSpace(agent.StripCiteHeader(text))

	// agent/loop.go, review: calls that were settled without running.
	switch {
	case strings.HasPrefix(text, `Tool call "`) && strings.Contains(text, `" was not executed: the response hit the output token limit`):
		return ToolErrorTruncatedCall
	case strings.HasPrefix(text, `Tool call "`) && strings.Contains(text, `" was not executed: the batch spent its whole approval budget`):
		return ToolErrorDenied
	case strings.HasPrefix(text, `Tool "`) && strings.HasSuffix(text, `" not found`),
		// tools/missing_tool.go since 2026-12-04: why the conversation has no
		// such tool, and what to use instead; a retired one says what replaced it.
		strings.HasPrefix(text, "The ") && (strings.Contains(text, " tool is not enabled for this Agent, so this call did nothing;") ||
			strings.Contains(text, " tool is not available in this conversation, so this call did nothing;") ||
			strings.Contains(text, " tool has been retired; this call did nothing.")),
		strings.HasPrefix(text, `There is no tool named "`) && strings.Contains(text, `" in this conversation, so this call did nothing;`):
		return ToolErrorUnknownTool
	case strings.HasPrefix(text, `Tool "`) && strings.Contains(text, `" was not executed: `):
		// Invalid JSON and a schema mismatch share the prefix; both are the
		// model's arguments being wrong.
		return ToolErrorInvalidArgs
	}

	// agent/loop.go (the run's context ended), web/gate.go and gatefd.go (the
	// run was cancelled while a question was open), tools/bash.go,
	// session/recovery.go (a result that was never saved, or a call that was
	// waiting at a card when the server stopped; web/gate.go writes the same
	// words when the server stops the ordinary way).
	switch {
	case text == "Operation aborted", text == "Run was cancelled", text == "the run was cancelled",
		strings.HasSuffix(text, "Command aborted"),
		strings.HasPrefix(text, "[pogo] This tool call was interrupted before its result was saved"),
		strings.HasPrefix(text, "[pogo] This step was waiting for the user's confirmation"):
		return ToolErrorAborted
	}

	// web/gate.go (a person said no, or nobody answered: before 2026-11-16
	// "did not approve … within", since then "Nobody was there to confirm"),
	// agent/loop.go (a gate that gave no reason), web/subagent.go (the parent
	// refused a child's call).
	switch {
	case strings.HasPrefix(text, "The user rejected this call"),
		strings.HasPrefix(text, "The user did not approve this call within"),
		strings.HasPrefix(text, "Nobody was there to confirm this call within"),
		text == "Tool execution was blocked",
		text == "the parent agent refused this call":
		return ToolErrorDenied
	}

	// tools/command_diagnostic.go: the command was not run because the sandbox
	// it requires is missing.
	if strings.Contains(text, "command was not executed: required OS sandbox unavailable") {
		return ToolErrorSandbox
	}
	// tools/bash.go, tools/synth.go, tools/mcp.go.
	if strings.Contains(text, "Command timed out after ") || strings.Contains(text, "Tool call timed out after ") {
		return ToolErrorTimeout
	}
	// Keep the generic sandbox's diagnostic in historical reports.
	if strings.Contains(text, "\n[sandbox] ") || strings.HasPrefix(text, "[sandbox] ") {
		return ToolErrorSandbox
	}
	// Older session shells appended this note to every failure. An explicit
	// mount error from the launcher identifies a sandbox failure. The same
	// wording from a command could refer to a remote filesystem.
	output, _, noted := strings.Cut(text, "\n[session sandbox] ")
	if noted && strings.HasPrefix(output, "bwrap: ") && strings.Contains(output, ": Read-only file system") {
		return ToolErrorSandbox
	}
	return ToolErrorFailed
}

// ToolErrorKinds counts errors by kind. The fields add up to the Errors of
// whatever row holds them.
type ToolErrorKinds struct {
	InvalidArgs   int `json:"invalid_args"`
	TruncatedCall int `json:"truncated_call"`
	UnknownTool   int `json:"unknown_tool"`
	Denied        int `json:"denied"`
	Timeout       int `json:"timeout"`
	Sandbox       int `json:"sandbox"`
	Aborted       int `json:"aborted"`
	ToolFailed    int `json:"tool_failed"`
}

func (k *ToolErrorKinds) add(kind string) {
	switch kind {
	case ToolErrorInvalidArgs:
		k.InvalidArgs++
	case ToolErrorTruncatedCall:
		k.TruncatedCall++
	case ToolErrorUnknownTool:
		k.UnknownTool++
	case ToolErrorDenied:
		k.Denied++
	case ToolErrorTimeout:
		k.Timeout++
	case ToolErrorSandbox:
		k.Sandbox++
	case ToolErrorAborted:
		k.Aborted++
	default:
		k.ToolFailed++
	}
}

func (k *ToolErrorKinds) merge(o ToolErrorKinds) {
	k.InvalidArgs += o.InvalidArgs
	k.TruncatedCall += o.TruncatedCall
	k.UnknownTool += o.UnknownTool
	k.Denied += o.Denied
	k.Timeout += o.Timeout
	k.Sandbox += o.Sandbox
	k.Aborted += o.Aborted
	k.ToolFailed += o.ToolFailed
}

// ToolErrorRow is one tool's calls under one model.
type ToolErrorRow struct {
	Model string `json:"model"`
	Tool  string `json:"tool"`
	// Calls is how many times the model asked for the tool; Answered how many
	// of those have a result in the transcript. A call without one was still
	// pending when the transcript ends, and is in neither Errors nor the rate.
	Calls    int            `json:"calls"`
	Answered int            `json:"answered"`
	Errors   int            `json:"errors"`
	Kinds    ToolErrorKinds `json:"kinds"`
}

// ModelToolErrors is one model's rows and their totals.
type ModelToolErrors struct {
	Model    string         `json:"model"`
	Calls    int            `json:"calls"`
	Answered int            `json:"answered"`
	Errors   int            `json:"errors"`
	Kinds    ToolErrorKinds `json:"kinds"`
	// Tools is sorted by errors, then calls, then name.
	Tools []ToolErrorRow `json:"tools"`
}

// ToolErrorReport is the tool-error baseline of every session under a
// directory.
type ToolErrorReport struct {
	Dir string `json:"dir"`
	// Since is the cutoff in epoch milliseconds; zero means everything.
	Since      int64             `json:"since,omitempty"`
	Sessions   int               `json:"sessions"`
	Unreadable int               `json:"unreadable,omitempty"`
	Calls      int               `json:"calls"`
	Answered   int               `json:"answered"`
	Errors     int               `json:"errors"`
	Kinds      ToolErrorKinds    `json:"kinds"`
	Models     []ModelToolErrors `json:"models"`
}

// The records this report decodes: like the latency report's, plus the text of
// a tool result, which is dropped again as soon as it has been classified.
type errRecord struct {
	ID       string      `json:"id"`
	ParentID string      `json:"parentId,omitempty"`
	Type     string      `json:"type"`
	Time     int64       `json:"time"`
	Message  *errMessage `json:"message,omitempty"`
	Meta     *metaRecord `json:"meta,omitempty"`
}

type errMessage struct {
	Role    string         `json:"role"`
	Content []errBlock     `json:"content"`
	Call    *llm.CallStats `json:"call,omitempty"`
}

type errBlock struct {
	Type      string `json:"type"`
	Name      string `json:"name,omitempty"`
	ID        string `json:"id,omitempty"`
	ToolUseID string `json:"tool_use_id,omitempty"`
	IsError   bool   `json:"is_error,omitempty"`
	Text      string `json:"text,omitempty"`
}

// UnmarshalJSON keeps a block's text only where it will be read: on a failed
// tool result. Everything else a transcript holds — prompts, answers, file
// contents — is never retained by this report.
func (b *errBlock) UnmarshalJSON(data []byte) error {
	type plain errBlock
	var p plain
	if err := json.Unmarshal(data, &p); err != nil {
		return err
	}
	if p.Type != "tool_result" || !p.IsError {
		p.Text = ""
	}
	*b = errBlock(p)
	return nil
}

type toolErrorKey struct{ model, tool string }

// AnalyzeToolErrors walks dir recursively and counts, per model and tool, the
// tool calls recorded at or after since and how they failed.
func AnalyzeToolErrors(dir string, since int64) (*ToolErrorReport, error) {
	report := &ToolErrorReport{Dir: dir, Since: since}
	rows := map[toolErrorKey]*ToolErrorRow{}

	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if path == dir {
				return err
			}
			return nil
		}
		if d.IsDir() {
			if path != dir && (d.Name() == "checkpoints" || strings.HasPrefix(d.Name(), ".")) {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(d.Name(), ".jsonl") {
			return nil
		}
		chain, err := liveChainOf(path, func(r errRecord) (string, string) { return r.ID, r.ParentID })
		if err != nil {
			report.Unreadable++
			return nil
		}
		report.Sessions++
		toolErrorsFrom(chain, since, rows)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("failed to read session directory: %w", err)
	}

	byModel := map[string]*ModelToolErrors{}
	for key, row := range rows {
		m := byModel[key.model]
		if m == nil {
			m = &ModelToolErrors{Model: key.model}
			byModel[key.model] = m
		}
		m.Calls += row.Calls
		m.Answered += row.Answered
		m.Errors += row.Errors
		m.Kinds.merge(row.Kinds)
		m.Tools = append(m.Tools, *row)
	}
	for _, m := range byModel {
		sort.Slice(m.Tools, func(i, j int) bool {
			a, b := m.Tools[i], m.Tools[j]
			if a.Errors != b.Errors {
				return a.Errors > b.Errors
			}
			if a.Calls != b.Calls {
				return a.Calls > b.Calls
			}
			return a.Tool < b.Tool
		})
		report.Calls += m.Calls
		report.Answered += m.Answered
		report.Errors += m.Errors
		report.Kinds.merge(m.Kinds)
		report.Models = append(report.Models, *m)
	}
	sort.Slice(report.Models, func(i, j int) bool {
		if report.Models[i].Calls != report.Models[j].Calls {
			return report.Models[i].Calls > report.Models[j].Calls
		}
		return report.Models[i].Model < report.Models[j].Model
	})
	return report, nil
}

// toolErrorsFrom adds one conversation's tool calls to rows.
func toolErrorsFrom(chain []errRecord, since int64, rows map[toolErrorKey]*ToolErrorRow) {
	type pending struct {
		key toolErrorKey
	}
	// A call is charged to the model that made it, and joined to its result by
	// id: results live in the user message after the assistant one, and a
	// rewound or interrupted turn can leave a call without any.
	calls := map[string]pending{}
	model := ""
	for _, r := range chain {
		if r.Type == "meta" && r.Meta != nil && r.Meta.Model != "" {
			model = r.Meta.Model
		}
		if r.Type != "message" || r.Message == nil {
			continue
		}
		m := r.Message
		switch m.Role {
		case "assistant":
			name := model
			if m.Call != nil && m.Call.Model != "" {
				name = m.Call.Model
			}
			if name == "" {
				name = "(unknown)"
			}
			for _, b := range m.Content {
				if b.Type != "tool_use" || b.Name == "" {
					continue
				}
				key := toolErrorKey{name, b.Name}
				if b.ID != "" {
					calls[b.ID] = pending{key}
				}
				if r.Time < since {
					continue
				}
				row := rows[key]
				if row == nil {
					row = &ToolErrorRow{Model: key.model, Tool: key.tool}
					rows[key] = row
				}
				row.Calls++
			}
		case "user":
			if r.Time < since {
				continue
			}
			for _, b := range m.Content {
				if b.Type != "tool_result" {
					continue
				}
				p, ok := calls[b.ToolUseID]
				if !ok {
					continue
				}
				delete(calls, b.ToolUseID)
				row := rows[p.key]
				if row == nil {
					// The call was made before the window; its result is not
					// counted without it.
					continue
				}
				row.Answered++
				if b.IsError {
					row.Errors++
					row.Kinds.add(ClassifyToolError(b.Text))
				}
			}
		}
	}
}

// FormatToolErrorsJSON renders the report as indented JSON.
func FormatToolErrorsJSON(report *ToolErrorReport) (string, error) {
	b, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// toolErrorColumns is the order and heading of the kinds in the text table.
var toolErrorColumns = []struct {
	head string
	get  func(ToolErrorKinds) int
}{
	{"args", func(k ToolErrorKinds) int { return k.InvalidArgs }},
	{"cut", func(k ToolErrorKinds) int { return k.TruncatedCall }},
	{"unknown", func(k ToolErrorKinds) int { return k.UnknownTool }},
	{"denied", func(k ToolErrorKinds) int { return k.Denied }},
	{"timeout", func(k ToolErrorKinds) int { return k.Timeout }},
	{"sandbox", func(k ToolErrorKinds) int { return k.Sandbox }},
	{"aborted", func(k ToolErrorKinds) int { return k.Aborted }},
	{"failed", func(k ToolErrorKinds) int { return k.ToolFailed }},
}

func errorRate(errors, answered int) string {
	if answered == 0 {
		return "-"
	}
	return fmt.Sprintf("%.1f%%", 100*float64(errors)/float64(answered))
}

// FormatToolErrorsText renders the report for reading in a terminal: one table
// per model, one row per tool.
func FormatToolErrorsText(report *ToolErrorReport) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Tool Errors: %s\n", report.Dir)
	b.WriteString(strings.Repeat("=", 80) + "\n\n")
	if report.Since > 0 {
		fmt.Fprintf(&b, "Window: calls since %s\n", time.UnixMilli(report.Since).Format("2006-01-02 15:04"))
	}
	fmt.Fprintf(&b, "Sessions read: %d", report.Sessions)
	if report.Unreadable > 0 {
		fmt.Fprintf(&b, " (%d unreadable)", report.Unreadable)
	}
	b.WriteString("\n")
	if report.Calls == 0 {
		b.WriteString("No tool calls in this window.\n")
		return b.String()
	}
	fmt.Fprintf(&b, "Tool calls: %d, answered: %d, errors: %d (%s of answered)\n",
		report.Calls, report.Answered, report.Errors, errorRate(report.Errors, report.Answered))
	b.WriteString("Columns: args = arguments were not valid JSON or did not fit the schema; cut = the reply hit its output limit;\n" +
		"unknown = no such tool; denied = refused or not answered; timeout; sandbox = stopped by the sandbox;\n" +
		"aborted = the run was stopped; failed = the tool ran and reported failure.\n")

	width := len("(all)")
	for _, m := range report.Models {
		for _, row := range m.Tools {
			if len(row.Tool) > width {
				width = len(row.Tool)
			}
		}
	}
	line := func(name string, calls, answered, errors int, k ToolErrorKinds) {
		fmt.Fprintf(&b, "  %-*s %7d %7d %7s", width, name, calls, errors, errorRate(errors, answered))
		for _, col := range toolErrorColumns {
			fmt.Fprintf(&b, " %7d", col.get(k))
		}
		b.WriteString("\n")
	}
	for _, m := range report.Models {
		fmt.Fprintf(&b, "\n%s — %d calls, %d errors (%s)\n", m.Model, m.Calls, m.Errors, errorRate(m.Errors, m.Answered))
		fmt.Fprintf(&b, "  %-*s %7s %7s %7s", width, "tool", "calls", "errors", "rate")
		for _, col := range toolErrorColumns {
			fmt.Fprintf(&b, " %7s", col.head)
		}
		b.WriteString("\n")
		for _, row := range m.Tools {
			line(row.Tool, row.Calls, row.Answered, row.Errors, row.Kinds)
		}
		line("(all)", m.Calls, m.Answered, m.Errors, m.Kinds)
	}
	return b.String()
}
