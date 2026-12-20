package web

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/yosukeno/pogo/agent"
	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/tools"
)

// Plan mode, the session's part that is not policy.
//
// What plan mode guarantees — nothing is changed until a plan is approved — is
// the policy layer's to enforce (policy.go: ModePlan, under which the gate
// refuses every call that is not read-only, with PlanRefusal and no card).
// This file is what surrounds it:
//
//   - the decision on a submitted plan (tools/plan.go's broker): the plan goes
//     to the person as a question with the plan attached, they approve it and
//     pick the mode the work goes on under, or write what should change;
//   - the way out of plan mode that an approval is (Session.LeavePlan);
//   - two messages to the model, when the person turns plan mode on and when
//     they turn it off without approving anything, because the model cannot
//     see the mode and would otherwise learn it from refusals.
//
// submit_plan itself is never reviewed, in any mode: the plan card is the
// review, and a card asking whether the model may ask is asking twice. The
// session says so to the policy once (MarkSelfConfirming, in newSession).

// The decision on a plan is one question, the host's own. Its answer is one of
// the tokens below, the label of the option that stands for it, or anything
// else, which is read as what the person wants changed.
const (
	planDecisionID = "plan_decision"
	// PlanApprove approves and leaves the choice of mode to the host:
	// unchanged, or back to the mode plan mode was entered from.
	// PlanApprove + ":" + a mode name approves and switches to that mode.
	PlanApprove = "approve"
	// PlanReject declines without saying why.
	PlanReject = "reject"
)

type planChoice struct {
	label, description, token string
	mode                      Mode
}

// planChoices are the options on the decision, the default first. The labels
// are the person's language for the three modes; an interface with a card of
// its own for plans sends the tokens instead.
var planChoices = []planChoice{
	{"同意，命令逐条确认", "按这份计划开始。之后改文件不再问，运行命令前逐条确认（标准档）。", PlanApprove + ":" + string(ModeStandard), ModeStandard},
	{"同意，自动执行", "按这份计划开始。之后改文件和运行命令不再确认，只有危险命令、往外发送、要出边界和改 .git 时还会问（自动档）。", PlanApprove + ":" + string(ModeAuto), ModeAuto},
	{"同意，每一步都确认", "按这份计划开始。之后改文件和运行命令都逐条确认（严格档）。", PlanApprove + ":" + string(ModeStrict), ModeStrict},
}

// planPinnedChoices are the options where the conversation's mode is not the
// person's to pick: a group chat, a background execution.
var planPinnedChoices = []planChoice{
	{"同意", "按这份计划开始，确认方式不变。", PlanApprove, ""},
	{"不同意", "先不动手。想说明原因，就改用自定义回答写下来。", PlanReject, ""},
}

// planAsk is the question itself. Until an interface has a card of its own
// for plans, the question card is where a person meets the plan, so the text
// of the question carries the plan in front of this sentence (planQuestionText).
const planAsk = "同意这份计划吗？选一种方式开始执行；要改，就在自定义回答里写下意见。"

// planCut marks a plan too long for the question card.
const planCut = "… （计划较长，这里只显示开头；全文在上面这一步的内容里。）"

var planHeading = regexp.MustCompile(`^#{1,6}\s+(.+?)\s*#*$`)

// planOnOneLine is a plan as the question card can show it. That card sets a
// question as one run of plain text: line breaks collapse and Markdown is not
// rendered, so a plan pasted in as written reads as a paragraph strewn with
// pound signs. Headings become 【…】, fences are dropped, and the lines are
// joined with spaces. Nothing else is touched: the words are the model's.
func planOnOneLine(plan string) string {
	var parts []string
	for _, line := range strings.Split(plan, "\n") {
		line = strings.TrimSpace(line)
		switch {
		case line == "" || strings.HasPrefix(line, "```"):
		case planHeading.MatchString(line):
			parts = append(parts, "【"+planHeading.FindStringSubmatch(line)[1]+"】")
		default:
			parts = append(parts, line)
		}
	}
	return strings.Join(parts, " ")
}

// planQuestionText is the plan followed by the question, within what a
// question may hold. A card for plans reads the plan from the request's own
// field, as written, and has no use for this text.
func planQuestionText(p tools.PlanProposal) string {
	body := planOnOneLine(p.Plan)
	if p.Title != "" {
		body = "《" + p.Title + "》 " + body
	}
	room := tools.MaxUserInputQuestionLength - utf8.RuneCountInString(planAsk) - 1
	if utf8.RuneCountInString(body) > room {
		body = string([]rune(body)[:room-utf8.RuneCountInString(planCut)]) + planCut
	}
	return body + " " + planAsk
}

func planQuestion(choices []planChoice, plan tools.PlanProposal) []tools.UserInputQuestion {
	q := tools.UserInputQuestion{ID: planDecisionID, Header: "计划", Question: planQuestionText(plan)}
	for _, c := range choices {
		q.Options = append(q.Options, tools.UserInputOption{Label: c.label, Description: c.description})
	}
	return []tools.UserInputQuestion{q}
}

// planAnswer reads the answer to the decision. chose reports whether the
// answer named a mode.
func planAnswer(values []string, choices []planChoice) (approved bool, mode Mode, chose bool, feedback string) {
	answer := strings.TrimSpace(strings.Join(values, "\n"))
	for _, c := range append(append([]planChoice(nil), choices...), planChoices...) {
		if answer == c.label || answer == c.token {
			if c.token == PlanReject {
				return false, "", false, ""
			}
			return true, c.mode, c.mode != "", ""
		}
	}
	switch answer {
	case PlanApprove:
		return true, "", false, ""
	case PlanReject:
		return false, "", false, ""
	}
	return false, "", false, answer
}

// planState is what the model has been told about plan mode: whether its
// conversation, as it stands, says the mode is on. It is read from the
// transcript at the start of every run, never carried from one run to the
// next: a compaction, a rewind or a restart in between changes what the
// conversation says, and the transcript is the only thing that knows.
type planState struct {
	mu sync.Mutex
	// running is set while a run that read the transcript is going; told is
	// only meaningful then.
	running bool
	told    bool
}

const (
	planOnPrefix  = agent.NoticePrefix + "Plan mode is on."
	planOffPrefix = agent.NoticePrefix + "Plan mode is off."
)

const planOnNotice = planOnPrefix + " The user wants to see a plan before anything is changed. Until a plan is approved: " +
	"investigate as much as you need with the tools that only read, and with commands that only read; do not create, " +
	"edit or delete files and do not run commands that change anything, in the workspace or outside it. Such calls " +
	"are refused. When a decision is the user's to make, ask with " + tools.RequestUserInputName + " and wait. When " +
	"you know what you would do, call " + tools.SubmitPlanName + " with the plan: what you will change and where, in " +
	"what order, how you will verify it, and what you are unsure of. Then wait for the decision; it comes back as that " +
	"call's result."

func planOffNotice(mode string) string {
	return fmt.Sprintf(planOffPrefix+" The user switched the approval mode to %q without deciding on a plan. Changes are "+
		"allowed again under that mode; go on with what they asked.", mode)
}

// planToldIn reads from a transcript whether the model was last told that plan
// mode is on: the newest of the two notices above and an approved plan, whose
// result names the mode the work goes on under.
func planToldIn(msgs []llm.Message) bool {
	// Which results are a plan's is read off the calls, the way compaction
	// reads it (agent.ApprovedPlan): another tool's result that happens to
	// carry a status and a plan is not an approval.
	plans := agent.PlanCalls(msgs)
	for i := len(msgs) - 1; i >= 0; i-- {
		m := msgs[i]
		if m.Role != llm.RoleUser {
			continue
		}
		for j := len(m.Content) - 1; j >= 0; j-- {
			b := m.Content[j]
			switch b.Type {
			case llm.BlockText:
				if m.Origin == llm.OriginPerson {
					// A person quoting one of the two notices has not
					// switched anything.
					continue
				}
				if strings.HasPrefix(b.Text, planOnPrefix) {
					return true
				}
				if strings.HasPrefix(b.Text, planOffPrefix) {
					return false
				}
			case llm.BlockToolResult:
				if _, approved := agent.ApprovedPlanResult(b, plans); approved {
					return false
				}
			}
		}
	}
	return false
}

// planNoticeLocked returns the message the model is owed about plan mode, if
// any: the mode and what its conversation says have come apart.
func (s *Session) planNoticeLocked() (string, bool) {
	mode := s.policy.State().Mode
	on := mode == string(ModePlan)
	if on == s.plan.told {
		return "", false
	}
	s.plan.told = on
	if on {
		return planOnNotice, true
	}
	return planOffNotice(mode), true
}

// planNoticeAtStart reads the transcript and puts the notice, when one is
// owed, in front of whatever else is queued for the start of a run: it lands
// after the person's message and before the model's first reply.
func (s *Session) planNoticeAtStart(a *agent.Agent, queued []llm.Message) []llm.Message {
	s.plan.mu.Lock()
	defer s.plan.mu.Unlock()
	s.plan.running, s.plan.told = true, planToldIn(a.Messages())
	notice, ok := s.planNoticeLocked()
	if !ok {
		return queued
	}
	return append([]llm.Message{planUpdate(notice)}, queued...)
}

func planUpdate(text string) llm.Message {
	m := llm.UserText(text)
	m.HostNotice = true
	// Said in the loop's voice ("[pogo] "), and marked as such: the mark is
	// what the transcript keeps, where HostNotice is gone once the loop has
	// taken the message.
	m.Origin = llm.OriginLoop
	return m
}

// planNoticeMidRun covers a switch made while a run is going: the notice is
// steered in and reaches the model before its next reply.
func (s *Session) planNoticeMidRun() {
	s.plan.mu.Lock()
	var notice string
	var ok bool
	if s.plan.running {
		notice, ok = s.planNoticeLocked()
	}
	s.plan.mu.Unlock()
	if ok {
		s.agent.SteerMessage(planUpdate(notice))
	}
}

// planRunEnded forgets what the run knew; the next one reads the transcript.
func (s *Session) planRunEnded() {
	s.plan.mu.Lock()
	s.plan.running = false
	s.plan.mu.Unlock()
}

// planBroker is the session as tools.PlanBroker.
//
// It is handed to the tools wherever the question tools are, so that the two
// are declared together: a session's tool list is compared across runs
// (schedule_defaults_safety_test.go), and a plan needs the same person a
// question does. Where no one is attached — a scheduled run, a background
// task — the question broker is absent and a submitted plan is turned away
// with a reason instead of waiting for a decision nobody can make.
func (s *Session) planBroker() tools.PlanBroker { return sessionPlans{s} }

type sessionPlans struct{ s *Session }

// ProposePlan shows the plan to the person and waits for the decision. On an
// approval it also switches the mode, so that the result the model reads and
// the gate it meets next agree.
func (p sessionPlans) ProposePlan(ctx context.Context, req tools.PlanRequest) (tools.PlanDecision, error) {
	s := p.s
	if s.userInput == nil {
		return tools.PlanDecision{}, errors.New("No one is attached to this run to decide on a plan, so it was not shown to anyone. " +
			"Do not wait for an approval: go on within what you were asked to do, and leave out anything you would not do without one.")
	}
	choices := planChoices
	if s.planModePinned() {
		choices = planPinnedChoices
	}
	proposal := req.PlanProposal
	answers, err := s.userInput.Ask(ctx, tools.UserInputRequest{CallID: req.CallID, Questions: planQuestion(choices, proposal), Plan: &proposal})
	if err != nil {
		return tools.PlanDecision{}, errors.New("The plan was not decided: " + err.Error() + ". Do not treat it as approved.")
	}
	approved, mode, chose, feedback := planAnswer(answers[planDecisionID], choices)
	if !approved {
		return tools.PlanDecision{Feedback: feedback, Mode: s.policy.State().Mode}, nil
	}
	// The text as the person left it on the card, when they changed it.
	edited := strings.Join(answers[planTextID], "")
	return tools.PlanDecision{Approved: true, Mode: string(s.planApproved(mode, chose)), Plan: edited}, nil
}

// planTextID is the answer that carries a plan's text as the person edited it
// on the card, beside the decision (parity 2.1): only on a plan's own request,
// and read only with an approval. It is not one of the request's questions, so
// it is taken out before the answers are checked against them, and checked by
// the plan's own limits instead of a question's.
const planTextID = "plan_text"

// splitPlanText takes an edited plan out of a plan request's answers. has is
// false when there is none; an empty or overlong text is an error, like any
// other answer that does not fit.
func splitPlanText(answers map[string][]string) (rest map[string][]string, text string, has bool, err error) {
	values, ok := answers[planTextID]
	if !ok {
		return answers, "", false, nil
	}
	rest = make(map[string][]string, len(answers)-1)
	for id, v := range answers {
		if id != planTextID {
			rest[id] = v
		}
	}
	if len(values) != 1 {
		return nil, "", false, fmt.Errorf("answer %q takes the plan's text as one value", planTextID)
	}
	text = strings.TrimSpace(values[0])
	if text == "" {
		return nil, "", false, fmt.Errorf("answer %q must not be empty", planTextID)
	}
	if n := utf8.RuneCountInString(text); n > tools.MaxPlanLength {
		return nil, "", false, fmt.Errorf("the edited plan is %d characters; keep it within %d", n, tools.MaxPlanLength)
	}
	return rest, text, true, nil
}

// planModePinned reports a conversation whose approval mode is not the
// person's to pick from a plan card.
func (s *Session) planModePinned() bool {
	return s.backgroundExecution() || (s.owner != nil && s.owner.IsRoom())
}

// planApproved moves the conversation to the mode the work goes on under and
// returns it. An approval always ends plan mode: to the mode the person
// picked, or, when they picked none or it is not theirs to pick, back to the
// one plan mode was entered from (LeavePlan). Outside plan mode a picked mode
// is switched to and anything else leaves the mode alone.
//
// The switch is this conversation's only. It is not remembered as the Agent's
// default the way a mode picked from the mode menu is (ChoosePolicy): "run
// this plan without asking" says nothing about the next conversation.
func (s *Session) planApproved(mode Mode, chose bool) Mode {
	if s.planModePinned() {
		chose = false
	}
	current := Mode(s.policy.State().Mode)
	target := current
	switch {
	case current == ModePlan:
		to := Mode("")
		if chose {
			to = mode
		}
		target = Mode(s.LeavePlan(to).Mode)
	case chose && mode != current:
		target = Mode(s.setPolicyBy(mode, 0, "plan").Mode)
	}
	// The result of the call tells the model which mode it is in now.
	s.plan.mu.Lock()
	s.plan.told = target == ModePlan
	s.plan.mu.Unlock()
	return target
}
