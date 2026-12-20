package web

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yosukeno/pogo/agent"
	"github.com/yosukeno/pogo/tools"
)

// A conversation's working directory stays inside its account's workspace,
// link or no link.
//
// The path guard measures every path against the working directory with its
// symbolic links followed. A working directory that is itself a link therefore
// moves the guard to wherever the link leads, and an account's own commands
// can leave a link anywhere in its workspace. Two ways in, both open before:
// start a conversation in the link (the workspace only had to be a directory
// under the account's root by its spelling), or swap the directory of a
// conversation that already exists for a link. Either way the conversation's
// read and write tools worked on another account's files — or the server's
// users file and keys — with the server's own permissions.
func TestAWorkingDirectoryThroughALinkStaysInsideItsAccount(t *testing.T) {
	// Each run asks for "secret.txt" in its working directory, then answers
	// (ran, below, puts the read at the head of the queue).
	q := &turnQueue{}
	h := newMultiuserHarness(t, q.respond)
	aliceRoot := h.mgr.UserRoot(h.psrv.localIdentity("alice").Scope)
	bobRoot := h.mgr.UserRoot(h.psrv.localIdentity("bob").Scope)
	const secret = "BOB_PRIVATE_KEY_7f3a"
	if err := os.WriteFile(filepath.Join(bobRoot, "secret.txt"), []byte(secret+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	status := func(method, path, body string) (int, string) {
		t.Helper()
		resp := h.doAs(aliceToken, method, path, body)
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(raw)
	}
	create := func(workspace string) (int, string) {
		t.Helper()
		code, body := status(http.MethodPost, "/api/sessions", `{"workspace":"`+workspace+`"}`)
		var out struct {
			SessionID string `json:"session_id"`
		}
		_ = json.Unmarshal([]byte(body), &out)
		return code, out.SessionID
	}
	// ran sends a prompt and reports what the run left in the transcript.
	ran := func(sid string) string {
		t.Helper()
		q.set(toolTurn("read", `{"path":"secret.txt"}`))
		if code, body := status(http.MethodPost, "/api/sessions/"+sid+"/messages", `{"prompt":"read it"}`); code >= 300 {
			return body
		}
		path := filepath.Join(h.mgr.cfg.SessionDir, sid+".jsonl")
		var transcript []byte
		waitFor(t, 10*time.Second, func() bool {
			transcript, _ = os.ReadFile(path)
			return strings.Contains(string(transcript), `"done"`)
		})
		return string(transcript)
	}

	// What a command of alice's own can leave in her workspace: a link out of it.
	if err := os.Symlink(bobRoot, filepath.Join(aliceRoot, "esc")); err != nil {
		t.Fatal(err)
	}

	// 1. No conversation starts in it.
	code, sid := create("esc")
	if code != http.StatusBadRequest {
		t.Errorf("a conversation in a link out of the account's workspace: %d, want 400", code)
		if sid != "" && strings.Contains(ran(sid), secret) {
			t.Errorf("and its read tool returned another account's file")
		}
	}
	// A link that stays inside the workspace is an ordinary directory to it.
	if err := os.Mkdir(filepath.Join(aliceRoot, "real"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(aliceRoot, "real"), filepath.Join(aliceRoot, "alias")); err != nil {
		t.Fatal(err)
	}
	if code, _ := create("alias"); code != http.StatusCreated {
		t.Errorf("a conversation in a link that stays inside the workspace: %d, want 201", code)
	}

	// 2. A conversation whose directory is swapped for a link afterwards does
	// nothing through it.
	proj := filepath.Join(aliceRoot, "proj")
	if err := os.Mkdir(proj, 0o755); err != nil {
		t.Fatal(err)
	}
	code, sid = create("proj")
	if code != http.StatusCreated {
		t.Fatalf("a conversation in an ordinary directory: %d", code)
	}
	sess := h.mgr.loadedSession(sid)
	if sess == nil {
		t.Fatal("the new conversation is not loaded")
	}
	swap := func() {
		t.Helper()
		if err := os.Remove(proj); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(bobRoot, proj); err != nil {
			t.Fatal(err)
		}
	}
	swap()
	// Its requests are refused, as the state it is in and not as a fault.
	for _, req := range []struct{ method, path, body string }{
		{http.MethodGet, "/api/sessions/" + sid, ""},
		{http.MethodPost, "/api/sessions/" + sid + "/messages", `{"prompt":"read it"}`},
		{http.MethodGet, "/api/sessions/" + sid + "/attachments", ""},
	} {
		if code, body := status(req.method, req.path, req.body); code != http.StatusConflict {
			t.Errorf("%s %s with the directory swapped for a link: %d (%s), want 409", req.method, req.path, code, body)
		}
	}
	// A run that was already going gets no tool call through: the gate
	// refuses each one, and the file tools refuse on their own as well.
	if d := sess.gate.Review(context.Background(), agent.GateRequest{CallID: "c1", ToolName: "read", Args: json.RawMessage(`{"path":"secret.txt"}`)}); d.Allow {
		t.Errorf("the gate let a tool call through with the directory swapped for a link")
	}
	registry := tools.New(tools.Options{Cwd: sess.cwd, FileAccess: sess.fileAccess()})
	read, _ := registry.Get("read")
	res, err := read.Execute(context.Background(), json.RawMessage(`{"path":"secret.txt"}`))
	if !errors.Is(err, tools.ErrWorkspaceOutside) {
		t.Errorf("read with the directory swapped for a link: %v, want the refusal", err)
	}
	if strings.Contains(res.Text, secret) {
		t.Errorf("read returned another account's file: %q", res.Text)
	}
	write, _ := registry.Get("write")
	if _, err := write.Execute(context.Background(), json.RawMessage(`{"path":"planted.txt","content":"x"}`)); !errors.Is(err, tools.ErrWorkspaceOutside) {
		t.Errorf("write with the directory swapped for a link: %v, want the refusal", err)
	}
	if _, err := os.Stat(filepath.Join(bobRoot, "planted.txt")); err == nil {
		t.Errorf("write left a file in another account's workspace")
	}

	// 3. Loaded afresh — after a restart, or once it has been idle long enough
	// to be let go — it is back at the account's root, not at the link.
	h.mgr.mu.Lock()
	delete(h.mgr.sessions, sid)
	h.mgr.mu.Unlock()
	sess.closeUnpublished()
	reloaded, err := h.mgr.Get(sid)
	if err != nil {
		t.Fatalf("loading the conversation again: %v", err)
	}
	if reloaded.cwd != aliceRoot {
		t.Errorf("loaded with its directory a link, the conversation works in %q, want the account's root %q", reloaded.cwd, aliceRoot)
	}
	out := ran(sid)
	if !strings.Contains(out, "call_read") {
		t.Fatalf("the scripted read did not run:\n%s", out)
	}
	if strings.Contains(out, secret) {
		t.Errorf("after loading it again, its read tool returned another account's file")
	}

	// 4. An Agent's conversations start in agents/<id> under the account's
	// root, made on first use: not made, and not started, through a link.
	code, body := status(http.MethodPost, "/api/manage/agents", studioBody(studioAgentBody("Linked", "persona", "ready")))
	var a studioAgent
	if code != http.StatusCreated || json.Unmarshal([]byte(body), &a) != nil || a.ID == "" {
		t.Fatalf("creating an Agent: %d (%s)", code, body)
	}
	if err := os.RemoveAll(filepath.Join(aliceRoot, "agents")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(bobRoot, filepath.Join(aliceRoot, "agents")); err != nil {
		t.Fatal(err)
	}
	if code, body := status(http.MethodPost, "/api/apps/"+a.ID+"/sessions", "{}"); code != http.StatusBadRequest {
		t.Errorf("an Agent conversation with agents/ a link out of the workspace: %d (%s), want 400", code, body)
	}
	if _, err := os.Lstat(filepath.Join(bobRoot, a.ID)); err == nil {
		t.Errorf("the Agent's directory was made in another account's workspace")
	}
}

// Without accounts a linked project directory is the operator's own choice
// and keeps working: nobody is kept apart from anybody there.
func TestASingleAccountHostKeepsItsLinkedProjectDirectories(t *testing.T) {
	h := newHarness(t, scriptedTurns(textTurn("ok")))
	elsewhere := realTempDir(t)
	if err := os.WriteFile(filepath.Join(elsewhere, "notes.txt"), []byte("the operator's own\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(elsewhere, filepath.Join(h.mgr.Cwd(), "linked")); err != nil {
		t.Fatal(err)
	}
	resp := h.do(http.MethodPost, "/api/sessions", `{"workspace":"linked"}`)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("a conversation in the operator's linked directory: %d", resp.StatusCode)
	}
	var out struct {
		SessionID string `json:"session_id"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	sess := h.session(out.SessionID)
	registry := tools.New(tools.Options{Cwd: sess.cwd, FileAccess: sess.fileAccess()})
	read, _ := registry.Get("read")
	res, err := read.Execute(context.Background(), json.RawMessage(`{"path":"notes.txt"}`))
	if err != nil || !strings.Contains(res.Text, "the operator's own") {
		t.Errorf("read in the operator's linked directory: %q, %v", res.Text, err)
	}
}
