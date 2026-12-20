import type { Composer } from "vue-i18n";
import { getLocale, i18n } from "@/i18n";

// How this product writes a moment and a length of time. One module, because
// the same two questions — "when was that" and "how long did it take" — used
// to be answered a dozen ways: "0分钟后" for a session made this minute, "3ms"
// and "1.0s" and "33.7s" for work, read out by a screen reader as written.
//
// The words come from the language packs (timeText.*); dates, weekdays and the
// clock come from Intl, so each language keeps its own order and names.
//
//   a moment, in full     刚刚 / 5 分钟前 / 今天 18:05 / 昨天 18:05 / 11 月 12 日 / 2025 年 11 月 12 日
//   a moment, in a list   刚刚 / 5 分钟前 / 2 小时前 / 昨天 / 周一 / 11 月 3 日 / 2025 年 11 月 3 日
//   a day                 11 月 3 日 / 2025 年 11 月 3 日
//   a length of time      (nothing under a second) / 16 秒 / 1 分 5 秒 / 2 小时 3 分

const SECOND = 1000;
const MINUTE = 60 * SECOND;
const HOUR = 60 * MINUTE;
const DAY = 24 * HOUR;

function say(key: string, locale: string, params: Record<string, unknown> = {}): string {
  return (i18n.global as unknown as Composer).t(`timeText.${key}`, params, { locale });
}

type DateStyle = "clock" | "monthDay" | "yearMonthDay" | "weekday" | "full";
const formatters = new Map<string, Intl.DateTimeFormat>();
function dateFormat(locale: string, style: DateStyle): Intl.DateTimeFormat {
  const key = `${locale}|${style}`;
  let format = formatters.get(key);
  if (!format) {
    const chinese = locale.startsWith("zh");
    const options: Intl.DateTimeFormatOptions =
      style === "clock" ? { hour: "2-digit", minute: "2-digit", hourCycle: "h23" } :
      style === "monthDay" ? { month: "short", day: "numeric" } :
      style === "yearMonthDay" ? { year: "numeric", month: "short", day: "numeric" } :
      // A one-letter weekday ("火", "화") says too little on its own; Chinese
      // already has a two-character short form.
      style === "weekday" ? { weekday: chinese ? "short" : "long" } :
      { year: "numeric", month: "short", day: "numeric", hour: "2-digit", minute: "2-digit", hourCycle: "h23" };
    format = new Intl.DateTimeFormat(locale, options);
    formatters.set(key, format);
  }
  return format;
}

// Chinese sets a number apart from the characters around it ("11 月 12 日");
// Intl writes them closed up. Other scripts keep what Intl gives.
/** A space between Han and digits in Chinese: "5 分钟前", "上次用是 5 分钟前". */
export function spaced(text: string, locale: string): string {
  if (!locale.startsWith("zh")) return text;
  return text.replace(/(\d)(?=\p{Script=Han})/gu, "$1 ").replace(/(\p{Script=Han})(?=\d)/gu, "$1 ");
}

// A weekday or month standing alone is a label, and a label starts with a
// capital in the languages that have one ("mardi" → "Mardi").
function label(text: string, locale: string): string {
  return text ? text.charAt(0).toLocaleUpperCase(locale) + text.slice(1) : text;
}

function dated(ts: number, locale: string, style: DateStyle): string {
  return label(spaced(dateFormat(locale, style).format(ts), locale), locale);
}

/** Whole calendar days from `ts` back to `now` in local time: 0 is today, 1 yesterday. */
function daysAgo(ts: number, now: number): number {
  const midnight = (value: number) => { const d = new Date(value); d.setHours(0, 0, 0, 0); return d.getTime(); };
  // Rounded, because a day with a clock change is 23 or 25 hours long.
  return Math.round((midnight(now) - midnight(ts)) / DAY);
}

const valid = (ts: number) => typeof ts === "number" && Number.isFinite(ts);

/** The clock time alone: 18:05. */
export function formatClock(ts: number, locale: string = getLocale()): string {
  return valid(ts) ? dateFormat(locale, "clock").format(ts) : "";
}

/** The whole moment, for a tooltip: 2026 年 11 月 12 日 18:05. */
export function formatMoment(ts: number, locale: string = getLocale()): string {
  return valid(ts) ? spaced(dateFormat(locale, "full").format(ts), locale) : "";
}

/**
 * How a date further back than the last few days is written. By default the
 * year is left out while it is this one; `year: "always"` keeps it, for the
 * workspace's files, where the user asked to read the year off every date
 * (2026-12-05).
 */
export interface RelativeOptions { year?: "always" }

function datedStyle(ts: number, now: number, options: RelativeOptions): DateStyle {
  return options.year === "always" || new Date(ts).getFullYear() !== new Date(now).getFullYear() ? "yearMonthDay" : "monthDay";
}

/**
 * A moment written out: 刚刚 / 5 分钟前 / 今天 18:05 / 昨天 18:05 / 11 月 12 日,
 * with the year once it is not this one. A time slightly in the future is a
 * clock that disagrees, not a prediction: it reads as "just now".
 */
export function formatRelativeTime(ts: number, now = Date.now(), locale: string = getLocale(), options: RelativeOptions = {}): string {
  if (!valid(ts)) return "";
  const age = now - ts;
  if (age < MINUTE) return say("justNow", locale);
  if (age < HOUR) return say("minutesAgo", locale, { n: Math.floor(age / MINUTE) });
  const days = daysAgo(ts, now);
  if (days <= 0) return say("todayAt", locale, { time: formatClock(ts, locale) });
  if (days === 1) return say("yesterdayAt", locale, { time: formatClock(ts, locale) });
  return dated(ts, locale, datedStyle(ts, now, options));
}

/**
 * The same moment where there is one narrow column for it — a list row:
 * 刚刚 / 5 分钟前 / 2 小时前 / 昨天 / 周一 / 11 月 3 日. The exact time belongs
 * in the row's tooltip (formatMoment).
 */
export function formatRelativeShort(ts: number, now = Date.now(), locale: string = getLocale(), options: RelativeOptions = {}): string {
  if (!valid(ts)) return "";
  const age = now - ts;
  if (age < MINUTE) return say("justNow", locale);
  if (age < HOUR) return say("minutesAgo", locale, { n: Math.floor(age / MINUTE) });
  const days = daysAgo(ts, now);
  if (days <= 0) return say("hoursAgo", locale, { n: Math.floor(age / HOUR) });
  if (days === 1) return say("yesterday", locale);
  if (days < 7) return dated(ts, locale, "weekday");
  return dated(ts, locale, datedStyle(ts, now, options));
}

/**
 * A day on its own, where the hour does not matter ("created on …"):
 * 11 月 12 日, with the year once it is not this one.
 */
export function formatDay(ts: number, now = Date.now(), locale: string = getLocale()): string {
  if (!valid(ts)) return "";
  return dated(ts, locale, new Date(ts).getFullYear() === new Date(now).getFullYear() ? "monthDay" : "yearMonthDay");
}

/** A sent message always shows its clock time, including older messages. */
export function formatSentTime(ts: number, now = Date.now(), locale: string = getLocale()): string {
  if (!valid(ts) || ts <= 0 || !valid(new Date(ts).getTime())) return "";
  const time = formatClock(ts, locale);
  const days = daysAgo(ts, now);
  if (days === 0) return say("todayAt", locale, { time });
  if (days === 1) return say("yesterdayAt", locale, { time });
  return `${formatDay(ts, now, locale)} ${time}`;
}

/**
 * How long something took: nothing under a second, then 16 秒 / 1 分 5 秒 /
 * 2 小时 3 分. Whole units only, counted down rather than rounded, so a running
 * clock never shows a second that has not passed.
 *
 * Returns "" when there is nothing worth writing; callers leave the slot out
 * rather than print a label with no value.
 */
export function formatDuration(ms: number, locale: string = getLocale()): string {
  if (!valid(ms) || ms < SECOND) return "";
  const total = Math.floor(ms / SECOND);
  if (total < 60) return say("seconds", locale, { n: total });
  if (total < 3600) {
    const m = Math.floor(total / 60), s = total % 60;
    return s ? say("minutesSeconds", locale, { m, s }) : say("minutes", locale, { n: m });
  }
  const h = Math.floor(total / 3600), m = Math.floor((total % 3600) / 60);
  return m ? say("hoursMinutes", locale, { h, m }) : say("hours", locale, { n: h });
}

/**
 * A countdown, where every second matters and a unit would be noise: 4:52.
 * Used by the confirmation card's "… 后按拒绝处理".
 */
export function formatCountdown(ms: number): string {
  const total = Math.max(0, Math.ceil((valid(ms) ? ms : 0) / SECOND));
  return `${Math.floor(total / 60)}:${String(total % 60).padStart(2, "0")}`;
}
