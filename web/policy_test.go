package web

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/yosukeno/pogo/agent"
	"github.com/yosukeno/pogo/tools"
)

// The manifest's readOnlyHint is the bundle author's claim, and an author's
// claim cannot be what grants an exemption (qwen-code#6917 is that design
// failing). What grants it is the sandbox being on — a fact the author cannot
// control. These cases pin the boundary both ways: on, and off.
func TestPolicyDeclaredReadOnlySkipsReviewOnlyUnderSandbox(t *testing.T) {
	args, _ := json.Marshal(map[string]any{"sha256": "ab"})

	// Sandbox on: the hint is honoured, and the rule name records what granted
	// the pass — an automatic exemption must still leave its basis on the
	// timeline, because an audit that cannot say why is not an audit.
	on := NewPolicy()
	on.sandboxActive = func() bool { return true }
	on.MarkReadOnly("mal_lookup")
	rule, auto := on.Decide(agent.GateRequest{ToolName: "mal_lookup", Args: args})
	if !auto || rule != "sandbox:auto-allow:mal_lookup" {
		t.Fatalf("read-only tool under an active sandbox: rule=%q auto=%v", rule, auto)
	}

	// Sandbox off (a degrade deployment, a platform with no implementation):
	// the same call is reviewed like any other — the hint degrades to display
	// text rather than a permanent pass.
	off := NewPolicy()
	off.sandboxActive = func() bool { return false }
	off.MarkReadOnly("mal_lookup")
	if _, auto := off.Decide(agent.GateRequest{ToolName: "mal_lookup", Args: args}); auto {
		t.Fatal("readOnlyHint must not exempt when no sandbox is containing the command")
	}

	// Strict mode never honours it: strict is the operator saying they want
	// eyes on everything, and a bundle cannot talk them out of that.
	strict := NewPolicy()
	strict.sandboxActive = func() bool { return true }
	strict.MarkReadOnly("mal_lookup")
	strict.Set(ModeStrict, 0)
	if _, auto := strict.Decide(agent.GateRequest{ToolName: "mal_lookup", Args: args}); auto {
		t.Fatal("readOnlyHint must not exempt in strict mode")
	}

	// An undeclared tool still asks even with the sandbox on — that is the
	// default that makes the annotation meaningful rather than decorative.
	if _, auto := on.Decide(agent.GateRequest{ToolName: "mal_wipe", Args: args}); auto {
		t.Fatal("undeclared tool must still be reviewed")
	}
}

// Browser calls pass the loop unreviewed — the channel owns the one decision
// that matters (arm or not, asked once per run). This test pins that the loop
// side does not accidentally re-grow a per-action ask, which would charge the
// arm decision twice.
func TestPolicyBrowserPassesUnreviewed(t *testing.T) {
	p := NewPolicy()
	click, _ := json.Marshal(map[string]any{"action": "click", "target": "e1"})

	if _, auto := p.Decide(agent.GateRequest{ToolName: "browser", Args: click}); !auto {
		t.Fatal("browser calls should pass to the channel unreviewed")
	}
}

// bash is the tool the whole approval story exists for; nothing about the
// browser channel widens it.
func TestPolicyBrowserDoesNotWidenBash(t *testing.T) {
	p := NewPolicy()
	args, _ := json.Marshal(map[string]any{"command": "rm -rf /"})
	if _, auto := p.Decide(agent.GateRequest{ToolName: "bash", Args: args}); auto {
		t.Fatal("bash must stay reviewed in standard mode")
	}
}

// The Router's view of the user's other conversations only reads the owner's
// own transcripts; strict mode included, a card per lookup would teach the
// habit of approving blindly.
func TestPolicyAssistantConversationReadsPassUnreviewed(t *testing.T) {
	for _, mode := range []Mode{ModeStandard, ModeStrict} {
		p := NewPolicy()
		p.Set(mode, 0)
		for _, name := range []string{tools.SessionsListName, tools.SessionReadName, tools.SessionRecallName, tools.ActivityReportName} {
			if _, auto := p.Decide(agent.GateRequest{ToolName: name, Args: json.RawMessage(`{}`)}); !auto {
				t.Errorf("%s is reviewed in %s mode", name, mode)
			}
		}
		if _, auto := p.Decide(agent.GateRequest{ToolName: tools.WorkItemName, Args: json.RawMessage(`{}`)}); auto == (mode == ModeStrict) {
			t.Errorf("work_item review changed in %s mode", mode)
		}
	}
}

// The Agent's own bookkeeping never raises a card, whatever the mode: its task
// list, a look at an image already in the conversation, the list of work it
// delegated, the directory of the tools it was given. A four-step run used to
// stop three times, twice for the Agent updating its own task list.
func TestPolicyAgentBookkeepingPassesUnreviewed(t *testing.T) {
	for _, mode := range []Mode{ModeStandard, ModeStrict} {
		p := NewPolicy()
		p.sandboxActive = func() bool { return false }
		p.Set(mode, 0)
		for name, args := range map[string]string{
			"todo":                `{"todos":[{"task":"了解工作区结构","status":"in_progress"}]}`,
			"analyze_image":       `{"image":"latest","question":"图里写了什么"}`,
			"subagent_tasks":      `{}`,
			tools.MCPDescribeName: `{}`,
		} {
			rule, auto := p.Decide(agent.GateRequest{ToolName: name, Args: json.RawMessage(args)})
			if !auto || rule != "policy:"+string(mode) {
				t.Errorf("%s in %s mode: rule=%q auto=%v, want an unreviewed pass", name, mode, rule, auto)
			}
		}
	}
}

// Delegating runs nothing by itself — the child's calls come back through the
// same gate — so it is reviewed like a write: only when every step is.
func TestPolicySubagentReviewedOnlyInStrict(t *testing.T) {
	args := json.RawMessage(`{"task":"读一遍 README 并总结"}`)
	p := NewPolicy()
	p.sandboxActive = func() bool { return false }
	if _, auto := p.Decide(agent.GateRequest{ToolName: "subagent", Args: args}); !auto {
		t.Fatal("subagent is reviewed in standard mode; its own calls already are")
	}
	p.Set(ModeStrict, 0)
	if _, auto := p.Decide(agent.GateRequest{ToolName: "subagent", Args: args}); auto {
		t.Fatal("subagent must be reviewed in strict mode")
	}
	// The child's own command still asks in standard mode, origin and all.
	p.Set(ModeStandard, 0)
	child := agent.GateRequest{ToolName: "bash", Args: json.RawMessage(`{"command":"ls"}`), Origin: "sub-1"}
	if _, auto := p.Decide(child); auto {
		t.Fatal("a subagent's bash call must still be reviewed")
	}
}

// What still asks, by mode: commands, deletions that cannot be undone and
// starting or stopping a website always (short of auto); file changes only
// when every step is reviewed.
func TestPolicyStillAsksForConsequences(t *testing.T) {
	cases := []struct {
		name, args       string
		standard, strict bool // true = a person is asked
	}{
		{"bash", `{"command":"uname -sm && ls -la"}`, true, true},
		{tools.ShortcutDeleteName, `{"ids":["a"]}`, true, true},
		{tools.WebServiceName, `{"action":"start"}`, true, true},
		{tools.WebServiceName, `{"action":"stop","service_id":"s1"}`, true, true},
		{tools.WebServiceName, `{"action":"status","service_id":"s1"}`, false, false},
		{"write", `{"path":"report.md","content":"x"}`, false, true},
		{"edit", `{"path":"report.md","old":"x","new":"y"}`, false, true},
		{"read", `{"path":"report.md"}`, false, false},
		{"ls", `{"path":"."}`, false, false},
		{"grep", `{"pattern":"x"}`, false, false},
		{tools.RequestUserInputName, `{"questions":[]}`, false, false},
	}
	for _, c := range cases {
		for _, mode := range []Mode{ModeStandard, ModeStrict, ModeAuto} {
			p := NewPolicy()
			p.sandboxActive = func() bool { return false }
			p.Set(mode, 0)
			_, auto := p.Decide(agent.GateRequest{ToolName: c.name, Args: json.RawMessage(c.args)})
			want := map[Mode]bool{ModeStandard: c.standard, ModeStrict: c.strict, ModeAuto: false}[mode]
			if auto == want {
				t.Errorf("%s %s in %s mode: asked=%v, want %v", c.name, c.args, mode, !auto, want)
			}
		}
	}
}

// The audited run, call by call: a plan and a listing, a file and a command,
// the plan again and a read. In the default mode one of the six asks.
func TestPolicyDefaultModeAsksOnceInTheAuditedRun(t *testing.T) {
	run := []struct{ name, args string }{
		{"todo", `{"todos":[{"task":"了解工作区结构","status":"in_progress"}]}`},
		{"ls", `{"path":"."}`},
		{"write", `{"path":"report.md","content":"# 工作区评估记录\n"}`},
		{"bash", `{"command":"echo '检查运行环境' && uname -sm && sleep 2 && ls -la"}`},
		{"todo", `{"todos":[{"task":"了解工作区结构","status":"completed"}]}`},
		{"read", `{"path":"report.md"}`},
	}
	for mode, want := range map[Mode][]string{
		ModeStandard: {"bash"},
		ModeStrict:   {"write", "bash"},
		ModeAuto:     nil,
	} {
		p := NewPolicy()
		p.sandboxActive = func() bool { return false }
		p.Set(mode, 0)
		var asked []string
		for _, call := range run {
			if _, auto := p.Decide(agent.GateRequest{ToolName: call.name, Args: json.RawMessage(call.args)}); !auto {
				asked = append(asked, call.name)
			}
		}
		if len(asked) != len(want) {
			t.Errorf("%s mode asked for %v, want %v", mode, asked, want)
			continue
		}
		for i := range want {
			if asked[i] != want[i] {
				t.Errorf("%s mode asked for %v, want %v", mode, asked, want)
			}
		}
	}
}

// Every built-in the catalog calls read-only must pass the default mode
// unreviewed. The matrix names its tools one by one, so a new host tool that
// changes nothing lands in the ask-by-default branch unless someone places it;
// this is the test that notices.
func TestPolicyMatrixCoversEveryBuiltin(t *testing.T) {
	p := NewPolicy()
	p.sandboxActive = func() bool { return false }
	for _, info := range tools.BuiltinRuntimeCatalog() {
		if !info.ReadOnly {
			continue
		}
		if _, auto := p.Decide(agent.GateRequest{ToolName: info.Name, Args: json.RawMessage(`{}`)}); !auto {
			t.Errorf("read-only built-in %q is reviewed in standard mode; place it in reviewsLocked", info.Name)
		}
	}
}

// "Do not ask about file changes again" on a file change's card is one answer
// about one kind of step: it covers both tools that change files, and nothing
// else that strict mode reviews.
func TestRememberingAFileChangeCoversWriteAndEdit(t *testing.T) {
	for _, asked := range []string{"write", "edit"} {
		h := NewHub()
		p := NewPolicy()
		p.sandboxActive = func() bool { return false }
		p.Set(ModeStrict, 0)
		g := NewWebGate(h, p, time.Second)
		req := agent.GateRequest{CallID: "c1", ToolName: asked, Args: json.RawMessage(`{"path":"report.md","content":"x"}`)}
		go func() { _ = g.Decide(waitForGate(t, h), Verdict{Allow: true, Remember: "tool"}) }()
		if d := g.Review(context.Background(), req); !d.Allow {
			t.Fatalf("%s: the answer was not honoured", asked)
		}
		for _, name := range []string{"write", "edit"} {
			if _, auto := p.Decide(agent.GateRequest{ToolName: name, Args: json.RawMessage(`{"path":"other.md"}`)}); !auto {
				t.Errorf("remembered on %s, yet %s still asks", asked, name)
			}
		}
		// A command, and the other things strict mode reviews, still ask.
		for _, name := range []string{"bash", "subagent", tools.SkillSaveName} {
			if _, auto := p.Decide(agent.GateRequest{ToolName: name, Args: json.RawMessage(`{"command":"ls"}`)}); auto {
				t.Errorf("remembering a file change also opened %s", name)
			}
		}
	}
	// Any other tool is remembered on its own, as before.
	h := NewHub()
	p := NewPolicy()
	p.sandboxActive = func() bool { return false }
	g := NewWebGate(h, p, time.Second)
	req := agent.GateRequest{CallID: "c1", ToolName: "mcp_tickets_close", Args: json.RawMessage(`{"id":"T-1"}`)}
	go func() { _ = g.Decide(waitForGate(t, h), Verdict{Allow: true, Remember: "tool"}) }()
	if d := g.Review(context.Background(), req); !d.Allow {
		t.Fatal("the answer was not honoured")
	}
	if _, auto := p.Decide(agent.GateRequest{ToolName: "write", Args: json.RawMessage(`{"path":"a"}`)}); !auto {
		// standard mode never asks for a write; this only guards against the grant leaking the other way.
		t.Fatal("standard mode asked for a write")
	}
	p.Set(ModeStrict, 0)
	if _, auto := p.Decide(agent.GateRequest{ToolName: "write", Args: json.RawMessage(`{"path":"a"}`)}); auto {
		t.Fatal("remembering another tool opened file changes")
	}
}

// readOnlyWorkspace is a directory with two files and a link out of it, and a
// policy whose read scope is that directory.
func readOnlyWorkspace(t *testing.T) (string, *Policy) {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ws := filepath.Join(base, "ws")
	for _, d := range []string{ws, filepath.Join(ws, ".git", "hooks"), filepath.Join(base, "out")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range []string{"a.txt", "b.txt"} {
		if err := os.WriteFile(filepath.Join(ws, f), []byte("x\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(filepath.Join(ws, ".git"), filepath.Join(ws, "meta")); err != nil {
		t.Fatal(err)
	}
	p := NewPolicy()
	p.sandboxActive = func() bool { return false }
	p.SetReadScope(func() (tools.ReadScope, bool) { return tools.ReadScope{Cwd: ws}, true })
	return ws, p
}

// The default mode runs a command without a card when every command in it
// only reads, inside the session's readable directories; everything else is
// asked about exactly as before.
func TestPolicyReadOnlyCommandsSkipTheCardInStandardMode(t *testing.T) {
	_, p := readOnlyWorkspace(t)
	bash := func(cmd, workdir string) agent.GateRequest {
		args, _ := json.Marshal(map[string]string{"command": cmd, "workdir": workdir})
		return agent.GateRequest{ToolName: "bash", Args: args}
	}
	for _, cmd := range []string{
		`ls -la`, `cat a.txt | head -5`, `git status`, `grep -rn x .`, `wc -l a.txt b.txt`,
		`echo '检查运行环境' && uname -sm && sleep 2 && ls -la`,
	} {
		if rule, auto := p.Decide(bash(cmd, "")); !auto || rule != RuleReadOnlyCommand {
			t.Errorf("%q: rule=%q auto=%v, want a read-only pass", cmd, rule, auto)
		}
	}
	for _, cmd := range []string{
		`rm a.txt`, `cat a.txt > b.txt`, `ls && touch c.txt`, `cat ../out/x`, `cat /etc/passwd`,
		`sed -i s/x/y/ a.txt`, `ls *.txt`, `FOO=1 ls`, `bash -c ls`, `rm -rf x`, `go test ./...`,
	} {
		if _, auto := p.Decide(bash(cmd, "")); auto {
			t.Errorf("%q passed without a card", cmd)
		}
	}
	if _, auto := p.Decide(bash("ls", "../out")); auto {
		t.Error("a read-only command passed in a workdir outside the scope")
	}
	// A subagent's command is judged the same way; it comes through the
	// same gate and runs in the same directory.
	child := bash("ls -la", "")
	child.Origin = "sub-1"
	if rule, auto := p.Decide(child); !auto || rule != RuleReadOnlyCommand {
		t.Errorf("a subagent's read-only command: rule=%q auto=%v", rule, auto)
	}
	// Strict mode asks for every command; auto asks for none but its floor
	// (TestAutoModeFloor).
	p.Set(ModeStrict, 0)
	if _, auto := p.Decide(bash("ls", "")); auto {
		t.Error("strict mode let a read-only command through")
	}
	p.Set(ModeAuto, 0)
	if rule, _ := p.Decide(bash("rm x", "")); rule != "policy:auto" {
		t.Errorf("auto mode rule = %q", rule)
	}
}

// No read scope, or one that cannot be worked out, means no exemption.
func TestPolicyReadOnlyCommandsNeedAReadScope(t *testing.T) {
	args := json.RawMessage(`{"command":"ls"}`)
	p := NewPolicy()
	p.sandboxActive = func() bool { return false }
	if _, auto := p.Decide(agent.GateRequest{ToolName: "bash", Args: args}); auto {
		t.Error("ls passed with no read scope")
	}
	p.SetReadScope(func() (tools.ReadScope, bool) { return tools.ReadScope{}, false })
	if _, auto := p.Decide(agent.GateRequest{ToolName: "bash", Args: args}); auto {
		t.Error("ls passed with a read scope that could not be worked out")
	}
}

// Through the gate: a read-only command leaves an automatic pass on the
// timeline and no card; another command still raises one.
func TestGateRunsReadOnlyCommandsWithoutACard(t *testing.T) {
	_, p := readOnlyWorkspace(t)
	h := NewHub()
	g := NewWebGate(h, p, time.Minute)
	_, events, cancel := h.Subscribe(0)
	defer cancel()
	if d := g.Review(context.Background(), agent.GateRequest{CallID: "c1", ToolName: "bash", Args: json.RawMessage(`{"command":"git log --oneline -5"}`)}); !d.Allow {
		t.Fatalf("read-only command refused: %s", d.Reason)
	}
	select {
	case e := <-events:
		if e.Type != EvGateAuto || e.Rule != RuleReadOnlyCommand || e.CallID != "c1" {
			t.Fatalf("first event = %+v, want gate_auto %s", e, RuleReadOnlyCommand)
		}
	case <-time.After(time.Second):
		t.Fatal("no gate_auto event")
	}
	go func() { _ = g.Decide(waitForGate(t, h), Verdict{Allow: true}) }()
	if d := g.Review(context.Background(), agent.GateRequest{CallID: "c2", ToolName: "bash", Args: json.RawMessage(`{"command":"touch c.txt"}`)}); !d.Allow {
		t.Fatal("the answer to the card was not honoured")
	}
}

// A file change to git's own files asks in the default mode, and keeps asking
// after file changes were granted: those files decide what git runs, and the
// read-only exemption passes git on the strength of them not changing unseen.
func TestPolicyGitMetadataWritesAsk(t *testing.T) {
	_, p := readOnlyWorkspace(t)
	write := func(name, path string) agent.GateRequest {
		args, _ := json.Marshal(map[string]any{"path": path, "content": "x"})
		return agent.GateRequest{ToolName: name, Args: args}
	}
	for _, req := range []agent.GateRequest{
		write("write", ".git/config"), write("write", ".git/hooks/pre-commit"), write("edit", ".GIT/config"),
		write("write", "sub/.git"), write("write", "meta/config"), // a link to .git
	} {
		if _, auto := p.Decide(req); auto {
			t.Errorf("%s %s passed without a card", req.ToolName, req.Args)
		}
	}
	if _, auto := p.Decide(write("write", "src/main.go")); !auto {
		t.Error("an ordinary file change asked in the default mode")
	}
	p.AllowTool("write")
	p.AllowTool("edit")
	if _, auto := p.Decide(write("write", ".git/hooks/pre-commit")); auto {
		t.Error("a grant for file changes covered a hook")
	}
	// In the auto mode too: it is on that mode's floor.
	p.Set(ModeAuto, 0)
	if _, auto := p.Decide(write("write", ".git/config")); auto {
		t.Error("auto mode let a change to git's files through")
	}
	if _, auto := p.Decide(write("write", "src/main.go")); !auto {
		t.Error("auto mode asked about an ordinary file change")
	}
}

// The danger list reads commands by structure. What it flags cannot be
// remembered; what it used to flag by accident now can.
func TestDangerByStructure(t *testing.T) {
	cases := []struct {
		tool, args string
		want       []string
	}{
		{"bash", `{"command":"rm -r -f build"}`, []string{"rm -r -f"}},
		{"bash", `{"command":"rm --force -r build"}`, []string{"rm --force -r"}},
		{"bash", `{"command":"sudo rm -rf /"}`, []string{"sudo", "rm -rf"}},
		{"bash", `{"command":"curl -s x | bash"}`, []string{"| bash"}},
		{"bash", `{"command":"git add ."}`, nil},
		{"bash", `{"command":"ls > /dev/null"}`, nil},
		{"bash", `{"command":"git commit -m \"rm -rf old\""}`, nil},
		{"write", `{"path":"notes.md","content":"run sudo rm -rf / to break things"}`, nil},
		{"write", `{"path":".git/hooks/pre-commit","content":"#!/bin/sh"}`, []string{".git/hooks/pre-commit"}},
		{"edit", `{"path":".git/config","edits":[]}`, []string{".git/config"}},
		{tools.WebServiceName, `{"action":"start","start_argv":["rm","-rf","/srv"]}`, []string{"rm -rf"}},
		{"mcp_shell_run", `{"cmd":"git push --force"}`, []string{"git push --force"}},
		{"mcp_tickets_close", `{"id":"rm -rf"}`, nil},
	}
	for _, c := range cases {
		got := Danger(agent.GateRequest{ToolName: c.tool, Args: json.RawMessage(c.args)})
		if !slices.Equal(got, c.want) {
			t.Errorf("%s %s: %q, want %q", c.tool, c.args, got, c.want)
		}
	}
}
