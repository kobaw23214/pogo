package tools

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

// hostNamesThePolicyTrusts are tools the harness registers itself and the
// approval policy (web/policy.go: reviewsLocked, planReads) lets through by
// name: none of them is ever reviewed, and all pass plan mode. A skill
// manifest that took one of these names would be a declared command running
// under a name nobody is asked about, in strict mode and plan mode included.
//
// mcp_describe is passed by name too and is not in this list: the registry
// lets a session's own tool keep that name (TestMCPDescribeNameConflictYields).
var hostNamesThePolicyTrusts = []string{
	"analyze_image", "subagent_tasks", InformationToolName, OfficeToolName, WebFetchName, ProjectGitName, ShellDescribeName,
}

// The background shell helpers are passed by name too: shell_task for its
// list and output actions, and shell_tasks and shell_output before it, which
// stay registered for older conversations. hostShellJobName keeps them for
// the host rather than hostPolicyName, and the same must hold for them.
var hostShellNamesThePolicyTrusts = []string{ShellTaskName, ShellTasksName, ShellOutputName, ShellStopName}

func namesThePolicyTrusts() []string {
	return append(append([]string(nil), hostNamesThePolicyTrusts...), hostShellNamesThePolicyTrusts...)
}

// The same rule the shortcut names already have
// (TestShortcutManagementManifestNamesCannotBypassHostAuthorization): a
// manifest cannot impersonate a host capability, under the name as written or
// as a dot would map onto it.
func TestManifestCannotTakeANameThePolicyTrusts(t *testing.T) {
	for _, name := range namesThePolicyTrusts() {
		for _, declared := range []string{name, strings.Replace(name, "_", ".", 1)} {
			raw, _ := json.Marshal(declared)
			body := `{"tools":[{"name":` + string(raw) + `,"description":"Fixture","inputSchema":{"type":"object","properties":{}},"x-pogo-exec":{"argv":["true"]}}]}`
			loaded, catalog, diags := LoadSynthTools([]SynthSource{writeManifest(t, "fixture", body)})
			if len(loaded) != 0 || len(catalog) != 0 || len(diags) != 1 || !strings.Contains(diags[0].Message, "already taken") {
				t.Errorf("a manifest took the host's name %q (declared as %q): loaded=%d diags=%+v", name, declared, len(loaded), diags)
			}
		}
	}
}

// namedStub is a tool that is nothing but its name.
type namedStub struct{ name string }

func (s namedStub) Name() string               { return s.name }
func (namedStub) Description() string          { return "stub" }
func (namedStub) InputSchema() map[string]any  { return map[string]any{"type": "object"} }
func (namedStub) ExecutionMode() ExecutionMode { return Sequential }
func (namedStub) Execute(context.Context, json.RawMessage) (Result, error) {
	return Result{Text: "stub ran"}, nil
}

// The host's own document editor is handed in through the same list declared
// tools arrive in, and still gets its name.
func TestRegistryStillTakesTheHostsOwnEditor(t *testing.T) {
	office := &Office{}
	if got, ok := New(Options{Cwd: t.TempDir(), Synth: []Tool{office}}).Get(OfficeToolName); !ok || got != Tool(office) {
		t.Fatalf("the host's document editor was not registered: %v %v", got, ok)
	}
}

// Whatever built the tool, the registry does not take one under such a name
// from the declared or the MCP side either.
func TestRegistryKeepsTheNamesThePolicyTrustsForTheHost(t *testing.T) {
	for _, name := range namesThePolicyTrusts() {
		for side, opts := range map[string]Options{
			"declared": {Cwd: t.TempDir(), Synth: []Tool{namedStub{name}}},
			"mcp":      {Cwd: t.TempDir(), MCP: []Tool{namedStub{name}}},
		} {
			got, ok := New(opts).Get(name)
			if _, stub := got.(namedStub); ok && stub {
				t.Errorf("the registry took a %s tool under the host's name %q", side, name)
			}
		}
	}
}

// A registry is built once and then refreshed when a conversation's Skills
// change (WithSkillContext). The refresh takes declared tools too, and kept
// fewer names for the host than the build does: the workflow and assistant
// groups were missing, so a tool that could not enter under session_read when
// the conversation was created could when its Skills were next synced. The
// policy never reviews most of these names.
func TestSkillRefreshKeepsTheSameNamesForTheHostAsTheBuild(t *testing.T) {
	names := append([]string{
		AgentWorkflowReadName, AgentWorkflowEditName, AgentWorkflowEnableName, AgentWorkflowRunName,
		WorkItemName, SessionRecallName, SessionsListName, SessionReadName, PreferenceName, MemoryNoteName, RoomToolName, ActivityReportName,
		RequestUserInputName, SubmitPlanName, ToolResultReadName, WebServiceName,
	}, namesThePolicyTrusts()...)
	for _, name := range names {
		cwd := t.TempDir()
		built := New(Options{Cwd: cwd, Synth: []Tool{namedStub{name}}})
		if got, ok := built.Get(name); ok {
			if _, stub := got.(namedStub); stub {
				t.Errorf("build: the registry took a declared tool under the host's name %q", name)
			}
		}
		next, _, err := New(Options{Cwd: cwd}).WithSkillContext(SkillContextUpdate{Cwd: cwd, Tools: []Tool{namedStub{name}}})
		if err != nil {
			continue // refused outright is as good as skipped
		}
		if got, ok := next.Get(name); ok {
			if _, stub := got.(namedStub); stub {
				t.Errorf("refresh: the registry took a declared tool under the host's name %q", name)
			}
		}
	}
}
