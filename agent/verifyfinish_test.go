package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/session"
	"github.com/yosukeno/pogo/tools"
)

// The three tools the audit looks at, as doubles: a write and an edit that
// succeed, and a command whose outcome the test picks.
func auditTools(exit int) *tools.Registry {
	bash := &fakeTool{name: "bash", run: func(context.Context, json.RawMessage) (tools.Result, error) {
		d := tools.BashDetails{Command: "go test ./...", ExitCode: exit}
		if exit != 0 {
			return tools.Result{Details: d}, fmt.Errorf("Command exited with code %d", exit)
		}
		return tools.Result{Text: "ok", Details: d}, nil
	}}
	return tools.NewRegistry(&fakeTool{name: "write"}, &fakeTool{name: "edit"}, bash)
}

func auditWrite(id, path string) llm.Response {
	return toolUseResp(id, "write", fmt.Sprintf(`{"path":%q,"content":"x"}`, path))
}

func auditEdit(id, path string) llm.Response {
	return toolUseResp(id, "edit", fmt.Sprintf(`{"path":%q,"old_string":"a","new_string":"b"}`, path))
}

func auditBash(id string) llm.Response {
	return toolUseResp(id, "bash", `{"command":"go test ./..."}`)
}

func audits(events []Event) []string {
	var out []string
	for _, e := range events {
		if e.Kind == EventSteer && strings.Contains(e.Text, "Completion audit") {
			out = append(out, e.Text)
		}
	}
	return out
}

// The case this exists for: the model edits a file and answers. It is asked,
// once, to audit the change before the run ends.
func TestCompletionAuditWhenFilesChangedAndNothingRan(t *testing.T) {
	c := &fakeClient{responses: []llm.Response{
		auditWrite("w1", "pkg/sum.go"),
		final("改好了。"),
		auditBash("b1"),
		final("改好了，go test 通过。"),
	}}
	a := newWithEvidence(Config{Client: c, Registry: auditTools(0), VerifyFinish: true})

	events := drain(a.Run(context.Background(), "把 sum 改成支持负数"))
	end := endOf(t, events)
	if end.EndReason != EndCompleted || end.Err != nil {
		t.Fatalf("EndReason = %q, err = %v; want completed", end.EndReason, end.Err)
	}
	got := audits(events)
	if len(got) != 1 {
		t.Fatalf("audits = %d, want exactly 1: %q", len(got), got)
	}
	for _, want := range []string{
		"treat completion as not yet proven",
		"Match the check to the claim",
		"Do not make a check pass by editing the test",
		"what was not verified and why",
		"Files changed with write or edit (1):\n- pkg/sum.go\n",
		"Test files among them, going by their names: none.",
		"No command has completed successfully in this run.",
	} {
		if !strings.Contains(got[0], want) {
			t.Errorf("the audit lacks %q:\n%s", want, got[0])
		}
	}
	if !session.IsHarnessNotice(got[0]) {
		t.Error("the audit is not marked as a loop notice")
	}
	// Four calls: the write, the early answer, the check the audit bought, the
	// answer. A fifth would mean it was sent twice.
	if n := c.callCount(); n != 4 {
		t.Errorf("model calls = %d, want 4", n)
	}
}

// What clears it and what does not.
func TestCompletionAuditTrigger(t *testing.T) {
	both := func(first, second llm.Block) llm.Response {
		return llm.Response{
			Message:    llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{first, second}},
			StopReason: llm.StopToolUse,
		}
	}
	edit := auditEdit("e1", "a.go").Message.Content[0]
	bash := auditBash("b1").Message.Content[0]

	tests := []struct {
		name    string
		exit    int
		script  []llm.Response
		audited bool
		says    string
	}{
		{name: "a command succeeded after the edit", script: []llm.Response{auditEdit("e1", "a.go"), auditBash("b1")}},
		{name: "nothing was changed", script: []llm.Response{auditBash("b1")}},
		{name: "the command came before the edit", audited: true,
			script: []llm.Response{auditBash("b1"), auditEdit("e1", "a.go")},
			says:   "Changed since the last command that completed successfully: a.go."},
		{name: "the command failed", exit: 1, audited: true,
			script: []llm.Response{auditEdit("e1", "a.go"), auditBash("b1")},
			says:   "No command has completed successfully in this run."},
		{name: "edit then command in one batch", script: []llm.Response{both(edit, bash)}},
		{name: "command then edit in one batch", audited: true, script: []llm.Response{both(bash, edit)}},
		{name: "a second edit after the command", audited: true,
			script: []llm.Response{auditEdit("e1", "a.go"), auditBash("b1"), auditEdit("e2", "b.go")},
			says:   "Files changed with write or edit (2):\n- a.go\n- b.go\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := &fakeClient{responses: append(tt.script, final("done"), final("done, checked"))}
			a := newWithEvidence(Config{Client: c, Registry: auditTools(tt.exit), VerifyFinish: true})
			got := audits(drain(a.Run(context.Background(), "go")))
			if (len(got) == 1) != tt.audited || len(got) > 1 {
				t.Fatalf("audits = %d, want one: %v", len(got), tt.audited)
			}
			if tt.says != "" && !strings.Contains(got[0], tt.says) {
				t.Errorf("the audit lacks %q:\n%s", tt.says, got[0])
			}
		})
	}
}

// An edit that failed changed nothing.
func TestCompletionAuditIgnoresAFailedEdit(t *testing.T) {
	failing := &fakeTool{name: "edit", run: func(context.Context, json.RawMessage) (tools.Result, error) {
		return tools.Result{}, errors.New("old_string not found")
	}}
	c := &fakeClient{responses: []llm.Response{auditEdit("e1", "a.go"), final("没改成。")}}
	a := newWithEvidence(Config{Client: c, Registry: tools.NewRegistry(failing, &fakeTool{name: "bash"}), VerifyFinish: true})

	if got := audits(drain(a.Run(context.Background(), "go"))); len(got) != 0 {
		t.Errorf("a failed edit was audited: %q", got)
	}
}

// The host says which of the changed files are tests: a test edited to pass is
// the one thing the audit most needs the model to look at again.
func TestCompletionAuditNamesTestFiles(t *testing.T) {
	c := &fakeClient{responses: []llm.Response{
		auditEdit("e1", "pkg/sum.go"), auditEdit("e2", "pkg/sum_test.go"), auditEdit("e3", "pkg/sum.go"), final("done"),
	}}
	a := newWithEvidence(Config{Client: c, Registry: auditTools(0), VerifyFinish: true})

	got := audits(drain(a.Run(context.Background(), "go")))
	if len(got) != 1 {
		t.Fatalf("audits = %d, want 1", len(got))
	}
	for _, want := range []string{
		"Files changed with write or edit (2):\n- pkg/sum.go\n- pkg/sum_test.go (test file)\n",
		"Test files among them, going by their names: 1.",
	} {
		if !strings.Contains(got[0], want) {
			t.Errorf("the audit lacks %q:\n%s", want, got[0])
		}
	}
}

// Once per run: a model that edits again after the audit and finishes is not
// asked a second time. A new run gets its own.
func TestCompletionAuditIsSentOncePerRun(t *testing.T) {
	c := &fakeClient{responses: []llm.Response{
		auditWrite("w1", "a.go"), final("done"), auditEdit("e1", "a.go"), final("done again"),
		auditWrite("w2", "b.go"), final("done"), final("done, re-read it"),
	}}
	a := newWithEvidence(Config{Client: c, Registry: auditTools(0), VerifyFinish: true})

	if got := audits(drain(a.Run(context.Background(), "go"))); len(got) != 1 {
		t.Fatalf("first run: audits = %d, want 1", len(got))
	}
	if n := c.callCount(); n != 4 {
		t.Fatalf("first run: model calls = %d, want 4", n)
	}
	second := audits(drain(a.Run(context.Background(), "再改一处")))
	if len(second) != 1 {
		t.Fatalf("second run: audits = %d, want 1", len(second))
	}
	// Each run reports its own changes, not the conversation's.
	if !strings.Contains(second[0], "Files changed with write or edit (1):\n- b.go\n") {
		t.Errorf("the second run's audit lists the wrong files:\n%s", second[0])
	}
}

// It is opt-in at this level: the CLI and the web app turn it on.
func TestCompletionAuditIsOffUnlessConfigured(t *testing.T) {
	c := &fakeClient{responses: []llm.Response{auditWrite("w1", "a.go"), final("done")}}
	a := newWithEvidence(Config{Client: c, Registry: auditTools(0)})

	if got := steerTexts(drain(a.Run(context.Background(), "go"))); len(got) != 0 {
		t.Errorf("steers while off = %q", got)
	}
	if n := c.callCount(); n != 2 {
		t.Errorf("model calls = %d, want 2", n)
	}
}

// A session with no command tool cannot run anything, so the trigger could
// never clear: it is left alone.
func TestCompletionAuditNeedsACommandTool(t *testing.T) {
	c := &fakeClient{responses: []llm.Response{auditWrite("w1", "notes.md"), final("写好了")}}
	a := newWithEvidence(Config{Client: c, Registry: tools.NewRegistry(&fakeTool{name: "write"}), VerifyFinish: true})

	if got := audits(drain(a.Run(context.Background(), "go"))); len(got) != 0 {
		t.Errorf("audited a session that cannot run a command: %q", got)
	}
}

// A finished answer is never turned into a failure by the audit: with no turn
// or no budget left to act on it, it is not sent and the run ends as completed.
func TestCompletionAuditNeverCostsAFinishedAnswer(t *testing.T) {
	t.Run("no turn left", func(t *testing.T) {
		c := &fakeClient{responses: []llm.Response{auditWrite("w1", "a.go"), final("done")}}
		a := newWithEvidence(Config{Client: c, Registry: auditTools(0), VerifyFinish: true, MaxTurns: 2})
		events := drain(a.Run(context.Background(), "go"))
		if end := endOf(t, events); end.EndReason != EndCompleted {
			t.Fatalf("EndReason = %q, want completed (err: %v)", end.EndReason, end.Err)
		}
		if got := audits(events); len(got) != 0 {
			t.Errorf("audited with no turn left: %q", got)
		}
	})
	t.Run("no budget left", func(t *testing.T) {
		c := &fakeClient{responses: []llm.Response{
			auditWrite("w1", "a.go"), withUsage(final("done"), llm.Usage{Input: 5000}),
		}}
		a := newWithEvidence(Config{Client: c, Registry: auditTools(0), VerifyFinish: true, TokenBudget: 1000})
		events := drain(a.Run(context.Background(), "go"))
		if end := endOf(t, events); end.EndReason != EndCompleted {
			t.Fatalf("EndReason = %q, want completed (err: %v)", end.EndReason, end.Err)
		}
		if got := audits(events); len(got) != 0 {
			t.Errorf("audited with no budget left: %q", got)
		}
	})
}

// The file list is bounded and the count stays exact.
func TestCompletionAuditBoundsTheFileList(t *testing.T) {
	var v verifyFinish
	for i := range verifyFinishMaxFiles + 5 {
		call := auditEdit(fmt.Sprintf("e%d", i), fmt.Sprintf("pkg/f%02d.go", i)).Message.Content[0]
		v.observe([]llm.Block{call}, []llm.Block{{Type: llm.BlockToolResult, ToolUseID: call.ID, Text: "ok"}})
	}
	notice, ok := v.notice()
	if !ok {
		t.Fatal("no notice")
	}
	for _, want := range []string{
		fmt.Sprintf("Files changed with write or edit (%d):", verifyFinishMaxFiles+5),
		"- pkg/f19.go\n- and 5 more\n",
	} {
		if !strings.Contains(notice, want) {
			t.Errorf("the notice lacks %q:\n%s", want, notice)
		}
	}
	if strings.Contains(notice, "pkg/f20.go") {
		t.Errorf("the notice lists more than %d files", verifyFinishMaxFiles)
	}
}

func TestLooksLikeTestFile(t *testing.T) {
	tests := map[string]bool{
		"agent/loop_test.go":                  true,
		"web/ui/src/agent/progress.test.ts":   true,
		"src/components/Button.spec.tsx":      true,
		"tests/test_parser.py":                true,
		"pkg/test_parser.py":                  true,
		"pkg/parser_test.py":                  true,
		"conftest.py":                         true,
		"src/test/java/com/x/ParserTest.java": true,
		"app/ParserTests.cs":                  true,
		"spec/models/user_spec.rb":            true,
		"src/__tests__/a.js":                  true,
		"e2e/login.ts":                        true,
		`pkg\sum_test.go`:                     true,

		"agent/loop.go":           false,
		"docs/testing.md":         false,
		"src/contest.py":          false,
		"src/latest.go":           false,
		"pkg/attestation.go":      false,
		"notes.md":                false,
		"src/protest/handler.go":  false,
		"testdata.json":           false,
		"src/components/Test.vue": false,
	}
	for path, want := range tests {
		if got := looksLikeTestFile(path); got != want {
			t.Errorf("looksLikeTestFile(%q) = %v, want %v", path, got, want)
		}
	}
}

// The ceiling on reminders at the finish. A run with an unsaved document, an
// unsettled task list, an unverified edit and a wrong citation has four things
// to be reminded of. It gets one per attempt to finish, in the fixed order, and
// three in all; the fourth is not sent and the answer stands.
func TestFinishRemindersAreOneAtATimeInOrderAndStopAtThree(t *testing.T) {
	cited := func() llm.Response { return final("The sky is green. [1](#cite:S9)") }
	script := func() []llm.Response {
		return []llm.Response{
			officeFinishTurn("change_001", "command", "word.replace"),
			todoTurn(`[{"task":"a","status":"in_progress"}]`),
			auditWrite("w1", "a.go"),
			cited(), cited(), cited(), cited(), cited(),
		}
	}
	registry := func() *tools.Registry {
		return tools.NewRegistry(&tools.Office{Link: &officeFinishLink{}}, &tools.Todo{},
			&fakeTool{name: "write"}, &fakeTool{name: "bash"})
	}
	kinds := func(events []Event) []string {
		var out []string
		for _, text := range steerTexts(events) {
			switch {
			case strings.Contains(text, "document_session_id="):
				out = append(out, "document")
			case strings.Contains(text, "Your task list still has"):
				out = append(out, "tasks")
			case strings.Contains(text, "Completion audit"):
				out = append(out, "audit")
			case strings.Contains(text, "citation check"):
				out = append(out, "citation")
			default:
				out = append(out, "other: "+text)
			}
		}
		return out
	}

	c := &fakeClient{responses: script()}
	a := newWithEvidence(Config{Client: c, Registry: registry(), Citations: true, VerifyFinish: true, FinishChecks: []FinishCheck{OfficeFinishCheck()}})
	events := drain(a.Run(context.Background(), "go"))
	if end := endOf(t, events); end.EndReason != EndCompleted {
		t.Fatalf("EndReason = %q, want completed (err: %v)", end.EndReason, end.Err)
	}
	if got := strings.Join(kinds(events), ", "); got != "document, tasks, audit" {
		t.Errorf("reminders = %s; want document, tasks, audit", got)
	}
	// Three tool rounds, three answers each met by a reminder, and the fourth
	// answer, which stands.
	if n := c.callCount(); n != 7 {
		t.Errorf("model calls = %d, want 7", n)
	}

	// The same run without the audit has three reminders to give, and the
	// citation one is among them: it is the ceiling that held it back above,
	// not the order.
	c = &fakeClient{responses: script()}
	a = newWithEvidence(Config{Client: c, Registry: registry(), Citations: true, FinishChecks: []FinishCheck{OfficeFinishCheck()}})
	if got := strings.Join(kinds(drain(a.Run(context.Background(), "go"))), ", "); got != "document, tasks, citation" {
		t.Errorf("without the audit, reminders = %s; want document, tasks, citation", got)
	}
}

// Someone waiting comes before the audit. A message the user sent while the
// run was going is held by the host until the run ends; an audit at that point
// buys a second look at a change at the price of making that person wait for
// it, so the run ends on the answer it has and their message is taken next.
func TestCompletionAuditYieldsToAMessageWaitingBehindTheRun(t *testing.T) {
	for _, waiting := range []bool{true, false} {
		c := &fakeClient{responses: []llm.Response{auditWrite("w1", "pkg/sum.go"), final("改好了。"), final("改好了，重读过。")}}
		a := newWithEvidence(Config{Client: c, Registry: auditTools(0), VerifyFinish: true, InputWaiting: func() bool { return waiting }})

		events := drain(a.Run(context.Background(), "把 sum 改成支持负数"))
		if end := endOf(t, events); end.EndReason != EndCompleted || end.Err != nil {
			t.Fatalf("waiting=%v: EndReason = %q, err = %v", waiting, end.EndReason, end.Err)
		}
		wantAudits, wantCalls := 1, 3
		if waiting {
			wantAudits, wantCalls = 0, 2
		}
		if got := len(audits(events)); got != wantAudits {
			t.Errorf("waiting=%v: audits = %d, want %d", waiting, got, wantAudits)
		}
		if got := c.callCount(); got != wantCalls {
			t.Errorf("waiting=%v: model calls = %d, want %d", waiting, got, wantCalls)
		}
	}
}

// workspace lays out files under a fresh directory: the names only, which is
// all the question "is there anything here to run" reads.
func workspace(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for name, content := range files {
		p := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

// The audit asks the model to run what the project has. Where the project has
// nothing to run (no test file and no build or test manifest beside what was
// changed or above it), all it can buy is "I read it again", so it is not sent.
func TestCompletionAuditNeedsSomethingToRun(t *testing.T) {
	tests := []struct {
		name    string
		files   map[string]string
		changed string
		audited bool
	}{
		{name: "notes in a folder of notes", changed: "notes/decisions.md",
			files: map[string]string{"notes/decisions.md": "x", "notes/meetings/1.md": "x", "data/sales.csv": "x"}},
		{name: "a script among scripts", changed: "tools/clean_sales.py",
			files: map[string]string{"tools/clean_sales.py": "x", "legacy/units.py": "x"}},
		{name: "code with a test beside it", changed: "pkg/sum.go", audited: true,
			files: map[string]string{"pkg/sum.go": "x", "pkg/sum_test.go": "x"}},
		{name: "code under a module", changed: "internal/a/b.go", audited: true,
			files: map[string]string{"go.mod": "module m", "internal/a/b.go": "x"}},
	}
	for _, tt := range tests {
		c := &fakeClient{responses: []llm.Response{auditWrite("w1", tt.changed), final("改好了。"), final("改好了，核对过。")}}
		a := newWithEvidence(Config{Client: c, Registry: auditTools(0), VerifyFinish: true, Cwd: workspace(t, tt.files)})

		events := drain(a.Run(context.Background(), "改一下"))
		if end := endOf(t, events); end.EndReason != EndCompleted || end.Err != nil {
			t.Fatalf("%s: EndReason = %q, err = %v", tt.name, end.EndReason, end.Err)
		}
		if got := len(audits(events)) == 1; got != tt.audited {
			t.Errorf("%s: audited = %v, want %v", tt.name, got, tt.audited)
		}
	}
}

func TestRunnableCheckNear(t *testing.T) {
	scripts := func(s string) string { return `{"name":"app","scripts":{` + s + `}}` }
	tests := []struct {
		name    string
		files   map[string]string
		changed []string
		want    bool
	}{
		{name: "nothing but the file", files: map[string]string{"a.md": "x"}, changed: []string{"a.md"}},
		{name: "a test file beside it", files: map[string]string{"app/a.py": "x", "app/test_a.py": "x"}, changed: []string{"app/a.py"}, want: true},
		{name: "a test file in a directory above", files: map[string]string{"app/core/a.ts": "x", "app/a.test.ts": "x"}, changed: []string{"app/core/a.ts"}, want: true},
		{name: "a tests directory above", files: map[string]string{"src/a.py": "x", "tests/test_a.py": "x"}, changed: []string{"src/a.py"}, want: true},
		{name: "an empty tests directory", files: map[string]string{"src/a.py": "x", "tests/.keep/x": ""}, changed: []string{"src/a.py"}, want: true},
		{name: "a Makefile at the root", files: map[string]string{"Makefile": "all:", "docs/a.md": "x"}, changed: []string{"docs/a.md"}, want: true},
		{name: "pyproject.toml above", files: map[string]string{"pyproject.toml": "", "pkg/a.py": "x"}, changed: []string{"pkg/a.py"}, want: true},
		{name: "Cargo.toml above", files: map[string]string{"Cargo.toml": "", "src/main.rs": "x"}, changed: []string{"src/main.rs"}, want: true},
		{name: "package.json with a test script", files: map[string]string{"package.json": scripts(`"test":"vitest run"`), "src/a.ts": "x"}, changed: []string{"src/a.ts"}, want: true},
		{name: "package.json with a build script", files: map[string]string{"package.json": scripts(`"build:prod":"vite build"`), "src/a.ts": "x"}, changed: []string{"src/a.ts"}, want: true},
		{name: "package.json that only starts a server", files: map[string]string{"package.json": scripts(`"start":"node server.js","dev":"vite"`), "src/a.ts": "x"}, changed: []string{"src/a.ts"}},
		{name: "package.json without scripts", files: map[string]string{"package.json": `{"name":"app"}`, "src/a.ts": "x"}, changed: []string{"src/a.ts"}},
		{name: "package.json that is not JSON", files: map[string]string{"package.json": `{`, "src/a.ts": "x"}, changed: []string{"src/a.ts"}},
		{name: "a project elsewhere in the workspace", files: map[string]string{"app/go.mod": "module m", "app/main.go": "x", "notes/a.md": "x"}, changed: []string{"notes/a.md"}},
		{name: "one of several changed files has one", files: map[string]string{"app/go.mod": "module m", "app/main.go": "x", "notes/a.md": "x"}, changed: []string{"notes/a.md", "app/main.go"}, want: true},
		{name: "the changed file is itself a test", files: map[string]string{"x/test_new.py": "x"}, changed: []string{"x/test_new.py"}, want: true},
		{name: "a file that was not created after all", files: map[string]string{"a.md": "x"}, changed: []string{"gone/b.md"}},
	}
	for _, tt := range tests {
		root := workspace(t, tt.files)
		if got := runnableCheckNear(root, tt.changed); got != tt.want {
			t.Errorf("%s: runnableCheckNear = %v, want %v", tt.name, got, tt.want)
		}
		// The model may name the same files by their full paths.
		abs := make([]string, len(tt.changed))
		for i, p := range tt.changed {
			abs[i] = filepath.Join(root, filepath.FromSlash(p))
		}
		if got := runnableCheckNear(root, abs); got != tt.want {
			t.Errorf("%s, absolute paths: runnableCheckNear = %v, want %v", tt.name, got, tt.want)
		}
	}

	// Without a working directory nothing can be looked at: the audit keeps
	// its old trigger rather than going quiet on a guess.
	if !runnableCheckNear("", []string{"a.md"}) {
		t.Error("an unknown working directory was read as having nothing to run")
	}
	// A file outside the working directory is looked at where it is, and the
	// search does not climb out of it to the top of the disk.
	outside := workspace(t, map[string]string{"proj/go.mod": "module m", "proj/deep/a.go": "x", "proj/deep/note.md": "x"})
	root := workspace(t, map[string]string{"a.md": "x"})
	if runnableCheckNear(root, []string{filepath.Join(outside, "proj", "deep", "note.md")}) {
		t.Error("the search climbed above the directory of a file outside the working directory")
	}
}
