package taskqueue

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	af "github.com/yosukeno/pogo/agentworkflow"
)

// awStoppedFixtureRun admits the fixture's run, takes it through its
// confirmation, and stops it at its last step on the time limit, with the
// execution finished. It returns the run as stopped.
func awStoppedFixtureRun(t *testing.T, s *Store, d af.Definition, id string) af.Run {
	t.Helper()
	r, q, _, e := s.AWAdmit(awRunFixture(d, id), "admit-"+id)
	if e != nil {
		t.Fatal(e)
	}
	r, q = awWaiting(t, s, r, q)
	if _, e = s.Finish(q.ID, q.Revision, Outcome{Status: Completed, EndReason: "waiting_confirmation"}); e != nil {
		t.Fatal(e)
	}
	r, q, _, e = s.AWConfirm(d.OwnerID, d.AgentID, d.ID, r.ID, "confirm-"+id, "按这个写", "review")
	if e != nil {
		t.Fatal(e)
	}
	if q, e = s.Claim(q.ID, 2); e != nil {
		t.Fatal(e)
	}
	r.Status = af.Running
	r.Steps[2].Status, r.Steps[2].StartedAt, r.Steps[2].SessionID, r.Steps[2].ActiveRunID = af.Running, now(), r.ExecutionSessionID, "run-1"
	if r, e = s.AWUpdate(r, r.Revision, q.ID, q.Revision); e != nil {
		t.Fatal(e)
	}
	const timeout = "工作流执行超时，已达到 2 小时有效执行时间上限"
	r.Status, r.Error = af.Failed, timeout
	r.Steps[2].Status, r.Steps[2].Summary, r.Steps[2].FinishedAt = af.Failed, timeout, now()
	if r, e = s.AWUpdate(r, r.Revision, q.ID, q.Revision); e != nil {
		t.Fatal(e)
	}
	if _, e = s.Finish(q.ID, q.Revision, Outcome{Status: Failed, Error: timeout, EndReason: "timeout"}); e != nil {
		t.Fatal(e)
	}
	return r
}

// A run that timed out goes on in the same run from the step that stopped:
// the steps before it keep their results, that step goes back to queued in
// the conversation it stopped in, and a new execution of the run is queued.
// Not while the stopped execution is still running, not twice for one
// request, and not for a run that has not stopped.
func TestAgentWorkflowResumeGoesOnFromTheStoppedStep(t *testing.T) {
	s, _ := testStore(t)
	d := awFixture(t, s, "alice", "research")
	r, q, _, e := s.AWAdmit(awRunFixture(d, "resume"), "admit")
	if e != nil {
		t.Fatal(e)
	}
	_, _, _, e = s.AWResume("alice", "research", d.ID, r.ID, "early")
	awExpect(t, e, ErrConflict)

	r, q = awWaiting(t, s, r, q)
	if _, e = s.Finish(q.ID, q.Revision, Outcome{Status: Completed, EndReason: "waiting_confirmation"}); e != nil {
		t.Fatal(e)
	}
	r, q, _, e = s.AWConfirm("alice", "research", d.ID, r.ID, "confirm", "按这个写", "review")
	if e != nil {
		t.Fatal(e)
	}
	if q, e = s.Claim(q.ID, 2); e != nil {
		t.Fatal(e)
	}
	r.Status = af.Running
	r.Steps[2].Status, r.Steps[2].StartedAt, r.Steps[2].SessionID, r.Steps[2].ActiveRunID = af.Running, now(), r.ExecutionSessionID, "run-1"
	if r, e = s.AWUpdate(r, r.Revision, q.ID, q.Revision); e != nil {
		t.Fatal(e)
	}
	const timeout = "工作流执行超时，已达到 2 小时有效执行时间上限"
	r.Status, r.Error = af.Failed, timeout
	r.Steps[2].Status, r.Steps[2].Summary, r.Steps[2].FinishedAt = af.Failed, timeout, now()
	if r, e = s.AWUpdate(r, r.Revision, q.ID, q.Revision); e != nil {
		t.Fatal(e)
	}
	// The run is failed, but its execution has not ended yet.
	_, _, _, e = s.AWResume("alice", "research", d.ID, r.ID, "too-soon")
	awExpect(t, e, ErrConflict)
	if _, e = s.Finish(q.ID, q.Revision, Outcome{Status: Failed, Error: timeout, EndReason: "timeout"}); e != nil {
		t.Fatal(e)
	}
	if from := AWResumeFrom(r); from != "report" {
		t.Fatalf("the view would go on from %q", from)
	}

	resumed, next, reused, e := s.AWResume("alice", "research", d.ID, r.ID, "resume-1")
	if e != nil || reused {
		t.Fatal("resume refused", e, reused)
	}
	if resumed.ID != r.ID || resumed.Status != af.Queued || resumed.Error != "" || resumed.CurrentStep != 2 || resumed.Revision != r.Revision+1 || AWResumeFrom(resumed) != "" {
		t.Fatalf("resumed run: %+v", resumed)
	}
	if st := resumed.Steps[0]; st.Status != af.Completed || st.Summary != "资料已整理" || st.Artifact != "notes.md" || st.Resumed != 0 {
		t.Fatalf("a completed step lost its result: %+v", st)
	}
	if st := resumed.Steps[1]; st.Status != af.Completed || st.Feedback != "按这个写" {
		t.Fatalf("the confirmation lost its answer: %+v", st)
	}
	if st := resumed.Steps[2]; !reflect.DeepEqual(st, af.StepRun{StepID: "report", Status: af.Queued, SessionID: r.ExecutionSessionID, Resumed: 1}) {
		t.Fatalf("the stopped step was not put back in its conversation: %+v", st)
	}
	if next.Status != Queued || next.Trigger != "resume" || next.WorkflowRunID != r.ID {
		t.Fatalf("new execution: %+v", next)
	}
	if stored, _ := s.AWRun("alice", "research", d.ID, r.ID); stored.Status != af.Queued || stored.Revision != resumed.Revision || stored.ResumeFrom != "" {
		t.Fatalf("stored run: %+v", stored)
	}

	again, same, reused, e := s.AWResume("alice", "research", d.ID, r.ID, "resume-1")
	if e != nil || !reused || same.ID != next.ID || again.ID != r.ID {
		t.Fatal("a repeated request queued again", e, reused, same.ID, next.ID)
	}
	_, _, _, e = s.AWResume("alice", "research", d.ID, r.ID, "resume-2")
	awExpect(t, e, ErrConflict)
	// A confirmation's key is not a resume's.
	_, _, _, e = s.AWResume("alice", "research", d.ID, r.ID, "confirm")
	awExpect(t, e, ErrConflict)

	segments, e := s.AWExecutions("alice", "research", d.ID, r.ID)
	if e != nil || len(segments) != 3 {
		t.Fatalf("executions of the run: %d, %v", len(segments), e)
	}
	if _, e = s.Claim(next.ID, 2); e != nil {
		t.Fatal("the resumed execution cannot be claimed", e)
	}
}

// A workflow deleted or archived after its run stopped is not taken up again:
// the check is in the resume's own transaction, as admission's and purge's
// are, so the two cannot cross.
func TestAgentWorkflowResumeRefusedOnceDeletedOrArchived(t *testing.T) {
	for _, action := range []string{"delete", "archive"} {
		t.Run(action, func(t *testing.T) {
			s, _ := testStore(t)
			d := awFixture(t, s, "alice", "research")
			r := awStoppedFixtureRun(t, s, d, "stopped")
			if _, _, e := s.AWEdit("alice", "research", af.EditRequest{Action: action, WorkflowID: d.ID, ExpectedRevision: d.Revision, RequestID: action}); e != nil {
				t.Fatal(e)
			}
			_, _, _, e := s.AWResume("alice", "research", d.ID, r.ID, "resume")
			awExpect(t, e, ErrConflict)
			if stored, _ := s.AWRun("alice", "research", d.ID, r.ID); stored.Status != af.Failed {
				t.Fatalf("the refused resume changed the run: %+v", stored)
			}
		})
	}
}

// One run going on while another, started again from its first node, has not
// ended would do the same work twice.
func TestAgentWorkflowResumeRefusedWhileRunAgainFromTheStart(t *testing.T) {
	s, _ := testStore(t)
	d := awFixture(t, s, "alice", "research")
	r := awStoppedFixtureRun(t, s, d, "stopped")
	again := awRunFixture(d, "again")
	again.RetryOf = r.ID
	retried, _, _, e := s.AWAdmit(again, "again")
	if e != nil {
		t.Fatal(e)
	}
	_, _, _, e = s.AWResume("alice", "research", d.ID, r.ID, "resume")
	awExpect(t, e, ErrConflict)
	if _, e = s.AWCancel("alice", "research", d.ID, retried.ID); e != nil {
		t.Fatal(e)
	}
	if _, _, _, e = s.AWResume("alice", "research", d.ID, r.ID, "resume"); e != nil {
		t.Fatal("refused once the run from the start ended", e)
	}
}

func TestAgentWorkflowResumeStepsPutBackWhatDidNotComplete(t *testing.T) {
	done := af.StepRun{StepID: "a", Status: af.Completed, Summary: "kept", SessionID: "s-a"}
	sequence := af.Run{Definition: af.Definition{Steps: []af.Step{{ID: "a"}, {ID: "b"}, {ID: "c"}}}, CurrentStep: 1, Steps: []af.StepRun{
		done,
		{StepID: "b", Status: af.Cancelled, Summary: "stopped", SessionID: "s-b", Resumed: 1, EarlierSessionIDs: []string{"s-old"}, Repeat: &af.RepeatRun{Kind: "iteration", Items: []af.RepeatItem{{Index: 0, SessionID: "s-item-0"}, {Index: 1, SessionID: "s-old"}}}},
		{StepID: "c", Status: af.Queued},
	}}
	if from := awResumeSteps(&sequence); from != "b" || sequence.CurrentStep != 1 {
		t.Fatalf("sequence goes on from %q at %d", from, sequence.CurrentStep)
	}
	if !reflect.DeepEqual(sequence.Steps[0], done) {
		t.Fatalf("the completed step changed: %+v", sequence.Steps[0])
	}
	want := af.StepRun{StepID: "b", Status: af.Queued, SessionID: "s-b", Resumed: 2, EarlierSessionIDs: []string{"s-old", "s-item-0"}}
	if !reflect.DeepEqual(sequence.Steps[1], want) || sequence.Steps[2].Resumed != 1 {
		t.Fatalf("sequence steps: %+v", sequence.Steps)
	}
	finished := af.Run{Definition: af.Definition{Steps: []af.Step{{ID: "a"}}}, CurrentStep: 1, Steps: []af.StepRun{done}}
	if from := awResumeSteps(&finished); from != "" {
		t.Fatalf("a run with nothing left goes on from %q", from)
	}

	// A graph: input → choose; choose →(true) x → out, choose →(false) z → out.
	graph := func(steps ...af.StepRun) af.Run {
		return af.Run{Status: af.Cancelled, Inputs: map[string]string{"mode": "go"}, Definition: af.Definition{
			Inputs: []af.Input{{Key: "mode"}},
			Steps: []af.Step{
				{ID: "choose", Kind: "condition", Condition: &af.Condition{Source: "inputs.mode", Operator: "equals", Value: "go"}},
				{ID: "x", Kind: "agent", Task: "x"},
				{ID: "z", Kind: "agent", Task: "z"},
			},
			Graph: &af.Graph{Version: 1, Edges: []af.Edge{
				{Source: af.GraphInput, Target: "choose"}, {Source: "choose", Target: "x", Branch: "true"}, {Source: "choose", Target: "z", Branch: "false"},
				{Source: "x", Target: af.GraphOutput}, {Source: "z", Target: af.GraphOutput},
			}},
		}, Steps: steps}
	}
	chose := af.StepRun{StepID: "choose", Status: af.Completed, Branch: "true"}
	stopped := graph(chose, af.StepRun{StepID: "x", Status: af.Failed, Summary: "timeout", SessionID: "s-x"}, af.StepRun{StepID: "z", Status: af.Skipped})
	if from := AWResumeFrom(stopped); from != "x" || stopped.Steps[1].Status != af.Failed {
		t.Fatalf("the view goes on from %q, or changed the run: %+v", from, stopped.Steps)
	}
	if from := awResumeSteps(&stopped); from != "x" {
		t.Fatalf("graph goes on from %q", from)
	}
	x := stopped.Steps[1]
	if x.Status != af.Queued || x.SessionID != "" || x.ResumeSessionID != "s-x" || x.Summary != "" || x.Resumed != 1 {
		t.Fatalf("x waits to go on as %+v", x)
	}
	if stopped.Steps[2].Status != af.Queued || stopped.CurrentStep != 1 {
		t.Fatalf("graph after resume: %+v", stopped)
	}
	// Skipped by the stop: x is on the path, and goes on.
	cut := graph(chose, af.StepRun{StepID: "x", Status: af.Skipped}, af.StepRun{StepID: "z", Status: af.Skipped})
	if from := AWResumeFrom(cut); from != "x" {
		t.Fatalf("a node the stop skipped: the view goes on from %q", from)
	}
	// Everything ran that the condition chose: nothing to go on with, though
	// the run was recorded as cancelled.
	whole := graph(chose, af.StepRun{StepID: "x", Status: af.Completed}, af.StepRun{StepID: "z", Status: af.Skipped})
	if from := AWResumeFrom(whole); from != "" {
		t.Fatalf("a run left with only a branch the condition left out goes on from %q", from)
	}
	whole.NodeTest = &af.NodeTest{StepID: "x"}
	if AWResumeFrom(whole) != "" {
		t.Fatal("a node test offers to go on")
	}
}

// A sequence's step whose definition asks for an output file is complete only
// with it. A step recorded as completed without one — as executions did when
// the file was not written or its snapshot not saved — goes back to queued
// with every step after it, wherever the run's current step is; a step with
// its file stays as it is.
func TestAgentWorkflowResumeSequenceStepWithoutItsOutputFile(t *testing.T) {
	definition := af.Definition{Steps: []af.Step{{ID: "a", Kind: "agent", Task: "a", OutputFile: "a.md"}, {ID: "b", Kind: "agent", Task: "b"}, {ID: "c", Kind: "agent", Task: "c"}}}
	written := af.StepRun{StepID: "a", Status: af.Completed, Summary: "wrote a.md", SessionID: "s", Artifact: "a.md", ArtifactSHA256: strings.Repeat("a", 64)}
	claimed := af.StepRun{StepID: "a", Status: af.Completed, Summary: "said it wrote a.md", SessionID: "s"}
	for _, c := range []struct {
		name    string
		status  string
		current int
		steps   []af.StepRun
		from    string
		queued  []bool // which steps the resume puts back
	}{
		{"failed at the step, as the step completed", af.Failed, 0, []af.StepRun{claimed, {StepID: "b", Status: af.Queued}, {StepID: "c", Status: af.Queued}}, "a", []bool{true, true, true}},
		{"interrupted when its snapshot was not saved", af.Interrupted, 0, []af.StepRun{claimed, {StepID: "b", Status: af.Queued}, {StepID: "c", Status: af.Queued}}, "a", []bool{true, true, true}},
		{"stopped later, after a resume went past it", af.Failed, 2, []af.StepRun{claimed, {StepID: "b", Status: af.Completed, SessionID: "s"}, {StepID: "c", Status: af.Failed, SessionID: "s"}}, "a", []bool{true, true, true}},
		{"its file written", af.Failed, 1, []af.StepRun{written, {StepID: "b", Status: af.Failed, SessionID: "s"}, {StepID: "c", Status: af.Queued}}, "b", []bool{false, true, true}},
	} {
		t.Run(c.name, func(t *testing.T) {
			run := af.Run{Status: c.status, Definition: definition, CurrentStep: c.current, Steps: slices.Clone(c.steps)}
			if from := AWResumeFrom(run); from != c.from {
				t.Fatalf("the view goes on from %q, want %q", from, c.from)
			}
			if from := awResumeSteps(&run); from != c.from || run.CurrentStep != awGraphStepIndex(run, c.from) {
				t.Fatalf("goes on from %q at step %d", from, run.CurrentStep)
			}
			for i, back := range c.queued {
				if st := run.Steps[i]; back != (st.Status == af.Queued && st.Resumed == 1) || back && st.SessionID != c.steps[i].SessionID || !back && !reflect.DeepEqual(st, c.steps[i]) {
					t.Fatalf("step %s after the resume: %+v", st.StepID, st)
				}
			}
		})
	}
}

// A run whose execution could not open the conversation a step was to go on
// in offers no step to go on from, and a resume is refused, saying the run can
// only run again from the start: it would stop there again, every time.
func TestAgentWorkflowResumeRefusedOnceItsConversationIsGone(t *testing.T) {
	s, _ := testStore(t)
	d := awFixture(t, s, "alice", "research")
	r, q, _, e := s.AWAdmit(awRunFixture(d, "gone"), "admit")
	if e != nil {
		t.Fatal(e)
	}
	r, q = awWaiting(t, s, r, q)
	if _, e = s.Finish(q.ID, q.Revision, Outcome{Status: Completed, EndReason: "waiting_confirmation"}); e != nil {
		t.Fatal(e)
	}
	r, q, _, e = s.AWConfirm("alice", "research", d.ID, r.ID, "confirm", "按这个写", "review")
	if e != nil {
		t.Fatal(e)
	}
	if q, e = s.Claim(q.ID, 2); e != nil {
		t.Fatal(e)
	}
	// The execution after the confirmation cannot open the run's conversation.
	const message = "原执行会话不可用，未重新执行已完成步骤"
	r.Status, r.Error = af.Interrupted, message
	r.Steps[2].SessionGone = true
	if r, e = s.AWUpdate(r, r.Revision, q.ID, q.Revision); e != nil {
		t.Fatal(e)
	}
	if _, e = s.Finish(q.ID, q.Revision, Outcome{Status: Interrupted, Error: message}); e != nil {
		t.Fatal(e)
	}
	if from := AWResumeFrom(r); from != "" {
		t.Fatalf("the view goes on from %q", from)
	}
	_, _, _, e = s.AWResume("alice", "research", d.ID, r.ID, "resume")
	awExpect(t, e, ErrConflict)
	if !strings.Contains(e.Error(), "原来的会话已经不可用，只能从头重新运行") {
		t.Fatalf("refused saying %q", e)
	}
	if stored, _ := s.AWRun("alice", "research", d.ID, r.ID); stored.Status != af.Interrupted || stored.Revision != r.Revision {
		t.Fatalf("the refused resume changed the run: %+v", stored)
	}
	if segments, _ := s.AWExecutions("alice", "research", d.ID, r.ID); len(segments) != 2 {
		t.Fatalf("the refused resume queued an execution: %d", len(segments))
	}
	// A graph node that failed on its missing conversation: the same.
	graph := af.Run{Status: af.Failed, Definition: af.Definition{Steps: []af.Step{{ID: "x", Kind: "agent", Task: "x"}}, Graph: &af.Graph{Version: 1, Edges: []af.Edge{{Source: af.GraphInput, Target: "x"}, {Source: "x", Target: af.GraphOutput}}}},
		Steps: []af.StepRun{{StepID: "x", Status: af.Failed, ResumeSessionID: "s-x", Resumed: 1, SessionGone: true}}}
	if from := AWResumeFrom(graph); from != "" {
		t.Fatalf("the graph view goes on from %q", from)
	}
	graph.Steps[0].SessionGone = false
	if from := AWResumeFrom(graph); from != "x" {
		t.Fatalf("without the mark the graph view goes on from %q", from)
	}
}

// What a resume kept is the resume's: no later save of a step may change it,
// and a node that starts takes up the conversation it was kept for and no
// other — the record refuses the conversation a dispatcher opened instead.
func TestAgentWorkflowResumeFieldsAreTheResumes(t *testing.T) {
	run := af.Run{Definition: af.Definition{Steps: []af.Step{{ID: "x", Kind: "agent"}}}}
	queued := af.StepRun{StepID: "x", Status: af.Queued, Resumed: 1, ResumeSessionID: "s-x", EarlierSessionIDs: []string{"s-old"}}
	save := func(change func(*af.StepRun)) bool {
		after := queued
		after.EarlierSessionIDs = []string{"s-old"}
		after.Status, after.StartedAt, after.SessionID, after.ResumeSessionID = af.Running, 1, "s-x", ""
		change(&after)
		return awValidReceiptTransition(run, 0, queued, after)
	}
	if !save(func(*af.StepRun) {}) {
		t.Fatal("starting in the kept conversation was refused")
	}
	if !save(func(st *af.StepRun) { st.Status, st.SessionID, st.ResumeSessionID = af.Failed, "", "s-x" }) {
		t.Fatal("failing without starting was refused")
	}
	for name, change := range map[string]func(*af.StepRun){
		"another conversation":         func(st *af.StepRun) { st.SessionID = "s-new" },
		"keeping it after starting":    func(st *af.StepRun) { st.ResumeSessionID = "s-x" },
		"a different kept one":         func(st *af.StepRun) { st.Status, st.SessionID, st.ResumeSessionID = af.Failed, "", "s-y" },
		"the count of resumes":         func(st *af.StepRun) { st.Resumed = 2 },
		"the earlier conversations":    func(st *af.StepRun) { st.EarlierSessionIDs = nil },
		"another earlier conversation": func(st *af.StepRun) { st.EarlierSessionIDs = []string{"s-other"} },
	} {
		if save(change) {
			t.Errorf("%s was accepted", name)
		}
	}
}
