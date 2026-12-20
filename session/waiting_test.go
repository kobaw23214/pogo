package session

import (
	"os"
	"strings"
	"testing"

	"github.com/yosukeno/pogo/llm"
)

// A call that was waiting for the user's confirmation when the process went
// away was not run: the transcript says so, not that its outcome is unknown,
// and the conversation is marked as stopped at that step. The text stays the
// same on every later open, so the history the model is sent does not change.
func TestACallWaitingForConfirmationIsRecoveredAsNotRun(t *testing.T) {
	dir := t.TempDir()
	s, err := Create(dir, "/work", "k3")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Append(llm.UserText("删掉 build 目录")); err != nil {
		t.Fatal(err)
	}
	if err := s.Append(llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{
		{Type: llm.BlockToolUse, ID: "c1", Name: "bash", Input: []byte(`{"command":"rm -rf build"}`)},
	}}); err != nil {
		t.Fatal(err)
	}
	if err := s.MarkWaiting([]string{"c1"}); err != nil {
		t.Fatal(err)
	}

	for open := 1; open <= 2; open++ {
		again, err := Open(s.Path())
		if err != nil {
			t.Fatal(err)
		}
		msgs := again.Messages("")
		last := msgs[len(msgs)-1]
		if len(last.Content) != 1 || last.Content[0].ToolUseID != "c1" || !last.Content[0].IsError ||
			!strings.Contains(last.Content[0].Text, "was waiting for the user's confirmation when the conversation stopped") ||
			!strings.Contains(last.Content[0].Text, "not run") {
			t.Fatalf("open %d: the recovered result = %+v", open, last)
		}
		if !again.StoppedAtConfirmation() {
			t.Errorf("open %d: the conversation is not marked as stopped at the step", open)
		}
	}
	// A new run clears the record: the conversation is no longer stopped there.
	if err := s.MarkWaiting(nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(waitingPath(s.Path())); !os.IsNotExist(err) {
		t.Errorf("the waiting file is still there: %v", err)
	}
	if again, err := Open(s.Path()); err != nil || again.StoppedAtConfirmation() {
		t.Errorf("after the record was cleared: stopped = %v, %v", again != nil && again.StoppedAtConfirmation(), err)
	}
}

// A call that was not waiting at a card is recovered as before: interrupted,
// outcome unknown.
func TestAnInterruptedCallIsStillOfUnknownOutcome(t *testing.T) {
	dir := t.TempDir()
	s, err := Create(dir, "/work", "k3")
	if err != nil {
		t.Fatal(err)
	}
	_ = s.Append(llm.UserText("跑一下测试"))
	_ = s.Append(llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{{Type: llm.BlockToolUse, ID: "c2", Name: "bash", Input: []byte(`{"command":"go test ./..."}`)}}})
	again, err := Open(s.Path())
	if err != nil {
		t.Fatal(err)
	}
	msgs := again.Messages("")
	if last := msgs[len(msgs)-1]; !strings.Contains(last.Content[0].Text, "Its outcome is unknown") || again.StoppedAtConfirmation() {
		t.Errorf("recovered = %+v, stopped at confirmation = %v", last, again.StoppedAtConfirmation())
	}
}
