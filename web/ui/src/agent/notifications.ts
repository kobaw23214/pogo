// System notifications (ui-details 42). The further the user is from what
// happened, the louder it gets:
//
//   looking at the conversation     only what the conversation itself shows
//   elsewhere in the app            the sidebar's marks and the tab's title
//   the tab is not in front         a system notification — if they turned it on
//
// So a notification is only ever sent while the page is hidden or not focused.
// It says whose it is and what happened — "代码讲解 · 已完成" — then one
// concrete sentence; clicking it brings the conversation back. The same thing
// is told once; what arrives within ten seconds of a notification goes out as
// one more, merged ("3 个会话有新进展"). A run that finished is only worth a
// notification when it took more than thirty seconds: anything shorter, the
// user was still waiting for it.
//
// The choice lives in this browser: a master switch and four kinds. The
// permission is asked for at the moment it is wanted — the user's own click on
// the switch, or the one offer made after the first long run they missed —
// never when a page opens.
//
// Two watchers feed the one notifier: useRunNotices follows the conversation
// on screen through its live stream, and awayWatch asks the server about the
// runs that were going once the hidden tab has let go of its streams. They
// name the same event the same way, so it is told once.
import { ref } from "vue";
import type { Composer } from "vue-i18n";
import { gt, i18n } from "@/i18n";
import type { Message } from "@/api/types";
import { appWorker } from "./appInstall";

/** A counted phrase: "1 minute", "2 minutes" — the form follows the number. */
function counted(key: string, params: Record<string, unknown>, n: number): string {
  return (i18n.global as unknown as Composer).t(key, params, { plural: n });
}

export type NotifyKind = "waiting" | "finished" | "mention" | "task";
export type NotifyPermission = "unsupported" | "default" | "granted" | "denied";

export interface NotifyPrefs {
  on: boolean;
  kinds: Record<NotifyKind, boolean>;
}

/** A run that ended is told only past this. */
export const FINISHED_AFTER_MS = 30_000;
/** Notifications arriving this close together go out as one. */
export const MERGE_WINDOW_MS = 10_000;

const PREFS_KEY = "pogo:notify";
const OFFERED_KEY = "pogo:notify-offered";
/** The assistant's old switch: a "1" there was the user turning notifications on. */
const LEGACY_KEY = "pogo:assistant-notify";

export const DEFAULT_PREFS: NotifyPrefs = { on: false, kinds: { waiting: true, finished: true, mention: true, task: false } };

/** Where the choice is kept; a test hands in its own. */
export interface NotifyStore {
  getItem(key: string): string | null;
  setItem(key: string, value: string): void;
}
function storage(): NotifyStore | undefined {
  try { return typeof localStorage === "undefined" ? undefined : localStorage; } catch { return undefined; }
}

export function readPrefs(store: NotifyStore | undefined = storage()): NotifyPrefs {
  let raw: string | null = null, legacy: string | null = null;
  try { raw = store?.getItem(PREFS_KEY) ?? null; legacy = store?.getItem(LEGACY_KEY) ?? null; } catch { /* private mode */ }
  if (raw) {
    try {
      const parsed = JSON.parse(raw) as Partial<NotifyPrefs>;
      const kinds = { ...DEFAULT_PREFS.kinds };
      for (const kind of Object.keys(kinds) as NotifyKind[]) if (typeof parsed.kinds?.[kind] === "boolean") kinds[kind] = parsed.kinds[kind]!;
      return { on: parsed.on === true, kinds };
    } catch { /* a broken value is the default */ }
  }
  return { on: legacy === "1", kinds: { ...DEFAULT_PREFS.kinds } };
}

function writePrefs(prefs: NotifyPrefs, store: NotifyStore | undefined = storage()) {
  try { store?.setItem(PREFS_KEY, JSON.stringify(prefs)); } catch { /* this page only */ }
}

function permissionNow(): NotifyPermission {
  if (typeof window === "undefined" || typeof window.Notification !== "function") return "unsupported";
  return Notification.permission as NotifyPermission;
}

/** The live state, for the settings and for whoever sends. */
export const notifyPrefs = ref<NotifyPrefs>(readPrefs());
export const notifyPermission = ref<NotifyPermission>(permissionNow());

/** Re-reads the permission: it can change in the browser's settings while the page is open. */
export function syncNotifyPermission(): NotifyPermission {
  notifyPermission.value = permissionNow();
  return notifyPermission.value;
}

/** Whether a notification of this kind would be sent now. */
export function notifyAllowed(kind: NotifyKind, prefs: NotifyPrefs = notifyPrefs.value, permission: NotifyPermission = notifyPermission.value): boolean {
  return permission === "granted" && prefs.on && prefs.kinds[kind];
}

export function setNotifyKind(kind: NotifyKind, on: boolean) {
  notifyPrefs.value = { ...notifyPrefs.value, kinds: { ...notifyPrefs.value.kinds, [kind]: on } };
  writePrefs(notifyPrefs.value);
}

/**
 * The master switch. Turning it on asks for the permission when the browser
 * has not been asked yet, so call it from the user's own click. It stays off
 * when the browser says no.
 */
export async function setNotifications(on: boolean): Promise<NotifyPermission> {
  if (!on) {
    notifyPrefs.value = { ...notifyPrefs.value, on: false };
    writePrefs(notifyPrefs.value);
    return syncNotifyPermission();
  }
  let permission = syncNotifyPermission();
  if (permission === "default") {
    try { permission = (await Notification.requestPermission()) as NotifyPermission; } catch { permission = permissionNow(); }
    notifyPermission.value = permission;
  }
  notifyPrefs.value = { ...notifyPrefs.value, on: permission === "granted" };
  writePrefs(notifyPrefs.value);
  markOffered();
  return permission;
}

// ── the question when the first task is made ─────────────────────────────────

/**
 * Asked once, at the moment the user's first background task is saved (the
 * first-use list's #25): should a background run that finishes send a system
 * notification? It is off until they say yes (board 42), and someone making
 * their first task does not know there is such a switch. "打开" ticks the kind
 * and, when notifications are off, asks the browser then and there — it is
 * their click; closing the line is a no. Either way it is not asked again on
 * this machine.
 */
const TASK_OFFER_KEY = "pogo:notify:task-offer";
type TaskOfferState = "pending" | "done" | null;
function readTaskOffer(store: NotifyStore | undefined = storage()): TaskOfferState {
  try {
    const value = store?.getItem(TASK_OFFER_KEY) ?? null;
    return value === "pending" || value === "done" ? value : null;
  } catch { return "done"; }
}
function writeTaskOffer(value: "pending" | "done", store: NotifyStore | undefined = storage()) {
  try { store?.setItem(TASK_OFFER_KEY, value); } catch { /* this page only */ }
}

/** The question is waiting for an answer. */
export const taskNotifyOffer = ref(readTaskOffer() === "pending");

/** Whether the line shows: asked and not answered, not on already, and the browser could still say yes. */
export function taskOfferShown(waiting: boolean = taskNotifyOffer.value, prefs: NotifyPrefs = notifyPrefs.value, permission: NotifyPermission = notifyPermission.value): boolean {
  return waiting && permission !== "denied" && permission !== "unsupported" && !notifyAllowed("task", prefs, permission);
}

/** A task was saved. The first one raises the question, unless it was settled before or there is nothing to ask. */
export function noteTaskCreated(first: boolean, store: NotifyStore | undefined = storage()) {
  if (!first || readTaskOffer(store) !== null) return;
  if (notifyAllowed("task")) { writeTaskOffer("done", store); return; }
  writeTaskOffer("pending", store);
  taskNotifyOffer.value = true;
}

/** The user's answer: "打开" (yes) or closing the line (no). */
export function answerTaskNotifyOffer(on: boolean, store: NotifyStore | undefined = storage()) {
  taskNotifyOffer.value = false;
  writeTaskOffer("done", store);
  if (!on) return;
  setNotifyKind("task", true);
  if (!notifyPrefs.value.on || notifyPermission.value !== "granted") void setNotifications(true);
}

// ── the one offer ────────────────────────────────────────────────────────────

/**
 * The question waiting under the answer, once: after the first run that took
 * more than thirty seconds and ended while the user was elsewhere, asked when
 * they are back (NotifyOffer.vue shows it under that conversation).
 */
export const notifyOffer = ref<{ sessionId: string; tookMs: number } | null>(null);

/** The user's answer. "开启通知" asks the browser then and there — it is their click. */
export function answerNotifyOffer(on: boolean) {
  notifyOffer.value = null;
  markOffered();
  if (on) void setNotifications(true);
}

export function wasOffered(store: NotifyStore | undefined = storage()): boolean {
  try { return store?.getItem(OFFERED_KEY) === "1"; } catch { return true; }
}
export function markOffered(store: NotifyStore | undefined = storage()) {
  try { store?.setItem(OFFERED_KEY, "1"); } catch { /* asked again next visit, at worst */ }
}

/**
 * Whether to ask, once, after this run: it took long, it ended while the user
 * was away, and nothing has been decided about notifications yet.
 */
export function shouldOffer(run: { tookMs: number; endedHidden: boolean }, prefs: NotifyPrefs = notifyPrefs.value, permission: NotifyPermission = notifyPermission.value, offered = wasOffered()): boolean {
  if (offered || prefs.on) return false;
  if (permission === "unsupported" || permission === "denied") return false;
  return run.endedHidden && run.tookMs > FINISHED_AFTER_MS;
}

// ── what a run's end says ────────────────────────────────────────────────────

/** Stopped by a person: never news. */
const STOPPED = new Set(["aborted", "cancelled"]);
/** Ended to wait on a person: told as what it waits for, not as an end. */
const WAITING = new Set(["waiting_human", "waiting_confirmation"]);

/**
 * How a run ended, from its end reason and error. Anything but a plain
 * completion — a limit, a broken connection, a reply that never came — left
 * the work unfinished, so it is told as stopped.
 */
export function outcomeOf(endReason: string | undefined, error: string | null | undefined): RunEnd["outcome"] | "waiting" {
  if (endReason && STOPPED.has(endReason)) return "stopped";
  if (endReason && WAITING.has(endReason)) return "waiting";
  if (error || (endReason && endReason !== "completed")) return "failed";
  return "done";
}

/** How long something took, the way a sentence says it: 45 秒, 2 分钟, 1 小时 20 分钟. */
export function tookWords(ms: number): string {
  const seconds = Math.max(1, Math.round(ms / 1000));
  if (seconds < 60) return counted("notify.tookSeconds", { n: seconds }, seconds);
  const minutes = Math.round(seconds / 60);
  if (minutes < 60) return counted("notify.tookMinutes", { n: minutes }, minutes);
  const h = Math.floor(minutes / 60), m = minutes % 60;
  return m ? gt("notify.tookHoursMinutes", { h, m }) : counted("notify.tookHours", { n: h }, h);
}

/**
 * The sentence of an answer worth putting in a notification: its first line
 * that says something, without the Markdown around it. A heading is only
 * used when nothing else is there.
 */
export function answerGist(text: string | null | undefined): string {
  if (!text) return "";
  const lines: string[] = [];
  let fenced = false, heading = "";
  for (const raw of text.split("\n")) {
    if (/^\s*(```|~~~)/.test(raw)) { fenced = !fenced; continue; }
    if (fenced) continue;
    const isHeading = /^\s*#{1,6}\s/.test(raw);
    const line = raw
      .replace(/^\s*(#{1,6}|>|[-*+]|\d+[.)])\s+/, "")
      .replace(/(\*\*|__|`)/g, "")
      .replace(/\[([^\]]+)\]\([^)]*\)/g, "$1")
      .trim();
    if (!line || /^[-*_|: ]+$/.test(line)) continue;
    if (isHeading) { heading ||= line; continue; }
    lines.push(line);
    break;
  }
  return lines[0] ?? heading;
}

/**
 * The text of the last run's answer: the newest assistant text after the last
 * prompt. A run that ended without a word has none, rather than an older one's.
 */
export function lastAnswerText(messages: readonly Message[]): string {
  for (let i = messages.length - 1; i >= 0; i--) {
    const message = messages[i]!;
    const text = message.content.map((block) => (block.type === "text" ? block.text : "")).join("\n").trim();
    if (text) return message.role === "assistant" ? text : "";
  }
  return "";
}

/** What an approval asks, from the tool and what it acts on. */
export function approvalText(tool: string, subject?: string): string {
  if (subject) {
    if (/bash|shell|command|exec/i.test(tool)) return gt("notify.approvalRun", { subject });
    if (/write|edit|patch|delete|move|rename|mkdir/i.test(tool)) return gt("notify.approvalEdit", { subject });
    if (/fetch|browser|web|open|navigate/i.test(tool)) return gt("notify.approvalOpen", { subject });
  }
  return gt("notify.approvalGeneric");
}

export interface RunEnd {
  sessionId: string;
  agentName: string;
  /** The conversation's title, for the body when there is nothing better. */
  title: string;
  /** When the run started, if the page saw it start; a run already going when
   * the page first saw it has no known length, and is told whatever it took. */
  startedAt?: number;
  endedAt: number;
  /** How the run ended: done, failed (an error stopped it), stopped by the user. */
  outcome: "done" | "failed" | "stopped";
  /** One concrete sentence: the answer's first line, or why it stopped. */
  detail?: string;
  /** The run's id, when known: both watchers name its end by it. */
  runId?: string;
}

export interface Notice {
  /** Told once: a second notice with the same key is dropped. */
  key: string;
  kind: NotifyKind;
  /** What happened, in two or three words: 已完成, 出错停下了, 等你确认. */
  what: string;
  /** How several of this kind are counted in a merged notice, when "N 个…"
   * does not read: a message key taking {n} ("3 条 @ 你的消息"). */
  tally?: string;
  /** What it is counted as in a merged notice, where that is shorter than what: "停了". */
  count?: string;
  /** Notices of one family merge under its title, a message key taking {n}
   * ("3 个 Web 服务有新情况"), and open its list (service "list"). */
  family?: string;
  title: string;
  body: string;
  sessionId: string;
  /** Where it opens, without a conversation: a Web service of the page's Agent, by its ID; "list" for all of them. */
  service?: string;
}

/** Two lines at most. */
export function clip(text: string, max = 90): string {
  const flat = text.replace(/\s+/g, " ").trim();
  return flat.length > max ? `${flat.slice(0, max - 1)}…` : flat;
}

/** The notice for a run that ended, or null when there is nothing to tell. */
export function runEndNotice(run: RunEnd, pageInFront: boolean): Notice | null {
  if (pageInFront || run.outcome === "stopped") return null;
  const took = run.startedAt === undefined ? undefined : run.endedAt - run.startedAt;
  if (run.outcome === "done" && took !== undefined && took <= FINISHED_AFTER_MS) return null;
  const what = gt(run.outcome === "done" ? "notify.finished" : "notify.failed");
  const detail = run.detail?.trim();
  const title = run.title.trim();
  let body: string;
  if (detail) body = title ? gt("notify.withTitle", { title, detail }) : detail;
  else if (run.outcome === "failed") body = title ? gt("notify.failedBody", { title }) : gt("notify.unfinished");
  else if (took === undefined) body = title || what;
  else body = title ? gt("notify.finishedBody", { title, time: tookWords(took) }) : gt("notify.tookOnly", { time: tookWords(took) });
  return {
    key: `run:${run.sessionId}:${run.runId || run.endedAt}`,
    kind: "finished",
    what,
    title: gt("notify.title", { agent: run.agentName, what }),
    body: clip(body),
    sessionId: run.sessionId,
  };
}

/** What an approval acts on, from the call's arguments: the command, the path, the address. */
export function gateSubject(args: unknown): string | undefined {
  if (!args || typeof args !== "object") return undefined;
  for (const key of ["command", "path", "file_path", "url", "query"]) {
    const value = (args as Record<string, unknown>)[key];
    if (typeof value === "string" && value.trim()) return clip(value, 160);
  }
  return undefined;
}

/** The notice for a confirmation or a question waiting on the user. */
export function waitingNotice(wait: { sessionId: string; agentName: string; id: string; kind: "approval" | "question"; detail?: string; title: string }, pageInFront: boolean): Notice | null {
  if (pageInFront) return null;
  const what = gt(wait.kind === "approval" ? "notify.approval" : "notify.question");
  return {
    key: `wait:${wait.sessionId}:${wait.id}`,
    kind: "waiting",
    what,
    title: gt("notify.title", { agent: wait.agentName, what }),
    body: clip(wait.detail?.trim() || wait.title),
    sessionId: wait.sessionId,
  };
}

/**
 * Someone named the user in a group conversation (board 42's fourth row). The
 * title is the group and what happened; the body is who said it and what.
 */
export function mentionNotice(mention: { sessionId: string; room: string; from?: string; text?: string; /** The line's own id: the same under every conversation of the group. */ line: string }, pageInFront: boolean): Notice | null {
  if (pageInFront) return null;
  const what = gt("notify.mention");
  const said = (mention.text ?? "").trim(), from = (mention.from ?? "").trim();
  return {
    key: `mention:${mention.line}`,
    kind: "mention",
    what,
    tally: "notify.mentionCount",
    title: gt("notify.title", { agent: mention.room.trim() || gt("notify.groupChat"), what }),
    body: clip(from && said ? gt("notify.withTitle", { title: from, detail: said }) : said || from || what),
    sessionId: mention.sessionId,
  };
}

/**
 * A background task's run ended (board 42's last row; off until the user
 * turns it on). Done or not gone through — a run the user stopped is not news.
 */
export function taskRunNotice(run: { sessionId: string; agentName: string; task: string; runId: string; outcome: "done" | "failed"; detail?: string }, pageInFront: boolean): Notice | null {
  if (pageInFront) return null;
  const what = gt(run.outcome === "done" ? "notify.taskDone" : "notify.taskFailed");
  const task = run.task.trim(), detail = run.detail?.trim();
  return {
    key: `task:${run.runId}`,
    kind: "task",
    what,
    title: gt("notify.title", { agent: run.agentName, what }),
    body: clip(task && detail ? gt("notify.withTitle", { title: task, detail }) : task || detail || what),
    sessionId: run.sessionId,
  };
}

/**
 * Several notices as one: "3 个会话有新进展 / 2 个已完成，1 个等你确认。" Of one family, under its
 * title: "3 个 Web 服务有新情况 / 2 个停了，1 个退回了上一版。", opening its list.
 */
export function mergedNotice(notices: readonly Notice[]): { title: string; body: string; sessionId: string; service?: string } {
  const sessions = new Set(notices.map((n) => n.sessionId)).size;
  const family = notices.every((n) => n.family && n.family === notices[0]!.family) ? notices[0]!.family! : "";
  const counts = new Map<string, { n: number; tally?: string }>();
  for (const n of notices) {
    const what = family ? n.count ?? n.what : n.what;
    counts.set(what, { n: (counts.get(what)?.n ?? 0) + 1, tally: family ? undefined : n.tally });
  }
  const parts = [...counts].map(([what, { n, tally }]) => (tally ? counted(tally, { n }, n) : gt("notify.countOf", { n, what })));
  return {
    title: family ? counted(family, { n: notices.length }, notices.length) : counted("notify.merged", { n: sessions }, sessions),
    // A sentence, with its full stop: "2 个已完成，1 个等你确认。"
    body: parts.join(gt("notify.listSeparator")) + gt("notify.listEnd"),
    ...(family ? { sessionId: "", service: "list" } : { sessionId: notices[notices.length - 1]!.sessionId }),
  };
}

// ── sending ─────────────────────────────────────────────────────────────────

export interface Shown { title: string; body: string; tag: string; sessionId: string; service?: string }

export interface NotifierDeps {
  show(notice: Shown): void;
  now(): number;
  later(run: () => void, ms: number): unknown;
  cancel(handle: unknown): void;
  allowed(kind: NotifyKind): boolean;
}

/**
 * Sends notices, each once. The first goes out at once; anything arriving in
 * the next ten seconds waits for the window to close and then goes out alone,
 * or merged with the others.
 */
export function createNotifier(deps: NotifierDeps) {
  const told = new Set<string>();
  let windowEnds = 0;
  let held: Notice[] = [];
  let timer: unknown;

  function send(notices: Notice[]) {
    if (!notices.length) return;
    if (notices.length === 1) {
      const n = notices[0]!;
      deps.show({ title: n.title, body: n.body, tag: `pogo:${n.key}`, sessionId: n.sessionId, ...(n.service ? { service: n.service } : {}) });
    } else {
      const merged = mergedNotice(notices);
      deps.show({ ...merged, tag: `pogo:merged:${notices.map((n) => n.key).join("|")}` });
    }
    windowEnds = deps.now() + MERGE_WINDOW_MS;
  }

  function flush() {
    timer = undefined;
    const batch = held;
    held = [];
    send(batch);
  }

  function push(notice: Notice | null): boolean {
    if (!notice || told.has(notice.key) || !deps.allowed(notice.kind)) return false;
    told.add(notice.key);
    if (deps.now() >= windowEnds && !held.length) { send([notice]); return true; }
    held.push(notice);
    if (timer === undefined) timer = deps.later(flush, Math.max(0, windowEnds - deps.now()));
    return true;
  }

  function dispose() { if (timer !== undefined) deps.cancel(timer); timer = undefined; held = []; }

  return { push, dispose };
}

/** Is the page what the user is looking at? */
export function pageInFront(): boolean {
  return typeof document !== "undefined" && !document.hidden && (typeof document.hasFocus !== "function" || document.hasFocus());
}

/** The app's one notifier: real notifications, opened back onto their conversation, or a Web service. */
let opener: ((sessionId: string, service?: string) => void) | null = null;
/** Where a click on a notification takes the user: set by the page that can open a conversation. */
export function onNotificationOpen(open: ((sessionId: string, service?: string) => void) | null) { opener = open; }
/** Brings a conversation up the way a click on its notification does: for the parts of the page that point at one. */
export function openConversation(sessionId: string) { if (sessionId) opener?.(sessionId); }

/** This page's own address for a conversation: where a notification goes when no page of the app is left to open it. */
export function conversationAddress(sessionId: string, here: string = typeof location === "undefined" ? "" : location.href): string {
  if (!here) return "";
  const url = new URL(here);
  url.searchParams.set("c", sessionId);
  url.hash = "";
  return url.href;
}

/**
 * A phone's browser, and an app opened from the home screen, will not let a
 * page construct a notification: it has to go through the app's service
 * worker (agent/appInstall.ts), which brings the page back when it is clicked
 * (the message below) or opens the conversation's address when no page is left.
 */
async function showThroughWorker(notice: Shown): Promise<void> {
  const registration = await Promise.race([appWorker(), new Promise<null>((resolve) => setTimeout(() => resolve(null), 5000))]);
  if (!registration) return;
  await registration.showNotification(notice.title, {
    body: notice.body,
    tag: notice.tag,
    data: { sessionId: notice.sessionId, service: notice.service ?? "", url: conversationAddress(notice.sessionId) },
  });
}
if (typeof navigator !== "undefined" && navigator.serviceWorker) {
  navigator.serviceWorker.addEventListener("message", (event: MessageEvent) => {
    const data = event.data as { type?: string; sessionId?: unknown; service?: unknown } | null;
    if (data?.type !== "pogo:notification-open" || typeof data.sessionId !== "string") return;
    try { window.focus(); } catch { /* some browsers refuse */ }
    const service = typeof data.service === "string" ? data.service : "";
    if (data.sessionId || service) opener?.(data.sessionId, service || undefined);
  });
}

export const notifier = createNotifier({
  show(notice) {
    try {
      const shown = new Notification(notice.title, { body: notice.body, tag: notice.tag });
      shown.onclick = () => {
        try { window.focus(); } catch { /* some browsers refuse */ }
        shown.close();
        opener?.(notice.sessionId, notice.service);
      };
    } catch {
      // A browser that notifies only through a service worker.
      void showThroughWorker(notice).catch(() => {});
    }
  },
  now: () => Date.now(),
  later: (run, ms) => setTimeout(run, ms),
  cancel: (handle) => clearTimeout(handle as ReturnType<typeof setTimeout>),
  allowed: (kind) => { syncNotifyPermission(); return notifyAllowed(kind); },
});
