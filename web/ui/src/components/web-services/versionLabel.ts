// What a version of a standing service is called (webunit/label.go): the day it was stored and which
// of that day's versions it is. v26.11.30-rc.2 is the second stored on 30 November 2026: v, the year's
// last two digits, the month and the day, and after rc the count of the day. Days are Beijing time, as the
// server counts them. Each new version is called higher than every one before it: a later day, or the
// next count of the same day. Versions were called v1.0.0, v2.0.0 before; such a label, in an old
// conversation, is still read. A version dropped before versions had labels is called after its number:
// version 3 is v3.0.0, which is also what a number from then, in an old conversation, is shown as.

/** Why what was written will not do for a new version's label. */
export type LabelProblem = "" | "invalid" | "taken" | "notHigher";

/** A label as it may be written: v (or not), three numbers and the count of the day after -rc., v26.11.30-rc.2; without the count, one from before. */
const LABEL = /^[vV]?(\d{1,9})\.(\d{1,9})\.(\d{1,9})(?:-[rR][cC]\.?(\d{1,9}))?$/;

/** The day (year, month, day; or the three numbers of a label from before) and the count of the day, 0 for none. */
type Parts = [number, number, number, number];

function parse(text: string): Parts | null {
  const found = LABEL.exec(text.trim());
  if (!found) return null;
  const rc = found[4] === undefined ? 0 : Number(found[4]);
  if (found[4] !== undefined && rc === 0) return null;
  return [Number(found[1]), Number(found[2]), Number(found[3]), rc];
}

const write = (p: Parts): string => `v${p[0]}.${p[1]}.${p[2]}${p[3] ? `-rc.${p[3]}` : ""}`;

/** A version as people read it: what the server says it is called, else what one numbered so is called. "" for none. */
export function versionName(label?: string | null, n?: number | null): string {
  if (typeof label === "string" && label) return label;
  return typeof n === "number" && Number.isInteger(n) && n > 0 ? `v${n}.0.0` : "";
}

/**
 * A version as a tool's arguments or result name it: a label since versions have them, a number in a
 * conversation from before. "" for anything else.
 */
export function versionOf(value: unknown): string {
  if (typeof value === "string") return normalLabel(value);
  return typeof value === "number" ? versionName(undefined, value) : "";
}

/** A label as it is stored, written as people may write it (the v left out, leading zeros, spaces around); "" for what is not one. */
export function normalLabel(text: string): string {
  const parts = parse(text);
  return parts ? write(parts) : "";
}

/** Whether a label is called after a day there is, with a count of the day: what a new version may be called. */
export function datedLabel(text: string): boolean {
  const p = parse(text);
  if (!p || p[3] < 1 || p[0] > 99 || p[1] < 1 || p[1] > 12 || p[2] < 1) return false;
  const day = new Date(Date.UTC(2000 + p[0], p[1] - 1, p[2]));
  return day.getUTCMonth() === p[1] - 1 && day.getUTCDate() === p[2];
}

/** Below zero when a is lower than b, above when higher: by the day, then the count of the day. Labels that are not are equal. */
export function compareLabels(a: string, b: string): number {
  const x = parse(a) ?? [0, 0, 0, 0], y = parse(b) ?? [0, 0, 0, 0];
  for (let i = 0; i < 3; i++) if (x[i] !== y[i]) return x[i] - y[i];
  if (x[3] === y[3]) return 0;
  // One from before, without a count, is above the counts of its day, as a release is above its candidates.
  if (x[3] === 0) return 1;
  if (y[3] === 0) return -1;
  return x[3] - y[3];
}

/** The zone whose days versions are called after, as the server counts them unless it is told otherwise. */
const ZONE = "Asia/Shanghai";

/** What the nth version stored on the day of `at` is called. */
export function dayLabel(at: Date = new Date(), nth = 1): string {
  const parts = Object.fromEntries(new Intl.DateTimeFormat("en-US", { timeZone: ZONE, year: "numeric", month: "numeric", day: "numeric" })
    .formatToParts(at).map(part => [part.type, part.value]));
  return `v${Number(parts.year) % 100}.${Number(parts.month)}.${Number(parts.day)}-rc.${nth}`;
}

/**
 * What a version stored at `at` is called unless it is called otherwise, after the highest there is (none
 * for a new service): the first of the day, or the next one of the day of the highest where that is today
 * or later. The server says the last word; this is what the page shows till it has.
 */
export function nextLabel(highest?: string, at: Date = new Date()): string {
  const today = dayLabel(at, 1);
  const top = parse(highest ?? "");
  if (!top || compareLabels(write(top), today) < 0) return today;
  return write(top[3] ? [top[0], top[1], top[2], top[3] + 1] : [top[0], top[1], top[2] + 1, 1]);
}

/**
 * Why what was written will not do for the next version of a service whose highest version is called
 * `latest` (none for a new one), "" when it will; `taken` are labels it has already. The server says the
 * last word: what the page knows of a service may be a moment old.
 */
export function labelProblem(text: string, latest?: string, taken: readonly string[] = []): LabelProblem {
  const label = normalLabel(text);
  if (!label || !datedLabel(label)) return "invalid";
  if (taken.includes(label) || label === latest) return "taken";
  if (latest && compareLabels(label, latest) < 0) return "notHigher";
  return "";
}

/**
 * What to send for a new version's label: nothing where it is still what the page proposed, so that the
 * server calls it after the day it is stored on (the page may have been open since yesterday, or another
 * version stored since); else what was written.
 */
export function labelToSend(text: string, proposed: string): string {
  const label = normalLabel(text);
  return label === normalLabel(proposed) ? "" : label;
}
