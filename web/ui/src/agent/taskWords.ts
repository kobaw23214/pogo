// The task panel's rows and the editor's summary, as words (ui-details 40).
// What each row says is decided in taskRows.ts; this writes it in the
// interface language. Moments and lengths of time come from timeText.ts, the
// one place that writes them; this adds the one thing it has no word for — a
// moment still to come ("明天 09:00").
import type { Composer } from "vue-i18n";
import { getLocale, i18n } from "@/i18n";
import type { BackgroundTaskRun } from "@/api/taskCenterApi";
import { formatClock, formatDuration, formatRelativeShort, formatRelativeTime } from "./timeText";
import type { ScheduleTiming } from "./schedulePresentation";
import { runOutcome, type TaskLine } from "./taskRows";

function say(key: string, params: Record<string, unknown> = {}, locale: string = getLocale(), plural?: number): string {
  const composer = i18n.global as unknown as Composer;
  const text = plural === undefined ? composer.t(`tasks.${key}`, params, { locale }) : composer.t(`tasks.${key}`, params, { locale, plural });
  // "下一次是明天", but "下一次是 11 月 20 日": the space comes from what fills the slot.
  return spaced(text, locale);
}

const DAY = 86_400_000;
const chinese = (locale: string) => locale.startsWith("zh");

// Chinese sets a number apart from the characters around it ("11 月 16 日").
function spaced(text: string, locale: string): string {
  return chinese(locale) ? text.replace(/(\d)(?=\p{Script=Han})/gu, "$1 ").replace(/(\p{Script=Han})(?=\d)/gu, "$1 ") : text;
}

/** A Sunday, so day 0 to 6 of the week that follows it are Sunday to Saturday. */
const SUNDAY = new Date(2026, 10, 15, 12);

/** A weekday's name: "周一" / "Monday", or the shortest that still tells it apart, for a round button. */
export function weekdayName(day: number, style: "short" | "long" | "button", locale: string = getLocale()): string {
  const date = new Date(SUNDAY.getTime() + day * DAY);
  // One character is enough in Chinese, Japanese and Korean ("一", "月", "월");
  // a single Latin letter is not (T and T, S and S).
  const cjk = /^(zh|ja|ko)/.test(locale);
  const weekday = style === "long" ? "long" : style === "button" && cjk ? "narrow" : "short";
  const text = new Intl.DateTimeFormat(locale, { weekday }).format(date);
  return text.charAt(0).toLocaleUpperCase(locale) + text.slice(1);
}

/** The order the weekday buttons stand in: Monday first. */
export const WEEK_ORDER = [1, 2, 3, 4, 5, 6, 0] as const;

/** Calendar days from `now` forward to `ts`, in local time: 0 is today, 1 tomorrow. */
function daysAhead(ts: number, now: number): number {
  const midnight = (value: number) => { const d = new Date(value); d.setHours(0, 0, 0, 0); return d.getTime(); };
  return Math.round((midnight(ts) - midnight(now)) / DAY);
}

/** A day and its time of day, the year only when it is not this one: 11 月 16 日 09:00. */
function dateAndClock(ts: number, now: number, locale: string): string {
  const sameYear = new Date(ts).getFullYear() === new Date(now).getFullYear();
  const date = new Intl.DateTimeFormat(locale, sameYear ? { month: "short", day: "numeric" } : { year: "numeric", month: "short", day: "numeric" }).format(ts);
  return say("dayAt", { day: spaced(date, locale), time: formatClock(ts, locale) }, locale);
}

/**
 * A moment still to come: 今天 18:00 / 明天 09:00 / 11 月 16 日 09:00. Past
 * tomorrow it is the date, not the weekday: under "每周一、周四 09:00 运行" a
 * "下一次是周一" would say nothing the rule has not said (board 40).
 */
export function formatUpcoming(ts: number, now = Date.now(), locale: string = getLocale()): string {
  if (!Number.isFinite(ts)) return "";
  if (ts < now - 60_000) return formatRelativeTime(ts, now, locale);
  const days = daysAhead(ts, now), time = formatClock(ts, locale);
  if (days <= 0) return say("todayAt", { time }, locale);
  if (days === 1) return say("tomorrowAt", { time }, locale);
  return dateAndClock(ts, now, locale);
}

/**
 * When a run started, for its row: 刚刚 / 5 分钟前 / 今天 09:00 / 昨天 21:14 /
 * 11 月 10 日 09:00. Older than yesterday it keeps the time of day — a task
 * can run more than once a day, and the row is the record of one run.
 */
export function formatRunMoment(ts: number, now = Date.now(), locale: string = getLocale()): string {
  if (!Number.isFinite(ts)) return "";
  return daysAhead(ts, now) <= -2 ? dateAndClock(ts, now, locale) : formatRelativeTime(ts, now, locale);
}

/** A calendar date picked in the editor ("2026-11-20"), written out. */
export function formatPickedDate(value: string, locale: string = getLocale()): string {
  const match = /^(\d{4})-(\d{2})-(\d{2})$/.exec(value);
  if (!match) return value;
  const date = new Date(Number(match[1]), Number(match[2]) - 1, Number(match[3]), 12);
  const sameYear = date.getFullYear() === new Date().getFullYear();
  return spaced(new Intl.DateTimeFormat(locale, sameYear ? { month: "short", day: "numeric" } : { year: "numeric", month: "short", day: "numeric" }).format(date), locale);
}

/** How often a timing runs: 每天 09:00 / 每周一、周四 09:00 / 每月 5 日 09:00 / 11 月 20 日 09:00. */
export function scheduleWords(timing: ScheduleTiming, locale: string = getLocale()): string {
  const time = timing.time;
  switch (timing.frequency) {
    case "daily": return say("everyDay", { time }, locale);
    case "weekdays": return say("everyWorkday", { time }, locale);
    case "weekly": {
      const days = [...new Set(timing.weekdays)].sort((a, b) => ((a + 6) % 7) - ((b + 6) % 7));
      if (days.length === 7) return say("everyDay", { time }, locale);
      if (days.length === 5 && [1, 2, 3, 4, 5].every((day) => days.includes(day))) return say("everyWorkday", { time }, locale);
      const names = new Intl.ListFormat(locale, { style: "long", type: "conjunction" }).format(days.map((day) => weekdayName(day, "short", locale)));
      return say("everyWeek", { days: chinese(locale) ? names.replace(/,\s*|和/g, "、") : names, time }, locale);
    }
    case "monthly": return say("everyMonth", { day: timing.monthDay, time }, locale);
    case "once": {
      const [date = "", clock = ""] = timing.at.split("T");
      return say("onceOn", { date: formatPickedDate(date, locale), time: clock }, locale);
    }
    case "hourly": return say("everyHour", { minute: String(timing.minute).padStart(2, "0") }, locale);
    case "interval": return say(`every_${timing.unit}`, { n: timing.every }, locale, timing.every);
    default: return say("custom", { cron: timing.cron }, locale);
  }
}

/**
 * The editor's summary as its two sentences: the rule, and when it runs next
 * (empty when that is not known). They are kept apart so a narrow panel breaks
 * the line between them, never inside a date (board 40 draws the long one on
 * two lines). `spaced` says whether the language sets a space between them.
 */
export function scheduleSummaryParts(timing: ScheduleTiming, next: number | null, now = Date.now(), locale: string = getLocale()): { rule: string; next: string; spaced: boolean } {
  const rule = say(timing.frequency === "once" ? "runsOnce" : "runs", { rule: scheduleWords(timing, locale) }, locale);
  return { rule, next: next === null ? "" : say("nextIs", { next: formatUpcoming(next, now, locale) }, locale), spaced: !(chinese(locale) || locale === "ja") };
}

/** The editor's sentence under "when": 每天 09:00 运行。下一次是明天 09:00。 */
export function scheduleSummary(timing: ScheduleTiming, next: number | null, now = Date.now(), locale: string = getLocale()): string {
  const parts = scheduleSummaryParts(timing, next, now, locale);
  return parts.next ? `${parts.rule}${parts.spaced ? " " : ""}${parts.next}` : parts.rule;
}

const zonePart = (zone: string, options: Intl.DateTimeFormatOptions, lang: string, at: number) =>
  new Intl.DateTimeFormat(lang, { timeZone: zone, ...options }).formatToParts(at).find((p) => p.type === "timeZoneName")?.value ?? "";

/**
 * A time zone by the place it is the time of: 新加坡时间 / Singapore Time /
 * 纽约时间. The short generic name, which is how one says it ("新加坡时间", not
 * "新加坡标准时间"); empty when the browser has only an offset for the zone.
 */
export function zoneName(zone: string, locale: string = getLocale(), at = Date.now()): string {
  try {
    const name = zonePart(zone, { timeZoneName: "shortGeneric" }, locale, at);
    return !name || /^GMT|^UTC/.test(name) ? "" : name;
  } catch {
    return "";
  }
}

/** A time zone with its offset, for choosing one: 新加坡时间（UTC+8）. */
export function zoneLabel(zone: string, locale: string = getLocale(), at = Date.now()): string {
  try {
    const offset = zonePart(zone, { timeZoneName: "shortOffset" }, "en", at).replace(/^GMT/, "UTC").replace(/^UTC$/, "UTC+0");
    const name = zoneName(zone, locale, at);
    if (!name) return offset === "UTC+0" && zone === "UTC" ? "UTC" : `${zone} (${offset})`;
    return say("zone", { name, offset }, locale);
  } catch {
    return zone;
  }
}

export type Tone = "normal" | "live" | "danger" | "warning";

export interface LineWords {
  text: string;
  tone: Tone;
  /** A word to act on, after the text: 看进度, 重试, 去确认. */
  action?: "progress" | "retry" | "confirm";
}

/** The second line of a task's row. `schedule` is how often it runs, when the panel knows. */
export function taskLineWords(line: TaskLine, schedule: string, condition: string, now = Date.now(), locale: string = getLocale()): LineWords {
  switch (line.kind) {
    case "waiting": return { text: say("waiting", {}, locale), tone: "warning", action: "confirm" };
    case "running": {
      const elapsed = line.since ? formatDuration(now - line.since, locale) : "";
      return { text: elapsed ? say("runningFor", { time: elapsed }, locale) : say("running", {}, locale), tone: "live", action: "progress" };
    }
    case "queued": return { text: say("queued", { n: line.count }, locale, line.count), tone: "normal" };
    case "failed": return { text: line.reason ? say("lastFailedBecause", { reason: line.reason }, locale) : say("lastFailed", {}, locale), tone: "danger", action: line.canRetry ? "retry" : undefined };
    case "paused": return { text: schedule ? say("pausedWith", { schedule }, locale) : say("paused", {}, locale), tone: "normal" };
    case "expired": return { text: say("expired", {}, locale), tone: "normal" };
    case "listening": {
      const what = condition || say("whenConditionMet", {}, locale);
      // The short form of the moment — 昨天, not 昨天 21:14: the run's own row has the time.
      return { text: line.lastRun ? say("listeningLast", { what, last: formatRelativeShort(line.lastRun, now, locale) }, locale) : say("listeningNever", { what }, locale), tone: "normal" };
    }
    case "next": {
      if (!schedule) return { text: line.next ? say("nextOnly", { next: formatUpcoming(line.next, now, locale) }, locale) : say("noNext", {}, locale), tone: "normal" };
      return { text: line.next ? say("scheduleAndNext", { schedule, next: formatUpcoming(line.next, now, locale) }, locale) : schedule, tone: "normal" };
    }
  }
}

/**
 * The second line of a run's row: 今天 09:00 · 已完成，用了 8 秒. `tagged` is
 * for the row that carries the "等你确认" tag beside this line (the run
 * records): there the line says where the run stands instead of repeating it.
 */
export function runLineWords(run: BackgroundTaskRun, now = Date.now(), locale: string = getLocale(), tagged = false): LineWords {
  const when = formatRunMoment(run.started_at ?? run.created_at, now, locale);
  const outcome = runOutcome(run);
  let text: string, tone: Tone = "normal";
  switch (outcome.kind) {
    case "queued": text = say("runQueued", {}, locale); break;
    case "running": {
      const elapsed = formatDuration(now - outcome.since, locale);
      text = elapsed ? say("runningFor", { time: elapsed }, locale) : say("running", {}, locale);
      tone = "live";
      break;
    }
    case "waiting":
      if (tagged) text = say("runNotFinished", {}, locale);
      else { text = say("waiting", {}, locale); tone = "warning"; }
      break;
    case "stopping": text = say("stopping", {}, locale); break;
    case "completed": {
      const took = outcome.took ? formatDuration(outcome.took, locale) : "";
      text = took ? say("completedIn", { time: took }, locale) : say("completed", {}, locale);
      break;
    }
    case "stopped": text = say("stoppedByYou", {}, locale); break;
    case "failed": text = outcome.reason ? say("failedBecause", { reason: outcome.reason }, locale) : say("failed", {}, locale); tone = "danger"; break;
  }
  return { text: say("whenAndWhat", { when, what: text }, locale), tone };
}
