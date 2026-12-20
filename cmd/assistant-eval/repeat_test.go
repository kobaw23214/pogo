package main

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// runOf builds one run's report from the verdict of every check. checks maps
// a task to its checks' results, in order; the tasks are listed as given.
func runOf(index int, tasks []string, checks map[string][]bool) *report {
	r := &report{
		Label: "build", Target: "studio-session", Workload: "w", ChecksVersion: 2, Model: "m",
		PogoSHA256: "aaaaaaaaaaaaaaaaaaaa", ServerArgs: []string{"-web", "-listen", fmt.Sprintf("127.0.0.1:%d", 4000+index), "-followups=false"},
		TimeoutMS: 45 * 60 * 1000, Run: index, Repeat: 3, Parallel: 1, Speed: 1, Outcome: "settled",
	}
	for _, id := range tasks {
		t := taskRecord{ID: id, Title: "title of " + id, Category: "work", Passed: true}
		for j, ok := range checks[id] {
			t.Checks = append(t.Checks, checkRecord{Label: fmt.Sprintf("%s-check-%d", id, j+1), Passed: ok})
			t.Passed = t.Passed && ok
		}
		r.Tasks = append(r.Tasks, t)
	}
	return r
}

func near(a, b float64) bool { return math.Abs(a-b) < 1e-9 }

func TestPassK(t *testing.T) {
	for _, tc := range []struct {
		c, n, k int
		want    float64
	}{
		{3, 3, 1, 1}, {3, 3, 3, 1},
		{2, 3, 1, 2.0 / 3}, {2, 3, 2, 1.0 / 3}, {2, 3, 3, 0},
		{1, 3, 1, 1.0 / 3}, {1, 3, 2, 0},
		{0, 3, 1, 0},
		{2, 2, 3, 0}, // more runs asked of it than were made
		{4, 5, 2, 6.0 / 10},
	} {
		if got := passK(tc.c, tc.n, tc.k); !near(got, tc.want) {
			t.Errorf("passK(%d of %d, k=%d) = %v, want %v", tc.c, tc.n, tc.k, got, tc.want)
		}
	}
}

func TestAggregateRunsCountsEveryCheckAcrossRuns(t *testing.T) {
	tasks := []string{"T1", "T2", "T3"}
	runs := []*report{
		runOf(1, tasks, map[string][]bool{"T1": {true, true}, "T2": {true}, "T3": {false}}),
		runOf(2, tasks, map[string][]bool{"T1": {true, false}, "T2": {true}, "T3": {false}}),
		runOf(3, tasks, map[string][]bool{"T1": {true, true}, "T2": {true}, "T3": {true}}),
	}
	agg, err := aggregateRuns(runs)
	if err != nil {
		t.Fatal(err)
	}
	if len(agg.Tasks) != 3 || len(agg.Checks) != 4 || len(agg.Runs) != 3 {
		t.Fatalf("tasks/checks/runs = %d/%d/%d, want 3/4/3", len(agg.Tasks), len(agg.Checks), len(agg.Runs))
	}
	// T1 passes when both its checks do: runs 1 and 3.
	if t1 := agg.Tasks[0]; t1.Passed != 2 || t1.Runs != 3 || marks(t1.Results) != "✓✗✓" {
		t.Errorf("T1 = %+v, want 2 of 3 as ✓✗✓", t1)
	}
	if c := agg.Checks[1]; c.Task != "T1" || c.Index != 2 || c.Check != "T1-check-2" || c.Passed != 2 {
		t.Errorf("T1's second check = %+v, want 2 of 3", c)
	}
	if c := agg.Checks[3]; c.Task != "T3" || c.Passed != 1 {
		t.Errorf("T3's check = %+v, want 1 of 3", c)
	}
	// Tasks passed 2/3, 3/3 and 1/3 of their runs.
	want := []passAtK{
		{K: 1, Tasks: (2.0/3 + 1 + 1.0/3) / 3, Checks: (1 + 2.0/3 + 1 + 1.0/3) / 4},
		{K: 2, Tasks: (1.0/3 + 1 + 0) / 3, Checks: (1 + 1.0/3 + 1 + 0) / 4},
		{K: 3, Tasks: 1.0 / 3, Checks: 2.0 / 4},
	}
	for i, w := range want {
		if got := agg.PassK[i]; got.K != w.K || !near(got.Tasks, w.Tasks) || !near(got.Checks, w.Checks) {
			t.Errorf("pass^%d = %+v, want %+v", w.K, got, w)
		}
	}
	if r := agg.Runs[1]; r.Run != 2 || r.TasksPassed != 1 || r.TasksTotal != 3 || r.ChecksPassed != 2 || r.ChecksTotal != 4 {
		t.Errorf("run 2 = %+v, want 1 of 3 tasks and 2 of 4 checks", r)
	}
	if agg.TimeoutMS != 45*60*1000 || agg.Parallel != 1 {
		t.Errorf("timeout/parallel = %d/%d, want what the runs recorded", agg.TimeoutMS, agg.Parallel)
	}

	agg.Requested, agg.Failed = 4, []string{"run-4: pogo exited before it was ready"}
	md := agg.markdown()
	for _, want := range []string{
		"次数：3（要求 4）　每次时限：45m0s　同时运行：1",
		"没有出报告的运行（不计入下面的次数）：run-4: pogo exited before it was ready",
		"| pass^1 | 67% | 75% |",
		"| pass^3 | 33% | 50% |",
		"| T1 title of T1 | work | 2 / 3 | ✓✗✓ |",
		"| T3 | `T3-check-1` | 1 / 3 | ✗✗✓ |",
	} {
		if !strings.Contains(md, want) {
			t.Errorf("repeat.md lacks %q:\n%s", want, md)
		}
	}
	// The unstable checks lead the table.
	if strings.Index(md, "`T1-check-2`") > strings.Index(md, "`T1-check-1`") {
		t.Errorf("a check that failed once is listed after one that never did:\n%s", md)
	}

	// Reports of another workload cannot be folded in.
	other := runOf(4, []string{"T1", "X"}, map[string][]bool{"T1": {true, true}, "X": {true}})
	if _, err := aggregateRuns(append(runs, other)); err == nil {
		t.Error("runs with different tasks were aggregated")
	}
	if _, err := aggregateRuns(nil); err == nil {
		t.Error("no runs were aggregated")
	}
}

func TestCompareRunsPairsChecksAndCountsFlips(t *testing.T) {
	tasks := []string{"T1", "T2", "T3", "T4"}
	a := []*report{
		runOf(1, tasks, map[string][]bool{"T1": {true}, "T2": {true}, "T3": {false}, "T4": {true}}),
		runOf(2, tasks, map[string][]bool{"T1": {true}, "T2": {true}, "T3": {false}, "T4": {false}}),
		runOf(3, tasks, map[string][]bool{"T1": {true}, "T2": {true}, "T3": {false}, "T4": {true}}),
	}
	b := []*report{
		runOf(1, tasks, map[string][]bool{"T1": {false}, "T2": {true}, "T3": {true}, "T4": {false}}),
		runOf(2, tasks, map[string][]bool{"T1": {false}, "T2": {false}, "T3": {true}, "T4": {true}}),
		runOf(3, tasks, map[string][]bool{"T1": {false}, "T2": {true}, "T3": {true}, "T4": {true}}),
	}
	for _, r := range b {
		r.PogoSHA256, r.Label, r.TimeoutMS = "bbbbbbbbbbbbbbbbbbbb", "candidate", 30*60*1000
	}
	b[2].Outcome = "timeout"

	c, err := compareRuns("out/a", a, "out/b", b)
	if err != nil {
		t.Fatal(err)
	}
	wantChange := map[string]string{"T1": changeFlipDown, "T2": changeDown, "T3": changeFlipUp, "T4": changeNone}
	for _, p := range c.Checks {
		if p.Change != wantChange[p.Task] {
			t.Errorf("%s: change %q, want %q (A %d/%d, B %d/%d)", p.Task, p.Change, wantChange[p.Task], p.A.Passed, p.A.Runs, p.B.Passed, p.B.Runs)
		}
	}
	// T4 passes two of three on both sides, in different runs: no change in
	// rate, and one disagreement in each direction when the runs are paired.
	want := changeCounts{Items: 4, FlipDown: 1, FlipUp: 1, Down: 1, Up: 0, PairedRuns: 3, PairedDown: 3 + 1 + 1, PairedUp: 3 + 1, PairedTotal: 12}
	if c.CheckCount != want {
		t.Errorf("check changes = %+v, want %+v", c.CheckCount, want)
	}
	if c.TaskCount != want {
		t.Errorf("task changes = %+v, want the same as the checks, one check per task", c.TaskCount)
	}
	if c.A.Runs != 3 || c.B.Label != "candidate" || len(c.A.ServerArgs) != 2 {
		t.Errorf("sides = %+v and %+v; the listen address must be left out of the server arguments", c.A, c.B)
	}
	notes := strings.Join(c.Notes, "\n")
	for _, want := range []string{"每次时限：A 是 45m0s，B 是 30m0s", "B 的第 3 次运行结局是 timeout"} {
		if !strings.Contains(notes, want) {
			t.Errorf("notes lack %q:\n%s", want, notes)
		}
	}
	if strings.Contains(notes, "服务参数") || strings.Contains(notes, "同一个 pogo 程序") {
		t.Errorf("notes report a difference that is not one:\n%s", notes)
	}

	md := c.markdown()
	for _, want := range []string{
		"| 构建 | build（`aaaaaaaaaaaa`） | candidate（`bbbbbbbbbbbb`） |",
		"| 检查：翻转 | 1 | 1 | 4 项 |",
		"| 检查：通过次数变了 | 1 | 0 | 4 项 |",
		"| 检查：按运行配对（3 对） | 5 | 4 | 12 项次 |",
		"| T1 | `T1-check-1` | 3 / 3 ✓✓✓ | 0 / 3 ✗✗✗ | ⬇ 翻转：A 每次都过，B 每次都不过 |",
		"| T4 | `T4-check-1` | 2 / 3 ✓✗✓ | 2 / 3 ✗✓✓ |  |",
		"| 任务：平均通过率 / 每次都过 | 67% / 50% | 58% / 25% |",
	} {
		if !strings.Contains(md, want) {
			t.Errorf("compare.md lacks %q:\n%s", want, md)
		}
	}

	// The same build against itself is a measurement of noise, and says so.
	same, err := compareRuns("out/a", a, "out/a2", a[:2])
	if err != nil {
		t.Fatal(err)
	}
	if same.CheckCount.PairedRuns != 2 || same.CheckCount.FlipDown+same.CheckCount.FlipUp != 0 {
		t.Errorf("a result against part of itself = %+v", same.CheckCount)
	}
	if notes := strings.Join(same.Notes, "\n"); !strings.Contains(notes, "同一个 pogo 程序") || !strings.Contains(notes, "运行次数：A 是 3，B 是 2") {
		t.Errorf("notes for the same build:\n%s", notes)
	}
}

func TestCompareRunsRefusesDifferentExperiments(t *testing.T) {
	tasks := []string{"T1"}
	base := func() []*report { return []*report{runOf(1, tasks, map[string][]bool{"T1": {true}})} }
	for name, change := range map[string]func(r *report){
		"another workload":       func(r *report) { r.Workload = "other" },
		"another checks version": func(r *report) { r.ChecksVersion = 3 },
		"another target":         func(r *report) { r.Target = "assistant" },
		"another check":          func(r *report) { r.Tasks[0].Checks[0].Label = "renamed" },
		"one more check":         func(r *report) { r.Tasks[0].Checks = append(r.Tasks[0].Checks, checkRecord{Label: "extra"}) },
		"another task":           func(r *report) { r.Tasks[0].ID = "T9" },
	} {
		b := base()
		change(b[0])
		if _, err := compareRuns("a", base(), "b", b); err == nil {
			t.Errorf("%s: compared anyway", name)
		}
	}
	// A workload without a checks version is version 1.
	a, b := base(), base()
	a[0].ChecksVersion, b[0].ChecksVersion = 0, 1
	if _, err := compareRuns("a", a, "b", b); err != nil {
		t.Errorf("checks version 0 against 1: %v", err)
	}
}

func TestLoadRunsReadsSingleAndRepeatedResults(t *testing.T) {
	write := func(path string, r *report) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal(r)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, raw, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	tasks := []string{"T1"}
	single := t.TempDir()
	write(filepath.Join(single, "report.json"), runOf(0, tasks, map[string][]bool{"T1": {true}}))
	if runs, err := loadRuns(single); err != nil || len(runs) != 1 {
		t.Fatalf("single result: %d runs, %v", len(runs), err)
	}

	repeated := t.TempDir()
	for _, i := range []int{10, 2, 1} {
		write(filepath.Join(repeated, fmt.Sprintf("run-%d", i), "report.json"), runOf(i, tasks, map[string][]bool{"T1": {i != 2}}))
	}
	runs, err := loadRuns(repeated)
	if err != nil {
		t.Fatal(err)
	}
	if len(runs) != 3 || runs[0].Run != 1 || runs[1].Run != 2 || runs[2].Run != 10 {
		t.Fatalf("repeated result read out of order: %+v", runs)
	}
	c, err := compareRuns(single, mustLoad(t, single), repeated, runs)
	if err != nil {
		t.Fatal(err)
	}
	if c.CheckCount.Down != 1 || c.CheckCount.PairedRuns != 1 {
		t.Errorf("one run against three = %+v, want one check passing less often and one paired run", c.CheckCount)
	}

	if _, err := loadRuns(t.TempDir()); err == nil {
		t.Error("an empty directory was read as a result")
	}
	broken := t.TempDir()
	if err := os.WriteFile(filepath.Join(broken, "report.json"), []byte("{"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := loadRuns(broken); err == nil {
		t.Error("a damaged report was read as a result")
	}
}

func mustLoad(t *testing.T, dir string) []*report {
	t.Helper()
	runs, err := loadRuns(dir)
	if err != nil {
		t.Fatal(err)
	}
	return runs
}

// A single run's report says under what limit it ran, and a repeated one's
// which run it was.
func TestReportStatesItsConditions(t *testing.T) {
	r := runOf(2, []string{"T1"}, map[string][]bool{"T1": {true}})
	r.Parallel = 3
	md := r.markdown()
	if !strings.Contains(md, "- 时限：45m0s　第 2 次，共 3 次　同时运行：3") {
		t.Errorf("report.md does not state the run's conditions:\n%s", md)
	}
	single := runOf(0, []string{"T1"}, map[string][]bool{"T1": {true}})
	single.Repeat, single.Parallel = 1, 1
	if md := single.markdown(); !strings.Contains(md, "- 时限：45m0s\n") {
		t.Errorf("a single run's report.md does not state its time limit:\n%s", md)
	}
}

// Runs made one at a time into sibling directories, by a runner that did not
// yet record its time limit — the layout of the first regression gate — read
// as one side each, in the order of the number their names end in.
func TestCompareReadsSiblingRunDirectories(t *testing.T) {
	out := t.TempDir()
	// Written the way the earlier runner wrote them: no timeout_ms, run,
	// repeat or parallel, and a label of its own per run.
	write := func(dir string, passed bool, sha string) {
		t.Helper()
		r := runOf(0, []string{"T1"}, map[string][]bool{"T1": {passed}})
		r.Label, r.PogoSHA256 = strings.ReplaceAll(dir, "-", " "), sha
		r.TimeoutMS, r.Repeat, r.Parallel = 0, 0, 0
		raw, err := json.Marshal(r)
		if err != nil {
			t.Fatal(err)
		}
		var loose map[string]any
		if err := json.Unmarshal(raw, &loose); err != nil {
			t.Fatal(err)
		}
		for _, k := range []string{"timeout_ms", "run", "repeat", "parallel"} {
			delete(loose, k)
		}
		raw, _ = json.Marshal(loose)
		if err := os.MkdirAll(filepath.Join(out, dir), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(out, dir, "report.json"), raw, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for i := 1; i <= 10; i++ {
		write(fmt.Sprintf("ds-old-r%d", i), true, "old-build-sha")
		write(fmt.Sprintf("ds-new-r%d", i), i != 2, "new-build-sha")
		// The script that made them kept each run's log beside it.
		if err := os.WriteFile(filepath.Join(out, fmt.Sprintf("ds-old-r%d.log", i)), []byte("build log"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	a, err := loadRuns(filepath.Join(out, "ds-old-r*"))
	if err != nil {
		t.Fatal(err)
	}
	b, err := loadRuns(filepath.Join(out, "ds-new-r*"))
	if err != nil {
		t.Fatal(err)
	}
	if len(a) != 10 || len(b) != 10 || b[1].Label != "ds new r2" || b[9].Label != "ds new r10" {
		t.Fatalf("runs read out of order: %d and %d runs, second %q, last %q", len(a), len(b), b[1].Label, b[9].Label)
	}
	c, err := compareRuns("ds-old-r*", a, "ds-new-r*", b)
	if err != nil {
		t.Fatal(err)
	}
	// The second run failed on B's side only; paired run 2 to run 2.
	if c.CheckCount.PairedDown != 1 || c.CheckCount.PairedUp != 0 || c.CheckCount.Down != 1 {
		t.Errorf("changes = %+v, want the one failure paired with A's second run", c.CheckCount)
	}
	if c.A.Label != "ds old r" && c.A.Label != "ds old" {
		t.Errorf("side label %q, want what the runs' labels share", c.A.Label)
	}
	md := c.markdown()
	if !strings.Contains(md, "| 每次时限 / 同时运行 / 速度 | 未记录 / 未记录 / ×1 | 未记录 / 未记录 / ×1 |") {
		t.Errorf("unrecorded fields are not said to be unrecorded:\n%s", md)
	}

	// A comma list names the same runs; a side that mixes builds is said to.
	listed, err := loadRuns(filepath.Join(out, "ds-old-r1") + "," + filepath.Join(out, "ds-new-r2", "report.json"))
	if err != nil || len(listed) != 2 {
		t.Fatalf("comma list: %d runs, %v", len(listed), err)
	}
	mixed, err := compareRuns("mixed", listed, "ds-new-r*", b)
	if err != nil {
		t.Fatal(err)
	}
	if notes := strings.Join(mixed.Notes, "\n"); !strings.Contains(notes, "A 的第 2 次运行和第 1 次不是同一个 pogo 程序") {
		t.Errorf("a side mixing two builds is not reported:\n%s", notes)
	}
	if _, err := loadRuns(filepath.Join(out, "nothing-r*")); err == nil {
		t.Error("a glob that matches nothing was read as a result")
	}
}

func TestSortByTrailingNumber(t *testing.T) {
	paths := []string{"x/run-10", "x/run-9", "x/r2", "x/r10", "x/r1", "x/alpha"}
	sortByTrailingNumber(paths, filepath.Base)
	if got := strings.Join(paths, " "); got != "x/alpha x/r1 x/r2 x/r10 x/run-9 x/run-10" {
		t.Errorf("order = %s", got)
	}
}
