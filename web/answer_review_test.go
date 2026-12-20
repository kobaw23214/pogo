package web

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/yosukeno/pogo/agent"
	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/session"
)

func TestAnswerReviewSnapshotRetainsRunningStageAndCompleteThinking(t *testing.T) {
	h := NewHub()
	h.Publish(Event{Type: EvRunStart, RunID: "review-run"})
	h.Publish(Event{Type: EvTurnStart, Turn: 3})
	status := &agent.AnswerReviewStatus{Kind: "citation", State: "running", Turn: 3, StartedAt: 1000}
	h.Publish(Event{Type: EvAnswerReview, AnswerReview: status})
	h.Publish(Event{Type: EvThinking, Text: "先核对资料。"})
	h.Publish(Event{Type: EvThinking, Text: "再补充正文引用。"})
	snapshot := h.Snapshot()
	if snapshot.AnswerReview == nil || snapshot.AnswerReview.State != "running" || snapshot.AnswerReview.StartedAt != 1000 || snapshot.Live.Thinking != "先核对资料。再补充正文引用。" {
		t.Fatalf("reconnect lost active review or streamed thinking: %+v", snapshot)
	}
	encoded, err := json.Marshal(Event{Type: EvSnapshot, Snapshot: &snapshot})
	if err != nil {
		t.Fatalf("review snapshot cannot reach the UI: %v", err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatal(err)
	}
	public := decoded["snapshot"].(map[string]any)["answer_review"].(map[string]any)
	if public["kind"] != "citation" || public["state"] != "running" {
		t.Fatalf("wrong review wire contract: %+v", public)
	}
	// Publishing a mutable pointer must not let another goroutine silently
	// change a previously committed snapshot without an event.
	status.State = "completed"
	if h.Snapshot().AnswerReview.State != "running" {
		t.Fatal("review status pointer leaked into Hub state")
	}
}

func TestAnswerReviewTerminalStateSurvivesHistoryReload(t *testing.T) {
	for _, state := range []string{"completed", "fallback", "cancelled"} {
		t.Run(state, func(t *testing.T) {
			status := &llm.AnswerReviewStatus{Kind: "citation", State: state, Turn: 3, StartedAt: 1000, FinishedAt: 1300, DurationMS: 300}
			h := NewHub()
			h.Seed([]session.Timed{{Message: llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{
				{Type: llm.BlockThinking, Text: "完整保留引用整理时的思考。"},
				{Type: llm.BlockText, Text: "原有或已验证的回答。"},
			}, AnswerReview: status}, Time: 1300}})
			snapshot := h.Snapshot()
			if snapshot.AnswerReview == nil || snapshot.AnswerReview.State != state || snapshot.AnswerReview.DurationMS != 300 || len(snapshot.Messages) != 1 {
				t.Fatalf("reloaded review lost its settled status: %+v", snapshot)
			}
			encoded, err := json.Marshal(snapshot)
			if err != nil || !json.Valid(encoded) {
				t.Fatalf("reloaded review snapshot cannot serialize: %v", err)
			}
			h.Publish(Event{Type: EvRunStart, RunID: "next-question"})
			if next := h.Snapshot(); next.AnswerReview != nil && next.AnswerReview.State == "running" {
				t.Fatal("next question resurrected an old review spinner")
			}
		})
	}
}

func TestAnswerReviewRunEndCannotLeaveRunningSpinner(t *testing.T) {
	h := NewHub()
	h.Publish(Event{Type: EvRunStart, RunID: "review-run"})
	h.Publish(Event{Type: EvTurnStart, Turn: 3})
	h.Publish(Event{Type: EvAnswerReview, AnswerReview: &agent.AnswerReviewStatus{Kind: "quote", State: "running", Turn: 3, StartedAt: 1000}})
	h.Publish(Event{Type: EvRunEnd, StopReason: "aborted"})
	if snapshot := h.Snapshot(); snapshot.AnswerReview != nil && snapshot.AnswerReview.State == "running" {
		t.Fatalf("run ended but snapshot still claims review is running: %+v", snapshot.AnswerReview)
	}
}

func TestAnswerReviewAgentEventUsesSharedWireContract(t *testing.T) {
	status := &agent.AnswerReviewStatus{Kind: "citation", State: "running", Turn: 3, StartedAt: 1000}
	event, ok := fromAgentEvent(agent.Event{Kind: agent.EventAnswerReview, AnswerReview: status})
	if !ok || event.Type != EvAnswerReview || event.AnswerReview == nil || event.AnswerReview.State != "running" {
		t.Fatalf("review event was dropped before reaching SSE: %+v ok=%t", event, ok)
	}
	encoded, err := json.Marshal(event)
	if err != nil || !json.Valid(encoded) {
		t.Fatalf("review event cannot serialize: %v", err)
	}
}

// "Read material, cites none of it" is a note on the answer, not a review that
// ran: it reaches the page with the message that carries it, live and after a
// reload, and it never looks like work in progress.
func TestAnswerReviewMissingNoteRidesTheAnswerLiveAndReloaded(t *testing.T) {
	// It says in how many places the answer restates what was read.
	note := &agent.AnswerReviewStatus{Kind: "citation", State: agent.AnswerReviewMissing, Places: 1, Turn: 2, StartedAt: 1000, FinishedAt: 1000}

	live := NewHub()
	live.Publish(Event{Type: EvRunStart, RunID: "run"})
	live.Publish(Event{Type: EvTurnStart, Turn: 2})
	message, ok := fromAgentEvent(agent.Event{Kind: agent.EventMessage, AnswerReview: note.Clone(), Message: llm.Message{
		Role: llm.RoleAssistant, Content: []llm.Block{{Type: llm.BlockText, Text: "项目有 10 个提交。"}}, AnswerReview: note.Clone(),
	}})
	if !ok || message.AnswerReview == nil || message.AnswerReview.State != agent.AnswerReviewMissing {
		t.Fatalf("the note was dropped before reaching the stream: %+v ok=%t", message, ok)
	}
	live.Publish(message)
	live.Publish(Event{Type: EvRunEnd, StopReason: "end_turn"})
	snapshot := live.Snapshot()
	if len(snapshot.Messages) != 1 || snapshot.Messages[0].AnswerReview == nil || snapshot.Messages[0].AnswerReview.State != agent.AnswerReviewMissing ||
		snapshot.Messages[0].AnswerReview.MessageID != snapshot.Messages[0].ID || snapshot.Messages[0].AnswerReview.Places != 1 {
		t.Fatalf("the settled answer lost its note: %+v", snapshot.Messages)
	}
	// Ending the run rewrites a review that was still running; a note is not one.
	if snapshot.AnswerReview == nil || snapshot.AnswerReview.State != agent.AnswerReviewMissing || snapshot.AnswerReview.Reason != "" {
		t.Fatalf("run end changed the note: %+v", snapshot.AnswerReview)
	}

	reloaded := NewHub()
	reloaded.Seed([]session.Timed{{Message: llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{
		{Type: llm.BlockText, Text: "项目有 10 个提交。"},
	}, AnswerReview: note.Clone()}, Time: 1000}})
	again := reloaded.Snapshot()
	if len(again.Messages) != 1 || again.Messages[0].AnswerReview == nil || again.Messages[0].AnswerReview.State != agent.AnswerReviewMissing ||
		again.Messages[0].AnswerReview.Places != 1 {
		t.Fatalf("the note did not survive a reload: %+v", again.Messages)
	}
	encoded, err := json.Marshal(again)
	if err != nil || !json.Valid(encoded) || !strings.Contains(string(encoded), `"places":1`) {
		t.Fatalf("snapshot with a note cannot serialize, or lost its places: %v", err)
	}
}
