package agent

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"github.com/yosukeno/pogo/llm"
)

// Older Pogo binaries bundled and advertised a schedule/sentinel Skill. Its
// selections disappear with the live catalog, but its body can still be present
// as a read result or an attached Skill in an existing session.
const retiredBackgroundSkill = "background-tasks"
const retiredBackgroundNote = "[The built-in background-tasks Skill was retired. See the current Bash tool definition.]"

func retiredBackgroundSkillPath(location string) bool {
	if !filepath.IsAbs(location) {
		return false
	}
	cache, _ := os.UserCacheDir()
	roots := []string{"/opt/skills", "/home/pogo/.cache/pogo/embedded-skills", os.Getenv("POGO_EMBEDDED_SKILLS_DIR"), filepath.Join(os.TempDir(), "pogo-embedded-skills")}
	if cache != "" {
		roots = append(roots, filepath.Join(cache, "pogo", "embedded-skills"))
	}
	for _, root := range roots {
		if root != "" && location == filepath.Join(root, retiredBackgroundSkill, "SKILL.md") {
			return true
		}
	}
	return false
}

// Identify the old built-in by its original text as well as its host location
// and call/attachment provenance. Ordinary user messages (including quotations),
// user-authored Skills, other tool results, and saved task receipts are history.
func retiredBackgroundSkillBlocks(messages []llm.Message) map[*llm.Block]string {
	const signature = "管理员在 Agent 配置中勾选本内置 Skill，会联动启用 `background_task`，\n取消勾选则一并停用；工具行展示关联关系，不能单独勾选。"
	var retired map[*llm.Block]string
	reads := map[string]bool{}
	for _, m := range messages {
		if m.Role == llm.RoleAssistant {
			clear(reads)
		}
		for i := range m.Content {
			b := &m.Content[i]
			if m.Role == llm.RoleAssistant && b.Type == llm.BlockToolUse && b.Name == "read" && b.ID != "" && strings.Contains(string(b.Input), retiredBackgroundSkill) {
				var args struct {
					Path  string   `json:"path"`
					Paths []string `json:"paths"`
				}
				if json.Unmarshal(b.Input, &args) == nil && len(args.Paths) == 0 && retiredBackgroundSkillPath(args.Path) {
					reads[b.ID] = true
				}
			}
			if m.Role != llm.RoleUser {
				continue
			}
			note := retiredBackgroundNote
			switch {
			case b.Type == llm.BlockToolResult && reads[b.ToolUseID] && !b.IsError && strings.Contains(b.Text, signature):
				prefix, _ := toolCitationPrefix(*b)
				note = prefix + note
			case b.Type == llm.BlockText && b.InputSkill == retiredBackgroundSkill:
				name, path, ok := parseSkillInvocation(b.Text)
				body, suffix, closed := strings.Cut(b.Text, "\n</skill>")
				if !ok || name != b.InputSkill || !retiredBackgroundSkillPath(path) || !closed || !strings.Contains(body, signature) {
					continue
				}
				note += suffix
			default:
				continue
			}
			if retired == nil {
				retired = map[*llm.Block]string{}
			}
			retired[b] = note
		}
	}
	return retired
}
