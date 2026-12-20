package agent

import (
	"strings"
	"testing"

	"github.com/yosukeno/pogo/tools"
)

// What a fix owes follows the tools that change files: a conversation that can
// edit or write is told, one that cannot is not, and it is told once.
func TestCodeFixGuidanceFollowsTheToolsThatChangeFiles(t *testing.T) {
	for _, tc := range []struct {
		name string
		reg  *tools.Registry
		want bool
	}{
		{"edit", tools.NewRegistry(&fakeTool{name: "edit"}), true},
		{"write", tools.NewRegistry(&fakeTool{name: "write"}), true},
		{"both", tools.NewRegistry(&fakeTool{name: "edit"}, &fakeTool{name: "write"}), true},
		{"neither", tools.NewRegistry(&fakeTool{name: "read"}, &tools.Todo{}), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			prompt := newWithEvidence(Config{Registry: tc.reg, SystemPrompt: "base"}).modelSystemPrompt()
			if got := strings.Count(prompt, codeFixInstruction); (got == 1) != tc.want || got > 1 {
				t.Fatalf("the instruction appears %d time(s) in the prompt, want present=%v: %q", got, tc.want, prompt)
			}
		})
	}
	// The two things it has to say, in the words a reader will search for.
	for _, want := range []string{"check the callers of what you fixed", "right only because of it", "data the old code produced", "Old tests and comments", "Name the conflict in your answer"} {
		if !strings.Contains(codeFixInstruction, want) {
			t.Errorf("the instruction no longer says %q", want)
		}
	}
}
