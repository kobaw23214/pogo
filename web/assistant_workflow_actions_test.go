package web

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/session"
)

func TestAssistantWorkflowReceiptsStayWithOriginatingDelegation(t *testing.T) {
	dir := t.TempDir()
	store, err := session.Create(dir, "", "test")
	if err != nil {
		t.Fatal(err)
	}
	add := func(m llm.Message) {
		t.Helper()
		if err := store.Append(m); err != nil {
			t.Fatal(err)
		}
	}
	turn := func(inbox, run string) {
		add(llm.Message{Role: llm.RoleUser, InboxID: inbox, RunID: run, Content: []llm.Block{{Type: llm.BlockText, Text: "review the workflow"}}})
	}
	admit := func(tool, run, agent string, reused, failed bool) {
		details, err := json.Marshal(map[string]any{
			"type": "agent_workflow", "group": "run", "action": "trial",
			"result": map[string]any{"ok": true, "reused": reused, "agent_id": agent, "run": map[string]string{"id": run, "workflow_id": "draft"}},
		})
		if err != nil {
			t.Fatal(err)
		}
		// Older saved tool calls do not have their own RunID.
		add(llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{{Type: llm.BlockToolUse, ID: tool, Name: "agent_workflow_run"}}})
		add(llm.Message{Role: llm.RoleUser, Content: []llm.Block{{Type: llm.BlockToolResult, ToolUseID: tool, Details: details, IsError: failed}}})
	}
	turn("brief-w1", "turn-1")
	admit("a", "trial-1", "research", false, false)
	turn("", "turn-direct")
	admit("b", "direct", "research", false, false)
	turn("followup-w2-3", "turn-2")
	admit("c", "direct", "research", true, false)
	admit("d", "trial-2", "research", false, false)
	admit("e", "another", "other-agent", false, false)
	admit("f", "failed", "research", false, true)
	add(llm.Message{Role: llm.RoleUser, RunID: "attachment-turn", Content: []llm.Block{{Type: llm.BlockFile, FilePath: "input.md"}}})
	admit("g", "own-trial", "research", false, false)
	want := map[string]workflowReceiptOwner{"trial-1": {"w1", "turn-1", "draft"}, "trial-2": {"w2", "turn-2", "draft"}, "direct": {}, "own-trial": {}}
	if got := workflowReceiptOwners(store, "research"); !reflect.DeepEqual(got, want) {
		t.Fatalf("receipts = %+v, want %+v", got, want)
	}
	// Historical receipts remain reachable after a real rewind and cold reopen.
	if err := store.Fork(""); err != nil {
		t.Fatal(err)
	}
	m := &Manager{cfg: Config{SessionDir: dir}}
	sid := strings.TrimSuffix(filepath.Base(store.Path()), ".jsonl")
	lookup := func(run string) workflowReceiptOwner { return m.assistantWorkflowReceipt("research", sid, run) }
	if got := lookup("trial-1"); got != want["trial-1"] {
		t.Fatalf("cold lookup = %+v", got)
	}
	var index *workflowReceiptIndex
	m.assistant.workflowReceipts.Range(func(_, value any) bool { index = value.(*workflowReceiptIndex); return false })
	scannedSize := index.file.Size()
	turn("brief-w3", "turn-3")
	admit("new", "trial-3", "research", false, false)
	if got := lookup("trial-1"); got != want["trial-1"] || index.file.Size() != scannedSize {
		t.Fatal("ordinary appends forced the historical receipt to rescan")
	}
	if got := lookup("trial-3"); got != (workflowReceiptOwner{"w3", "turn-3", "draft"}) {
		t.Fatalf("new admission = %+v", got)
	}
	if got := m.assistantWorkflowReceipt("other-agent", sid, "trial-1"); got.work != "" {
		t.Fatal("receipt cache leaked across agent scope")
	}
	replacement, err := session.Create(dir, "", "replacement")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(replacement.Path(), store.Path()); err != nil {
		t.Fatal(err)
	}
	if got := lookup("trial-1"); got.work != "" {
		t.Fatal("replaced transcript returned a stale receipt")
	}
}
