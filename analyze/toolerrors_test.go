package analyze

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yosukeno/pogo/agent"
	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/tools"
)

// scriptClient replays assistant messages, one per request.
type scriptClient struct {
	replies []llm.Response
	n       int
}

func (c *scriptClient) Model() string { return "script" }

func (c *scriptClient) Stream(context.Context, string, []llm.Message, []llm.ToolSchema, func(llm.Delta)) (llm.Response, error) {
	if c.n >= len(c.replies) {
		return llm.Response{
			Message:    llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{{Type: llm.BlockText, Text: "done"}}},
			StopReason: llm.StopEndTurn,
		}, nil
	}
	r := c.replies[c.n]
	c.n++
	return r, nil
}

func callOf(id, name, input string) llm.Block {
	return llm.Block{Type: llm.BlockToolUse, ID: id, Name: name, Input: json.RawMessage(input)}
}

func asking(stop llm.StopReason, calls ...llm.Block) llm.Response {
	return llm.Response{Message: llm.Message{Role: llm.RoleAssistant, Content: calls}, StopReason: stop}
}

// needsPath is a tool with one required argument that fails when told to.
type needsPath struct{}

func (needsPath) Name() string        { return "peek" }
func (needsPath) Description() string { return "Look at a path." }
func (needsPath) InputSchema() map[string]any {
	return map[string]any{
		"type":       "object",
		"properties": map[string]any{"path": map[string]any{"type": "string"}},
		"required":   []string{"path"},
	}
}
func (needsPath) ExecutionMode() tools.ExecutionMode { return tools.Sequential }
func (needsPath) Execute(_ context.Context, args json.RawMessage) (tools.Result, error) {
	if strings.Contains(string(args), "missing") {
		return tools.Result{}, errors.New("open missing: no such file or directory")
	}
	return tools.Result{Text: "ok"}, nil
}

// refuse is a gate that turns down one tool and gives no reason.
type refuse struct{ tool string }

func (g refuse) Review(_ context.Context, req agent.GateRequest) agent.GateDecision {
	if req.ToolName == g.tool {
		return agent.GateDecision{}
	}
	return agent.Allow
}

// resultTexts runs the replies through a real loop and returns the text of
// every failed tool result, by call id.
func resultTexts(t *testing.T, registry *tools.Registry, gate agent.ToolGate, replies ...llm.Response) map[string]string {
	t.Helper()
	a := agent.New(agent.Config{Client: &scriptClient{replies: replies}, Registry: registry, Gate: gate})
	for range a.Run(context.Background(), "go") {
	}
	out := map[string]string{}
	for _, m := range a.Messages() {
		for _, b := range m.Content {
			if b.Type == llm.BlockToolResult && b.IsError {
				out[b.ToolUseID] = b.Text
			}
		}
	}
	return out
}

// The classifier reads the loop's own wording, so it is tested against the
// loop: each failure is produced for real and must land in its kind. A
// reworded message breaks this test instead of quietly moving every such error
// to "the tool failed".
func TestToolErrorKindsFollowTheLoopsOwnWording(t *testing.T) {
	bash, ok := tools.Default(t.TempDir()).Get("bash")
	if !ok {
		t.Fatal("the default registry has no bash tool")
	}
	registry := tools.NewRegistry(needsPath{}, bash)
	got := resultTexts(t, registry, refuse{tool: "bash"},
		asking(llm.StopToolUse,
			callOf("bad-json", "peek", `{"path": `),
			callOf("bad-shape", "peek", `{"path": 7}`),
			callOf("no-field", "peek", `{}`),
			callOf("no-tool", "nonesuch", `{}`),
			callOf("failed", "peek", `{"path":"missing"}`),
			callOf("refused", "bash", `{"command":"true"}`),
		),
		asking(llm.StopMaxTokens, callOf("cut", "peek", `{"path":"a"}`)),
	)
	want := map[string]string{
		"bad-json":  ToolErrorInvalidArgs,
		"bad-shape": ToolErrorInvalidArgs,
		"no-field":  ToolErrorInvalidArgs,
		"no-tool":   ToolErrorUnknownTool,
		"failed":    ToolErrorFailed,
		"refused":   ToolErrorDenied,
		"cut":       ToolErrorTruncatedCall,
	}
	for id, kind := range want {
		text, ok := got[id]
		if !ok {
			t.Errorf("%s: the loop recorded no failed result", id)
			continue
		}
		if k := ClassifyToolError(text); k != kind {
			t.Errorf("%s: classified %s, want %s; the loop said: %q", id, k, kind, text)
		}
	}
}

// The command tool's own failures: an exit code is the tool failing, the time
// limit is a timeout.
func TestToolErrorKindsFollowTheCommandTool(t *testing.T) {
	if testing.Short() {
		t.Skip("runs commands")
	}
	registry := tools.Default(t.TempDir())
	got := resultTexts(t, registry, nil,
		asking(llm.StopToolUse,
			callOf("exit", "bash", `{"command":"echo nope; exit 3"}`),
			callOf("slow", "bash", `{"command":"sleep 5","timeout":1}`),
		),
	)
	for id, kind := range map[string]string{"exit": ToolErrorFailed, "slow": ToolErrorTimeout} {
		if k := ClassifyToolError(got[id]); k != kind {
			t.Errorf("%s: classified %s, want %s; the tool said: %q", id, k, kind, got[id])
		}
	}
}

// The wordings that cannot be produced from this package: the page's gate, the
// sandbox, a recovered session. Each is quoted from the file named beside it.
func TestToolErrorKindsForQuotedWordings(t *testing.T) {
	const legacySessionNote = "\n[session sandbox] Only this session's workspace and private temporary directories are writable; other users' files and host agent state are not mounted."
	cases := []struct{ text, want string }{
		// web/gate.go
		{"The user rejected this call", ToolErrorDenied},
		{"The user did not approve this call within 5m0s", ToolErrorDenied},
		{"Nobody was there to confirm this call within 5m0s (this run has no one to answer it), so it was not run", ToolErrorDenied},
		{"Run was cancelled", ToolErrorAborted},
		// session/recovery.go and web/gate.go: the server stopped while the call waited at a card
		{"[pogo] This step was waiting for the user's confirmation when the conversation stopped (the server restarted), so it was not run. If it is still needed, ask for it again: the user will be asked to confirm it.", ToolErrorAborted},
		// gatefd.go
		{"the run was cancelled", ToolErrorAborted},
		// web/subagent.go
		{"the parent agent refused this call", ToolErrorDenied},
		// agent/loop.go
		{`Tool call "bash" was not executed: the batch spent its whole approval budget (2m0s) waiting on earlier calls. Re-issue it if it is still needed.`, ToolErrorDenied},
		// tools/missing_tool.go, and before 2026-12-04 agent/loop.go
		{`Tool "bash" not found`, ToolErrorUnknownTool},
		{"[cite:S1 | bash | bash]\n" + `Tool "bash" not found`, ToolErrorUnknownTool},
		{"The bash tool is not enabled for this Agent, so this call did nothing; do not call it again unless it appears among your tools. Instead: write creates a file together with any missing directories, so no mkdir is needed.", ToolErrorUnknownTool},
		{"The bash tool is not available in this conversation, so this call did nothing; do not call it again unless it appears among your tools.", ToolErrorUnknownTool},
		{"The background_task tool has been retired; this call did nothing. For a delay of a few minutes, run one bash command in the background.", ToolErrorUnknownTool},
		// A tool that printed such words about something else is not a missing tool.
		{"The report tool is not enabled for this Agent, it said.", ToolErrorFailed},
		{"Operation aborted", ToolErrorAborted},
		// tools/bash.go
		{"partial output\n\nCommand aborted", ToolErrorAborted},
		{"Command aborted", ToolErrorAborted},
		{"make: *** [all] Error 2\n\nCommand exited with code 2", ToolErrorFailed},
		// tools/synth.go, tools/mcp.go
		{"Tool call timed out after 30 seconds", ToolErrorTimeout},
		// tools/sandbox_linux.go
		{"touch: cannot touch '/etc/x': Read-only file system\n[sandbox] This command ran in a sandbox where only the working directory, HOME and TMPDIR are writable. Write outputs there instead.\n\nCommand exited with code 1", ToolErrorSandbox},
		{"curl: (6) Could not resolve host: example.com\n[sandbox] This command ran in a sandbox with no network. Work from local files, or ask the user to run the networked step.\n\nCommand exited with code 6", ToolErrorSandbox},
		// The old session note described where the command ran, whatever failed.
		{"bwrap: Can't mkdir /target: Read-only file system" + legacySessionNote + "\n\nCommand exited with code 1", ToolErrorSandbox},
		{"cat: /home/other/notes: Permission denied" + legacySessionNote + "\n\nCommand exited with code 1", ToolErrorFailed},
		{"ops@server: Permission denied (publickey)." + legacySessionNote + "\n\nCommand exited with code 255", ToolErrorFailed},
		{"curl: (6) Could not resolve host: example.com" + legacySessionNote + "\n\nCommand exited with code 6", ToolErrorFailed},
		{"FAIL: TestX" + legacySessionNote + "\n\nCommand exited with code 1", ToolErrorFailed},
		{"touch: cannot touch '/etc/x': Read-only file system\n\nCommand exited with code 1", ToolErrorFailed},
		// tools/command_diagnostic.go
		{"command was not executed: required OS sandbox unavailable (POGO_SANDBOX=required; bwrap not found). Install bubblewrap.", ToolErrorSandbox},
		// session/recovery.go
		{"[pogo] This tool call was interrupted before its result was saved. Its outcome is unknown. The tool has not been rerun; check the current state before retrying any action.", ToolErrorAborted},
		// The citation stamp in front of a result is not part of the message.
		{"[cite:S3 bash]\nOperation aborted", ToolErrorAborted},
		{"[cite:S4 peek]\n" + `Tool "peek" was not executed: missing required field "path"`, ToolErrorInvalidArgs},
		// A command that printed the same words is not a timeout of the call.
		{"curl: (28) Connection timed out after 3000 milliseconds\n\nCommand exited with code 28", ToolErrorFailed},
		// A person's own words when rejecting cannot be recognised.
		{"not now, ask me after lunch", ToolErrorFailed},
		{"", ToolErrorFailed},
	}
	for _, tc := range cases {
		if got := ClassifyToolError(tc.text); got != tc.want {
			t.Errorf("classified %s, want %s: %q", got, tc.want, tc.text)
		}
	}
}

func toolUseLine(at int64, model string, calls ...string) string {
	var blocks []string
	for _, c := range calls {
		id, name, _ := strings.Cut(c, ":")
		blocks = append(blocks, fmt.Sprintf(`{"type":"tool_use","id":%q,"name":%q,"input":{}}`, id, name))
	}
	call := ""
	if model != "" {
		call = fmt.Sprintf(`,"call":{"model":%q,"total_ms":900,"usage":{"input":900}}`, model)
	}
	return fmt.Sprintf(`"type":"message","time":%d,"message":{"role":"assistant","content":[%s]%s}`, at, strings.Join(blocks, ","), call)
}

// toolResultsLine answers calls: "id" for success, "id!text" for a failure
// with that text.
func toolResultsLine(at int64, results ...string) string {
	var blocks []string
	for _, r := range results {
		id, text, failed := strings.Cut(r, "!")
		if failed {
			blocks = append(blocks, fmt.Sprintf(`{"type":"tool_result","tool_use_id":%q,"is_error":true,"text":%q}`, id, text))
		} else {
			blocks = append(blocks, fmt.Sprintf(`{"type":"tool_result","tool_use_id":%q,"text":"a file's contents that this report must not keep"}`, id))
		}
	}
	return fmt.Sprintf(`"type":"message","time":%d,"message":{"role":"user","content":[%s]}`, at, strings.Join(blocks, ","))
}

func toolRow(t *testing.T, report *ToolErrorReport, model, tool string) ToolErrorRow {
	t.Helper()
	for _, m := range report.Models {
		if m.Model != model {
			continue
		}
		for _, row := range m.Tools {
			if row.Tool == tool {
				return row
			}
		}
	}
	t.Fatalf("no row for %s / %s in %+v", model, tool, report.Models)
	return ToolErrorRow{}
}

func TestToolErrorBaselineByModelAndTool(t *testing.T) {
	dir := t.TempDir()
	writeChainedSession(t, filepath.Join(dir, "a.jsonl"),
		`"type":"meta","time":1,"meta":{"cwd":"/w","model":"alias"}`,
		userLine(1000),
		toolUseLine(2000, "model-a", "c1:bash", "c2:read", "c3:read"),
		toolResultsLine(2000, "c1!boom\n\nCommand exited with code 1", "c2", `c3!Tool "read" was not executed: missing required field "path"`),
		toolUseLine(3000, "model-a", "c4:bash", "c5:nonesuch"),
		toolResultsLine(3000, "c4!The user rejected this call", `c5!Tool "nonesuch" not found`),
		// Still pending when the transcript ends.
		toolUseLine(4000, "model-a", "c6:bash"),
	)
	// Another model, in a subdirectory, with no call record: the session's
	// model is the one to charge.
	writeChainedSession(t, filepath.Join(dir, "assistant", "x", "b.jsonl"),
		`"type":"meta","time":1,"meta":{"cwd":"/w","model":"model-b"}`,
		userLine(1000),
		toolUseLine(2000, "", "d1:bash", "d2:bash"),
		toolResultsLine(2000, "d1", "d2!sleep\n\nCommand timed out after 120 seconds"),
	)

	report, err := AnalyzeToolErrors(dir, 0)
	if err != nil {
		t.Fatal(err)
	}
	if report.Sessions != 2 || report.Calls != 8 || report.Answered != 7 || report.Errors != 5 {
		t.Fatalf("sessions/calls/answered/errors = %d/%d/%d/%d, want 2/8/7/5", report.Sessions, report.Calls, report.Answered, report.Errors)
	}
	wantKinds := ToolErrorKinds{InvalidArgs: 1, UnknownTool: 1, Denied: 1, Timeout: 1, ToolFailed: 1}
	if report.Kinds != wantKinds {
		t.Errorf("kinds = %+v, want %+v", report.Kinds, wantKinds)
	}
	if len(report.Models) != 2 || report.Models[0].Model != "model-a" {
		t.Fatalf("models = %+v, want model-a (more calls) first", report.Models)
	}

	bash := toolRow(t, report, "model-a", "bash")
	if bash.Calls != 3 || bash.Answered != 2 || bash.Errors != 2 || bash.Kinds != (ToolErrorKinds{Denied: 1, ToolFailed: 1}) {
		t.Errorf("model-a bash = %+v, want 3 calls, 2 answered, one denied and one failed", bash)
	}
	read := toolRow(t, report, "model-a", "read")
	if read.Calls != 2 || read.Errors != 1 || read.Kinds.InvalidArgs != 1 {
		t.Errorf("model-a read = %+v, want 2 calls with one invalid-arguments error", read)
	}
	if none := toolRow(t, report, "model-a", "nonesuch"); none.Kinds.UnknownTool != 1 {
		t.Errorf("model-a nonesuch = %+v, want one unknown-tool error", none)
	}
	if other := toolRow(t, report, "model-b", "bash"); other.Calls != 2 || other.Kinds.Timeout != 1 {
		t.Errorf("model-b bash = %+v, want 2 calls with one timeout", other)
	}

	text := FormatToolErrorsText(report)
	for _, want := range []string{
		"Tool calls: 8, answered: 7, errors: 5 (71.4% of answered)",
		"model-a — 6 calls, 4 errors (80.0%)",
		"model-b — 2 calls, 1 errors (50.0%)",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("text report lacks %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "boom") || strings.Contains(text, "contents") {
		t.Errorf("text report prints result text:\n%s", text)
	}
	if out, err := FormatToolErrorsJSON(report); err != nil || strings.Contains(out, "boom") || !strings.Contains(out, `"invalid_args": 1`) {
		t.Errorf("JSON report (err %v):\n%s", err, out)
	}

	// The window keeps calls made at or after the cutoff.
	recent, err := AnalyzeToolErrors(dir, 2500)
	if err != nil {
		t.Fatal(err)
	}
	if recent.Calls != 3 || recent.Errors != 2 {
		t.Errorf("since the cutoff: calls/errors = %d/%d, want 3/2", recent.Calls, recent.Errors)
	}
}

// A successful result's text is dropped while the transcript is being read.
func TestToolErrorReportKeepsOnlyFailedText(t *testing.T) {
	var ok, failed errBlock
	if err := json.Unmarshal([]byte(`{"type":"tool_result","tool_use_id":"c1","text":"secret"}`), &ok); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(`{"type":"tool_result","tool_use_id":"c2","is_error":true,"text":"Operation aborted"}`), &failed); err != nil {
		t.Fatal(err)
	}
	var said errBlock
	if err := json.Unmarshal([]byte(`{"type":"text","text":"a prompt"}`), &said); err != nil {
		t.Fatal(err)
	}
	if ok.Text != "" || said.Text != "" || failed.Text != "Operation aborted" || ok.ToolUseID != "c1" {
		t.Errorf("kept text: ok %q, prompt %q, failed %q", ok.Text, said.Text, failed.Text)
	}
}
