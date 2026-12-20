package web

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/yosukeno/pogo/llm"
)

// waitGoal reads the stream until a goal_changed whose goal satisfies ok,
// across as many runs as it takes.
func waitGoal(t *testing.T, s *sseStream, ok func(*Goal) bool) *Goal {
	t.Helper()
	deadline := time.After(20 * time.Second)
	for {
		select {
		case e, open := <-s.frames:
			if !open {
				t.Fatal("stream ended before the goal got there")
			}
			if e.Type == EvGoalChanged && ok(e.Goal) {
				return e.Goal
			}
		case <-deadline:
			t.Fatal("timed out waiting for the goal")
		}
	}
}

func setGoal(t *testing.T, h *harness, sid, condition string, rounds int) {
	t.Helper()
	h.post("/api/sessions/"+sid+"/control",
		fmt.Sprintf(`{"action":"goal_set","condition":%q,"goal_rounds":%d}`, condition, rounds), http.StatusOK)
}

const readNotes = `{"path":"notes.md"}`

// A goal goes on round after round until the judge, reading what the
// conversation showed, says it is met; the next round's message tells the
// model what is still missing.
func TestAGoalGoesOnUntilTheJudgeSaysItIsMet(t *testing.T) {
	h := newHarness(t, scriptedTurns(
		toolTurn("read", readNotes), textTurn("看过了，还没写"),
		textTurn(`{"met": false, "reason": "notes.md 还不存在", "missing": "写出 notes.md"}`),
		toolTurn("read", readNotes), textTurn("写好了"),
		textTurn(`{"met": true, "reason": "读到了 notes.md"}`),
	))
	sid := h.createSession()
	s := h.stream(sid, "")
	defer s.close()
	setGoal(t, h, sid, "写出 notes.md", 5)

	met := waitGoal(t, s, func(g *Goal) bool { return g != nil && g.State == goalMet })
	if met.Used.Rounds != 2 || met.Verdict == nil || !met.Verdict.Met {
		t.Fatalf("goal = %+v; want met after two rounds", met)
	}
	waitIdle(t, h, sid)
	if h.calls() != 6 {
		t.Errorf("model calls = %d; want two rounds of two and two judgements", h.calls())
	}
	var nudge string
	for _, m := range h.session(sid).store.Messages("") {
		if m.Role == llm.RoleUser && strings.HasPrefix(m.Text(), "[pogo] Goal not met yet") {
			nudge = m.Text()
		}
	}
	if !strings.Contains(nudge, "写出 notes.md") {
		t.Errorf("the second round's message = %q; want it to carry what is missing", nudge)
	}
	if snap := h.session(sid).Hub().Snapshot(); snap.Goal == nil || snap.Goal.State != goalMet {
		t.Errorf("snapshot goal = %+v; want met", snap.Goal)
	}
}

// A goal pauses, and stays, when its budget is spent, when a round did
// nothing, or when the judge's answer cannot be read.
func TestAGoalPausesWithoutBeingCleared(t *testing.T) {
	notMet := textTurn(`{"met": false, "reason": "还没好", "missing": "测试"}`)
	for _, tc := range []struct {
		name   string
		turns  []llm.Response
		rounds int
		reason string
		calls  int
	}{
		{"the budget is spent", []llm.Response{toolTurn("read", readNotes), textTurn("做了一点"), notMet}, 1, goalBudget, 3},
		{"a round did nothing", []llm.Response{textTurn("我想想"), notMet}, 5, goalNoProgress, 2},
		{"the judge cannot be read", []llm.Response{toolTurn("read", readNotes), textTurn("做了一点"), textTurn("嗯"), textTurn("还是不知道")}, 5, goalJudgeFailed, 4},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t, scriptedTurns(tc.turns...))
			sid := h.createSession()
			s := h.stream(sid, "")
			defer s.close()
			setGoal(t, h, sid, "让测试全过", tc.rounds)
			g := waitGoal(t, s, func(g *Goal) bool { return g != nil && g.State == goalPaused })
			if g.Reason != tc.reason {
				t.Fatalf("goal = %+v; want paused for %s", g, tc.reason)
			}
			waitIdle(t, h, sid)
			time.Sleep(100 * time.Millisecond)
			if h.calls() != tc.calls {
				t.Errorf("model calls = %d; want %d", h.calls(), tc.calls)
			}
			if snap := h.session(sid).Hub().Snapshot(); snap.Goal == nil || snap.Goal.State != goalPaused {
				t.Errorf("snapshot goal = %+v; want it kept, paused", snap.Goal)
			}
		})
	}
}

// The person pauses, edits, resumes and removes a goal; a goal needs a budget,
// and a conversation that is running cannot take one.
func TestAPersonPausesEditsResumesAndRemovesAGoal(t *testing.T) {
	notMet := textTurn(`{"met": false, "reason": "还没好", "missing": "测试"}`)
	h := newHarness(t, scriptedTurns(
		toolTurn("read", readNotes), textTurn("做了一点"), notMet,
		toolTurn("read", readNotes), textTurn("又做了一点"), notMet,
	))
	sid := h.createSession()
	s := h.stream(sid, "")
	defer s.close()
	h.post("/api/sessions/"+sid+"/control", `{"action":"goal_set","condition":"让测试全过"}`, http.StatusBadRequest)
	setGoal(t, h, sid, "让测试全过", 1)
	waitGoal(t, s, func(g *Goal) bool { return g != nil && g.State == goalPaused && g.Reason == goalBudget })
	waitIdle(t, h, sid)

	h.post("/api/sessions/"+sid+"/control", `{"action":"goal_resume"}`, http.StatusBadRequest)
	h.post("/api/sessions/"+sid+"/control", `{"action":"goal_edit","goal_rounds":2}`, http.StatusOK)
	h.post("/api/sessions/"+sid+"/control", `{"action":"goal_resume"}`, http.StatusOK)
	g := waitGoal(t, s, func(g *Goal) bool { return g != nil && g.State == goalPaused && g.Used.Rounds == 2 })
	if g.Reason != goalBudget || g.Budget.Rounds != 2 {
		t.Fatalf("goal = %+v; want the second round spent and the goal paused again", g)
	}
	waitIdle(t, h, sid)
	h.post("/api/sessions/"+sid+"/control", `{"action":"goal_clear"}`, http.StatusOK)
	waitGoal(t, s, func(g *Goal) bool { return g == nil })
	if snap := h.session(sid).Hub().Snapshot(); snap.Goal != nil {
		t.Errorf("snapshot goal = %+v; want none", snap.Goal)
	}
	h.post("/api/sessions/"+sid+"/control", `{"action":"goal_pause"}`, http.StatusBadRequest)
}

// A goal outlives a restart; one whose round the restart cut off comes back
// paused, for the person to go on.
func TestAGoalCutOffByARestartComesBackPaused(t *testing.T) {
	dir := t.TempDir()
	h := newHarness(t, nil, holdFirstReply, func(c *Config) { c.SessionDir = dir })
	sid := h.createSession()
	s := h.stream(sid, "")
	setGoal(t, h, sid, "整理 docs", 3)
	s.wait(t, EvToken)
	h.mgr.Close()
	s.close()

	h2 := newHarness(t, scriptedTurns(textTurn("unused")), func(c *Config) { c.SessionDir = dir })
	g := h2.session(sid).Hub().Snapshot().Goal
	if g == nil || g.State != goalPaused || g.Reason != goalRestart || g.Condition != "整理 docs" || g.Used.Rounds != 1 {
		t.Fatalf("after the restart, goal = %+v; want it paused for the restart", g)
	}
}
