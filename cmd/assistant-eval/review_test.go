package main

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestReviewStatsOf(t *testing.T) {
	if got := reviewStatsOf(nil); got != nil {
		t.Errorf("no rounds = %+v, want nothing in the report", got)
	}
	got := reviewStatsOf([]reviewRound{
		{RunID: "a", Round: 1, State: "needs_work", Files: 2, DurationMS: 4000},
		{RunID: "a", Round: 2, State: "passed", Files: 1, DurationMS: 2000},
		{RunID: "b", Round: 1, State: "passed", Files: 1, DurationMS: 1000},
		{RunID: "c", Round: 1, State: "failed", Files: 1, DurationMS: 500},
		{RunID: "d", Round: 1, State: "needs_work", Files: 3, DurationMS: 3000},
		{RunID: "d", Round: 2, State: "needs_work", Files: 1, DurationMS: 1500},
	})
	want := reviewStats{Rounds: 6, Passed: 2, NeedsWork: 3, Failed: 1, RunsReviewed: 4, RunsSentBack: 2, RunsPassedAfter: 1, DurationMS: 12000}
	if got == nil {
		t.Fatal("no stats")
	}
	list := got.List
	got.List = nil
	if !reflect.DeepEqual(*got, want) || len(list) != 6 {
		t.Errorf("stats = %+v (%d rounds listed), want %+v", *got, len(list), want)
	}
}

// The reviewer's rounds are read off the feed: a frame that ends a round is
// counted once, under the run it belongs to, and the frame that starts one is
// not a round.
func TestFeedCountsReviewRounds(t *testing.T) {
	target := newStudioTarget(nil, "")
	current := ""
	frame := func(event string, v map[string]any) {
		raw, _ := json.Marshal(v)
		target.feed(event, raw, &current)
	}
	frame("run_start", map[string]any{"seq": 1, "run_id": "r1"})
	frame("review", map[string]any{"seq": 5, "review": map[string]any{"round": 1, "state": "started", "files": 2}})
	frame("review", map[string]any{"seq": 6, "review": map[string]any{"round": 1, "state": "needs_work", "files": 2, "findings": "- x", "duration_ms": 4100}})
	// The feed is resumed from a cursor; a frame seen twice is one round.
	frame("review", map[string]any{"seq": 6, "review": map[string]any{"round": 1, "state": "needs_work", "files": 2, "findings": "- x", "duration_ms": 4100}})
	frame("review", map[string]any{"seq": 9, "review": map[string]any{"round": 2, "state": "started", "files": 1}})
	frame("review", map[string]any{"seq": 10, "review": map[string]any{"round": 2, "state": "passed", "files": 1, "duration_ms": 900}})
	frame("run_end", map[string]any{"seq": 11, "end_reason": "completed"})
	frame("run_start", map[string]any{"seq": 12, "run_id": "r2"})
	frame("review", map[string]any{"seq": 15, "review": map[string]any{"round": 1, "state": "failed", "files": 1, "error": "timeout", "duration_ms": 30000}})

	want := []reviewRound{
		{RunID: "r1", Round: 1, State: "needs_work", Files: 2, DurationMS: 4100},
		{RunID: "r1", Round: 2, State: "passed", Files: 1, DurationMS: 900},
		{RunID: "r2", Round: 1, State: "failed", Files: 1, DurationMS: 30000},
	}
	if len(target.reviews) != len(want) {
		t.Fatalf("rounds = %+v, want %+v", target.reviews, want)
	}
	for i := range want {
		if target.reviews[i] != want[i] {
			t.Errorf("round %d = %+v, want %+v", i+1, target.reviews[i], want[i])
		}
	}
	if target.runs["r1"] != "completed" {
		t.Errorf("run boundaries are no longer followed: %v", target.runs)
	}
}

func TestReportShowsTheReviewersRounds(t *testing.T) {
	r := runOf(1, []string{"T1"}, map[string][]bool{"T1": {true}})
	if md := r.markdown(); strings.Contains(md, "评审") {
		t.Errorf("a run without the reviewer speaks of one:\n%s", md)
	}
	r.Reviews = reviewStatsOf([]reviewRound{
		{RunID: "a", Round: 1, State: "needs_work", DurationMS: 41000},
		{RunID: "a", Round: 2, State: "passed", DurationMS: 20000},
		{RunID: "b", Round: 1, State: "failed", DurationMS: 1000},
	})
	md := r.markdown()
	for _, want := range []string{
		"| 评审：轮数 / 通过 / 有意见 / 没有结论 | 3 / 1 / 1 / 1 |",
		"| 评审过的运行 / 被退回 / 退回后第二轮通过；评审合计耗时 | 2 / 1 / 1；1m2s |",
	} {
		if !strings.Contains(md, want) {
			t.Errorf("report.md lacks %q:\n%s", want, md)
		}
	}
}

// In a dry run the scripted model passes whatever it is asked to review, so
// that the reviewer's whole path is walked without a real model.
func TestFakeProviderPassesAReview(t *testing.T) {
	var req fakeRequest
	raw := `{"messages":[{"role":"system","content":"You are a reviewer. Someone else has just changed files to do what a user asked."},` +
		`{"role":"user","content":"The user asked:\n\n<request>\n写到 notes/a.md\n</request>"}],"tools":[{"function":{"name":"read"}}]}`
	if err := json.Unmarshal([]byte(raw), &req); err != nil {
		t.Fatal(err)
	}
	if text, path, _ := decideFake(req); text != "PASS" || path != "" {
		t.Errorf("the scripted reviewer answered %q (path %q), want PASS", text, path)
	}
}
