// What is worth a system notification besides this page's own runs
// (ui-details 42): someone naming the user in a group conversation, and a
// background task's run ending. Neither comes over the conversation's stream.
//
// A mention is read off the account's room activity — the same answer the
// sidebar's badges are drawn from (GET /api/sessions/activity). While the page
// is visible it asks for that itself every few seconds and hands each answer
// here; hidden, it stops asking, so this asks instead, every fifteen seconds.
// When a group has a new line that names the user, the line itself is fetched
// for the notification's words.
//
// A background task's runs are asked for (GET /api/tasks) every fifteen
// seconds while the page is not being looked at, and only when the user has
// turned that kind on: it is off until they do.
//
// What was already there when watching began is not news. Each notice is
// named by what it is about, so the one notifier tells it once.
import type { BackgroundTaskRun } from "@/api/taskCenterApi";
import type { RoomLogEntry } from "@/api/types";
import { answerGist, mentionNotice, taskRunNotice, type Notice } from "./notifications";
import { failureReason } from "./taskRows";

/** How often a page that is not being looked at asks. */
export const NEWS_POLL_MS = 15_000;

interface Clock {
  later(run: () => void, ms: number): unknown;
  cancel(handle: unknown): void;
}

export type RoomUnread = Record<string, { unread: number; mentioned?: boolean }>;

export interface MentionWatchDeps extends Clock {
  /** The account's unread state in each of its group conversations. */
  rooms(signal: AbortSignal): Promise<RoomUnread>;
  /** The newest lines of one group conversation, oldest first. */
  lines(sessionId: string, signal: AbortSignal): Promise<readonly RoomLogEntry[]>;
  /** The account's own name: a line names it, and its own lines are not news. */
  me(): string;
  /** The group's name. */
  title(sessionId: string): string;
  push(notice: Notice | null): void;
  /** Notifications on, for mentions, on an instance that has group conversations. */
  wanted(): boolean;
  /** Whether the user is looking at the page: then the sidebar tells them. */
  inFront(): boolean;
}

/**
 * The newest line that names `me`, said by someone else and not taken back,
 * among the `fresh` newest lines by others — the ones that are new since the
 * last look. A mention further back was there before: it is not what the
 * unread count just went up for.
 */
export function newestMention(lines: readonly RoomLogEntry[], me: string, fresh = Infinity): RoomLogEntry | undefined {
  const others = lines.filter((line) => !line.recalled && line.author?.name !== me).sort((a, b) => a.seq - b.seq);
  const recent = fresh >= others.length ? others : others.slice(others.length - Math.max(0, fresh));
  for (let i = recent.length - 1; i >= 0; i -= 1) {
    const line = recent[i]!;
    if (line.kind === "chat" && line.mentions?.includes(me)) return line;
  }
  return undefined;
}

export function createMentionWatch(deps: MentionWatchDeps) {
  /** The unread count last seen in each group that had any. */
  const seen = new Map<string, number>();
  let primed = false;
  let away = false;
  let timer: unknown;
  let asking: AbortController | null = null;

  /** A fresh answer about the groups, from whoever asked for it. */
  async function observe(rooms: RoomUnread | null | undefined, signal?: AbortSignal): Promise<void> {
    if (!rooms) return;
    /** Groups that name the user and have more unread than last time, with how many more. */
    const fresh: [sid: string, more: number][] = [];
    for (const sid of [...seen.keys()]) if (!rooms[sid]) seen.delete(sid); // read, or left
    for (const [sid, state] of Object.entries(rooms)) {
      const before = seen.get(sid) ?? 0;
      seen.set(sid, state.unread);
      if (primed && state.mentioned && state.unread > before) fresh.push([sid, state.unread - before]);
    }
    primed = true;
    if (!fresh.length || deps.inFront() || !deps.wanted()) return;
    const me = deps.me();
    if (!me) return;
    const own = signal ?? new AbortController().signal;
    // A group is one log under several conversations — each member's own — and
    // the answer lists every one of them. The line is told once, through the
    // conversation this page knows by name when it knows one.
    const told = new Map<string, { sid: string; title: string; line: RoomLogEntry }>();
    for (const [sid, more] of fresh) {
      let lines: readonly RoomLogEntry[];
      try { lines = await deps.lines(sid, own); } catch { continue; } // told on a later look, if more arrives
      const line = newestMention(lines, me, more);
      if (!line) continue;
      const title = deps.title(sid), had = told.get(line.id);
      if (!had || (!had.title && title)) told.set(line.id, { sid, title, line });
    }
    for (const { sid, title, line } of told.values()) {
      deps.push(mentionNotice({ sessionId: sid, room: title, from: line.author?.name, text: line.text, line: line.id }, false));
    }
  }

  function schedule() {
    if (timer === undefined && away && deps.wanted()) timer = deps.later(tick, NEWS_POLL_MS);
  }

  async function tick() {
    timer = undefined;
    if (!away || !deps.wanted()) return;
    const controller = new AbortController();
    asking = controller;
    try {
      const rooms = await deps.rooms(controller.signal);
      if (asking === controller && away) await observe(rooms, controller.signal);
    } catch { /* a failed look is tried again on the next beat */ }
    if (asking === controller) asking = null;
    schedule();
  }

  /** The tab went out of sight: the page's own asking has stopped. */
  function leave() {
    if (away) return;
    away = true;
    schedule();
  }

  /** In sight again: the page asks for itself, and hands its answers to observe(). */
  function back() {
    away = false;
    if (timer !== undefined) deps.cancel(timer);
    timer = undefined;
    asking?.abort();
    asking = null;
  }

  return { observe, leave, back, dispose: back };
}

export interface TaskWatchDeps extends Clock {
  /** The Agent's background runs, as the task panel lists them. */
  runs(signal: AbortSignal): Promise<readonly BackgroundTaskRun[]>;
  agentName(): string;
  push(notice: Notice | null): void;
  /** Notifications on, for background tasks. */
  wanted(): boolean;
}

/** How a run ended, for a notice; null while it is going, waits on the user, or was stopped by them. */
export function taskRunEnd(run: BackgroundTaskRun): "done" | "failed" | null {
  if (run.waiting_human) return null;
  if (run.status === "completed") return "done";
  if (run.status === "failed" || run.status === "interrupted") return "failed";
  return null;
}

export function createTaskWatch(deps: TaskWatchDeps) {
  /** Runs that were over when watching began, or have been told since. */
  const over = new Set<string>();
  let primed = false;
  let away = false;
  let timer: unknown;
  let asking: AbortController | null = null;

  function take(runs: readonly BackgroundTaskRun[], tell: boolean) {
    const agentName = deps.agentName();
    for (const run of runs) {
      const end = taskRunEnd(run);
      if (!end && run.status !== "cancelled") continue; // still going
      if (over.has(run.id)) continue;
      over.add(run.id);
      if (!tell || !end) continue;
      deps.push(taskRunNotice({
        sessionId: run.session_id ?? "",
        agentName,
        task: run.title,
        runId: run.id,
        outcome: end,
        detail: end === "done" ? answerGist(run.summary) : failureReason(run.error || run.summary, 120),
      }, false));
    }
  }

  function schedule(ms = NEWS_POLL_MS) {
    if (timer === undefined && away && deps.wanted()) timer = deps.later(tick, ms);
  }

  async function tick() {
    timer = undefined;
    if (!away || !deps.wanted()) return;
    const controller = new AbortController();
    asking = controller;
    try {
      const runs = await deps.runs(controller.signal);
      if (asking === controller && away) { take(runs, primed); primed = true; }
    } catch { /* a failed look is tried again on the next beat */ }
    if (asking === controller) asking = null;
    schedule();
  }

  /**
   * The user stopped looking at the page. The first look is at once: it is the
   * list of what is already over, which is not news; what ends after it is.
   */
  function leave() {
    if (away) return;
    away = true;
    primed = false;
    schedule(0);
  }

  /** Looking again: the page shows its tasks itself. */
  function back() {
    away = false;
    if (timer !== undefined) deps.cancel(timer);
    timer = undefined;
    asking?.abort();
    asking = null;
  }

  return { leave, back, dispose: back };
}
