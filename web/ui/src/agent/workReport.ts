// The work report (docs/work-report.md). On the account's own assistant page
// "/report <period>" ("/报表") is not a command: commands never reach a
// conversation (composerIntent.ts), and this one is meant to. In the box it
// is a card, the composer's report token, followed by the period's words.
// Sent, it is a request with the days written out in the person's language,
// wrapped in a <work-report> tag that names the period: the assistant reads
// the days from it, and the page draws the message as a card again
// (ReportRequestCard.vue). The assistant answers with its activity_report
// tool, which counts the facts for those days on the server; a period that
// runs to today also says what stands now — what the daily brief said before
// it became part of the report on 2026-12-04.
//
// The period words are matched before translation: English everywhere, and
// the Chinese ones people type on this product. Anything else is passed on
// as the person wrote it, for the assistant to read.

import type { StarterCard } from "@/api/types";

export const REPORT_COMMAND = "/report";
/** Typed instead of /report; the menu finds the command by these too. */
export const REPORT_ALIASES: readonly string[] = ["/报表"];

export type ReportPeriodKind = "today" | "yesterday" | "week" | "lastWeek" | "month" | "lastMonth" | "days" | "range";

export interface ReportPeriod {
  kind: ReportPeriodKind;
  /** Inclusive local days, YYYY-MM-DD. */
  since: string;
  until: string;
  /** For "days": how many, today included. */
  days?: number;
}

const WORDS: Record<Exclude<ReportPeriodKind, "days" | "range">, readonly string[]> = {
  today: ["today", "今天", "今日"],
  yesterday: ["yesterday", "昨天", "昨日"],
  week: ["week", "this week", "this-week", "本周", "这周", "本週", "這週"],
  lastWeek: ["last week", "last-week", "上周", "上週"],
  month: ["month", "this month", "this-month", "本月", "这个月", "這個月"],
  lastMonth: ["last month", "last-month", "上月", "上个月", "上個月"],
};

/** The most days one period may name: the server's limit for one report. */
export const MAX_REPORT_DAYS = 31;

export function isReportCommand(word: string): boolean {
  return word === REPORT_COMMAND || REPORT_ALIASES.includes(word);
}

/** The words after the command when line is a report request; null when it is not one. */
export function reportArgument(line: string): string | null {
  const trimmed = line.trim();
  const word = trimmed.split(/\s+/, 1)[0] ?? "";
  if (!isReportCommand(word)) return null;
  return trimmed.slice(word.length).trim();
}

/** Whether the report is offered: the account's own assistant page, not a group chat. */
export function reportHere(where: { superAgent: boolean; room: boolean }): boolean {
  return where.superAgent && !where.room;
}

/** The commands to offer, without /report where it is not. */
export function withReport<T extends { name: string }>(commands: readonly T[], report: boolean): T[] {
  return commands.filter((command) => report || command.name !== REPORT_COMMAND);
}

function pad(n: number): string {
  return String(n).padStart(2, "0");
}

export function localDay(d: Date): string {
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}`;
}

function addDays(d: Date, n: number): Date {
  return new Date(d.getFullYear(), d.getMonth(), d.getDate() + n);
}

function dayOf(text: string, now: Date): Date | null {
  const full = /^(\d{4})-(\d{1,2})-(\d{1,2})$/.exec(text);
  const short = /^(\d{1,2})-(\d{1,2})$/.exec(text);
  const [y, m, d] = full ? [Number(full[1]), Number(full[2]), Number(full[3])]
    : short ? [now.getFullYear(), Number(short[1]), Number(short[2])] : [0, 0, 0];
  if (!y) return null;
  const date = new Date(y, m - 1, d);
  return date.getFullYear() === y && date.getMonth() === m - 1 && date.getDate() === d ? date : null;
}

/**
 * reportPeriod reads the words after /report. Nothing is today. A week runs
 * from Monday. "7d", "7 days" or "近7天" is the last seven days, today
 * included. Dates are a day or a range ("2026-11-24..2026-11-30", "至", "to",
 * "~"); a range is passed on as written even when it is longer than the
 * server reads at once, so its refusal says so. null: not a period.
 */
export function reportPeriod(arg: string, now: Date): ReportPeriod | null {
  const text = arg.trim().toLowerCase().replace(/\s+/g, " ");
  const today = new Date(now.getFullYear(), now.getMonth(), now.getDate());
  const span = (kind: ReportPeriodKind, since: Date, until: Date): ReportPeriod => ({ kind, since: localDay(since), until: localDay(until) });
  const is = (kind: keyof typeof WORDS) => WORDS[kind].includes(text);
  if (text === "" || is("today")) return span("today", today, today);
  if (is("yesterday")) return span("yesterday", addDays(today, -1), addDays(today, -1));
  const monday = addDays(today, -((today.getDay() + 6) % 7));
  if (is("week")) return span("week", monday, today);
  if (is("lastWeek")) return span("lastWeek", addDays(monday, -7), addDays(monday, -1));
  const first = new Date(today.getFullYear(), today.getMonth(), 1);
  if (is("month")) return span("month", first, today);
  if (is("lastMonth")) return span("lastMonth", new Date(today.getFullYear(), today.getMonth() - 1, 1), addDays(first, -1));
  const days = /^(?:近|最近|过去|過去|last )?\s*(\d{1,2})\s*(?:d|days?|天|日)$/.exec(text);
  if (days) {
    const n = Number(days[1]);
    if (n < 1 || n > MAX_REPORT_DAYS) return null;
    return { ...span("days", addDays(today, -(n - 1)), today), days: n };
  }
  const range = /^(\S+?)\s*(?:\.\.|~|～|至|到| to )\s*(\S+)$/.exec(text);
  const from = range ? dayOf(range[1], now) : dayOf(text, now);
  const to = range ? dayOf(range[2], now) : from;
  if (!from || !to || to < from) return null;
  return span("range", from, to);
}

type Translate = (key: string, values?: Record<string, unknown>) => string;

/**
 * The report's suggestions for the empty assistant page. A click puts the
 * command in the box, as every suggestion fills rather than sends
 * (composerIntent.ts); the days are written out when it is sent, so a page
 * left open overnight still asks for the right ones.
 */
export function reportStarterCards(t: Translate): StarterCard[] {
  return [
    { title: t("superAssistant.reportStarterToday"), prompt: `${REPORT_COMMAND} today` },
    { title: t("superAssistant.reportStarterWeek"), prompt: `${REPORT_COMMAND} week` },
  ];
}

/** The host's suggestion the week's report stands in for (web/super_assistant.go, superAssistantStarters). */
const RECENT_WORK_STARTER = "我最近在各个 Agent 里都做了些什么？";

/**
 * The assistant page's suggestions with the report among them. Its
 * definition's own come with every account's assistant: the week's report
 * takes the place of the one that asks the same thing in other words, so the
 * others — handing work to an Agent first among them — stay in view. A
 * definition with none gets both of the report's.
 */
export function withReportStarters(cards: readonly StarterCard[], t: Translate): StarterCard[] {
  const [today, week] = reportStarterCards(t);
  if (!cards.length) return [today, week];
  return [week, ...cards.filter((card) => card.prompt?.trim() !== RECENT_WORK_STARTER)];
}

/** The request a /report line asks for, in the person's language with the days written out. */
export function reportRequestText(arg: string, now: Date, t: Translate): string {
  const p = reportPeriod(arg, now);
  if (!p) return t("superAssistant.reportFree", { text: arg.trim() });
  const values = { since: p.since, until: p.until, date: p.until, n: p.days ?? 0 };
  switch (p.kind) {
    case "today": return t("superAssistant.reportToday", values);
    case "yesterday": return t("superAssistant.reportYesterday", values);
    case "week": return t("superAssistant.reportWeek", values);
    case "lastWeek": return t("superAssistant.reportLastWeek", values);
    case "month": return t("superAssistant.reportMonth", values);
    case "lastMonth": return t("superAssistant.reportLastMonth", values);
    case "days": return t("superAssistant.reportDays", values);
    case "range": return p.since === p.until ? t("superAssistant.reportDay", { date: p.since }) : t("superAssistant.reportRange", values);
  }
}

// ── The request as sent ─────────────────────────────────────────────────────

const REPORT_TAG = "work-report";

/** activity_report's names for the periods it knows (tools/activity_report.go ActivityPeriods). */
export const REPORT_PERIOD_NAMES: readonly string[] = ["today", "yesterday", "this_week", "last_week", "this_month", "last_month", "last_7_days", "last_30_days"];

const NAMED: Partial<Record<ReportPeriodKind, string>> = {
  today: "today", yesterday: "yesterday", week: "this_week", lastWeek: "last_week", month: "this_month", lastMonth: "last_month",
};

function periodName(p: ReportPeriod): string {
  if (p.kind === "days") return p.days === 7 ? "last_7_days" : p.days === 30 ? "last_30_days" : "";
  return NAMED[p.kind] ?? "";
}

/** A sent report request, read back from its message. */
export interface ReportRequest {
  /** activity_report's name for the period, when it has one; "" otherwise. */
  period: string;
  /** The period's days as they were when it was sent; "" when the words named none. */
  since: string;
  until: string;
  /** What the person wrote after /report: what an edit puts back in the box. */
  words: string;
  /** The request in the sender's language: what the assistant read. */
  text: string;
}

const escapeAttribute = (s: string) => s.replace(/&/g, "&amp;").replace(/"/g, "&quot;").replace(/</g, "&lt;").replace(/>/g, "&gt;");
const unescapeAttribute = (s: string) => s.replace(/&quot;/g, "\"").replace(/&lt;/g, "<").replace(/&gt;/g, ">").replace(/&amp;/g, "&");

/** The message a /report line is sent as: the request, in a tag that names its period and days. */
export function reportRequestMessage(arg: string, now: Date, t: Translate): string {
  const words = arg.trim();
  const p = reportPeriod(words, now);
  const name = p ? periodName(p) : "";
  const attributes = [
    name && `period="${name}"`,
    p && `since="${p.since}" until="${p.until}"`,
    words && `words="${escapeAttribute(words)}"`,
  ].filter(Boolean).map((a) => ` ${a}`).join("");
  return `<${REPORT_TAG}${attributes}>${reportRequestText(words, now, t)}</${REPORT_TAG}>`;
}

const REQUEST = /^<work-report((?:\s+[a-z]+="[^"]*")*)>([\s\S]*)<\/work-report>$/;
const DAY = /^\d{4}-\d{2}-\d{2}$/;

/** The report request a message is, or null for any other message. */
export function parseReportRequest(message: string): ReportRequest | null {
  const match = REQUEST.exec(message.trim());
  if (!match) return null;
  const attributes: Record<string, string> = {};
  for (const [, key, value] of match[1]!.matchAll(/([a-z]+)="([^"]*)"/g)) attributes[key!] = unescapeAttribute(value!);
  const since = DAY.test(attributes.since ?? "") ? attributes.since! : "";
  const until = DAY.test(attributes.until ?? "") ? attributes.until! : "";
  return {
    period: REPORT_PERIOD_NAMES.includes(attributes.period ?? "") ? attributes.period! : "",
    since: since && until ? since : "",
    until: since && until ? until : "",
    words: attributes.words ?? "",
    text: match[2]!.trim(),
  };
}

/** The line a sent request goes back into the box as, to be changed and sent again. */
export function reportRequestLine(request: ReportRequest): string {
  return `${REPORT_COMMAND} ${request.words}`;
}

/** A message the way it is typed: a report request back to its /report line; anything else as it is. */
export function typedReportText(message: string): string {
  const request = parseReportRequest(message);
  return request ? reportRequestLine(request) : message;
}

/** The period a report card names: its name in the reader's language; "" for days the words gave. */
export function reportCardPeriod(request: ReportRequest, t: Translate): string {
  return request.period ? t(`superAssistant.reportPeriod_${request.period}`) : "";
}

/** The days a report card shows: one day, or the first and the last. */
export function reportCardDays(request: ReportRequest): string {
  if (!request.since) return "";
  return request.since === request.until ? request.since : `${request.since} – ${request.until}`;
}
