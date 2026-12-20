package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/tools"
)

// strictEndpoint is a chat-completions endpoint that holds a request to what
// the stricter providers hold it to: every tool message has a content field,
// a string with something in it. A request that breaks the rule is refused
// with a 400, as DeepSeek refuses it. Otherwise it serves replies in order,
// then "done". It returns the server, the request bodies it accepted and the
// reasons it refused any.
func strictEndpoint(t *testing.T, replies ...[]string) (*httptest.Server, func() ([]map[string]any, []string)) {
	t.Helper()
	var (
		mu       sync.Mutex
		accepted []map[string]any
		refused  []string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		messages, _ := body["messages"].([]any)
		for i, raw := range messages {
			m, _ := raw.(map[string]any)
			if m["role"] != "tool" {
				continue
			}
			content, has := m["content"]
			text, isString := content.(string)
			if !has || !isString || strings.TrimSpace(text) == "" {
				reason := fmt.Sprintf("messages[%d]: a tool message must have content (got %v, present %v)", i, content, has)
				mu.Lock()
				refused = append(refused, reason)
				mu.Unlock()
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusBadRequest)
				fmt.Fprintf(w, `{"error":{"message":%q,"type":"invalid_request_error"}}`, reason)
				return
			}
		}
		mu.Lock()
		n := len(accepted)
		accepted = append(accepted, body)
		mu.Unlock()
		frames := []string{sseChunk(map[string]any{"content": "done"}, "stop")}
		if n < len(replies) {
			frames = replies[n]
		}
		w.Header().Set("Content-Type", "text/event-stream")
		for _, frame := range frames {
			fmt.Fprintf(w, "data: %s\n\n", frame)
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	t.Cleanup(srv.Close)
	return srv, func() ([]map[string]any, []string) {
		mu.Lock()
		defer mu.Unlock()
		return append([]map[string]any(nil), accepted...), append([]string(nil), refused...)
	}
}

// toolCallFrame is a streamed reply that calls one tool.
func toolCallFrame(id, name string, args map[string]any) []string {
	raw, _ := json.Marshal(args)
	return []string{sseChunk(map[string]any{"tool_calls": []any{map[string]any{
		"index": 0, "id": id, "type": "function", "function": map[string]any{"name": name, "arguments": string(raw)},
	}}}, "tool_calls")}
}

// lastToolContent is the content of the tool message for id in a request.
func lastToolContent(t *testing.T, request map[string]any, id string) string {
	t.Helper()
	messages, _ := request["messages"].([]any)
	for _, raw := range messages {
		m, _ := raw.(map[string]any)
		if m["role"] == "tool" && m["tool_call_id"] == id {
			text, _ := m["content"].(string)
			return text
		}
	}
	t.Fatalf("the request has no tool message for %s: %v", id, messages)
	return ""
}

// Reading an empty file does not end the run.
//
// It did, on any provider that requires a tool message to have content: the
// result of the read was the empty string, the message went out without the
// field, the request was refused, and the refusal was the end of the run — a
// run that had done nothing wrong, on a file every Python package has
// (__init__.py). The model is now told what it read: an empty file.
func TestReadingAnEmptyFileDoesNotEndTheRun(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{"pkg/__init__.py": "", "pkg/blank.txt": "\n\n"} {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	srv, seen := strictEndpoint(t,
		toolCallFrame("c1", "read", map[string]any{"path": "pkg/__init__.py"}),
		toolCallFrame("c2", "read", map[string]any{"path": "pkg/blank.txt"}),
	)
	a := newWithEvidence(Config{
		Client:   llm.New(llm.Options{BaseURL: srv.URL, Model: "fake", MaxRetries: -1}),
		Registry: tools.New(tools.Options{Cwd: dir}),
		Cwd:      dir,
	})
	var end Event
	for e := range a.Run(context.Background(), "what is in the package?") {
		if e.Kind == EventAgentEnd {
			end = e
		}
	}
	accepted, refused := seen()
	if len(refused) != 0 {
		t.Fatalf("the provider refused a request: %v", refused)
	}
	if end.Err != nil || end.EndReason != EndCompleted {
		t.Fatalf("the run ended as %q with %v; want it completed", end.EndReason, end.Err)
	}
	if len(accepted) != 3 {
		t.Fatalf("%d requests reached the model, want 3", len(accepted))
	}
	empty := lastToolContent(t, accepted[2], "c1")
	if !strings.Contains(empty, "empty") || !strings.Contains(empty, "0 bytes") {
		t.Errorf("the model was told %q about an empty file; want it to say the file is empty, 0 bytes", empty)
	}
	blank := lastToolContent(t, accepted[2], "c2")
	if !strings.Contains(blank, "blank") {
		t.Errorf("the model was told %q about a file of blank lines; want it to say so", blank)
	}
	// The conversation keeps the result as it was: nothing was read, so there
	// is no text to quote or to cite, and the sentence rides beside it.
	for _, m := range a.Messages() {
		for _, b := range m.Content {
			if b.Type != llm.BlockToolResult || b.ToolUseID != "c1" {
				continue
			}
			if b.Text != "" || b.IsError {
				t.Errorf("the empty read is recorded with text %q, error %v", b.Text, b.IsError)
			}
			if b.EmptyNote != empty {
				t.Errorf("the block's note %q is not what the model was sent (%q)", b.EmptyNote, empty)
			}
		}
	}
}

// Any tool whose result is empty gets a sentence, and a conversation saved
// before there was one is sent with one as well: the next request after
// reopening it must not be refused for an old empty result.
func TestAnyEmptyResultIsSaidToTheModel(t *testing.T) {
	srv, seen := strictEndpoint(t, toolCallFrame("c9", "quiet", map[string]any{}))
	quiet := &fakeTool{name: "quiet", run: func(context.Context, json.RawMessage) (tools.Result, error) {
		return tools.Result{}, nil // no text and no error
	}}
	a := newWithEvidence(Config{
		Client:   llm.New(llm.Options{BaseURL: srv.URL, Model: "fake", MaxRetries: -1}),
		Registry: tools.NewRegistry(quiet),
	})
	// A conversation as an older build left it: an empty result with no note.
	a.SetMessages([]llm.Message{
		llm.UserText("earlier"),
		{Role: llm.RoleAssistant, Content: []llm.Block{{Type: llm.BlockToolUse, ID: "old", Name: "quiet", Input: json.RawMessage(`{}`)}}},
		{Role: llm.RoleUser, Content: []llm.Block{{Type: llm.BlockToolResult, ToolUseID: "old"}}},
		{Role: llm.RoleAssistant, Content: []llm.Block{{Type: llm.BlockText, Text: "noted"}}},
	})
	var end Event
	for e := range a.Run(context.Background(), "again") {
		if e.Kind == EventAgentEnd {
			end = e
		}
	}
	accepted, refused := seen()
	if len(refused) != 0 || end.Err != nil {
		t.Fatalf("refused %v, ended with %v", refused, end.Err)
	}
	if len(accepted) != 2 {
		t.Fatalf("%d requests, want 2", len(accepted))
	}
	if old := lastToolContent(t, accepted[0], "old"); old != llm.EmptyToolResult {
		t.Errorf("the old empty result went out as %q, want %q", old, llm.EmptyToolResult)
	}
	if now := lastToolContent(t, accepted[1], "c9"); !strings.Contains(now, "quiet") || !strings.Contains(now, "no output") {
		t.Errorf("the new empty result went out as %q; want a sentence naming the tool", now)
	}
}

// The transcript a compaction hands the summariser says what the model was
// told about an empty result, not a bare "result:" with nothing after it.
func TestSummariserIsShownWhatAnEmptyResultSaid(t *testing.T) {
	history := []llm.Message{
		llm.UserText("look at the package"),
		{Role: llm.RoleAssistant, Content: []llm.Block{{Type: llm.BlockToolUse, ID: "c1", Name: "read", Input: json.RawMessage(`{"path":"pkg/__init__.py"}`)}}},
		{Role: llm.RoleUser, Content: []llm.Block{
			{Type: llm.BlockToolResult, ToolUseID: "c1", EmptyNote: "[The file is empty: 0 bytes.]"},
			{Type: llm.BlockToolResult, ToolUseID: "c2"},
		}},
	}
	text := renderTranscript(history)
	for _, want := range []string{"[The file is empty: 0 bytes.]", llm.EmptyToolResult} {
		if !strings.Contains(text, "result: "+want) {
			t.Errorf("the summariser's transcript lacks %q:\n%s", "result: "+want, text)
		}
	}
}
