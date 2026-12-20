package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

// Repeated runs.
//
// One run of a workload says little. The same build on the same model passes
// a check on Monday and fails it on Tuesday, and a difference of one task
// between two builds is, more often than not, that and nothing else. Running
// the workload several times turns each check from a yes or no into "k of N",
// which is the least that has to be known before two builds are compared
// (compare.go).
//
// Each run is a complete evaluation of its own — a fresh server, HOME and
// working directory — written to run-1, run-2, … under -output exactly as a
// single run would write it. The aggregate, repeat.json and repeat.md, sits
// beside them and is computed from those reports alone, so it can be rebuilt,
// and a comparison never needs it.
//
// # pass^k
//
// Besides k of N for every check and task, the report gives pass^k for each k
// up to N: the chance that k independent runs of an item all pass, averaged
// over the items. pass^1 is the plain pass rate. pass^N is the share of items
// that passed every time, which is the number that says whether a build can be
// relied on rather than whether it can succeed. It is estimated the way
// τ-bench does: an item that passed c of n runs contributes C(c,k)/C(n,k).

// maxRepeat bounds -repeat. Twenty runs of a 45-minute workload is already
// most of a day; a larger number is a typing mistake.
const maxRepeat = 20

func runDir(output string, index int) string {
	return filepath.Join(output, fmt.Sprintf("run-%d", index))
}

// runRepeated runs the workload o.repeat times, o.parallel at once, and writes
// the aggregate. A run that fails to produce a report is listed and left out
// of the counts; the evaluation fails only when none did.
func runRepeated(ctx context.Context, o options, pogoBin, digest string) error {
	reports := make([]*report, o.repeat)
	errs := make([]error, o.repeat)
	slots := make(chan struct{}, o.parallel)
	var wg sync.WaitGroup
	for i := 0; i < o.repeat; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			slots <- struct{}{}
			defer func() { <-slots }()
			if ctx.Err() != nil {
				errs[i] = errors.New("not started: interrupted")
				return
			}
			out := runDir(o.output, i+1)
			if err := os.MkdirAll(out, 0o755); err != nil {
				errs[i] = err
				return
			}
			reports[i], errs[i] = runOnce(ctx, o, pogoBin, digest, out, i+1)
		}(i)
	}
	wg.Wait()

	var done []*report
	var failed []string
	for i := range reports {
		switch {
		case reports[i] != nil:
			done = append(done, reports[i])
		case errs[i] != nil:
			failed = append(failed, fmt.Sprintf("run-%d: %v", i+1, errs[i]))
			fmt.Fprintf(os.Stderr, "assistant-eval: run %d: %v\n", i+1, errs[i])
		}
	}
	if len(done) == 0 {
		return fmt.Errorf("none of the %d runs produced a report", o.repeat)
	}
	agg, err := aggregateRuns(done)
	if err != nil {
		return err
	}
	agg.Requested, agg.Failed = o.repeat, failed
	if err := writeRepeatReport(o.output, agg); err != nil {
		return err
	}
	last := agg.PassK[len(agg.PassK)-1]
	fmt.Printf("%s × %d: tasks pass^1 %.0f%%, pass^%d %.0f%% — %s\n", agg.Workload, len(done),
		100*agg.PassK[0].Tasks, last.K, 100*last.Tasks, filepath.Join(o.output, "repeat.md"))
	return nil
}

// repeatReport is several runs of one workload by one build, item by item.
type repeatReport struct {
	Label         string   `json:"label,omitempty"`
	Target        string   `json:"target"`
	Workload      string   `json:"workload"`
	ChecksVersion int      `json:"checks_version"`
	Model         string   `json:"model"`
	DryRun        bool     `json:"dry_run"`
	Speed         float64  `json:"speed"`
	TimeoutMS     int64    `json:"timeout_ms"`
	Parallel      int      `json:"parallel"`
	PogoSHA256    string   `json:"pogo_sha256"`
	ServerArgs    []string `json:"server_args"`
	Switches      []string `json:"switches"` // what else was on, by flag (report.switches)
	// Requested is the -repeat that was asked for; Runs holds the ones that
	// produced a report and Failed says what became of the rest.
	Requested int          `json:"requested_runs"`
	Runs      []runSummary `json:"runs"`
	Failed    []string     `json:"failed_runs,omitempty"`
	PassK     []passAtK    `json:"pass_k"`
	Tasks     []itemCount  `json:"tasks"`
	Checks    []itemCount  `json:"checks"`
}

type runSummary struct {
	Run          int    `json:"run"`
	Outcome      string `json:"outcome"`
	Error        string `json:"error,omitempty"`
	TasksPassed  int    `json:"tasks_passed"`
	TasksTotal   int    `json:"tasks_total"`
	ChecksPassed int    `json:"checks_passed"`
	ChecksTotal  int    `json:"checks_total"`
	WallMS       int64  `json:"wall_ms"`
	Usage        usage  `json:"usage"`
}

// itemCount is one task, or one check of a task, across the runs. Results
// holds each run's verdict in run order; Passed counts the true ones.
type itemCount struct {
	Task     string `json:"task"`
	Title    string `json:"title,omitempty"`
	Category string `json:"category,omitempty"`
	// Check is the check's label and Index its position in the task; both
	// empty for a task row.
	Check   string `json:"check,omitempty"`
	Index   int    `json:"index,omitempty"`
	Passed  int    `json:"passed"`
	Runs    int    `json:"runs"`
	Results []bool `json:"results"`
}

func (it itemCount) key() string {
	if it.Check == "" {
		return it.Task
	}
	return fmt.Sprintf("%s#%d", it.Task, it.Index)
}

// passAtK is pass^K over the tasks and over the checks.
type passAtK struct {
	K      int     `json:"k"`
	Tasks  float64 `json:"tasks"`
	Checks float64 `json:"checks"`
}

// passK estimates the chance that k independent runs of an item all pass,
// from an item that passed c of n: C(c,k)/C(n,k).
func passK(c, n, k int) float64 {
	if k > n || k <= 0 {
		return 0
	}
	p := 1.0
	for i := 0; i < k; i++ {
		if c-i <= 0 {
			return 0
		}
		p *= float64(c-i) / float64(n-i)
	}
	return p
}

func meanPassK(items []itemCount, k int) float64 {
	if len(items) == 0 {
		return 0
	}
	sum := 0.0
	for _, it := range items {
		sum += passK(it.Passed, it.Runs, k)
	}
	return sum / float64(len(items))
}

// itemsOf lines the tasks and checks of several reports up by position. The
// reports are runs of one workload, so they list the same items in the same
// order; a report that does not is not one of these runs, and aggregating it
// would count different checks as one.
func itemsOf(runs []*report) (tasks, checks []itemCount, err error) {
	first := runs[0]
	for _, t := range first.Tasks {
		tasks = append(tasks, itemCount{Task: t.ID, Title: t.Title, Category: t.Category})
		for j, c := range t.Checks {
			checks = append(checks, itemCount{Task: t.ID, Title: t.Title, Category: t.Category, Check: c.Label, Index: j + 1})
		}
	}
	for _, r := range runs {
		if len(r.Tasks) != len(first.Tasks) {
			return nil, nil, fmt.Errorf("run %d has %d tasks, the first has %d", r.Run, len(r.Tasks), len(first.Tasks))
		}
		ci := 0
		for ti, t := range r.Tasks {
			if t.ID != first.Tasks[ti].ID || len(t.Checks) != len(first.Tasks[ti].Checks) {
				return nil, nil, fmt.Errorf("run %d: task %d is %q with %d checks, the first run has %q with %d",
					r.Run, ti+1, t.ID, len(t.Checks), first.Tasks[ti].ID, len(first.Tasks[ti].Checks))
			}
			tasks[ti].Runs++
			tasks[ti].Results = append(tasks[ti].Results, t.Passed)
			if t.Passed {
				tasks[ti].Passed++
			}
			for _, c := range t.Checks {
				checks[ci].Runs++
				checks[ci].Results = append(checks[ci].Results, c.Passed)
				if c.Passed {
					checks[ci].Passed++
				}
				ci++
			}
		}
	}
	return tasks, checks, nil
}

func passTable(tasks, checks []itemCount, n int) []passAtK {
	out := make([]passAtK, 0, n)
	for k := 1; k <= n; k++ {
		out = append(out, passAtK{K: k, Tasks: meanPassK(tasks, k), Checks: meanPassK(checks, k)})
	}
	return out
}

// aggregateRuns folds the reports of several runs of one workload into one.
func aggregateRuns(runs []*report) (*repeatReport, error) {
	if len(runs) == 0 {
		return nil, errors.New("no runs to aggregate")
	}
	tasks, checks, err := itemsOf(runs)
	if err != nil {
		return nil, err
	}
	first := runs[0]
	agg := &repeatReport{
		Label: first.Label, Target: first.Target, Workload: first.Workload, ChecksVersion: first.ChecksVersion,
		Model: first.Model, DryRun: first.DryRun, Speed: first.Speed, TimeoutMS: first.TimeoutMS,
		Parallel: max(first.Parallel, 1), PogoSHA256: first.PogoSHA256, ServerArgs: serverArgsOf(first), Switches: first.switches(),
		Requested: len(runs), Tasks: tasks, Checks: checks, PassK: passTable(tasks, checks, len(runs)),
	}
	for i, r := range runs {
		rs := runSummary{Run: r.Run, Outcome: r.Outcome, Error: r.Error, WallMS: r.WallMS, Usage: r.Usage}
		if rs.Run == 0 {
			rs.Run = i + 1
		}
		for _, t := range r.Tasks {
			rs.TasksTotal++
			if t.Passed {
				rs.TasksPassed++
			}
			for _, c := range t.Checks {
				rs.ChecksTotal++
				if c.Passed {
					rs.ChecksPassed++
				}
			}
		}
		agg.Runs = append(agg.Runs, rs)
	}
	return agg, nil
}

func writeRepeatReport(dir string, agg *repeatReport) error {
	raw, err := json.MarshalIndent(agg, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, "repeat.json"), raw, 0o644); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "repeat.md"), []byte(agg.markdown()), 0o644)
}

func percent(f float64) string { return fmt.Sprintf("%.0f%%", 100*f) }

// marks draws one run per character, in run order: which runs failed is
// sometimes the whole story (the first after a cold start, say).
func marks(results []bool) string {
	var b strings.Builder
	for _, ok := range results {
		if ok {
			b.WriteString("✓")
		} else {
			b.WriteString("✗")
		}
	}
	return b.String()
}

func (agg *repeatReport) markdown() string {
	var b strings.Builder
	title := agg.Workload
	if agg.Label != "" {
		title += " · " + agg.Label
	}
	n := len(agg.Runs)
	fmt.Fprintf(&b, "# assistant-eval 重复运行：%s\n\n", title)
	fmt.Fprintf(&b, "- 目标：`%s`　模型：`%s`　dry-run：%v　速度：×%g　检查版本：v%d\n", agg.Target, agg.Model, agg.DryRun, agg.Speed, max(agg.ChecksVersion, 1))
	fmt.Fprintf(&b, "- 次数：%d（要求 %d）　每次时限：%s　同时运行：%d\n", n, agg.Requested, fmtMS(agg.TimeoutMS), agg.Parallel)
	fmt.Fprintf(&b, "- pogo sha256：`%s`　服务参数：`%s`\n", shortHash(agg.PogoSHA256), strings.Join(agg.ServerArgs, " "))
	fmt.Fprintf(&b, "- 开着的开关：%s\n", switchText(agg.Switches))
	if len(agg.Failed) > 0 {
		fmt.Fprintf(&b, "- 没有出报告的运行（不计入下面的次数）：%s\n", strings.Join(agg.Failed, "；"))
	}

	b.WriteString("\n## 汇总\n\npass^k 是“同一项连续 k 次独立运行都通过”的估计，对所有项取平均；pass^1 就是平均通过率，pass^" +
		fmt.Sprint(n) + " 是每次都通过的项所占的比例。\n\n| 口径 | 任务（" + fmt.Sprint(len(agg.Tasks)) + " 项） | 检查（" + fmt.Sprint(len(agg.Checks)) + " 项） |\n| --- | --- | --- |\n")
	for _, p := range agg.PassK {
		fmt.Fprintf(&b, "| pass^%d | %s | %s |\n", p.K, percent(p.Tasks), percent(p.Checks))
	}

	b.WriteString("\n## 各次运行\n\n| 次 | 结局 | 任务通过 | 检查通过 | 耗时 | token：输入 / 读缓存 / 输出 |\n| --- | --- | --- | --- | --- | --- |\n")
	for _, r := range agg.Runs {
		outcome := r.Outcome
		if r.Error != "" {
			outcome += "（" + r.Error + "）"
		}
		fmt.Fprintf(&b, "| %d | %s | %d / %d | %d / %d | %s | %d / %d / %d |\n", r.Run, outcome, r.TasksPassed, r.TasksTotal,
			r.ChecksPassed, r.ChecksTotal, fmtMS(r.WallMS), r.Usage.Input, r.Usage.CacheRead, r.Usage.Output)
	}

	b.WriteString("\n## 任务\n\n| 任务 | 类别 | 通过次数 | 各次 |\n| --- | --- | --- | --- |\n")
	for _, t := range agg.Tasks {
		fmt.Fprintf(&b, "| %s %s | %s | %d / %d | %s |\n", t.Task, t.Title, t.Category, t.Passed, t.Runs, marks(t.Results))
	}

	// Unstable checks first: they are what a reader came for.
	checks := append([]itemCount(nil), agg.Checks...)
	sort.SliceStable(checks, func(i, j int) bool {
		return checks[i].Passed < checks[i].Runs && checks[j].Passed == checks[j].Runs
	})
	b.WriteString("\n## 检查\n\n不是每次都过的排在前面。\n\n| 任务 | 检查 | 通过次数 | 各次 |\n| --- | --- | --- | --- |\n")
	for _, c := range checks {
		fmt.Fprintf(&b, "| %s | `%s` | %d / %d | %s |\n", c.Task, c.Check, c.Passed, c.Runs, marks(c.Results))
	}
	return b.String()
}
