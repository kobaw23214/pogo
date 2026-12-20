package agent

import (
	"context"
	"strings"
	"testing"

	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/tools"
)

// The recall hint follows the summary of a compaction when the trial is on and
// the model has the tool it speaks of; it is not there by default, and not
// there for a model that could not act on it. It does not get in the way of
// the next compaction reading the message back.
func TestRecallHintFollowsTheSummaryWhenItIsTrue(t *testing.T) {
	compacted := func(e Experiments, names ...string) *Agent {
		var registered []tools.Tool
		for _, name := range names {
			registered = append(registered, &fakeTool{name: name})
		}
		a := newWithEvidence(Config{Client: &summariser{reply: "the note"}, Registry: tools.NewRegistry(registered...), Experiments: e})
		a.SetMessages([]llm.Message{
			llm.UserText("look into it"),
			{Role: llm.RoleAssistant, Content: []llm.Block{callBlock("t1", "todo", `{"todos":[{"task":"Look into it","status":"in_progress"}]}`)}},
			{Role: llm.RoleUser, Content: []llm.Block{resultBlock("t1", "Todo list updated", false)}},
			longTalk("looking."),
		})
		if _, err := a.Compact(context.Background()); err != nil {
			t.Fatal(err)
		}
		return a
	}
	on := compacted(Experiments{RecallHint: true}, tools.ToolResultReadName, "todo")
	text := on.Messages()[0].Content[0].Text
	if want := "\n</summary>\n\n" + recallHintText + restoredStateOpen; !strings.Contains(text, want) {
		t.Fatalf("the hint does not follow the summary:\n%s", text)
	}
	if got := previousRestoredState(on.Messages()); len(got.todos) != 1 || previousSummary(on.Messages()) != "the note" {
		t.Errorf("the message does not read back with the hint in it: %+v", got.todos)
	}
	for name, a := range map[string]*Agent{
		"off by default":           compacted(Experiments{}, tools.ToolResultReadName, "todo"),
		"no tool to read a result": compacted(Experiments{RecallHint: true}, "todo"),
	} {
		if strings.Contains(a.Messages()[0].Content[0].Text, "tool_result(result_id=") {
			t.Errorf("%s: the hint is there", name)
		}
	}
}

// The sentence about the context being tidied is in the system prompt when
// the trial is on and something does tidy the context, and nowhere otherwise.
func TestTidyHintIsInThePromptWhenItIsTrue(t *testing.T) {
	prompt := func(e Experiments, edit ContextEditConfig, compact CompactConfig) string {
		a := newWithEvidence(Config{Client: &recordingClient{}, Registry: tools.NewRegistry(), SystemPrompt: "base", Experiments: e, ContextEdit: edit, Compact: compact})
		return a.modelSystemPrompt()
	}
	clearing, compacting := ContextEditConfig{Trigger: 100_000}, CompactConfig{Threshold: 180_000}
	if got := prompt(Experiments{TidyHint: true}, clearing, CompactConfig{}); got != "base\n\n"+tidyHintText {
		t.Errorf("with clearing on: %q", got)
	}
	if got := prompt(Experiments{TidyHint: true}, ContextEditConfig{}, compacting); !strings.HasSuffix(got, tidyHintText) {
		t.Errorf("with compaction on: %q", got)
	}
	if got := prompt(Experiments{TidyHint: true}, ContextEditConfig{}, CompactConfig{}); got != "base" {
		t.Errorf("with nothing tidying the context the sentence is not true, and it is there: %q", got)
	}
	if got := prompt(Experiments{}, clearing, compacting); got != "base" {
		t.Errorf("by default: %q", got)
	}
}
