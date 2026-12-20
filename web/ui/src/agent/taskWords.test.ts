import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { BackgroundTaskRun } from "@/api/taskCenterApi";
import { SUPPORTED_LOCALES } from "@/i18n";
import { newScheduleTiming, type ScheduleTiming } from "./schedulePresentation";
import { formatRunMoment, formatUpcoming, runLineWords, scheduleSummary, scheduleSummaryParts, scheduleWords, taskLineWords, weekdayName, zoneLabel, zoneName } from "./taskWords";

// Friday 13 November 2026, 10:00 local time.
const NOW = new Date(2026, 10, 13, 10, 0).getTime();
const at = (day: number, h: number, m = 0) => new Date(2026, 10, day, h, m).getTime();
const timing = (extra: Partial<ScheduleTiming>): ScheduleTiming => ({ ...newScheduleTiming(), ...extra });
const run = (extra: Partial<BackgroundTaskRun> = {}): BackgroundTaskRun => ({ id: "r", task_id: "t", source: "schedule", source_id: "j", title: "晨报", agent_id: "a", trigger: "schedule", status: "completed", revision: 1, attempt: 1, cancel_requested: false, created_at: at(13, 9), started_at: at(13, 9), finished_at: at(13, 9) + 8000, can_cancel: false, can_retry: false, waiting_human: false, ...extra });

beforeEach(() => { vi.useFakeTimers(); vi.setSystemTime(NOW); });
afterEach(() => { vi.useRealTimers(); });

describe("a moment still to come", () => {
  // Board 40: under "每周一、周四 09:00 运行" the next run is "11 月 16 日 09:00",
  // a date — "周一" would repeat what the rule has just said.
  it("is today, tomorrow, then a date — never a weekday", () => {
    expect(formatUpcoming(at(13, 18), NOW, "zh-CN")).toBe("今天 18:00");
    expect(formatUpcoming(at(14, 9), NOW, "zh-CN")).toBe("明天 09:00");
    expect(formatUpcoming(at(16, 9), NOW, "zh-CN")).toBe("11 月 16 日 09:00");
    expect(formatUpcoming(at(25, 9), NOW, "zh-CN")).toBe("11 月 25 日 09:00");
    expect(formatUpcoming(new Date(2027, 0, 4, 9).getTime(), NOW, "zh-CN")).toBe("2027 年 1 月 4 日 09:00");
    expect(formatUpcoming(at(14, 9), NOW, "en")).toBe("tomorrow at 09:00");
    expect(formatUpcoming(at(16, 9), NOW, "en")).toBe("Nov 16 at 09:00");
  });
});

describe("when a run started, for its row", () => {
  it("keeps the time of day however old the run is", () => {
    expect(formatRunMoment(NOW - 20_000, NOW, "zh-CN")).toBe("刚刚");
    expect(formatRunMoment(NOW - 5 * 60_000, NOW, "zh-CN")).toBe("5 分钟前");
    expect(formatRunMoment(at(13, 9), NOW, "zh-CN")).toBe("今天 09:00");
    expect(formatRunMoment(at(12, 21, 14), NOW, "zh-CN")).toBe("昨天 21:14");
    // Board 40: "11 月 10 日 09:00 · 你中途停止了". A task can run several times a day.
    expect(formatRunMoment(at(10, 9), NOW, "zh-CN")).toBe("11 月 10 日 09:00");
    expect(formatRunMoment(new Date(2025, 11, 30, 9).getTime(), NOW, "zh-CN")).toBe("2025 年 12 月 30 日 09:00");
    expect(formatRunMoment(at(10, 9), NOW, "en")).toBe("Nov 10 at 09:00");
    expect(formatRunMoment(Number.NaN, NOW, "zh-CN")).toBe("");
  });
});

describe("how often a task runs", () => {
  it("in Chinese", () => {
    expect(scheduleWords(timing({ frequency: "daily", time: "09:00" }), "zh-CN")).toBe("每天 09:00");
    expect(scheduleWords(timing({ frequency: "weekly", weekdays: [4, 1], time: "09:00" }), "zh-CN")).toBe("每周一、周四 09:00");
    expect(scheduleWords(timing({ frequency: "weekly", weekdays: [1, 2, 3, 4, 5], time: "09:00" }), "zh-CN")).toBe("工作日 09:00");
    expect(scheduleWords(timing({ frequency: "monthly", monthDay: 5, time: "08:30" }), "zh-CN")).toBe("每月 5 日 08:30");
    expect(scheduleWords(timing({ frequency: "once", at: "2026-11-20T09:00" }), "zh-CN")).toBe("11 月 20 日 09:00");
    expect(scheduleWords(timing({ frequency: "interval", every: 3, unit: "hours" }), "zh-CN")).toBe("每 3 小时");
  });

  it("in English, with the forms that agree", () => {
    expect(scheduleWords(timing({ frequency: "weekly", weekdays: [1, 4], time: "09:00" }), "en")).toBe("Every Mon and Thu at 09:00");
    expect(scheduleWords(timing({ frequency: "interval", every: 1, unit: "hours" }), "en")).toBe("Every hour");
    expect(scheduleWords(timing({ frequency: "interval", every: 5, unit: "minutes" }), "en")).toBe("Every 5 minutes");
  });

  it("as the editor's sentence, with when it runs next", () => {
    expect(scheduleSummary(timing({ frequency: "daily", time: "09:00" }), at(14, 9), NOW, "zh-CN")).toBe("每天 09:00 运行。下一次是明天 09:00。");
    expect(scheduleSummary(timing({ frequency: "daily", time: "09:00" }), null, NOW, "zh-CN")).toBe("每天 09:00 运行。");
    expect(scheduleSummary(timing({ frequency: "once", at: "2026-11-20T09:00" }), at(20, 9), NOW, "zh-CN")).toBe("11 月 20 日 09:00 运行一次。下一次是 11 月 20 日 09:00。");
    expect(scheduleSummary(timing({ frequency: "daily", time: "09:00" }), at(14, 9), NOW, "en")).toBe("Every day at 09:00. Next: tomorrow at 09:00.");
    expect(scheduleSummary(timing({ frequency: "weekly", weekdays: [1, 4], time: "09:00" }), at(16, 9), NOW, "zh-CN")).toBe("每周一、周四 09:00 运行。下一次是 11 月 16 日 09:00。");
  });

  // The editor sets the two sentences apart, so a narrow panel breaks between them.
  it("as its two sentences, for the editor to set apart", () => {
    expect(scheduleSummaryParts(timing({ frequency: "weekly", weekdays: [1, 4], time: "09:00" }), at(16, 9), NOW, "zh-CN"))
      .toEqual({ rule: "每周一、周四 09:00 运行。", next: "下一次是 11 月 16 日 09:00。", spaced: false });
    expect(scheduleSummaryParts(timing({ frequency: "daily", time: "09:00" }), at(14, 9), NOW, "en"))
      .toEqual({ rule: "Every day at 09:00.", next: "Next: tomorrow at 09:00.", spaced: true });
    expect(scheduleSummaryParts(timing({ frequency: "daily", time: "09:00" }), at(14, 9), NOW, "ja").spaced).toBe(false);
    expect(scheduleSummaryParts(timing({ frequency: "daily", time: "09:00" }), null, NOW, "zh-CN")).toEqual({ rule: "每天 09:00 运行。", next: "", spaced: false });
  });

  it("in every language, without a key showing through", () => {
    for (const locale of SUPPORTED_LOCALES) {
      for (const t of [timing({ frequency: "daily" }), timing({ frequency: "weekly", weekdays: [1, 3] }), timing({ frequency: "monthly", monthDay: 2 }), timing({ frequency: "once", at: "2026-11-20T09:00" }), timing({ frequency: "custom", cron: "0 9 * * *" })]) {
        const text = scheduleSummary(t, at(14, 9), NOW, locale);
        expect(text, locale).not.toMatch(/tasks\.|\{|\|/);
      }
    }
  });
});

describe("weekday names for the round buttons", () => {
  it("are one character where one is enough, and never a single Latin letter", () => {
    expect(weekdayName(1, "button", "zh-CN")).toBe("一");
    expect(weekdayName(0, "button", "ja")).toBe("日");
    expect(weekdayName(2, "button", "en")).toBe("Tue");
    expect(weekdayName(4, "button", "en")).toBe("Thu");
    expect(weekdayName(1, "long", "zh-CN")).toBe("星期一");
  });
});

describe("a time zone", () => {
  // Board 40 writes "新加坡时间": the place's time, as one says it — not the
  // standard's name ("新加坡标准时间").
  it("is named as people say it, with its offset", () => {
    expect(zoneLabel("Asia/Singapore", "zh-CN", NOW)).toBe("新加坡时间（UTC+8）");
    expect(zoneLabel("Asia/Singapore", "en", NOW)).toBe("Singapore Time (UTC+8)");
    expect(zoneLabel("America/New_York", "zh-CN", NOW)).toBe("纽约时间（UTC-5）");
    expect(zoneLabel("UTC", "en", NOW)).toBe("UTC");
    expect(zoneLabel("Not/AZone", "en", NOW)).toBe("Not/AZone");
  });

  it("goes by its name alone beside the time field, and by nothing when the browser has only an offset", () => {
    expect(zoneName("Asia/Singapore", "zh-CN", NOW)).toBe("新加坡时间");
    expect(zoneName("Asia/Singapore", "ja", NOW)).toBe("シンガポール時間");
    expect(zoneName("UTC", "zh-CN", NOW)).toBe("");
    expect(zoneName("Not/AZone", "zh-CN", NOW)).toBe("");
  });
});

describe("the second line of a row", () => {
  it("of a task, by what is going on", () => {
    expect(taskLineWords({ kind: "next", next: at(14, 9) }, "每天 09:00", "", NOW, "zh-CN")).toEqual({ text: "每天 09:00 · 下一次是明天 09:00", tone: "normal" });
    expect(taskLineWords({ kind: "running", since: NOW - 12_000 }, "", "", NOW, "zh-CN")).toEqual({ text: "正在运行 · 12 秒", tone: "live", action: "progress" });
    expect(taskLineWords({ kind: "failed", reason: "模型没有回应", canRetry: true }, "", "", NOW, "zh-CN")).toEqual({ text: "上一次没跑成：模型没有回应", tone: "danger", action: "retry" });
    expect(taskLineWords({ kind: "paused" }, "每周五 17:00", "", NOW, "zh-CN").text).toBe("已暂停 · 每周五 17:00");
    expect(taskLineWords({ kind: "waiting" }, "", "", NOW, "zh-CN")).toEqual({ text: "等你确认", tone: "warning", action: "confirm" });
    // Board 40: "上一次是昨天" — the day; the run's own row has the time.
    expect(taskLineWords({ kind: "listening", lastRun: at(12, 21) }, "", "CI 失败时运行", NOW, "zh-CN").text).toBe("CI 失败时运行 · 上一次是昨天");
    expect(taskLineWords({ kind: "listening", lastRun: at(13, 7) }, "", "CI 失败时运行", NOW, "zh-CN").text).toBe("CI 失败时运行 · 上一次是 3 小时前");
    expect(taskLineWords({ kind: "listening", lastRun: at(3, 9) }, "", "CI 失败时运行", NOW, "zh-CN").text).toBe("CI 失败时运行 · 上一次是 11 月 3 日");
    expect(taskLineWords({ kind: "listening" }, "", "CI 失败时运行", NOW, "zh-CN").text).toBe("CI 失败时运行 · 还没运行过");
    expect(taskLineWords({ kind: "queued", count: 2 }, "", "", NOW, "en").text).toBe("2 runs queued");
  });

  it("of a run, when and how it ended", () => {
    expect(runLineWords(run(), NOW, "zh-CN")).toEqual({ text: "今天 09:00 · 已完成，用了 8 秒", tone: "normal" });
    expect(runLineWords(run({ status: "failed", error: "模型没有回应" }), NOW, "zh-CN")).toEqual({ text: "今天 09:00 · 没跑成：模型没有回应", tone: "danger" });
    expect(runLineWords(run({ status: "cancelled" }), NOW, "zh-CN").text).toBe("今天 09:00 · 你中途停止了");
    expect(runLineWords(run({ status: "running", finished_at: undefined }), NOW, "zh-CN").tone).toBe("live");
    expect(runLineWords(run({ status: "cancelled", created_at: at(10, 9), started_at: at(10, 9), finished_at: at(10, 9, 1) }), NOW, "zh-CN").text).toBe("11 月 10 日 09:00 · 你中途停止了");
  });

  // In the run records a waiting run carries the "等你确认" tag beside its line,
  // so the line says where the run stands; anywhere else the line itself says it.
  it("of a run that waits for the user: the line does not repeat the tag beside it", () => {
    const waiting = run({ status: "running", waiting_human: true, finished_at: undefined });
    expect(runLineWords(waiting, NOW, "zh-CN")).toEqual({ text: "今天 09:00 · 等你确认", tone: "warning" });
    expect(runLineWords(waiting, NOW, "zh-CN", true)).toEqual({ text: "今天 09:00 · 还没跑完", tone: "normal" });
    for (const locale of SUPPORTED_LOCALES) expect(runLineWords(waiting, NOW, locale, true).text, locale).not.toMatch(/tasks\.|\{/);
  });
});
