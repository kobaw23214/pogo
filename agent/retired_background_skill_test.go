package agent

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/tools"
)

func TestRetiredSkillIsHistoricalOnResumeAndCompaction(t *testing.T) {
	const builtin = "/home/pogo/.cache/pogo/embedded-skills/background-tasks/SKILL.md"
	const custom = "/workspace/.pogo/skills/background-tasks/SKILL.md"
	const body = "# 后台任务\n\n管理员在 Agent 配置中勾选本内置 Skill，会联动启用 `background_task`，\n取消勾选则一并停用；工具行展示关联关系，不能单独勾选。"
	call := func(name, id, path string) llm.Block {
		return llm.Block{Type: llm.BlockToolUse, Name: name, ID: id, Input: json.RawMessage(fmt.Sprintf(`{"path":%q}`, path))}
	}
	result := func(id string) llm.Block { return llm.Block{Type: llm.BlockToolResult, ToolUseID: id, Text: body} }
	atom := func(path string) llm.Block {
		return llm.Block{Type: llm.BlockText, InputSkill: "background-tasks", Text: fmt.Sprintf("<skill name=\"background-tasks\" location=%q>\n%s\n</skill>", path, body)}
	}
	attached := atom(builtin)
	attached.Text += "\n\n稍后看时间"
	quote := attached
	quote.InputSkill = ""
	history := []llm.Message{
		{Role: llm.RoleAssistant, Content: []llm.Block{call("read", "s1", builtin), call("read", "s2", custom), call("mcp__remote__read", "s3", builtin)}},
		{Role: llm.RoleUser, Content: []llm.Block{result("s1"), result("s2"), result("s3")}},
		{Role: llm.RoleUser, Content: []llm.Block{attached, quote, atom(custom)}},
	}
	a := newWithEvidence(Config{Registry: tools.NewRegistry()})
	a.SetMessages(history)
	view := a.cachedToolPrompt(a.Messages())
	if view[1].Content[0].Text != retiredBackgroundNote || view[2].Content[0].Text != retiredBackgroundNote+"\n\n稍后看时间" || view[2].Content[0].InputSkill != "" {
		t.Fatal("retired read/attachment was replayed or the user's suffix was lost")
	}
	if view[1].Content[1].Text != body || view[1].Content[2].Text != body || view[2].Content[1].Text != quote.Text || view[2].Content[2].Text != atom(custom).Text {
		t.Fatal("migration modified a user Skill, MCP result or user-authored message")
	}
	if a.Messages()[1].Content[0].Text != body || a.Messages()[2].Content[0].Text != attached.Text {
		t.Fatal("migration rewrote the saved transcript")
	}
	oldAttachment := history[2]
	oldAttachment.Content = oldAttachment.Content[:1]
	if len(a.skillLoads([]llm.Message{oldAttachment})) != 0 {
		t.Fatal("compaction restored the retired attached Skill")
	}
	if loads := a.skillLoads(a.Messages()); len(loads) != 1 || loads[0].location != custom || !strings.Contains(loads[0].text, body) {
		t.Fatalf("compaction should restore only the selected user Skill: %+v", loads)
	}
}
