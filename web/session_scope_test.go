package web

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/yosukeno/pogo/agent"
	"github.com/yosukeno/pogo/identity"
	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/skills"
	"github.com/yosukeno/pogo/tools"
)

// An ordinary conversation gets the boundary the builder hands out: its bash
// runs in it, its subagents receive it, its terminal opens in it, and full
// access widens it for as long as the mode lasts.
func TestOrdinaryConversationsRunCommandsInTheSessionScope(t *testing.T) {
	var built *tools.CommandScope
	saved := sessionShellScopeFunc
	sessionShellScopeFunc = func(m *Manager, cwd, root string, readRoots []string, owner *identity.Scope) (*tools.CommandScope, bool) {
		built = &tools.CommandScope{Cwd: cwd, WideCwd: root, SpillToHost: true}
		return built, false
	}
	t.Cleanup(func() { sessionShellScopeFunc = saved })

	h := newHarness(t, scriptedTurns(textTurn("unused")))
	a := createStudioAgent(t, h, "Builder", "", "ready")
	s := h.session(startStudioConversation(t, h, a.ID))
	if built == nil || s.shellScope != built {
		t.Fatalf("the conversation did not keep the built scope: %p %p", s.shellScope, built)
	}
	bash, ok := s.agent.Tool("bash")
	if !ok || bash.(*tools.Bash).Scope != built {
		t.Fatalf("bash does not run in the scope: %v", ok)
	}
	if built.Wide == nil || built.Wide() {
		t.Fatal("full access is not wired, or is on in the default mode")
	}
	s.policy.Set(ModeAuto, 0)
	if !built.Wide() {
		t.Fatal("full access did not widen the scope")
	}
}

// Without a builder result (macOS, the shared setting, no bubblewrap), the
// conversation keeps the generic sandbox exactly as before.
func TestOrdinaryConversationsWithoutAScopeKeepTheGenericSandbox(t *testing.T) {
	saved := sessionShellScopeFunc
	sessionShellScopeFunc = func(*Manager, string, string, []string, *identity.Scope) (*tools.CommandScope, bool) {
		return nil, false
	}
	t.Cleanup(func() { sessionShellScopeFunc = saved })
	h := newHarness(t, scriptedTurns(textTurn("unused")))
	a := createStudioAgent(t, h, "Builder", "", "ready")
	s := h.session(startStudioConversation(t, h, a.ID))
	bash, ok := s.agent.Tool("bash")
	if s.shellScope != nil || !ok || bash.(*tools.Bash).Scope != nil {
		t.Fatalf("scope %v, bash scope %v", s.shellScope, bash.(*tools.Bash).Scope)
	}
}

// The builder declines everywhere but Linux, and when the operator chose the
// shared boundary.
func TestSessionShellScopeDeclinesOffLinuxAndWhenShared(t *testing.T) {
	h := newHarness(t, scriptedTurns(textTurn("unused")))
	cwd := t.TempDir()
	t.Setenv(EnvSandboxScope, "shared")
	if scope, noShell := h.mgr.sessionShellScope(cwd, cwd, nil, nil); scope != nil || noShell {
		t.Fatal("the shared setting still produced a scope")
	}
	t.Setenv(EnvSandboxScope, "")
	if scope, noShell := h.mgr.sessionShellScope(cwd, cwd, nil, nil); (scope != nil || noShell) && !strings.EqualFold(goosForTest(), "linux") {
		t.Fatal("a scope was produced off Linux")
	}
}

// Each account has its own home and /tmp, created private; a new home gets
// the server's git identity and nothing else from its git configuration.
func TestSandboxDirsArePerAccountAndSeeded(t *testing.T) {
	h := newHarness(t, scriptedTurns(textTurn("unused")))
	serverHome := t.TempDir()
	t.Setenv("HOME", serverHome)
	if err := os.WriteFile(filepath.Join(serverHome, ".gitconfig"), []byte(
		"[user]\n\tname = Pat Doe\n\temail = pat@example.test\n[credential]\n\thelper = store\n[core]\n\thooksPath = /x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	alice, bob := &identity.Scope{AppID: "a", TenantID: "t", SubjectID: "alice", ProjectID: "p"}, &identity.Scope{AppID: "a", TenantID: "t", SubjectID: "bob", ProjectID: "p"}
	aHome, aTmp, err := h.mgr.sandboxDirs(alice)
	if err != nil {
		t.Fatal(err)
	}
	bHome, bTmp, err := h.mgr.sandboxDirs(bob)
	if err != nil {
		t.Fatal(err)
	}
	if aHome == bHome || aTmp == bTmp {
		t.Fatal("two accounts share a private directory")
	}
	for _, dir := range []string{aHome, aTmp} {
		info, err := os.Stat(dir)
		if err != nil || info.Mode().Perm() != 0o700 {
			t.Fatalf("%s: %v %v", dir, info.Mode(), err)
		}
	}
	raw, err := os.ReadFile(filepath.Join(aHome, ".gitconfig"))
	if err != nil {
		t.Fatal(err)
	}
	got := string(raw)
	if !strings.Contains(got, "name = Pat Doe") || !strings.Contains(got, "email = pat@example.test") ||
		strings.Contains(got, "credential") || strings.Contains(got, "hooksPath") {
		t.Fatalf("seeded .gitconfig:\n%s", got)
	}
	// An existing one is left alone.
	if err := os.WriteFile(filepath.Join(aHome, ".gitconfig"), []byte("[user]\n\tname = Mine\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := h.mgr.sandboxDirs(alice); err != nil {
		t.Fatal(err)
	}
	if raw, _ := os.ReadFile(filepath.Join(aHome, ".gitconfig")); !strings.Contains(string(raw), "Mine") {
		t.Fatal("an existing .gitconfig was overwritten")
	}
}

func TestScopeRootsHelpers(t *testing.T) {
	base, _ := filepath.EvalSymlinks(t.TempDir())
	cwd := filepath.Join(base, "ws")
	data := filepath.Join(base, "data")
	for _, d := range []string{cwd, data, filepath.Join(cwd, "inner")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(data, filepath.Join(base, "link")); err != nil {
		t.Fatal(err)
	}
	got := scopeDataRoots([]string{data, data, filepath.Join(base, "link"), filepath.Join(base, "missing"), cwd, filepath.Join(cwd, "inner"), base}, cwd)
	if !slices.Equal(got, []string{data}) {
		t.Fatalf("data roots: %q", got)
	}
	if got := scopeReadRoots([]string{data, cwd, filepath.Join(cwd, "inner"), base}, cwd); !slices.Equal(got, []string{data}) {
		t.Fatalf("skill roots: %q", got)
	}
}

func goosForTest() string { return runtimeGOOS }

// Where the boundary cannot be applied on a multi-account host the builder
// says so, and the conversation has no commands: no bash, none in its
// subagents, no terminal.
func TestConversationsWithoutTheBoundaryOnAMultiAccountHostHaveNoCommands(t *testing.T) {
	saved := sessionShellScopeFunc
	sessionShellScopeFunc = func(*Manager, string, string, []string, *identity.Scope) (*tools.CommandScope, bool) {
		return nil, true
	}
	t.Cleanup(func() { sessionShellScopeFunc = saved })
	h := newHarness(t, scriptedTurns(textTurn("unused")))
	a := createStudioAgent(t, h, "Builder", "", "ready")
	s := h.session(startStudioConversation(t, h, a.ID))
	if _, ok := s.agent.Tool("bash"); ok {
		t.Fatal("the conversation has a shell")
	}
	if child := childSelection(t, s); child == nil || slices.Contains(*child, "bash") {
		t.Fatalf("its subagents may run commands: %v", child)
	}
	if _, err := s.Terminal(); err == nil || !strings.Contains(err.Error(), "terminal is unavailable") {
		t.Fatalf("the terminal opened: %v", err)
	}
	if s.policy.boundary {
		t.Fatal("the policy believes the commands run in a boundary")
	}
}

// Off Linux there is no boundary to report; the sandbox view says nothing
// about isolation.
func TestIsolationStateOffLinux(t *testing.T) {
	if goosForTest() == "linux" {
		t.Skip("this host is Linux")
	}
	h := newHarness(t, scriptedTurns(textTurn("unused")))
	if state, reason := h.mgr.isolationState(); state != "" || reason != "" {
		t.Fatalf("state %q reason %q", state, reason)
	}
}

// Where there is no boundary and commands are still allowed (macOS, the
// shared setting, a single-account host without bubblewrap), nothing about
// asking changes: a command that changes something still raises a card in
// the default mode, bash declares no escalate argument, and one sent anyway
// is refused by the tool rather than taken for a request that was approved.
func TestWithoutAScopeCommandsAreStillAskedAbout(t *testing.T) {
	saved := sessionShellScopeFunc
	sessionShellScopeFunc = func(*Manager, string, string, []string, *identity.Scope) (*tools.CommandScope, bool) {
		return nil, false
	}
	t.Cleanup(func() { sessionShellScopeFunc = saved })
	h := newHarness(t, scriptedTurns(textTurn("unused")))
	a := createStudioAgent(t, h, "Builder", "", "ready")
	s := h.session(startStudioConversation(t, h, a.ID))

	for _, cmd := range []string{`touch made.txt`, `go test ./...`, `curl -s https://example.com`} {
		args, _ := json.Marshal(map[string]string{"command": cmd})
		if rule, auto := s.policy.Decide(agent.GateRequest{CallID: "c", ToolName: "bash", Args: args}); auto {
			t.Errorf("%q ran without a card where there is no boundary (rule %q)", cmd, rule)
		}
	}
	tool, ok := s.agent.Tool("bash")
	if !ok {
		t.Fatal("the conversation has no shell")
	}
	bash := tool.(*tools.Bash)
	if props, _ := bash.InputSchema()["properties"].(map[string]any); props["escalate"] != nil {
		t.Error("bash declares escalate with no boundary to leave")
	}
	if strings.Contains(bash.Description(), "escalate") {
		t.Error("bash's description offers escalate with no boundary to leave")
	}
	_, err := bash.Execute(context.Background(), json.RawMessage(`{"command":"true","escalate":"let me out"}`))
	if err == nil || !strings.Contains(err.Error(), "escalate is not available") {
		t.Errorf("an escalate argument with no boundary: err = %v", err)
	}
}

// "No commands" covers the commands a skill's manifest declares. With no
// boundary to run in they went to the generic sandbox, where every account's
// files are visible: such a conversation still read other accounts' files
// through a declared tool (core-review, round five). They are not
// registered, when the conversation is built and when its skills change, and
// its subagent processes are handed a scope that refuses every command.
func TestConversationsWithoutCommandsDoNotRunDeclaredCommandsEither(t *testing.T) {
	dir := t.TempDir()
	alpha := writeManifestSkill(t, dir, "alpha", "the alpha capability", "alpha.echo")
	beta := writeManifestSkill(t, dir, "beta", "the beta capability", "beta.echo")
	build := func(t *testing.T) (*harness, studioAgent, *Session) {
		t.Helper()
		h, _ := newStudioHarness(t, []llm.Response{textTurn("unused")}, func(c *Config) { c.Skills = []skills.Skill{alpha, beta} })
		a := postStudioAgent(t, h, studioAgentCapsBody("Declared", "ready", map[string]any{"skills": []string{skillIDOf(alpha)}}), http.StatusCreated)
		return h, a, h.session(startStudioConversation(t, h, a.ID))
	}

	// The control: with commands, the declared tool is there.
	_, _, with := build(t)
	if _, ok := with.agent.Tool("alpha_echo"); !ok {
		t.Fatal("the fixture's declared tool is not registered in an ordinary conversation")
	}

	saved := sessionShellScopeFunc
	sessionShellScopeFunc = func(*Manager, string, string, []string, *identity.Scope) (*tools.CommandScope, bool) {
		return nil, true
	}
	t.Cleanup(func() { sessionShellScopeFunc = saved })
	h, a, s := build(t)
	if _, ok := s.agent.Tool("alpha_echo"); ok {
		t.Fatal("a conversation without commands has a skill's declared command")
	}
	tool, ok := s.agent.Tool("subagent")
	if !ok {
		t.Fatal("no subagent tool to check")
	}
	if sub := tool.(*tools.Subagent); !sub.CommandScope.Refuses() {
		t.Fatalf("its subagents are handed %+v, not the scope that refuses every command", sub.CommandScope)
	}
	// Its skills change: the newly selected skill's command is not let in.
	patchStudioPolicy(t, h, a, map[string]any{"skills": []string{skillIDOf(alpha), skillIDOf(beta)}})
	for _, name := range []string{"alpha_echo", "beta_echo"} {
		if _, ok := s.agent.Tool(name); ok {
			t.Fatalf("after its skills changed the conversation has %s", name)
		}
	}
}
