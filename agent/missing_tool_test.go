package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/tools"
)

func oneCall(id, name, input string) llm.Response {
	return llm.Response{
		Message: llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{{
			Type: llm.BlockToolUse, ID: id, Name: name, Input: json.RawMessage(input),
		}}},
		StopReason: llm.StopToolUse,
	}
}

// Server 24, 12-04: an Agent with write and without bash was asked for an HTML
// page, and its model ran `mkdir -p` for the page's folder before writing it.
// It read only `Tool "bash" not found`, and the page drew a failed command in
// red. The model now reads that the Agent does not have bash turned on, that
// write makes the folder itself, and what to tell the user; the result
// carries the receipt the page words as a skipped step; and the skipped call
// is no source to cite. The write after it makes the folder, as promised.
func TestACallToAToolTheAgentDidNotTurnOnSaysWhyAndWhatInstead(t *testing.T) {
	cwd := t.TempDir()
	only := []string{"write"}
	registry := tools.New(tools.Options{Cwd: cwd, SpillDir: filepath.Join(t.TempDir(), "spill"), ResultScope: t.Name(), Enabled: &only})
	if _, ok := registry.Get("bash"); ok {
		t.Fatal("the fixture Agent has bash")
	}
	client := &fakeClient{responses: []llm.Response{
		oneCall("mkdir", "bash", `{"command":"mkdir -p artifacts/uds-report"}`),
		oneCall("page", "write", `{"path":"artifacts/uds-report/index.html","content":"<!doctype html>\n"}`),
		final("页面写好了：artifacts/uds-report/index.html"),
	}}
	a := newWithEvidence(Config{Client: client, Registry: registry, Citations: true, Cwd: cwd})
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	events := drain(a.Run(ctx, "把统计做成一个 HTML 页面"))

	var result llm.Block
	for _, m := range a.Messages() {
		for _, b := range m.Content {
			if b.Type == llm.BlockToolResult && b.ToolUseID == "mkdir" {
				result = b
			}
		}
	}
	if !result.IsError {
		t.Fatalf("the bash call came back as %+v, want an error result", result)
	}
	for _, want := range []string{
		"The bash tool is not enabled for this Agent, so this call did nothing",
		"do not call it again unless it appears among your tools",
		"write creates a file together with any missing directories, so no mkdir is needed",
		"edit changes part of a file",
		"read, ls, find and grep look at files",
		"the user can turn it on in this Agent's settings",
	} {
		if !strings.Contains(result.Text, want) {
			t.Errorf("the model read %q; want it to say %q", result.Text, want)
		}
	}
	if strings.Contains(result.Text, "not found") {
		t.Errorf("the model still reads the bare not-found: %q", result.Text)
	}
	// Nothing ran, so nothing was observed: no citation stamp on the result.
	if strings.Contains(result.Text, "[cite:") || len(result.Source) != 0 {
		t.Errorf("the skipped call was registered as a source: %q, %s", result.Text, result.Source)
	}
	if string(result.Details) != `{"missing_tool":"not_enabled"}` {
		t.Errorf("the transcript's receipt is %s", result.Details)
	}

	var ended *Event
	for i, e := range events {
		if e.Kind == EventToolEnd && e.ToolCallID == "mkdir" {
			ended = &events[i]
		}
		if e.Kind == EventAgentEnd && e.Err != nil {
			t.Fatalf("the run ended on the missing tool: %v", e.Err)
		}
	}
	if ended == nil {
		t.Fatal("no tool_end for the bash call")
	}
	if d, ok := ended.ToolDetails.(tools.MissingToolDetails); !ok || d.Reason != tools.MissingToolNotEnabled {
		t.Errorf("tool_end carries %#v, want the not-enabled receipt", ended.ToolDetails)
	}
	if !ended.IsError || ended.Source != nil {
		t.Errorf("tool_end: is_error %v, source %+v", ended.IsError, ended.Source)
	}

	// What the alternative was said to do, it did: the folder exists.
	if _, err := os.Stat(filepath.Join(cwd, "artifacts", "uds-report", "index.html")); err != nil {
		t.Errorf("the write after the skipped mkdir did not make the page: %v", err)
	}
}

// What is missing for another reason than the Agent's choice is said so, with
// no settings to send the user to; a name pogo has no tool of says that.
func TestACallToAToolThatIsNotHereForAnotherReason(t *testing.T) {
	for _, tc := range []struct {
		name     string
		registry *tools.Registry
		call     string
		reason   string
		want     []string
		not      []string
	}{
		{
			// An explore subagent: read-only, whatever the Agent selected.
			name:     "read-only conversation",
			registry: tools.New(tools.Options{Cwd: t.TempDir(), SpillDir: filepath.Join(t.TempDir(), "spill"), ResultScope: "explore", ReadOnly: true}),
			call:     "bash",
			reason:   tools.MissingToolUnavailable,
			want:     []string{"The bash tool is not available in this conversation", "read, ls, find and grep look at files"},
			not:      []string{"settings", "write creates"},
		},
		{
			name:     "a name no tool has",
			registry: tools.NewRegistry(),
			call:     "python",
			reason:   tools.MissingToolUnknown,
			want:     []string{`There is no tool named "python" in this conversation, so this call did nothing`},
			not:      []string{"settings"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := &fakeClient{responses: []llm.Response{oneCall("c", tc.call, `{"command":"ls"}`)}}
			a := newWithEvidence(Config{Client: client, Registry: tc.registry})
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			drain(a.Run(ctx, "go"))
			var result llm.Block
			for _, m := range a.Messages() {
				for _, b := range m.Content {
					if b.Type == llm.BlockToolResult && b.ToolUseID == "c" {
						result = b
					}
				}
			}
			for _, want := range tc.want {
				if !strings.Contains(result.Text, want) {
					t.Errorf("read %q; want %q", result.Text, want)
				}
			}
			for _, not := range tc.not {
				if strings.Contains(result.Text, not) {
					t.Errorf("read %q; it should not say %q", result.Text, not)
				}
			}
			if want := `{"missing_tool":"` + tc.reason + `"}`; string(result.Details) != want {
				t.Errorf("receipt %s, want %s", result.Details, want)
			}
		})
	}
}
