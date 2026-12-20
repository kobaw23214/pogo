package agent

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/tools"
)

// reviewTools is a write, an edit and a command that succeed and record what
// the real tools record: the patch, and the command with its exit code.
func reviewTools() *tools.Registry {
	change := func(name string) *fakeTool {
		return &fakeTool{name: name, run: func(_ context.Context, raw json.RawMessage) (tools.Result, error) {
			var args struct {
				Path string `json:"path"`
			}
			_ = json.Unmarshal(raw, &args)
			return tools.Result{Text: "ok", Details: tools.EditDetails{Path: args.Path, Patch: "@@ " + name + " " + args.Path}}, nil
		}}
	}
	bash := &fakeTool{name: "bash", run: func(context.Context, json.RawMessage) (tools.Result, error) {
		return tools.Result{Text: "ok", Details: tools.BashDetails{Command: "go test ./...", ExitCode: 0}}, nil
	}}
	return tools.NewRegistry(change("write"), change("edit"), bash)
}

// scriptedReviewer answers each round from a script and keeps what it was asked.
type scriptedReviewer struct {
	verdicts []FinishReviewVerdict
	errs     []error
	asked    []FinishReviewRequest
}

func (r *scriptedReviewer) review(_ context.Context, _ llm.Client, req FinishReviewRequest) (FinishReviewVerdict, error) {
	i := len(r.asked)
	r.asked = append(r.asked, req)
	var v FinishReviewVerdict
	var err error
	if i < len(r.verdicts) {
		v = r.verdicts[i]
	}
	if i < len(r.errs) {
		err = r.errs[i]
	}
	return v, err
}

func reviewNotices(events []Event) []string {
	var out []string
	for _, e := range events {
		if e.Kind == EventSteer && strings.HasPrefix(e.Text, NoticePrefix+"Review, round") {
			out = append(out, e.Text)
		}
	}
	return out
}

func reviewStates(events []Event) string {
	var out []string
	for _, e := range events {
		if e.Kind == EventFinishReview {
			out = append(out, e.FinishReview.State)
		}
	}
	return strings.Join(out, " ")
}

// The whole of it: the first round finds something, the model fixes it, the
// second round sees only the fix and passes, and the run ends.
func TestFinishReviewTwoRounds(t *testing.T) {
	r := &scriptedReviewer{verdicts: []FinishReviewVerdict{
		{Findings: "- config.json 里的旧名字没有改", Usage: llm.Usage{Input: 100, Output: 10}},
		{Pass: true, Usage: llm.Usage{Input: 50, Output: 5}},
	}}
	c := &fakeClient{responses: []llm.Response{
		auditEdit("e1", "app/config.py"), auditBash("b1"), final("改好了。"),
		auditEdit("e2", "app/config.json"), final("两处都改了。"),
	}}
	a := newWithEvidence(Config{Client: c, Registry: reviewTools(), FinishReview: r.review})

	events := drain(a.Run(context.Background(), "把 timeout 改名叫 timeout_seconds"))
	if end := endOf(t, events); end.EndReason != EndCompleted {
		t.Fatalf("EndReason = %q (err: %v)", end.EndReason, end.Err)
	}
	if len(r.asked) != 2 {
		t.Fatalf("reviews = %d, want 2", len(r.asked))
	}

	first := r.asked[0]
	if first.Round != 1 || len(first.Asked) != 1 || first.Asked[0] != "把 timeout 改名叫 timeout_seconds" || first.Earlier != "" {
		t.Errorf("round one request = %+v", first)
	}
	if len(first.Changes) != 1 || first.Changes[0].Path != "app/config.py" || first.Changes[0].Patch != "@@ edit app/config.py" {
		t.Errorf("round one changes = %+v", first.Changes)
	}
	if len(first.Commands) != 1 || first.Commands[0] != (ReviewCommand{Command: "go test ./...", Status: "exit 0"}) {
		t.Errorf("round one commands = %+v", first.Commands)
	}
	// Round two is shown only what changed since, and what round one found.
	second := r.asked[1]
	if second.Round != 2 || len(second.Changes) != 1 || second.Changes[0].Path != "app/config.json" || second.Earlier != "- config.json 里的旧名字没有改" {
		t.Errorf("round two request = %+v", second)
	}

	notices := reviewNotices(events)
	if len(notices) != 1 || !strings.Contains(notices[0], "round 1 of 2") || !strings.Contains(notices[0], "config.json 里的旧名字没有改") ||
		!strings.Contains(notices[0], "Where one is wrong") {
		t.Fatalf("notices = %q", notices)
	}
	if got := reviewStates(events); got != "started needs_work started passed" {
		t.Errorf("review events = %q", got)
	}
	// What the reviews cost is the run's cost, counted as delegated.
	if u := a.Delegated(); u.Input != 150 || u.Output != 15 {
		t.Errorf("delegated usage = %+v", u)
	}
	if n := c.callCount(); n != 5 {
		t.Errorf("model calls = %d, want 5", n)
	}
}

// Two rounds and no more: a second round that still finds something hands its
// findings over, and the answer after that stands.
func TestFinishReviewStopsAfterTwoRounds(t *testing.T) {
	r := &scriptedReviewer{verdicts: []FinishReviewVerdict{{Findings: "- a"}, {Findings: "- b"}, {Findings: "- c"}}}
	c := &fakeClient{responses: []llm.Response{
		auditEdit("e1", "a.go"), final("done"),
		auditEdit("e2", "a.go"), final("done again"),
		auditEdit("e3", "a.go"), final("done a third time"),
	}}
	a := newWithEvidence(Config{Client: c, Registry: reviewTools(), FinishReview: r.review})

	events := drain(a.Run(context.Background(), "go"))
	if end := endOf(t, events); end.EndReason != EndCompleted {
		t.Fatalf("EndReason = %q (err: %v)", end.EndReason, end.Err)
	}
	if len(r.asked) != MaxFinishReviews {
		t.Fatalf("reviews = %d, want %d", len(r.asked), MaxFinishReviews)
	}
	notices := reviewNotices(events)
	if len(notices) != 2 || !strings.Contains(notices[1], "This was the last review of this run.") {
		t.Fatalf("notices = %q", notices)
	}
}

// When it is not asked at all, and when its answer changes nothing.
func TestFinishReviewQuietCases(t *testing.T) {
	tests := []struct {
		name     string
		reviewer *scriptedReviewer
		script   []llm.Response
		reviews  int
		states   string
	}{
		{name: "nothing was changed", reviewer: &scriptedReviewer{},
			script: []llm.Response{auditBash("b1"), final("看过了")}},
		{name: "it passes", reviewer: &scriptedReviewer{verdicts: []FinishReviewVerdict{{Pass: true}}},
			script: []llm.Response{auditEdit("e1", "a.go"), final("done")}, reviews: 1, states: "started passed"},
		{name: "it fails", reviewer: &scriptedReviewer{errs: []error{errors.New("no verdict in the answer's first line")}},
			script: []llm.Response{auditEdit("e1", "a.go"), final("done")}, reviews: 1, states: "started failed"},
		{name: "it asks for changes and names none", reviewer: &scriptedReviewer{verdicts: []FinishReviewVerdict{{}}},
			script: []llm.Response{auditEdit("e1", "a.go"), final("done")}, reviews: 1, states: "started failed"},
		// After a round that found something, a finish with nothing new to
		// look at is not reviewed again.
		{name: "nothing new since the first round", reviewer: &scriptedReviewer{verdicts: []FinishReviewVerdict{{Findings: "- x"}}},
			script:  []llm.Response{auditEdit("e1", "a.go"), final("done"), final("那条意见不对：文件里已经有了")},
			reviews: 1, states: "started needs_work"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := &fakeClient{responses: tt.script}
			a := newWithEvidence(Config{Client: c, Registry: reviewTools(), FinishReview: tt.reviewer.review})
			events := drain(a.Run(context.Background(), "go"))
			if end := endOf(t, events); end.EndReason != EndCompleted || end.Err != nil {
				t.Fatalf("EndReason = %q, err = %v; a reviewer must not change how a run ends", end.EndReason, end.Err)
			}
			if len(tt.reviewer.asked) != tt.reviews {
				t.Errorf("reviews = %d, want %d", len(tt.reviewer.asked), tt.reviews)
			}
			if got := reviewStates(events); got != tt.states {
				t.Errorf("review events = %q, want %q", got, tt.states)
			}
			if n := c.callCount(); n != len(tt.script) {
				t.Errorf("model calls = %d, want %d", n, len(tt.script))
			}
		})
	}
}

// A reviewer that failed is not asked again in the same run, even when the
// run goes on and changes more: here the user adds a request while the
// reviewer is failing, so the run has a second finish with something new.
func TestFinishReviewIsNotRetriedAfterAFailure(t *testing.T) {
	var a *Agent
	reviews := 0
	reviewer := func(context.Context, llm.Client, FinishReviewRequest) (FinishReviewVerdict, error) {
		reviews++
		if reviews == 1 {
			a.Steer("顺便把 b.go 也改了")
			return FinishReviewVerdict{}, errors.New("no verdict in the answer's first line")
		}
		return FinishReviewVerdict{Findings: "- x"}, nil
	}
	c := &fakeClient{responses: []llm.Response{auditEdit("e1", "a.go"), final("done"), auditEdit("e2", "b.go"), final("都改了")}}
	a = newWithEvidence(Config{Client: c, Registry: reviewTools(), FinishReview: reviewer})

	events := drain(a.Run(context.Background(), "go"))
	if end := endOf(t, events); end.EndReason != EndCompleted {
		t.Fatalf("EndReason = %q (err: %v)", end.EndReason, end.Err)
	}
	if n := c.callCount(); n != 4 {
		t.Fatalf("model calls = %d, want 4: the run did not go on to a second finish", n)
	}
	if reviews != 1 {
		t.Errorf("reviews = %d, want 1", reviews)
	}
}

// What the reviewer is told the user said: the request and what they added,
// not the loop's own notices.
func TestFinishReviewIsToldWhatTheUserSaid(t *testing.T) {
	r := &scriptedReviewer{verdicts: []FinishReviewVerdict{{Pass: true}}}
	var a *Agent
	c := &fakeClient{responses: []llm.Response{auditEdit("e1", "a.go"), final("done")}}
	c.onStream = func(n int) {
		if n == 1 {
			a.Steer("注意别动测试")
		}
	}
	// The audit is on too, so a loop notice sits in the conversation.
	a = newWithEvidence(Config{Client: c, Registry: reviewTools(), FinishReview: r.review, VerifyFinish: true})

	drain(a.Run(context.Background(), "把 a.go 里的函数改个名"))
	if len(r.asked) == 0 {
		t.Fatal("not reviewed")
	}
	got := r.asked[0].Asked
	if len(got) != 2 || got[0] != "把 a.go 里的函数改个名" || got[1] != "注意别动测试" {
		t.Errorf("asked = %q", got)
	}
}

// The host's one certain fact about tests reaches the reviewer.
func TestFinishReviewNamesChangedTestFiles(t *testing.T) {
	r := &scriptedReviewer{verdicts: []FinishReviewVerdict{{Pass: true}}}
	c := &fakeClient{responses: []llm.Response{auditEdit("e1", "pkg/sum.go"), auditEdit("e2", "pkg/sum_test.go"), final("done")}}
	a := newWithEvidence(Config{Client: c, Registry: reviewTools(), FinishReview: r.review})

	drain(a.Run(context.Background(), "go"))
	if len(r.asked) != 1 || len(r.asked[0].TestFiles) != 1 || r.asked[0].TestFiles[0] != "pkg/sum_test.go" {
		t.Errorf("requests = %+v", r.asked)
	}
}

// The reviewer's findings share the ceiling on what a finish may ask for: with
// the audit, two rounds make three, and nothing after that.
func TestFinishReviewHasItsOwnCeiling(t *testing.T) {
	r := &scriptedReviewer{verdicts: []FinishReviewVerdict{{Findings: "- a"}, {Findings: "- b"}}}
	c := &fakeClient{responses: []llm.Response{
		auditEdit("e1", "a.go"), final("done"), // the audit
		final("checked"),                       // review round one
		auditEdit("e2", "a.go"), final("done"), // review round two
		final("The sky is green. [1](#cite:S9)"), // a wrong citation: the second of three reminders
		final("The sky is green."),
	}}
	a := newWithEvidence(Config{Client: c, Registry: reviewTools(), FinishReview: r.review, VerifyFinish: true, Citations: true})

	events := drain(a.Run(context.Background(), "go"))
	if end := endOf(t, events); end.EndReason != EndCompleted {
		t.Fatalf("EndReason = %q (err: %v)", end.EndReason, end.Err)
	}
	var kinds []string
	for _, text := range steerTexts(events) {
		switch {
		case strings.Contains(text, "Completion audit"):
			kinds = append(kinds, "audit")
		case strings.Contains(text, "Review, round"):
			kinds = append(kinds, "review")
		case strings.Contains(text, "citation check"):
			kinds = append(kinds, "citation")
		}
	}
	// The reviewer's two rounds are bounded by MaxFinishReviews and are not
	// counted against the three reminders a run may be given at its finish:
	// with the audit sent, the citation check still has room after them.
	if got := strings.Join(kinds, " "); got != "audit review review citation" {
		t.Errorf("reminders = %q, want the audit, two reviews and the citation check", got)
	}
	if len(r.asked) != MaxFinishReviews {
		t.Errorf("review rounds = %d, want %d and no more", len(r.asked), MaxFinishReviews)
	}
}

// A reviewer someone turned on reviews. The run below is given all three of
// its finish reminders (an unsaved document, an unsettled task list, the
// audit) before the reviewer's turn comes; a reviewer held to that ceiling
// would silently not look at this run's change at all.
func TestFinishReviewIsNotCrowdedOutByOtherReminders(t *testing.T) {
	r := &scriptedReviewer{verdicts: []FinishReviewVerdict{{Pass: true}}}
	c := &fakeClient{responses: []llm.Response{
		officeFinishTurn("change_001", "command", "word.replace"),
		todoTurn(`[{"task":"a","status":"in_progress"}]`),
		auditWrite("w1", "a.go"),
		final("done"), final("done"), final("done"), final("done"),
	}}
	registry := tools.NewRegistry(&tools.Office{Link: &officeFinishLink{}}, &tools.Todo{},
		&fakeTool{name: "write"}, &fakeTool{name: "bash"})
	a := newWithEvidence(Config{Client: c, Registry: registry, FinishReview: r.review, VerifyFinish: true, FinishChecks: []FinishCheck{OfficeFinishCheck()}})

	events := drain(a.Run(context.Background(), "把 a.go 改一下"))
	if end := endOf(t, events); end.EndReason != EndCompleted {
		t.Fatalf("EndReason = %q (err: %v)", end.EndReason, end.Err)
	}
	sent := 0
	for _, text := range steerTexts(events) {
		if strings.Contains(text, "document_session_id=") || strings.Contains(text, "Your task list still has") || strings.Contains(text, "Completion audit") {
			sent++
		}
	}
	if sent != maxFinishReminders {
		t.Fatalf("finish reminders before the review = %d, want %d: the case needs the ceiling spent", sent, maxFinishReminders)
	}
	if len(r.asked) != 1 || reviewStates(events) != "started passed" {
		t.Errorf("reviews = %d, events = %q; want one round that ran", len(r.asked), reviewStates(events))
	}
}

// A run that no one asked for in words, one the loop itself started with a
// notice, has nothing to be reviewed against: the reviewer is not asked.
func TestFinishReviewNeedsSomethingTheUserSaid(t *testing.T) {
	r := &scriptedReviewer{verdicts: []FinishReviewVerdict{{Findings: "- x"}}}
	c := &fakeClient{responses: []llm.Response{auditEdit("e1", "a.go"), final("done")}}
	a := newWithEvidence(Config{Client: c, Registry: reviewTools(), FinishReview: r.review})

	events := drain(a.Run(context.Background(), NoticePrefix+"Shell task shell_1 completed: exit 0."))
	if end := endOf(t, events); end.EndReason != EndCompleted {
		t.Fatalf("EndReason = %q (err: %v)", end.EndReason, end.Err)
	}
	if len(r.asked) != 0 || reviewStates(events) != "" {
		t.Errorf("reviews = %d, events = %q; want none", len(r.asked), reviewStates(events))
	}
}

func TestAskedIn(t *testing.T) {
	result := llm.Message{Role: llm.RoleUser, Content: []llm.Block{{Type: llm.BlockToolResult, ToolUseID: "c", Text: "out"}}}
	msgs := []llm.Message{
		llm.UserText("上一次的请求"), {Role: llm.RoleAssistant, Content: []llm.Block{{Type: llm.BlockText, Text: "好"}}},
		llm.UserText("这一次的请求"), result, llm.UserText(NoticePrefix + "Completion audit: …"), llm.UserText("补一句"),
	}
	if got := askedIn(msgs, "这一次的请求"); len(got) != 2 || got[0] != "这一次的请求" || got[1] != "补一句" {
		t.Errorf("askedIn = %q", got)
	}
	// A conversation that no longer holds the request (compacted away) still
	// yields the request itself.
	if got := askedIn(msgs[3:], "这一次的请求"); len(got) != 1 || got[0] != "这一次的请求" {
		t.Errorf("askedIn without the request = %q", got)
	}
}

// The host's own wake-ups are not the user speaking either. A finished
// background command or subagent arrives as a <task-notification> message, the
// other marker the session package knows a harness notice by. It is not a
// request to hold the changes to, alone or beside one.
func TestFinishReviewDoesNotTakeAHostNotificationForTheUser(t *testing.T) {
	notification := "<task-notification>\n[SYSTEM NOTIFICATION - NOT USER INPUT] A managed background Bash command " +
		"reached a terminal state.\nTask: shell_1\nStatus: completed\nExit code: 0\n</task-notification>"

	t.Run("a run the notification woke is not reviewed", func(t *testing.T) {
		r := &scriptedReviewer{verdicts: []FinishReviewVerdict{{Findings: "- x"}}}
		c := &fakeClient{responses: []llm.Response{auditEdit("e1", "a.go"), final("done")}}
		a := newWithEvidence(Config{Client: c, Registry: reviewTools(), FinishReview: r.review})

		events := drain(a.Run(context.Background(), notification))
		if end := endOf(t, events); end.EndReason != EndCompleted {
			t.Fatalf("EndReason = %q (err: %v)", end.EndReason, end.Err)
		}
		if len(r.asked) != 0 || reviewStates(events) != "" {
			t.Errorf("reviews = %d, events = %q; want none: nobody asked for this run in words", len(r.asked), reviewStates(events))
		}
	})

	t.Run("one that arrives during a run is left out of what the user said", func(t *testing.T) {
		r := &scriptedReviewer{verdicts: []FinishReviewVerdict{{Pass: true}}}
		var a *Agent
		c := &fakeClient{responses: []llm.Response{auditEdit("e1", "a.go"), final("done")}}
		c.onStream = func(n int) {
			if n == 1 {
				a.Steer(notification)
			}
		}
		a = newWithEvidence(Config{Client: c, Registry: reviewTools(), FinishReview: r.review})

		drain(a.Run(context.Background(), "把 a.go 里的函数改个名"))
		if len(r.asked) == 0 {
			t.Fatal("not reviewed")
		}
		if got := r.asked[0].Asked; len(got) != 1 || got[0] != "把 a.go 里的函数改个名" {
			t.Errorf("asked = %q; want the request alone", got)
		}
	})
}

// planningTools is an edit that succeeds and a submit_plan that records the
// person's decision the way the real one does.
func planningTools(status string) *tools.Registry {
	plan := &fakeTool{name: tools.SubmitPlanName, run: func(_ context.Context, raw json.RawMessage) (tools.Result, error) {
		var p tools.PlanProposal
		_ = json.Unmarshal(raw, &p)
		return tools.Result{Text: "decided", Details: tools.PlanDetails{Plan: p.Plan, Status: status}}, nil
	}}
	edit := &fakeTool{name: "edit", run: func(_ context.Context, raw json.RawMessage) (tools.Result, error) {
		var args struct {
			Path string `json:"path"`
		}
		_ = json.Unmarshal(raw, &args)
		return tools.Result{Text: "ok", Details: tools.EditDetails{Path: args.Path, Patch: "@@ edit " + args.Path}}, nil
	}}
	return tools.NewRegistry(plan, edit)
}

func submitPlan(id, plan string) llm.Response {
	args, _ := json.Marshal(tools.PlanProposal{Plan: plan})
	return toolUseResp(id, tools.SubmitPlanName, string(args))
}

// A plan the user approved is an agreement about the work, so the reviewer is
// given it along with the request: without it, a change the plan called for
// and the request did not reads as the model going beyond what was asked. Only
// the plan of the run under review is given. One approved for earlier work
// says nothing about this run's.
func TestFinishReviewIsGivenThePlanApprovedInThisRun(t *testing.T) {
	const plan = "1. 只改 a.go 里的函数名\n2. 调用处一起改"
	r := &scriptedReviewer{verdicts: []FinishReviewVerdict{{Pass: true}, {Pass: true}}}
	c := &fakeClient{responses: []llm.Response{
		submitPlan("p1", plan), auditEdit("e1", "a.go"), final("done"),
		auditEdit("e2", "b.go"), final("done"),
	}}
	a := newWithEvidence(Config{Client: c, Registry: planningTools(tools.PlanApproved), FinishReview: r.review})

	drain(a.Run(context.Background(), "把 a.go 里的函数改个名"))
	if len(r.asked) != 1 {
		t.Fatalf("reviews = %d, want 1", len(r.asked))
	}
	if got := r.asked[0].Plan; got != plan {
		t.Errorf("the reviewer was given the plan %q, want %q", got, plan)
	}

	drain(a.Run(context.Background(), "再给 b.go 加一行注释"))
	if len(r.asked) != 2 {
		t.Fatalf("reviews = %d, want 2", len(r.asked))
	}
	if got := r.asked[1].Plan; got != "" {
		t.Errorf("a plan approved for earlier work was given to the review of later work: %q", got)
	}
}

// A plan the user turned down is not one the changes are held to.
func TestFinishReviewIsNotGivenAPlanThatWasTurnedDown(t *testing.T) {
	r := &scriptedReviewer{verdicts: []FinishReviewVerdict{{Pass: true}}}
	c := &fakeClient{responses: []llm.Response{submitPlan("p1", "全部重写"), auditEdit("e1", "a.go"), final("done")}}
	a := newWithEvidence(Config{Client: c, Registry: planningTools(tools.PlanRejected), FinishReview: r.review})

	drain(a.Run(context.Background(), "把 a.go 里的函数改个名"))
	if len(r.asked) != 1 || r.asked[0].Plan != "" {
		t.Errorf("reviews = %d, plan = %q; want one review without a plan", len(r.asked), planOf(r.asked))
	}
}

// A run nobody started in words is not reviewed, because there is nothing to
// hold its changes to. An approved plan is something: such a run that planned
// and was approved is reviewed against its plan.
func TestFinishReviewOfARunWithAPlanAndNoRequest(t *testing.T) {
	r := &scriptedReviewer{verdicts: []FinishReviewVerdict{{Pass: true}}}
	c := &fakeClient{responses: []llm.Response{submitPlan("p1", "把失败的那个用例修好"), auditEdit("e1", "a.go"), final("done")}}
	a := newWithEvidence(Config{Client: c, Registry: planningTools(tools.PlanApproved), FinishReview: r.review})

	drain(a.Run(context.Background(), NoticePrefix+"Shell task shell_1 completed: exit 1."))
	if len(r.asked) != 1 {
		t.Fatalf("reviews = %d, want 1", len(r.asked))
	}
	if req := r.asked[0]; len(req.Asked) != 0 || req.Plan != "把失败的那个用例修好" {
		t.Errorf("asked = %q, plan = %q", req.Asked, req.Plan)
	}
}

func planOf(asked []FinishReviewRequest) string {
	if len(asked) == 0 {
		return ""
	}
	return asked[0].Plan
}
