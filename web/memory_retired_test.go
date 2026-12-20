package web

import (
	"strings"
	"testing"

	"github.com/yosukeno/pogo/memory"
	"github.com/yosukeno/pogo/tools"
)

// Memory's rules name every retired tool: consolidation rewrites a note that
// says one is available, and the organizer retires one that only teaches it.
// Extraction does not record what tools are available at all.
func TestTheMemoryRulesNameEveryRetiredTool(t *testing.T) {
	for _, name := range tools.RetiredToolNames() {
		if !strings.Contains(consolidateAnalyzerPrompt, name) || !strings.Contains(consolidateOrganizerPrompt, name) {
			t.Errorf("the consolidation prompts do not name %s", name)
		}
	}
	if !strings.Contains(distillSystemPrompt, "某个工具或 Skill 可用、已启用或已停用") {
		t.Error("extraction may still record that a tool is available")
	}
}

// A note that names a retired tool is marked in the listing a session reads;
// the note itself is not touched.
func TestANoteNamingARetiredToolIsMarkedInTheListing(t *testing.T) {
	root := t.TempDir()
	old := memory.Note{Path: "background-task-first-registration.md", Type: memory.NoteProject,
		Description: "后台任务能力与首个一次性任务", Content: "2026-11-18 本 Agent 成功调用 `background_task`，内置 Skill 已启用。"}
	other := memory.Note{Path: "gold-sources.md", Type: memory.NoteReference, Description: "金价数据源", Content: "主源 gold-api，备源 goldprice.org。"}
	for _, n := range []memory.Note{old, other} {
		if _, err := memory.SaveNote(root, n, false); err != nil {
			t.Fatal(err)
		}
	}
	got := retiredToolNote(root, old.Path, "后台任务能力与首个一次性任务")
	if !strings.HasPrefix(got, "后台任务能力与首个一次性任务 ") || !strings.Contains(got, "retired tool") || !strings.Contains(got, "background_task") {
		t.Errorf("marked = %q", got)
	}
	if got := retiredToolNote(root, old.Path, ""); !strings.HasPrefix(got, "[names a retired tool") {
		t.Errorf("without a summary = %q", got)
	}
	if got := retiredToolNote(root, other.Path, "金价数据源"); got != "金价数据源" {
		t.Errorf("an ordinary note = %q", got)
	}
	note, err := memory.ReadNote(root, old.Path)
	if err != nil || strings.TrimSpace(note.Content) != old.Content {
		t.Errorf("the note changed: %+v, %v", note, err)
	}
}
