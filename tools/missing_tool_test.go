package tools

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
)

// noCommit stands in for the Web host's project Git: present, never called.
func noCommit(context.Context, ProjectGitRequest) (Result, error) { return Result{}, nil }

func missingFixture(t *testing.T, o Options) *Registry {
	t.Helper()
	if o.Cwd == "" {
		o.Cwd = t.TempDir()
	}
	o.SpillDir, o.ResultScope = filepath.Join(t.TempDir(), "spill"), t.Name()
	return New(o)
}

// Why a conversation has no tool of a name decides what its model is told
// (tools/missing_tool.go): only a tool the Agent's selection left out is one
// the user can turn on in the Agent's settings.
func TestMissingToolSaysWhyTheConversationHasNoSuchTool(t *testing.T) {
	writeOnly := []string{"write"}
	for _, tc := range []struct {
		name   string
		reg    *Registry
		call   string
		reason string
		want   []string
		not    []string
	}{
		{
			// Server 24, 12-04.
			name: "an Agent without bash", reg: missingFixture(t, Options{Enabled: &writeOnly}), call: "bash",
			reason: MissingToolNotEnabled,
			want: []string{"The bash tool is not enabled for this Agent, so this call did nothing",
				"write creates a file together with any missing directories, so no mkdir is needed",
				"edit changes part of a file", "read, ls, find and grep look at files",
				"If the task cannot be done without bash, say so in your answer: the user can turn it on in this Agent's settings."},
		},
		{
			// What comes with bash is not turned on apart from it.
			name: "a background command without bash", reg: missingFixture(t, Options{Enabled: &writeOnly, ShellJobs: &ShellJobRunner{}}), call: ShellTaskName,
			reason: MissingToolNotEnabled,
			want: []string{"The shell_task tool is not enabled for this Agent", "write creates a file",
				"it comes with bash, which the user can turn on in this Agent's settings."},
		},
		{
			name: "shell inventory without bash", reg: missingFixture(t, Options{Enabled: &writeOnly}), call: ShellDescribeName,
			reason: MissingToolNotEnabled,
			want:   []string{"it comes with bash, which the user can turn on in this Agent's settings."},
			not:    []string{"Instead"},
		},
		{
			// A commit has no stand-in among the file tools.
			name: "a commit without bash", reg: missingFixture(t, Options{Enabled: &writeOnly, ProjectGit: noCommit}), call: ProjectGitName,
			reason: MissingToolNotEnabled,
			want:   []string{"The project_git tool is not enabled for this Agent", "it comes with bash, which the user can turn on in this Agent's settings."},
			not:    []string{"Instead"},
		},
		{
			name: "an Agent that may not write", reg: missingFixture(t, Options{Enabled: &[]string{}}), call: "write",
			reason: MissingToolNotEnabled,
			want:   []string{"The write tool is not enabled for this Agent", "this Agent's settings"},
			not:    []string{"Instead"},
		},
		{
			// An explore subagent: no command or file change, whatever is selected.
			name: "a read-only conversation", reg: missingFixture(t, Options{ReadOnly: true}), call: "bash",
			reason: MissingToolUnavailable,
			want:   []string{"The bash tool is not available in this conversation", "Instead: read, ls, find and grep look at files."},
			not:    []string{"settings", "write creates"},
		},
		{
			// Bash selected, but the conversation may run no command at all.
			name: "commands refused", reg: missingFixture(t, Options{Scope: NoCommandScope()}), call: "bash",
			reason: MissingToolUnavailable,
			want:   []string{"The bash tool is not available in this conversation", "write creates a file"},
			not:    []string{"settings"},
		},
		{
			// Only a sentinel's event batch has it.
			name: "the decision verb outside an event batch", reg: missingFixture(t, Options{}), call: WatchDecideName,
			reason: MissingToolUnavailable,
			want:   []string{"The watch_decide tool is not available in this conversation"},
		},
		{
			name: "a name no tool has", reg: missingFixture(t, Options{}), call: "run_command",
			reason: MissingToolUnknown,
			want:   []string{`There is no tool named "run_command" in this conversation, so this call did nothing; do not call it again unless it appears among your tools.`},
			not:    []string{"settings", "Instead"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, ok := tc.reg.Get(tc.call); ok {
				t.Fatalf("the fixture has %s", tc.call)
			}
			text, details := tc.reg.MissingTool(tc.call)
			if details.Reason != tc.reason {
				t.Errorf("reason %q, want %q (%s)", details.Reason, tc.reason, text)
			}
			for _, want := range tc.want {
				if !strings.Contains(text, want) {
					t.Errorf("%q does not say %q", text, want)
				}
			}
			for _, not := range tc.not {
				if strings.Contains(text, not) {
					t.Errorf("%q says %q", text, not)
				}
			}
		})
	}
}

// A retired tool keeps its own notice of what replaced it.
func TestMissingToolKeepsTheRetiredNotice(t *testing.T) {
	text, details := missingFixture(t, Options{}).MissingTool(BackgroundTaskName)
	notice, _ := RetiredToolNotice(BackgroundTaskName)
	if text != notice || details.Reason != MissingToolRetired {
		t.Errorf("got %q (%s)", text, details.Reason)
	}
}

// An Agent without bash is not told on every request that it has one: no
// declaration of its conversation names the tool (12-04: write's did, and
// that Agent's model called bash to make a folder).
func TestNoDeclarationNamesBashWhereThereIsNone(t *testing.T) {
	selection := []string{"write", WebFetchName}
	reg := missingFixture(t, Options{Enabled: &selection})
	if _, ok := reg.Get("bash"); ok {
		t.Fatal("the fixture has bash")
	}
	for _, tool := range reg.Declarable() {
		if strings.Contains(strings.ToLower(tool.Description()), "bash") {
			t.Errorf("%s's declaration names bash: %s", tool.Name(), tool.Description())
		}
	}
	if desc := find(t, reg, "write").Description(); !strings.Contains(desc, "Keep scripts in the workspace (e.g. .verify/run-tests.js): /tmp is outside write's scope.") {
		t.Errorf("write lost where scripts go: %s", desc)
	}
}

// Where bash is there, web_fetch still sends a download to it, in its
// declaration and when a page is not text; where there is none, neither does.
func TestWebFetchSendsDownloadsToBashOnlyWhereThereIsBash(t *testing.T) {
	const download = "To download a file, use bash."
	with := []string{WebFetchName, "bash"}
	if desc := find(t, missingFixture(t, Options{Enabled: &with}), WebFetchName).Description(); !strings.HasSuffix(desc, download) {
		t.Errorf("with bash, web_fetch does not say where downloads go: %s", desc)
	}
	without := []string{WebFetchName}
	if desc := find(t, missingFixture(t, Options{Enabled: &without}), WebFetchName).Description(); strings.Contains(desc, "bash") {
		t.Errorf("without bash, web_fetch names it: %s", desc)
	}
	// A conversation whose commands are refused has no bash either.
	if desc := find(t, missingFixture(t, Options{Enabled: &with, Scope: NoCommandScope()}), WebFetchName).Description(); strings.Contains(desc, "bash") {
		t.Errorf("commands refused, web_fetch names bash: %s", desc)
	}
}
