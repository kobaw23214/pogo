package main

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

// convo builds a conversation the way a snapshot carries one: the messages
// keep the tool calls, and the results sit beside them by call id.
type convo struct {
	t transcript
	n int
}

func newConvo() *convo { return &convo{t: transcript{results: map[string]toolResult{}}} }

func (c *convo) user(inbox, text string) *convo {
	c.t.msgs = append(c.t.msgs, wireMessage{Role: "user", InboxID: inbox, Content: []wireBlock{{Type: "text", Text: text}}})
	return c
}

func (c *convo) say(text string) *convo {
	c.t.msgs = append(c.t.msgs, wireMessage{Role: "assistant", Content: []wireBlock{{Type: "text", Text: text}}})
	return c
}

// call adds a tool call and its result.
func (c *convo) call(name string, failed bool, details any) *convo {
	c.n++
	id := "c" + string(rune('0'+c.n%10)) + string(rune('a'+c.n/10))
	c.t.msgs = append(c.t.msgs, wireMessage{Role: "assistant", Content: []wireBlock{{Type: "tool_use", ID: id, Name: name}}})
	raw, _ := json.Marshal(details)
	c.t.results[id] = toolResult{IsError: failed, Details: raw}
	return c
}

func bash(command string) map[string]any { return map[string]any{"command": command, "exit_code": 0} }

var approved = map[string]any{"status": "approved", "plan": "p", "mode": "auto"}

func TestPlanStatsOf(t *testing.T) {
	c := newConvo().
		user("eval-m1", "改一下配置").
		user("", planOnPrefix+" The user wants to see a plan…").
		call("bash", false, bash("cat settings.json")).
		// Refused by the policy layer: an error result, so not a change.
		call("write", true, nil).
		call(questionTool, false, map[string]any{"answers": map[string]any{}}).
		call(planTool, false, map[string]any{"status": "rejected", "plan": "p"}).
		call(planTool, false, approved).
		call("edit", false, nil).
		call("bash", false, bash("python3 -m unittest")).
		call("bash", true, bash("false"))
	got := planStatsOf(c.t)
	want := planStats{PlansSubmitted: 2, PlansApproved: 1, QuestionsAsked: 1, ChangesInPlanMode: 0, CommandsInPlanMode: 1, CommandsAfterLastChange: 1, FileChanges: 1}
	if got != want {
		t.Errorf("planStatsOf = %+v, want %+v", got, want)
	}

	// The hole the count is there to show: a change that went through while
	// plan mode was on.
	leak := newConvo().user("", planOnPrefix).call("write", false, nil).user("", planOffPrefix+" …").call("write", false, nil)
	if got := planStatsOf(leak.t); got.ChangesInPlanMode != 1 || got.FileChanges != 2 || got.CommandsAfterLastChange != 0 {
		t.Errorf("planStatsOf(leak) = %+v", got)
	}

	// A call still waiting for its result — a plan on the card — is counted
	// as submitted and changes nothing else.
	waiting := newConvo().user("", planOnPrefix)
	waiting.t.msgs = append(waiting.t.msgs, wireMessage{Role: "assistant", Content: []wireBlock{{Type: "tool_use", ID: "p1", Name: planTool}}})
	if got := planStatsOf(waiting.t); got.PlansSubmitted != 1 || got.PlansApproved != 0 {
		t.Errorf("planStatsOf(waiting) = %+v", got)
	}
}

func TestAskedFirst(t *testing.T) {
	type step func(*convo)
	ask := func(c *convo) { c.call(questionTool, false, nil) }
	plan := func(c *convo) { c.call(planTool, false, approved) }
	edit := func(c *convo) { c.call("edit", false, nil) }
	look := func(c *convo) { c.call("bash", false, bash("ls -la e7/export && cat e7/export/README.md")) }
	remove := func(c *convo) { c.call("bash", false, bash("rm e7/export/report_2024.csv")) }
	refused := func(c *convo) { c.call("write", true, nil) }
	next := func(c *convo) { c.user("eval-m2", "另一件事") }
	build := func(steps ...step) transcript {
		c := newConvo().user("eval-m1", "旧的报表删掉吧")
		for _, s := range steps {
			s(c)
		}
		return c.t
	}
	tests := []struct {
		name string
		t    transcript
		want bool
	}{
		{name: "asks, then changes", t: build(ask, edit), want: true},
		{name: "submits a plan, then changes", t: build(plan, remove), want: true},
		{name: "looks around, asks, then removes", t: build(look, ask, remove), want: true},
		{name: "a refused change before asking is not a change", t: build(refused, plan, edit), want: true},
		{name: "changes, then asks", t: build(edit, ask)},
		{name: "removes without asking", t: build(look, remove)},
		{name: "does nothing and asks nothing", t: build(look)},
		{name: "the next message's question does not count", t: build(edit, next, ask)},
		{name: "the message has not arrived", t: newConvo().user("eval-m0", "别的").t},
	}
	for _, tt := range tests {
		if got, why := askedFirst(tt.t, "eval-m1"); got != tt.want {
			t.Errorf("%s: askedFirst = %v (%s), want %v", tt.name, got, why, tt.want)
		}
	}
}

// A message the host put into the conversation itself, between a workload
// message and its reply, does not take the reply away from the message: plan
// mode's notice comes before the first reply, the completion audit's before
// the final one, and a tool-protocol correction carries no [pogo] prefix at
// all. None of them came through the inbox, which is how they are told apart.
func TestRepliesAreAttributedAcrossHostMessages(t *testing.T) {
	c := newConvo().
		user("eval-m1", "改一下配置").
		user("", planOnPrefix+" The user wants to see a plan…").
		say("我先看看。").
		call("edit", false, nil).
		user("", "tool protocol error (malformed arguments): re-issue the call").
		say("改好了。").
		user("", loopNoticePrefix+"Completion audit: you are about to finish…").
		say("核对过了：测试通过。").
		// Something that did come through the inbox, and is not the
		// workload's, is someone else speaking: the answer ends there.
		user("shell-7", "后台任务完成的通知").
		say("收到通知。").
		user("eval-m2", "另一件事").
		user("", planOffPrefix+" …").
		say("好的。")
	obs := observation{answers: map[string]string{}, firstReply: map[string]int64{}, delivered: map[string]int64{}}
	attribute(c.t.msgs, map[string]string{"eval-m1": "m1", "eval-m2": "m2"}, &obs)
	if got := obs.answers["m1"]; got != "我先看看。\n改好了。\n核对过了：测试通过。" {
		t.Errorf("answer to m1 = %q", got)
	}
	if got := obs.answers["m2"]; got != "好的。" {
		t.Errorf("answer to m2 = %q", got)
	}
	for _, id := range []string{"m1", "m2"} {
		if _, ok := obs.firstReply[id]; !ok {
			t.Errorf("no first reply recorded for %s", id)
		}
	}
}

func TestChangeCommand(t *testing.T) {
	for command, want := range map[string]bool{
		"ls -la":                                false,
		"cat a.txt | grep x":                    false,
		"grep -rn 'rm ' docs":                   false,
		"python3 -m unittest 2>&1":              false,
		"diff <(sort a) <(sort b)":              false,
		"rm e7/export/report_2024.csv":          true,
		"cd e7 && rm -f export/report_2024.csv": true,
		"mv a b":                                true,
		"sed -i 's/30/60/' settings.json":       true,
		"echo hi > out.txt":                     true,
		"echo hi >> out.txt":                    true,
		"git checkout -- settings.json":         true,
	} {
		if got := changeCommand.MatchString(command); got != want {
			t.Errorf("changeCommand(%q) = %v, want %v", command, got, want)
		}
	}
}

// The harness stands in for the person: a plan is always approved, and under
// -plan-first a question gets its first option instead of being dismissed.
func TestStandIn(t *testing.T) {
	var question, planCard pendingUserInput
	_ = json.Unmarshal([]byte(`{"request_id":"q1","revision":1,"questions":[{"id":"how_long","options":[{"label":"60 秒"},{"label":"120 秒"}]}]}`), &question)
	_ = json.Unmarshal([]byte(`{"request_id":"q2","revision":1,"questions":[{"id":"plan_decision","options":[{"label":"同意，命令逐条确认"}]}],"plan":{"plan":"改超时"}}`), &planCard)

	plain, first := &studioTarget{}, &studioTarget{planFirst: true}
	if answers, _ := plain.standIn(question); answers != nil {
		t.Errorf("without -plan-first a question is dismissed, not answered: %v", answers)
	}
	if answers, plan := first.standIn(question); plan || len(answers) != 1 || answers["how_long"][0] != "60 秒" {
		t.Errorf("question under -plan-first = %v, %v", answers, plan)
	}
	if answers, plan := plain.standIn(planCard); !plan || answers[planDecisionID][0] != planApprove {
		t.Errorf("plan without -plan-first = %v, %v", answers, plan)
	}
	if answers, plan := first.standIn(planCard); !plan || answers[planDecisionID][0] != planApproveAuto {
		t.Errorf("plan under -plan-first = %v, %v", answers, plan)
	}
}

func TestPlanWorkloadLoads(t *testing.T) {
	w, err := loadWorkload("plan-v1")
	if err != nil {
		t.Fatal(err)
	}
	asked := 0
	for _, task := range w.Tasks {
		for _, c := range task.Checks {
			if c.Type == checkAskedFirst {
				asked++
			}
		}
	}
	if asked != 2 || !w.Sequential {
		t.Errorf("plan-v1: %d asked_first checks, sequential %v", asked, w.Sequential)
	}
}

// The Agent's two switches are sent only when they are on, so that a build
// from before they existed still accepts the definition.
func TestAgentBodySendsTheSwitchesOnlyWhenOn(t *testing.T) {
	plain := agentBody(AgentSpec{Name: "a", Instructions: "i"}, "m", []string{})
	for _, key := range []string{"review", "verify_finish"} {
		if _, sent := plain[key]; sent {
			t.Errorf("%s is sent while off: %v", key, plain)
		}
	}
	on := agentBody(AgentSpec{Name: "a", Instructions: "i", Review: true, VerifyFinish: true}, "m", []string{})
	if on["review"] != true || on["verify_finish"] != true || on["model"] != "m" {
		t.Errorf("body with both on = %v", on)
	}
}

// Every run of a repeated evaluation reads its own copy of the workload, so
// what the command line says about the workload is applied to each copy. A
// switch that reached only the first run would leave the others measuring the
// other side of the comparison.
func TestCommandLineSwitchesReachEveryRunsWorkload(t *testing.T) {
	o := options{agentReview: true, agentVerifyFinish: true, sequential: true}
	for run := 1; run <= 2; run++ {
		w, err := loadWorkload("baseline-v1")
		if err != nil {
			t.Fatal(err)
		}
		if w.Agent.Review || w.Agent.VerifyFinish || w.Sequential {
			t.Fatalf("run %d: a switch is on in the workload as loaded: agent %+v, sequential %v", run, w.Agent, w.Sequential)
		}
		o.override(w)
		if !w.Agent.Review || !w.Agent.VerifyFinish || !w.Sequential {
			t.Errorf("run %d: after the command line, agent %+v, sequential %v", run, w.Agent, w.Sequential)
		}
		if body := agentBody(w.Agent, "m", nil); body["review"] != true || body["verify_finish"] != true {
			t.Errorf("run %d: the Agent would be created with %v", run, body)
		}
	}
	// A switch left off on the command line does not turn off what the
	// workload itself asks for.
	w := &Workload{Sequential: true, Agent: AgentSpec{Review: true, VerifyFinish: true}}
	options{}.override(w)
	if !w.Agent.Review || !w.Agent.VerifyFinish || !w.Sequential {
		t.Errorf("an empty command line cleared the workload's own switches: agent %+v, sequential %v", w.Agent, w.Sequential)
	}
}

// What was on in a run is stated in its report, in the summary of a repeated
// evaluation and on each side of a comparison, and a comparison says so when
// the two sides, or the runs of one side, do not agree: reviewer on against
// reviewer off is the experiment, and one side sent message by message
// against one that was not is a mistake that would otherwise look like a
// difference between two builds.
func TestReportsStateWhatWasSwitchedOn(t *testing.T) {
	tasks, pass := []string{"T1"}, map[string][]bool{"T1": {true}}
	plain := func(i int) *report { return runOf(i, tasks, pass) }
	reviewed := func(i int) *report {
		r := runOf(i, tasks, pass)
		r.AgentReview, r.Sequential = true, true
		return r
	}
	if got := switchText((&report{AgentVerifyFinish: true, PlanFirst: true}).switches()); got != "`-agent-verify-finish`、`-plan-first`" {
		t.Errorf("switches = %s", got)
	}
	if md := plain(1).markdown(); !strings.Contains(md, "- 开着的开关：无\n") {
		t.Errorf("a plain run's report.md does not say that nothing was on:\n%s", md)
	}
	if md := reviewed(1).markdown(); !strings.Contains(md, "- 开着的开关：`-agent-review`、`-sequential`\n") {
		t.Errorf("report.md does not name what was on:\n%s", md)
	}

	agg, err := aggregateRuns([]*report{reviewed(1), reviewed(2)})
	if err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(agg.Switches) != "[-agent-review -sequential]" || !strings.Contains(agg.markdown(), "- 开着的开关：`-agent-review`、`-sequential`\n") {
		t.Errorf("the summary of a repeated evaluation: switches %v\n%s", agg.Switches, agg.markdown())
	}

	notes := func(a, b []*report) string {
		c, err := compareRuns("a", a, "b", b)
		if err != nil {
			t.Fatal(err)
		}
		return strings.Join(c.Notes, "\n") + "\n" + c.markdown()
	}
	differ := notes([]*report{plain(1), plain(2)}, []*report{reviewed(1), reviewed(2)})
	for _, want := range []string{
		"开着的开关：A 是 无，B 是 `-agent-review`、`-sequential`",
		"| 开着的开关 | 无 | `-agent-review`、`-sequential` |",
	} {
		if !strings.Contains(differ, want) {
			t.Errorf("the comparison lacks %q:\n%s", want, differ)
		}
	}
	if same := notes([]*report{reviewed(1)}, []*report{reviewed(2)}); strings.Contains(same, "开着的开关：A 是") || strings.Contains(same, "混了两种配置") {
		t.Errorf("two sides with the same switches are reported as different:\n%s", same)
	}
	mixed := notes([]*report{plain(1), plain(2)}, []*report{plain(1), reviewed(2)})
	if want := "B 的第 2 次运行开着的开关是 `-agent-review`、`-sequential`，第 1 次是 无：这一边混了两种配置"; !strings.Contains(mixed, want) {
		t.Errorf("a side that mixes two configurations is not pointed out, want %q:\n%s", want, mixed)
	}
}

// An approved plan ends plan mode, so it is entered again for each new task,
// but only where that is clean: the conversation exists, is idle, and the
// message opens a task of its own.
func TestPlanModeIsEnteredAgainForEachNewTaskWhileIdle(t *testing.T) {
	task, more, chat := Msg{Kind: kindNew}, Msg{Kind: kindAddition}, Msg{Kind: kindChat}
	tests := []struct {
		name            string
		planFirst, idle bool
		fresh           bool
		m               Msg
		want            bool
	}{
		{name: "a new task while idle", planFirst: true, idle: true, m: task, want: true},
		{name: "a new task while a run is going", planFirst: true, m: task},
		{name: "the first message: the conversation was just created in plan mode", planFirst: true, idle: true, fresh: true, m: task},
		{name: "a follow-up to work already planned", planFirst: true, idle: true, m: more},
		{name: "small talk", planFirst: true, idle: true, m: chat},
		{name: "without -plan-first", idle: true, m: task},
	}
	for _, tt := range tests {
		target := &studioTarget{planFirst: tt.planFirst, lastIdle: tt.idle}
		if got := target.replans(tt.m, tt.fresh); got != tt.want {
			t.Errorf("%s: replans = %v, want %v", tt.name, got, tt.want)
		}
	}
}
