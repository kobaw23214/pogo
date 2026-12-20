package agent

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/tools"
)

// hostCheck is a host's check that says its piece once per run.
type hostCheck struct {
	mu      sync.Mutex
	runs    int
	results []string
	asked   []string
	said    bool
}

func (h *hostCheck) check(order int) FinishCheck {
	return FinishCheck{
		Name: "host", Order: order,
		BeginRun: func() {
			h.mu.Lock()
			defer h.mu.Unlock()
			h.runs++
			h.said = false
		},
		ToolResult: func(tool string, res tools.Result) {
			h.mu.Lock()
			defer h.mu.Unlock()
			h.results = append(h.results, tool+": "+res.Text)
		},
		Check: func(_ context.Context, answer llm.Message) string {
			h.mu.Lock()
			defer h.mu.Unlock()
			h.asked = append(h.asked, answer.Text())
			if h.said {
				return ""
			}
			h.said = true
			return NoticePrefix + "host check: one more thing."
		},
	}
}

// A host's check stands where its Order puts it among the built-in ones,
// after one with the same Order, and is held to the same ceiling: placed
// between the task list and the audit, its notice is the third and the audit
// is not sent.
func TestAHostsCheckStandsWhereItsOrderPutsIt(t *testing.T) {
	names := newWithEvidence(Config{Client: &fakeClient{}, Registry: tools.NewRegistry(), FinishChecks: []FinishCheck{
		(&hostCheck{}).check(FinishOrderAudit), OfficeFinishCheck(),
	}}).FinishCheckNames()
	want := []string{"document", "tasks", "audit", "host", "review", "coverage", "quote", "citation", "report"}
	if !slices.Equal(names, want) {
		t.Errorf("checks = %q, want %q", names, want)
	}

	cited := func() llm.Response { return final("The sky is green. [1](#cite:S9)") }
	c := &fakeClient{responses: []llm.Response{
		officeFinishTurn("change_001", "command", "word.replace"),
		todoTurn(`[{"task":"a","status":"in_progress"}]`),
		auditWrite("w1", "a.go"),
		cited(), cited(), cited(), cited(), cited(),
	}}
	registry := tools.NewRegistry(&tools.Office{Link: &officeFinishLink{}}, &tools.Todo{},
		&fakeTool{name: "write"}, &fakeTool{name: "bash"})
	h := &hostCheck{}
	a := newWithEvidence(Config{Client: c, Registry: registry, Citations: true, VerifyFinish: true,
		FinishChecks: []FinishCheck{OfficeFinishCheck(), h.check(FinishOrderTasks + 50)}})
	events := drain(a.Run(context.Background(), "go"))
	if end := endOf(t, events); end.EndReason != EndCompleted {
		t.Fatalf("EndReason = %q, want completed (err: %v)", end.EndReason, end.Err)
	}
	if got := strings.Join(finishKinds(events), ", "); got != "document, tasks, host" {
		t.Errorf("reminders = %s; want document, tasks, host", got)
	}
}

// A host's check is asked only about an answer that ended normally, and only
// when the run has a turn and a budget left to act on its notice.
func TestAHostsCheckWaitsForAFinishedAnswerAndRoomToActOnIt(t *testing.T) {
	cut := final("done")
	cut.StopReason = llm.StopMaxTokens
	for _, tc := range []struct {
		name      string
		cfg       Config
		responses []llm.Response
		asked     int
	}{
		{"room to act", Config{}, []llm.Response{final("done"), final("done")}, 2},
		{"no turn left", Config{MaxTurns: 1}, []llm.Response{final("done")}, 0},
		{"no budget left", Config{TokenBudget: 1000}, []llm.Response{withUsage(final("done"), llm.Usage{Input: 5000})}, 0},
		{"cut off", Config{}, []llm.Response{cut}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := &hostCheck{}
			cfg := tc.cfg
			cfg.Client, cfg.Registry = &fakeClient{responses: tc.responses}, tools.NewRegistry()
			cfg.FinishChecks = []FinishCheck{h.check(FinishOrderTasks)}
			events := drain(newWithEvidence(cfg).Run(context.Background(), "go"))
			if len(h.asked) != tc.asked {
				t.Errorf("asked %d times, want %d", len(h.asked), tc.asked)
			}
			if want := min(tc.asked, 1); len(steerTexts(events)) != want {
				t.Errorf("notices = %q, want %d", steerTexts(events), want)
			}
		})
	}
}

// A host's check hears each run begin and each tool call the run carries out,
// with the tool's own result, and is asked about the answer.
func TestAHostsCheckHearsEachRunAndItsToolResults(t *testing.T) {
	h := &hostCheck{}
	probe := &fakeTool{name: "probe", run: func(context.Context, json.RawMessage) (tools.Result, error) {
		return tools.Result{Text: "seen"}, nil
	}}
	c := &fakeClient{responses: []llm.Response{toolUseResp("p1", "probe", `{}`), final("first"), final("first again")}}
	a := newWithEvidence(Config{Client: c, Registry: tools.NewRegistry(probe), FinishChecks: []FinishCheck{h.check(FinishOrderTasks)}})
	drain(a.Run(context.Background(), "go"))
	c.responses = append(c.responses, final("second"), final("second again"))
	drain(a.Run(context.Background(), "again"))
	if h.runs != 2 {
		t.Errorf("runs begun = %d, want 2", h.runs)
	}
	if strings.Join(h.results, "; ") != "probe: seen" {
		t.Errorf("tool results = %q", h.results)
	}
	if strings.Join(h.asked, ", ") != "first, first again, second, second again" {
		t.Errorf("asked about %q", h.asked)
	}
}

// The loop knows nothing of documents: without the host's check, a document a
// run changed and did not save is not mentioned at its finish.
func TestTheDocumentReminderIsTheHostsToRegister(t *testing.T) {
	c := &fakeClient{responses: []llm.Response{officeFinishTurn("change_001", "command", "word.replace"), answerTurn("修改完成")}}
	a := newWithEvidence(Config{Client: c, Registry: tools.NewRegistry(&tools.Office{Link: &officeFinishLink{}})})
	if steers := steerTexts(drain(a.Run(context.Background(), "修改项目状态"))); len(steers) != 0 {
		t.Errorf("reminders without the host's check: %q", steers)
	}
	if slices.Contains(a.FinishCheckNames(), "document") {
		t.Errorf("checks = %q", a.FinishCheckNames())
	}
}

// The host hears of a batch of tool calls before any of them runs, with their
// ids, on the run's goroutine.
func TestToolsStartingComesBeforeAnyToolRuns(t *testing.T) {
	var events []string
	probe := &fakeTool{name: "probe", run: func(context.Context, json.RawMessage) (tools.Result, error) {
		events = append(events, "ran")
		return tools.Result{Text: "ok"}, nil
	}}
	batch := llm.Response{Message: llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{
		{Type: llm.BlockToolUse, ID: "a", Name: "probe", Input: json.RawMessage(`{}`)},
		{Type: llm.BlockToolUse, ID: "b", Name: "probe", Input: json.RawMessage(`{}`)},
	}}, StopReason: llm.StopToolUse}
	c := &fakeClient{responses: []llm.Response{batch, final("done")}}
	a := newWithEvidence(Config{Client: c, Registry: tools.NewRegistry(probe), ToolExecution: tools.Sequential,
		ToolsStarting: func(ids []string) { events = append(events, "starting "+strings.Join(ids, ",")) }})
	drain(a.Run(context.Background(), "go"))
	if got := strings.Join(events, "; "); got != "starting a,b; ran; ran" {
		t.Errorf("events = %q", got)
	}
}
