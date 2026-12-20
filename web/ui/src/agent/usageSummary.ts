/**
 * The usage page's arithmetic (parity item 7): which rows a period covers, the
 * sums by Agent, model and account, and how the numbers are written. No DOM,
 * no requests — the page and its tests both use it.
 *
 * Two rules from the ledger (web/usage_ledger.go) hold everywhere here:
 * cache_read is already part of input and reasoning part of output, so "how
 * many tokens" is input + output and nothing more; and cost covers only the
 * calls whose model declared a price, in that price's own unit.
 */
import type { UsageLabel, UsageRow, UsageSum, UsageWindow } from "@/api/usage";

export type UsagePeriod = "today" | "week" | "month";

/** How many days each period covers, today included. */
export const PERIOD_DAYS: Record<UsagePeriod, number> = { today: 1, week: 7, month: 30 };

const pad = (n: number) => String(n).padStart(2, "0");

/** A calendar day in this browser, as the server writes days: 2026-11-16. */
export function localDay(date = new Date()): string {
  return `${date.getFullYear()}-${pad(date.getMonth() + 1)}-${pad(date.getDate())}`;
}

/** A day moved by n days: calendar arithmetic, no time zone involved. */
export function shiftDay(day: string, n: number): string {
  const [y, m, d] = day.split("-").map(Number);
  return new Date(Date.UTC(y!, (m ?? 1) - 1, (d ?? 1) + n)).toISOString().slice(0, 10);
}

/**
 * The span the page asks for, once: a month back from this browser's today and
 * a day either side. Days are the server's local days and its today may be a
 * day off this browser's (a server on UTC, a browser in China before 8 in the
 * morning); asked this way, the server's today and the 29 days before it are
 * always inside, and the periods are cut from the answer by the server's today.
 */
export function requestSpan(browserToday: string): { from: string; to: string } {
  return { from: shiftDay(browserToday, -31), to: shiftDay(browserToday, 1) };
}

export function emptySum(): UsageSum {
  return { calls: 0, input: 0, cache_read: 0, output: 0, reasoning: 0, ms: 0, cost: 0, priced_calls: 0, subagent_calls: 0 };
}

function addInto(into: UsageSum, row: UsageSum): void {
  into.calls += row.calls || 0;
  into.input += row.input || 0;
  into.cache_read += row.cache_read || 0;
  into.output += row.output || 0;
  into.reasoning += row.reasoning || 0;
  into.ms += row.ms || 0;
  into.cost += row.cost || 0;
  into.priced_calls += row.priced_calls || 0;
  into.subagent_calls = (into.subagent_calls ?? 0) + (row.subagent_calls ?? 0);
}

export function sumOf(rows: readonly UsageSum[]): UsageSum {
  const sum = emptySum();
  for (const row of rows) addInto(sum, row);
  return sum;
}

/** Tokens used: what was read plus what was written. Cache hits and thinking
 *  are inside these two already. */
export const tokensOf = (sum: UsageSum): number => (sum.input || 0) + (sum.output || 0);

/**
 * The rows of one period, which ends on the server's today; with `account`,
 * only that account's ("" is the calls nobody owns).
 */
export function rowsIn(rows: readonly UsageRow[], today: string, period: UsagePeriod, account?: string): UsageRow[] {
  const first = shiftDay(today, -(PERIOD_DAYS[period] - 1));
  return rows.filter((row) => row.day >= first && row.day <= today && (account === undefined || (row.account ?? "") === account));
}

export interface UsageGroup {
  key: string;
  sum: UsageSum;
}

/** Rows summed by a key, the largest first: by tokens, then calls. */
export function groupRows(rows: readonly UsageRow[], keyOf: (row: UsageRow) => string): UsageGroup[] {
  const groups = new Map<string, UsageSum>();
  for (const row of rows) {
    const key = keyOf(row);
    let sum = groups.get(key);
    if (!sum) groups.set(key, (sum = emptySum()));
    addInto(sum, row);
  }
  return [...groups.entries()]
    .map(([key, sum]) => ({ key, sum }))
    .sort((a, b) => tokensOf(b.sum) - tokensOf(a.sum) || b.sum.calls - a.sum.calls || a.key.localeCompare(b.key));
}

/** A model is told apart by its line too: the same name on two lines is two rows. */
export const modelKey = (row: UsageRow): string => `${row.line ?? ""}\u0000${row.model ?? ""}`;
export function splitModelKey(key: string): { line: string; model: string } {
  const at = key.indexOf("\u0000");
  return at < 0 ? { line: "", model: key } : { line: key.slice(0, at), model: key.slice(at + 1) };
}

/** part / whole, 0 when there is no whole. */
export function share(part: number, whole: number): number {
  return whole > 0 ? part / whole : 0;
}

/** How much of a sum's cost is known: none of it (no call had a price), part
 *  of it, or all of it. A sum with no price must not read as "0". */
export function costCoverage(sum: UsageSum): "none" | "partial" | "all" {
  if (!sum.priced_calls) return "none";
  return sum.priced_calls < sum.calls ? "partial" : "all";
}

/** What the input hit in the cache, as a share of the input; null with no input. */
export function cacheShare(sum: UsageSum): number | null {
  return sum.input > 0 ? Math.min(1, sum.cache_read / sum.input) : null;
}

/**
 * The group that most of the tokens went to, for "where it went": only when
 * there is more than one to choose from, and the first is a real part of the
 * whole. null otherwise — one Agent at 100% is not news.
 */
export function leading(groups: readonly UsageGroup[], total: UsageSum): { key: string; share: number } | null {
  if (groups.length < 2) return null;
  const top = groups[0]!;
  const part = share(tokensOf(top.sum), tokensOf(total));
  return part > 0 ? { key: top.key, share: part } : null;
}

/** A name for an id from the report's labels: "" when the id is known but
 *  its owner is gone, undefined when the id is not in the list. */
export function labelOf(labels: readonly UsageLabel[], id: string): string | undefined {
  return labels.find((label) => label.id === id)?.name;
}

/** A window's length in the unit it reads best in: whole days when it is some. */
export function windowSpan(hours: number): { unit: "hours" | "days"; n: number } {
  return hours >= 24 && hours % 24 === 0 ? { unit: "days", n: hours / 24 } : { unit: "hours", n: hours };
}

/** The windows past the warning line, the fullest first. */
export function alertWindows(windows: readonly UsageWindow[]): UsageWindow[] {
  return windows.filter((w) => w.state === "warn" || w.state === "over").sort((a, b) => b.percent - a.percent);
}

// ── Writing the numbers (ui-details 44: the browser writes them by language) ──

/** Tokens, shortened the language's way: 34.5万, 345K. */
export function formatTokens(n: number, locale: string): string {
  return new Intl.NumberFormat(locale, { notation: "compact", maximumFractionDigits: 1 }).format(n);
}

/** A count, grouped the language's way: 1,284. */
export function formatCount(n: number, locale: string): string {
  return new Intl.NumberFormat(locale, { maximumFractionDigits: 0 }).format(n);
}

/**
 * A share, whole percents only, counted down so a window at 99.6% never reads
 * as full; anything above nothing but under one percent is "<1%".
 */
export function formatShare(ratio: number, locale: string): string {
  const percent = new Intl.NumberFormat(locale, { style: "percent", maximumFractionDigits: 0 });
  if (ratio > 0 && ratio < 0.01) return `<${percent.format(0.01)}`;
  return percent.format(Math.floor(ratio * 100 + 1e-9) / 100);
}

/** A window's percent as the server gives it (81.7 for 81.7%). */
export function formatPercentOf(percent: number, locale: string): string {
  return formatShare(percent / 100, locale);
}

/** An amount in the unit the prices were declared in: no currency sign, since
 *  the server knows none; small amounts keep enough digits to be seen. */
export function formatCost(n: number, locale: string): string {
  if (n > 0 && n < 1) return new Intl.NumberFormat(locale, { maximumSignificantDigits: 2 }).format(n);
  return new Intl.NumberFormat(locale, { maximumFractionDigits: 2 }).format(n);
}

/** A window's limit or use in its own metric: a count, tokens, or an amount. */
export function formatMetric(metric: UsageWindow["metric"], n: number, locale: string): string {
  if (metric === "tokens") return formatTokens(n, locale);
  if (metric === "cost") return formatCost(n, locale);
  return formatCount(n, locale);
}
