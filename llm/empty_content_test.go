package llm

import (
	"encoding/json"
	"strings"
	"testing"
)

// What a request carries where a message has nothing in it.
//
// The three roles answer differently, and only one of the answers was wrong.
// A tool message whose result was empty — a read of an empty file — went out
// with no content field at all (the field was marked omitempty), and a provider
// that requires the field refused the whole request: one empty __init__.py
// ended the run as a transport error, and every later request of that
// conversation carried the same message.

// wireJSON is history as the request's messages, each as its own JSON object.
func wireJSON(t *testing.T, history []Message, preserve bool) []map[string]json.RawMessage {
	t.Helper()
	var out []map[string]json.RawMessage
	for _, m := range toWireMessagesWithReasoning("", history, preserve) {
		raw, err := json.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(raw, &fields); err != nil {
			t.Fatal(err)
		}
		out = append(out, fields)
	}
	return out
}

func stringField(t *testing.T, m map[string]json.RawMessage, name string) (string, bool) {
	t.Helper()
	raw, ok := m[name]
	if !ok {
		return "", false
	}
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		t.Fatalf("%s is not a string: %s", name, raw)
	}
	return s, true
}

func toolTurn(results ...Block) []Message {
	var calls []Block
	for _, r := range results {
		calls = append(calls, Block{Type: BlockToolUse, ID: r.ToolUseID, Name: "read", Input: json.RawMessage(`{"path":"x"}`)})
	}
	return []Message{
		UserText("look"),
		{Role: RoleAssistant, Content: calls},
		{Role: RoleUser, Content: results},
	}
}

// A tool message always has content, and never a blank one: the result's own
// text, or the sentence that says there was none.
func TestToolMessageAlwaysCarriesContent(t *testing.T) {
	result := func(id, text, note string) Block {
		return Block{Type: BlockToolResult, ToolUseID: id, Text: text, EmptyNote: note}
	}
	msgs := wireJSON(t, toolTurn(
		result("c1", "", ""),
		result("c2", "\n\n \t", ""),
		result("c3", "", "[The file is empty: 0 bytes.]"),
		result("c4", "package x\n", ""),
		result("c5", "  kept as written  \n", "[unused: the result has text]"),
		Block{Type: BlockToolResult, ToolUseID: "c6", Images: []Block{{Type: BlockImage, ImageRef: "shots/a.png", ImageAlt: "a page"}}},
	), false)
	if len(msgs) != 9 {
		t.Fatalf("%d messages, want the user's, the assistant's, six tool messages and the picture's", len(msgs))
	}
	want := map[string]string{
		"c1": EmptyToolResult,
		"c2": EmptyToolResult,
		"c3": "[The file is empty: 0 bytes.]",
		"c4": "package x\n",
		"c5": "  kept as written  \n",
		// A picture and no words: "no output" would be untrue.
		"c6": EmptyToolResultWithImage,
	}
	if EmptyToolResultWithImage == EmptyToolResult {
		t.Error("a result that is only a picture is described as no output")
	}
	for i, m := range msgs[2:8] {
		role, _ := stringField(t, m, "role")
		id, _ := stringField(t, m, "tool_call_id")
		content, has := stringField(t, m, "content")
		if role != "tool" || id == "" {
			t.Fatalf("message %d is %v, want a tool message with its call id", i+2, m)
		}
		if !has {
			t.Errorf("the tool message for %s has no content field: %v", id, m)
			continue
		}
		if strings.TrimSpace(content) == "" {
			t.Errorf("the tool message for %s has blank content %q", id, content)
		}
		if content != want[id] {
			t.Errorf("the tool message for %s says %q, want %q", id, content, want[id])
		}
	}
	if strings.TrimSpace(EmptyToolResult) == "" {
		t.Error("the sentence for an empty result is itself blank")
	}
}

// Whatever builds a tool message, the field is written: the type itself does
// not leave it out.
func TestToolMessageMarshalsContentEvenWhenEmpty(t *testing.T) {
	raw, err := json.Marshal(wireMessage{Role: "tool", ToolCallID: "c1"})
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		t.Fatal(err)
	}
	if content, has := fields["content"]; !has || string(content) != `""` {
		t.Errorf("a tool message with no content marshals as %s; want the content field, as an empty string", raw)
	}
}

// An assistant message that only calls tools goes out as it always has: its
// tool calls, and no content field. One with neither words nor calls (an empty
// reply, or thinking alone) is not sent. Pinned so that the fix for tool
// messages does not move them: these are the shapes every provider in the
// catalogue has been accepting.
func TestAssistantMessageWithoutWordsIsUnchanged(t *testing.T) {
	calls := Message{Role: RoleAssistant, Content: []Block{
		{Type: BlockThinking, Text: "let me look"},
		{Type: BlockToolUse, ID: "c1", Name: "read", Input: json.RawMessage(`{"path":"x"}`)},
	}}
	empty := Message{Role: RoleAssistant, Content: []Block{{Type: BlockThinking, Text: "nothing to add"}}}
	blank := Message{Role: RoleAssistant}
	history := []Message{UserText("look"), calls, {Role: RoleUser, Content: []Block{{Type: BlockToolResult, ToolUseID: "c1", Text: "ok"}}}, empty, blank, UserText("and now?")}

	msgs := wireJSON(t, history, false)
	var roles []string
	for _, m := range msgs {
		role, _ := stringField(t, m, "role")
		roles = append(roles, role)
	}
	if got := strings.Join(roles, " "); got != "user assistant tool user" {
		t.Fatalf("roles on the wire: %s; want the two assistant messages with nothing in them left out", got)
	}
	assistant := msgs[1]
	if _, has := assistant["content"]; has {
		t.Errorf("an assistant message that only calls tools now has a content field: %v", assistant)
	}
	if _, has := assistant["tool_calls"]; !has {
		t.Errorf("the assistant message lost its tool calls: %v", assistant)
	}
	if _, has := assistant["reasoning_content"]; has {
		t.Errorf("reasoning is sent without being asked for: %v", assistant)
	}

	// Where a provider wants the reasoning back, it is there even when empty,
	// and the content field is still left out.
	preserved := wireJSON(t, history, true)[1]
	if reasoning, has := stringField(t, preserved, "reasoning_content"); !has || reasoning != "let me look" {
		t.Errorf("reasoning_content = %q, present %v", reasoning, has)
	}
	if _, has := preserved["content"]; has {
		t.Errorf("with reasoning kept, the assistant message has a content field: %v", preserved)
	}
}

// A user message with nothing a person said or attached is not sent, as
// before; one that is only blanks is sent as written. A message that holds
// tool results goes out as those tool messages and nothing else.
func TestUserMessageWithoutWordsIsUnchanged(t *testing.T) {
	msgs := wireJSON(t, []Message{
		UserText("first"),
		{Role: RoleUser},
		{Role: RoleUser, Content: []Block{{Type: BlockText, Text: ""}}},
		UserText("  "),
	}, false)
	if len(msgs) != 2 {
		t.Fatalf("%d messages on the wire, want the first and the blank one: %v", len(msgs), msgs)
	}
	if content, has := stringField(t, msgs[1], "content"); !has || content != "  " {
		t.Errorf("a message of blanks went out as %v", msgs[1])
	}
}

// The text form of tool history (for an endpoint without native tool
// messages) is built from the same messages, so it says the same sentence.
func TestTextToolHistorySaysAnEmptyResultToo(t *testing.T) {
	c := &OpenAIClient{compatibility: Compatibility{ToolHistory: "text", ToolCalls: "xml"}}
	if err := c.compatibility.Validate(); err != nil {
		t.Skipf("this build has no text tool history in that form: %v", err)
	}
	schemas := []ToolSchema{{Name: "read", Description: "Read a file.", InputSchema: map[string]any{"type": "object"}}}
	messages, _, err := c.protocolRequest("", toolTurn(Block{Type: BlockToolResult, ToolUseID: "c1"}), schemas)
	if err != nil {
		t.Fatal(err)
	}
	last := messages[len(messages)-1]
	if last.Role != "user" || !strings.Contains(last.Content, "<tool_result>") {
		t.Fatalf("the last message is %+v, want the tool result as text", last)
	}
	var result struct {
		Output string `json:"output"`
	}
	body := strings.TrimSuffix(strings.TrimPrefix(last.Content, "<tool_result>"), "</tool_result>")
	if err := json.Unmarshal([]byte(body), &result); err != nil {
		t.Fatalf("the text result does not parse: %v in %q", err, last.Content)
	}
	if result.Output != EmptyToolResult {
		t.Errorf("the text form of an empty result says %q, want %q", result.Output, EmptyToolResult)
	}
}

// The prefix fingerprint follows what is sent: two results that go out as
// different sentences are different prefixes.
func TestFingerprintFollowsTheSentenceForAnEmptyResult(t *testing.T) {
	history := func(note string) []Message {
		return toolTurn(Block{Type: BlockToolResult, ToolUseID: "c1", EmptyNote: note})
	}
	plain, _ := HistoryFingerprints(history(""), -1)
	noted, _ := HistoryFingerprints(history("[The file is empty: 0 bytes.]"), -1)
	again, _ := HistoryFingerprints(history("[The file is empty: 0 bytes.]"), -1)
	if plain == noted {
		t.Error("two requests that send different text for a result have the same fingerprint")
	}
	if noted != again {
		t.Error("the same request has two fingerprints")
	}
}
