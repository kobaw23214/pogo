package web

import (
	"context"

	"github.com/yosukeno/pogo/agent"
	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/review"
	"github.com/yosukeno/pogo/tools"
)

// The optional reviewer, as this host runs it (agent/finishreview.go has what
// it is and when the loop asks; package review has what it is told).
//
// It is a property of the Agent: off unless the Agent's definition turns it on
// ("review": true), because whether a second model call per finished change is
// worth its cost depends on what the Agent is for. It follows the pinned
// definition like the rest of a conversation's capabilities, so turning it on
// affects conversations started afterwards.
//
// The reviewer reads with the session's own boundary, minus the widening that
// auto mode gives the session: it stays inside the workspace root whatever
// mode the conversation is in. It has no command tool, no browser and no way
// to ask anyone anything.

// finishReviewer is the reviewer for a session, or nil when its Agent has
// none.
func (m *Manager) finishReviewer(s *Session, on bool, cwd string, budget agent.ToolOutputBudgetConfig) agent.FinishReviewer {
	if !on {
		return nil
	}
	return func(ctx context.Context, client llm.Client, req agent.FinishReviewRequest) (agent.FinishReviewVerdict, error) {
		return review.Run(ctx, review.Config{Client: client, Registry: s.reviewTools(cwd), Cwd: cwd, ToolOutputBudget: budget}, req)
	}
}

// reviewTools is what a reviewer reads with, this one and the one asked for
// by hand (code_review.go): the read-only file tools, inside the account's
// workspace, and beneath directory handles wherever the conversation's own
// file tools are (tools.New decides that from the command scope; a read-only
// registry gets no command tool from it). Another conversation of the account
// can be running commands that change the workspace while a reviewer looks
// at a path and then opens it; opened by path, a directory swapped for a
// link in between led the read wherever the link pointed, another account's
// workspace included.
func (s *Session) reviewTools(cwd string) *tools.Registry {
	return tools.New(tools.Options{Cwd: cwd, FileAccess: &tools.FileAccess{Root: s.root, Confine: s.owner != nil, Fence: s.memoryFence}, ReadOnly: true, Scope: s.shellScope})
}
