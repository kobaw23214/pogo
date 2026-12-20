package web

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/yosukeno/pogo/config"
	"github.com/yosukeno/pogo/llm"
)

// missingToolClient plays a script to the requests that declare tools and
// keeps what each of them carried; background requests (titles and the like)
// declare none and get a plain answer.
type missingToolClient struct {
	mu        sync.Mutex
	turns     []llm.Response
	schemas   [][]llm.ToolSchema
	histories [][]llm.Message
}

func (*missingToolClient) Model() string { return "missing-tool-fixture" }

func (c *missingToolClient) Stream(_ context.Context, _ string, history []llm.Message, schemas []llm.ToolSchema, _ func(llm.Delta)) (llm.Response, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(schemas) == 0 {
		return plainTurn()
	}
	c.schemas = append(c.schemas, schemas)
	c.histories = append(c.histories, append([]llm.Message(nil), history...))
	if len(c.histories) <= len(c.turns) {
		return c.turns[len(c.histories)-1], nil
	}
	return plainTurn()
}

// Server 24, 12-04: an Agent with write and without bash was asked for an
// HTML page; its model ran `mkdir -p` for the page's folder before writing it,
// read `Tool "bash" not found`, and the page drew the step as a failed command
// in red. Driven through the Studio's API with a scripted model:
//
//   - no declaration of the conversation names bash (write's used to);
//   - the model's next request reads why the call did nothing, that write makes
//     the folder itself, and what to tell the user;
//   - the step's tool_end, and the transcript a reload draws from, carry the
//     receipt the page words as a skipped step (web/ui agent/toolPresentation.ts);
//   - the write goes through and the run ends normally.
func TestAnAgentWithoutBashIsToldWhatToDoInstead(t *testing.T) {
	root := t.TempDir()
	client := &missingToolClient{turns: []llm.Response{
		toolTurn("bash", `{"command":"mkdir -p artifacts/uds-report"}`),
		toolTurn("write", `{"path":"artifacts/uds-report/index.html","content":"<!doctype html>\n"}`),
		textTurn("页面写好了：artifacts/uds-report/index.html"),
	}}
	h := newHarness(t, func(int) (llm.Response, error) { return plainTurn() }, func(c *Config) {
		c.Cwd = root
		c.Citations = true
		c.NewClient = func(config.Resolved, func(llm.RetryInfo)) llm.Client { return client }
	})
	def := postStudioAgent(t, h, studioAgentCapsBody("没开命令", "ready", map[string]any{"tools": []string{"write"}}), http.StatusCreated)
	sid := startStudioConversation(t, h, def.ID)

	routerQuiet(t, h, sid)
	s := h.stream(sid, "")
	if first := s.next(t); first.Type != EvSnapshot {
		t.Fatalf("first frame = %s, want snapshot", first.Type)
	}
	h.post("/api/sessions/"+sid+"/messages", `{"prompt":"把统计做成一个 HTML 页面"}`, http.StatusAccepted)
	var ended *Event
	for {
		e := s.next(t)
		if e.Type == EvToolEnd && e.CallID == "call_bash" {
			copy := e
			ended = &copy
		}
		if e.Type == EvRunEnd {
			if e.Error != "" {
				t.Fatalf("the run ended with %q", e.Error)
			}
			break
		}
	}
	s.close()

	client.mu.Lock()
	schemas, histories := client.schemas, client.histories
	client.mu.Unlock()
	if len(histories) < 3 {
		t.Fatalf("the model was asked %d times, want the bash call, the write and the answer", len(histories))
	}
	bash := regexp.MustCompile(`(?i)\bbash\b`)
	for _, schema := range schemas[0] {
		if schema.Name == "bash" {
			t.Fatal("the Agent without bash declared it")
		}
		if bash.MatchString(schema.Description) {
			t.Errorf("%s's declaration names bash, which this Agent does not have: %s", schema.Name, schema.Description)
		}
	}

	// What the model read before its write.
	var read string
	for _, m := range histories[1] {
		for _, b := range m.Content {
			if b.Type == llm.BlockToolResult && b.ToolUseID == "call_bash" {
				read = b.Text
			}
		}
	}
	for _, want := range []string{
		"The bash tool is not enabled for this Agent, so this call did nothing",
		"write creates a file together with any missing directories, so no mkdir is needed",
		"the user can turn it on in this Agent's settings",
	} {
		if !strings.Contains(read, want) {
			t.Errorf("the model read %q; want %q", read, want)
		}
	}
	if strings.Contains(read, "[cite:") {
		t.Errorf("the skipped call was stamped as a source: %q", read)
	}

	if ended == nil {
		t.Fatal("no tool_end for the bash call")
	}
	if details, _ := ended.Details.(map[string]any); details["missing_tool"] != "not_enabled" || !ended.IsError || ended.Source != nil {
		t.Errorf("tool_end: details %v, is_error %v, source %+v", ended.Details, ended.IsError, ended.Source)
	}
	var saved string
	for _, m := range h.session(sid).agent.Messages() {
		for _, b := range m.Content {
			if b.Type == llm.BlockToolResult && b.ToolUseID == "call_bash" {
				saved = string(b.Details)
			}
		}
	}
	if saved != `{"missing_tool":"not_enabled"}` {
		t.Errorf("the transcript keeps %q for the skipped call", saved)
	}
	if _, err := os.Stat(filepath.Join(root, "agents", def.ID, "artifacts", "uds-report", "index.html")); err != nil {
		t.Errorf("the write after the skipped mkdir did not make the page: %v", err)
	}
}
