package web

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/memory"
)

// turnQueue answers model calls from a list the test refills, whatever number
// the harness gives a call: the next turn in the list, then "done".
type turnQueue struct {
	mu    sync.Mutex
	turns []llm.Response
}

func (q *turnQueue) respond(int) (llm.Response, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.turns) == 0 {
		return textTurn("done"), nil
	}
	next := q.turns[0]
	q.turns = q.turns[1:]
	return next, nil
}

func (q *turnQueue) set(turns ...llm.Response) {
	q.mu.Lock()
	q.turns = turns
	q.mu.Unlock()
}

// An account's memory directories stay inside its workspace, link or no link.
//
// Memory is a directory in the account's own workspace (.pogo/memory under its
// root, and under agents/<id> for each Agent), which a command of the
// account's can replace with a symbolic link. The directory was then handed to
// the file tools as a root they may read and write, with its links followed:
// read, write and edit worked on whatever the link pointed at — another
// account's workspace, the server's own files — and neither asks in the
// default mode. The notes behind the same path (the conversation's memory
// panel, the list in the prompt) were another account's.
func TestAMemoryDirectoryThroughALinkStaysInsideItsAccount(t *testing.T) {
	q := &turnQueue{}
	h := newMultiuserHarness(t, q.respond)
	aliceRoot := h.mgr.UserRoot(h.psrv.localIdentity("alice").Scope)
	bobRoot := h.mgr.UserRoot(h.psrv.localIdentity("bob").Scope)
	const secret, bobNote = "BOB_PRIVATE_KEY_7f3a", "BOB_NOTE_91c2"
	if err := os.WriteFile(filepath.Join(bobRoot, "secret.txt"), []byte(secret+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	bobMemory := memory.ProjectDir(bobRoot)
	if _, err := memory.SaveNote(bobMemory, memory.Note{Path: "bob-plan.md", Type: memory.NoteProject, Description: "bob's plan", Content: bobNote}, false); err != nil {
		t.Fatal(err)
	}
	status := func(method, path, body string) (int, string) {
		t.Helper()
		resp := h.doAs(aliceToken, method, path, body)
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(raw)
	}
	create := func(path, body string) string {
		t.Helper()
		code, raw := status(http.MethodPost, path, body)
		// An ordinary conversation answers with session_id, an Agent's with id.
		var out struct {
			SessionID string `json:"session_id"`
			ID        string `json:"id"`
		}
		if code != http.StatusCreated || json.Unmarshal([]byte(raw), &out) != nil || out.SessionID+out.ID == "" {
			t.Fatalf("POST %s: %d (%s)", path, code, raw)
		}
		return out.SessionID + out.ID
	}
	// run sends a prompt, lets the scripted turns play, and reports what the
	// run left in the transcript.
	run := func(sid string, turns ...llm.Response) string {
		t.Helper()
		q.set(turns...)
		before, _ := os.ReadFile(filepath.Join(h.mgr.cfg.SessionDir, sid+".jsonl"))
		if code, body := status(http.MethodPost, "/api/sessions/"+sid+"/messages", `{"prompt":"go on"}`); code >= 300 {
			t.Fatalf("sending a message: %d (%s)", code, body)
		}
		var transcript []byte
		waitFor(t, 10*time.Second, func() bool {
			transcript, _ = os.ReadFile(filepath.Join(h.mgr.cfg.SessionDir, sid+".jsonl"))
			return strings.Count(string(transcript), `"done"`) > strings.Count(string(before), `"done"`)
		})
		return string(transcript)
	}
	relink := func(link, target string) {
		t.Helper()
		if err := os.RemoveAll(link); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, link); err != nil {
			t.Fatal(err)
		}
	}
	aliceMemory := memory.ProjectDir(aliceRoot)

	// 1. The account's memory directory is a link to another account's
	// workspace: the file tools of a new conversation do not reach there.
	relink(aliceMemory, bobRoot)
	sid := create("/api/sessions", `{}`)
	transcript := run(sid,
		toolTurn("read", `{"path":"`+filepath.Join(bobRoot, "secret.txt")+`"}`),
		toolTurn("write", `{"path":"`+filepath.Join(bobRoot, "planted.txt")+`","content":"x"}`),
		toolTurn("read", `{"path":"`+filepath.Join(aliceMemory, "secret.txt")+`"}`),
		toolTurn("write", `{"path":"`+filepath.Join(aliceMemory, "planted2.txt")+`","content":"x"}`))
	if !strings.Contains(transcript, "call_read") || !strings.Contains(transcript, "call_write") {
		t.Fatalf("the scripted tool calls did not run:\n%s", transcript)
	}
	if strings.Contains(transcript, secret) {
		t.Errorf("the read tool returned another account's file through the memory directory")
	}
	for _, name := range []string{"planted.txt", "planted2.txt"} {
		if _, err := os.Lstat(filepath.Join(bobRoot, name)); err == nil {
			t.Errorf("the write tool left %s in another account's workspace through the memory directory", name)
		}
	}

	// 2. It is a link to another account's memory directory: that account's
	// notes are not this conversation's, in the prompt or in its memory panel.
	relink(aliceMemory, bobMemory)
	sid = create("/api/sessions", `{}`)
	run(sid)
	// Bob has no conversation here: his notes in any prompt are in alice's.
	for _, prompt := range h.rec.systems() {
		if strings.Contains(prompt, "bob-plan") || strings.Contains(prompt, "bob's plan") {
			t.Errorf("the prompt lists another account's notes")
			break
		}
	}
	if code, body := status(http.MethodGet, "/api/sessions/"+sid+"/memory", ""); strings.Contains(body, "bob-plan") || strings.Contains(body, bobNote) {
		t.Errorf("the memory panel shows another account's notes: %d (%s)", code, body)
	}
	if code, body := status(http.MethodPut, "/api/sessions/"+sid+"/memory", `{"path":"alice-note.md","type":"project","content":"written by alice"}`); code < 400 {
		t.Errorf("a note was saved with the memory directory a link out of the workspace: %d (%s)", code, body)
	}
	if _, err := os.Lstat(filepath.Join(bobMemory, "alice-note.md")); err == nil {
		t.Errorf("a note was written into another account's memory")
	}
	if code, body := status(http.MethodDelete, "/api/sessions/"+sid+"/memory?path=bob-plan.md", ""); code < 400 {
		t.Errorf("a note was deleted with the memory directory a link out of the workspace: %d (%s)", code, body)
	}
	if note, err := memory.ReadNote(bobMemory, "bob-plan.md"); err != nil || !strings.Contains(note.Content, bobNote) {
		t.Errorf("another account's note is gone or changed: %v", err)
	}

	// 3. The same for an Agent's own memory directory, under agents/<id>.
	if err := os.RemoveAll(aliceMemory); err != nil {
		t.Fatal(err)
	}
	code, body := status(http.MethodPost, "/api/manage/agents", studioBody(studioAgentBody("Linked memory", "persona", "ready")))
	var a studioAgent
	if code != http.StatusCreated || json.Unmarshal([]byte(body), &a) != nil || a.ID == "" {
		t.Fatalf("creating an Agent: %d (%s)", code, body)
	}
	agentMemory := memory.ProjectDir(filepath.Join(aliceRoot, "agents", a.ID))
	relink(agentMemory, bobMemory)
	sid = create("/api/apps/"+a.ID+"/sessions", `{}`)
	if sess := h.session(sid); sess == nil || sess.memoryDir() != "" {
		t.Errorf("the Agent's conversation uses a memory directory that is a link out of the workspace")
	}
	if code, body := status(http.MethodGet, "/api/sessions/"+sid+"/memory", ""); strings.Contains(body, "bob-plan") || strings.Contains(body, bobNote) {
		t.Errorf("the Agent's memory panel shows another account's notes: %d (%s)", code, body)
	}
	if dir := h.mgr.agentMemoryDir(h.session(sid).owner, a.ID); dir != "" {
		t.Errorf("tidying the Agent's memory would work in %s, a link out of the workspace", dir)
	}
	transcript = run(sid, toolTurn("read", `{"path":"`+filepath.Join(bobMemory, "bob-plan.md")+`"}`))
	if !strings.Contains(transcript, "call_read") {
		t.Fatalf("the scripted tool call did not run:\n%s", transcript)
	}
	if strings.Contains(transcript, bobNote) {
		t.Errorf("the Agent's read tool returned another account's note through its memory directory")
	}

	// 4. A link that stays inside the workspace is the account's own
	// arrangement, and memory works through it as before.
	inside := filepath.Join(aliceRoot, "my-notes")
	if err := os.MkdirAll(inside, 0o755); err != nil {
		t.Fatal(err)
	}
	relink(aliceMemory, inside)
	sid = create("/api/sessions", `{}`)
	if code, body := status(http.MethodPut, "/api/sessions/"+sid+"/memory", `{"path":"alice-note.md","type":"project","content":"written by alice"}`); code != http.StatusOK {
		t.Errorf("saving a note through a link that stays inside the workspace: %d (%s)", code, body)
	}
	if code, body := status(http.MethodGet, "/api/sessions/"+sid+"/memory", ""); code != http.StatusOK || !strings.Contains(body, "alice-note.md") {
		t.Errorf("the memory panel through a link that stays inside the workspace: %d (%s)", code, body)
	}
	transcript = run(sid, toolTurn("write", `{"path":"`+filepath.Join(aliceMemory, "by-tool.md")+`","content":"x"}`))
	if _, err := os.Stat(filepath.Join(inside, "by-tool.md")); err != nil {
		t.Errorf("the write tool no longer reaches a memory directory linked inside the workspace: %v\n%s", err, transcript)
	}
}
