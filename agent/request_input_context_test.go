package agent

import (
	"context"
	"testing"

	"github.com/yosukeno/pogo/llm"
)

func TestRequestInputContextStaysOnCurrentInput(t *testing.T) {
	const suffix = "\nservice_id: wu_test"
	user := llm.Message{Role: llm.RoleUser, Content: []llm.Block{
		{Type: llm.BlockText, Text: "check the service"}, {Type: llm.BlockText, Text: "page excerpt", InputElement: true},
	}}
	resolved := 0
	user.RequestSuffix = func(context.Context) string { resolved++; return suffix }
	var ref requestInputContext
	ref.accept(t.Context(), &user, 0)
	history := []llm.Message{user}
	notice := llm.UserText(NoticePrefix + "Plan mode is on.")
	notice.HostNotice = true
	ref.accept(t.Context(), &notice, 1)
	history = append(history, notice)
	for range 2 { // Includes another request with the same user and fresh tool output.
		view := ref.apply(history)
		blocks := view[0].Content
		if len(blocks) != 3 || !blocks[1].InputElement || blocks[1].Text != "page excerpt" || blocks[2].Text != suffix || blocks[2].InputElement {
			t.Fatalf("context is not separate from the attached material: %+v", blocks)
		}
		if len(history[0].Content) != 2 || history[0].RequestSuffix != nil || resolved != 1 {
			t.Fatal("context leaked into history or was resolved again")
		}
		history = append(history, llm.Message{Role: llm.RoleUser, Content: []llm.Block{{Type: llm.BlockToolResult, Text: "done"}}})
	}
	// Even the very same text from another source is a new input.
	next := llm.UserText(NoticePrefix + "Plan mode is on.")
	ref.accept(t.Context(), &next, len(history))
	history = append(history, next)
	view := ref.apply(history)
	if len(view[0].Content) != 2 || &view[0] != &history[0] {
		t.Fatal("superseded reference is still present")
	}
}
