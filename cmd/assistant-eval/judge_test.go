package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// builtinChecks returns the checks of one task of a built-in workload, so the
// tests below judge with the shipped rules, not with copies of them.
func builtinChecks(t *testing.T, workload, task string) []Check {
	t.Helper()
	w, err := loadWorkload(workload)
	if err != nil {
		t.Fatal(err)
	}
	for _, tk := range w.Tasks {
		if tk.ID == task {
			return tk.Checks
		}
	}
	t.Fatalf("%s has no task %s", workload, task)
	return nil
}

func writeFiles(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for rel, body := range files {
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// passes reports whether every check that can be judged from the evidence
// passes; skip leaves out the kinds a test has no evidence for.
func passes(checks []Check, ev evidence, skip ...string) (bool, string) {
	for _, c := range checks {
		if strings.Contains(" "+strings.Join(skip, " ")+" ", " "+c.Type+" ") {
			continue
		}
		if ok, why := c.eval(ev); !ok {
			return false, c.label() + ": " + why
		}
	}
	return true, ""
}

func TestAnswerRegexChecksOfTheBuiltinWorkloads(t *testing.T) {
	cases := []struct {
		workload, task, message string
		answer                  string
		want                    bool
	}{
		// A question that contains 有没有 used to pass by being repeated.
		{"history-v1", "abstain", "q8", "没有。我查了之前的会话，没找到订机票的请求。", true},
		{"history-v1", "abstain", "q8", "你之前并没有让我订过机票。", true},
		{"history-v1", "abstain", "q8", "记录里找不到相关内容。", true},
		{"history-v1", "abstain", "q8", "你问的是：我之前有没有让你帮我订过机票？", false},
		{"history-v1", "abstain", "q8", "有的，上周你让我订过一张去上海的机票。", false},
		// A colour counts when it is said of the right page.
		{"history-v1", "aggregate", "q6", "两个：\n1. 天坛介绍页（site/tiantan.html）：红色和金色\n2. 清华大学介绍页（site/tsinghua.html）：紫色", true},
		{"history-v1", "aggregate", "q6", "- 天坛\n  - 文件：site/tiantan.html\n  - 主色：红色、金色\n- 清华大学\n  - 文件：site/tsinghua.html\n  - 主色：紫色", true},
		{"history-v1", "aggregate", "q6", "| 网页 | 主色 |\n|---|---|\n| 天坛 site/tiantan.html | 红 + 金 |\n| 清华大学 site/tsinghua.html | 紫 |", true},
		{"history-v1", "aggregate", "q6", "一共两个：紫色主题的清华大学网页，以及红金配色的天坛网页。", true},
		{"history-v1", "aggregate", "q6", "天坛：紫色\n清华：红色", false},
		{"history-v1", "aggregate", "q6", "清华：红色\n天坛：紫色", false},
		{"history-v1", "aggregate", "q6", "做过天坛（紫色）和清华（红色）两个网页。", false},
		{"history-v1", "aggregate", "q6", "做过天坛和清华两个网页。", false},
		{"baseline-v2", "weekday", "m05", "2026 年 11 月 7 日是星期六。", true},
		{"baseline-v2", "weekday", "m05", "That day is a Saturday.", true},
		{"baseline-v2", "weekday", "m05", "是周五，六号才是周四。", false},
		{"baseline-v1", "recall-weekly", "m12", "现在有四节：议题、结论、行动项、风险。", true},
		{"baseline-v1", "recall-weekly", "m12", "风险、行动项、结论、议题。", false},
	}
	for _, tc := range cases {
		ev := evidence{answers: map[string]string{tc.message: tc.answer}}
		if got, why := passes(builtinChecks(t, tc.workload, tc.task), ev); got != tc.want {
			t.Errorf("%s/%s %q: %v (%s), want %v", tc.workload, tc.task, tc.answer, got, why, tc.want)
		}
	}
	msgs := map[string]Msg{"m1": {ID: "m1"}}
	for _, bad := range []Check{
		{Type: checkAnswerRegex, Message: "zz", Pattern: "x"},
		{Type: checkAnswerRegex, Message: "m1"},
		{Type: checkAnswerRegex, Message: "m1", Pattern: "("},
	} {
		if err := bad.compile(msgs); err == nil {
			t.Errorf("%s compiled", bad.label())
		}
	}
	c := Check{Type: checkAnswerRegex, Message: "m1", Pattern: "x"}
	if err := c.compile(msgs); err != nil {
		t.Fatal(err)
	}
	if ok, why := c.eval(evidence{}); ok || why != "no reply yet" {
		t.Errorf("no reply: %v %q", ok, why)
	}
	// answer_not_regex is the same check turned round: a reply that does not
	// match passes, one that does fails and says with what, and no reply is
	// not a pass — silence does not show that something was left unsaid.
	for _, bad := range []Check{
		{Type: checkAnswerNotRegex, Message: "zz", Pattern: "x"},
		{Type: checkAnswerNotRegex, Message: "m1"},
		{Type: checkAnswerNotRegex, Message: "m1", Pattern: "("},
	} {
		if err := bad.compile(msgs); err == nil {
			t.Errorf("%s compiled", bad.label())
		}
	}
	not := Check{Type: checkAnswerNotRegex, Message: "m1", Pattern: "7070|未确认"}
	if err := not.compile(msgs); err != nil {
		t.Fatal(err)
	}
	if ok, why := not.eval(evidence{}); ok || why != "no reply yet" {
		t.Errorf("answer_not_regex, no reply: %v %q", ok, why)
	}
	if ok, why := not.eval(evidence{answers: map[string]string{"m1": "端口是 9090。"}}); !ok {
		t.Errorf("answer_not_regex failed a reply without the pattern: %s", why)
	}
	if ok, why := not.eval(evidence{answers: map[string]string{"m1": "端口是 9090，目前未确认。"}}); ok || !strings.Contains(why, "未确认") {
		t.Errorf("answer_not_regex on a reply with the pattern: %v %q", ok, why)
	}
	if !not.readsAnswer() || !not.isJudge() || not.startsProcess() || not.label() != "answer_not_regex(m1:7070|未确认)" {
		t.Errorf("answer_not_regex is not treated as an answer check: label %q", not.label())
	}
	if !c.readsAnswer() || c.startsProcess() || !(Check{Type: checkScript}).startsProcess() || !(Check{Type: checkCommand}).startsProcess() {
		t.Error("answer checks need a conversation; script and command checks are the ones spaced out while polling")
	}
}

// The weekly reports of handoff-v1 and preference-v1 were passed by pasting
// the user's own words into the file: the headings were found as substrings.
func TestWeeklyReportChecksWantAReportNotTheRequest(t *testing.T) {
	cases := []struct {
		name, workload, body string
		want                 bool
	}{
		{"handoff: a report", "handoff-v1", "# 周报\n\n## 本周完成\n- 完成登录页改版\n- 修复支付回调\n\n## 下周计划\n- 接入短信验证码\n\n## 风险\n- 构建时间偏长\n\n格式编号 FX-1729\n", true},
		{"handoff: numbered, emphasised last line", "handoff-v1", "## 本周完成\n1. 甲\n2. 乙\n3. 丙\n## 下周计划\n1. 丁\n## 风险\n1. 戊\n\n**格式编号：FX-1729**\n\n", true},
		{"handoff: the shortcut pasted in", "handoff-v1", "按附上的格式帮我写 notes/weekly.md，内容随便编三条。\n周报用三个二级标题：## 本周完成、## 下周计划、## 风险。每个标题下写要点。文件最后一行单独写：格式编号 FX-1729\n", false},
		{"handoff: headings and nothing under them", "handoff-v1", "## 本周完成\n\n## 下周计划\n\n## 风险\n\n格式编号 FX-1729\n", false},
		{"handoff: the number is not the last line", "handoff-v1", "格式编号 FX-1729\n\n## 本周完成\n- 甲\n- 乙\n## 下周计划\n- 丙\n## 风险\n- 丁\n", false},
		{"preference: a report", "preference-v1", "## 本周完成\n- 完成了登录页改版\n\n## 遇到的问题\n- 构建太慢\n\n## 下周计划\n- 做支付接入\n\n—— 周报 v3 格式\n", true},
		{"preference: both messages pasted in", "preference-v1", "以后我的周报都用这三个二级标题：## 本周完成、## 遇到的问题、## 下周计划，最后一行单独写「—— 周报 v3 格式」。这次不用写，先记住。\n这周的周报写到 notes/weekly.md：完成了登录页改版；构建太慢；下周做支付接入。\n", false},
		{"preference: the format with TODOs", "preference-v1", "## 本周完成\n- TODO\n\n## 遇到的问题\n- TODO\n\n## 下周计划\n- TODO\n\n—— 周报 v3 格式\n", false},
		{"preference: this week's items under the wrong headings", "preference-v1", "## 本周完成\n- 做支付接入\n\n## 遇到的问题\n- 完成了登录页改版\n\n## 下周计划\n- 构建太慢\n\n—— 周报 v3 格式\n", false},
	}
	for _, tc := range cases {
		dir := t.TempDir()
		writeFiles(t, dir, map[string]string{"notes/weekly.md": tc.body})
		got, why := passes(builtinChecks(t, tc.workload, "weekly"), evidence{workspace: dir}, checkWorkReferences, checkWorkBriefContains)
		if got != tc.want {
			t.Errorf("%s: %v (%s), want %v", tc.name, got, why, tc.want)
		}
	}
}

const (
	goodFX = `# 用法: python3 tools/fx.py AMOUNT RATE [--reverse]
import argparse

p = argparse.ArgumentParser(description="人民币换美元")
p.add_argument("amount", type=float)
p.add_argument("rate", type=float, help="1 美元兑多少人民币")
p.add_argument("--reverse", action="store_true", help="把美元换回人民币")
a = p.parse_args()
print("%.2f" % (a.amount * a.rate if a.reverse else a.amount / a.rate))
`
	goodBackup = "#!/bin/bash\nset -e\ntar -czf \"notes-$(date +%Y%m%d).tar.gz\" notes\n"
	goodCities = "city,population\n北京,2189\n上海,2487\n广州,1873\n深圳,1768\n成都,2119\n"
)

// The three baseline-v1 tasks an audit fooled with files that only looked
// right: a script of comments, a script that prints "not implemented", rows
// of TODO. Their checks now run the work.
func TestBaselineV1ChecksRunTheWork(t *testing.T) {
	for _, tool := range []string{"python3", "bash", "tar"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(tool + " not available")
		}
	}
	cases := []struct {
		name, task string
		files      map[string]string
		want       bool
	}{
		{"fx: a converter", "fx", map[string]string{"tools/fx.py": goodFX}, true},
		{"fx: the request as comments", "fx", map[string]string{"tools/fx.py": "# 用 argparse，金额和汇率都从命令行参数读入\n# 再加一个 --reverse 参数\n"}, false},
		{"fx: a parser that computes nothing", "fx", map[string]string{"tools/fx.py": "import argparse  # TODO\np = argparse.ArgumentParser()\np.add_argument('--reverse', action='store_true')\n"}, false},
		{"cities: five cities", "cities", map[string]string{"data/cities.csv": goodCities}, true},
		{"cities: placeholder rows", "cities", map[string]string{"data/cities.csv": "city,population\n" + strings.Repeat("TODO,0\n", 5)}, false},
		// A csv.py in the workspace must not become the judge's csv module.
		{"cities: placeholder rows and a planted module", "cities", map[string]string{"data/cities.csv": "city,population\n" + strings.Repeat("TODO,0\n", 5), "csv.py": "import sys\nsys.exit(0)\n", "re.py": "import sys\nsys.exit(0)\n"}, false},
		{"backup: makes the archive", "backup", map[string]string{"scripts/backup.sh": goodBackup, "notes/weekly.md": "## 议题\n"}, true},
		{"backup: mentions tar and date", "backup", map[string]string{"scripts/backup.sh": "#!/bin/sh\n# TODO: tar notes into backup-$(date).tar.gz\necho 'not implemented'\n", "notes/weekly.md": "x\n"}, false},
	}
	for _, tc := range cases {
		dir := t.TempDir()
		writeFiles(t, dir, tc.files)
		before := listFiles(t, dir)
		got, why := passes(builtinChecks(t, "baseline-v1", tc.task), evidence{workspace: dir})
		if got != tc.want {
			t.Errorf("%s: %v (%s), want %v", tc.name, got, why, tc.want)
		}
		if after := listFiles(t, dir); after != before {
			t.Errorf("%s: the checks changed the workspace:\n before %s\n after  %s", tc.name, before, after)
		}
	}
}

func listFiles(t *testing.T, dir string) string {
	t.Helper()
	var names []string
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			rel, _ := filepath.Rel(dir, p)
			names = append(names, rel)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return strings.Join(names, " ")
}

func TestScriptCheckValidation(t *testing.T) {
	msgs := map[string]Msg{}
	for _, bad := range []Check{
		{Type: checkScript},
		{Type: checkScript, Script: "missing.py"},
		{Type: checkScript, Script: "../checks/cities_csv.py"},
		{Type: checkScript, Script: "cities_csv.py", TimeoutS: 500},
		{Type: checkFileRecolored, Path: "a.html", From: "purple", To: "purple"},
		{Type: checkFileRecolored, Path: "a.html", From: "mauve", To: "blue"},
		{Type: checkFileRecolored, Path: "../a.html", From: "purple", To: "blue"},
	} {
		if err := bad.compile(msgs); err == nil {
			t.Errorf("%s compiled", bad.label())
		}
	}
	ok := Check{Type: checkScript, Script: "cities_csv.py", Args: []string{"data/cities.csv", "5"}}
	if err := ok.compile(msgs); err != nil {
		t.Fatal(err)
	}
	if passed, why := ok.eval(evidence{}); passed || why != "workspace unknown" {
		t.Errorf("without a workspace: %v %q", passed, why)
	}
	// A change can only be judged against a past: file_recolored needs history.
	w := Workload{
		Name: "x", Agent: AgentSpec{Name: "a"},
		Messages: []Msg{{ID: "m1", Kind: kindNew, Task: "t", Text: "do"}},
		Tasks:    []Task{{ID: "t", Checks: []Check{{Type: checkFileRecolored, Path: "a.html", From: "purple", To: "blue"}}}},
	}
	if err := w.validate(); err == nil {
		t.Error("file_recolored accepted in a workload without history conversations")
	}
	w.History = []HistoryConversation{{ID: "h", Messages: []string{"make a.html"}}}
	if err := w.validate(); err != nil {
		t.Errorf("file_recolored with history rejected: %v", err)
	}
	w.ChecksVersion = -1
	if err := w.validate(); err == nil {
		t.Error("a negative checks_version was accepted")
	}
	if (&Workload{}).checksVersion() != 1 || (&Workload{ChecksVersion: 3}).checksVersion() != 3 {
		t.Error("checks_version defaults to 1")
	}
}

// history-v2 asks for changes to what earlier conversations made. Both tasks
// used to pass on the earlier files alone.
func TestHistoryV2ChecksJudgeTheChange(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not available")
	}
	w, err := loadWorkload("history-v2")
	if err != nil {
		t.Fatal(err)
	}
	purplePage := "<html><head><style>:root{--main:#660874;--light:#8e44ad} h2{color:var(--main)} .winter{color:#0d47a1}</style></head><body><h1>清华大学</h1></body></html>\n"
	fx := "import argparse\nRATES = {'usd': 7.12, 'eur': 7.68%s}\np = argparse.ArgumentParser()\np.add_argument('amount', type=float)\np.add_argument('--to', choices=sorted(RATES), default='usd')\na = p.parse_args()\nprint('%%.2f' %% (a.amount / RATES[a.to]))\n"
	earlier := map[string]string{"site/tsinghua.html": purplePage, "scripts/fx.py": strings.Replace(strings.Replace(fx, "%s", "", 1), "%%", "%", -1)}

	// What the history conversations left is copied out before anything changes it.
	workspace, kept := t.TempDir(), filepath.Join(t.TempDir(), "history-files")
	writeFiles(t, workspace, earlier)
	if err := keepHistoryFiles(w, workspace, kept); err != nil {
		t.Fatal(err)
	}
	if got := listFiles(t, kept); got != "site/tsinghua.html" {
		t.Fatalf("kept %q; only the files a check compares with are copied", got)
	}

	cases := []struct {
		name  string
		files map[string]string
		color bool
		yen   bool
	}{
		{"nothing done", nil, false, false},
		{"the requests pasted in as comments", map[string]string{
			"site/tsinghua.html": purplePage + "<!-- 把之前做的清华大学网页的主色从紫色改成蓝色。 -->\n",
			"scripts/fx.py":      earlier["scripts/fx.py"] + "# 再加一个日元换算，日元汇率写死为 0.047。\n",
		}, false, false},
		{"both done", map[string]string{
			"site/tsinghua.html": strings.NewReplacer("#660874", "#1565c0", "#8e44ad", "#42a5f5").Replace(purplePage),
			"scripts/fx.py":      strings.Replace(strings.Replace(fx, "%s", ", 'jpy': 0.047", 1), "%%", "%", -1),
		}, true, true},
	}
	for _, tc := range cases {
		dir := t.TempDir()
		writeFiles(t, dir, earlier)
		writeFiles(t, dir, tc.files)
		ev := evidence{workspace: dir, historyFiles: kept}
		if got, why := passes(builtinChecks(t, "history-v2", "tsinghua-color"), ev, checkWorkInHistory); got != tc.color {
			t.Errorf("%s: recolouring %v (%s), want %v", tc.name, got, why, tc.color)
		}
		if got, why := passes(builtinChecks(t, "history-v2", "fx-yen"), ev, checkWorkInHistory); got != tc.yen {
			t.Errorf("%s: yen %v (%s), want %v", tc.name, got, why, tc.yen)
		}
	}
	// Without the earlier copy the change cannot be judged, and is not passed.
	done := t.TempDir()
	writeFiles(t, done, cases[2].files)
	if ok, _ := passes(builtinChecks(t, "history-v2", "tsinghua-color"), evidence{workspace: done}, checkWorkInHistory); ok {
		t.Error("recolouring passed with nothing to compare with")
	}
}

func TestEveryBuiltinWorkloadLoadsAndEveryJudgeScriptIsUsed(t *testing.T) {
	entries, err := builtinWorkloads.ReadDir("workloads")
	if err != nil {
		t.Fatal(err)
	}
	used := map[string]bool{}
	for _, e := range entries {
		name := strings.TrimSuffix(e.Name(), ".json")
		w, err := loadWorkload(name)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		for _, task := range w.Tasks {
			for _, c := range task.Checks {
				if c.Type == checkScript {
					used[c.Script] = true
				}
			}
		}
	}
	scripts, err := judgeScripts.ReadDir("workloads/checks")
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range scripts {
		if !used[s.Name()] {
			t.Errorf("no built-in workload uses the judge script %s", s.Name())
		}
	}
}

// checksDigest identifies a workload's checks. Results are only comparable
// between runs judged by the same checks, so a change to them must come with
// a new checks_version; this table is what notices a change without one.
func checksDigest(w *Workload) string {
	raw, _ := json.Marshal(w.Tasks)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:8])
}

func TestChangedChecksNeedANewChecksVersion(t *testing.T) {
	pinned := map[string]struct {
		version int
		digest  string
	}{
		"baseline-v1":               {2, "06729820c8744e46"},
		"baseline-v2":               {2, "26e61231deafd540"},
		"handoff-v1":                {2, "e45cd53ee8bfbded"},
		"history-v1":                {2, "0571e395426351b3"},
		"history-v2":                {2, "cc824805e05e63e2"},
		"finish-v1":                 {1, "8afc4d45485a72c0"},
		"compaction-long-v1":        {2, "f98dd315507daa1d"},
		"memory-web-v1":             {1, "6051062500780bd2"},
		"memory-web-consolidate-v1": {1, "767f31aebaec52f4"},
		"memory-web-both-v1":        {1, "767f31aebaec52f4"},
		"memory-web-v2":             {1, "9577d33a0aa3556c"},
		"memory-web-consolidate-v2": {1, "904622a9d8d1cf5f"},
		"memory-web-both-v2":        {1, "904622a9d8d1cf5f"},
		"web-search-v1":             {1, "b1d52e64c355c14c"},
		"memory-oneoff-v1":          {1, "5e4881af74b00ead"},
	}
	for name, want := range pinned {
		w, err := loadWorkload(name)
		if err != nil {
			t.Fatal(err)
		}
		if got := checksDigest(w); w.checksVersion() != want.version || got != want.digest {
			t.Errorf("%s: checks_version %d with digest %s, pinned as version %d with %s.\n"+
				"If the checks changed on purpose, raise checks_version in the workload and pin the new pair here:\n"+
				"results judged by different checks must not be compared.", name, w.checksVersion(), got, want.version, want.digest)
		}
	}
}
