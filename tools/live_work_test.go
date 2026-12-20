package tools

import (
	"context"
	"encoding/json"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// The tool that lists managed shell commands is the one that says which are
// still going: a command launched in the background is listed while it runs,
// with the tool that reads its output, and is gone once it has been stopped.
func TestShellTaskListsWhatIsStillRunning(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Bash process fixture requires a Unix shell")
	}
	runner, err := NewShellJobRunner(context.Background(), filepath.Join(t.TempDir(), "jobs"), ShellJobHooks{})
	if err != nil {
		t.Fatal(err)
	}
	defer runner.Close()
	list := &ShellTask{Jobs: runner}
	if got := list.LiveWork(); len(got) != 0 {
		t.Fatalf("live work before anything was started: %+v", got)
	}

	cwd := t.TempDir()
	bash := &Bash{Cwd: cwd, SpillDir: t.TempDir(), Timeout: 2 * time.Second, Jobs: runner}
	before := time.Now().Add(-time.Second)
	result, err := bash.ExecuteStreaming(context.Background(), json.RawMessage(`{"command":"sleep 30","run_in_background":true}`), func(Partial) {})
	if err != nil {
		t.Fatal(err)
	}
	details, ok := result.Details.(BashDetails)
	if !ok || !details.Background || details.TaskID == "" {
		t.Fatalf("expected a background receipt, got %+v", result)
	}
	got := list.LiveWork()
	if len(got) != 1 {
		t.Fatalf("live work = %+v, want the one command", got)
	}
	w := got[0]
	if w.Kind != "command" || w.ID != details.TaskID || w.What != "sleep 30" || w.Look != `shell_task, action "output"` ||
		(w.State != "running" && w.State != "queued") || w.StartedAt.Before(before) || w.StartedAt.After(time.Now().Add(time.Second)) {
		t.Fatalf("live work = %+v", w)
	}

	if err := runner.Stop(details.TaskID, "test"); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for len(list.LiveWork()) != 0 {
		if time.Now().After(deadline) {
			t.Fatalf("a stopped command is still listed: %+v", list.LiveWork())
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// The tool that lists background subagents says which have not reported back,
// queued ones included, each with its mode in front of its task.
func TestSubagentTasksListsWhatHasNotReportedBack(t *testing.T) {
	started := time.Date(2026, 11, 13, 14, 0, 0, 0, time.UTC)
	runner := NewBgRunner(context.Background(), BgHooks{})
	runner.tasks["sa_2"] = &bgHandle{task: BgTask{ID: "sa_2", Mode: "explore", Task: "find the retry budget", StartedAt: started.Add(time.Minute)}}
	runner.tasks["sa_1"] = &bgHandle{task: BgTask{ID: "sa_1", Task: "summarise the logs", StartedAt: started}, running: true}
	list := &SubagentTasks{Bg: runner}
	got := list.LiveWork()
	if len(got) != 2 {
		t.Fatalf("live work = %+v", got)
	}
	if w := got[0]; w.Kind != "subagent" || w.ID != "sa_1" || w.State != "running" || w.What != "summarise the logs" || w.Look != "subagent_tasks" || !w.StartedAt.Equal(started) {
		t.Errorf("first = %+v", w)
	}
	if w := got[1]; w.ID != "sa_2" || w.State != "queued" || w.What != "explore: find the retry budget" {
		t.Errorf("second = %+v", w)
	}
}

// A lister without a runner has nothing to say, and says it without failing.
func TestLiveWorkWithoutARunner(t *testing.T) {
	var shell *ShellTask
	var agents *SubagentTasks
	if shell.LiveWork() != nil || agents.LiveWork() != nil || (&ShellTask{}).LiveWork() != nil || (&SubagentTasks{}).LiveWork() != nil {
		t.Fatal("a lister with no runner reported work")
	}
	var _ LiveWorkLister = (*ShellTask)(nil)
	var _ LiveWorkLister = (*SubagentTasks)(nil)
}

// Every lister is a tool the model is given, and each runner has one lister:
// the tools that are registered only so that an older conversation's calls
// still run must not list the same work a second time, and the way to look at
// a task must name a tool that is declared.
func TestLiveWorkListersAreDeclaredToolsOnePerRunner(t *testing.T) {
	runner, err := NewShellJobRunner(context.Background(), filepath.Join(t.TempDir(), "jobs"), ShellJobHooks{})
	if err != nil {
		t.Fatal(err)
	}
	defer runner.Close()
	listers := 0
	for _, tool := range shellJobTools(runner) {
		if _, ok := tool.(LiveWorkLister); !ok {
			continue
		}
		listers++
		if !Declared(tool) {
			t.Errorf("%s lists live work and is not declared to the model", tool.Name())
		}
	}
	if listers != 1 {
		t.Errorf("%d of the shell tools list live work, want exactly one", listers)
	}
	if !strings.HasPrefix(shellTaskLook, ShellTaskName) {
		t.Errorf("the way to look at a command, %q, does not name the declared tool", shellTaskLook)
	}
	if !Declared(&SubagentTasks{}) {
		t.Error("subagent_tasks lists live work and is not declared to the model")
	}
}
