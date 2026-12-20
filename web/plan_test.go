package web

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/yosukeno/pogo/agent"
	"github.com/yosukeno/pogo/identity"
	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/session"
	"github.com/yosukeno/pogo/tools"
)

// enterPlanMode puts a session in plan mode the way the person does: by
// choosing it. From then on the policy refuses every call that is not
// read-only (policy.go).
func enterPlanMode(t *testing.T, s *Session) {
	t.Helper()
	if state := s.ChoosePolicy(ModePlan, 0); state.Mode != string(ModePlan) {
		t.Fatalf("the session did not enter plan mode: %+v", state)
	}
}

func planTurn(plan string) llm.Response {
	args, _ := json.Marshal(map[string]string{"plan": plan, "title": "改笔记"})
	return toolTurn(tools.SubmitPlanName, string(args))
}

func decidePlan(h *harness, sid string, request *PendingUserInput, answer string) {
	body, _ := json.Marshal(map[string]any{
		"action": "user_input_answer", "request_id": request.RequestID, "revision": request.Revision,
		"answers": map[string][]string{planDecisionID: {answer}},
	})
	h.post("/api/sessions/"+sid+"/control", string(body), http.StatusOK)
}

// planDetailsOf reads the plan payload of a tool_end frame as it came off the
// wire.
func planDetailsOf(t *testing.T, e Event) tools.PlanDetails {
	t.Helper()
	raw, err := json.Marshal(e.Details)
	if err != nil {
		t.Fatal(err)
	}
	var d tools.PlanDetails
	if err := json.Unmarshal(raw, &d); err != nil {
		t.Fatalf("tool_end details are not a plan: %s", raw)
	}
	return d
}

func noticesWith(msgs []llm.Message, prefix string) int {
	n := 0
	for _, m := range msgs {
		if m.Role == llm.RoleUser && strings.HasPrefix(m.Text(), prefix) {
			n++
		}
	}
	return n
}

// The whole of plan mode with a scripted model: the person turns it on, the
// model is told, investigates, tries to change a file and is refused, submits
// a plan, the person approves it and picks the mode, and the work then goes
// through.
func TestPlanModeFromEntryToApprovedWork(t *testing.T) {
	const plan = "1. 把 notes.md 的第一行改成新标题\n2. 重新读一遍核对"
	write := toolTurn("write", `{"path":"notes.md","content":"新标题\n"}`)
	h := newHarness(t, scriptedTurns(
		toolTurn("read", `{"path":"notes.md"}`),
		write,
		planTurn(plan),
		write,
		textTurn("改好了：notes.md 的第一行现在是新标题。"),
	), func(c *Config) { c.MaxTurns = 20 })
	sid := h.createSession()
	sess := h.session(sid)
	notes := filepath.Join(sess.cwd, "notes.md")
	if err := os.WriteFile(notes, []byte("旧标题\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	enterPlanMode(t, sess)

	stream := h.start(sid, "把笔记的标题改一下")
	defer stream.close()

	// The write before the plan is refused by the policy, without a card, and
	// said so on the wire. Then the plan reaches the person as a question of
	// the host's own, with the plan attached under the call that submitted it.
	var asked *PendingUserInput
	var refusedWrite *Event
	for asked == nil {
		e := stream.next(t)
		switch e.Type {
		case EvGateRequest:
			t.Fatalf("plan mode raised a card: %+v", e)
		case EvGateRefused:
			refusedWrite = &e
		case EvUserInputRequest:
			asked = e.UserInput
		}
	}
	if refusedWrite == nil || refusedWrite.Name != "write" || refusedWrite.Rule != RulePlanRefused || refusedWrite.Reason != PlanRefusal {
		t.Fatalf("the write was not refused by plan mode: %+v", refusedWrite)
	}
	if asked == nil || asked.Plan == nil || asked.Plan.Plan != plan || asked.Plan.Title != "改笔记" || asked.CallID != "call_"+tools.SubmitPlanName {
		t.Fatalf("plan request = %+v", asked)
	}
	if len(asked.Questions) != 1 || asked.Questions[0].ID != planDecisionID || len(asked.Questions[0].Options) != len(planChoices) {
		t.Fatalf("decision question = %+v", asked.Questions)
	}
	// It is what a reload shows too.
	if live := sess.hub.Snapshot().Live; len(live.PendingUserInputs) != 1 || live.PendingUserInputs[0].Plan == nil {
		t.Fatalf("snapshot has no pending plan: %+v", live.PendingUserInputs)
	}
	// Nothing has been changed: the write before the plan was refused.
	if data, _ := os.ReadFile(notes); string(data) != "旧标题\n" {
		t.Fatalf("the file was changed before the plan was approved: %q", data)
	}

	decidePlan(h, sid, asked, PlanApprove+":"+string(ModeStandard))

	switched := stream.wait(t, EvPolicyChanged)
	if switched.Policy == nil || switched.Policy.Mode != string(ModeStandard) || switched.By != "plan" {
		t.Fatalf("policy_changed = %+v", switched)
	}
	decided := stream.wait(t, EvToolEnd)
	if details := planDetailsOf(t, decided); decided.IsError ||
		details.Status != tools.PlanApproved || details.Mode != string(ModeStandard) || details.Plan != plan {
		t.Fatalf("submit_plan ended as %+v", decided)
	}
	if end := stream.wait(t, EvRunEnd); end.EndReason != "completed" {
		t.Fatalf("run_end = %+v", end)
	}

	if data, _ := os.ReadFile(notes); string(data) != "新标题\n" {
		t.Errorf("the approved work did not happen: %q", data)
	}
	if mode := sess.policy.State().Mode; mode != string(ModeStandard) {
		t.Errorf("mode after the approval = %q", mode)
	}
	msgs := sess.agent.Messages()
	// Told once that plan mode is on, right after the request and before the
	// model's first reply; never told it is off, because the approval's own
	// result says which mode the work goes on under.
	if n := noticesWith(msgs, planOnPrefix); n != 1 {
		t.Errorf("plan-mode notices = %d, want 1", n)
	}
	if n := noticesWith(msgs, planOffPrefix); n != 0 {
		t.Errorf("leaving notices = %d, want none", n)
	}
	if len(msgs) < 2 || !strings.HasPrefix(msgs[1].Text(), planOnPrefix) || !session.IsHarnessNotice(msgs[1].Text()) {
		t.Errorf("the second message is not the plan-mode notice: %+v", msgs[1])
	}
	// The refused write came back to the model as the refusal, and the
	// approved plan can be found again in the transcript.
	refused := false
	for _, m := range msgs {
		for _, b := range m.Content {
			refused = refused || (b.Type == llm.BlockToolResult && b.IsError && strings.Contains(b.Text, PlanRefusal))
		}
	}
	if !refused {
		t.Error("the model was not shown the refusal")
	}
	if kept, ok := agent.ApprovedPlan(msgs); !ok || kept.Plan != plan || kept.Mode != string(ModeStandard) {
		t.Errorf("ApprovedPlan = %+v, %v", kept, ok)
	}
	if n := h.calls(); n != 5 {
		t.Errorf("model calls = %d, want 5", n)
	}
}

// What the person writes instead of approving goes back to the model, the
// mode stays, and a revised plan can then be approved.
func TestPlanTurnedDownGoesBackWithThePersonsWords(t *testing.T) {
	h := newHarness(t, scriptedTurns(
		planTurn("改 notes.md 和 config.json"),
		planTurn("只改 notes.md"),
		textTurn("好的，按新的计划做。"),
	), func(c *Config) { c.MaxTurns = 20 })
	sid := h.createSession()
	sess := h.session(sid)
	enterPlanMode(t, sess)

	stream := h.start(sid, "整理一下笔记")
	defer stream.close()

	first := stream.wait(t, EvUserInputRequest).UserInput
	decidePlan(h, sid, first, "先别动 config.json")
	turnedDown := stream.wait(t, EvToolEnd)
	if details := planDetailsOf(t, turnedDown); turnedDown.IsError ||
		details.Status != tools.PlanRejected || details.Feedback != "先别动 config.json" || details.Mode != string(ModePlan) {
		t.Fatalf("submit_plan ended as %+v", turnedDown)
	}
	if !strings.Contains(turnedDown.Text, "先别动 config.json") || !strings.Contains(turnedDown.Text, "Do not start making changes") {
		t.Errorf("the model was told: %s", turnedDown.Text)
	}
	if mode := sess.policy.State().Mode; mode != string(ModePlan) {
		t.Fatalf("mode after a refusal = %q, want plan mode still on", mode)
	}

	second := stream.wait(t, EvUserInputRequest).UserInput
	if second.Plan == nil || second.Plan.Plan != "只改 notes.md" {
		t.Fatalf("revised plan = %+v", second.Plan)
	}
	// The option's own label is an answer too: it is what the question card
	// sends until there is a card for plans.
	decidePlan(h, sid, second, planChoices[1].label)
	if end := stream.wait(t, EvRunEnd); end.EndReason != "completed" {
		t.Fatalf("run_end = %+v", end)
	}
	if mode := sess.policy.State().Mode; mode != string(ModeAuto) {
		t.Errorf("mode = %q, want the one the person picked", mode)
	}
	if kept, ok := agent.ApprovedPlan(sess.agent.Messages()); !ok || kept.Plan != "只改 notes.md" {
		t.Errorf("ApprovedPlan = %+v, %v", kept, ok)
	}
}

// A model may submit a plan on its own in any mode. It costs one card, the
// plan's, not a confirmation first; an approval that names no mode leaves the
// mode alone, and nothing is said about plan mode, which was never on.
func TestPlanSubmittedOutsidePlanMode(t *testing.T) {
	h := newHarness(t, scriptedTurns(planTurn("重构前先确认范围"), textTurn("开始。")), func(c *Config) { c.MaxTurns = 20 })
	sid := h.createSession()
	sess := h.session(sid)
	sess.SetPolicy(ModeStrict, 0)

	stream := h.start(sid, "重构一下")
	defer stream.close()
	var asked *PendingUserInput
	for asked == nil {
		e := stream.next(t)
		switch e.Type {
		case EvGateRequest:
			t.Fatalf("submit_plan raised a confirmation card: %+v", e)
		case EvUserInputRequest:
			asked = e.UserInput
		}
	}
	decidePlan(h, sid, asked, PlanApprove)
	if end := stream.wait(t, EvRunEnd); end.EndReason != "completed" {
		t.Fatalf("run_end = %+v", end)
	}
	if mode := sess.policy.State().Mode; mode != string(ModeStrict) {
		t.Errorf("mode = %q, want it left as it was", mode)
	}
	msgs := sess.agent.Messages()
	if noticesWith(msgs, planOnPrefix)+noticesWith(msgs, planOffPrefix) != 0 {
		t.Error("the model was told about plan mode, which was never on")
	}
}

// The person turns plan mode off without approving anything: the model is
// told once, at the start of the next run, and not again.
func TestLeavingPlanModeWithoutAPlanIsSaidOnce(t *testing.T) {
	h := newHarness(t, scriptedTurns(textTurn("我先看看。"), textTurn("好，直接改。"), textTurn("还有别的吗？")))
	sid := h.createSession()
	sess := h.session(sid)
	enterPlanMode(t, sess)

	run := func(prompt string) {
		t.Helper()
		stream := h.start(sid, prompt)
		defer stream.close()
		if end := stream.wait(t, EvRunEnd); end.EndReason != "completed" {
			t.Fatalf("run_end = %+v", end)
		}
	}
	run("看看这个目录")
	sess.SetPolicy(ModeStandard, 0)
	run("不用计划了，直接改")
	run("继续")

	msgs := sess.agent.Messages()
	if on, off := noticesWith(msgs, planOnPrefix), noticesWith(msgs, planOffPrefix); on != 1 || off != 1 {
		t.Fatalf("notices: %d on, %d off; want one of each", on, off)
	}
	for _, m := range msgs {
		if strings.HasPrefix(m.Text(), planOffPrefix) && !strings.Contains(m.Text(), `"standard"`) {
			t.Errorf("the leaving notice does not name the mode: %s", m.Text())
		}
	}
}

// What the model has been told is read from the conversation, not remembered
// beside it: when the part that held the notice is gone — a rewind, a
// compaction, a restart onto an older transcript — the model is told again.
func TestPlanModeIsSaidAgainWhenTheConversationLostIt(t *testing.T) {
	h := newHarness(t, scriptedTurns(textTurn("我先看看。"), textTurn("继续看。"), textTurn("重新开始看。")))
	sid := h.createSession()
	sess := h.session(sid)
	enterPlanMode(t, sess)

	run := func(prompt string) {
		t.Helper()
		stream := h.start(sid, prompt)
		defer stream.close()
		if end := stream.wait(t, EvRunEnd); end.EndReason != "completed" {
			t.Fatalf("run_end = %+v", end)
		}
	}
	run("看看这个目录")
	run("再看看")
	if n := noticesWith(sess.agent.Messages(), planOnPrefix); n != 1 {
		t.Fatalf("notices after two runs = %d, want 1: still on, already said", n)
	}
	// The conversation goes back to before the notice.
	sess.mu.Lock()
	sess.agent.SetMessages(nil)
	sess.mu.Unlock()
	run("从头来")
	if n := noticesWith(sess.agent.Messages(), planOnPrefix); n != 1 {
		t.Errorf("notices in the rewound conversation = %d, want 1: it no longer says plan mode is on", n)
	}
}

// Where no one is attached, a plan is turned away at once with a reason; it
// does not wait for a decision nobody can make.
func TestPlanWithNoOneAttachedIsTurnedAway(t *testing.T) {
	h := newHarness(t, scriptedTurns(textTurn("ok")))
	sess := h.session(h.createSession())
	sess.userInput = nil
	_, err := sess.planBroker().ProposePlan(context.Background(), tools.PlanRequest{CallID: "c1", PlanProposal: tools.PlanProposal{Plan: "改配置"}})
	if err == nil || !strings.Contains(err.Error(), "No one is attached") {
		t.Fatalf("err = %v", err)
	}
}

func TestPlanAnswer(t *testing.T) {
	tests := []struct {
		answer   string
		choices  []planChoice
		approved bool
		mode     Mode
		chose    bool
		feedback string
	}{
		{answer: "approve:standard", choices: planChoices, approved: true, mode: ModeStandard, chose: true},
		{answer: "approve:auto", choices: planChoices, approved: true, mode: ModeAuto, chose: true},
		{answer: "approve:strict", choices: planChoices, approved: true, mode: ModeStrict, chose: true},
		{answer: planChoices[0].label, choices: planChoices, approved: true, mode: ModeStandard, chose: true},
		{answer: "approve", choices: planChoices, approved: true},
		{answer: "reject", choices: planChoices},
		{answer: "先把测试补上再说", choices: planChoices, feedback: "先把测试补上再说"},
		// Words that sound like a yes are still words: approving is a button.
		{answer: "可以，开始吧", choices: planChoices, feedback: "可以，开始吧"},
		{answer: "同意", choices: planPinnedChoices, approved: true},
		{answer: "不同意", choices: planPinnedChoices},
		{answer: "approve:auto", choices: planPinnedChoices, approved: true, mode: ModeAuto, chose: true},
	}
	for _, tt := range tests {
		approved, mode, chose, feedback := planAnswer([]string{tt.answer}, tt.choices)
		if approved != tt.approved || mode != tt.mode || chose != tt.chose || feedback != tt.feedback {
			t.Errorf("planAnswer(%q) = %v, %q, %v, %q", tt.answer, approved, mode, chose, feedback)
		}
	}
}

// The host's question has to pass the same checks a model's does, or the
// broker turns it away before anyone sees the plan. That holds for a plan of
// any length the tool accepts.
func TestPlanQuestionsAreValid(t *testing.T) {
	plans := map[string]tools.PlanProposal{
		"short":   {Title: "改笔记", Plan: "1. 改 notes.md\n2. 读回来核对"},
		"longest": {Title: strings.Repeat("题", tools.MaxPlanTitleLength), Plan: strings.Repeat("计划的一行。\n", tools.MaxPlanLength/7)},
	}
	for name, choices := range map[string][]planChoice{"modes": planChoices, "pinned": planPinnedChoices} {
		for size, plan := range plans {
			if _, err := tools.NormalizeUserInputQuestions(planQuestion(choices, plan)); err != nil {
				t.Errorf("%s, %s plan: %v", name, size, err)
			}
		}
	}
}

// Until there is a card for plans, the question card is where the plan is
// read: the question's text carries it, whole when it fits and its beginning
// when it does not, and always ends with the question.
func TestPlanQuestionTextCarriesThePlan(t *testing.T) {
	// The card sets the question as one run of plain text, so the plan is
	// handed to it that way: headings marked, lines joined, fences dropped.
	short := planQuestionText(tools.PlanProposal{Title: "改笔记", Plan: "## 步骤\n\n1. 改 `notes.md`\n2. 读回来核对\n\n### 怎么验证 ###\n```bash\ncat notes.md\n```"})
	if short != "《改笔记》 【步骤】 1. 改 `notes.md` 2. 读回来核对 【怎么验证】 cat notes.md "+planAsk {
		t.Errorf("short plan: %q", short)
	}
	long := planQuestionText(tools.PlanProposal{Plan: strings.Repeat("步骤。", 2000)})
	if n := utf8.RuneCountInString(long); n > tools.MaxUserInputQuestionLength {
		t.Errorf("a long plan makes a question of %d characters", n)
	}
	if !strings.HasPrefix(long, "步骤。步骤。") || !strings.Contains(long, "这里只显示开头") || !strings.HasSuffix(long, planAsk) {
		t.Errorf("long plan: %.60q … %q", long, long[len(long)-80:])
	}
}

func TestPlanToldIn(t *testing.T) {
	approved, _ := json.Marshal(tools.PlanDetails{Plan: "p", Status: tools.PlanApproved, Mode: "standard"})
	turnedDown, _ := json.Marshal(tools.PlanDetails{Plan: "p", Status: tools.PlanRejected})
	result := func(details []byte) llm.Message {
		return llm.Message{Role: llm.RoleUser, Content: []llm.Block{{Type: llm.BlockToolResult, ToolUseID: "c", Details: details}}}
	}
	// The call the results above answer: a result is a plan's only when its
	// call was submit_plan.
	submitted := llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{{Type: llm.BlockToolUse, ID: "c", Name: tools.SubmitPlanName}}}
	on, off := llm.UserText(planOnNotice), llm.UserText(planOffNotice("auto"))
	tests := []struct {
		name string
		msgs []llm.Message
		want bool
	}{
		{name: "nothing said"},
		{name: "turned on", msgs: []llm.Message{llm.UserText("hi"), on}, want: true},
		{name: "turned on then off", msgs: []llm.Message{on, off}},
		{name: "turned on, a plan approved", msgs: []llm.Message{on, submitted, result(approved)}},
		{name: "turned on, a plan turned down", msgs: []llm.Message{on, submitted, result(turnedDown)}, want: true},
		{name: "approved, then turned on again", msgs: []llm.Message{on, submitted, result(approved), on}, want: true},
	}
	for _, tt := range tests {
		if got := planToldIn(tt.msgs); got != tt.want {
			t.Errorf("%s: planToldIn = %v, want %v", tt.name, got, tt.want)
		}
	}
}

// An approval that names no mode ends plan mode where it began: the mode the
// conversation was in when the person turned plan mode on.
func TestPlanApprovalWithoutAModeGoesBackWhereItCameFrom(t *testing.T) {
	h := newHarness(t, scriptedTurns(planTurn("先看再改"), textTurn("开始。")), func(c *Config) { c.MaxTurns = 20 })
	sid := h.createSession()
	sess := h.session(sid)
	sess.SetPolicy(ModeStrict, 0)
	enterPlanMode(t, sess)

	stream := h.start(sid, "整理一下")
	defer stream.close()
	asked := stream.wait(t, EvUserInputRequest).UserInput
	decidePlan(h, sid, asked, PlanApprove)
	decided := stream.wait(t, EvToolEnd)
	if details := planDetailsOf(t, decided); details.Status != tools.PlanApproved || details.Mode != string(ModeStrict) {
		t.Fatalf("submit_plan ended as %+v", decided)
	}
	if !strings.Contains(decided.Text, `The approval mode is now "strict".`) {
		t.Errorf("the model was not told the mode: %s", decided.Text)
	}
	if end := stream.wait(t, EvRunEnd); end.EndReason != "completed" {
		t.Fatalf("run_end = %+v", end)
	}
	if mode := sess.policy.State().Mode; mode != string(ModeStrict) {
		t.Errorf("mode = %q, want the one plan mode was entered from", mode)
	}
}

// The plan tool confirms itself: the policy passes it in every mode, plan mode
// included, and refuses a change there without a card.
func TestPlanToolPassesTheGateInEveryMode(t *testing.T) {
	h := newHarness(t, scriptedTurns(textTurn("ok")))
	sess := h.session(h.createSession())
	submit := agent.GateRequest{ToolName: tools.SubmitPlanName, Args: json.RawMessage(`{"plan":"p"}`)}
	for _, mode := range []Mode{ModeStrict, ModeStandard, ModeAuto, ModePlan} {
		sess.SetPolicy(mode, 0)
		if _, auto, refusal := sess.policy.Check(submit); !auto || refusal != "" {
			t.Errorf("%s: submit_plan auto = %v, refusal = %q", mode, auto, refusal)
		}
	}
	write := agent.GateRequest{ToolName: "write", Args: json.RawMessage(`{"path":"a.txt","content":"x"}`)}
	if _, auto, refusal := sess.policy.Check(write); auto || refusal != PlanRefusal {
		t.Errorf("a write in plan mode: auto = %v, refusal = %q", auto, refusal)
	}
}

// In a group chat the mode is not one person's to pick: an approval leaves it
// alone whatever the answer names.
func TestPlanApprovalDoesNotChangeAPinnedMode(t *testing.T) {
	for _, tc := range []struct {
		pinned bool
		want   Mode
	}{{false, ModeAuto}, {true, ModeStrict}} {
		h := newHarness(t, scriptedTurns(textTurn("ok")))
		sess := h.session(h.createSession())
		sess.SetPolicy(ModeStrict, 0)
		if tc.pinned {
			room := identity.RoomScope("r1")
			sess.owner = &room
		}
		if got := sess.planApproved(ModeAuto, true); got != tc.want {
			t.Errorf("pinned=%v: mode after approval = %q, want %q", tc.pinned, got, tc.want)
		}
	}
}

// Plan mode ends with an approval there too. A group's owner may put the room
// in plan mode; its plan card offers "同意" with no mode to pick, and an
// approval that left the room in plan mode would tell the model its plan was
// approved while the gate went on refusing every change it then made. The room
// goes back to the mode it was in before, never to one the answer names.
func TestPlanApprovalEndsPlanModeWhereTheModeIsPinned(t *testing.T) {
	for _, tc := range []struct {
		name  string
		mode  Mode
		chose bool
	}{{"the room's own approval", "", false}, {"an answer that names a mode", ModeAuto, true}} {
		h := newHarness(t, scriptedTurns(textTurn("ok")))
		sess := h.session(h.createSession())
		room := identity.RoomScope("r1")
		sess.owner = &room
		sess.SetPolicy(ModeStrict, 0)
		sess.SetPolicy(ModePlan, 0)
		if got := sess.planApproved(tc.mode, tc.chose); got != ModeStrict {
			t.Errorf("%s: mode after approval = %q, want %q", tc.name, got, ModeStrict)
		}
		if got := sess.policy.State().Mode; got != string(ModeStrict) {
			t.Errorf("%s: the room is left in %q", tc.name, got)
		}
		if _, _, refusal := sess.policy.Check(planReq("write", `{"path":"a.txt","content":"x"}`)); refusal != "" {
			t.Errorf("%s: a change is still refused after the plan was approved: %s", tc.name, refusal)
		}
	}
}

// What says "a plan was approved" is the result of a submit_plan call. Another
// tool's result that merely has the same two fields in its details — an MCP
// server answers with whatever structure it likes — is not one, and must not
// make the host believe the model was told plan mode had ended.
func TestPlanToldInGoesByThePlanCallNotByTheShapeOfAResult(t *testing.T) {
	lookalike, _ := json.Marshal(map[string]string{"status": tools.PlanApproved, "plan": "ship it"})
	call := func(id, name string) llm.Message {
		return llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{{Type: llm.BlockToolUse, ID: id, Name: name}}}
	}
	result := func(id string, details []byte) llm.Message {
		return llm.Message{Role: llm.RoleUser, Content: []llm.Block{{Type: llm.BlockToolResult, ToolUseID: id, Details: details}}}
	}
	on := llm.UserText(planOnNotice)
	if !planToldIn([]llm.Message{on, call("m1", "mcp_tickets_get"), result("m1", lookalike)}) {
		t.Error("another tool's result was read as an approved plan")
	}
	if planToldIn([]llm.Message{on, call("p1", tools.SubmitPlanName), result("p1", lookalike)}) {
		t.Error("an approved plan was not read as one")
	}
}
