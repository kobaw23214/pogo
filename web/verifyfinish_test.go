package web

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/session"
)

// somethingToRun gives a conversation's workspace a build file, so that there
// is something a change could be checked with: the audit is not sent where
// there is nothing (agent/runnablecheck.go).
func somethingToRun(t *testing.T, s *Session) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(s.cwd, "Makefile"), []byte("check:\n\ttrue\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

// The completion audit through the web runtime: a run that writes a file and
// answers is asked once, before it ends, to audit the change
// (agent/verifyfinish.go). serve.go turns this on; a test's Manager has to ask.
func TestWebRunAuditsAnUnverifiedChangeBeforeItEnds(t *testing.T) {
	h := newHarness(t, scriptedTurns(
		toolTurn("write", `{"path":"notes/plan.md","content":"第一步"}`),
		textTurn("写好了。"),
		textTurn("写好了，重新读过一遍，和要求一致；没有可以运行的检查。"),
	), func(c *Config) { c.VerifyFinish = true })
	sid := h.createSession()
	h.setPolicy(sid, ModeAuto, 0)
	somethingToRun(t, h.session(sid))
	s := h.start(sid, "把计划写到 notes/plan.md")
	defer s.close()

	end := s.wait(t, EvRunEnd)
	if end.EndReason != "completed" || end.Error != "" {
		t.Fatalf("run_end = %+v", end)
	}
	if n := h.calls(); n != 3 {
		t.Errorf("model calls = %d, want 3: the write, the early answer, the answer after the audit", n)
	}
	sess := h.session(sid)
	if _, err := os.Stat(filepath.Join(sess.cwd, "notes", "plan.md")); err != nil {
		t.Fatalf("the write did not happen: %v", err)
	}
	audits := 0
	for _, m := range sess.agent.Messages() {
		if m.Role != llm.RoleUser || !strings.Contains(m.Text(), "Completion audit") {
			continue
		}
		audits++
		if !session.IsHarnessNotice(m.Text()) {
			t.Errorf("the audit is not marked as a loop notice: %q", m.Text())
		}
		if !strings.Contains(m.Text(), "- notes/plan.md\n") {
			t.Errorf("the audit does not name the file:\n%s", m.Text())
		}
	}
	if audits != 1 {
		t.Errorf("audits in the conversation = %d, want 1", audits)
	}
}

// Off, which is a test Manager's default, the same run ends on its first answer.
func TestWebRunWithoutTheAuditEndsOnTheFirstAnswer(t *testing.T) {
	h := newHarness(t, scriptedTurns(
		toolTurn("write", `{"path":"notes/plan.md","content":"第一步"}`),
		textTurn("写好了。"),
	))
	sid := h.createSession()
	h.setPolicy(sid, ModeAuto, 0)
	s := h.start(sid, "把计划写到 notes/plan.md")
	defer s.close()

	if end := s.wait(t, EvRunEnd); end.EndReason != "completed" {
		t.Fatalf("run_end = %+v", end)
	}
	if n := h.calls(); n != 2 {
		t.Errorf("model calls = %d, want 2", n)
	}
}

// The server leaves the audit off, and an Agent turns it on for its own
// conversations: the same script ends on its first answer under one Agent
// and is audited under the other.
func TestAuditFollowsTheAgentsDefinition(t *testing.T) {
	for _, on := range []bool{false, true} {
		h, capture := newStudioHarness(t, []llm.Response{
			toolTurn("write", `{"path":"notes/plan.md","content":"第一步"}`),
			textTurn("写好了。"),
			textTurn("写好了，重新读过一遍。"),
		}, func(c *Config) { c.MaxTurns = 20 })
		caps := map[string]any{"models": []string{"k3"}}
		if on {
			caps["verify_finish"] = true
		}
		a := postStudioAgent(t, h, studioAgentCapsBody("Audited", "ready", caps), 201)
		if a.VerifyFinish != on {
			t.Fatalf("the definition says verify_finish = %v, want %v", a.VerifyFinish, on)
		}
		sid := startStudioConversation(t, h, a.ID)
		somethingToRun(t, h.session(sid))
		stream := h.start(sid, "把计划写到 notes/plan.md")
		if end := stream.wait(t, EvRunEnd); end.EndReason != "completed" {
			t.Fatalf("on=%v: run_end = %+v", on, end)
		}
		stream.close()

		audits := 0
		for _, m := range h.session(sid).agent.Messages() {
			if m.Role == llm.RoleUser && strings.Contains(m.Text(), "Completion audit") {
				audits++
			}
		}
		systems, _, _, _ := capture.snapshot()
		wantAudits, wantCalls := 0, 2
		if on {
			wantAudits, wantCalls = 1, 3
		}
		if audits != wantAudits || len(systems) != wantCalls {
			t.Errorf("on=%v: audits = %d, model calls = %d; want %d and %d", on, audits, len(systems), wantAudits, wantCalls)
		}
	}
}

// A model that has answered and then says nothing to the audit has nothing to
// add: the run is completed, and its last reply is the answer, which is what a
// caller that delegated the work reads back (lastAssistantText). It used to end
// as empty_reply with nothing where the answer should be.
func TestWebRunKeepsItsAnswerWhenTheAuditGetsAnEmptyReply(t *testing.T) {
	h := newHarness(t, scriptedTurns(
		toolTurn("write", `{"path":"notes/plan.md","content":"第一步"}`),
		textTurn("写好了，在 notes/plan.md。"),
		textTurn(""),
	), func(c *Config) { c.VerifyFinish = true })
	sid := h.createSession()
	h.setPolicy(sid, ModeAuto, 0)
	somethingToRun(t, h.session(sid))
	s := h.start(sid, "把计划写到 notes/plan.md")
	defer s.close()

	end := s.wait(t, EvRunEnd)
	if end.EndReason != "completed" || end.Error != "" {
		t.Fatalf("run_end = %+v; want completed: the answer was given before the audit", end)
	}
	if n := h.calls(); n != 3 {
		t.Errorf("model calls = %d, want 3: the write, the answer, the empty reply to the audit", n)
	}
	waitIdle(t, h, sid)
	if got := lastAssistantText(h.session(sid).Hub().Snapshot()); got != "写好了，在 notes/plan.md。" {
		t.Errorf("the run's last reply reads %q, want the answer", got)
	}
}

// auditsIn counts the completion audits in a conversation.
func auditsIn(s *Session) int {
	n := 0
	for _, m := range s.agent.Messages() {
		if m.Role == llm.RoleUser && strings.Contains(m.Text(), "Completion audit") {
			n++
		}
	}
	return n
}

// Where the workspace has nothing a change could be checked with, the audit is
// not sent: a note written into a folder of notes ends on its first answer,
// audit on or not. This is the web runtime handing the loop the conversation's
// working directory; the rule itself is tested in the agent package.
func TestWebRunWithNothingToRunIsNotAudited(t *testing.T) {
	h := newHarness(t, scriptedTurns(
		toolTurn("write", `{"path":"notes/plan.md","content":"第一步"}`),
		textTurn("写好了。"),
	), func(c *Config) { c.VerifyFinish = true })
	sid := h.createSession()
	h.setPolicy(sid, ModeAuto, 0)
	s := h.start(sid, "把计划写到 notes/plan.md")
	defer s.close()

	if end := s.wait(t, EvRunEnd); end.EndReason != "completed" || end.Error != "" {
		t.Fatalf("run_end = %+v", end)
	}
	if n := h.calls(); n != 2 {
		t.Errorf("model calls = %d, want 2: nothing here can be run, so there is no audit to answer", n)
	}
	if n := auditsIn(h.session(sid)); n != 0 {
		t.Errorf("audits in the conversation = %d, want none", n)
	}
}

// A message the user queues while a run is going is not kept waiting by the
// audit. The same run in the same workspace is audited when nobody is waiting
// (TestWebRunAuditsAnUnverifiedChangeBeforeItEnds); with a message queued
// behind it, it ends on its answer and the queued message is taken next.
func TestQueuedMessageIsNotKeptWaitingByTheAudit(t *testing.T) {
	var h *harness
	var sid string
	h = newHarness(t, func(n int) (llm.Response, error) {
		switch n {
		case 1:
			return toolTurn("write", `{"path":"notes/plan.md","content":"第一步"}`), nil
		case 2:
			// The user writes again while the model is giving its answer.
			if _, err := h.session(sid).ReceiveInput("next", "2026 年 11 月 7 日是星期几？", "queued", ""); err != nil {
				t.Errorf("queueing a message behind the run: %v", err)
			}
			return textTurn("写好了。"), nil
		default:
			return textTurn("星期六。"), nil
		}
	}, func(c *Config) { c.VerifyFinish = true })
	sid = h.createSession()
	h.setPolicy(sid, ModeAuto, 0)
	sess := h.session(sid)
	somethingToRun(t, sess)
	s := h.start(sid, "把计划写到 notes/plan.md")
	defer s.close()

	waitInboxState(t, sess, func(sn Snapshot) bool {
		return len(sn.Inbox) == 1 && sn.Inbox[0].Status == "delivered" && !sn.Run.Active
	})
	waitIdle(t, h, sid)
	if n := h.calls(); n != 3 {
		t.Errorf("model calls = %d, want 3: the write, the answer, and the answer to the queued message", n)
	}
	if n := auditsIn(sess); n != 0 {
		t.Errorf("audits in the conversation = %d, want none: someone was waiting", n)
	}
	if got := lastAssistantText(sess.Hub().Snapshot()); got != "星期六。" {
		t.Errorf("the queued message was answered with %q", got)
	}
}
