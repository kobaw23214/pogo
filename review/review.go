// Package review runs the optional reviewer: a fresh, read-only agent that
// looks at what a run changed before the run is allowed to call itself done.
//
// It grew out of the CLI's evaluator (chain.go), which judges a whole task
// from the workspace and the worker's handoff notes. This one is given
// focused material instead (agent.FinishReviewRequest): the user's own words,
// the changes, the commands that were run and how they ended, and whether
// test files were touched. It is not given the conversation. A reviewer that
// reads the worker's reasoning tends to be persuaded by it, and one that has
// only the result has to look.
//
// The verdict protocol is the evaluator's, and the two share its parser: the
// first line is PASS or NEEDS_WORK, and a NEEDS_WORK names its findings one
// per line. Anything else is an error, which every caller treats as "no
// opinion": a reviewer that fails must never make the outcome worse than
// having none.
package review

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/yosukeno/pogo/agent"
	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/tools"
)

// MaxTurns caps one round of reading: fifteen model calls. A verdict is a
// handful of files and a look at the patches; a reader that needs more than
// that is lost, and what it burns is the user's budget.
const MaxTurns = 15

// maxPatchBytes bounds the patches quoted in one request. The reviewer can
// read any file it wants in full; what is quoted is there to point it.
const maxPatchBytes = 48 << 10

// ParseVerdict reads the protocol line.
func ParseVerdict(answer string) (pass bool, findings string, err error) {
	line, rest, _ := strings.Cut(strings.TrimSpace(answer), "\n")
	switch strings.TrimSpace(line) {
	case "PASS":
		return true, "", nil
	case "NEEDS_WORK":
		findings = strings.TrimSpace(rest)
		if findings == "" {
			return false, "", errors.New("NEEDS_WORK without findings")
		}
		return false, findings, nil
	default:
		return false, "", errors.New("no verdict in the answer's first line")
	}
}

// Config is what a reviewer runs with: the model, and a registry that can
// only read. The host builds the registry, because where a reviewer may read
// is the same question as where the session it reviews may.
type Config struct {
	Client           llm.Client
	Registry         *tools.Registry
	Cwd              string
	ToolOutputBudget agent.ToolOutputBudgetConfig
}

// Ask runs a fresh agent on one task and returns its last answer and what
// the asking cost. It shares nothing with the run it is asked about: no
// history, no budgets, no store.
func Ask(ctx context.Context, cfg Config, system, task string) (string, llm.Usage) {
	a := agent.New(agent.Config{
		Client: cfg.Client, Registry: cfg.Registry, SystemPrompt: system,
		MaxTurns: MaxTurns, ToolOutputBudget: cfg.ToolOutputBudget,
		// Its reads of saved results are checked like a conversation's.
		FinishChecks: agent.EvidenceFinishChecks(),
	})
	var answer string
	for e := range a.Run(ctx, task) {
		if e.Kind == agent.EventMessage {
			answer = e.Message.Text()
		}
	}
	return answer, a.Usage()
}

// Run is one round of review of a run's changes.
func Run(ctx context.Context, cfg Config, req agent.FinishReviewRequest) (agent.FinishReviewVerdict, error) {
	answer, usage := Ask(ctx, cfg, SystemPrompt(cfg.Cwd), Task(req))
	verdict := agent.FinishReviewVerdict{Usage: usage}
	if err := ctx.Err(); err != nil {
		return verdict, err
	}
	pass, findings, err := ParseVerdict(answer)
	if err != nil {
		return verdict, err
	}
	verdict.Pass, verdict.Findings = pass, findings
	return verdict, nil
}

// SystemPrompt is the reviewer's whole briefing.
func SystemPrompt(cwd string) string {
	return `You are a reviewer. Someone else has just changed files to do what a user asked, and is about to say it is done. You decide whether the changes do what was asked.

You did not do the work and did not watch it happen. You are given the user's own words, the plan they approved if the work was planned first, the changes, and the commands that were run with how they ended. You have read-only tools: you can read anything under the working directory and change nothing, and you cannot run commands.

Judge from what the files contain now. Read the changed files, and what they touch, rather than trusting the patches alone. A command that exited 0 is evidence only for what it actually exercised; a narrow check does not support a broad claim. If test files were changed, look at whether a test was weakened to pass.

Hold the work to what the user asked for, including every constraint they stated, and to nothing else: style you would have chosen differently, or improvements nobody asked for, are not findings. Say PASS unless something the user asked for is missing, wrong, or broken by the change.

Working directory: ` + cwd
}

// Task is one round's prompt: the material and the verdict protocol.
func Task(req agent.FinishReviewRequest) string {
	var sb strings.Builder
	plan := strings.TrimSpace(req.Plan)
	if len(req.Asked) > 0 {
		sb.WriteString("The user asked:\n\n<request>\n")
		for i, said := range req.Asked {
			if i > 0 {
				sb.WriteString("\n\n(later, the user added:)\n")
			}
			sb.WriteString(said)
		}
		sb.WriteString("\n</request>\n\n")
	}
	// An approved plan is part of what was asked, and the later word of the
	// two: the user read it before anything was changed.
	switch {
	case plan != "" && len(req.Asked) > 0:
		sb.WriteString("Before anything was changed, the user approved this plan for the work:\n\n<approved_plan>\n" + plan +
			"\n</approved_plan>\n\nThe plan is part of what was asked. Where it differs from the request, the user " +
			"saw the plan and approved it, so hold the changes to the plan.\n\n")
	case plan != "":
		sb.WriteString("This work was not started by a message from the user. Before anything was changed, the user " +
			"approved this plan for it:\n\n<approved_plan>\n" + plan + "\n</approved_plan>\n\n")
	}

	if req.Round > 1 {
		sb.WriteString("This is a second look. An earlier review of this run found:\n\n<earlier_findings>\n" +
			strings.TrimSpace(req.Earlier) + "\n</earlier_findings>\n\nThe changes below are only those made since then. " +
			"Check whether they settle those findings and whether they broke anything; do not review again what was " +
			"already reviewed.\n\n")
	}

	fmt.Fprintf(&sb, "Changes (%d):\n", len(req.Changes))
	budget := maxPatchBytes
	for _, c := range req.Changes {
		switch {
		case c.Patch == "" || c.TooBig:
			fmt.Fprintf(&sb, "\n--- %s\n(no patch kept; read the file)\n", c.Path)
		case len(c.Patch) > budget:
			fmt.Fprintf(&sb, "\n--- %s\n(patch not quoted here, %d bytes; read the file)\n", c.Path, len(c.Patch))
		default:
			budget -= len(c.Patch)
			fmt.Fprintf(&sb, "\n--- %s\n%s\n", c.Path, strings.TrimRight(c.Patch, "\n"))
		}
	}

	sb.WriteString("\nCommands run, oldest first:\n")
	if len(req.Commands) == 0 {
		sb.WriteString("(none: nothing was run)\n")
	}
	for _, c := range req.Commands {
		fmt.Fprintf(&sb, "- [%s] %s\n", c.Status, oneLine(c.Command, 300))
	}

	if len(req.TestFiles) == 0 {
		sb.WriteString("\nTest files among the changed files, going by their names: none.\n")
	} else {
		fmt.Fprintf(&sb, "\nTest files among the changed files, going by their names: %s.\n", strings.Join(req.TestFiles, ", "))
	}

	question := "what the user asked"
	switch {
	case plan != "" && len(req.Asked) > 0:
		question = "what the user asked and what the plan they approved says"
	case plan != "":
		question = "what the plan the user approved says"
	}
	sb.WriteString("\nDecide whether the changes do " + question + ". First line of your answer: exactly PASS or " +
		"NEEDS_WORK. For NEEDS_WORK, one concrete finding per line after it: what is missing or wrong, and where you " +
		"looked. Write the findings in the user's language.")
	return sb.String()
}

func oneLine(s string, max int) string {
	s = strings.Join(strings.Fields(s), " ")
	if utf8.RuneCountInString(s) > max {
		return string([]rune(s)[:max]) + "…"
	}
	return s
}
