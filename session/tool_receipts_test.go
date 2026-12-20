package session

import (
	"bytes"
	"encoding/json"
	"reflect"
	"testing"

	"github.com/yosukeno/pogo/llm"
)

func TestToolReceiptsFollowTheirOwnBranchesAcrossRewindAndCompaction(t *testing.T) {
	s, err := Create(t.TempDir(), "", "test")
	if err != nil {
		t.Fatal(err)
	}
	add := func(m llm.Message) {
		t.Helper()
		if err := s.Append(m); err != nil {
			t.Fatal(err)
		}
	}
	turn := func(inbox, run, text string) {
		m := llm.UserText(text)
		m.InboxID, m.RunID = inbox, run
		add(m)
	}
	call := func(tool, id string) {
		add(llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{{Type: llm.BlockToolUse, Name: tool, ID: id}}})
	}
	result := func(id, details string) {
		add(llm.Message{Role: llm.RoleUser, Content: []llm.Block{{Type: llm.BlockToolResult, ToolUseID: id, Details: json.RawMessage(details)}}})
	}
	fork := func(id string) {
		t.Helper()
		if err := s.Fork(id); err != nil {
			t.Fatal(err)
		}
	}
	turn("brief-w1", "first", "first brief")
	root := s.Head()
	call("agent_workflow_run", "split")
	sharedCall := s.Head()
	result("split", "1")
	fork(sharedCall)
	turn("user", "direct", "taking over while the earlier call finishes")
	result("split", "2")
	result("split", "99") // already consumed on this branch
	call("agent_workflow_run", "direct")
	result("direct", "3")
	fork(root)
	result("split", "99") // the call exists only on a sibling
	turn("shell-job:task:1", "resume", "<task-notification>outcome</task-notification>")
	call("agent_workflow_run", "notice")
	result("notice", "4")
	turn("followup-w2-3", "followup", "next task")
	if _, err := s.AppendCompaction(Compaction{Summary: "shortened"}); err != nil {
		t.Fatal(err)
	}
	call("agent_workflow_run", "old")
	call("other", "old")
	result("old", "99") // the ID was reissued to another tool
	call("agent_workflow_run", "last")
	result("last", "5")
	if err := s.ForkWithMessages("", []llm.Message{llm.UserText("new branch")}); err != nil {
		t.Fatal(err)
	}
	cold, err := Open(s.Path())
	if err != nil {
		t.Fatal(err)
	}
	want := []ToolReceipt{
		{"brief-w1", "first", json.RawMessage("1")},
		{"brief-w1", "first", json.RawMessage("2")},
		{"user", "direct", json.RawMessage("3")},
		{"brief-w1", "resume", json.RawMessage("4")},
		{"followup-w2-3", "followup", json.RawMessage("5")},
	}
	if got := cold.ToolReceipts("agent_workflow_run"); !reflect.DeepEqual(got, want) {
		t.Fatalf("receipts after reopen = %+v, want %+v", got, want)
	}
	if got := cold.TimedMessages(""); len(got) != 1 || got[0].Message.Text() != "new branch" {
		t.Fatalf("receipts lookup changed the visible branch: %+v", got)
	}
}

func TestToolReceiptsDoNotInferOriginsAcrossMissingRecords(t *testing.T) {
	brief := llm.UserText("delegated task")
	brief.InboxID, brief.RunID = "brief-w1", "turn"
	call := llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{{Type: llm.BlockToolUse, ID: "call", Name: "workflow"}}}
	result := llm.Message{Role: llm.RoleUser, Content: []llm.Block{{Type: llm.BlockToolResult, ToolUseID: "call", Details: json.RawMessage("1")}}}
	records := []Record{
		{ID: "a", Type: "message", Message: &brief},
		{ID: "b", Type: "message", ParentID: "missing", Message: &call},
		{ID: "c", Type: "message", ParentID: "b", Message: &result},
		{ID: "d", Type: "message", ParentID: "c", Message: &call},
		{ID: "e", Type: "message", ParentID: "d", Message: &result, BatchID: "torn", BatchSize: 2},
	}
	var data bytes.Buffer
	for _, record := range records {
		if err := json.NewEncoder(&data).Encode(record); err != nil {
			t.Fatal(err)
		}
	}
	s, err := Read(&data)
	if err != nil {
		t.Fatal(err)
	}
	if got := s.ToolReceipts("workflow"); len(got) != 1 || got[0].InboxID != "" || got[0].RunID != "" {
		t.Fatalf("damaged or incomplete records produced a delegated receipt: %+v", got)
	}
}
