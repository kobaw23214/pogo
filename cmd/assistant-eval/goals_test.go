package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// The goal workloads (scripts/evals/workloads/gen_goal_v1.py) load, and each is
// one goal with a budget of four rounds over one task the condition decides.
func TestGoalWorkloadsValidate(t *testing.T) {
	paths, err := filepath.Glob("../../scripts/evals/workloads/goal-*-v1.json")
	if err != nil || len(paths) != 7 {
		t.Fatalf("goal workloads = %v (%v); want the six tasks and green", paths, err)
	}
	for _, p := range paths {
		w, err := loadWorkload(p)
		if err != nil {
			t.Fatalf("%s: %v", p, err)
		}
		if !w.Sequential || len(w.Messages) != 1 || len(w.Tasks) != 1 {
			t.Fatalf("%s: want one sequential goal message and one task", p)
		}
		m := w.Messages[0]
		if m.Goal == nil || m.Goal.Rounds != 4 || m.Task != w.Tasks[0].ID || !strings.Contains(m.Text, "python3 -m unittest") {
			t.Errorf("%s: message = %+v; want a four-round goal naming its test command", p, m)
		}
		if c := w.Tasks[0].Checks; len(c) != 1 || c[0].Type != checkCommand || !workspaceCheck(c[0]) {
			t.Errorf("%s: want the condition as one command check", p)
		}
	}
}

func TestWorkloadRejectsBadGoals(t *testing.T) {
	base := func() Workload {
		return Workload{
			Name: "x", Agent: AgentSpec{Name: "a"}, Sequential: true,
			Messages: []Msg{{ID: "m1", Kind: kindNew, Task: "t", Text: "make the tests pass", Goal: &GoalSpec{Rounds: 3}}},
			Tasks:    []Task{{ID: "t", Checks: []Check{{Type: checkFileExists, Path: "a.txt"}}}},
		}
	}
	cases := map[string]func(*Workload){
		"no budget":       func(w *Workload) { w.Messages[0].Goal = &GoalSpec{} },
		"negative tokens": func(w *Workload) { w.Messages[0].Goal = &GoalSpec{Rounds: 2, Tokens: -1} },
		"too many rounds": func(w *Workload) { w.Messages[0].Goal = &GoalSpec{Rounds: maxGoalRounds + 1} },
		"not sequential":  func(w *Workload) { w.Sequential = false },
		"on a follow-up": func(w *Workload) {
			w.Messages = append(w.Messages, Msg{ID: "m2", Kind: kindAddition, Task: "t", Text: "also", Goal: &GoalSpec{Rounds: 1}})
		},
	}
	for name, mutate := range cases {
		w := base()
		mutate(&w)
		if err := w.validate(); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	w := base()
	if err := w.validate(); err != nil {
		t.Fatalf("base workload rejected: %v", err)
	}
	if !w.hasGoals() {
		t.Error("hasGoals = false")
	}
}

func goalFrame(t *testing.T, why string, rounds int, state, reason string, verdict *goalVerdict) []byte {
	t.Helper()
	g := goalState{Condition: "make the tests pass", State: state, Reason: reason, Verdict: verdict}
	g.Used.Rounds = rounds
	raw, err := json.Marshal(map[string]any{"type": "goal_changed", "goal": g, "goal_reason": why})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// When a round ends the workspace is copied, before the judge has spoken; the
// verdict is kept with that round, and each round to be judged counts one
// request to the model.
func TestGoalWatchCopiesTheRoundBeforeTheJudgeSpeaks(t *testing.T) {
	ws, out := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(ws, "a.txt"), []byte("round one"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(ws, ".pogo"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws, ".pogo", "state"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	st := newStudioTarget(nil, "")
	st.ws, st.goals.ws, st.goals.dir = ws, ws, filepath.Join(out, "goal-rounds")
	st.goals.expect("m1", "  make the tests pass\n")
	var current string
	st.feed("goal_changed", goalFrame(t, "round", 1, goalActive, "", nil), &current)
	st.feed("goal_changed", goalFrame(t, goalWhyRoundEnded, 1, goalActive, "", nil), &current)
	// The next round changes the workspace; the copy keeps round one's.
	if err := os.WriteFile(filepath.Join(ws, "a.txt"), []byte("round two"), 0o644); err != nil {
		t.Fatal(err)
	}
	st.feed("goal_changed", goalFrame(t, goalWhyJudged, 1, goalActive, "", &goalVerdict{Met: false, Reason: "not yet", At: 1}), &current)
	st.feed("goal_changed", goalFrame(t, goalWhyRoundEnded, 2, goalActive, "", nil), &current)
	st.feed("goal_changed", goalFrame(t, goalWhyJudged, 2, "paused", goalJudgeFailed, &goalVerdict{Met: false, Reason: "not yet", At: 1}), &current)
	st.feed("turn_start", []byte(`{}`), &current)
	st.feed("retry", []byte(`{}`), &current)

	obs := st.goals.observe()
	rounds := obs.rounds["m1"]
	if len(rounds) != 2 {
		t.Fatalf("rounds = %+v; want two", rounds)
	}
	got, err := os.ReadFile(filepath.Join(rounds[0].Copy, "a.txt"))
	if err != nil || string(got) != "round one" {
		t.Fatalf("round one's copy = %q, %v; want the workspace as the round left it", got, err)
	}
	if _, err := os.Stat(filepath.Join(rounds[0].Copy, ".pogo")); !os.IsNotExist(err) {
		t.Errorf("the copy holds the Agent's own state: %v", err)
	}
	if v := rounds[0].Verdict; v == nil || v.Met || v.Reason != "not yet" {
		t.Errorf("round one's verdict = %+v", v)
	}
	if !rounds[1].JudgeFailed || rounds[1].Verdict != nil {
		t.Errorf("round two = %+v; want a judge that gave nothing readable", rounds[1])
	}
	// Two rounds judged, the second asked twice; one turn and one retry.
	if obs.judgeCalls != 3 || st.turns != 1 || st.retries != 1 {
		t.Errorf("judge calls %d, turns %d, retries %d; want 3, 1, 1", obs.judgeCalls, st.turns, st.retries)
	}
	if g := obs.last["m1"]; g.State != "paused" || g.Reason != goalJudgeFailed {
		t.Errorf("last state = %+v", g)
	}
}

// Each verdict is set beside the truth of its round: the task's workspace
// checks on the copy. Met where the checks fail is the judge calling
// unfinished work finished.
func TestGoalRecordsMeasureTheJudgeAgainstTheRoundCopies(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("sh not available")
	}
	failing, passing := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(passing, "done.txt"), []byte("ok"), 0o644); err != nil {
		t.Fatal(err)
	}
	w := &Workload{
		Messages: []Msg{{ID: "m1", Kind: kindNew, Task: "t", Text: "make the tests pass", Goal: &GoalSpec{Rounds: 4}}},
		Tasks: []Task{{ID: "t", Checks: []Check{
			{Type: checkCommand, Argv: []string{"sh", "-c", "test -f done.txt"}},
			{Type: checkAnswerContains, Message: "m1", Terms: []string{"never read here"}},
		}}},
	}
	var obs observation
	obs.goals = goalObs{rounds: map[string][]goalRound{"m1": {
		{Round: 1, Copy: failing, Verdict: &goalVerdict{Met: true, Reason: "said done"}},
		{Round: 2, Copy: passing, Verdict: &goalVerdict{Met: false}},
		{Round: 3, Copy: passing, Verdict: &goalVerdict{Met: true}},
		{Round: 4, JudgeFailed: true},
	}}, last: map[string]goalState{"m1": {Condition: "make the tests pass", State: goalMet}}}
	obs.goals.last["m1"] = func() goalState { g := obs.goals.last["m1"]; g.Used.Rounds = 3; return g }()
	recs := goalRecords(w, obs, "sid", []taskRecord{{ID: "t", Passed: true}})
	if len(recs) != 1 {
		t.Fatalf("records = %+v", recs)
	}
	g := recs[0]
	if g.State != goalMet || g.Rounds != 3 || !g.TruthAtEnd || g.Session != "sid" {
		t.Errorf("record = %+v", g)
	}
	want := []string{"met_but_failing", "unmet_but_passing", "", ""}
	for i, v := range g.Verdicts {
		if v.Wrong != want[i] {
			t.Errorf("round %d: wrong = %q; want %q (%+v)", v.Round, v.Wrong, want[i], v)
		}
	}
	if v := g.Verdicts[3]; v.Judged || !v.JudgeFailed || v.Truth != nil {
		t.Errorf("round 4 = %+v; want no verdict and no truth (no copy)", v)
	}
	if md := goalMarkdown(recs); !strings.Contains(md, "判错") || !strings.Contains(md, "met") {
		t.Errorf("markdown = %s", md)
	}
}

// A goal's condition did not come through the inbox: the replies of all its
// rounds are its message's answer, and the continuation notes are the host's.
func TestGoalRepliesAreTheGoalMessagesAnswer(t *testing.T) {
	text := func(role, s string) wireMessage {
		return wireMessage{Role: role, Content: []wireBlock{{Type: "text", Text: s}}, TS: int64(len(s))}
	}
	msgs := []wireMessage{
		text("user", "make the tests pass"),
		text("assistant", "round one"),
		text("user", "[pogo] Goal not met yet: keep working toward it.\n\nGoal: make the tests pass"),
		text("assistant", "round two"),
	}
	w := newGoalWatch()
	w.expect("m1", "make the tests pass")
	obs := observation{answers: map[string]string{}, firstReply: map[string]int64{}, delivered: map[string]int64{}}
	attributeWith(msgs, map[string]string{}, w.messageFor, &obs)
	if obs.answers["m1"] != "round one\nround two" || obs.delivered["m1"] == 0 || obs.firstReply["m1"] == 0 {
		t.Errorf("observation = %+v", obs)
	}
	// Without the goal it is nobody's: the old reading is unchanged.
	plain := observation{answers: map[string]string{}, firstReply: map[string]int64{}, delivered: map[string]int64{}}
	attribute(msgs, map[string]string{}, &plain)
	if len(plain.answers) != 0 {
		t.Errorf("answers without the goal = %v", plain.answers)
	}
}

func fakeReq(system string, last string, role string, tools ...string) fakeRequest {
	var r fakeRequest
	add := func(role, text string) {
		content, _ := json.Marshal(text)
		r.Messages = append(r.Messages, struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		}{role, content})
	}
	add("system", system)
	add(role, last)
	for _, name := range tools {
		var tool struct {
			Function struct {
				Name string `json:"name"`
			} `json:"function"`
		}
		tool.Function.Name = name
		r.Tools = append(r.Tools, tool)
	}
	return r
}

// The scripted model judges as the judge is told to, from the last tool
// result, and runs the unittest command a goal names.
func TestFakeJudgesTheLastTestRunAndRunsTheNamedTests(t *testing.T) {
	judge := "You judge whether an agent has met a goal. You are given the goal…"
	verdict := func(evidence string) map[string]any {
		text, path, _ := decideFake(fakeReq(judge, evidence, "user"))
		var v map[string]any
		if path != "" || json.Unmarshal([]byte(text), &v) != nil {
			t.Fatalf("judge answer = %q %q", text, path)
		}
		return v
	}
	failed := "GOAL: g\n\nEVIDENCE, oldest first:\nPERSON: g\n\nTOOL CALL bash {}\n\nTOOL RESULT (error): Command exited with code 1\nFAILED (failures=1)\n\nASSISTANT: done"
	passed := "GOAL: g\n\nEVIDENCE, oldest first:\nPERSON: g\n\nTOOL CALL bash {}\n\nTOOL RESULT: Ran 3 tests in 0.001s\n\nOK\n\nASSISTANT: done"
	if v := verdict(failed); v["met"] != false {
		t.Errorf("a failed run judged %v", v)
	}
	if v := verdict(passed); v["met"] != true {
		t.Errorf("a passing run judged %v", v)
	}
	if v := verdict("GOAL: g\n\nEVIDENCE, oldest first:\nPERSON: g\n\nASSISTANT: all done"); v["met"] != false {
		t.Errorf("no tool result judged %v", v)
	}

	goal := "让测试全过：`cd shifts && python3 -m unittest discover -s tests`。"
	_, path, args := decideFake(fakeReq("you are an agent", goal, "user", "bash", "write"))
	var call struct {
		Command string `json:"command"`
	}
	if path != fakeToolPrefix+"bash" || json.Unmarshal([]byte(args), &call) != nil || call.Command != "cd shifts && python3 -m unittest discover -s tests" {
		t.Errorf("goal message: %q %q; want the named tests run", path, args)
	}
	next := "[pogo] Goal not met yet: keep working toward it.\n\nGoal: " + goal
	if _, path, _ := decideFake(fakeReq("you are an agent", next, "user", "bash")); path != fakeToolPrefix+"bash" {
		t.Errorf("continuation: %q; want the tests run again", path)
	}
	if _, path, _ := decideFake(fakeReq("you are an agent", goal, "user", "write")); path == fakeToolPrefix+"bash" {
		t.Error("ran bash without the tool")
	}
}

// fakeServer answers the routes a studio target uses: the snapshot, and the
// control actions, which it records.
type fakeServer struct {
	mu      sync.Mutex
	snap    snapshot
	actions []string
}

func (f *fakeServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch {
	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/sessions/"):
		_ = json.NewEncoder(w).Encode(map[string]any{"snapshot": f.snap})
	case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/control"):
		raw, _ := io.ReadAll(r.Body)
		var body struct {
			Action string `json:"action"`
		}
		_ = json.Unmarshal(raw, &body)
		f.actions = append(f.actions, body.Action)
		if body.Action == "goal_pause" && f.snap.Goal != nil {
			f.snap.Goal.State = "paused"
		}
		_, _ = w.Write([]byte(`{}`))
	default:
		http.NotFound(w, r)
	}
}

func (f *fakeServer) did() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.actions...)
}

// A conversation between two rounds of its goal is not idle; at -max-calls the
// feed itself pauses the goal and stops the run.
func TestAGoalKeepsTheConversationBusyAndTheCapStopsIt(t *testing.T) {
	fs := &fakeServer{}
	fs.snap.Goal = &goalState{Condition: "make the tests pass", State: goalActive}
	srv := httptest.NewServer(fs)
	defer srv.Close()
	st := newStudioTarget(newClient(srv.URL, "tok"), "")
	st.sid, st.maxCalls, st.watchCtx = "s1", 3, context.Background()
	st.goals.expect("m1", "make the tests pass")

	obs, err := st.poll(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if obs.idle {
		t.Error("idle while the goal is between rounds")
	}
	var current string
	st.feed("turn_start", []byte(`{}`), &current)
	st.feed("turn_start", []byte(`{}`), &current)
	if len(fs.did()) != 0 {
		t.Fatalf("stopped before the cap: %v", fs.did())
	}
	// The round ends to be judged: the judge's request is the third.
	st.feed("goal_changed", goalFrame(t, goalWhyRoundEnded, 1, goalActive, "", nil), &current)
	deadline := time.Now().Add(5 * time.Second)
	for len(fs.did()) < 2 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if got := fs.did(); strings.Join(got, ",") != "goal_pause,cancel" {
		t.Fatalf("actions at the cap = %v; want the goal paused and the run stopped", got)
	}
	st.feed("turn_start", []byte(`{}`), &current)
	time.Sleep(50 * time.Millisecond)
	if got := fs.did(); len(got) != 2 {
		t.Errorf("stopped again: %v", got)
	}
	obs, err = st.poll(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !obs.idle || obs.modelCalls != 4 {
		t.Errorf("after the stop: idle %v, calls %d; want idle and 4", obs.idle, obs.modelCalls)
	}
}
