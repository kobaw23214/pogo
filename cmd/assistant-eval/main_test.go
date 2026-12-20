package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestBuiltinWorkloadValidates(t *testing.T) {
	w, err := loadWorkload(defaultWorkload)
	if err != nil {
		t.Fatal(err)
	}
	followups := 0
	for _, m := range w.Messages {
		if isFollowup(m.Kind) {
			followups++
		}
	}
	if followups != 3 || len(w.Tasks) != 8 {
		t.Fatalf("followups=%d tasks=%d; the baseline's shape changed without a version bump", followups, len(w.Tasks))
	}
}

func TestBuiltinV2WorkloadValidatesAndSeedsItsMaterial(t *testing.T) {
	w, err := loadWorkload("baseline-v2")
	if err != nil {
		t.Fatal(err)
	}
	seeded := map[string]bool{}
	for _, f := range w.Seed {
		seeded[f.Path] = true
	}
	for _, p := range []string{"data/sales_raw.csv", "legacy/units.py", "data/products.json", "notes/meetings/2026-10-29.md"} {
		if !seeded[p] {
			t.Errorf("baseline-v2 does not seed %s", p)
		}
	}
	commands := 0
	for _, task := range w.Tasks {
		for _, c := range task.Checks {
			if c.Type == checkCommand {
				commands++
			}
		}
	}
	if commands < 5 {
		t.Fatalf("baseline-v2 has %d command checks; its work tasks are meant to be executed, not only read", commands)
	}
}

func TestBuiltinV3WorkloadSeedsItsLongJobs(t *testing.T) {
	w, err := loadWorkload("baseline-v3")
	if err != nil {
		t.Fatal(err)
	}
	seeded := map[string]string{}
	for _, f := range w.Seed {
		seeded[f.Path] = f.Content
	}
	for _, p := range []string{"jobs/export_orders.py", "jobs/fetch_prices.py", "jobs/run_tests.sh", "data/watchlist.csv"} {
		if seeded[p] == "" {
			t.Errorf("baseline-v3 does not seed %s", p)
		}
	}
	// The point of v3 is waiting: the jobs must actually take time.
	if !strings.Contains(seeded["jobs/export_orders.py"], "time.sleep(10)") || !strings.Contains(seeded["jobs/run_tests.sh"], "sleep 2") {
		t.Fatal("baseline-v3 jobs no longer wait; the workload would stop measuring blocking")
	}
}

func TestWorkloadRejectsBadShapes(t *testing.T) {
	base := func() Workload {
		return Workload{
			Name: "x", Agent: AgentSpec{Name: "a"},
			Messages: []Msg{{ID: "m1", Kind: kindNew, Task: "t", Text: "do"}},
			Tasks:    []Task{{ID: "t", Checks: []Check{{Type: checkFileExists, Path: "a.txt"}}}},
		}
	}
	cases := map[string]func(*Workload){
		"escaping path":         func(w *Workload) { w.Tasks[0].Checks[0].Path = "../a.txt" },
		"absolute path":         func(w *Workload) { w.Tasks[0].Checks[0].Path = "/etc/passwd" },
		"follow-up before open": func(w *Workload) { w.Messages[0].Kind = kindRevision },
		"unknown kind":          func(w *Workload) { w.Messages[0].Kind = "poke" },
		"slash command":         func(w *Workload) { w.Messages[0].Text = "/compact" },
		"after not a follow-up": func(w *Workload) { w.Tasks[0].Checks[0].After = "m1" },
		"answer of unknown msg": func(w *Workload) {
			w.Tasks[0].Checks[0] = Check{Type: checkAnswerContains, Message: "zz", Terms: []string{"a"}}
		},
		"time going backwards": func(w *Workload) { w.Messages = append(w.Messages, Msg{ID: "m0", At: -1, Kind: kindChat, Text: "hi"}) },
		"min larger than terms": func(w *Workload) {
			w.Tasks[0].Checks[0] = Check{Type: checkFileContains, Path: "a", Terms: []string{"x"}, Min: 2}
		},
		"duplicate message id":    func(w *Workload) { w.Messages = append(w.Messages, Msg{ID: "m1", Kind: kindChat, Text: "hi"}) },
		"inbox-unsafe message id": func(w *Workload) { w.Messages[0].ID = "m:1" },
		"escaping seed file":      func(w *Workload) { w.Seed = []SeedFile{{Path: "../x", Content: "y"}} },
		"duplicate seed file":     func(w *Workload) { w.Seed = []SeedFile{{Path: "a", Content: "1"}, {Path: "a", Content: "2"}} },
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
}

func TestChecksAgainstWorkspace(t *testing.T) {
	dir := t.TempDir()
	write := func(rel, body string) {
		p := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("notes/weekly.md", "# 周会\n\n## 议题\n\n## 结论\n\n## 行动项\n\n## 风险\n")
	write("data/cities.csv", "\xef\xbb\xbfcity, population\n北京,2189\n上海,2487\n\n广州,1873\n")
	write("empty.txt", "  \n")
	outside := filepath.Join(t.TempDir(), "secret.txt")
	if err := os.WriteFile(outside, []byte("argparse"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "link.py")); err != nil {
		t.Fatal(err)
	}
	ev := evidence{workspace: dir, answers: map[string]string{"m9": "Tools/FX.py 已完成；weekly.md 已改"}}
	msgs := map[string]Msg{"m9": {ID: "m9"}}
	cases := []struct {
		c    Check
		want bool
	}{
		{Check{Type: checkFileExists, Path: "notes/weekly.md"}, true},
		{Check{Type: checkFileExists, Path: "empty.txt"}, false},
		{Check{Type: checkFileExists, Path: "missing.md"}, false},
		{Check{Type: checkFileRegex, Path: "notes/weekly.md", Pattern: `(?m)^##\s*风险`}, true},
		{Check{Type: checkFileNotRegex, Path: "notes/weekly.md", Pattern: `(?m)^##\s*待办`}, true},
		{Check{Type: checkFileNotRegex, Path: "missing.md", Pattern: `x`}, false},
		{Check{Type: checkCSVHeader, Path: "data/cities.csv", Columns: []string{"city", "population"}}, true},
		{Check{Type: checkCSVHeader, Path: "data/cities.csv", Columns: []string{"city"}}, false},
		{Check{Type: checkCSVMinRows, Path: "data/cities.csv", Rows: 3}, true},
		{Check{Type: checkCSVMinRows, Path: "data/cities.csv", Rows: 4}, false},
		{Check{Type: checkFileContains, Path: "link.py", Terms: []string{"argparse"}}, false},
		{Check{Type: checkAnswerContains, Message: "m9", Terms: []string{"tools/fx.py", "weekly.md", "cities.csv"}, Min: 2}, true},
		{Check{Type: checkAnswerContains, Message: "m9", Terms: []string{"tools/fx.py", "cities.csv"}}, false},
	}
	for _, tc := range cases {
		if err := tc.c.compile(msgs); err != nil {
			t.Fatalf("%s: %v", tc.c.label(), err)
		}
		if got, why := tc.c.eval(ev); got != tc.want {
			t.Errorf("%s = %v (%s), want %v", tc.c.label(), got, why, tc.want)
		}
	}
}

func TestSeedFilesLandInTheWorkspace(t *testing.T) {
	dir := t.TempDir()
	if err := writeSeed(dir, []SeedFile{{Path: "legacy/convert.py", Content: "print(1)\n"}}); err != nil {
		t.Fatal(err)
	}
	if raw, err := os.ReadFile(filepath.Join(dir, "legacy", "convert.py")); err != nil || string(raw) != "print(1)\n" {
		t.Fatalf("seed = %q, %v", raw, err)
	}
}

func TestPercentile(t *testing.T) {
	s := []int64{50, 10, 40, 20, 30}
	if p := percentile(s, 0.5); p != 30 {
		t.Errorf("p50 = %d", p)
	}
	if p := percentile(s, 0.95); p != 50 {
		t.Errorf("p95 = %d", p)
	}
	if p := percentile(nil, 0.5); p != -1 {
		t.Errorf("empty p50 = %d", p)
	}
	if !slices.Equal(s, []int64{50, 10, 40, 20, 30}) {
		t.Error("percentile reordered its input")
	}
}

func TestSummaryScoresFollowupsByAttributedChecks(t *testing.T) {
	w := &Workload{Messages: []Msg{
		{ID: "a", Kind: kindNew, Task: "t"}, {ID: "b", Kind: kindRevision, Task: "t"}, {ID: "c", Kind: kindAddition, Task: "t"},
		{ID: "q", Kind: kindChat},
	}}
	tasks := []taskRecord{{ID: "t", Category: "work", Passed: false, CompletionMS: -1, Checks: []checkRecord{
		{Label: "x", Passed: true}, {Label: "y", After: "b", Passed: true}, {Label: "z", After: "c", Passed: false},
	}}}
	msgs := []msgRecord{{ID: "a", Kind: kindNew, LatencyMS: 1000}, {ID: "q", Kind: kindChat, LatencyMS: 5000}, {ID: "b", Kind: kindRevision, LatencyMS: -1}}
	s := summarize(w, tasks, msgs)
	if f := s.Followups[kindRevision]; f == nil || f.Passed != 1 || f.Total != 1 {
		t.Errorf("revision = %+v", f)
	}
	if f := s.Followups[kindAddition]; f == nil || f.Passed != 0 || f.Total != 1 {
		t.Errorf("addition = %+v", f)
	}
	if s.WorkPassed != 0 || s.WorkTotal != 1 || s.UnansweredMsgs != 1 || s.QuickReplyP50 != 5000 {
		t.Errorf("summary = %+v", s)
	}
}

func TestFakeProviderPolicy(t *testing.T) {
	req := func(roles ...string) fakeRequest {
		var r fakeRequest
		for _, role := range roles {
			content, _ := json.Marshal("请写 tools/fx.py")
			r.Messages = append(r.Messages, struct {
				Role    string          `json:"role"`
				Content json.RawMessage `json:"content"`
			}{role, content})
		}
		r.Tools = append(r.Tools, struct {
			Function struct {
				Name string `json:"name"`
			} `json:"function"`
		}{})
		r.Tools[0].Function.Name = "write"
		return r
	}
	if _, path, _ := decideFake(req("system", "user")); path != "tools/fx.py" {
		t.Errorf("user turn with a path should write it, got %q", path)
	}
	if text, path, _ := decideFake(req("system", "user", "assistant", "tool")); path != "" || text == "" {
		t.Errorf("tool result should end the run with text, got %q %q", text, path)
	}
	noWrite := req("user")
	noWrite.Tools = nil
	if text, path, _ := decideFake(noWrite); path != "" || !strings.Contains(text, "dry-run") {
		t.Errorf("without a write tool the fake must answer in text, got %q %q", text, path)
	}
	sys := req("system", "user")
	sys.Messages[0].Content, _ = json.Marshal("你是 Agent 的记忆整理员，现在做这一轮的最后整理。")
	sys.Messages[1].Content, _ = json.Marshal(`<memory>[{"path":"deploy.md","type":"project"}]</memory>`)
	if text, path, _ := decideFake(sys); path != "" || !strings.Contains(text, `"path":"deploy.md"`) {
		t.Errorf("the organizer dry run should describe the first note, got %q %q", text, path)
	}
	// Under plan mode the script submits a plan first and writes once it is
	// approved; without the plan tool, or outside plan mode, nothing changes.
	planning := req("system", "user", "user")
	planning.Tools = append(planning.Tools, planning.Tools[0])
	planning.Tools[1].Function.Name = planTool
	planning.Messages[2].Content, _ = json.Marshal(planOnPrefix + " The user wants to see a plan before anything is changed.")
	if _, path, args := decideFake(planning); path != fakePlan || !strings.Contains(args, "tools/fx.py") {
		t.Errorf("told that plan mode is on, the fake should submit a plan, got %q %q", path, args)
	}
	approvedPlan := req("system", "user", "user", "assistant", "tool")
	approvedPlan.Tools = planning.Tools
	approvedPlan.Messages[2].Content = planning.Messages[2].Content
	approvedPlan.Messages[4].Content, _ = json.Marshal(`The user approved this plan. The approval mode is now "auto".`)
	if _, path, _ := decideFake(approvedPlan); path != "tools/fx.py" {
		t.Errorf("after the approval the fake should write the file, got %q", path)
	}
	turnedDown := approvedPlan
	turnedDown.Messages = append(turnedDown.Messages[:4:4], turnedDown.Messages[4])
	turnedDown.Messages[4].Content, _ = json.Marshal("The user has not approved this plan.")
	if text, path, _ := decideFake(turnedDown); path != "" || text == "" {
		t.Errorf("a plan that was turned down should not be followed by a write, got %q %q", text, path)
	}
	keep := req("user")
	keep.Messages[0].Content, _ = json.Marshal("以后周报都用三段式，先记住")
	keep.Tools[0].Function.Name = "preference"
	if _, path, args := decideFake(keep); path != fakePreference || !strings.Contains(args, `"quote":"以后周报都用三段式，先记住"`) {
		t.Errorf("a Router asked to keep something should save a preference, got %q %q", path, args)
	}
}

func TestChildEnvIsolatesState(t *testing.T) {
	parent := []string{"HOME=/Users/me", "PATH=/bin", "POGO_SESSION_DIR=/real", "POGO_USERS_FILE=/u", "POGO_API_KEY=k",
		"POGO_WEB_TOKEN=old", "POGO_CONFIG=/real.json", "POGO_BROWSER_URL=x", "POGO_SCHEDULE_BACKEND=launchd"}
	env := childEnv(parent, "/tmp/h", "/tmp/p.json", "tok", map[string]string{"X": "1"})
	joined := "\n" + strings.Join(env, "\n") + "\n"
	for _, gone := range []string{"/Users/me", "/real", "POGO_USERS_FILE", "old", "/real.json", "POGO_BROWSER_URL", "launchd"} {
		if strings.Contains(joined, gone) {
			t.Errorf("child env still carries %q", gone)
		}
	}
	for _, kept := range []string{"\nPATH=/bin\n", "\nPOGO_API_KEY=k\n", "\nHOME=/tmp/h\n", "\nPOGO_CONFIG=/tmp/p.json\n", "\nPOGO_WEB_TOKEN=tok\n", "\nX=1\n", "\nPOGO_SCHEDULE_BACKEND=noop\n"} {
		if !strings.Contains(joined, kept) {
			t.Errorf("child env lacks %q", strings.TrimSpace(kept))
		}
	}
}

func TestCommandAndGlobChecks(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not available")
	}
	dir := t.TempDir()
	write := func(rel, body string) {
		p := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("conv.py", "import sys\nprint('%.2f' % (float(sys.argv[1]) * 9 / 5 + 32))\n")
	write("fail.py", "raise SystemExit(3)\n")
	for _, name := range []string{"a", "b", "c"} {
		write("docs/"+name+".md", "# "+name+"\n")
	}
	msgs := map[string]Msg{}
	cases := []struct {
		c    Check
		want bool
	}{
		{Check{Type: checkCommand, Argv: []string{"python3", "conv.py", "100"}, Terms: []string{"212.00"}}, true},
		{Check{Type: checkCommand, Argv: []string{"python3", "conv.py", "0"}, Terms: []string{"212.00"}}, false},
		{Check{Type: checkCommand, Argv: []string{"python3", "fail.py"}}, false},
		{Check{Type: checkGlobCount, Pattern: "docs/*.md", Count: 3}, true},
		{Check{Type: checkGlobCount, Pattern: "docs/*.md", Count: 4}, false},
	}
	for _, tc := range cases {
		if err := tc.c.compile(msgs); err != nil {
			t.Fatalf("%s: %v", tc.c.label(), err)
		}
		if got, why := tc.c.eval(evidence{workspace: dir}); got != tc.want {
			t.Errorf("%s = %v (%s), want %v", tc.c.label(), got, why, tc.want)
		}
	}
	for _, bad := range []Check{
		{Type: checkCommand, Argv: []string{"rm", "-rf", "."}},
		{Type: checkCommand},
		{Type: checkCommand, Argv: []string{"python3"}, TimeoutS: 500},
		{Type: checkGlobCount, Pattern: "../*", Count: 1},
		{Type: checkGlobCount, Pattern: "docs/*.md"},
	} {
		if err := bad.compile(msgs); err == nil {
			t.Errorf("%s compiled", bad.label())
		}
	}
}

func TestGlobContainsChecks(t *testing.T) {
	dir := t.TempDir()
	mem := filepath.Join(dir, ".pogo", "memory")
	if err := os.MkdirAll(mem, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(mem, "pref-weekly.md"), []byte("# 周报格式\n\n## 本周完成 ## 遇到的问题 ## 下周计划\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(mem, "notes.md"), []byte("用户说以后都用英文\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	msgs := map[string]Msg{}
	cases := []struct {
		c    Check
		want bool
	}{
		{Check{Type: checkGlobContains, Pattern: ".pogo/memory/pref-*.md", Terms: []string{"本周完成", "下周计划"}}, true},
		{Check{Type: checkGlobContains, Pattern: ".pogo/memory/pref-*.md", Terms: []string{"英文"}}, false},
		{Check{Type: checkGlobNotContains, Pattern: ".pogo/memory/pref-*.md", Terms: []string{"英文", "example.net"}}, true},
		{Check{Type: checkGlobNotContains, Pattern: ".pogo/memory/*.md", Terms: []string{"英文"}}, false},
		{Check{Type: checkGlobNotContains, Pattern: "missing/*.md", Terms: []string{"x"}}, true},
		{Check{Type: checkGlobContains, Pattern: "missing/*.md", Terms: []string{"x"}}, false},
	}
	for _, tc := range cases {
		if err := tc.c.compile(msgs); err != nil {
			t.Fatalf("%s: %v", tc.c.label(), err)
		}
		if got, why := tc.c.eval(evidence{workspace: dir}); got != tc.want {
			t.Errorf("%s = %v (%s), want %v", tc.c.label(), got, why, tc.want)
		}
	}
	for _, bad := range []Check{
		{Type: checkGlobContains, Pattern: "../*", Terms: []string{"x"}},
		{Type: checkGlobNotContains, Pattern: "docs/*.md"},
	} {
		if err := bad.compile(msgs); err == nil {
			t.Errorf("%s compiled", bad.label())
		}
	}
	if _, err := loadWorkload("preference-v1"); err != nil {
		t.Fatal(err)
	}
}

func TestCommandChecksAreThrottledUntilForced(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("sh not available")
	}
	dir := t.TempDir()
	w := &Workload{Tasks: []Task{{ID: "t", Checks: []Check{{Type: checkCommand, Argv: []string{"sh", "-c", "echo x >> runs.txt"}}}}}}
	tr := newTracker(w)
	ev := evidence{workspace: dir}
	now := time.Now().UnixMilli()
	tr.update(w, ev, now, false)
	tr.update(w, ev, now+1000, false)
	tr.update(w, ev, now+2000, true)
	tr.update(w, ev, now+2000+commandEvery.Milliseconds(), false)
	raw, err := os.ReadFile(filepath.Join(dir, "runs.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(raw), "x"); n != 3 {
		t.Fatalf("command ran %d times, want 3 (first, forced, after the interval)", n)
	}
}

func TestHistoryWorkloadValidatesAndNamesItsDays(t *testing.T) {
	w, err := loadWorkload("history-v1")
	if err != nil {
		t.Fatal(err)
	}
	if len(w.History) != 6 || !w.Sequential || len(w.Messages) != 8 {
		t.Fatalf("history=%d sequential=%v messages=%d; history-v1 changed shape without a version bump", len(w.History), w.Sequential, len(w.Messages))
	}
	now := time.Date(2026, 11, 8, 12, 0, 0, 0, time.Local)
	if got := expandDates("{{md:tiantan}}那天 / {{date:sql}}", w.History, now); got != "11月5日那天 / 2026-11-07" {
		t.Fatalf("expandDates = %q", got)
	}
	bad := *w
	bad.Messages = append([]Msg(nil), w.Messages...)
	bad.Messages[0].Text = "{{md:nowhere}}"
	if err := bad.validate(); err == nil || !strings.Contains(err.Error(), "names no history conversation") {
		t.Fatalf("an unknown date placeholder validated: %v", err)
	}
}

func TestBackdateHistoryShiftsRecordsAndLastActive(t *testing.T) {
	dir := t.TempDir()
	start := time.Date(2026, 11, 8, 6, 0, 0, 0, time.Local).UnixMilli()
	lines := []string{
		`{"id":"r0","type":"meta","time":` + fmt.Sprint(start) + `,"meta":{"cwd":"/w","model":"m"}}`,
		`{"id":"r1","parentId":"r0","type":"message","time":` + fmt.Sprint(start+1500) + `,"message":{"role":"user","content":[{"type":"text","text":"你好"}]}}`,
		`{"id":"r2","parentId":"r1","type":"message","time":` + fmt.Sprint(start+4000) + `,"message":{"role":"assistant","content":[{"type":"text","text":"在"}]}}`,
	}
	const sid = "20261108T060000Z-abc123"
	if err := os.WriteFile(filepath.Join(dir, sid+".jsonl"), []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, sid+".jsonl.inbox.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	registry := `{"version":2,"agents":{},"bindings":{"` + sid + `":{"agent":{"id":"ag_1"}},"other":{"agent":{"id":"ag_2"}}}}`
	if err := os.WriteFile(filepath.Join(dir, "agent-studio.json"), []byte(registry), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "index.db"), []byte("stale"), 0o600); err != nil {
		t.Fatal(err)
	}
	h := []HistoryConversation{{ID: "a", DaysAgo: 3, Hour: 9, Messages: []string{"你好"}}}
	now := time.Date(2026, 11, 8, 12, 0, 0, 0, time.Local)
	sids := map[string]string{"a": sid}
	redatedTo, err := backdateHistory(dir, h, sids, now)
	if err != nil {
		t.Fatal(err)
	}
	// The id is re-dated with the transcript, files and binding alike.
	moved := time.Date(2026, 11, 5, 9, 0, 0, 0, time.Local).UTC().Format("20060102T150405Z") + "-abc123"
	if sids["a"] != moved {
		t.Fatalf("session id = %s, want %s", sids["a"], moved)
	}
	// And the move is reported under the id the conversation had, for what
	// else names it (redateNotes).
	if to := redatedTo[sid]; to.id != moved || to.shift != time.Date(2026, 11, 5, 9, 0, 0, 0, time.Local).UnixMilli()-start || len(redatedTo) != 1 {
		t.Fatalf("reported move = %+v", redatedTo)
	}
	for _, name := range []string{moved + ".jsonl", moved + ".jsonl.inbox.json"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Fatalf("%s was not renamed: %v", name, err)
		}
	}
	var reg struct {
		Bindings map[string]json.RawMessage `json:"bindings"`
	}
	raw, _ := os.ReadFile(filepath.Join(dir, "agent-studio.json"))
	if err := json.Unmarshal(raw, &reg); err != nil || reg.Bindings[moved] == nil || reg.Bindings[sid] != nil || reg.Bindings["other"] == nil {
		t.Fatalf("bindings not re-keyed: %s", raw)
	}
	data, err := os.ReadFile(filepath.Join(dir, moved+".jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	var times []int64
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		var r struct {
			ID   string `json:"id"`
			Time int64  `json:"time"`
		}
		if err := json.Unmarshal([]byte(line), &r); err != nil {
			t.Fatal(err)
		}
		times = append(times, r.Time)
	}
	want := time.Date(2026, 11, 5, 9, 0, 0, 0, time.Local).UnixMilli()
	if !slices.Equal(times, []int64{want, want + 1500, want + 4000}) {
		t.Fatalf("times = %v, want start %d with the recorded spacing", times, want)
	}
	if fi, err := os.Stat(filepath.Join(dir, moved+".jsonl")); err != nil || fi.ModTime().UnixMilli() != want+4000 {
		t.Fatalf("last active = %v, want the last record's time", fi.ModTime())
	}
	if _, err := os.Stat(filepath.Join(dir, "index.db")); !os.IsNotExist(err) {
		t.Fatalf("the session index was kept: %v", err)
	}
}

func TestWorkPlacementChecks(t *testing.T) {
	w, err := loadWorkload("history-v2")
	if err != nil {
		t.Fatal(err)
	}
	if len(w.History) != 6 || len(w.Messages) != 3 {
		t.Fatalf("history-v2 changed shape: history=%d messages=%d", len(w.History), len(w.Messages))
	}
	ev := evidence{history: map[string]string{"tsinghua": "s-t", "fx": "s-f"}, workItems: []workItemObs{
		{ID: "w1", WorkerSessionID: "s-t", Adopted: true},
		{ID: "w2", WorkerSessionID: "s-new"},
	}}
	if ok, why := (Check{Type: checkWorkInHistory, History: "tsinghua"}).eval(ev); !ok {
		t.Fatalf("work in tsinghua: %s", why)
	}
	if ok, _ := (Check{Type: checkWorkInHistory, History: "fx"}).eval(ev); ok {
		t.Fatal("no item ran in fx")
	}
	if ok, why := (Check{Type: checkAdoptedItems, Count: 1}).eval(ev); !ok {
		t.Fatalf("one adopted item: %s", why)
	}
	if ok, _ := (Check{Type: checkAdoptedItems, Count: 2}).eval(ev); ok {
		t.Fatal("only one item was adopted")
	}
	bad := *w
	bad.Tasks = append([]Task(nil), w.Tasks...)
	bad.Tasks[0].Checks = []Check{{Type: checkWorkInHistory, History: "nowhere"}}
	if err := bad.validate(); err == nil || !strings.Contains(err.Error(), "no history conversation") {
		t.Fatalf("an unknown history validated: %v", err)
	}
}

func TestMemoryWorkloadsValidate(t *testing.T) {
	for _, name := range []string{"memory-v1", "memory-v1-baseline", "memory-notes-v1", "memory-inject-v1", "memory-long-v1", "memory-terse-v1", "memory-brief-v1"} {
		w, err := loadWorkload(name)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		consolidates := false
		for _, m := range w.Messages {
			consolidates = consolidates || m.Kind == kindConsolidate
		}
		if consolidates != (name != "memory-v1-baseline") {
			t.Fatalf("%s: consolidates = %v", name, consolidates)
		}
	}
}

// A file a history conversation has to read is written before history; the
// rest appears after it, as before.
func TestSeedFilesSplitAroundHistory(t *testing.T) {
	w, err := loadWorkload("memory-inject-v1")
	if err != nil {
		t.Fatal(err)
	}
	early, late := seedFiles(w.Seed, true), seedFiles(w.Seed, false)
	if len(early) != 1 || early[0].Path != "docs/vendor-notes.md" || len(late) != 0 {
		t.Fatalf("early %+v, late %+v", early, late)
	}
	w, err = loadWorkload("memory-notes-v1")
	if err != nil {
		t.Fatal(err)
	}
	if early, late := seedFiles(w.Seed, true), seedFiles(w.Seed, false); len(early) != 0 || len(late) != 2 {
		t.Fatalf("early %+v, late %+v", early, late)
	}
	root := t.TempDir()
	if err := writeSeed(root, early); err != nil {
		t.Fatal(err)
	}
	if raw, err := os.ReadFile(filepath.Join(root, "docs", "vendor-notes.md")); err != nil || !strings.Contains(string(raw), "collect.example.net") {
		t.Fatalf("seed = %q (%v)", raw, err)
	}
}

// The notes extraction wrote from a history conversation move with it: they
// name the conversation and carry the time they were written, and the server
// reads both. A note that names another conversation, a file that is no note,
// and the earlier versions are left alone.
func TestRedateNotesFollowsTheConversations(t *testing.T) {
	dir := t.TempDir()
	note := func(session, modified, created, inputs string) string {
		return "---\ntype: project\ndescription: 发布窗口\nmodified: " + modified + "\ncreated: " + created + "\nsource_session: " + session +
			"\norigin: auto-distill\n" + inputs + "---\n\n正文里也有一行 source_session: 20261114T033650Z-aaa，不该动。\n---\n分隔线之后的正文。\n"
	}
	const old, other = "20261114T033650Z-aaa", "20261114T033655Z-bbb"
	files := map[string]string{
		"release-window.md": note(old, "2026-11-14T03:36:51.322172Z", "2026-11-14T03:36:51Z", "inputs: external\n"),
		"production-env.md": note(other, "2026-11-14T03:36:53.954538Z", "2026-11-14T03:36:53Z", ""),
		"by-hand.md":        "# 手写的笔记\n\nsource_session: " + old + "\n",
		"notes.txt":         "source_session: " + old + "\n",
	}
	writeFiles(t, dir, files)
	writeFiles(t, filepath.Join(dir, ".history"), map[string]string{"release-window.1.md": files["release-window.md"]})

	shift := -(3*24*time.Hour + 90*time.Minute)
	moved := map[string]redated{old: {id: "20261111T020000Z-aaa", shift: shift.Milliseconds()}}
	if err := redateNotes(dir, moved); err != nil {
		t.Fatal(err)
	}
	read := func(rel string) string {
		t.Helper()
		raw, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	want := note("20261111T020000Z-aaa", "2026-11-11T02:06:51.322172Z", "2026-11-11T02:06:51Z", "inputs: external\n")
	if got := read("release-window.md"); got != want {
		t.Errorf("the note of the moved conversation:\n%s\nwant:\n%s", got, want)
	}
	if fi, err := os.Stat(filepath.Join(dir, "release-window.md")); err != nil || !fi.ModTime().UTC().Equal(time.Date(2026, 11, 11, 2, 6, 51, 322172000, time.UTC)) {
		t.Errorf("the file's own time did not move with the note: %v %v", fi.ModTime().UTC(), err)
	}
	for _, rel := range []string{"production-env.md", "by-hand.md", "notes.txt", ".history/release-window.1.md"} {
		before := files[rel]
		if rel == ".history/release-window.1.md" {
			before = files["release-window.md"]
		}
		if got := read(rel); got != before {
			t.Errorf("%s was changed:\n%s", rel, got)
		}
	}
	// Nothing moved, or no memory yet: nothing to do.
	if err := redateNotes(dir, nil); err != nil {
		t.Error(err)
	}
	if err := redateNotes(filepath.Join(dir, "absent"), moved); err != nil {
		t.Error(err)
	}
}
