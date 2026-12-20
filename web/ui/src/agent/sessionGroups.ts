import type { SessionInfo } from "@/api/types";
import { formatClock, formatDay, formatMoment, formatRelativeShort } from "./timeText";

// The sidebar's session list (board 07): grouped by when a session was last
// active, not by the directory it lives in — Studio workspaces are named after
// the Agent's internal id, so a directory label read "ag_21922ca…".
// Vue-free and unit tested.

export type SessionGroupKey = "pinned" | "today" | "yesterday" | "week" | "earlier" | "waiting" | "archived";

/** What the sidebar lists (parity 10): every conversation not put away,
 * grouped by time; the ones waiting for the person; the archive. */
export type SidebarView = "all" | "waiting" | "archived";

export interface SessionGroup {
  key: SessionGroupKey;
  sessions: SessionInfo[];
}

/** The one thing a row says on its right, highest first: a decision that is
 * holding a run up, then a run in progress, then a run that stopped at a step
 * nobody confirmed, then when a conversation stopped by a provider's usage
 * limit goes on by itself, then lines nobody has read (a room's count), then
 * a result that arrived while you were elsewhere, then just the time. */
export type RowStatus = "waiting" | "running" | "stopped" | "resuming" | "unread" | "fresh" | "time";

export interface RowSignals {
  waiting: boolean;
  running: boolean;
  stopped: boolean;
  /** The conversation has a time to go on by itself (resume_at). Optional:
   *  a caller that knows of no plans leaves it out. */
  resuming?: boolean;
  unread: boolean;
  fresh: boolean;
}

export function rowStatus(signals: RowSignals): RowStatus {
  if (signals.waiting) return "waiting";
  if (signals.running) return "running";
  if (signals.stopped) return "stopped";
  if (signals.resuming) return "resuming";
  if (signals.unread) return "unread";
  if (signals.fresh) return "fresh";
  return "time";
}

/** The rows' plans to go on by themselves, by id (resume_at, Unix ms). */
export function resumePlans(rows: readonly SessionInfo[]): Record<string, number> {
  const out: Record<string, number> = {};
  for (const s of rows) if (typeof s.resume_at === "number" && s.resume_at > 0) out[s.id] = s.resume_at;
  return out;
}

/** The limit each of those plans waits on, by id (resume_kind). */
export function resumeKinds(rows: readonly SessionInfo[]): Record<string, string> {
  const out: Record<string, string> = {};
  for (const s of rows) if (typeof s.resume_at === "number" && s.resume_at > 0 && s.resume_kind) out[s.id] = s.resume_kind;
  return out;
}

/**
 * When a conversation goes on by itself, as its card writes it in
 * "额度用完，15:45 自动继续" (RunNotice.vue): the clock on the same day, the
 * whole moment on any other. The row's tip and its reader say the card's
 * sentence with it, so the three places agree (the 11-16 recheck, N6).
 */
export function resumeCardTime(at: number, now: number, locale: string): string {
  return new Date(at).toDateString() === new Date(now).toDateString() ? formatClock(at, locale) : formatMoment(at, locale);
}

/**
 * When a conversation goes on by itself, in a row's narrow column: the clock
 * alone today (15:45), the day before it on any other day (11 月 17 日 15:45) —
 * the dates the rest of the sidebar writes. The whole moment goes in the tip.
 */
export function resumeWhen(at: number, now: number, locale: string): string {
  const clock = formatClock(at, locale);
  return calendarDaysAgo(at, now) === 0 ? clock : `${formatDay(at, now, locale)} ${clock}`;
}

const DAY = 86_400_000;

/** Calendar days between two moments in local time: 0 the same day, 1 the
 * day before. Rounded, so a daylight-saving change does not shift a day. */
export function calendarDaysAgo(ts: number, now: number): number {
  const midnight = (t: number) => { const d = new Date(t); return new Date(d.getFullYear(), d.getMonth(), d.getDate()).getTime(); };
  return Math.round((midnight(now) - midnight(ts)) / DAY);
}

/** When a row was last active: the last change, else its creation. */
export function lastActive(s: SessionInfo): number {
  return s.updated ?? s.created ?? 0;
}

const ORDER: SessionGroupKey[] = ["pinned", "today", "yesterday", "week", "earlier"];

/**
 * What a row says on its right when nothing more pressing is to be said: how
 * long ago, and under 昨天 the time of day (walkthrough 32) — the heading
 * already says yesterday, and three rows all saying it again could not be
 * told apart.
 */
export function rowTimeText(ts: number, group: SessionGroupKey, now: number, locale: string): string {
  return group === "yesterday" ? formatClock(ts, locale) : formatRelativeShort(ts, now, locale);
}

/**
 * Pinned sessions first, then 今天 / 昨天 / 过去 7 天 / 更早; empty groups are
 * left out, and so are the sessions put away in the archive. Inside a group a
 * session waiting for you comes first, then the most recently active.
 */
export function groupSessionsByTime(list: readonly SessionInfo[], now: number, isWaiting: (id: string) => boolean = () => false): SessionGroup[] {
  const by = new Map<SessionGroupKey, SessionInfo[]>();
  for (const s of list) {
    if (s.archived) continue;
    let key: SessionGroupKey;
    if (s.pinned) key = "pinned";
    else {
      const at = lastActive(s);
      const days = at > 0 ? calendarDaysAgo(at, now) : Infinity;
      key = days <= 0 ? "today" : days === 1 ? "yesterday" : days < 7 ? "week" : "earlier";
    }
    const arr = by.get(key) ?? [];
    arr.push(s);
    by.set(key, arr);
  }
  return ORDER.filter(key => by.has(key)).map(key => ({
    key,
    sessions: [...by.get(key)!].sort((a, b) => Number(isWaiting(b.id)) - Number(isWaiting(a.id)) || lastActive(b) - lastActive(a)),
  }));
}

const newestFirst = (a: SessionInfo, b: SessionInfo) => lastActive(b) - lastActive(a);

/**
 * The conversations waiting for the person, newest first: a decision holding
 * a run up, or a run stopped at a step nobody confirmed. Archived ones too —
 * one put away that comes to need a decision still needs it.
 */
export function waitingSessions(list: readonly SessionInfo[], needsYou: (s: SessionInfo) => boolean): SessionInfo[] {
  return list.filter(needsYou).sort(newestFirst);
}

/** The conversations put away in the archive, newest first. */
export function archivedSessions(list: readonly SessionInfo[]): SessionInfo[] {
  return list.filter((s) => s.archived).sort(newestFirst);
}

/**
 * What the sidebar lists in a view, as groups: the time groups for the whole
 * list, and one group, possibly empty, for each of the others.
 */
export function viewGroups(view: SidebarView, list: readonly SessionInfo[], now: number, isWaiting: (id: string) => boolean, needsYou: (s: SessionInfo) => boolean): SessionGroup[] {
  if (view === "waiting") return [{ key: "waiting", sessions: waitingSessions(list, needsYou) }];
  if (view === "archived") return [{ key: "archived", sessions: archivedSessions(list) }];
  return groupSessionsByTime(list, now, isWaiting);
}

/**
 * The ids that just finished a run somewhere you were not looking: busy
 * before, not busy now, and not the session on screen. The sidebar marks them
 * until they are opened.
 */
export function finishedElsewhere(before: Readonly<Record<string, boolean>>, after: Readonly<Record<string, boolean>>, onScreen: string | null): string[] {
  return Object.keys(before).filter(id => before[id] && !after[id] && id !== onScreen);
}
