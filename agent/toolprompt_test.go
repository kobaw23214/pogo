package agent

import (
	"strings"
	"testing"

	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/tools"
)

func TestCommitGuidanceFollowsWorkspaceAccess(t *testing.T) {
	for _, tc := range []struct {
		name string
		tool tools.Tool
		want bool
	}{
		{"local", &tools.Bash{}, true},
		{"session workspace", &tools.Bash{Scope: &tools.CommandScope{Cwd: "/work"}}, true},
		{"read-only workspace", &tools.Bash{Scope: &tools.CommandScope{Cwd: "/work", ReadOnlyWorkspace: true}}, false},
		{"delegated shell", &tools.Bash{Guard: &tools.Guard{Workspace: "/work"}}, false},
		{"no shell", &tools.Todo{}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := newWithEvidence(Config{Registry: tools.NewRegistry(tc.tool), SystemPrompt: "base"})
			if got := strings.Contains(a.modelSystemPrompt(), commitInstruction); got != tc.want {
				t.Errorf("commit guidance present = %v, want %v", got, tc.want)
			}
			a.schemas = nil
			if strings.Contains(a.modelSystemPrompt(), commitInstruction) {
				t.Error("commit guidance outlived its shell declaration")
			}
		})
	}
}

// A host's rules for one tool are sent while the model can call that tool and
// at no other time, and they are counted where they are sent.
func TestToolPromptFollowsItsToolsDeclaration(t *testing.T) {
	rules := ToolPrompt{Tool: (&tools.Todo{}).Name(), Part: PromptPart{Key: "todo_rules", Text: "Rules only a session that can call todo needs.\n"}}
	a := newWithEvidence(Config{Registry: tools.NewRegistry(&tools.Todo{}), SystemPrompt: "base", ToolPrompts: []ToolPrompt{rules}})
	p := a.modelSystemPrompt()
	if want := "base\n\nRules only a session that can call todo needs."; p != want {
		t.Fatalf("prompt with the tool declared = %q, want %q", p, want)
	}
	if a.systemPrompt != "base" {
		t.Fatal("the tool's rules were written into the saved system prompt")
	}
	if a.systemPromptTokens != int64(len(p)/llm.BytesPerToken) {
		t.Fatal("the tool's rules are missing from the fixed-cost accounting")
	}
	_, parts := a.OverheadBreakdown()
	itemized := false
	for _, part := range parts {
		itemized = itemized || (part.Kind == OverheadPrompt && part.Name == "todo_rules" && part.Tokens > 0)
	}
	if !itemized {
		t.Fatalf("the tool's rules are not itemized under their own key: %+v", parts)
	}
	// Withheld from the model's view: the rules go with it.
	a.schemas = nil
	if got := a.modelSystemPrompt(); got != "base" {
		t.Fatalf("rules outlived their tool's declaration: %q", got)
	}

	without := newWithEvidence(Config{Registry: tools.NewRegistry(), SystemPrompt: "base", ToolPrompts: []ToolPrompt{rules}})
	if got := without.modelSystemPrompt(); got != "base" {
		t.Fatalf("a session without the tool was sent its rules: %q", got)
	}
	empty := newWithEvidence(Config{Registry: tools.NewRegistry(&tools.Todo{}), SystemPrompt: "base",
		ToolPrompts: []ToolPrompt{{Tool: (&tools.Todo{}).Name(), Part: PromptPart{Key: "todo_rules", Text: "  \n"}}}})
	if got := empty.modelSystemPrompt(); got != "base" {
		t.Fatalf("an empty part added to the prompt: %q", got)
	}
}

// A part that names several tools applies when any of them is declared, and
// is sent once however many are.
func TestToolPromptForSeveralTools(t *testing.T) {
	rules := ToolPrompt{Tool: "a", Also: []string{"b"}, Part: PromptPart{Key: "ab_rules", Text: "rules for a or b"}}
	for _, tc := range []struct {
		names []string
		want  int
	}{{[]string{"c"}, 0}, {[]string{"a"}, 1}, {[]string{"b"}, 1}, {[]string{"a", "b"}, 1}} {
		var ts []tools.Tool
		for _, n := range tc.names {
			ts = append(ts, &fakeTool{name: n})
		}
		a := newWithEvidence(Config{Client: &viewClient{}, Registry: tools.NewRegistry(ts...), SystemPrompt: "base", ToolPrompts: []ToolPrompt{rules}})
		if got := strings.Count(a.modelSystemPrompt(), "rules for a or b"); got != tc.want {
			t.Errorf("declared %v: the part appears %d times, want %d", tc.names, got, tc.want)
		}
	}
}
