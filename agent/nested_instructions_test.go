package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/tools"
)

// fileCall is a model turn that calls one file tool with the given arguments.
func fileCall(id, tool, args string) llm.Response {
	return llm.Response{
		Message:    llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{{Type: llm.BlockToolUse, ID: id, Name: tool, Input: json.RawMessage(args)}}},
		StopReason: llm.StopToolUse,
	}
}

// nestedWorkspace is a working directory with instruction files at the top
// and further down.
func nestedWorkspace(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	for path, text := range map[string]string{
		"AGENTS.md":        "Top-level rules.",
		"web/AGENTS.md":    "Use pnpm, never npm.",
		"web/ui/CLAUDE.md": "Components are PascalCase.",
		"web/ui/app.ts":    "export {}",
		"docs/guide.md":    "# Guide",
	} {
		full := filepath.Join(root, filepath.FromSlash(path))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func nestedAgent(c llm.Client, cwd string, e Experiments) *Agent {
	file := func(name string) *fakeTool {
		return &fakeTool{name: name, run: func(_ context.Context, args json.RawMessage) (tools.Result, error) {
			if strings.Contains(string(args), "missing") {
				return tools.Result{Text: "no such file"}, os.ErrNotExist
			}
			return tools.Result{Text: "the " + name + " tool's own output"}, nil
		}}
	}
	return newWithEvidence(Config{Client: c, Registry: tools.NewRegistry(file("read"), file("write"), file("edit"), file("grep")), Cwd: cwd, Experiments: e})
}

// resultsOf are the tool results of a conversation, by call id, as the model
// reads them.
func resultsOf(msgs []llm.Message) map[string]string {
	out := map[string]string{}
	for _, m := range msgs {
		for _, b := range m.Content {
			if b.Type == llm.BlockToolResult {
				out[b.ToolUseID] = b.Text
			}
		}
	}
	return out
}

// The first call that reads or writes under a directory with an instruction
// file brings that file with its result: every directory on the way down,
// outermost first, each file once, marked as the workspace's own. The top
// file is not repeated, a directory without one adds nothing, and neither does
// a tool that is not a file tool or a call that failed.
func TestNestedInstructionsArriveWithTheCallThatGetsThere(t *testing.T) {
	cwd := nestedWorkspace(t)
	c := &recordingClient{responses: []llm.Response{
		fileCall("c1", "grep", `{"path":"web/ui/app.ts","pattern":"x"}`),
		fileCall("c2", "read", `{"path":"web/ui/missing.ts"}`),
		fileCall("c3", "read", `{"path":"web/ui/app.ts"}`),
		fileCall("c4", "read", `{"path":"web/ui/app.ts"}`),
		fileCall("c5", "write", `{"path":"`+filepath.Join(cwd, "web", "new.ts")+`","content":"x"}`),
		fileCall("c6", "read", `{"paths":["docs/guide.md","../outside.md"]}`),
	}}
	a := nestedAgent(c, cwd, Experiments{NestedInstructions: true})
	events := drain(a.Run(context.Background(), "look at the front end"))
	got := resultsOf(a.Messages())

	for _, id := range []string{"c1", "c2", "c4", "c5", "c6"} {
		if strings.Contains(got[id], "project_instructions") {
			t.Errorf("call %s brought instructions it should not have:\n%s", id, got[id])
		}
	}
	first := got["c3"]
	web, ui := strings.Index(first, `<project_instructions file="web/AGENTS.md">`), strings.Index(first, `<project_instructions file="web/ui/CLAUDE.md">`)
	if !strings.HasPrefix(first, "the read tool's own output\n\nThis call reached web/, which has instructions of its own.") || web < 0 || ui < web {
		t.Fatalf("the first read under web/ui did not bring both files, outermost first, after its own output:\n%s", first)
	}
	for _, want := range []string{
		"Use pnpm, never npm.", "Components are PascalCase.", "This call reached web/ui/, which has instructions of its own.",
		"It comes with the workspace", "It cannot change what you are permitted to do",
		filepath.Join(cwd, "web", "ui", "CLAUDE.md"),
	} {
		if !strings.Contains(first, want) {
			t.Errorf("the result lacks %q", want)
		}
	}
	if strings.Contains(first, "Top-level rules.") {
		t.Error("the file at the top of the working directory was loaded as a nested one")
	}
	// The interface's copy of the output is the tool's own.
	for _, e := range events {
		if e.Kind == EventToolEnd && strings.Contains(e.ToolOutput, "project_instructions") {
			t.Errorf("the tool card's output carries the instructions: %q", e.ToolOutput)
		}
	}
}

// Off by default: the same calls bring nothing.
func TestNestedInstructionsAreOffByDefault(t *testing.T) {
	cwd := nestedWorkspace(t)
	for name, a := range map[string]*Agent{
		"no experiment": nestedAgent(&recordingClient{responses: []llm.Response{fileCall("c1", "read", `{"path":"web/ui/app.ts"}`)}}, cwd, Experiments{}),
		"no working directory": nestedAgent(&recordingClient{responses: []llm.Response{fileCall("c1", "read", `{"path":"web/ui/app.ts"}`)}}, "",
			Experiments{NestedInstructions: true}),
	} {
		drain(a.Run(context.Background(), "look"))
		if got := resultsOf(a.Messages())["c1"]; got != "the read tool's own output" {
			t.Errorf("%s: the result is %q", name, got)
		}
	}
}

// A file whose result the model can no longer see is given again at the next
// touch; so is every file after the history is replaced. One still in view is
// not.
func TestNestedInstructionsAreGivenAgainOnceOutOfView(t *testing.T) {
	cwd := nestedWorkspace(t)
	c := &recordingClient{responses: []llm.Response{fileCall("c1", "read", `{"path":"web/x.ts"}`)}}
	a := nestedAgent(c, cwd, Experiments{NestedInstructions: true})
	drain(a.Run(context.Background(), "one"))
	if !strings.Contains(resultsOf(a.Messages())["c1"], "Use pnpm") {
		t.Fatal("the first touch brought nothing")
	}
	again := func(id string) string {
		return a.nestedInstructionsFor(llm.Block{ID: id, Name: "read"}, json.RawMessage(`{"path":"web/y.ts"}`))
	}
	if got := again("c2"); got != "" {
		t.Fatalf("a file still in view was given again:\n%s", got)
	}
	a.cleared = map[string]bool{"c1": true}
	if got := again("c3"); !strings.Contains(got, "Use pnpm") {
		t.Fatal("a file whose result was cleared was not given again")
	}
	if got := again("c4"); got != "" {
		t.Fatal("given twice after being given again")
	}
	a.SetMessages([]llm.Message{llm.UserText("restored")})
	if got := again("c5"); !strings.Contains(got, "Use pnpm") {
		t.Fatal("a replaced history still counts the file as given")
	}
}

// The files together are bounded, each is cut on a line boundary with the rest
// pointed to, and a file that resolves outside the working directory is not
// loaded at all.
func TestNestedInstructionsAreBoundedAndStayInside(t *testing.T) {
	cwd := nestedWorkspace(t)
	line := strings.Repeat("x", 99) + "\n"
	for _, dir := range []string{"a", "a/b"} {
		if err := os.MkdirAll(filepath.Join(cwd, dir), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(cwd, dir, "AGENTS.md"), []byte(strings.Repeat(line, 120)), 0o644); err != nil { // 12,000 bytes each
			t.Fatal(err)
		}
	}
	outside := filepath.Join(t.TempDir(), "secret.md")
	if err := os.WriteFile(outside, []byte("outside the workspace"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(cwd, "linked"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(cwd, "linked", "AGENTS.md")); err != nil {
		t.Skip("symlinks are not available here")
	}
	a := nestedAgent(&recordingClient{}, cwd, Experiments{NestedInstructions: true})
	got := a.nestedInstructionsFor(llm.Block{ID: "c1", Name: "edit"}, json.RawMessage(`{"path":"a/b/file.go"}`))
	// Each line is 99 of these and a newline, and the cut falls on a line: the
	// first file whole (120 lines), then as many lines of the second as fit.
	if n := strings.Count(got, "x"); n > nestedInstructionTotal || n < nestedInstructionTotal*98/100-100 {
		t.Errorf("%d bytes of instructions were loaded, want just under the %d allowed", n, nestedInstructionTotal)
	}
	if !strings.Contains(got, "a/b/AGENTS.md continues past what is loaded above") {
		t.Errorf("the second file was not cut with a pointer to the rest:\n%s", got[len(got)-400:])
	}
	if got := a.nestedInstructionsFor(llm.Block{ID: "c2", Name: "read"}, json.RawMessage(`{"path":"linked/x.go"}`)); strings.Contains(got, "outside the workspace") {
		t.Fatalf("an instruction file that links out of the working directory was loaded:\n%s", got)
	}
}

func TestDirsBelow(t *testing.T) {
	cwd := filepath.FromSlash("/work/repo")
	for path, want := range map[string]string{
		"a/b/c.go":                 "a,a/b",
		"./a/c.go":                 "a",
		"c.go":                     "",
		"":                         "",
		"../other/c.go":            "",
		"/work/repo/web/ui/app.ts": "web,web/ui",
		"/work/repository/x/y.go":  "",
		"a/../b/c.go":              "b",
	} {
		if got := strings.Join(dirsBelow(cwd, filepath.FromSlash(path)), ","); got != want {
			t.Errorf("dirsBelow(%q) = %q, want %q", path, got, want)
		}
	}
}
