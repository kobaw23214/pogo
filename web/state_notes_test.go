package web

import (
	"context"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yosukeno/pogo/agent"
	"github.com/yosukeno/pogo/config"
	"github.com/yosukeno/pogo/llm"
)

// requestLog keeps every request an assistant scenario sends, by who sent it,
// so a test can read each one as the model received it.
type requestLog struct {
	mu       sync.Mutex
	requests map[string][][]llm.Message
}

func (l *requestLog) of(role string) [][]llm.Message {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([][]llm.Message(nil), l.requests[role]...)
}

// loggingAssistantClient is the assistant scenarios' scripted model with the
// requests it is sent written down first.
type loggingAssistantClient struct {
	assistantFakeClient
	requests *requestLog
}

func (c *loggingAssistantClient) Stream(ctx context.Context, system string, history []llm.Message, schemas []llm.ToolSchema, onDelta func(llm.Delta)) (llm.Response, error) {
	role := "other"
	if strings.Contains(system, "Assistant role: coordinator") {
		role = "router"
	}
	c.requests.mu.Lock()
	c.requests.requests[role] = append(c.requests.requests[role], append([]llm.Message(nil), history...))
	c.requests.mu.Unlock()
	return c.assistantFakeClient.Stream(ctx, system, history, schemas, onDelta)
}

func stateNotesOf(request []llm.Message) []string {
	var out []string
	for _, m := range request {
		if agent.IsStateNote(m) {
			out = append(out, m.Text())
		}
	}
	return out
}

func holdsToolResult(m llm.Message) bool {
	for _, b := range m.Content {
		if b.Type == llm.BlockToolResult {
			return true
		}
	}
	return false
}

// The assistant is where state notes matter most and where they went wrong: its
// work board changes at nearly every step, a note used to follow the tool
// results that changed it, and a model that reads a note last answers it — a
// real-model run had the assistant tell the user it had "received the status
// update" in 7 replies of 39.
//
// This is the scripted version of that workload, read request by request. The
// assistant hands a task to a conversation (which changes the board in the
// middle of its run), the conversation finishes, and the assistant is told
// (a new run, with the board changed again).
func TestAssistantIsNeverAskedToAnswerAStateNote(t *testing.T) {
	requests := &requestLog{requests: map[string][][]llm.Message{}}
	h, log := newAssistantHarness(t)
	h.mgr.cfg.NewClient = func(rc config.Resolved, _ func(llm.RetryInfo)) llm.Client {
		return &loggingAssistantClient{assistantFakeClient: assistantFakeClient{model: rc.Model, log: log}, requests: requests}
	}
	a := createStudioAgent(t, h, "Assistant", "be helpful", "ready")
	router := ensureRouter(t, h, a.ID)

	studioAsk(t, h, router, "帮我写 notes/a.md")
	waitAssistant(t, h, a.ID, func(items []workStatus) bool {
		return len(items) == 1 && items[0].LastReport != nil && items[0].State == "done"
	})
	deadline := time.Now().Add(5 * time.Second)
	for len(requests.of("router")) < 3 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	// One more run, started by the user.
	studioAsk(t, h, router, "记忆测试：现在怎么样了")
	deadline = time.Now().Add(5 * time.Second)
	for len(requests.of("router")) < 4 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	got := requests.of("router")
	if len(got) < 4 {
		t.Fatalf("the assistant made %d requests, want the task, its tool result, the completion notice and the follow-up", len(got))
	}

	board := h.mgr.assistantRuntimePrompt(h.session(router), &studioAssistantRole{Role: assistantRoleRouter}, nil)()
	if !strings.Contains(board, "w1 [done]") {
		t.Fatalf("the board did not change during the scenario, so it proves nothing: %q", board)
	}
	for i, request := range got {
		last := request[len(request)-1]
		if agent.IsStateNote(last) {
			t.Errorf("request %d ends with a state note, which the model would answer:\n%q", i+1, last.Text())
		}
		for k, m := range request {
			if !agent.IsStateNote(m) {
				continue
			}
			if next := request[k+1]; next.Role != llm.RoleUser || holdsToolResult(next) || agent.IsStateNote(next) {
				t.Errorf("request %d: the note at %d stands in front of %q, not in front of something said", i+1, k, next.Text())
			}
			if !strings.Contains(m.Text(), "Background from the host") || !strings.Contains(strings.ToLower(m.Text()), "reply") {
				t.Errorf("request %d: a note does not say it is background that needs no reply: %q", i+1, m.Text())
			}
		}
	}

	// Inside the first run the board changed (the task was handed over), and
	// the request after the tool result is still the one before it, extended:
	// no note appeared, none changed, and it ends with the tool result.
	first, second := got[0], got[1]
	if !holdsToolResult(second[len(second)-1]) || !reflect.DeepEqual(second[:len(first)], first) ||
		!reflect.DeepEqual(stateNotesOf(second), stateNotesOf(first)) {
		t.Errorf("the request after the tool result is not the first one extended, notes unchanged:\n%q\n%q", stateNotesOf(first), stateNotesOf(second))
	}
	// The next run is told the board as it stands, once, in front of the
	// message that started it.
	third := got[2]
	notes := stateNotesOf(third)
	if len(notes) == 0 || !strings.Contains(notes[len(notes)-1], "w1 [") {
		t.Fatalf("the run the completion notice started was not told the board: %q", notes)
	}
	if n := len(third); !agent.IsStateNote(third[n-2]) || !strings.Contains(studioMessageText(third[n-1]), "A work item's run completed") {
		t.Errorf("the note is not directly in front of the notice that started the run")
	}
	// Everything before that note is what the model had already been sent.
	if !reflect.DeepEqual(third[:len(second)], second) {
		t.Errorf("the new run's request rewrote something the previous run had sent")
	}
}
