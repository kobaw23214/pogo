package main

import (
	"context"
	"fmt"
	"sync"

	"github.com/yosukeno/pogo/agent"
	"github.com/yosukeno/pogo/tools"
)

// childGate is the approval gate of a subagent process. It forwards every call to
// the parent, which applies its own policy.
//
// This is what closes the hole the design notes recorded before subagents existed:
// if a parent's bash needs approval but the model can delegate to a child whose
// bash does not, the gate has stopped meaning anything. The child does not get a
// copy of the policy — it asks — so a subagent's permissions cannot exceed its
// parent's even in principle.
type childGate struct {
	// serial keeps one question outstanding at a time. The channel underneath is a
	// single pipe with one reply per request, so two concurrent asks would read
	// each other's answers; a parallel batch in the child has to queue here.
	serial sync.Mutex
	fd     *tools.FDGate
}

// newChildGate returns a gate when this process was given an approval channel, or
// nil. Nil is the ordinary case for `pogo -p`, where the loop's own comment
// explains why: there is no human to ask.
func newChildGate() agent.ToolGate {
	fd := tools.OpenFDGate()
	if fd == nil {
		return nil
	}
	return &childGate{fd: fd}
}

func (g *childGate) fileAccessPrompt(cwd string) string {
	access := g.fd.FileAccess()
	if access == nil {
		return ""
	}
	guide := ""
	if access.Workspace != nil {
		guide = "\n" + tools.WorkspaceGuide + " Use the supplied relative paths for files, not a parent session's attachment IDs."
	}
	if access.FullAccess() {
		return fmt.Sprintf("Inherited file access: the parent's full access currently allows ordinary project files throughout the account workspace %q, including sibling Agent projects. Relative paths still start from %q. Only tools actually granted to this child may run; an explore child remains read-only. Every tool call rechecks the parent's current policy.", access.Root, cwd) + guide
	}
	return fmt.Sprintf("Inherited file access: ordinary project files are limited to %q and explicit readable roots. The parent's current policy is checked again before every tool call.", cwd) + guide
}

// Review implements agent.ToolGate.
func (g *childGate) Review(ctx context.Context, req agent.GateRequest) agent.GateDecision {
	// A cancelled run should not queue behind another approval to then be told no.
	if err := ctx.Err(); err != nil {
		return agent.Deny("the run was cancelled")
	}
	g.serial.Lock()
	defer g.serial.Unlock()
	if err := ctx.Err(); err != nil {
		return agent.Deny("the run was cancelled")
	}
	allow, reason := g.fd.Ask(req.CallID, req.ToolName, req.Args)
	if allow {
		return agent.Allow
	}
	return agent.Deny(reason)
}
