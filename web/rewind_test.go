package web

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/yosukeno/pogo/llm"
)

func TestRewindRejectsAnUnknownMode(t *testing.T) {
	h := filesHarness(t)
	sid := h.createSession()
	h.post("/api/sessions/"+sid+"/control",
		`{"action":"rewind","message_id":"anything","mode":"everything"}`,
		http.StatusBadRequest)
	// An absent mode is the same mistake: a rewind is destructive, so there is
	// deliberately no default half to guess at.
	h.post("/api/sessions/"+sid+"/control",
		`{"action":"rewind","message_id":"anything"}`,
		http.StatusBadRequest)
}

// The third mode's whole claim: the files go back and the conversation does not
// move. If the fork leaked into this path the message count would drop, and the
// turn whose reasoning the user wanted to keep would be gone with it.
//
// The subset case rides along, because the two together are the feature: restore
// one of the two files this turn wrote, keep the other, keep the chat.
func TestRewindFilesOnlyLeavesTheConversationAlone(t *testing.T) {
	writeTurn := func(path, content string) llm.Response {
		return llm.Response{
			Message: llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{
				{Type: llm.BlockToolUse, ID: "w_" + path, Name: "write",
					Input: json.RawMessage(fmt.Sprintf(`{"path":%q,"content":%q}`, path, content))},
			}},
			StopReason: llm.StopToolUse,
		}
	}
	h := newHarness(t, scriptedTurns(
		textTurn("one"),
		writeTurn("x.txt", "v2"),
		writeTurn("y.txt", "v2"),
		textTurn("two"),
	))
	sid := h.createSession()
	h.setPolicy(sid, ModeAuto, 0)

	ws := h.mgr.cfg.Cwd
	for _, name := range []string{"x.txt", "y.txt"} {
		if err := os.WriteFile(filepath.Join(ws, name), []byte("v1"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	s1 := h.start(sid, "first")
	s1.wait(t, EvRunEnd)
	s1.close()
	s2 := h.start(sid, "second")
	s2.wait(t, EvRunEnd)
	s2.close()

	// The count is not asserted against a literal: a turn contributes more than
	// one message and the exact number is the scripted turns' business, not this
	// test's. What matters is that it does not change.
	before := len(h.session(sid).Hub().Snapshot().Messages)
	u2 := h.session(sid).Hub().Snapshot().Messages[2]

	// Only x.txt is named, so only x.txt moves.
	h.post("/api/sessions/"+sid+"/control",
		fmt.Sprintf(`{"action":"rewind","message_id":%q,"mode":"files","paths":["x.txt"]}`, u2.ID),
		http.StatusOK)

	if got := len(h.session(sid).Hub().Snapshot().Messages); got != before {
		t.Errorf("messages = %d, want %d: a files-only rewind must not fork", got, before)
	}
	if got, _ := os.ReadFile(filepath.Join(ws, "x.txt")); string(got) != "v1" {
		t.Errorf("x.txt = %q, want v1 restored", got)
	}
	if got, _ := os.ReadFile(filepath.Join(ws, "y.txt")); string(got) != "v2" {
		t.Errorf("y.txt = %q, want it left at v2: it was not named", got)
	}

	// The session is still usable afterwards — the agent's message list was not
	// rebuilt, so the next run continues the same conversation.
	s3 := h.start(sid, "third")
	s3.wait(t, EvRunEnd)
	s3.close()
	if got := len(h.session(sid).Hub().Snapshot().Messages); got <= before {
		t.Errorf("messages after another run = %d, want more than %d", got, before)
	}
}

// writeHookScript writes a hook that records that it ran. Written through sh so
// it works wherever git can run a hook at all, including git-for-windows, which
// ships its own sh and ignores the execute bit.
