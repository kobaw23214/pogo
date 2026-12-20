/**
 * The page's one voice for what changed (ui-details 46).
 *
 * A screen reader hears a status only through a live region. The page used to
 * grow one per component — a run's state here, a tool's there, a finished
 * run's summary somewhere else — and the same news could be said twice, by
 * two regions, in two wordings. Now there is one pair, made once for the
 * whole page:
 *
 *   announce("已完成，用了 16 秒，改动 1 个文件")               waits its turn
 *   announce("等你确认：运行 npm test。Enter 允许，Esc 拒绝", { now: true })
 *
 * - polite (the default): running, done, a toast — said when the reader has
 *   finished what it is saying.
 * - now: waiting for your approval, waiting for your answer, stopped by an
 *   error — said at once, with the keys that answer it.
 * - The same words within a few seconds are said once, whoever asks, unless
 *   the page has moved on to another conversation in between (forget()).
 *
 * Streaming text is never announced: a run says it has finished, not each
 * word it wrote.
 */

/** Two announcements of the same words closer than this are one. */
export const REPEAT_MS = 4000;

export interface AnnounceOptions {
  /** Say it now, interrupting: the user has to act (ui-details 46). */
  now?: boolean;
}

export interface AnnouncerClock {
  now(): number;
}

/** Where the words go: in the page, two live regions. */
export interface AnnounceTarget {
  write(text: string, now: boolean): void;
}

export interface Announcer {
  /** Says the words unless they were just said. Reports whether they were. */
  say(text: string, options?: AnnounceOptions): boolean;
  /** Another conversation is on show: what was just said is no repeat of what it will say. */
  forget(): void;
}

export function createAnnouncer(target: AnnounceTarget, clock: AnnouncerClock = { now: () => Date.now() }): Announcer {
  let last = "";
  let lastAt = Number.NEGATIVE_INFINITY;
  return {
    say(text, options = {}) {
      const words = text.replace(/\s+/g, " ").trim();
      if (!words) return false;
      const at = clock.now();
      if (words === last && at - lastAt < REPEAT_MS) return false;
      last = words;
      lastAt = at;
      target.write(words, !!options.now);
      return true;
    },
    forget() {
      last = "";
      lastAt = Number.NEGATIVE_INFINITY;
    },
  };
}

// ── In the page ───────────────────────────────────────────────────────────────

const REGION_CLASS = "pg-sr-only";
let regions: { polite: HTMLElement; now: HTMLElement } | null = null;
let page: Announcer | null = null;

function region(live: "polite" | "assertive"): HTMLElement {
  const el = document.createElement("div");
  el.className = REGION_CLASS;
  el.setAttribute("aria-live", live);
  el.setAttribute("aria-atomic", "true");
  // A status, not an alert: role=alert would make the polite one interrupt too.
  if (live === "polite") el.setAttribute("role", "status");
  el.dataset.announcer = live;
  document.body.appendChild(el);
  return el;
}

/**
 * Puts the two regions into the page. Called once at start: a live region
 * that appears together with its first words is often not heard, so they are
 * there, empty, before anything is said.
 */
export function installAnnouncer(): void {
  if (regions || typeof document === "undefined" || typeof document.createElement !== "function" || !document.body) return;
  regions = { polite: region("polite"), now: region("assertive") };
}

function write(text: string, now: boolean) {
  installAnnouncer();
  if (!regions) return;
  const el = now ? regions.now : regions.polite;
  // Emptied first and filled a moment later, so words the region already
  // holds are heard again when they are meant again.
  el.textContent = "";
  globalThis.setTimeout(() => {
    el.textContent = text;
  }, 60);
}

/**
 * Another conversation is on show. "正在运行" said for the one left a moment
 * ago is not this one's news: a run started here is said even within the
 * repeat window.
 */
export function forgetAnnounced(): void {
  page?.forget();
}

/** Say something to a screen reader without moving focus. */
export function announce(text: string, options: AnnounceOptions = {}): boolean {
  if (typeof document === "undefined") return false;
  page ??= createAnnouncer({ write });
  return page.say(text, options);
}
