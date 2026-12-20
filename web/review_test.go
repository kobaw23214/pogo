package web

import (
	"strings"
	"testing"

	"github.com/yosukeno/pogo/agent"
	"github.com/yosukeno/pogo/llm"
)

// reviewConversation is a conversation of an Agent whose definition turns the
// reviewer on or leaves it off, with the model scripted. The worker and the
// reviewer are the same model, so their replies come from one script in the
// order the calls are made.
func reviewConversation(t *testing.T, on bool, turns ...llm.Response) (*harness, *studioCapture, string) {
	t.Helper()
	h, capture := newStudioHarness(t, turns, func(c *Config) { c.MaxTurns = 20 })
	caps := map[string]any{"models": []string{"k3"}}
	if on {
		caps["review"] = true
	}
	a := postStudioAgent(t, h, studioAgentCapsBody("Reviewed", "ready", caps), 201)
	if a.Review != on {
		t.Fatalf("the definition says review = %v, want %v", a.Review, on)
	}
	return h, capture, startStudioConversation(t, h, a.ID)
}

// An Agent with the reviewer on: the first round finds something, its
// findings go back to the model, the second round passes, and the run ends
// as completed. Each round is announced, start and end.
func TestReviewerOnAnAgentThatHasItOn(t *testing.T) {
	h, capture, sid := reviewConversation(t, true,
		toolTurn("write", `{"path":"notes.md","content":"旧标题\n"}`),
		textTurn("写好了。"),
		textTurn("NEEDS_WORK\n- notes.md 的标题还是旧的"),
		toolTurn("write", `{"path":"notes.md","content":"新标题\n"}`),
		textTurn("标题改成新的了。"),
		textTurn("PASS"),
	)
	stream := h.start(sid, "写一份笔记，标题用新标题")
	defer stream.close()

	var rounds []agent.FinishReview
	var end Event
	for end.Type != EvRunEnd {
		e := stream.next(t)
		switch e.Type {
		case EvReview:
			rounds = append(rounds, *e.Review)
		case EvRunEnd:
			end = e
		}
	}
	if end.EndReason != "completed" || end.Error != "" {
		t.Fatalf("run_end = %+v", end)
	}
	var states []string
	for _, r := range rounds {
		states = append(states, r.State)
	}
	if got := strings.Join(states, " "); got != "started needs_work started passed" {
		t.Fatalf("review frames = %q", got)
	}
	if rounds[1].Round != 1 || rounds[1].Files != 1 || rounds[1].Findings != "- notes.md 的标题还是旧的" || rounds[3].Round != 2 {
		t.Errorf("review frames = %+v", rounds)
	}

	// The findings reached the model as one loop notice.
	notices := 0
	for _, m := range h.session(sid).agent.Messages() {
		if m.Role == llm.RoleUser && strings.HasPrefix(m.Text(), agent.NoticePrefix+"Review, round 1 of 2") {
			notices++
			if !strings.Contains(m.Text(), "notes.md 的标题还是旧的") {
				t.Errorf("the notice lacks the finding: %s", m.Text())
			}
		}
	}
	if notices != 1 {
		t.Errorf("review notices in the conversation = %d, want 1", notices)
	}

	// The third and sixth calls were the reviewer's: its own briefing, tools
	// that only read, and none of the conversation.
	systems, _, histories, _ := capture.snapshot()
	schemas := capture.toolSchemas()
	if len(systems) != 6 {
		t.Fatalf("model calls = %d, want 6", len(systems))
	}
	for _, i := range []int{2, 5} {
		if !strings.Contains(systems[i], "You are a reviewer.") {
			t.Errorf("call %d is not the reviewer's: %.80s", i+1, systems[i])
		}
		declared := " " + strings.Join(schemas[i], " ") + " "
		for _, name := range []string{" write ", " edit ", " bash ", " submit_plan ", " request_user_input "} {
			if strings.Contains(declared, name) {
				t.Errorf("the reviewer was given%s: %s", name, declared)
			}
		}
		if !strings.Contains(declared, " read ") {
			t.Errorf("the reviewer cannot read: %s", declared)
		}
		if len(histories[i]) != 1 || !strings.Contains(histories[i][0].Text(), "写一份笔记，标题用新标题") || strings.Contains(histories[i][0].Text(), "写好了。") {
			t.Errorf("the reviewer's conversation is not the request alone: %+v", histories[i])
		}
	}
	if !strings.Contains(histories[5][0].Text(), "<earlier_findings>") {
		t.Errorf("round two was not told what round one found")
	}
}

// Off, which is the default: the same run ends on its first answer and no
// one else is asked.
func TestReviewerIsOffUnlessTheAgentTurnsItOn(t *testing.T) {
	h, capture, sid := reviewConversation(t, false,
		toolTurn("write", `{"path":"notes.md","content":"旧标题\n"}`),
		textTurn("写好了。"),
	)
	stream := h.start(sid, "写一份笔记")
	defer stream.close()
	for {
		e := stream.next(t)
		if e.Type == EvReview {
			t.Fatalf("a review ran: %+v", e.Review)
		}
		if e.Type == EvRunEnd {
			if e.EndReason != "completed" {
				t.Fatalf("run_end = %+v", e)
			}
			break
		}
	}
	if systems, _, _, _ := capture.snapshot(); len(systems) != 2 {
		t.Errorf("model calls = %d, want 2", len(systems))
	}
}

// A reviewer that gives no verdict changes nothing: the run ends as completed
// and the model hears nothing of it.
func TestReviewerThatFailsChangesNothing(t *testing.T) {
	h, _, sid := reviewConversation(t, true,
		toolTurn("write", `{"path":"notes.md","content":"x\n"}`),
		textTurn("写好了。"),
		textTurn("我觉得还可以吧。"),
	)
	stream := h.start(sid, "写一份笔记")
	defer stream.close()
	var failed *agent.FinishReview
	for {
		e := stream.next(t)
		if e.Type == EvReview && e.Review.State == agent.FinishReviewFailed {
			failed = e.Review
		}
		if e.Type == EvRunEnd {
			if e.EndReason != "completed" || e.Error != "" {
				t.Fatalf("run_end = %+v", e)
			}
			break
		}
	}
	if failed == nil || failed.Error == "" {
		t.Fatalf("no failed review frame: %+v", failed)
	}
	for _, m := range h.session(sid).agent.Messages() {
		if strings.Contains(m.Text(), "Review, round") {
			t.Errorf("the model was told about a review that gave no verdict: %s", m.Text())
		}
	}
}
