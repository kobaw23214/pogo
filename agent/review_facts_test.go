package agent

import (
	"encoding/json"
	"testing"

	"github.com/yosukeno/pogo/llm"
)

// A whole conversation's facts: every write and edit that went through, with
// its patch; the commands with how they ended; what the user said, without
// the harness's notices; the test files among the changes.
func TestCollectConversationFacts(t *testing.T) {
	call := func(id, name, input string) llm.Block {
		return llm.Block{Type: llm.BlockToolUse, ID: id, Name: name, Input: json.RawMessage(input)}
	}
	result := func(id, details string, isError bool) llm.Block {
		return llm.Block{Type: llm.BlockToolResult, ToolUseID: id, Details: json.RawMessage(details), IsError: isError, Text: "ok"}
	}
	msgs := []llm.Message{
		llm.UserText("写一个 calc.py"),
		{Role: llm.RoleAssistant, Content: []llm.Block{
			call("w1", "write", `{"path":"calc.py","content":"def f(): pass\n"}`),
			call("w2", "write", `{"path":"fail.py","content":"x"}`),
		}},
		{Role: llm.RoleUser, Content: []llm.Block{
			result("w1", `{"path":"calc.py","patch":"@@ -0,0 +1 @@\n+def f(): pass\n"}`, false),
			result("w2", `{}`, true),
		}},
		{Role: llm.RoleAssistant, Content: []llm.Block{call("b1", "bash", `{"command":"python -m pytest"}`)}},
		{Role: llm.RoleUser, Content: []llm.Block{result("b1", `{"command":"python -m pytest","exit_code":1}`, false)}},
		{Role: llm.RoleAssistant, Content: []llm.Block{{Type: llm.BlockText, Text: "写好了。"}}},
		llm.UserText(NoticePrefix + "a notice of the loop's own"),
		llm.UserText("再加测试"),
		{Role: llm.RoleAssistant, Content: []llm.Block{call("e1", "edit", `{"path":"test_calc.py","edits":[]}`)}},
		{Role: llm.RoleUser, Content: []llm.Block{result("e1", `{"path":"test_calc.py","diff":"@@ -1 +1 @@\n-a\n+b\n"}`, false)}},
		// A call the conversation stopped under: no result, left out.
		{Role: llm.RoleAssistant, Content: []llm.Block{call("w3", "write", `{"path":"late.py","content":"x"}`)}},
	}
	f := CollectConversationFacts(msgs)
	if len(f.Changes) != 2 || f.Changes[0].Path != "calc.py" || f.Changes[0].Patch == "" || f.Changes[1].Path != "test_calc.py" || f.Changes[1].Patch == "" {
		t.Errorf("changes: %+v", f.Changes)
	}
	if len(f.Commands) != 1 || f.Commands[0].Command != "python -m pytest" || f.Commands[0].Status != "exit 1" {
		t.Errorf("commands: %+v", f.Commands)
	}
	if len(f.Asked) != 2 || f.Asked[0] != "写一个 calc.py" || f.Asked[1] != "再加测试" {
		t.Errorf("asked: %q", f.Asked)
	}
	if len(f.TestFiles) != 1 || f.TestFiles[0] != "test_calc.py" {
		t.Errorf("test files: %q", f.TestFiles)
	}
	if f.Plan != "" {
		t.Errorf("a plan out of nowhere: %q", f.Plan)
	}
}
