package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// Comparing two builds.
//
// "Build B passed 11 of 13 and build A passed 12" is not a finding until it is
// known which task moved and how steadily each build passes it. So the two
// results are paired item by item — the same check in A and in B — and each
// pair is read against how many of its runs passed on either side:
//
//   - a flip is an item one build passed every time and the other never did.
//     With three runs a side that is rarely chance, and it names what to look
//     at;
//   - anything less (three of three against two of three) is reported as a
//     shift, and is what run-to-run noise looks like.
//
// The runs themselves are also paired, first with first and second with
// second, and every check that passed in one and failed in the other is
// counted in each direction. That pairing is arbitrary — the runs are not
// related — but the two counts it gives are the honest size of the difference:
// when they are about equal the builds did not differ, however the totals look.
//
// Two results are the same experiment only if they ran the same checks of the
// same workload against the same kind of target; anything else is refused.
// What may differ and still be compared — the model, the time limit, how many
// runs went at once, the speed, the server's arguments — is listed in the
// report, because each of those moves pass rates on its own.

// loadRuns reads the reports of the runs that make one side of a comparison,
// in run order. spec is one or more paths separated by commas, each of which
// may be a glob, and each of which names
//
//   - a report.json file;
//   - an -output directory of a single run (it holds report.json);
//   - an -output directory of a repeated run (it holds run-N/report.json).
//
// So a side can be "-repeat 3" output, or runs made one at a time into sibling
// directories, the way a script that alternates two builds writes them:
// "out/ds-r53-r*". Within one path or glob the runs are ordered by the number
// their name ends in, so run 10 follows run 9 and r2 pairs with r2.
func loadRuns(spec string) ([]*report, error) {
	read := func(path string) (*report, error) {
		raw, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		var r report
		if err := json.Unmarshal(raw, &r); err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		return &r, nil
	}
	// reportsUnder lists the report files one path stands for.
	reportsUnder := func(path string) ([]string, error) {
		info, err := os.Stat(path)
		if err != nil {
			return nil, err
		}
		if !info.IsDir() {
			return []string{path}, nil
		}
		single := filepath.Join(path, "report.json")
		if _, err := os.Stat(single); err == nil {
			return []string{single}, nil
		} else if !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		repeated, err := filepath.Glob(filepath.Join(path, "run-*", "report.json"))
		if err != nil {
			return nil, err
		}
		sortByTrailingNumber(repeated, func(p string) string { return filepath.Base(filepath.Dir(p)) })
		if len(repeated) == 0 {
			return nil, fmt.Errorf("%s holds neither report.json nor run-N/report.json", path)
		}
		return repeated, nil
	}

	var files []string
	for _, part := range strings.Split(spec, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		paths := []string{part}
		if strings.ContainsAny(part, "*?[") {
			matched, err := filepath.Glob(part)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", part, err)
			}
			// A run's directory often has its log beside it, which the same
			// pattern matches: only directories and JSON files are results.
			paths = paths[:0]
			for _, m := range matched {
				if info, err := os.Stat(m); err == nil && (info.IsDir() || strings.HasSuffix(m, ".json")) {
					paths = append(paths, m)
				}
			}
			if len(paths) == 0 {
				return nil, fmt.Errorf("%s matches no result directory or report file", part)
			}
			sortByTrailingNumber(paths, filepath.Base)
		}
		for _, path := range paths {
			found, err := reportsUnder(path)
			if err != nil {
				return nil, err
			}
			files = append(files, found...)
		}
	}
	if len(files) == 0 {
		return nil, fmt.Errorf("no results named in %q", spec)
	}
	runs := make([]*report, 0, len(files))
	for _, f := range files {
		r, err := read(f)
		if err != nil {
			return nil, err
		}
		runs = append(runs, r)
	}
	return runs, nil
}

// sortByTrailingNumber orders paths by the number their name (as name gives
// it) ends in, then by the name: "r2" before "r10", "run-9" before "run-10".
func sortByTrailingNumber(paths []string, name func(string) string) {
	trailing := func(s string) (string, int, bool) {
		i := len(s)
		for i > 0 && s[i-1] >= '0' && s[i-1] <= '9' {
			i--
		}
		n, err := strconv.Atoi(s[i:])
		return s[:i], n, err == nil
	}
	sort.SliceStable(paths, func(i, j int) bool {
		a, b := name(paths[i]), name(paths[j])
		pa, na, oka := trailing(a)
		pb, nb, okb := trailing(b)
		if oka && okb && pa == pb {
			return na < nb
		}
		return a < b
	})
}

// The ways a pair can differ.
const (
	changeNone     = ""
	changeFlipDown = "flip_down" // passed every run in A, none in B
	changeFlipUp   = "flip_up"   // passed no run in A, every one in B
	changeDown     = "down"      // passes a smaller share of its runs in B
	changeUp       = "up"        // passes a larger share of its runs in B
)

type pairedItem struct {
	Task     string    `json:"task"`
	Title    string    `json:"title,omitempty"`
	Category string    `json:"category,omitempty"`
	Check    string    `json:"check,omitempty"`
	A        itemCount `json:"a"`
	B        itemCount `json:"b"`
	Change   string    `json:"change,omitempty"`
}

func changeOf(a, b itemCount) string {
	switch {
	case a.Passed == a.Runs && b.Passed == 0:
		return changeFlipDown
	case a.Passed == 0 && b.Passed == b.Runs:
		return changeFlipUp
	}
	// Compared as fractions without dividing: k_a/n_a against k_b/n_b.
	switch l, r := a.Passed*b.Runs, b.Passed*a.Runs; {
	case r < l:
		return changeDown
	case r > l:
		return changeUp
	}
	return changeNone
}

// changeCounts counts the pairs of one kind of item by how they differ, and
// the run-paired disagreements.
type changeCounts struct {
	Items    int `json:"items"`
	FlipDown int `json:"flip_down"`
	FlipUp   int `json:"flip_up"`
	Down     int `json:"down"`
	Up       int `json:"up"`
	// PairedRuns is how many runs were paired (the smaller of the two sides);
	// PairedDown counts item-runs that passed in A's run and failed in B's,
	// PairedUp the reverse, of PairedTotal item-runs in all.
	PairedRuns  int `json:"paired_runs"`
	PairedDown  int `json:"paired_down"`
	PairedUp    int `json:"paired_up"`
	PairedTotal int `json:"paired_total"`
}

func countChanges(pairs []pairedItem, pairedRuns int) changeCounts {
	c := changeCounts{Items: len(pairs), PairedRuns: pairedRuns}
	for _, p := range pairs {
		switch p.Change {
		case changeFlipDown:
			c.FlipDown++
		case changeFlipUp:
			c.FlipUp++
		case changeDown:
			c.Down++
		case changeUp:
			c.Up++
		}
		for i := 0; i < pairedRuns; i++ {
			c.PairedTotal++
			switch a, b := p.A.Results[i], p.B.Results[i]; {
			case a && !b:
				c.PairedDown++
			case !a && b:
				c.PairedUp++
			}
		}
	}
	return c
}

// side is what one of the two results was: which build, under what conditions.
type side struct {
	Dir        string    `json:"dir"`
	Label      string    `json:"label,omitempty"`
	Model      string    `json:"model"`
	DryRun     bool      `json:"dry_run"`
	PogoSHA256 string    `json:"pogo_sha256"`
	ServerArgs []string  `json:"server_args"`
	Switches   []string  `json:"switches"` // what else was on, by flag (report.switches)
	Runs       int       `json:"runs"`
	TimeoutMS  int64     `json:"timeout_ms"`
	Parallel   int       `json:"parallel"`
	Speed      float64   `json:"speed"`
	Outcomes   []string  `json:"outcomes"`
	PassK      []passAtK `json:"pass_k"`
}

type comparison struct {
	Workload      string `json:"workload"`
	ChecksVersion int    `json:"checks_version"`
	Target        string `json:"target"`
	A             side   `json:"a"`
	B             side   `json:"b"`
	// Notes lists what differed between the two besides the build.
	Notes      []string     `json:"notes,omitempty"`
	TaskCount  changeCounts `json:"task_changes"`
	CheckCount changeCounts `json:"check_changes"`
	Tasks      []pairedItem `json:"tasks"`
	Checks     []pairedItem `json:"checks"`
}

// serverArgsOf is the server's arguments without the listen address, which is
// a free port picked per run.
func serverArgsOf(r *report) []string {
	var out []string
	for i := 0; i < len(r.ServerArgs); i++ {
		if r.ServerArgs[i] == "-listen" {
			i++
			continue
		}
		out = append(out, r.ServerArgs[i])
	}
	return out
}

// sharedLabel is what the labels of one side's runs have in common: runs made
// one at a time are often labelled "build round 1", "build round 2".
func sharedLabel(runs []*report) string {
	label := runs[0].Label
	for _, r := range runs[1:] {
		n := 0
		for n < len(label) && n < len(r.Label) && label[n] == r.Label[n] {
			n++
		}
		label = label[:n]
	}
	return strings.TrimRight(label, " -_#·0123456789")
}

func sideOf(dir string, runs []*report, tasks, checks []itemCount) side {
	first := runs[0]
	s := side{
		Dir: dir, Label: sharedLabel(runs), Model: first.Model, DryRun: first.DryRun, PogoSHA256: first.PogoSHA256,
		ServerArgs: serverArgsOf(first), Runs: len(runs), TimeoutMS: first.TimeoutMS, Parallel: first.Parallel,
		Speed: first.Speed, Switches: first.switches(), PassK: passTable(tasks, checks, len(runs)),
	}
	for _, r := range runs {
		s.Outcomes = append(s.Outcomes, r.Outcome)
	}
	return s
}

// compareRuns pairs two results item by item. It refuses results that did not
// run the same checks.
func compareRuns(dirA string, a []*report, dirB string, b []*report) (*comparison, error) {
	fa, fb := a[0], b[0]
	switch {
	case fa.Workload != fb.Workload:
		return nil, fmt.Errorf("different workloads: %s and %s", fa.Workload, fb.Workload)
	case max(fa.ChecksVersion, 1) != max(fb.ChecksVersion, 1):
		return nil, fmt.Errorf("the workload's checks changed between the two results (v%d and v%d): they are not comparable",
			max(fa.ChecksVersion, 1), max(fb.ChecksVersion, 1))
	case fa.Target != fb.Target:
		return nil, fmt.Errorf("different targets: %s and %s", fa.Target, fb.Target)
	}
	tasksA, checksA, err := itemsOf(a)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", dirA, err)
	}
	tasksB, checksB, err := itemsOf(b)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", dirB, err)
	}
	pair := func(x, y []itemCount) ([]pairedItem, error) {
		if len(x) != len(y) {
			return nil, fmt.Errorf("the two results list %d and %d items: not the same checks", len(x), len(y))
		}
		out := make([]pairedItem, len(x))
		for i := range x {
			if x[i].key() != y[i].key() || x[i].Check != y[i].Check {
				return nil, fmt.Errorf("item %d is %s %q in one result and %s %q in the other: not the same checks",
					i+1, x[i].key(), x[i].Check, y[i].key(), y[i].Check)
			}
			out[i] = pairedItem{Task: x[i].Task, Title: x[i].Title, Category: x[i].Category, Check: x[i].Check,
				A: x[i], B: y[i], Change: changeOf(x[i], y[i])}
		}
		return out, nil
	}
	c := &comparison{Workload: fa.Workload, ChecksVersion: max(fa.ChecksVersion, 1), Target: fa.Target}
	if c.Tasks, err = pair(tasksA, tasksB); err != nil {
		return nil, err
	}
	if c.Checks, err = pair(checksA, checksB); err != nil {
		return nil, err
	}
	c.A, c.B = sideOf(dirA, a, tasksA, checksA), sideOf(dirB, b, tasksB, checksB)
	paired := min(len(a), len(b))
	c.TaskCount, c.CheckCount = countChanges(c.Tasks, paired), countChanges(c.Checks, paired)

	note := func(what string, x, y any) {
		if fmt.Sprint(x) != fmt.Sprint(y) {
			c.Notes = append(c.Notes, fmt.Sprintf("%s：A 是 %v，B 是 %v", what, x, y))
		}
	}
	note("模型", c.A.Model, c.B.Model)
	note("dry-run", c.A.DryRun, c.B.DryRun)
	note("运行次数", c.A.Runs, c.B.Runs)
	note("每次时限", timeoutText(c.A.TimeoutMS), timeoutText(c.B.TimeoutMS))
	note("同时运行", parallelText(c.A.Parallel), parallelText(c.B.Parallel))
	note("速度", c.A.Speed, c.B.Speed)
	note("服务参数", strings.Join(c.A.ServerArgs, " "), strings.Join(c.B.ServerArgs, " "))
	note("开着的开关", switchText(c.A.Switches), switchText(c.B.Switches))
	// One side is one build on one model; runs that are not cannot be
	// counted together, and pairing them with the other side means nothing.
	for name, runs := range map[string][]*report{"A": a, "B": b} {
		for i, r := range runs[1:] {
			if r.PogoSHA256 != runs[0].PogoSHA256 {
				c.Notes = append(c.Notes, fmt.Sprintf("%s 的第 %d 次运行和第 1 次不是同一个 pogo 程序：这一边混了两个构建", name, i+2))
			}
			if r.Model != runs[0].Model {
				c.Notes = append(c.Notes, fmt.Sprintf("%s 的第 %d 次运行用的模型是 %s，第 1 次是 %s：这一边混了两个模型", name, i+2, r.Model, runs[0].Model))
			}
			if on, first := switchText(r.switches()), switchText(runs[0].switches()); on != first {
				c.Notes = append(c.Notes, fmt.Sprintf("%s 的第 %d 次运行开着的开关是 %s，第 1 次是 %s：这一边混了两种配置", name, i+2, on, first))
			}
		}
	}
	if c.A.PogoSHA256 == c.B.PogoSHA256 {
		c.Notes = append(c.Notes, "两边是同一个 pogo 程序：这份比较量的是同一个构建两次结果之间的波动")
	}
	for name, s := range map[string]side{"A": c.A, "B": c.B} {
		for i, o := range s.Outcomes {
			if o != "settled" {
				c.Notes = append(c.Notes, fmt.Sprintf("%s 的第 %d 次运行结局是 %s，没有正常结束，它没通过的检查不一定是构建的问题", name, i+1, o))
			}
		}
	}
	sort.Strings(c.Notes)
	return c, nil
}

func compareResults(dirA, dirB, out string) error {
	a, err := loadRuns(dirA)
	if err != nil {
		return err
	}
	b, err := loadRuns(dirB)
	if err != nil {
		return err
	}
	c, err := compareRuns(dirA, a, dirB, b)
	if err != nil {
		return err
	}
	md := c.markdown()
	fmt.Print(md)
	if out == "" {
		return nil
	}
	if err := os.MkdirAll(out, 0o755); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(out, "compare.json"), raw, 0o644); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(out, "compare.md"), []byte(md), 0o644)
}

var changeMarks = map[string]string{
	changeNone:     "",
	changeFlipDown: "⬇ 翻转：A 每次都过，B 每次都不过",
	changeFlipUp:   "⬆ 翻转：A 每次都不过，B 每次都过",
	changeDown:     "↓ 少了",
	changeUp:       "↑ 多了",
}

func passLine(p []passAtK, tasks bool) string {
	if len(p) == 0 {
		return "—"
	}
	pick := func(x passAtK) float64 {
		if tasks {
			return x.Tasks
		}
		return x.Checks
	}
	last := p[len(p)-1]
	if last.K == 1 {
		return percent(pick(p[0]))
	}
	return fmt.Sprintf("%s / %s", percent(pick(p[0])), percent(pick(last)))
}

// timeoutText and parallelText say "not recorded" for a report written before
// the runner recorded them, rather than a zero that reads as a measurement.
func timeoutText(ms int64) string {
	if ms <= 0 {
		return "未记录"
	}
	return fmtMS(ms)
}

func parallelText(n int) string {
	if n <= 0 {
		return "未记录"
	}
	return fmt.Sprint(n)
}

func (c *comparison) markdown() string {
	var b strings.Builder
	fmt.Fprintf(&b, "# assistant-eval 成对比较：%s\n\n", c.Workload)
	fmt.Fprintf(&b, "目标 `%s`，检查版本 v%d。A 是基准，B 是要看的那一个。\n\n", c.Target, c.ChecksVersion)
	label := func(s side) string {
		if s.Label != "" {
			return s.Label + "（`" + shortHash(s.PogoSHA256) + "`）"
		}
		return "`" + shortHash(s.PogoSHA256) + "`"
	}
	b.WriteString("| | A | B |\n| --- | --- | --- |\n")
	fmt.Fprintf(&b, "| 结果 | %s | %s |\n", c.A.Dir, c.B.Dir)
	fmt.Fprintf(&b, "| 构建 | %s | %s |\n", label(c.A), label(c.B))
	fmt.Fprintf(&b, "| 模型 | `%s` | `%s` |\n", c.A.Model, c.B.Model)
	fmt.Fprintf(&b, "| 运行次数 | %d | %d |\n", c.A.Runs, c.B.Runs)
	fmt.Fprintf(&b, "| 每次时限 / 同时运行 / 速度 | %s / %s / ×%g | %s / %s / ×%g |\n",
		timeoutText(c.A.TimeoutMS), parallelText(c.A.Parallel), c.A.Speed, timeoutText(c.B.TimeoutMS), parallelText(c.B.Parallel), c.B.Speed)
	fmt.Fprintf(&b, "| 开着的开关 | %s | %s |\n", switchText(c.A.Switches), switchText(c.B.Switches))
	fmt.Fprintf(&b, "| 任务：平均通过率 / 每次都过 | %s | %s |\n", passLine(c.A.PassK, true), passLine(c.B.PassK, true))
	fmt.Fprintf(&b, "| 检查：平均通过率 / 每次都过 | %s | %s |\n", passLine(c.A.PassK, false), passLine(c.B.PassK, false))

	b.WriteString("\n## 除了构建，两边还有什么不同\n\n")
	if len(c.Notes) == 0 {
		b.WriteString("没有：模型、次数、时限、同时运行数、速度、服务参数和开着的开关都一样。\n")
	}
	for _, n := range c.Notes {
		fmt.Fprintf(&b, "- %s\n", n)
	}

	b.WriteString("\n## 翻转\n\n“翻转”指一边每次都过、另一边每次都不过；“通过次数变了”是没到翻转的变化，单看它分不清是构建的差别还是运行之间的波动。" +
		"“按运行配对”把 A 的第 i 次和 B 的第 i 次对在一起，数同一项一边过一边不过的次数；两个方向的数差不多时，两个构建没有可见的差别。\n\n")
	b.WriteString("| 口径 | 变差（A 过，B 不过） | 变好（A 不过，B 过） | 总数 |\n| --- | --- | --- | --- |\n")
	row := func(name string, n changeCounts) {
		fmt.Fprintf(&b, "| %s：翻转 | %d | %d | %d 项 |\n", name, n.FlipDown, n.FlipUp, n.Items)
		fmt.Fprintf(&b, "| %s：通过次数变了 | %d | %d | %d 项 |\n", name, n.Down, n.Up, n.Items)
		fmt.Fprintf(&b, "| %s：按运行配对（%d 对） | %d | %d | %d 项次 |\n", name, n.PairedRuns, n.PairedDown, n.PairedUp, n.PairedTotal)
	}
	row("任务", c.TaskCount)
	row("检查", c.CheckCount)

	table := func(title string, pairs []pairedItem, check bool) {
		fmt.Fprintf(&b, "\n## %s\n\n有变化的排在前面。\n\n", title)
		sorted := append([]pairedItem(nil), pairs...)
		rank := map[string]int{changeFlipDown: 0, changeFlipUp: 1, changeDown: 2, changeUp: 3, changeNone: 4}
		sort.SliceStable(sorted, func(i, j int) bool { return rank[sorted[i].Change] < rank[sorted[j].Change] })
		if check {
			b.WriteString("| 任务 | 检查 | A | B | 变化 |\n| --- | --- | --- | --- | --- |\n")
		} else {
			b.WriteString("| 任务 | 类别 | A | B | 变化 |\n| --- | --- | --- | --- | --- |\n")
		}
		for _, p := range sorted {
			second := p.Category
			name := p.Task + " " + p.Title
			if check {
				second, name = "`"+p.Check+"`", p.Task
			}
			fmt.Fprintf(&b, "| %s | %s | %d / %d %s | %d / %d %s | %s |\n", name, second,
				p.A.Passed, p.A.Runs, marks(p.A.Results), p.B.Passed, p.B.Runs, marks(p.B.Results), changeMarks[p.Change])
		}
	}
	table("任务", c.Tasks, false)
	table("检查", c.Checks, true)
	return b.String()
}
