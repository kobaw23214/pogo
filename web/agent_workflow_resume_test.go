package web

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	af "github.com/yosukeno/pogo/agentworkflow"
	"github.com/yosukeno/pogo/config"
	"github.com/yosukeno/pogo/identity"
	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/session"
	"github.com/yosukeno/pogo/taskqueue"
)

// awResumeTestModel answers every workflow step at once, except the steps it
// holds: those wait until their run is stopped, the way a step that outlives
// the workflow's time limit does. A step it is told to write a file for
// writes it first. It counts each step's attempts: the first turn after the
// step's prompt.
type awResumeTestModel struct {
	mu    sync.Mutex
	calls map[string]int
	hold  map[string]bool
	write map[string]string
}

type awResumeTestClient struct{ m *awResumeTestModel }

func (c awResumeTestClient) Model() string { return "k3" }

func (c awResumeTestClient) Stream(ctx context.Context, _ string, history []llm.Message, _ []llm.ToolSchema, _ func(llm.Delta)) (llm.Response, error) {
	step, results := "", 0 // results: tool results since the step's prompt
	for _, m := range history {
		for _, b := range m.Content {
			if match := awGraphTestStep.FindStringSubmatch(b.Text); len(match) == 2 {
				step, results = match[1], 0
			}
			if b.Type == llm.BlockToolResult {
				results++
			}
		}
	}
	c.m.mu.Lock()
	if results == 0 {
		c.m.calls[step]++
	}
	hold, file, attempt := c.m.hold[step], c.m.write[step], c.m.calls[step]
	c.m.mu.Unlock()
	if hold {
		<-ctx.Done()
		return llm.Response{StopReason: llm.StopAborted}, nil
	}
	if file != "" && results == 0 {
		r := toolTurn("write", fmt.Sprintf(`{"path":%q,"content":"%s attempt %d"}`, file, step, attempt))
		r.Message.Content[0].ID = fmt.Sprintf("resume_write_%s_%d", step, attempt)
		return r, nil
	}
	return textTurn("RESUME-OUTPUT-" + step), nil
}

func (m *awResumeTestModel) set(step string, hold bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.hold[step] = hold
}

func (m *awResumeTestModel) writes(step, file string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.write[step] = file
}

func (m *awResumeTestModel) count(step string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.calls[step]
}

func awResumeHarness(t *testing.T, held ...string) (*muHarness, *awResumeTestModel) {
	t.Helper()
	model := &awResumeTestModel{calls: map[string]int{}, hold: map[string]bool{}, write: map[string]string{}}
	for _, step := range held {
		model.hold[step] = true
	}
	h := newMultiuserHarness(t, nil, func(cfg *Config) {
		cfg.NewClient = func(config.Resolved, func(llm.RetryInfo)) llm.Client { return awResumeTestClient{model} }
	})
	h.mgr.setWorkflowLimitForTest(3 * time.Second)
	return h, model
}

func awResume(t *testing.T, h *muHarness, a studioAgent, d af.Definition, rid, key string, want int) af.Run {
	t.Helper()
	out := awTestCall(t, h, aliceToken, a.ID, "run", map[string]any{"action": "resume", "request_id": key, "workflow_id": d.ID, "run_id": rid}, want)
	if want != http.StatusOK {
		return af.Run{}
	}
	return awTestValue[af.Run](t, out, "run")
}

func awResumeTrial(t *testing.T, h *muHarness, a studioAgent, d af.Definition, inputs map[string]string) af.Run {
	t.Helper()
	source := h.studioConversationAs(aliceToken, a.ID)
	body := map[string]any{"action": "trial", "request_id": "trial", "workflow_id": d.ID, "source_session_id": source, "expected_revision": d.Revision, "expected_hash": d.DefinitionHash}
	if inputs != nil {
		body["inputs"] = inputs
	}
	return awTestValue[af.Run](t, awTestCall(t, h, aliceToken, a.ID, "run", body, http.StatusOK), "run")
}

// awWaitEnded waits for the run to end again after the record reached after.
func awWaitEnded(t *testing.T, h *muHarness, a studioAgent, d af.Definition, id string, after int64) af.Run {
	t.Helper()
	deadline := time.Now().Add(25 * time.Second)
	var run af.Run
	for time.Now().Before(deadline) {
		run = awTestValue[af.Run](t, awTestCall(t, h, aliceToken, a.ID, "read", map[string]string{"action": "run", "workflow_id": d.ID, "run_id": id}, 200), "run")
		if awGraphTerminal(run.Status) && run.Revision > after {
			return run
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("the run did not end: %+v", run)
	return run
}

func awConversations(t *testing.T, h *muHarness) int {
	t.Helper()
	list, err := session.List(h.mgr.cfg.SessionDir)
	if err != nil {
		t.Fatal(err)
	}
	return len(list)
}

// A sequence that timed out in its second step goes on from that step: the
// first step is not executed again and keeps its result, the second goes on in
// the conversation it stopped in, and the run finishes as the same run. Each
// execution reads the time limit as it starts: the setting changed after the
// first stop is the one the next execution stops at.
func TestAgentWorkflowResumeSequenceFromTheTimedOutStep(t *testing.T) {
	h, model := awResumeHarness(t, "b")
	a := awTestAgent(t, h, "接着运行验收")
	d := awCreateCodeDefinition(t, h, a, af.Definition{Name: "三步顺序", Steps: []af.Step{
		{ID: "a", Kind: "agent", Task: "Do step A"},
		{ID: "b", Kind: "agent", Task: "Do step B"},
		{ID: "c", Kind: "agent", Task: "Do step C"},
	}}, "create")
	start := awResumeTrial(t, h, a, d, nil)
	failed := awGraphWaitTerminal(t, h, a, d, start.ID, af.Failed)
	if failed.Error != "工作流执行超时，已达到 3 秒有效执行时间上限" || failed.CurrentStep != 1 || failed.Steps[0].Status != af.Completed || failed.Steps[1].Status != af.Failed || failed.Steps[2].Status != af.Queued {
		t.Fatalf("the run did not stop at its second step on the time limit: %+v", failed)
	}
	if failed.ResumeFrom != "b" {
		t.Fatalf("the view offers to go on from %q, want b", failed.ResumeFrom)
	}
	// The model's tool reads the same run without it: going on is the
	// person's, in the panel, and the tool has no such action.
	tool := h.mgr.agentWorkflowToolBackend(h.session(h.studioConversationAs(aliceToken, a.ID)))
	for _, read := range []map[string]any{{"action": "run", "workflow_id": d.ID, "run_id": start.ID}, {"action": "runs", "workflow_id": d.ID}} {
		raw, err := tool.AgentWorkflowCall(context.Background(), "read", json.RawMessage(studioBody(read)))
		if err != nil || !strings.Contains(string(raw), start.ID) || strings.Contains(string(raw), "resume_from") {
			t.Fatalf("the model's %v read: %s, %v", read["action"], raw, err)
		}
	}

	h.mgr.setWorkflowLimitForTest(4 * time.Second)
	resumed := awResume(t, h, a, d, start.ID, "resume-1", http.StatusOK)
	if resumed.ID != start.ID || resumed.Status != af.Queued || resumed.Error != "" || resumed.ResumeFrom != "" {
		t.Fatalf("resume answered %+v", resumed)
	}
	again := awWaitEnded(t, h, a, d, start.ID, resumed.Revision)
	if again.Status != af.Failed || again.Error != "工作流执行超时，已达到 4 秒有效执行时间上限" {
		t.Fatalf("the resumed execution did not run under the limit set before it started: %s %q", again.Status, again.Error)
	}

	model.set("b", false)
	awResume(t, h, a, d, start.ID, "resume-2", http.StatusOK)
	done := awGraphWaitTerminal(t, h, a, d, start.ID, af.Completed)
	if got := [3]int{model.count("a"), model.count("b"), model.count("c")}; got != [3]int{1, 3, 1} {
		t.Fatalf("model calls per step a, b, c = %v, want 1, 3, 1", got)
	}
	if done.Steps[0].Summary != failed.Steps[0].Summary || done.Steps[0].FinishedAt != failed.Steps[0].FinishedAt {
		t.Fatalf("the completed step was replaced: %+v then %+v", failed.Steps[0], done.Steps[0])
	}
	if done.ExecutionSessionID != failed.ExecutionSessionID || done.Steps[1].SessionID != failed.Steps[1].SessionID || done.Steps[1].Summary != "RESUME-OUTPUT-b" || done.Steps[1].Resumed != 2 {
		t.Fatalf("the stopped step did not go on in its conversation: %+v then %+v", failed.Steps[1], done.Steps[1])
	}
	owner := identity.LocalScope("alice")
	segments, err := taskRunsDB(t, h.mgr).AWExecutions(sessionResultOwnerKey(&owner), a.ID, d.ID, start.ID)
	if err != nil || len(segments) != 3 || segments[0].EndReason != "timeout" || segments[1].EndReason != "timeout" || segments[1].Trigger != "resume" || segments[2].Trigger != "resume" {
		t.Fatalf("executions of the run: %+v, %v", segments, err)
	}
	// A finished run has nothing to go on with.
	awResume(t, h, a, d, start.ID, "resume-3", http.StatusConflict)
}

// A sequence's step that was to write an output file and did not fails the
// run as failed, not completed: going on comes back to it, in the conversation
// it stopped in, rather than past it, and the run completes only once the
// file is there.
func TestAgentWorkflowResumeSequenceStepWithoutItsOutputFile(t *testing.T) {
	h, model := awResumeHarness(t)
	a := awTestAgent(t, h, "缺产物接着跑", "write")
	d := awCreateCodeDefinition(t, h, a, af.Definition{Name: "缺产物顺序", Steps: []af.Step{
		{ID: "a", Kind: "agent", Task: "Do step A", OutputFile: "a.md"},
		{ID: "b", Kind: "agent", Task: "Do step B"},
	}}, "create")
	start := awResumeTrial(t, h, a, d, nil)
	failed := awGraphWaitTerminal(t, h, a, d, start.ID, af.Failed)
	const missing = "步骤要求的报告产物未生成或不可读"
	if st := failed.Steps[0]; failed.Error != missing || failed.CurrentStep != 0 || st.Status != af.Failed || st.Summary != missing || st.Artifact != "" || st.SessionID == "" || failed.ResumeFrom != "a" {
		t.Fatalf("a step without its file: run %q at %d, going on from %q, step %+v", failed.Error, failed.CurrentStep, failed.ResumeFrom, st)
	}
	before := awConversations(t, h)

	// Still no file: the run stops at the same step again.
	resumed := awResume(t, h, a, d, start.ID, "resume-1", http.StatusOK)
	again := awWaitEnded(t, h, a, d, start.ID, resumed.Revision)
	if st := again.Steps[0]; again.Status != af.Failed || again.Error != missing || st.Status != af.Failed || st.Artifact != "" || again.ResumeFrom != "a" || model.count("b") != 0 {
		t.Fatalf("going on without the file: %s %q, going on from %q, step %+v, b called %d times", again.Status, again.Error, again.ResumeFrom, st, model.count("b"))
	}

	model.writes("a", "a.md")
	awResume(t, h, a, d, start.ID, "resume-2", http.StatusOK)
	done := awGraphWaitTerminal(t, h, a, d, start.ID, af.Completed)
	if got := [2]int{model.count("a"), model.count("b")}; got != [2]int{3, 1} {
		t.Fatalf("attempts per step a, b = %v, want 3, 1", got)
	}
	if st := done.Steps[0]; st.Status != af.Completed || st.Artifact != "a.md" || st.Resumed != 2 || st.SessionID != failed.Steps[0].SessionID || done.ExecutionSessionID != failed.ExecutionSessionID {
		t.Fatalf("step a did not go on in its conversation to its file: %+v then %+v", failed.Steps[0], st)
	}
	if opened := awConversations(t, h) - before; opened != 0 {
		t.Fatalf("going on opened %d conversations", opened)
	}
	if text := awTestValue[string](t, awTestCall(t, h, aliceToken, a.ID, "read", map[string]any{"action": "artifact", "workflow_id": d.ID, "run_id": start.ID, "step_id": "a"}, http.StatusOK), "text"); text != "a attempt 3" {
		t.Fatalf("step a's artifact reads %q", text)
	}
}

// awResumeRefusedGone asks to go on with a run that cannot go on in the
// conversation it stopped in: refused, saying it can only run again from the
// start, with nothing queued and the run as it was.
func awResumeRefusedGone(t *testing.T, h *muHarness, a studioAgent, d af.Definition, run af.Run) {
	t.Helper()
	owner := identity.LocalScope("alice")
	executions := func() int {
		segments, err := taskRunsDB(t, h.mgr).AWExecutions(sessionResultOwnerKey(&owner), a.ID, d.ID, run.ID)
		if err != nil {
			t.Fatal(err)
		}
		return len(segments)
	}
	before := executions()
	out := awTestCall(t, h, aliceToken, a.ID, "run", map[string]any{"action": "resume", "request_id": "resume-gone", "workflow_id": d.ID, "run_id": run.ID}, http.StatusConflict)
	if said := awTestValue[string](t, out, "error"); !strings.Contains(said, "原来的会话已经不可用，只能从头重新运行") {
		t.Fatalf("going on was refused saying %q", said)
	}
	still := awTestValue[af.Run](t, awTestCall(t, h, aliceToken, a.ID, "read", map[string]string{"action": "run", "workflow_id": d.ID, "run_id": run.ID}, http.StatusOK), "run")
	if queued := executions() - before; queued != 0 || still.Revision != run.Revision || still.ResumeFrom != "" {
		t.Fatalf("the refused resume queued %d executions, or changed the run: %+v", queued, still)
	}
}

func awTwoNodeGraph(t *testing.T, h *muHarness, a studioAgent) af.Definition {
	t.Helper()
	return awCreateCodeDefinition(t, h, a, af.Definition{Name: "两节点图", Steps: []af.Step{
		{ID: "a", Kind: "agent", Task: "Do step A"},
		{ID: "b", Kind: "agent", Task: "Do step B"},
	}, Graph: &af.Graph{Version: 1, Edges: []af.Edge{{Source: af.GraphInput, Target: "a"}, {Source: "a", Target: "b"}, {Source: "b", Target: af.GraphOutput}}}}, "create")
}

// A graph goes on from the node that timed out. The branch its condition left
// out stays skipped, the nodes the stop skipped run, and the node that stopped
// goes on in the conversation it stopped in — kept, while it waits, where an
// older version would not see it (the node itself names none).
func TestAgentWorkflowResumeGraphFromTheTimedOutNode(t *testing.T) {
	h, model := awResumeHarness(t, "b")
	a := awTestAgent(t, h, "接着运行并行验收")
	d := awCreateCodeDefinition(t, h, a, af.Definition{Name: "分支接着运行", Inputs: []af.Input{{Key: "mode", Required: true}}, Steps: []af.Step{
		{ID: "choose", Kind: "condition", Condition: &af.Condition{Source: "inputs.mode", Operator: "equals", Value: "go"}},
		{ID: "a", Kind: "agent", Task: "Do step A"},
		{ID: "b", Kind: "agent", Task: "Do step B"},
		{ID: "z", Kind: "agent", Task: "Do step Z"},
		{ID: "merge", Kind: "join"},
		{ID: "end", Kind: "agent", Task: "Finish"},
	}, Graph: &af.Graph{Version: 1, Edges: []af.Edge{
		{Source: af.GraphInput, Target: "choose"}, {Source: "choose", Target: "a", Branch: "true"}, {Source: "choose", Target: "z", Branch: "false"},
		{Source: "a", Target: "b"}, {Source: "b", Target: "merge"}, {Source: "z", Target: "merge"}, {Source: "merge", Target: "end"}, {Source: "end", Target: af.GraphOutput},
	}}}, "create")
	start := awResumeTrial(t, h, a, d, map[string]string{"mode": "go"})
	failed := awGraphWaitTerminal(t, h, a, d, start.ID, af.Failed)
	status := func(r af.Run) map[string]string {
		out := map[string]string{}
		for _, st := range r.Steps {
			out[st.StepID] = st.Status
		}
		return out
	}
	if got := status(failed); !strings.Contains(failed.Error, "超时") || got["a"] != af.Completed || got["b"] != af.Failed || got["z"] != af.Skipped || got["end"] != af.Skipped || failed.ResumeFrom != "b" {
		t.Fatalf("the graph did not stop at b on the time limit: %v, %s, from %q", got, failed.Error, failed.ResumeFrom)
	}
	stoppedIn := failed.Steps[awGraphIndex(failed, "b")].SessionID

	model.set("b", false)
	resumed := awResume(t, h, a, d, start.ID, "resume-1", http.StatusOK)
	if waiting := resumed.Steps[awGraphIndex(resumed, "b")]; resumed.ID != start.ID || waiting.Status != af.Queued || waiting.SessionID != "" || waiting.ResumeSessionID != stoppedIn {
		t.Fatalf("b waits to go on as %+v", waiting)
	}
	done := awGraphWaitTerminal(t, h, a, d, start.ID, af.Completed)
	if got := status(done); got["choose"] != af.Completed || got["a"] != af.Completed || got["b"] != af.Completed || got["z"] != af.Skipped || got["merge"] != af.Completed || got["end"] != af.Completed {
		t.Fatalf("graph after resume: %v", got)
	}
	if got := [4]int{model.count("a"), model.count("b"), model.count("z"), model.count("end")}; got != [4]int{1, 2, 0, 1} {
		t.Fatalf("model calls per node a, b, z, end = %v, want 1, 2, 0, 1", got)
	}
	if b := done.Steps[awGraphIndex(done, "b")]; b.SessionID == "" || b.SessionID != stoppedIn || b.ResumeSessionID != "" || b.Summary != "RESUME-OUTPUT-b" {
		t.Fatalf("b did not go on in the conversation it stopped in: %s then %+v", stoppedIn, b)
	}
}

// A sequence with a code step gives each Agent step a conversation of its
// own. The one that stopped goes on in its own conversation, the code step
// that completed is not executed again, and the step after gets a new one.
func TestAgentWorkflowResumeNodeScopedSequence(t *testing.T) {
	awRequireCodeRuntimes(t)
	h, model := awResumeHarness(t, "b")
	a := awTestAgent(t, h, "接着运行节点会话验收")
	d := awCreateCodeDefinition(t, h, a, af.Definition{Name: "代码加两步", Steps: []af.Step{
		awCodeStep("prep", "javascript", "function main(inputs) { return { ok: true }; }", map[string]af.CodeBinding{}, map[string]af.ValueSchema{"ok": {Type: "boolean"}}),
		{ID: "b", Kind: "agent", Task: "Do step B"},
		{ID: "c", Kind: "agent", Task: "Do step C"},
	}}, "create")
	start := awResumeTrial(t, h, a, d, nil)
	failed := awGraphWaitTerminal(t, h, a, d, start.ID, af.Failed)
	if failed.Steps[0].Status != af.Completed || failed.Steps[1].Status != af.Failed || failed.Steps[1].SessionID == "" {
		t.Fatalf("the run did not stop at b: %+v", failed.Steps)
	}
	model.set("b", false)
	awResume(t, h, a, d, start.ID, "resume-1", http.StatusOK)
	done := awGraphWaitTerminal(t, h, a, d, start.ID, af.Completed)
	if model.count("b") != 2 || model.count("c") != 1 {
		t.Fatalf("model calls b, c = %d, %d, want 2, 1", model.count("b"), model.count("c"))
	}
	if done.Steps[0].FinishedAt != failed.Steps[0].FinishedAt || string(done.Steps[0].Output) != string(failed.Steps[0].Output) {
		t.Fatalf("the completed code step ran again: %+v then %+v", failed.Steps[0], done.Steps[0])
	}
	if done.Steps[1].SessionID != failed.Steps[1].SessionID || done.Steps[2].SessionID == "" || done.Steps[2].SessionID == done.Steps[1].SessionID {
		t.Fatalf("node conversations after resume: b %s then %s, c %s", failed.Steps[1].SessionID, done.Steps[1].SessionID, done.Steps[2].SessionID)
	}
}

// A graph node whose conversation is gone cannot go on there. It fails at
// once, asking for a run from the first node, and opens no conversation of its
// own: the record would refuse it, and a dispatcher that kept trying would
// open one after another until the time limit. From then on the run is
// offered only a run from the first node: going on would fail the same way.
func TestAgentWorkflowResumeGraphNodeConversationGone(t *testing.T) {
	h, model := awResumeHarness(t, "b")
	a := awTestAgent(t, h, "会话没了接着跑")
	d := awTwoNodeGraph(t, h, a)
	start := awResumeTrial(t, h, a, d, nil)
	failed := awGraphWaitTerminal(t, h, a, d, start.ID, af.Failed)
	stoppedIn := failed.Steps[awGraphIndex(failed, "b")].SessionID
	if err := h.mgr.Delete(stoppedIn); err != nil {
		t.Fatal(err)
	}
	before := awConversations(t, h)
	model.set("b", false)
	began := time.Now()
	resumed := awResume(t, h, a, d, start.ID, "resume-1", http.StatusOK)
	final := awWaitEnded(t, h, a, d, start.ID, resumed.Revision)
	b := final.Steps[awGraphIndex(final, "b")]
	if final.Status != af.Failed || final.Error != errAWResumeSessionGone.Error() || b.Status != af.Failed || b.Summary != errAWResumeSessionGone.Error() {
		t.Fatalf("the node did not fail on its missing conversation: %s %q, b %+v", final.Status, final.Error, b)
	}
	if opened := awConversations(t, h) - before; opened != 0 || model.count("b") != 1 || time.Since(began) > 2*time.Second {
		t.Fatalf("resume opened %d conversations, called the model %d times, took %s", opened, model.count("b"), time.Since(began))
	}
	if final.ResumeFrom != "" || !b.SessionGone || b.ResumeSessionID != stoppedIn {
		t.Fatalf("after its conversation was gone the view goes on from %q, b %+v", final.ResumeFrom, b)
	}
	awResumeRefusedGone(t, h, a, d, final)
}

// A sequence whose conversation is gone when it goes on stops at once, and
// from then on, as a graph node does, is offered only a run from the start.
func TestAgentWorkflowResumeSequenceConversationGone(t *testing.T) {
	h, model := awResumeHarness(t, "b")
	a := awTestAgent(t, h, "顺序会话没了接着跑")
	d := awCreateCodeDefinition(t, h, a, af.Definition{Name: "两步顺序", Steps: []af.Step{
		{ID: "a", Kind: "agent", Task: "Do step A"},
		{ID: "b", Kind: "agent", Task: "Do step B"},
	}}, "create")
	start := awResumeTrial(t, h, a, d, nil)
	failed := awGraphWaitTerminal(t, h, a, d, start.ID, af.Failed)
	if failed.ResumeFrom != "b" || failed.ExecutionSessionID == "" {
		t.Fatalf("the run did not stop at b: going on from %q, conversation %q", failed.ResumeFrom, failed.ExecutionSessionID)
	}
	if err := h.mgr.Delete(failed.ExecutionSessionID); err != nil {
		t.Fatal(err)
	}
	model.set("b", false)
	resumed := awResume(t, h, a, d, start.ID, "resume-1", http.StatusOK)
	final := awWaitEnded(t, h, a, d, start.ID, resumed.Revision)
	const message = "原执行会话不可用，未重新执行已完成步骤"
	if b := final.Steps[1]; final.Status != af.Interrupted || final.Error != message || !b.SessionGone || final.ResumeFrom != "" || model.count("b") != 1 {
		t.Fatalf("going on without the conversation: %s %q, going on from %q, b %+v, b called %d times", final.Status, final.Error, final.ResumeFrom, b, model.count("b"))
	}
	awResumeRefusedGone(t, h, a, d, final)
}

// What a rollback does to a graph run resumed and still queued: the host
// stops, the resumed execution waits in the ledger, and the version that takes
// it does not know the fields the resume kept — its first save of the record
// drops them. The node it meets is an ordinary queued node with no
// conversation, so it opens one and finishes the run, as that version does
// for any node. (Before, the node kept the conversation it stopped in, and
// such a version opened a new one every pass that the record refused.)
func TestAgentWorkflowResumeGraphUnderAnOlderVersion(t *testing.T) {
	h, model := awResumeHarness(t, "b")
	a := awTestAgent(t, h, "退回后接着跑")
	d := awTwoNodeGraph(t, h, a)
	start := awResumeTrial(t, h, a, d, nil)
	failed := awGraphWaitTerminal(t, h, a, d, start.ID, af.Failed)
	stoppedIn := failed.Steps[awGraphIndex(failed, "b")].SessionID

	cfg := h.mgr.cfg
	h.srv.Close()
	h.psrv.Close()
	h.mgr.Close()
	path := filepath.Join(cfg.SessionDir, "task-runs", "runs.db")
	store, err := taskqueue.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	owner := identity.LocalScope("alice")
	if _, _, _, err = store.AWResume(sessionResultOwnerKey(&owner), a.ID, d.ID, start.ID, "resume-1"); err != nil {
		t.Fatal(err)
	}
	if err = store.Close(); err != nil {
		t.Fatal(err)
	}
	awForgetResumeFields(t, path, start.ID)
	before := awConversations(t, h)
	model.set("b", false)
	limit := 3 * time.Second
	awTestRestart(t, h)
	h.mgr.setWorkflowLimitForTest(limit)
	done := awGraphWaitTerminal(t, h, a, d, start.ID, af.Completed)
	b := done.Steps[awGraphIndex(done, "b")]
	if b.SessionID == "" || b.SessionID == stoppedIn || model.count("a") != 1 || model.count("b") != 2 {
		t.Fatalf("the older version's way: b in %q (stopped in %q), model calls a %d, b %d", b.SessionID, stoppedIn, model.count("a"), model.count("b"))
	}
	if opened := awConversations(t, h) - before; opened > 1 {
		t.Fatalf("finishing the run opened %d conversations", opened)
	}
}

// awForgetResumeFields rewrites a run's record as a version that does not know
// a resume's fields saves it: without them.
func awForgetResumeFields(t *testing.T, path, rid string) {
	t.Helper()
	db, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: filepath.ToSlash(path)}).String()+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var raw []byte
	if err = db.QueryRow(`SELECT record FROM agent_workflow_runs WHERE id=?`, rid).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	decoder := json.NewDecoder(strings.NewReader(string(raw)))
	decoder.UseNumber()
	var record map[string]any
	if err = decoder.Decode(&record); err != nil {
		t.Fatal(err)
	}
	steps, _ := record["steps"].([]any)
	known := 0
	for _, step := range steps {
		fields := step.(map[string]any)
		for _, name := range []string{"resumed", "resume_session_id", "earlier_session_ids"} {
			if _, ok := fields[name]; ok {
				known++
				delete(fields, name)
			}
		}
	}
	if known == 0 {
		t.Fatal("the resumed record names none of the fields an older version would drop")
	}
	out, err := json.Marshal(record)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(`UPDATE agent_workflow_runs SET record=? WHERE id=?`, out, rid); err != nil {
		t.Fatal(err)
	}
}

// awIterationModel writes item.md for each item of an iteration, and holds the
// items it is told to until their run stops. calls counts each item's first
// turns, one per attempt.
type awIterationModel struct {
	mu    sync.Mutex
	hold  map[int]bool
	calls map[int]int
}

type awIterationClient struct{ m *awIterationModel }

func (awIterationClient) Model() string { return "k3" }

var awIterationItem = regexp.MustCompile(`本次集合的第 ([0-9]+) 项`)

func (c awIterationClient) Stream(ctx context.Context, _ string, history []llm.Message, _ []llm.ToolSchema, _ func(llm.Delta)) (llm.Response, error) {
	all, results := "", 0
	for _, m := range history {
		for _, b := range m.Content {
			all += b.Text + "\n"
			if b.Type == llm.BlockToolResult {
				results++
			}
		}
	}
	item := 0
	if match := awIterationItem.FindStringSubmatch(all); len(match) == 2 {
		_, _ = fmt.Sscanf(match[1], "%d", &item)
	}
	c.m.mu.Lock()
	hold := c.m.hold[item]
	if results == 0 {
		c.m.calls[item]++
	}
	attempt := c.m.calls[item]
	c.m.mu.Unlock()
	if hold {
		<-ctx.Done()
		return llm.Response{StopReason: llm.StopAborted}, nil
	}
	if results == 0 {
		r := toolTurn("write", fmt.Sprintf(`{"path":"item.md","content":"item-%d attempt-%d"}`, item, attempt))
		r.Message.Content[0].ID = fmt.Sprintf("resume_item_%d_%d", item, attempt)
		return r, nil
	}
	return textTurn(fmt.Sprintf("item %d done", item)), nil
}

// An iteration whose Agent body writes an output file stops at its time limit
// after its first item completed. Going on starts the iteration again from
// its first item, in snapshots and folders of its own, so it finishes; the
// first attempt's snapshot and item conversations stay the run's — they open,
// and deleting the workflow deletes them.
func TestAgentWorkflowResumeIterationWithItemArtifacts(t *testing.T) {
	model := &awIterationModel{hold: map[int]bool{2: true}, calls: map[int]int{}}
	h := newMultiuserHarness(t, nil, func(cfg *Config) {
		cfg.NewClient = func(config.Resolved, func(llm.RetryInfo)) llm.Client { return awIterationClient{model} }
	})
	h.mgr.setWorkflowLimitForTest(3 * time.Second)
	a := awTestAgent(t, h, "迭代产物接着跑", "write")
	body := af.Step{Kind: "agent", Title: "逐项", Task: "处理当前资料 {{ iteration.item }}", OutputFile: "item.md"}
	d := awCreateCodeDefinition(t, h, a, af.Definition{Name: "逐项产物", Steps: []af.Step{{ID: "each", Kind: "iteration", Iteration: &af.IterationSpec{Items: af.CodeBinding{Type: "array", Value: json.RawMessage(`["alpha","beta"]`)}, Body: &body, Concurrency: 1, MaxItems: 2}}}}, "create")
	start := awResumeTrial(t, h, a, d, nil)
	failed := awGraphWaitTerminal(t, h, a, d, start.ID, af.Failed)
	first := failed.Steps[0].Repeat
	if first == nil || len(first.Items) != 2 || first.Items[0].Status != af.Completed || first.Items[0].Artifact != "item.md" || first.Items[1].SessionID == "" {
		t.Fatalf("the iteration did not stop after its first item: %+v", failed.Steps[0])
	}
	earlier := []string{first.Items[0].SessionID, first.Items[1].SessionID}

	model.mu.Lock()
	model.hold[2] = false
	model.mu.Unlock()
	resumed := awResume(t, h, a, d, start.ID, "resume-1", http.StatusOK)
	done := awWaitEnded(t, h, a, d, start.ID, resumed.Revision)
	if done.Status != af.Completed {
		t.Fatalf("the resumed iteration did not finish: %s %q %+v", done.Status, done.Error, done.Steps[0].Repeat)
	}
	each := done.Steps[0]
	if each.Resumed != 1 || !slices.Equal(each.EarlierSessionIDs, earlier) || len(each.Repeat.Items) != 2 {
		t.Fatalf("iteration after resume: %+v", each)
	}
	for i, item := range each.Repeat.Items {
		if item.Status != af.Completed || slices.Contains(earlier, item.SessionID) {
			t.Fatalf("item %d after resume: %+v", i, item)
		}
		text := awTestValue[string](t, awTestCall(t, h, aliceToken, a.ID, "read", map[string]any{"action": "artifact", "workflow_id": d.ID, "run_id": start.ID, "step_id": "each", "item_index": i}, 200), "text")
		if text != fmt.Sprintf("item-%d attempt-2", i+1) {
			t.Fatalf("item %d artifact reads %q", i, text)
		}
		if conversation := h.session(item.SessionID); !strings.HasSuffix(conversation.cwd, filepath.Join("items", fmt.Sprintf("%d-resumed-1", i))) {
			t.Fatalf("item %d of the second attempt works in %s", i, conversation.cwd)
		}
	}
	if kept, err := h.mgr.awReadArtifact(start.ID, awRepeatArtifactID("each", 0, 0)); err != nil || string(kept) != "item-1 attempt-1" {
		t.Fatalf("the first attempt's snapshot: %q, %v", kept, err)
	}
	model.mu.Lock()
	turns := [2]int{model.calls[1], model.calls[2]}
	model.mu.Unlock()
	if got := turns; got != [2]int{2, 2} {
		t.Fatalf("first turns per item = %v, want 2, 2", got)
	}
	for _, id := range earlier {
		if !h.mgr.agentWorkflowSessionOwned(id, h.mgr.agentWorkflowMarker(id)) {
			t.Fatalf("the earlier item conversation %s is no longer the run's", id)
		}
		resp := h.doAs(aliceToken, http.MethodGet, "/api/sessions/"+id, "")
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("opening the earlier item conversation %s: %d", id, resp.StatusCode)
		}
	}
	awTestCall(t, h, aliceToken, a.ID, "edit", map[string]any{"action": "purge", "workflow_id": d.ID, "expected_revision": d.Revision, "request_id": "purge"}, http.StatusOK)
	for _, id := range append(earlier, each.Repeat.Items[0].SessionID, each.Repeat.Items[1].SessionID) {
		if _, err := os.Stat(h.mgr.transcriptPath(id)); !os.IsNotExist(err) {
			t.Fatalf("deleting the workflow left the conversation %s: %v", id, err)
		}
	}
}
