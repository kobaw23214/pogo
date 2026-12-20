package web

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/yosukeno/pogo/agent"
	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/mcpobserve"
)

// Goal mode (docs/sota-agent-core-roadmap.md, item 14).
//
// A person gives a conversation a goal — one sentence saying when the work is
// done — and a budget of rounds or tokens. The sentence is the first message;
// each round is a run. After a round ends normally, a judge reads what the
// conversation has shown since the goal was set and says whether the goal is
// met (goal_judge.go). Met, it stops; not met, with budget left and a round
// that did something, the next round starts with a continuation message. A
// spent budget, a provider's limit, an error, a run the person stopped, a
// round without a single tool call, or a judge that gave nothing readable
// pauses the goal: it stays, and the person decides. The goal never widens a
// permission: its cards wait for the person like any other.
//
// The goal lives beside the transcript (<session>.jsonl.goal.json), so a
// restart keeps it; one that was active when the process ended comes back
// paused ("restart"), for the person to go on.

const (
	goalActive = "active"
	goalPaused = "paused"
	goalMet    = "met"

	maxGoalCondition = 2000 // runes
	maxGoalRounds    = 100
	maxGoalTokens    = 50_000_000
)

// Why a goal is paused (Goal.Reason).
const (
	goalByUser      = "by_user"
	goalBudget      = "budget"
	goalLimit       = "limit"
	goalStopped     = "stopped"
	goalFailed      = "failed"
	goalNoProgress  = "no_progress"
	goalJudgeFailed = "judge_failed"
	goalRestart     = "restart"
)

// GoalBudget is what a goal may spend: rounds, tokens, or both, whichever
// runs out first. At least one is set.
type GoalBudget struct {
	Rounds int   `json:"rounds,omitempty"`
	Tokens int64 `json:"tokens,omitempty"`
}

// GoalUsed is what it has spent: rounds started under it, and the tokens of
// those rounds and of the judge. Cost is in the price table's currency, when
// the model has a price.
type GoalUsed struct {
	Rounds int     `json:"rounds"`
	Tokens int64   `json:"tokens"`
	Cost   float64 `json:"cost,omitempty"`
}

// GoalVerdict is the judge's latest word.
type GoalVerdict struct {
	Met     bool   `json:"met"`
	Reason  string `json:"reason,omitempty"`
	Missing string `json:"missing,omitempty"`
	At      int64  `json:"at"`
}

// Goal is a conversation's goal, as the snapshot and goal_changed carry it.
type Goal struct {
	Condition string       `json:"condition"`
	Budget    GoalBudget   `json:"budget"`
	Used      GoalUsed     `json:"used"`
	State     string       `json:"state"`
	Reason    string       `json:"reason,omitempty"`
	Verdict   *GoalVerdict `json:"verdict,omitempty"`
	StartedAt int64        `json:"started_at"`
	// Since is how many messages the conversation had when the goal was set:
	// the judge's evidence starts after them.
	Since int `json:"since"`
}

func (g *Goal) clone() *Goal {
	if g == nil {
		return nil
	}
	c := *g
	if g.Verdict != nil {
		v := *g.Verdict
		c.Verdict = &v
	}
	return &c
}

// spent reports a budget used up.
func (g *Goal) spent() bool {
	return (g.Budget.Rounds > 0 && g.Used.Rounds >= g.Budget.Rounds) ||
		(g.Budget.Tokens > 0 && g.Used.Tokens >= g.Budget.Tokens)
}

func (g *Goal) pause(reason string) {
	g.State, g.Reason = goalPaused, reason
}

func validGoal(condition string, budget GoalBudget) (string, error) {
	condition = strings.TrimSpace(condition)
	if condition == "" {
		return "", errors.New("请写下目标：做到什么程度算完成")
	}
	if utf8.RuneCountInString(condition) > maxGoalCondition {
		return "", fmt.Errorf("目标太长了（最多 %d 个字）", maxGoalCondition)
	}
	if budget.Rounds <= 0 && budget.Tokens <= 0 {
		return "", errors.New("目标要有预算：轮数上限或 token 上限，至少填一个")
	}
	if budget.Rounds < 0 || budget.Rounds > maxGoalRounds || budget.Tokens < 0 || budget.Tokens > maxGoalTokens {
		return "", fmt.Errorf("预算超出范围：轮数最多 %d，token 最多 %d", maxGoalRounds, maxGoalTokens)
	}
	return condition, nil
}

func goalPath(transcript string) string { return transcript + ".goal.json" }

// loadGoal reads a conversation's goal on open. One that was active when the
// process ended is paused: its round was cut off, and the person goes on.
func loadGoal(transcript string) *Goal {
	if transcript == "" {
		return nil
	}
	raw, err := os.ReadFile(goalPath(transcript))
	if err != nil {
		return nil
	}
	var g Goal
	if json.Unmarshal(raw, &g) != nil || g.Condition == "" {
		return nil
	}
	if g.State == goalActive {
		g.pause(goalRestart)
	}
	return &g
}

// saveGoalLocked writes the goal beside the transcript, or removes it.
func (s *Session) saveGoalLocked() {
	path := s.store.Path()
	if path == "" {
		return
	}
	err := func() error {
		if s.goal == nil {
			if err := os.Remove(goalPath(path)); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
			return nil
		}
		raw, err := json.Marshal(s.goal)
		if err != nil {
			return err
		}
		tmp := goalPath(path) + ".tmp"
		if err := os.WriteFile(tmp, raw, 0o600); err != nil {
			return err
		}
		return os.Rename(tmp, goalPath(path))
	}()
	if err != nil {
		fmt.Fprintf(os.Stderr, "session %s: could not save the goal: %v\n", s.ID, err)
	}
}

// goalChangedLocked saves the goal and tells the page, with why it changed.
func (s *Session) goalChangedLocked(why string) {
	s.saveGoalLocked()
	s.hub.Publish(Event{Type: EvGoalChanged, Goal: s.goal.clone(), GoalReason: why})
}

var (
	errGoalRoom       = errors.New("群聊里不能设目标")
	errGoalUnattended = errors.New("这个会话没有人在场，不能设目标")
	errNoGoal         = errors.New("这个会话没有目标")
)

// SetGoal gives the conversation a goal and starts its first round: the
// condition, as the person's message.
func (s *Session) SetGoal(author *llm.Author, condition string, budget GoalBudget) error {
	condition, err := validGoal(condition, budget)
	if err != nil {
		return err
	}
	if s.room != nil {
		return errGoalRoom
	}
	if s.gate == nil || !s.gate.attended {
		return errGoalUnattended
	}
	s.mu.Lock()
	if s.active != nil || s.closing {
		s.mu.Unlock()
		return ErrRunActive
	}
	s.goal = &Goal{
		Condition: condition, Budget: budget, State: goalActive,
		StartedAt: time.Now().UnixMilli(), Since: len(s.agent.Messages()),
	}
	s.goalChangedLocked("set")
	s.mu.Unlock()
	if _, err := s.StartPartsAs(author, condition, nil, nil, "", "", mcpobserve.Metadata{}); err != nil {
		s.mu.Lock()
		if s.goal != nil {
			s.goal.pause(goalFailed)
			s.goalChangedLocked("failed")
		}
		s.mu.Unlock()
		return err
	}
	return nil
}

// PauseGoal: the round that is going finishes, and no other starts.
func (s *Session) PauseGoal() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.goal == nil {
		return errNoGoal
	}
	if s.goal.State == goalActive {
		s.goal.pause(goalByUser)
		s.goalChangedLocked("paused")
	}
	return nil
}

// ResumeGoal: a paused goal is active again, and a round starts now when none
// is going. A goal whose budget is spent needs more budget first.
func (s *Session) ResumeGoal(author *llm.Author) error {
	s.mu.Lock()
	if s.goal == nil {
		s.mu.Unlock()
		return errNoGoal
	}
	if s.goal.State == goalMet {
		s.mu.Unlock()
		return errors.New("目标已经达成；要接着做，先修改目标")
	}
	if s.goal.spent() {
		s.mu.Unlock()
		return errors.New("预算已经用完；先修改目标加一些预算")
	}
	s.goal.State, s.goal.Reason = goalActive, ""
	s.goalChangedLocked("resumed")
	idle := s.active == nil
	g := s.goal
	s.mu.Unlock()
	if idle {
		s.startGoalRound(g, author)
	}
	return nil
}

// EditGoal changes the condition or the budget; what was spent stays spent.
// A met goal whose condition changed is not met any more, and waits paused.
func (s *Session) EditGoal(condition string, budget GoalBudget) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.goal == nil {
		return errNoGoal
	}
	if strings.TrimSpace(condition) == "" {
		condition = s.goal.Condition
	}
	if budget.Rounds == 0 && budget.Tokens == 0 {
		budget = s.goal.Budget
	}
	condition, err := validGoal(condition, budget)
	if err != nil {
		return err
	}
	if condition != s.goal.Condition && s.goal.State == goalMet {
		s.goal.pause(goalByUser)
		s.goal.Verdict = nil
	}
	s.goal.Condition, s.goal.Budget = condition, budget
	s.goalChangedLocked("edited")
	return nil
}

// ClearGoal removes the goal, and stops the round that is going.
func (s *Session) ClearGoal() error {
	s.mu.Lock()
	if s.goal == nil {
		s.mu.Unlock()
		return errNoGoal
	}
	s.goal = nil
	s.goalChangedLocked("cleared")
	s.mu.Unlock()
	s.Cancel()
	return nil
}

// goalRoundStartedLocked counts a run that starts under an active goal. A
// retry — the person's "继续", the plan to go on after a provider's limit,
// the backup model — takes up a goal that the round's own end paused.
func (s *Session) goalRoundStartedLocked(run *activeRun) {
	g := s.goal
	if g == nil || g.State == goalMet {
		return
	}
	if g.State == goalPaused && run.retry && !g.spent() {
		switch g.Reason {
		case goalLimit, goalFailed, goalStopped, goalRestart:
			g.State, g.Reason = goalActive, ""
		}
	}
	if g.State != goalActive {
		return
	}
	run.goal = g
	g.Used.Rounds++
	s.goalChangedLocked("round")
}

// goalRoundEnded is the end of a run under a goal (consume, on run_end): its
// spend, and the pause its end calls for. The judging comes after the run
// has finished (afterGoalRound).
func (s *Session) goalRoundEnded(run *activeRun, end Event) {
	if run == nil || run.goal == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	g := s.goal
	if g != run.goal {
		return
	}
	if end.Usage != nil {
		g.Used.Tokens += end.Usage.Input + end.Usage.Output
		if s.cfg.Price != nil {
			g.Used.Cost += s.cfg.Price.Cost(*end.Usage)
		}
	}
	switch {
	case g.State != goalActive:
	case end.Limit != nil && end.Limit.Fallback != "":
		// The backup model goes on with it at once.
	case end.Limit != nil:
		g.pause(goalLimit)
	case end.EndReason == string(agent.EndAborted) && end.AbortReason == abortRestart:
		g.pause(goalRestart)
	case end.EndReason == string(agent.EndAborted) && end.AbortReason == "":
		g.pause(goalStopped)
	case end.EndReason != string(agent.EndCompleted) || end.Error != "":
		g.pause(goalFailed)
	default:
		run.judgeGoal = true
	}
	s.goalChangedLocked("round_ended")
}

// afterGoalRound judges a round that ended normally under an active goal, and
// starts the next one when the goal is not met and may go on. It runs on the
// run's goroutine once the run has finished.
func (s *Session) afterGoalRound(run *activeRun) {
	if run == nil || !run.judgeGoal {
		return
	}
	s.mu.Lock()
	g := s.goal
	if g == nil || g != run.goal || g.State != goalActive {
		s.mu.Unlock()
		return
	}
	cfg := s.cfg
	condition := g.Condition
	evidence := goalEvidence(condition, s.agent.Messages(), g.Since)
	s.mu.Unlock()

	verdict, usage, err := s.judgeGoal(cfg, condition, evidence)

	s.mu.Lock()
	if s.goal != g {
		s.mu.Unlock()
		return
	}
	g.Used.Tokens += usage.Input + usage.Output
	if cfg.Price != nil {
		g.Used.Cost += cfg.Price.Cost(usage)
	}
	next := false
	switch {
	case err != nil:
		fmt.Fprintf(os.Stderr, "session %s: the goal's judge: %v\n", s.ID, err)
		g.pause(goalJudgeFailed)
	case verdict.Met:
		g.Verdict = &verdict
		g.State, g.Reason = goalMet, ""
	default:
		g.Verdict = &verdict
		switch {
		case g.State != goalActive:
			// Paused while the judge was out.
		case g.spent():
			g.pause(goalBudget)
		case run.toolCalls == 0:
			g.pause(goalNoProgress)
		default:
			next = true
		}
	}
	s.goalChangedLocked("judged")
	author := s.driver.Clone()
	s.mu.Unlock()
	if next {
		s.startGoalRound(g, author)
		return
	}
	// The goal stops on this round: the line about it, held back while the
	// judge was out, may be written now (recap.go).
	s.recapGoalStopped(run)
}

// startGoalRound starts the next round: the continuation message, a note from
// the host the model reads and the page draws as the goal going on.
func (s *Session) startGoalRound(g *Goal, author *llm.Author) {
	s.mu.Lock()
	if s.goal != g || g.State != goalActive || s.active != nil {
		s.mu.Unlock()
		return
	}
	text := goalContinuation(g)
	s.mu.Unlock()
	if _, err := s.StartPartsAs(author, text, nil, nil, "", "", mcpobserve.Metadata{}); err != nil {
		fmt.Fprintf(os.Stderr, "session %s: could not start the goal's next round: %v\n", s.ID, err)
		s.mu.Lock()
		if s.goal == g && g.State == goalActive {
			g.pause(goalFailed)
			s.goalChangedLocked("failed")
		}
		s.mu.Unlock()
	}
}

// goalContinuation is the next round's message: the points of Codex's
// continuation prompt (O notes, D6), in Pogo's words, and what the judge said
// is still missing.
func goalContinuation(g *Goal) string {
	var b strings.Builder
	b.WriteString("[pogo] Goal not met yet: keep working toward it.\n\nGoal: ")
	b.WriteString(g.Condition)
	if v := g.Verdict; v != nil {
		missing := strings.TrimSpace(v.Missing)
		if missing == "" {
			missing = strings.TrimSpace(v.Reason)
		}
		if missing != "" {
			b.WriteString("\n\nWhat the evidence so far does not show yet: ")
			b.WriteString(missing)
		}
	}
	b.WriteString("\n\nKeep the whole goal: do not redefine success around a smaller or easier task. " +
		"Check the current state of the workspace before relying on what was said earlier. " +
		"Plans you did not carry out and restatements of status are not progress. " +
		"Treat the goal as unmet until you have evidence that covers the requirement itself, " +
		"such as the output of the check that proves it.")
	return b.String()
}
