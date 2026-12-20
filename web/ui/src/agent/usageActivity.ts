// What each account did over a period, for an administrator (docs/work-report.md,
// phase five; web/usage_activity.go): the arithmetic of the usage page's
// section, numbers only.

import type { UsageActivityRow } from "@/api/usage";
import { PERIOD_DAYS, shiftDay, type UsagePeriod } from "./usageSummary";

/** The days a period of the usage page covers, ending on the server's today. */
export function activitySpan(serverToday: string, period: UsagePeriod): { from: string; to: string } {
  return { from: shiftDay(serverToday, -(PERIOD_DAYS[period] - 1)), to: serverToday };
}

/** The rows added up, for the table's last line. */
export function activityTotal(rows: readonly UsageActivityRow[]): UsageActivityRow {
  const total: UsageActivityRow = { account: "", conversations: 0, started: 0, agents: 0, task_runs: 0, task_failed: 0, web_versions: 0, web_failed: 0, calls: 0, tokens: 0, cost: 0, priced_calls: 0 };
  for (const r of rows) {
    total.conversations += r.conversations;
    total.started += r.started;
    total.agents += r.agents;
    total.task_runs += r.task_runs;
    total.task_failed += r.task_failed;
    total.web_versions += r.web_versions;
    total.web_failed += r.web_failed;
    total.calls += r.calls;
    total.tokens += r.tokens;
    total.cost += r.cost;
    total.priced_calls += r.priced_calls;
  }
  return total;
}

/** Whether an account did anything in the period: the ones that did not are shown after. */
export function activityActive(row: UsageActivityRow): boolean {
  return row.conversations + row.task_runs + row.web_versions + row.calls > 0;
}

/** The figures of a row as a CSV line takes them, in the table's order. */
export function activityFigures(row: UsageActivityRow): (string | number)[] {
  return [row.conversations, row.started, row.agents, row.task_runs, row.task_failed, row.web_versions, row.web_failed, row.calls, row.tokens,
    row.priced_calls ? row.cost.toFixed(2) : ""];
}

function csvCell(value: string | number): string {
  const text = String(value);
  // A cell a spreadsheet would read as a formula is quoted with a mark before it.
  const safe = /^[=+\-@\t\r]/.test(text) ? `'${text}` : text;
  return /[",\n\r]/.test(safe) || safe !== text ? `"${safe.replace(/"/g, '""')}"` : safe;
}

/**
 * The table as a CSV file: a byte order mark so a spreadsheet reads it as
 * UTF-8, the header in the reader's words, a line per account and the total.
 */
export function activityCsv(rows: readonly UsageActivityRow[], header: readonly string[], nameOf: (row: UsageActivityRow) => string, totalName: string): string {
  const lines = [header.map(csvCell).join(",")];
  for (const row of rows) lines.push([nameOf(row), ...activityFigures(row)].map(csvCell).join(","));
  lines.push([totalName, ...activityFigures(activityTotal(rows))].map(csvCell).join(","));
  return `\ufeff${lines.join("\r\n")}\r\n`;
}
