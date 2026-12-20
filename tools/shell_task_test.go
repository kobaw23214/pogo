package tools

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
)

// shell_task replaced three declared tools. These checks need no model: each
// action returns what its old tool returns for the same arguments; list and
// output stay parallel and read-only while stop does not; and the old names
// stay callable for older conversations without being declared.

func TestShellTaskActionsDoWhatTheirOldToolsDid(t *testing.T) {
	r := shellFixtureRunner(t, filepath.Join(t.TempDir(), "jobs"))
	record := shellFixtureRecord(t, r, "completed", "你好abc")
	ctx, merged := context.Background(), &ShellTask{Jobs: r}
	for _, c := range []struct {
		old              Tool
		oldArgs, newArgs string
	}{
		{&ShellTasks{Jobs: r}, `{"active_only":false}`, `{"action":"list","active_only":false}`},
		{&ShellOutput{Jobs: r}, `{"task_id":"` + record.TaskID + `","limit":3}`, `{"action":"output","task_id":"` + record.TaskID + `","limit":3}`},
		{&ShellStop{Jobs: r}, `{"task_id":"` + record.TaskID + `"}`, `{"action":"stop","task_id":"` + record.TaskID + `"}`},
	} {
		want, err := c.old.Execute(ctx, json.RawMessage(c.oldArgs))
		if err != nil {
			t.Fatalf("%s %s: %v", c.old.Name(), c.oldArgs, err)
		}
		got, err := merged.Execute(ctx, json.RawMessage(c.newArgs))
		if err != nil || got.Text != want.Text {
			t.Fatalf("shell_task %s = %q, %v; %s gives %q", c.newArgs, got.Text, err, c.old.Name(), want.Text)
		}
	}
	for _, args := range []string{`{"task_id":"` + record.TaskID + `"}`, `{"action":"rerun"}`, `[]`} {
		if _, err := merged.Execute(ctx, json.RawMessage(args)); err == nil {
			t.Fatalf("shell_task accepted %s", args)
		}
	}
}

func TestShellTaskReadsInParallelAndStopsAlone(t *testing.T) {
	tool := &ShellTask{}
	for args, reads := range map[string]bool{
		`{"action":"list"}`: true, `{"action":"output","task_id":"x"}`: true,
		`{"action":"stop","task_id":"x"}`: false, `{}`: false, `not json`: false,
	} {
		want := Sequential
		if reads {
			want = Parallel
		}
		if ShellTaskReadOnly(json.RawMessage(args)) != reads || tool.ExecutionModeForArgs(json.RawMessage(args)) != want {
			t.Fatalf("%s: read-only %v, mode %v; want %v, %v", args, ShellTaskReadOnly(json.RawMessage(args)), tool.ExecutionModeForArgs(json.RawMessage(args)), reads, want)
		}
	}
	if tool.IsReadOnly() || tool.ExecutionMode() != Sequential {
		t.Fatal("without the arguments, shell_task must be treated as the write stop is")
	}
}

func TestShellTaskIsTheOneDeclaredShellHelper(t *testing.T) {
	selection := []string{"bash"}
	registry := New(Options{Cwd: t.TempDir(), Enabled: &selection, ShellJobs: &ShellJobRunner{}})
	declared := map[string]bool{}
	for _, tool := range registry.Declarable() {
		declared[tool.Name()] = true
	}
	if !declared[ShellTaskName] {
		t.Fatal("shell_task is not declared alongside Bash")
	}
	for _, old := range []string{ShellTasksName, ShellOutputName, ShellStopName} {
		if declared[old] {
			t.Fatalf("%s is still declared", old)
		}
		if _, ok := registry.Get(old); !ok {
			t.Fatalf("%s is no longer callable, so an older conversation's call would fail", old)
		}
	}
	selection = []string{ShellTaskName}
	next, apply, err := registry.WithNativeSelection(&selection, nil)
	if err != nil {
		t.Fatal(err)
	}
	apply()
	if _, ok := next.Get(ShellTaskName); ok {
		t.Fatal("selecting shell_task without Bash granted it")
	}
	selection = []string{"bash"}
	restored, apply, err := next.WithNativeSelection(&selection, nil)
	if err != nil {
		t.Fatal(err)
	}
	apply()
	original, _ := registry.Get(ShellTaskName)
	if got, ok := restored.Get(ShellTaskName); !ok || got != original || !Declared(got) {
		t.Fatal("restoring Bash did not restore the declared shell_task bound to the same jobs")
	}
}
