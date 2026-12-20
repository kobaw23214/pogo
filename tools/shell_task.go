package tools

import (
	"context"
	"encoding/json"
	"errors"
)

// ShellTask is the one declared tool for a session's background shell tasks:
// list them, read one's saved output, stop one. It replaced shell_tasks,
// shell_output and shell_stop, three declarations sent on every request of a
// session with Bash. Those stay registered and undeclared, so an older
// conversation's calls still run, and each action here runs exactly what its
// old tool runs, with the same arguments.
type ShellTask struct{ Jobs *ShellJobRunner }

func (*ShellTask) Name() string { return ShellTaskName }
func (*ShellTask) Description() string {
	return "List, read or stop this session's background shell tasks, the commands bash put in the background. " +
		"list includes tasks completed before a restart. output returns a bounded snapshot of a task's saved output (offset and next_offset are byte positions) and never reruns the command. " +
		"stop waits for the task to settle and returns its final state; repeating it is safe. Completion is reported automatically, so do not poll."
}

// ExecutionMode is the answer for a caller that cannot see the arguments:
// sequential, since stop is a write. ExecutionModeForArgs keeps list and
// output parallel, as shell_tasks and shell_output were.
func (*ShellTask) ExecutionMode() ExecutionMode { return Sequential }
func (*ShellTask) ExecutionModeForArgs(raw json.RawMessage) ExecutionMode {
	if ShellTaskReadOnly(raw) {
		return Parallel
	}
	return Sequential
}

// IsReadOnly is false for the same reason; ShellTaskReadOnly answers per call.
func (*ShellTask) IsReadOnly() bool { return false }

// ShellTaskReadOnly reports whether a shell_task call only reads: list and
// output do. stop does not, and neither does a call that fails validation:
// when in doubt, a call counts as one that changes something (the policy's
// plan mode and review matrix ask this, like WatchReadOnly).
func ShellTaskReadOnly(raw json.RawMessage) bool {
	if ValidateArgs(&ShellTask{}, raw) != nil {
		return false
	}
	var args struct {
		Action string `json:"action"`
	}
	if json.Unmarshal(raw, &args) != nil {
		return false
	}
	return args.Action == "list" || args.Action == "output"
}

func (*ShellTask) InputSchema() map[string]any {
	return object([]string{"action"}, map[string]any{
		"action":      map[string]any{"type": "string", "enum": []string{"list", "output", "stop"}},
		"task_id":     prop("string", "output, stop: the task ID from bash or list"),
		"active_only": prop("boolean", "list: only running tasks; default true"),
		"offset":      prop("integer", "output: byte offset; default 0"),
		"limit":       prop("integer", "list: at most 100 tasks, default 20; output: at most 50000 bytes, default 16384"),
		"reason":      prop("string", "stop: why"),
	})
}

func (t *ShellTask) Execute(ctx context.Context, raw json.RawMessage) (Result, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return Result{}, err
	}
	var action string
	_ = json.Unmarshal(fields["action"], &action)
	delete(fields, "action")
	rest, err := json.Marshal(fields)
	if err != nil {
		return Result{}, err
	}
	switch action {
	case "list":
		return (&ShellTasks{Jobs: t.Jobs}).Execute(ctx, rest)
	case "output":
		return (&ShellOutput{Jobs: t.Jobs}).Execute(ctx, rest)
	case "stop":
		return (&ShellStop{Jobs: t.Jobs}).Execute(ctx, rest)
	}
	return Result{}, errors.New("action must be list, output or stop")
}
