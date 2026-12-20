package web

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/yosukeno/pogo/identity"
	"github.com/yosukeno/pogo/memory"
	"github.com/yosukeno/pogo/tools"
)

// A conversation of an Agent reached over its own MCP endpoint has no
// account: whoever holds the Agent's token drives it. It is held to the
// Agent's own directory, agents/<id>, the way a conversation of an account is
// held to the account's workspace: that directory is what full access and an
// approved escalation widen to (so they widen nothing), the memory it is
// handed is the Agent's own, and it is refused while its directory leads
// somewhere else. Before, its "workspace" was the server's whole root.
func TestAnExportedAgentsConversationIsHeldToItsOwnDirectory(t *testing.T) {
	var scopeRoots []string
	saved := sessionShellScopeFunc
	sessionShellScopeFunc = func(m *Manager, cwd, root string, readRoots []string, owner *identity.Scope) (*tools.CommandScope, bool) {
		scopeRoots = append(scopeRoots, root)
		return nil, false
	}
	t.Cleanup(func() { sessionShellScopeFunc = saved })
	h := newHarness(t, scriptedTurns(textTurn("unused")), func(cfg *Config) {
		cfg.Memory, _ = memory.Load(memory.Options{Project: true, Cwd: cfg.Cwd})
	})
	root := h.mgr.cfg.Cwd
	if err := os.WriteFile(filepath.Join(root, "beside.txt"), []byte("beside the Agent\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	created := createStudioAgent(t, h, "Exported", "", "ready")
	a, ok := h.mgr.studio.get(created.ID)
	if !ok {
		t.Fatal("the Agent is not there")
	}
	sess, err := h.mgr.createStudioBoundConversation(a, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	own := filepath.Join(root, "agents", a.ID)
	if sess.cwd != own {
		t.Fatalf("the conversation works in %s, want %s", sess.cwd, own)
	}

	// What full access and an approved escalation widen to.
	if got := scopeRoots[len(scopeRoots)-1]; got != own {
		t.Errorf("the boundary's wider root is %s, want the Agent's own directory", got)
	}
	if access := sess.fileAccess(); access.Root != own || !access.Confine {
		t.Errorf("file access: root %s, held %v; want the Agent's own directory, held", access.Root, access.Confine)
	}
	sess.policy.Set(ModeAuto, 0)
	read, ok := sess.agent.Tool("read")
	if !ok {
		t.Fatal("no read tool")
	}
	args, _ := json.Marshal(map[string]string{"path": filepath.Join("..", "..", "beside.txt")})
	if res, err := read.Execute(context.Background(), args); err == nil {
		t.Errorf("in full access the conversation read a file beside the Agent's directory: %q", res.Text)
	}
	if strings.Contains(sess.fileAccessPrompt(), root+`"`) {
		t.Errorf("the prompt names the server's root as the workspace: %s", sess.fileAccessPrompt())
	}

	// The memory it is handed: the Agent's own, not the server's.
	scope, ok := tools.ReadScopeOf(read)
	if !ok {
		t.Fatal("the read tool has no scope")
	}
	serverMemory, _ := filepath.EvalSymlinks(memory.ProjectDir(root))
	agentMemory, _ := filepath.EvalSymlinks(memory.ProjectDir(own))
	if serverMemory == "" || slices.Contains(scope.Roots, serverMemory) {
		t.Errorf("the server's memory directory %q is among the roots %q", serverMemory, scope.Roots)
	}
	if agentMemory == "" || !slices.Contains(scope.Roots, agentMemory) {
		t.Errorf("the Agent's own memory directory %q is not among the roots %q", agentMemory, scope.Roots)
	}

	// An ordinary conversation without an account is as it was.
	ordinary := h.session(h.createSession())
	if access := ordinary.fileAccess(); access.Root != root || access.Confine {
		t.Errorf("an ordinary conversation: root %s, held %v", access.Root, access.Confine)
	}
	if got := scopeRoots[len(scopeRoots)-1]; got != root {
		t.Errorf("an ordinary conversation's wider root is %s", got)
	}

	// While its directory leads somewhere else, it is refused.
	if err := os.Rename(own, own+".moved"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(root, own); err != nil {
		t.Fatal(err)
	}
	if _, err := h.mgr.Get(sess.ID); !errors.Is(err, ErrWorkspaceOutside) {
		t.Errorf("with its directory a link to the server's root: %v, want the refusal", err)
	}
	if err := os.Remove(own); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(own+".moved", own); err != nil {
		t.Fatal(err)
	}
	if _, err := h.mgr.Get(sess.ID); err != nil {
		t.Errorf("with its directory back: %v", err)
	}

	// Nor is one created through a link.
	other := createStudioAgent(t, h, "Linked", "", "ready")
	b, _ := h.mgr.studio.get(other.ID)
	if err := os.Symlink(own, filepath.Join(root, "agents", b.ID)); err != nil {
		t.Fatal(err)
	}
	if created, err := h.mgr.createStudioBoundConversation(b, nil, true); err == nil {
		t.Errorf("a conversation was created in a directory that is a link: %s", created.cwd)
	}
}
