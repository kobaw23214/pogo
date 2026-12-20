// What of the task center's results the account has not looked at yet
// (docs/work-report.md, phase six): the server keeps the account's inbox
// (web/task_inbox.go) and this applies its rule to the runs on screen.

import type { BackgroundTaskRun, TaskInbox } from "@/api/taskCenterApi";

const ENDED = new Set(["completed", "failed", "interrupted", "cancelled"]);

/**
 * Whether a run is news: it ended after the inbox was made and after its
 * Agent's runs were last looked at, and was not opened since. A run still
 * going is not news yet.
 */
export function isUnread(run: BackgroundTaskRun, inbox: TaskInbox | null): boolean {
  if (!inbox || !ENDED.has(run.status)) return false;
  const ended = run.finished_at || run.created_at;
  const since = Math.max(inbox.created, inbox.seen[run.agent_id] ?? 0);
  return ended > since && !inbox.opened.includes(run.id);
}

/**
 * A watch runs its Agent only when its script found what it watches for, so a
 * watch's run that ended done found something; a scheduled task runs on time
 * whatever there is.
 */
export function runFound(run: BackgroundTaskRun): boolean {
  return run.source === "sentinel" && run.status === "completed";
}

/** The inbox once a run is opened, as the server will have it. */
export function withOpened(inbox: TaskInbox, runId: string): TaskInbox {
  return inbox.opened.includes(runId) ? inbox : { ...inbox, opened: [...inbox.opened, runId] };
}
