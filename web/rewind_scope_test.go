package web

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yosukeno/pogo/llm"
)

// A conversation's checkpoints cover the whole workspace, every Agent's
// folder in it. Taking one Agent's turn back — the changes panel's undo,
// "回到这里" with the files — must leave what another Agent's conversation
// changed or made since exactly as it is.
func TestFileRewindsStayInTheConversationsFolder(t *testing.T) {
	write := func(path, content string) llm.Response {
		return llm.Response{
			Message: llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{
				{Type: llm.BlockToolUse, ID: "w_" + path + content, Name: "write",
					Input: json.RawMessage(fmt.Sprintf(`{"path":%q,"content":%q}`, path, content))},
			}},
			StopReason: llm.StopToolUse,
		}
	}
	h, _ := newStudioHarness(t, []llm.Response{
		write("a.txt", "v2"), textTurn("done"),
		write("a.txt", "v3"), textTurn("done"),
	})
	agentA := createStudioAgent(t, h, "A", "简短回答。", "ready")
	agentB := createStudioAgent(t, h, "B", "简短回答。", "ready")
	sidA := startStudioConversation(t, h, agentA.ID)
	folderA := h.session(sidA).cwd
	folderB := h.session(startStudioConversation(t, h, agentB.ID)).cwd
	if filepath.Dir(folderA) != filepath.Dir(folderB) || folderA == folderB {
		t.Fatalf("the two Agents' folders: %s and %s", folderA, folderB)
	}
	put := func(dir, name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	read := func(dir, name string) string {
		t.Helper()
		got, err := os.ReadFile(filepath.Join(dir, name))
		if os.IsNotExist(err) {
			return "(none)"
		}
		if err != nil {
			t.Fatal(err)
		}
		return string(got)
	}
	put(folderA, "a.txt", "v1")
	put(folderB, "b-old.txt", "before")
	h.setPolicy(sidA, ModeAuto, 0)

	run := func(prompt string) {
		t.Helper()
		s := h.start(sidA, prompt)
		s.wait(t, EvRunEnd)
		s.close()
	}
	// B's conversation, after A's turn began: one file changed, one made.
	others := func(stamp string) {
		t.Helper()
		put(folderB, "b-old.txt", "changed "+stamp)
		put(folderB, "b-new-"+stamp+".txt", "made "+stamp)
	}
	userMessage := func(n int) string {
		t.Helper()
		k := 0
		for _, m := range h.session(sidA).Hub().Snapshot().Messages {
			if m.Role == "user" {
				if k++; k == n {
					return m.ID
				}
			}
		}
		t.Fatalf("no user message %d", n)
		return ""
	}
	rewind := func(n int, mode string, status int) {
		t.Helper()
		h.post("/api/sessions/"+sidA+"/control", fmt.Sprintf(`{"action":"rewind","message_id":%q,"mode":%q}`, userMessage(n), mode), status)
	}

	run("first")
	others("1")
	if read(folderA, "a.txt") != "v2" {
		t.Fatalf("a.txt = %q before the undo, want v2", read(folderA, "a.txt"))
	}

	// What the rewind dialog lists: this conversation's folder only.
	resp := h.do(http.MethodPost, "/api/sessions/"+sidA+"/control", fmt.Sprintf(`{"action":"rewind_preview","message_id":%q}`, userMessage(1)))
	var preview struct {
		Changes []FileChange `json:"changes"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&preview); err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if len(preview.Changes) != 1 || !strings.HasSuffix(preview.Changes[0].Path, "/a.txt") {
		t.Errorf("preview = %+v, want a.txt alone", preview.Changes)
	}

	// The changes panel's undo of the round: a "files" rewind without paths.
	rewind(1, "files", http.StatusOK)
	if got := read(folderA, "a.txt"); got != "v1" {
		t.Errorf("a.txt = %q after the undo, want v1", got)
	}
	if got := read(folderB, "b-old.txt"); got != "changed 1" {
		t.Errorf("another Agent's changed file went back: %q", got)
	}
	if got := read(folderB, "b-new-1.txt"); got != "made 1" {
		t.Errorf("another Agent's new file was taken: %q", got)
	}

	// "回到这里" with the files restored: "both".
	firstTurn := len(h.session(sidA).Hub().Snapshot().Messages)
	run("second")
	others("2")
	if read(folderA, "a.txt") != "v3" {
		t.Fatalf("a.txt = %q before going back, want v3", read(folderA, "a.txt"))
	}
	rewind(2, "both", http.StatusOK)
	if got := read(folderA, "a.txt"); got != "v1" {
		t.Errorf("a.txt = %q after going back, want v1 as the second turn began", got)
	}
	if got := read(folderB, "b-old.txt"); got != "changed 2" {
		t.Errorf("going back took another Agent's change: %q", got)
	}
	for _, name := range []string{"b-new-1.txt", "b-new-2.txt"} {
		if got := read(folderB, name); !strings.HasPrefix(got, "made ") {
			t.Errorf("going back took another Agent's %s: %q", name, got)
		}
	}
	if n := len(h.session(sidA).Hub().Snapshot().Messages); n != firstTurn {
		t.Errorf("messages after going back = %d, want the first turn's %d", n, firstTurn)
	}
}

// The files a request names stay in the conversation's folder: a turn card's
// list, the changes panel's one file. "../", an absolute path elsewhere and a
// path that leaves through a link are refused, and nothing is touched.
func TestRewindPathsStayInTheConversationsFolder(t *testing.T) {
	h, _ := newStudioHarness(t, []llm.Response{textTurn("done")})
	agentA := createStudioAgent(t, h, "A", "简短回答。", "ready")
	agentB := createStudioAgent(t, h, "B", "简短回答。", "ready")
	sidA := startStudioConversation(t, h, agentA.ID)
	sess := h.session(sidA)
	folderA, folderB := sess.cwd, h.session(startStudioConversation(t, h, agentB.ID)).cwd
	s := h.start(sidA, "first")
	s.wait(t, EvRunEnd)
	s.close()
	if err := os.WriteFile(filepath.Join(folderB, "keep.txt"), []byte("B's"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(folderB, filepath.Join(folderA, "to-b")); err != nil {
		t.Fatal(err)
	}
	u := sess.Hub().Snapshot().Messages[0].ID
	before := len(sess.Hub().Snapshot().Messages)
	rootRel, err := filepath.Rel(sess.shadow.Root(), filepath.Join(folderB, "keep.txt"))
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ mode, path string }{
		{"turn", "../" + filepath.Base(folderB) + "/keep.txt"},
		{"turn", filepath.Join(folderB, "keep.txt")},
		{"turn", "to-b/keep.txt"},
		{"files", filepath.ToSlash(rootRel)},
		{"files", filepath.Join(folderB, "keep.txt")},
		{"both", filepath.ToSlash(rootRel)},
	} {
		body, _ := json.Marshal(map[string]any{"action": "rewind", "message_id": u, "mode": c.mode, "paths": []string{c.path}})
		h.post("/api/sessions/"+sidA+"/control", string(body), http.StatusBadRequest)
	}
	if got, _ := os.ReadFile(filepath.Join(folderB, "keep.txt")); string(got) != "B's" {
		t.Errorf("a refused rewind touched another Agent's file: %q", got)
	}
	if n := len(sess.Hub().Snapshot().Messages); n != before {
		t.Errorf("a refused \"both\" moved the conversation: %d messages, want %d", n, before)
	}
}
