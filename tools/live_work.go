package tools

import "time"

// LiveWork is one piece of work still going on in the background on the
// agent's behalf at the moment someone asks: a managed shell command, or a
// delegated agent.
//
// It exists for compaction (agent/compact_rehydrate.go). A background task is
// started by a tool call and answered at once with a receipt; the result comes
// later, by itself, as a message. When the part of the conversation holding
// the receipt is replaced by a summary, nothing in the context says any more
// that something is running, and a model that does not know starts it again
// or reports the work finished. So the continuation carries the list, taken
// from the runners themselves at that moment rather than from the transcript:
// the transcript knows what was started, only the runner knows what is still
// going.
type LiveWork struct {
	// Kind is "command" or "subagent".
	Kind string
	ID   string
	// State is "running" or "queued".
	State string
	// What is the command as it was written, or the delegated task.
	What string
	// Workdir is where a command runs.
	Workdir   string
	StartedAt time.Time
	// Look says how to see it before it ends — its output so far, or how far
	// it has got — as the model would write the call: a declared tool's name,
	// and the action when the tool has several.
	Look string
}

// LiveWorkLister is a tool that knows of such work. The tools that list
// background tasks for the model are the ones that hold the runners, so they
// are the ones that answer.
//
// One lister per runner, and it is the tool the model has: a registry also
// holds tools that are no longer declared (shell_tasks, shell_output and
// shell_stop stay registered so an older conversation's calls still run), and
// work listed by two tools would be listed twice, or under a name the model
// was never given.
type LiveWorkLister interface {
	LiveWork() []LiveWork
}

// shellTaskLook is how a command's output is read: shell_task, action output.
const shellTaskLook = ShellTaskName + `, action "output"`

// LiveWork lists the managed shell commands that have not ended.
func (t *ShellTask) LiveWork() []LiveWork {
	if t == nil || t.Jobs == nil {
		return nil
	}
	records := t.Jobs.List(true)
	out := make([]LiveWork, 0, len(records))
	for _, r := range records {
		out = append(out, LiveWork{
			Kind: "command", ID: r.TaskID, State: r.Status, What: r.Command, Workdir: r.Workdir,
			StartedAt: time.UnixMilli(r.StartedAt), Look: shellTaskLook,
		})
	}
	return out
}

// LiveWork lists the background subagents that have not reported back.
func (t *SubagentTasks) LiveWork() []LiveWork {
	if t == nil || t.Bg == nil {
		return nil
	}
	list := t.Bg.List()
	out := make([]LiveWork, 0, len(list))
	for _, st := range list {
		state := "queued"
		if st.Running {
			state = "running"
		}
		what := st.Task
		if st.Mode != "" {
			what = st.Mode + ": " + what
		}
		out = append(out, LiveWork{Kind: "subagent", ID: st.ID, State: state, What: what, StartedAt: st.StartedAt, Look: t.Name()})
	}
	return out
}
