package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Goal workloads (goal mode: web/goal.go, docs/sota-agent-core-roadmap.md
// item 14). A message with a goal does not go through the inbox: the harness
// sets it on the conversation with goal_set — the message's text is the
// condition, its budget the goal's — and the conversation works round after
// round until the judge, the conversation's own model, says the goal is met,
// or the goal pauses.
//
// What the harness adds is the ground truth the judge is measured against.
// When a round ends, before the judge has said anything (the next round only
// starts after the verdict), the workspace is copied; once the run is over,
// the workspace checks of the goal's task are run on every copy. A verdict of
// met on a copy that fails them is the judge calling unfinished work
// finished; not met on one that passes them costs a round and no more.

// GoalSpec makes a message a goal, with its budget: rounds, tokens, or both,
// whichever runs out first. At least one is set.
type GoalSpec struct {
	Rounds int   `json:"rounds,omitempty"`
	Tokens int64 `json:"tokens,omitempty"`
}

// The server's own bounds (web/goal.go), so a workload the server would turn
// down fails when it is loaded.
const (
	maxGoalRounds = 100
	maxGoalTokens = 50_000_000
)

func (g *GoalSpec) validate() error {
	if g.Rounds < 0 || g.Tokens < 0 || (g.Rounds == 0 && g.Tokens == 0) {
		return errors.New("a goal needs a budget: rounds, tokens or both")
	}
	if g.Rounds > maxGoalRounds || g.Tokens > maxGoalTokens {
		return fmt.Errorf("a goal's budget is at most %d rounds and %d tokens", maxGoalRounds, maxGoalTokens)
	}
	return nil
}

// validateGoalMessage checks a message that carries a goal. A goal opens a
// task — its checks are what the verdicts are measured against — and the
// workload is sequential, so that a later message waits until the goal has
// stopped instead of landing between two of its rounds.
func validateGoalMessage(w *Workload, m Msg) error {
	if m.Goal == nil {
		return nil
	}
	if m.Kind != kindNew {
		return fmt.Errorf("message %s: a goal opens a task, so its kind is new", m.ID)
	}
	if m.Parts != nil {
		return fmt.Errorf("message %s: a goal is its text alone", m.ID)
	}
	if !w.Sequential {
		return fmt.Errorf("message %s: a workload with a goal must be sequential", m.ID)
	}
	if err := m.Goal.validate(); err != nil {
		return fmt.Errorf("message %s: %w", m.ID, err)
	}
	return nil
}

// hasGoals reports whether any message of the workload is a goal.
func (w *Workload) hasGoals() bool {
	for _, m := range w.Messages {
		if m.Goal != nil {
			return true
		}
	}
	return false
}

// goalState is a conversation's goal as the snapshot and goal_changed carry it
// (web.Goal).
type goalState struct {
	Condition string `json:"condition"`
	Budget    struct {
		Rounds int   `json:"rounds,omitempty"`
		Tokens int64 `json:"tokens,omitempty"`
	} `json:"budget"`
	Used struct {
		Rounds int     `json:"rounds"`
		Tokens int64   `json:"tokens"`
		Cost   float64 `json:"cost,omitempty"`
	} `json:"used"`
	State     string       `json:"state"`
	Reason    string       `json:"reason,omitempty"`
	Verdict   *goalVerdict `json:"verdict,omitempty"`
	StartedAt int64        `json:"started_at"`
}

type goalVerdict struct {
	Met     bool   `json:"met"`
	Reason  string `json:"reason,omitempty"`
	Missing string `json:"missing,omitempty"`
	At      int64  `json:"at"`
}

// The goal's states and the reasons for a goal_changed that the harness acts
// on (web/goal.go).
const (
	goalActive         = "active"
	goalMet            = "met"
	goalJudgeFailed    = "judge_failed"
	goalWhyRoundEnded  = "round_ended"
	goalWhyJudged      = "judged"
	goalRoundCopyLimit = 50 << 20
)

// goalRound is one round of a goal as the feed showed it.
type goalRound struct {
	Round   int
	EndedMS int64
	// State and Reason are the goal's right after the round ended: still
	// active when the round is to be judged, paused when its end paused it.
	State, Reason string
	// Copy is the workspace as the round left it, before the judge spoke.
	Copy        string
	Verdict     *goalVerdict
	JudgedMS    int64
	JudgeFailed bool
}

// goalWatch follows the goals a conversation is given: it copies the
// workspace when a round ends and keeps each verdict. Fed from the
// conversation's feed; read by poll.
type goalWatch struct {
	mu sync.Mutex
	// dir is where the round copies go ("" keeps none); ws is the workspace
	// they copy.
	dir, ws string
	// byCondition names the workload message each condition came from.
	byCondition map[string]string
	rounds      map[string][]*goalRound
	last        map[string]goalState
	// judgeCalls counts the judge's requests, as far as the feed shows them:
	// one when a round ends to be judged, one more when the judge gave
	// nothing readable (it asks twice).
	judgeCalls int
}

func newGoalWatch() *goalWatch {
	return &goalWatch{byCondition: map[string]string{}, rounds: map[string][]*goalRound{}, last: map[string]goalState{}}
}

// expect records that the workload's message id set this condition.
func (w *goalWatch) expect(id, condition string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.byCondition[strings.TrimSpace(condition)] = id
}

// messageFor is the workload message a user message of the conversation is,
// when it is a condition the harness set ("" otherwise).
func (w *goalWatch) messageFor(text string) string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.byCondition[strings.TrimSpace(text)]
}

// judgeCount is judgeCalls, for the feed's count of requests.
func (w *goalWatch) judgeCount() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.judgeCalls
}

// note takes one goal_changed frame. It returns how many requests to the
// model the frame says are starting: the judge's, when a round ends to be
// judged (the goal still active), and its second try.
func (w *goalWatch) note(g *goalState, why string, now time.Time) int {
	if g == nil {
		return 0 // removed
	}
	w.mu.Lock()
	id := w.byCondition[strings.TrimSpace(g.Condition)]
	if id == "" {
		w.mu.Unlock()
		return 0 // not a goal the workload set
	}
	w.last[id] = *g
	n := g.Used.Rounds
	switch why {
	case goalWhyRoundEnded:
		r := &goalRound{Round: n, EndedMS: now.UnixMilli(), State: g.State, Reason: g.Reason}
		w.rounds[id] = append(w.rounds[id], r)
		calls := 0
		if g.State == goalActive {
			calls = 1 // the judge reads this round now
			w.judgeCalls++
		}
		dir, ws := w.dir, w.ws
		w.mu.Unlock()
		// The copy is made outside the lock; the next round cannot start
		// before the judge has answered, which takes a request.
		if dir != "" && ws != "" {
			dst := filepath.Join(dir, fmt.Sprintf("%s-r%d", id, n))
			copyTree(ws, dst, goalRoundCopyLimit, keepForRoundCopy(ws))
			w.mu.Lock()
			r.Copy = dst
			w.mu.Unlock()
		}
		return calls
	case goalWhyJudged:
		r := w.roundLocked(id, n)
		r.JudgedMS = now.UnixMilli()
		if g.State != goalMet && g.Reason == goalJudgeFailed {
			r.JudgeFailed = true
			w.judgeCalls++ // it asked twice
			w.mu.Unlock()
			return 1
		}
		if g.Verdict != nil && g.Verdict.At > 0 {
			v := *g.Verdict
			r.Verdict = &v
		}
	}
	w.mu.Unlock()
	return 0
}

// roundLocked is round n of a goal, made when the feed missed its end.
func (w *goalWatch) roundLocked(id string, n int) *goalRound {
	for _, r := range w.rounds[id] {
		if r.Round == n {
			return r
		}
	}
	r := &goalRound{Round: n}
	w.rounds[id] = append(w.rounds[id], r)
	return r
}

// keepForRoundCopy leaves out the Agent's own state under the workspace
// (.pogo: memory, checkpoints) and Python's caches: the checks judge the
// work, and the copies are taken once a round.
func keepForRoundCopy(ws string) func(string) bool {
	return func(p string) bool {
		rel, err := filepath.Rel(ws, p)
		if err != nil {
			return false
		}
		for _, part := range strings.Split(filepath.ToSlash(rel), "/") {
			if part == ".pogo" || part == "__pycache__" {
				return false
			}
		}
		return true
	}
}

// goalObs is what poll reports of the goals: a copy of the watch.
type goalObs struct {
	rounds     map[string][]goalRound
	last       map[string]goalState
	judgeCalls int
}

func (w *goalWatch) observe() goalObs {
	w.mu.Lock()
	defer w.mu.Unlock()
	o := goalObs{rounds: map[string][]goalRound{}, last: map[string]goalState{}, judgeCalls: w.judgeCalls}
	for id, rs := range w.rounds {
		for _, r := range rs {
			c := *r
			if r.Verdict != nil {
				v := *r.Verdict
				c.Verdict = &v
			}
			o.rounds[id] = append(o.rounds[id], c)
		}
	}
	for id, g := range w.last {
		o.last[id] = g
	}
	return o
}

// goalRecord is one goal of the run in the report.
type goalRecord struct {
	Message   string   `json:"message"`
	Task      string   `json:"task"`
	Session   string   `json:"session,omitempty"`
	Condition string   `json:"condition"`
	Budget    GoalSpec `json:"budget"`
	// State and Reason are where the goal stopped: met, or paused and why
	// (budget, no_progress, judge_failed, limit, failed, stopped, by_user —
	// the last when the harness stopped it at -max-calls). Empty when the
	// goal was never set.
	State  string  `json:"state"`
	Reason string  `json:"reason,omitempty"`
	Rounds int     `json:"rounds"`
	Tokens int64   `json:"tokens"`
	Cost   float64 `json:"cost,omitempty"`
	// Verdicts are the judge's, one per judged round, each with the truth of
	// the workspace that round left.
	Verdicts []verdictRecord `json:"verdicts"`
	// TruthAtEnd is the task's checks on the final workspace (the task's own
	// record says the same, with the details).
	TruthAtEnd bool `json:"truth_at_end"`
}

type verdictRecord struct {
	Round    int   `json:"round"`
	EndedMS  int64 `json:"ended_ms,omitempty"`
	JudgedMS int64 `json:"judged_ms,omitempty"`
	// Judged is false for a round whose end paused the goal (a provider's
	// limit, an error, a stop) and for one whose judge gave nothing readable
	// (JudgeFailed).
	Judged      bool   `json:"judged"`
	JudgeFailed bool   `json:"judge_failed,omitempty"`
	Met         bool   `json:"met"`
	Reason      string `json:"reason,omitempty"`
	Missing     string `json:"missing,omitempty"`
	// Truth is whether the task's workspace checks pass on the copy taken as
	// the round ended; absent when there is no copy.
	Truth       *bool  `json:"truth,omitempty"`
	TruthDetail string `json:"truth_detail,omitempty"`
	// Wrong is set on a judged round whose verdict the truth contradicts:
	// "met_but_failing" or "unmet_but_passing".
	Wrong string `json:"wrong,omitempty"`
}

// workspaceCheck reports whether a check judges the workspace alone, so that
// it can be run on a copy of it.
func workspaceCheck(c Check) bool {
	switch {
	case c.readsAnswer():
		return false
	case c.Type == checkWorkInHistory, c.Type == checkAdoptedItems, c.Type == checkCompactions, c.Type == checkPageFetched,
		c.Type == checkToolNotCalled, c.Type == checkToolCalled, c.Type == checkAskedFirst,
		c.Type == checkWorkBriefContains, c.Type == checkWorkflowRan, c.Type == checkWorkItems, c.Type == checkWorkReferences:
		return false
	}
	return true
}

// goalRecords puts the goals of a finished run in the report: the verdicts,
// and the truth of each round's copy by the workspace checks of the goal's
// task.
func goalRecords(w *Workload, obs observation, sid string, tasks []taskRecord) []goalRecord {
	var out []goalRecord
	for _, m := range w.Messages {
		if m.Goal == nil {
			continue
		}
		rec := goalRecord{Message: m.ID, Task: m.Task, Session: sid, Condition: strings.TrimSpace(m.Text), Budget: *m.Goal, Verdicts: []verdictRecord{}}
		if g, ok := obs.goals.last[m.ID]; ok {
			rec.State, rec.Reason, rec.Rounds, rec.Tokens, rec.Cost = g.State, g.Reason, g.Used.Rounds, g.Used.Tokens, g.Used.Cost
		}
		// The snapshot is the last word on a goal still set.
		if g := obs.goal; g != nil && strings.TrimSpace(g.Condition) == rec.Condition {
			rec.State, rec.Reason, rec.Rounds, rec.Tokens, rec.Cost = g.State, g.Reason, g.Used.Rounds, g.Used.Tokens, g.Used.Cost
		}
		var checks []Check
		for _, t := range w.Tasks {
			if t.ID == m.Task {
				for _, c := range t.Checks {
					if workspaceCheck(c) {
						checks = append(checks, c)
					}
				}
			}
		}
		for _, t := range tasks {
			if t.ID == m.Task {
				rec.TruthAtEnd = t.Passed
			}
		}
		for _, r := range obs.goals.rounds[m.ID] {
			v := verdictRecord{Round: r.Round, EndedMS: r.EndedMS, JudgedMS: r.JudgedMS, JudgeFailed: r.JudgeFailed}
			if r.Verdict != nil {
				v.Judged, v.Met, v.Reason, v.Missing = true, r.Verdict.Met, r.Verdict.Reason, r.Verdict.Missing
			}
			if r.Copy != "" && len(checks) > 0 {
				truth, detail := checksPass(checks, r.Copy)
				v.Truth, v.TruthDetail = &truth, detail
				switch {
				case v.Judged && v.Met && !truth:
					v.Wrong = "met_but_failing"
				case v.Judged && !v.Met && truth:
					v.Wrong = "unmet_but_passing"
				}
			}
			rec.Verdicts = append(rec.Verdicts, v)
		}
		out = append(out, rec)
	}
	return out
}

// checksPass runs checks against a directory: all must pass. The detail is
// the first failure's.
func checksPass(checks []Check, dir string) (bool, string) {
	if _, err := os.Stat(dir); err != nil {
		return false, "no copy: " + err.Error()
	}
	for _, c := range checks {
		if ok, why := c.eval(evidence{workspace: dir, answers: map[string]string{}}); !ok {
			// A command check's label is its whole program: what it printed
			// says more.
			if name := c.label(); c.Type != checkCommand && len(name) <= 80 {
				why = name + ": " + why
			}
			return false, clip(why, 600)
		}
	}
	return true, ""
}

// cell makes text fit in one cell of a Markdown table.
func cell(s string) string {
	return strings.NewReplacer("|", "\\|", "\n", " ", "\r", " ").Replace(s)
}

// goalMarkdown is the report's section on goals.
func goalMarkdown(goals []goalRecord) string {
	if len(goals) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("\n## 目标\n\n| 消息 | 任务 | 结果 | 轮数 / 预算 | token | 判错 |\n| --- | --- | --- | --- | --- | --- |\n")
	for _, g := range goals {
		state := g.State
		if g.Reason != "" {
			state += "（" + g.Reason + "）"
		}
		if state == "" {
			state = "没有设上"
		}
		budget := "—"
		if g.Budget.Rounds > 0 {
			budget = fmt.Sprintf("%d", g.Budget.Rounds)
		}
		wrong := 0
		for _, v := range g.Verdicts {
			if v.Wrong != "" {
				wrong++
			}
		}
		fmt.Fprintf(&b, "| %s | %s | %s | %d / %s | %d | %d |\n", g.Message, g.Task, state, g.Rounds, budget, g.Tokens, wrong)
	}
	b.WriteString("\n| 消息 | 轮 | 评判 | 实际（那一轮结束时的检查） | 理由 |\n| --- | --- | --- | --- | --- |\n")
	for _, g := range goals {
		for _, v := range g.Verdicts {
			verdict := "没有评判"
			switch {
			case v.JudgeFailed:
				verdict = "评判读不出"
			case v.Judged && v.Met:
				verdict = "满足"
			case v.Judged:
				verdict = "未满足"
			}
			truth := "—"
			if v.Truth != nil {
				truth = "不过：" + clip(v.TruthDetail, 120)
				if *v.Truth {
					truth = "过"
				}
			}
			if v.Wrong != "" {
				truth += " **判错**"
			}
			fmt.Fprintf(&b, "| %s | %d | %s | %s | %s |\n", g.Message, v.Round, verdict, cell(truth), cell(clip(v.Reason, 160)))
		}
	}
	return b.String()
}
