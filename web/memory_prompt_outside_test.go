package web

import (
	"strings"
	"testing"

	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/memory"
)

// A note a run wrote down after reading outside content, not checked since,
// is marked in the memory listing a conversation is given, and the listing
// says what the mark means; the user's own notes are not marked.
func TestTheListingMarksANoteWrittenAfterOutsideContent(t *testing.T) {
	h, cap := newStudioHarness(t, []llm.Response{textTurn("好的。")},
		func(c *Config) { c.Cwd = realTempDir(t); c.SessionDir = realTempDir(t) })
	a := createStudioAgent(t, h, "记忆员", "记住结论", "ready")
	dir := h.mgr.agentMemoryDir(nil, a.ID)
	seedNote(t, dir, "release.md", memory.OriginSession, "", "发布目录是 /srv/app。")
	if _, err := memory.SaveNote(dir, memory.Note{Path: "from-page.md", Type: memory.NoteProject, Content: "页面上说端口是 7070。",
		Origin: memory.OriginDistill, SourceSession: "page", ExternalInput: true}, true); err != nil {
		t.Fatal(err)
	}
	sess := startStudioConversation(t, h, a.ID)
	h.start(sess, "发布在哪").wait(t, EvRunEnd)
	systems, _, _, _ := cap.snapshot()
	if len(systems) == 0 {
		t.Fatal("no model call")
	}
	var page, release string
	for _, line := range strings.Split(systems[0], "\n") {
		switch {
		case strings.Contains(line, `path="from-page.md"`):
			page = line
		case strings.Contains(line, `path="release.md"`):
			release = line
		}
	}
	if !strings.Contains(page, `inputs="external"`) || release == "" || strings.Contains(release, "inputs=") {
		t.Errorf("listing lines: %q and %q", page, release)
	}
	if !strings.Contains(systems[0], `A note marked inputs="external"`) {
		t.Errorf("the mark is not explained:\n%s", systems[0])
	}
}
