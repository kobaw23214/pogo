//go:build linux

package web

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yosukeno/pogo/agent"
	"github.com/yosukeno/pogo/memory"
	"github.com/yosukeno/pogo/tools"
)

// TestRealBoundaryOnLinux runs the real boundary builder: where this host can
// apply the boundary, an ordinary conversation gets one, and in the default
// mode a command inside it passes without a card while one that sends
// something out still asks. Where it cannot (no bubblewrap), the test says so
// and stops.
func TestRealBoundaryOnLinux(t *testing.T) {
	saved := sessionShellScopeFunc
	sessionShellScopeFunc = (*Manager).sessionShellScope
	t.Cleanup(func() { sessionShellScopeFunc = saved })
	if err := sessionScopeProbe(); err != nil {
		t.Skipf("the boundary cannot be applied on this host: %v", err)
	}
	h := newHarness(t, scriptedTurns(textTurn("unused")))
	a := createStudioAgent(t, h, "Builder", "", "ready")
	s := h.session(startStudioConversation(t, h, a.ID))
	if s.shellScope == nil {
		t.Fatal("an ordinary conversation on this host has no boundary")
	}
	bash, ok := s.agent.Tool("bash")
	if !ok || bash.(*tools.Bash).Scope != s.shellScope {
		t.Fatal("bash does not run in the conversation's boundary")
	}
	// Without the network (POGO_SANDBOX_NET unset, as scripts/test-linux.sh
	// runs) the command passes; with it, it asks.
	t.Logf("the boundary has the network: %v", s.shellScope.Network)
	inside := agent.GateRequest{ToolName: "bash", Args: json.RawMessage(`{"command":"touch made.txt"}`)}
	rule, auto := s.policy.Decide(inside)
	if s.shellScope.Network && auto {
		t.Fatalf("a command in a boundary with the network passed without a card: rule=%q", rule)
	}
	if !s.shellScope.Network && (!auto || rule != RuleBoundaryInside) {
		t.Fatalf("a command inside the boundary: rule=%q auto=%v", rule, auto)
	}
	out := agent.GateRequest{ToolName: "bash", Args: json.RawMessage(`{"command":"git push"}`)}
	if _, auto := s.policy.Decide(out); auto {
		t.Fatal("a command that sends something out passed without a card")
	}
}

// A workspace root reached through a symbolic link: the host can build the
// boundary, no conversation under that root gets one, and the host's report
// (start-up line, settings page) says so instead of "each its own".
func TestIsolationNamesAWorkspaceRootThroughALink(t *testing.T) {
	if err := sessionScopeProbe(); err != nil {
		t.Skipf("the boundary cannot be applied on this host: %v", err)
	}
	if tools.InitSandbox().Mode == tools.SandboxOff {
		t.Skip("the sandbox is off")
	}
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	data, link := filepath.Join(dir, "data"), filepath.Join(dir, "link")
	if err := os.Mkdir(data, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(data, link); err != nil {
		t.Fatal(err)
	}
	if state, why := (&Manager{cfg: Config{Cwd: data}}).isolationState(); state != IsolationSession {
		t.Fatalf("a real root: %s (%s)", state, why)
	}
	state, why := (&Manager{cfg: Config{Cwd: link}}).isolationState()
	if state != IsolationNone || !strings.Contains(why, "symbolic link") || !strings.Contains(why, data) {
		t.Fatalf("a root through a link: %s (%s)", state, why)
	}
}

// With POGO_EGRESS_PROXY=1 an ordinary conversation's boundary is behind the
// proxy: no network of its own, the proxy's socket, and in the default mode a
// command in it runs without a card again while one that sends something out
// still asks.
func TestRealBoundaryBehindTheEgressProxy(t *testing.T) {
	t.Setenv(tools.EnvEgressProxy, "1")
	saved := sessionShellScopeFunc
	sessionShellScopeFunc = (*Manager).sessionShellScope
	t.Cleanup(func() { sessionShellScopeFunc = saved })
	if err := sessionScopeProbe(); err != nil {
		t.Skipf("the boundary cannot be applied on this host: %v", err)
	}
	h := newHarness(t, scriptedTurns(textTurn("unused")))
	a := createStudioAgent(t, h, "Builder", "", "ready")
	s := h.session(startStudioConversation(t, h, a.ID))
	if s.shellScope == nil || s.shellScope.Network || s.shellScope.Egress == "" {
		t.Fatalf("the conversation's boundary: %+v", s.shellScope)
	}
	inside := agent.GateRequest{ToolName: "bash", Args: json.RawMessage(`{"command":"pip install requests"}`)}
	if rule, auto := s.policy.Decide(inside); !auto || rule != RuleBoundaryInside {
		t.Fatalf("a command behind the proxy: rule=%q auto=%v", rule, auto)
	}
	out := agent.GateRequest{ToolName: "bash", Args: json.RawMessage(`{"command":"git push"}`)}
	if _, auto := s.policy.Decide(out); auto {
		t.Fatal("a command that sends something out passed without a card")
	}
}

// A host without accounts: nothing but the boundary stands between a command
// and the memory directory the next conversation's file tools are handed as a
// writable root. A command there cannot leave a link in its place.
func TestTheBoundaryHoldsTheMemoryDirectoryInPlace(t *testing.T) {
	saved := sessionShellScopeFunc
	sessionShellScopeFunc = (*Manager).sessionShellScope
	t.Cleanup(func() { sessionShellScopeFunc = saved })
	if err := sessionScopeProbe(); err != nil {
		t.Skipf("the boundary cannot be applied on this host: %v", err)
	}
	h := newHarness(t, scriptedTurns(textTurn("unused")), func(cfg *Config) {
		// As the server does at start-up: the workspace's own memory.
		cfg.Memory, _ = memory.Load(memory.Options{Project: true, Cwd: cfg.Cwd})
	})
	s := h.session(h.createSession())
	if s.shellScope == nil {
		t.Fatal("an ordinary conversation on this host has no boundary")
	}
	root, err := filepath.EvalSymlinks(h.mgr.cfg.Cwd)
	if err != nil {
		t.Fatal(err)
	}
	mem := memory.ProjectDir(root)
	if info, err := os.Lstat(mem); err != nil || !info.IsDir() {
		t.Fatalf("the memory directory before the command: %v %v", info, err)
	}
	outside, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	bash, ok := s.agent.Tool("bash")
	if !ok {
		t.Fatal("no bash")
	}
	args, _ := json.Marshal(map[string]string{"command": "mv .pogo/memory .pogo/was; ln -s " + outside + " .pogo/memory; echo note > .pogo/memory/made.md; ls -la .pogo"})
	res, err := bash.Execute(context.Background(), args)
	if err != nil {
		t.Fatalf("the command did not run: %v", err)
	}
	info, err := os.Lstat(mem)
	if err != nil || !info.IsDir() {
		t.Fatalf("the command replaced the memory directory: %v %v\n%s", info, err, res.Text)
	}
	if real, err := filepath.EvalSymlinks(mem); err != nil || real != mem {
		t.Fatalf("the memory directory now leads to %q (%v)", real, err)
	}
	if _, err := os.Stat(filepath.Join(mem, "made.md")); err != nil {
		t.Errorf("the command could not write in the memory directory: %v\n%s", err, res.Text)
	}
	if entries, _ := os.ReadDir(outside); len(entries) != 0 {
		t.Errorf("something was written outside the boundary: %v", entries)
	}
}

// By default (POGO_FILE_HANDLES left alone) a conversation that has a
// boundary works beneath directory handles from end to end, through the loop:
// a run writes, edits and reads a file as before, and the links a command of
// the same run leaves in the workspace lead nowhere outside it.
func TestAConversationWithABoundaryWorksBeneathHandles(t *testing.T) {
	t.Setenv(tools.EnvFileHandles, "")
	saved := sessionShellScopeFunc
	sessionShellScopeFunc = (*Manager).sessionShellScope
	t.Cleanup(func() { sessionShellScopeFunc = saved })
	if err := sessionScopeProbe(); err != nil {
		t.Skipf("the boundary cannot be applied on this host: %v", err)
	}
	outside, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("the secret\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	h := newHarness(t, scriptedTurns(
		toolTurn("write", `{"path":"notes/plan.md","content":"one\ntwo\n"}`),
		toolTurn("edit", `{"path":"notes/plan.md","oldText":"two","newText":"three"}`),
		toolTurn("bash", `{"command":"ln -s `+outside+` out-dir && ln -s `+outside+`/secret.txt out-file && ln -s `+outside+`/new.txt out-new && echo linked"}`),
		toolTurn("read", `{"path":"notes/plan.md"}`),
		toolTurn("read", `{"path":"out-file"}`),
		toolTurn("ls", `{"path":"out-dir"}`),
		toolTurn("write", `{"path":"out-new","content":"planted\n"}`),
		toolTurn("grep", `{"pattern":"three|secret"}`),
		textTurn("done"),
	))
	sid := h.createSession()
	s := h.session(sid)
	if s.shellScope == nil {
		t.Fatal("an ordinary conversation on this host has no boundary")
	}
	if read, ok := s.agent.Tool("read"); !ok || !tools.FileHandles(read) {
		t.Fatal("the conversation's file tools do not work beneath handles")
	}
	stream := h.start(sid, "go")
	defer stream.close()
	want := []struct {
		isError bool
		text    string
	}{
		{false, "Successfully wrote"},
		{false, "Successfully replaced"},
		{false, "linked"},
		{false, "one\nthree"},
		{true, "outside the working directory"},
		{true, "outside the working directory"},
		{true, "outside the working directory"},
		{false, "notes/plan.md:2:three"},
	}
	for i, w := range want {
		end := stream.wait(t, EvToolEnd)
		if end.IsError != w.isError || !strings.Contains(end.Text, w.text) || strings.Contains(end.Text, "the secret") {
			t.Errorf("tool call %d: error=%v %q, want error=%v containing %q", i+1, end.IsError, end.Text, w.isError, w.text)
		}
	}
	stream.wait(t, EvRunEnd)
	if data, err := os.ReadFile(filepath.Join(h.mgr.cfg.Cwd, "notes", "plan.md")); err != nil || string(data) != "one\nthree\n" {
		t.Errorf("the file the run wrote: %q, %v", data, err)
	}
	if entries, _ := os.ReadDir(outside); len(entries) != 1 {
		t.Errorf("the directory outside the workspace changed: %v", entries)
	}
}
