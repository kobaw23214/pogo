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

// First-use list #19: a turn's changes taken back stay taken back after a
// reload, and can be put back once — until the next turn starts.
func TestUndoneTurnIsRememberedAndCanBePutBackOnce(t *testing.T) {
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
		writeTurn("y.txt", "new"),
		textTurn("two"),
		textTurn("three"),
	))
	sid := h.createSession()
	h.setPolicy(sid, ModeAuto, 0)
	ws := h.mgr.cfg.Cwd
	if err := os.WriteFile(filepath.Join(ws, "x.txt"), []byte("v1"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, prompt := range []string{"first", "second"} {
		s := h.start(sid, prompt)
		s.wait(t, EvRunEnd)
		s.close()
	}
	read := func(name string) string {
		t.Helper()
		got, err := os.ReadFile(filepath.Join(ws, name))
		if os.IsNotExist(err) {
			return "(none)"
		}
		if err != nil {
			t.Fatal(err)
		}
		return string(got)
	}
	// The second turn's question, as the snapshot after a reload numbers it:
	// the hub's ids are rebuilt from the transcript, in the same order.
	second := func(want string) Message {
		t.Helper()
		m := h.session(sid).Hub().Snapshot().Messages[2]
		if m.Role != "user" || m.Content[0].Text != want {
			t.Fatalf("message 2 = %s %q, want the user's %q", m.Role, m.Content[0].Text, want)
		}
		return m
	}
	// The card's own list: the files the turn wrote, as the tools were given them.
	control := func(mode string, status int) {
		t.Helper()
		h.post("/api/sessions/"+sid+"/control",
			fmt.Sprintf(`{"action":"rewind","message_id":%q,"mode":%q,"paths":["x.txt","y.txt"]}`, second("second").ID, mode), status)
	}
	state := func(when string, undone, restorable bool) {
		t.Helper()
		m := second("second")
		if m.Undone != undone || m.Restorable != restorable {
			t.Errorf("%s: undone %v restorable %v, want %v %v", when, m.Undone, m.Restorable, undone, restorable)
		}
		for i, other := range h.session(sid).Hub().Snapshot().Messages {
			if i != 2 && (other.Undone || other.Restorable) {
				t.Errorf("%s: message %d (%s) marked too", when, i, other.ID)
			}
		}
	}
	reload := func() {
		t.Helper()
		h.mgr.evictAll()
	}

	state("before anything was taken back", false, false)
	// Something else written in the workspace since the turn began — another
	// conversation's, another Agent's folder: the checkpoints cover the whole
	// workspace, and taking this turn back must not take that with it.
	if err := os.MkdirAll(filepath.Join(ws, "elsewhere"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws, "elsewhere", "z.txt"), []byte("someone else's"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Taken back: the files go, the card can say so, and say it again after
	// a reload — the record is in the transcript, not only in memory.
	stream := h.stream(sid, "")
	if first := stream.next(t); first.Type != EvSnapshot {
		t.Fatalf("first frame = %s, want snapshot", first.Type)
	}
	control("turn", http.StatusOK)
	ev := stream.wait(t, EvTurnFiles)
	stream.close()
	if ev.MessageID != second("second").ID || !ev.Undone || !ev.Restorable {
		t.Errorf("turn_files = %+v, want the second message undone and restorable", ev)
	}
	if read("x.txt") != "v1" || read("y.txt") != "(none)" {
		t.Fatalf("after the undo: x.txt %q, y.txt %q; want v1 and none", read("x.txt"), read("y.txt"))
	}
	if got := read("elsewhere/z.txt"); got != "someone else's" {
		t.Fatalf("the undo took a file outside the turn with it: %q", got)
	}
	state("after the undo", true, true)
	reload()
	state("after the undo and a reload", true, true)

	// Put back: the files as they were just before the undo, and the card
	// back to offering the undo — after a reload too.
	control("redo", http.StatusOK)
	if read("x.txt") != "v2" || read("y.txt") != "new" {
		t.Fatalf("after putting back: x.txt %q, y.txt %q; want v2 and new", read("x.txt"), read("y.txt"))
	}
	if got := read("elsewhere/z.txt"); got != "someone else's" {
		t.Fatalf("putting back touched a file outside the turn: %q", got)
	}
	state("after putting back", false, false)
	reload()
	state("after putting back and a reload", false, false)
	// Once: there is nothing left to put back.
	control("redo", http.StatusUnprocessableEntity)

	// Taken back again, then the next turn starts: still taken back, but no
	// longer something to put back, since that turn works on the files the
	// undo left.
	control("turn", http.StatusOK)
	state("after the second undo", true, true)
	s3 := h.start(sid, "third")
	s3.wait(t, EvRunEnd)
	s3.close()
	state("after the next turn", true, false)
	control("redo", http.StatusUnprocessableEntity)
	if read("x.txt") != "v1" {
		t.Errorf("x.txt = %q after a refused put-back, want v1 left alone", read("x.txt"))
	}
	reload()
	state("after the next turn and a reload", true, false)
}

// A "files" rewind — the changes panel's, one file or all — is not a turn's
// changes taken back from its card: nothing is recorded, nothing offered
// back. And a turn rewind names its files.
func TestRewindOfSomeFilesIsNotATurnUndone(t *testing.T) {
	writeTurn := textTurn("done")
	h := newHarness(t, scriptedTurns(writeTurn))
	sid := h.createSession()
	s := h.start(sid, "first")
	s.wait(t, EvRunEnd)
	s.close()
	u := h.session(sid).Hub().Snapshot().Messages[0]
	h.post("/api/sessions/"+sid+"/control",
		fmt.Sprintf(`{"action":"rewind","message_id":%q,"mode":"files","paths":["x.txt"]}`, u.ID), http.StatusOK)
	h.post("/api/sessions/"+sid+"/control",
		fmt.Sprintf(`{"action":"rewind","message_id":%q,"mode":"files"}`, u.ID), http.StatusOK)
	h.post("/api/sessions/"+sid+"/control",
		fmt.Sprintf(`{"action":"rewind","message_id":%q,"mode":"turn","paths":[" "]}`, u.ID), http.StatusBadRequest)
	h.mgr.evictAll()
	if m := h.session(sid).Hub().Snapshot().Messages[0]; m.Undone || m.Restorable {
		t.Errorf("after a per-file restore: undone %v restorable %v, want neither", m.Undone, m.Restorable)
	}
	h.post("/api/sessions/"+sid+"/control",
		fmt.Sprintf(`{"action":"rewind","message_id":%q,"mode":"redo"}`, u.ID), http.StatusUnprocessableEntity)
}

// The hub numbers its messages itself; the transcript's ordinals become its
// ids when seeded, and the fold keeps one turn at most to put back.
func TestHubFoldsTurnFiles(t *testing.T) {
	h := NewHub()
	h.Publish(Event{Type: EvUserMessage, Text: "a"})
	h.Publish(Event{Type: EvUserMessage, Text: "b"})
	h.Publish(Event{Type: EvUserMessage, Text: "c"})
	ids := func() []string {
		var out []string
		for _, m := range h.Snapshot().Messages {
			out = append(out, m.ID)
		}
		return out
	}()
	marks := func() string {
		out := ""
		for _, m := range h.Snapshot().Messages {
			switch {
			case m.Restorable:
				out += "R"
			case m.Undone:
				out += "U"
			default:
				out += "."
			}
		}
		return out
	}
	h.SetTurnFiles([]int{1, 3}, 3)
	if got := marks(); got != "U.R" {
		t.Errorf("seeded = %s, want U.R", got)
	}
	h.Publish(Event{Type: EvTurnFiles, MessageID: ids[1], Undone: true, Restorable: true})
	if got := marks(); got != "URU" {
		t.Errorf("after undoing b = %s, want URU: only the latest can be put back", got)
	}
	h.Publish(Event{Type: EvTurnFiles, MessageID: ids[1]})
	if got := marks(); got != "U.U" {
		t.Errorf("after putting b back = %s, want U.U", got)
	}
	h.Publish(Event{Type: EvTurnFiles, MessageID: ids[2], Undone: true, Restorable: true})
	h.Publish(Event{Type: EvRunStart, RunID: "r"})
	if got := marks(); got != "U.U" {
		t.Errorf("after a run started = %s, want U.U", got)
	}
}
