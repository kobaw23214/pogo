package web

// A group conversation's shell runs inside the strict command boundary or
// not at all, and its subagents never get one (room_shell.go).

import (
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/tools"
)

// shellAgent defines an Agent that may use the shell, beside the harness's
// file-only one.
func (h *muHarness) shellAgent(name string) string {
	h.t.Helper()
	def := studioAgentBody(name, "runs commands for the team.", "ready")
	def["tools"] = []string{"read", "write", "bash"}
	var a struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(h.expect(h.token, http.MethodPost, "/api/manage/agents", studioBody(def), http.StatusCreated), &a); err != nil {
		h.t.Fatal(err)
	}
	return a.ID
}

func childSelection(t *testing.T, sess *Session) *[]string {
	t.Helper()
	tool, ok := sess.agent.Tool("subagent")
	if !ok {
		return nil
	}
	sub, ok := tool.(*tools.Subagent)
	if !ok {
		t.Fatalf("subagent tool is a %T", tool)
	}
	return sub.Enabled
}

func stubRoomShell(t *testing.T, available bool) {
	t.Helper()
	saved := roomShellScopeFunc
	t.Cleanup(func() { roomShellScopeFunc = saved })
	roomShellScopeFunc = func(cwd string, _ []string) (*tools.CommandScope, error) {
		if !available {
			return nil, tools.ErrScopedCommandUnavailable
		}
		return &tools.CommandScope{Cwd: cwd, Network: true}, nil
	}
}

// Where the strict boundary is missing, a room has no shell: not in its
// tools, not in what it says it can do, not after its Agent's tools change,
// and not in its subagents. A private conversation with the same Agent keeps
// its shell.
func TestRoomHasNoShellWithoutTheStrictBoundary(t *testing.T) {
	stubRoomShell(t, false)
	h, _ := newRoomHarness(t, scriptedTurns(textTurn("ok")))
	agentID := h.shellAgent("Ops Bot")
	_, sid := h.createRoom(aliceToken, agentID, "运维", "bob")
	room := h.session(sid)
	private := h.session(h.studioConversationAs(aliceToken, agentID))

	if !slices.Contains(private.agent.NativeToolNames(), "bash") {
		t.Fatalf("a private conversation lost its shell: %v", private.agent.NativeToolNames())
	}
	if names := room.agent.NativeToolNames(); slices.Contains(names, "bash") {
		t.Fatalf("a room without the boundary has a shell: %v", names)
	}
	if child := childSelection(t, room); child == nil || slices.Contains(*child, "bash") {
		t.Fatalf("a room's subagents may run commands: %v", child)
	}
	var caps struct {
		Tools []string `json:"tools"`
	}
	if err := json.Unmarshal(h.expect(bobToken, http.MethodGet, "/api/apps/"+agentID+"/sessions/"+sid+"/capabilities", "", http.StatusOK), &caps); err != nil {
		t.Fatal(err)
	}
	if slices.Contains(caps.Tools, "bash") {
		t.Fatalf("the room says it can run commands: %v", caps.Tools)
	}
	var listed struct {
		Builtin []tools.BuiltinInfo `json:"builtin"`
	}
	if err := json.Unmarshal(h.expect(bobToken, http.MethodGet, "/api/tools?session_id="+sid, "", http.StatusOK), &listed); err != nil {
		t.Fatal(err)
	}
	for _, info := range listed.Builtin {
		if isShellTool(info.Name) {
			t.Fatalf("the room's tool list offers %s", info.Name)
		}
	}

	// The Agent's tools change; the room applies the change under its rule.
	current, _ := h.psrv.mgr.studio.get(agentID)
	def := studioAgentBody("Ops Bot", "runs commands for the team.", "ready")
	def["tools"] = []string{"read", "write", "edit", "bash"}
	def["revision"] = current.Revision
	h.expect(h.token, http.MethodPatch, "/api/manage/agents/"+agentID, studioBody(def), http.StatusOK)
	if _, err := room.SyncStudioToolPolicy(); err != nil {
		t.Fatal(err)
	}
	names := room.agent.NativeToolNames()
	if slices.Contains(names, "bash") || !slices.Contains(names, "edit") {
		t.Fatalf("after the Agent's tools changed the room has %v", names)
	}
	if child := childSelection(t, room); child == nil || slices.Contains(*child, "bash") {
		t.Fatalf("after the sync the room's subagents may run commands: %v", child)
	}
}

// Where the boundary is available, a room's shell carries it, and its
// subagents still get none.
func TestRoomShellCarriesTheStrictBoundary(t *testing.T) {
	stubRoomShell(t, true)
	h, _ := newRoomHarness(t, scriptedTurns(textTurn("ok")))
	agentID := h.shellAgent("Ops Bot")
	_, sid := h.createRoom(aliceToken, agentID, "运维", "bob")
	room := h.session(sid)

	tool, ok := room.agent.Tool("bash")
	if !ok {
		t.Fatalf("a room with the boundary has no shell: %v", room.agent.NativeToolNames())
	}
	bash, ok := tool.(*tools.Bash)
	if !ok || bash.Scope == nil || bash.Scope.Cwd != room.cwd {
		t.Fatalf("the room's shell is not held to the room's workspace: %+v", tool)
	}
	if child := childSelection(t, room); child == nil || slices.Contains(*child, "bash") {
		t.Fatalf("a room's subagents may run commands: %v", child)
	}
	// A private conversation's shell has a boundary of its own where the host
	// supports one (session_scope_test.go), never the room's.
	private := h.session(h.studioConversationAs(aliceToken, agentID))
	tool, ok = private.agent.Tool("bash")
	if !ok {
		t.Fatal("a private conversation lost its shell")
	}
	if scope := tool.(*tools.Bash).Scope; scope != nil && (scope == bash.Scope || scope.Cwd != private.cwd) {
		t.Fatalf("a private conversation's shell is held to the room's boundary: %+v", scope)
	}
}

// End to end on this host: a command the driver approves in a room is run
// through the boundary, so where it cannot be applied the command does not
// run at all rather than running without it.
func TestRoomCommandNeverRunsUnconfined(t *testing.T) {
	saved := roomShellScopeFunc
	t.Cleanup(func() { roomShellScopeFunc = saved })
	// Hand the room a scope without checking it here, as a Linux host would:
	// on a host that cannot apply it, the command must fail closed.
	roomShellScopeFunc = func(cwd string, _ []string) (*tools.CommandScope, error) {
		return &tools.CommandScope{Cwd: cwd, Network: true}, nil
	}
	var mu sync.Mutex
	calls := 0
	h, _ := newRoomHarness(t, func(int) (llm.Response, error) {
		mu.Lock()
		defer mu.Unlock()
		calls++
		if calls == 1 {
			return toolTurn("bash", `{"command":"echo ran-unconfined"}`), nil
		}
		return textTurn("done"), nil
	})
	agentID := h.shellAgent("Ops Bot")
	_, sid := h.createRoom(aliceToken, agentID, "运维", "bob")
	sess := h.session(sid)
	h.askAgent(bobToken, sid, "@Ops Bot 跑一下")
	gate := waitPendingGate(t, sess)
	h.control(bobToken, sid, map[string]any{"action": "gate_decide", "gate_id": gate.GateID, "allow": true}, http.StatusOK)
	waitIdleRun(t, sess)

	var result string
	for _, m := range sess.agent.Messages() {
		for _, b := range m.Content {
			if b.Type == llm.BlockToolResult {
				result += b.Text
			}
		}
	}
	if result == "" {
		t.Fatal("the approved command left no result")
	}
	t.Logf("result on this host: %.200s", result)
	if _, err := roomShellScope(sess.cwd, nil); err == nil {
		// This host can apply the boundary, so the command ran inside it;
		// what the boundary leaves out is room_shell_linux_test.go's to show.
		if !strings.Contains(result, "ran-unconfined") {
			t.Fatalf("the command did not run inside the boundary: %q", result)
		}
		return
	} else if !errors.Is(err, tools.ErrScopedCommandUnavailable) {
		t.Logf("this host refuses the boundary: %v", err)
	}
	// It cannot: the command must not have run at all.
	if strings.Contains(result, "ran-unconfined") || !strings.Contains(result, `"request_executed":false`) {
		t.Fatalf("a room's command ran without the boundary: %q", result)
	}
}
