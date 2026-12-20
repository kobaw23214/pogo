package web

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/session"
)

const handoffElement = "<page-element source=\"site\" url=\"https://site/\">\nobservation_ref: p7\nelement: button \"导出\"\n</page-element>"

func handoffGuide(nested ...MessageInputPart) MessageInputPart {
	return MessageInputPart{Type: "shortcut", ShortcutID: "writing-guide", Title: "写作要求", Text: "三段式", Parts: nested}
}

func TestHandoffReadsReferencesBackFromBlocks(t *testing.T) {
	parts := []MessageInputPart{
		{Type: "text", Text: "按附上的要求写"},
		handoffGuide(MessageInputPart{Type: "text", Text: "三段式：背景、做法、结果"}, MessageInputPart{Type: "skill", Name: "docs"}),
		{Type: "skill", Name: "pdf"},
		{Type: "mcp", Server: "github", Name: "search_issues"},
		{Type: "element", Text: handoffElement, Favicon: ""},
		{Type: "file", Path: "uploads/brief.pdf", AsFile: true},
	}
	files := map[string][]llm.Block{inputAttachmentKey(parts[5]): {{Type: llm.BlockFile, FilePath: "uploads/brief.pdf", FileName: "brief.pdf"}}}
	blocks := orderedInputBlocks(parts, files, routerReferenceBlocks(parts))
	for _, b := range blocks {
		if b.InputSkill != "" && !strings.Contains(b.Text, "You do not run it") {
			t.Errorf("the assistant sees a note for a Skill, not its body: %q", b.Text)
		}
	}
	got := referencePartsFromBlocks(blocks)
	want := []MessageInputPart{parts[1], parts[2], parts[3], parts[4], parts[5]}
	if !reflect.DeepEqual(got, want) {
		g, _ := json.Marshal(got)
		w, _ := json.Marshal(want)
		t.Fatalf("references read back\n got %s\nwant %s", g, w)
	}
}

func userRefs(refs ...MessageInputPart) llm.Message {
	parts := append([]MessageInputPart{{Type: "text", Text: "看这个"}}, refs...)
	return llm.Message{Role: llm.RoleUser, Content: orderedInputBlocks(parts, nil, routerReferenceBlocks(parts))}
}

func handoff(id, action string) llm.Message {
	return llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{{Type: llm.BlockToolUse, ID: id, Name: WorkItemNameForTest, Input: json.RawMessage(fmt.Sprintf(`{"action":%q}`, action))}}}
}

func handoffResult(id string, failed bool) llm.Message {
	return llm.Message{Role: llm.RoleUser, Content: []llm.Block{{Type: llm.BlockToolResult, ToolUseID: id, IsError: failed, Text: "ok"}}}
}

func TestReferencesWaitForTheNextHandoff(t *testing.T) {
	a, b, c := MessageInputPart{Type: "skill", Name: "a"}, MessageInputPart{Type: "skill", Name: "b"}, MessageInputPart{Type: "skill", Name: "c"}
	msgs := []llm.Message{
		userRefs(a), handoff("t1", "start"), handoffResult("t1", false),
		userRefs(b), {Role: llm.RoleAssistant, Content: []llm.Block{{Type: llm.BlockText, Text: "写到哪个文件？"}}},
		userRefs(c),
		handoff("t2", "read"), handoffResult("t2", false), // reading is not a hand-off
	}
	if got := referencesSinceHandoff(msgs); !reflect.DeepEqual(got, []MessageInputPart{b, c}) {
		t.Fatalf("after a clarifying question: %+v", got)
	}
	failed := []llm.Message{userRefs(a), handoff("t1", "send"), handoffResult("t1", true), userRefs(b)}
	if got := referencesSinceHandoff(failed); !reflect.DeepEqual(got, []MessageInputPart{a, b}) {
		t.Fatalf("a failed hand-off carried nothing: %+v", got)
	}
	var long []llm.Message
	for i := 0; i < handoffMessages+2; i++ {
		long = append(long, userRefs(MessageInputPart{Type: "skill", Name: fmt.Sprintf("s%d", i)}))
	}
	got := referencesSinceHandoff(long)
	if len(got) != handoffMessages || got[0].Name != "s2" || got[len(got)-1].Name != fmt.Sprintf("s%d", handoffMessages+1) {
		t.Fatalf("looks back %d user messages: %+v", handoffMessages, got)
	}
}

func TestAssistantHandsOnWhatTheUserAttached(t *testing.T) {
	h, _ := newAssistantHarness(t)
	a := createStudioAgent(t, h, "Assistant", "", "ready")
	router := ensureRouter(t, h, a.ID)

	// A shortcut that carries a Skill reaches the assistant (it runs no
	// Skill, so it does not check them) ...
	parts := []MessageInputPart{
		{Type: "text", Text: "按附上的要求写一份说明"},
		handoffGuide(MessageInputPart{Type: "text", Text: "三段式：背景、做法、结果"}, MessageInputPart{Type: "skill", Name: "no-such-skill"}),
		{Type: "element", Text: handoffElement},
	}
	body, _ := json.Marshal(map[string]any{"prompt": "按附上的要求写一份说明", "parts": parts, "input_layout": "top"})
	s := h.stream(router, "")
	if first := s.next(t); first.Type != EvSnapshot {
		t.Fatalf("first frame = %s", first.Type)
	}
	h.post("/api/sessions/"+router+"/messages", string(body), 202)
	if end := s.wait(t, EvRunEnd); end.Error != "" {
		t.Fatalf("router run: %s", end.Error)
	}
	s.close()
	items := waitAssistant(t, h, a.ID, func(items []workStatus) bool { return len(items) == 1 && items[0].State == "done" })
	if items[0].References != 2 {
		t.Fatalf("references with the brief = %d, want 2 (the shortcut and the page element)", items[0].References)
	}

	// ... and the conversation doing the work gets them with the brief, as
	// the user attached them, minus what it cannot take, which is named.
	store, err := session.Open(h.mgr.transcriptPath(items[0].WorkerSessionID))
	if err != nil {
		t.Fatal(err)
	}
	var brief *llm.Message
	for _, tm := range store.TimedMessages("") {
		if tm.Message.Role == llm.RoleUser && tm.Message.InboxID == "brief-"+items[0].ID {
			m := tm.Message
			brief = &m
		}
	}
	if brief == nil {
		t.Fatal("no brief in the worker conversation")
	}
	got := referencePartsFromBlocks(brief.Content)
	want := []MessageInputPart{handoffGuide(MessageInputPart{Type: "text", Text: "三段式：背景、做法、结果"}), {Type: "element", Text: handoffElement}}
	if !reflect.DeepEqual(got, want) {
		g, _ := json.Marshal(got)
		t.Fatalf("worker got %s", g)
	}
	text := studioMessageText(*brief)
	for _, wantText := range []string{"助理转来的任务", "快捷方式「写作要求」里的技能「no-such-skill」", "下面是用户随这件事附上的引用"} {
		if !strings.Contains(text, wantText) {
			t.Errorf("brief lacks %q:\n%s", wantText, text)
		}
	}
	if !strings.HasPrefix(strings.TrimSpace(brief.Content[0].Text), "#") && !strings.Contains(brief.Content[0].Text, "助理转来的任务") {
		t.Errorf("the brief comes first: %q", brief.Content[0].Text)
	}
}
