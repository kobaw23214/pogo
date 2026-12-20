package tools

import "fmt"

// Tombstones for retired tools (2026-11-19).
//
// A tool that was retired is still in old conversations' history, in Skill
// text a session read before, and in notes the Agent's memory wrote while it
// was there. A model that calls it from there used to read only `Tool "…" not
// found`, and was left to guess: on 11-19 one went looking through the file
// system for the records of a schedule it could no longer reach. A call to a
// retired tool now gets what replaced it.

// RetiredToolNotice is what a call to a retired tool reads instead of "not
// found", and whether name is one.
func RetiredToolNotice(name string) (string, bool) {
	switch {
	case name == BackgroundTaskName:
		return `The background_task tool has been retired; this call did nothing. For a delay of a few minutes, ` +
			`run one bash command in the background, for example {"command":"sleep 180 && date","run_in_background":true}: ` +
			`its result comes back to this conversation as a new message when it exits. For anything longer, recurring, ` +
			`or that has to survive a restart, ask the user to create it in the 后台任务 (background tasks) panel. ` +
			`Tasks created with background_task earlier, and their results, are in that panel too; do not search the ` +
			`file system for them, and do not call background_task again.`, true
	case IsPlatformWorkflowTool(name):
		return fmt.Sprintf(`The %s tool has been retired; this call did nothing. Workflows are now read, edited, `+
			`enabled and run with %s, %s, %s and %s when those are among your tools; otherwise tell the user what you `+
			`meant to do. Do not call %s again.`, name, AgentWorkflowReadName, AgentWorkflowEditName,
			AgentWorkflowEnableName, AgentWorkflowRunName, name), true
	}
	return "", false
}

// RetiredToolNames lists every retired tool name, for the rules that keep
// memory from treating one as available (web/memory_*.go).
func RetiredToolNames() []string {
	return []string{BackgroundTaskName, WorkflowDiscoverName, WorkflowReadName, WorkflowValidateName,
		WorkflowEditName, WorkflowTestName, WorkflowRunName, WorkflowPublishName}
}
