// What a row of the task panel says (ui-details 40).
//
// A task's row has two lines: its name, then — most of the time — how often
// it runs and when it runs next. When something is going on, that line gives
// way to it: running (with how long), waiting for you, queued, the last run
// that did not go through (with why, and "retry"), paused, expired. A
// listening task says what it waits for and when it last ran.
//
// A run's row says when it ran and how it ended, with the one thing to do
// about it on the right: open the conversation, go and confirm, retry.
//
// The words for a thing and for one go of it are "任务" and "一次运行"; a run
// is only ever one of 正在运行, 已完成, 等你确认, 没跑成 — plus the queue and a
// stop the user made — and a task, when it is not just waiting for its time,
// is 已暂停 or 已到期.
import type { BackgroundTask, BackgroundTaskRun } from "@/api/taskCenterApi";
import type { ScheduleJob } from "@/api/types";
import { gt } from "@/i18n";
import { timingFromJob, type ScheduleTiming } from "./schedulePresentation";

/** The second line of a task's row. */
export type TaskLine =
  | { kind: "running"; since?: number; runId?: string }
  | { kind: "waiting"; runId?: string }
  | { kind: "queued"; count: number }
  | { kind: "failed"; reason: string; runId?: string; canRetry: boolean }
  | { kind: "paused" }
  | { kind: "expired" }
  | { kind: "listening"; lastRun?: number }
  | { kind: "next"; next?: number };

const failedStatuses = new Set(["failed", "interrupted"]);

/** The newest run of a task, by when it was made. */
export function latestRun(taskId: string, runs: readonly BackgroundTaskRun[]): BackgroundTaskRun | undefined {
  let latest: BackgroundTaskRun | undefined;
  for (const run of runs) if (run.task_id === taskId && (!latest || run.created_at > latest.created_at || (run.created_at === latest.created_at && run.id > latest.id))) latest = run;
  return latest;
}

/** The first line worth a short reason: an error is often several lines of a log. */
export function shortReason(text: string | undefined, max = 60): string {
  const line = (text ?? "").split(/\r?\n/).map((part) => part.trim()).find(Boolean) ?? "";
  return line.length > max ? `${line.slice(0, max - 1)}…` : line;
}

// A model service's own failure, as the server records it after its retries
// ("after 8 attempts: 503 Service Unavailable: …") or as an HTTP status line.
const PROVIDER_FAILURE = /\bafter \d+ attempts?: (\d{3})\b|\b(\d{3}) (?:Service Unavailable|Too Many Requests|Bad Gateway|Gateway Timeout|Internal Server Error)\b/i;

/**
 * Why a run did not make it, for a row's line or a notification: the model
 * service's failure in the words a conversation uses for it (runNotice.reason,
 * board 17) — the service's own words are the run's details, not the row's —
 * and anything else by its first line.
 */
export function failureReason(text: string | undefined, max = 60): string {
  const raw = text ?? "";
  const hit = PROVIDER_FAILURE.exec(raw);
  if (hit) {
    const status = Number(hit[1] || hit[2]);
    if (status === 429) return gt("runNotice.reason.busy");
    if (status === 503 || status === 529) return gt("runNotice.reason.overloaded");
    return gt("runNotice.reason.serverError", { status });
  }
  return shortReason(raw, max);
}

export function taskLine(task: BackgroundTask, runs: readonly BackgroundTaskRun[], job?: ScheduleJob | null): TaskLine {
  const mine = runs.filter((run) => run.task_id === task.id);
  const waiting = mine.find((run) => run.waiting_human);
  if (waiting) return { kind: "waiting", runId: waiting.id };
  const running = mine.filter((run) => run.status === "running").sort((a, b) => (a.started_at ?? a.created_at) - (b.started_at ?? b.created_at))[0];
  if (running) return { kind: "running", since: running.started_at ?? running.created_at, runId: running.id };
  if (task.running_count > 0 || job?.running) return { kind: "running" };
  if (job?.waiting_human) return { kind: "waiting" };
  const queued = mine.filter((run) => run.status === "queued").length || task.queued_count;
  if (queued > 0) return { kind: "queued", count: queued };
  if (task.state === "expired") return { kind: "expired" };
  if (!task.enabled) return { kind: "paused" };
  const last = latestRun(task.id, mine);
  if (last && failedStatuses.has(last.status)) return { kind: "failed", reason: failureReason(last.error || last.summary), runId: last.id, canRetry: last.can_retry };
  if (!last && job?.last_run_status === "error") return { kind: "failed", reason: failureReason(job.last_error), canRetry: false };
  if (job?.availability_error) return { kind: "failed", reason: shortReason(job.availability_error), canRetry: false };
  if (task.trigger === "condition") return { kind: "listening", lastRun: last ? last.finished_at ?? last.created_at : undefined };
  const next = task.next_run || job?.next_run;
  const at = next ? Date.parse(next) : NaN;
  return { kind: "next", next: Number.isFinite(at) ? at : undefined };
}

/** A run, as its row says it. */
export type RunOutcome =
  | { kind: "queued" }
  | { kind: "running"; since: number }
  | { kind: "waiting" }
  | { kind: "stopping" }
  | { kind: "completed"; took?: number }
  | { kind: "failed"; reason: string }
  | { kind: "stopped" };

export function runOutcome(run: BackgroundTaskRun): RunOutcome {
  if (run.waiting_human) return { kind: "waiting" };
  if (run.status === "queued") return { kind: "queued" };
  if (run.status === "running") return run.cancel_requested ? { kind: "stopping" } : { kind: "running", since: run.started_at ?? run.created_at };
  if (run.status === "completed") return { kind: "completed", took: run.started_at && run.finished_at && run.finished_at > run.started_at ? run.finished_at - run.started_at : undefined };
  if (run.status === "cancelled") return { kind: "stopped" };
  return { kind: "failed", reason: failureReason(run.error || run.summary) };
}

/** The one thing to do about a run, on the right of its row. */
export type RunAction = "confirm" | "retry" | "progress" | "open" | null;

export function runAction(run: BackgroundTaskRun, canOpen: boolean): RunAction {
  if (run.waiting_human) return canOpen ? "confirm" : null;
  if ((run.status === "failed" || run.status === "interrupted" || run.status === "cancelled") && run.can_retry) return "retry";
  if (run.status === "running" || run.status === "queued") return canOpen ? "progress" : null;
  return canOpen ? "open" : null;
}

/** Runs to show, newest first: the list keeps to the latest few. */
export const RUN_LIST_LIMIT = 50;

export function recentRuns(runs: readonly BackgroundTaskRun[], limit = RUN_LIST_LIMIT): { shown: BackgroundTaskRun[]; hidden: number } {
  const sorted = [...runs].sort((a, b) => b.created_at - a.created_at || (b.id > a.id ? 1 : -1));
  return { shown: sorted.slice(0, limit), hidden: Math.max(0, sorted.length - limit) };
}

/** The four ways the editor offers to say "when" (ui-details 40). */
export type Cadence = "daily" | "weekly" | "monthly" | "once";

/**
 * The editor's choice for a timing. The other rules a task can carry (every
 * hour, every few minutes, a cron line) are kept as they are and shown as a
 * fifth choice, so opening and saving an old task never changes when it runs.
 */
export function cadenceOf(timing: ScheduleTiming): Cadence | "other" {
  if (timing.frequency === "daily" || timing.frequency === "monthly" || timing.frequency === "once") return timing.frequency;
  if (timing.frequency === "weekly" || timing.frequency === "weekdays") return "weekly";
  return "other";
}

/** Switches a timing to one of the four, keeping the time of day. */
export function withCadence(timing: ScheduleTiming, cadence: Cadence): ScheduleTiming {
  const next = { ...timing, weekdays: [...timing.weekdays] };
  if (cadence === "weekly") {
    if (timing.frequency === "weekdays") next.weekdays = [1, 2, 3, 4, 5];
    if (!next.weekdays.length) next.weekdays = [1];
  }
  next.frequency = cadence;
  return next;
}

/** The schedule of a task the panel knows the definition of, for its row. */
export function jobTiming(job: ScheduleJob | null | undefined): ScheduleTiming | null {
  if (!job) return null;
  try { return timingFromJob(job); } catch { return null; }
}
