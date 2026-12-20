import { describe, expect, it } from "vitest";
import { gt } from "@/i18n";
import type { BackgroundTask, BackgroundTaskRun } from "@/api/taskCenterApi";
import type { ScheduleJob } from "@/api/types";
import { newScheduleTiming } from "./schedulePresentation";
import { cadenceOf, failureReason, latestRun, recentRuns, runAction, runOutcome, shortReason, taskLine, withCadence } from "./taskRows";

const task = (extra: Partial<BackgroundTask> = {}): BackgroundTask => ({ id: "schedule:j1", source: "schedule", source_id: "j1", title: "晨报", description: "", agent_id: "a", trigger: "time", executor: "agent", enabled: true, state: "ready", queued_count: 0, running_count: 0, pending_events: 0, attention: false, can_manage: true, next_run: "2026-11-14T01:00:00Z", ...extra });
const run = (extra: Partial<BackgroundTaskRun> = {}): BackgroundTaskRun => ({ id: "r1", task_id: "schedule:j1", source: "schedule", source_id: "j1", title: "晨报", agent_id: "a", trigger: "schedule", status: "completed", revision: 1, attempt: 1, cancel_requested: false, created_at: 100, can_cancel: false, can_retry: false, waiting_human: false, ...extra });
const job = (extra: Partial<ScheduleJob> = {}): ScheduleJob => ({ id: "j1", prompt: "x", workdir: "", kind: "cron", cron: "0 9 * * *", enabled: true, created_at: "", next_run: null, ...extra });

describe("the second line of a task's row", () => {
  it("is how often and when next, most of the time", () => {
    expect(taskLine(task(), [run()])).toEqual({ kind: "next", next: Date.parse("2026-11-14T01:00:00Z") });
  });

  it("gives way to what is going on, in order: waiting, running, queued", () => {
    const waiting = run({ id: "w", status: "running", waiting_human: true });
    const running = run({ id: "x", status: "running", started_at: 500 });
    const queued = run({ id: "q", status: "queued" });
    expect(taskLine(task(), [queued, running, waiting]).kind).toBe("waiting");
    expect(taskLine(task(), [queued, running])).toEqual({ kind: "running", since: 500, runId: "x" });
    expect(taskLine(task(), [queued, run({ id: "q2", status: "queued" })])).toEqual({ kind: "queued", count: 2 });
    expect(taskLine(task({ queued_count: 3 }), [])).toEqual({ kind: "queued", count: 3 });
    expect(taskLine(task({ running_count: 1 }), []).kind).toBe("running");
  });

  it("says why the last run did not go through, and whether it can be retried", () => {
    const failed = run({ id: "f", status: "failed", error: "模型没有回应\nstack trace…", created_at: 200, can_retry: true });
    expect(taskLine(task(), [run({ created_at: 100 }), failed])).toEqual({ kind: "failed", reason: "模型没有回应", runId: "f", canRetry: true });
    // A later run that went through clears it.
    expect(taskLine(task(), [failed, run({ id: "ok", created_at: 300 })]).kind).toBe("next");
    expect(taskLine(task(), [run({ status: "interrupted" })]).kind).toBe("failed");
    expect(taskLine(task(), [], job({ last_run_status: "error", last_error: "boom" }))).toEqual({ kind: "failed", reason: "boom", canRetry: false });
  });

  it("says paused or expired before anything about the next run", () => {
    expect(taskLine(task({ enabled: false }), []).kind).toBe("paused");
    expect(taskLine(task({ enabled: false, state: "expired" }), []).kind).toBe("expired");
  });

  it("for a listening task says when it last ran", () => {
    const watch = task({ id: "sentinel:w", source: "sentinel", trigger: "condition", next_run: null });
    expect(taskLine(watch, [])).toEqual({ kind: "listening", lastRun: undefined });
    expect(taskLine(watch, [run({ task_id: "sentinel:w", finished_at: 900 })])).toEqual({ kind: "listening", lastRun: 900 });
  });

  it("takes the next run from the schedule when the task does not carry it", () => {
    expect(taskLine(task({ next_run: null }), [], job({ next_run: "2026-11-20T01:00:00Z" }))).toEqual({ kind: "next", next: Date.parse("2026-11-20T01:00:00Z") });
    expect(taskLine(task({ next_run: null }), [])).toEqual({ kind: "next", next: undefined });
  });
});

describe("a run's row", () => {
  it("says how the run ended", () => {
    expect(runOutcome(run({ started_at: 1000, finished_at: 9000 }))).toEqual({ kind: "completed", took: 8000 });
    expect(runOutcome(run({ status: "running", started_at: 5 }))).toEqual({ kind: "running", since: 5 });
    expect(runOutcome(run({ status: "running", cancel_requested: true }))).toEqual({ kind: "stopping" });
    expect(runOutcome(run({ status: "cancelled" }))).toEqual({ kind: "stopped" });
    expect(runOutcome(run({ status: "failed", error: "x" }))).toEqual({ kind: "failed", reason: "x" });
    expect(runOutcome(run({ status: "queued" }))).toEqual({ kind: "queued" });
    expect(runOutcome(run({ status: "running", waiting_human: true }))).toEqual({ kind: "waiting" });
  });

  it("offers the one thing to do about it", () => {
    expect(runAction(run({ waiting_human: true, status: "running" }), true)).toBe("confirm");
    expect(runAction(run({ status: "failed", can_retry: true }), true)).toBe("retry");
    expect(runAction(run({ status: "failed" }), true)).toBe("open");
    expect(runAction(run({ status: "running" }), true)).toBe("progress");
    expect(runAction(run(), true)).toBe("open");
    expect(runAction(run(), false)).toBeNull();
  });

  it("lists the latest fifty, newest first, and says how many are left out", () => {
    const many = Array.from({ length: 53 }, (_, i) => run({ id: `r${i}`, created_at: i }));
    const { shown, hidden } = recentRuns(many);
    expect(shown).toHaveLength(50);
    expect(shown[0]!.id).toBe("r52");
    expect(hidden).toBe(3);
    expect(latestRun("schedule:j1", many)!.id).toBe("r52");
  });

  it("keeps a reason to one short line", () => {
    expect(shortReason("  \nfirst line\nsecond")).toBe("first line");
    expect(shortReason("x".repeat(80))).toHaveLength(60);
    expect(shortReason(undefined)).toBe("");
  });
});

describe("the four choices of when", () => {
  it("map the saved rules, and keep the others as they are", () => {
    const at = (frequency: ReturnType<typeof newScheduleTiming>["frequency"]) => ({ ...newScheduleTiming(), frequency });
    expect(cadenceOf(at("daily"))).toBe("daily");
    expect(cadenceOf(at("weekdays"))).toBe("weekly");
    expect(cadenceOf(at("hourly"))).toBe("other");
    expect(cadenceOf(at("custom"))).toBe("other");
  });

  it("switch while keeping the time of day, and turn weekdays into five days", () => {
    const timing = { ...newScheduleTiming(), frequency: "weekdays" as const, time: "07:30", weekdays: [] };
    const weekly = withCadence(timing, "weekly");
    expect(weekly).toMatchObject({ frequency: "weekly", time: "07:30", weekdays: [1, 2, 3, 4, 5] });
    expect(withCadence({ ...newScheduleTiming(), weekdays: [] }, "weekly").weekdays).toEqual([1]);
    expect(withCadence(timing, "monthly")).toMatchObject({ frequency: "monthly", time: "07:30" });
  });
});

describe("why a run did not make it", () => {
  it("says a model service's failure the way a conversation does, not in the service's words", () => {
    const overloaded = failureReason("after 8 attempts: 503 Service Unavailable: server_error: upstream overloaded");
    expect(overloaded).toBe(gt("runNotice.reason.overloaded"));
    expect(overloaded).not.toMatch(/attempts|Service Unavailable|upstream/);
    expect(failureReason("after 3 attempts: 429 Too Many Requests")).toBe(gt("runNotice.reason.busy"));
    expect(failureReason("after 2 attempts: 502 Bad Gateway")).toBe(gt("runNotice.reason.serverError", { status: 502 }));
  });

  it("keeps anything else by its first line", () => {
    expect(failureReason("stat /w/report.md: no such file or directory\nmore")).toBe("stat /w/report.md: no such file or directory");
    expect(failureReason("任务账号已不可用")).toBe("任务账号已不可用");
  });
});
