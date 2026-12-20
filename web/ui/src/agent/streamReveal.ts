// A typewriter for text that arrives in pieces: a file a model is writing.
//
// The arguments of a write stream in at a few hundred characters a second, in
// pieces of one to twenty (measured on the Aliyun line, edit-stream-handover
// 11-19). Drawing each piece as it lands looks like a stutter; drawing once a
// second (what the preview used to do) looks like nothing is happening and
// then a block appears. Instead the shown text eases towards what has
// arrived, a little every frame:
//
//   - while behind, it moves fast enough to close the gap within `catchUpMs`,
//     and never slower than `minCharsPerSecond` — a big piece is drawn in
//     well under a second, a steady stream is followed closely;
//   - once the text is complete (the call has started), whatever is left is
//     drawn within `finishMs` at the latest — so arguments that came all at
//     once still unfold, briefly, while the write itself goes ahead;
//   - with less motion asked for, or nowhere to draw frames, it shows
//     everything at once.
//
// It counts characters and knows nothing of what they are: the caller says
// how many there are (`setTarget`) and draws the first `shown` of them.

export interface RevealScheduler {
  now(): number;
  request(callback: () => void): number;
  cancel(id: number): void;
}

/** The page's own frames, where there is a page. */
export function frameScheduler(): RevealScheduler | null {
  if (typeof requestAnimationFrame !== "function" || typeof cancelAnimationFrame !== "function") return null;
  const clock = typeof performance !== "undefined" ? () => performance.now() : () => Date.now();
  return { now: clock, request: callback => requestAnimationFrame(() => callback()), cancel: id => cancelAnimationFrame(id) };
}

export interface RevealOptions {
  /** Any gap is closed within about this long (ms). */
  catchUpMs?: number;
  /** The slowest it goes while behind (characters a second). */
  minCharsPerSecond?: number;
  /** Once complete, the rest is drawn within this long (ms). */
  finishMs?: number;
  /** Frames to draw in; null draws at once. Defaults to the page's. */
  scheduler?: RevealScheduler | null;
  /** Asked on every change: true draws at once. */
  reducedMotion?: () => boolean;
}

export interface Reveal {
  /** How many characters there are now. A smaller number than before starts over from there. */
  setTarget(total: number): void;
  /**
   * The same text measured another way (a preview's estimate, then the
   * complete arguments): what is still hidden stays hidden, so nothing on
   * screen jumps either way.
   */
  rebase(total: number): void;
  /** No more is coming: what is left is drawn within finishMs. */
  finish(): void;
  /** Draw everything now. */
  flush(): void;
  stop(): void;
  readonly shown: number;
  readonly target: number;
}

export function createReveal(onShown: (shown: number) => void, options: RevealOptions = {}): Reveal {
  const catchUpMs = options.catchUpMs ?? 280;
  // Fast enough that the last line of a burst does not trickle in.
  const minPerMs = (options.minCharsPerSecond ?? 240) / 1000;
  const finishMs = options.finishMs ?? 600;
  const scheduler = options.scheduler === undefined ? frameScheduler() : options.scheduler;
  let target = 0;
  let shown = 0;
  let frame = 0;
  let last = 0;
  let deadline = Infinity;
  let stopped = false;

  const instant = () => !scheduler || !!options.reducedMotion?.();
  function show(value: number) {
    if (value === shown) return;
    shown = value;
    onShown(shown);
  }
  function cancel() {
    if (frame && scheduler) scheduler.cancel(frame);
    frame = 0;
  }
  function tick() {
    frame = 0;
    if (stopped || !scheduler) return;
    const now = scheduler.now();
    // A tab in the background gets no frames: what it owes is caught up by
    // the gap rule, not paid in one giant step.
    const dt = Math.min(100, Math.max(0, now - last));
    last = now;
    const gap = target - shown;
    if (gap <= 0) return;
    let rate = Math.max(minPerMs, gap / catchUpMs);
    if (deadline !== Infinity) rate = Math.max(rate, gap / Math.max(1, deadline - now));
    show(Math.min(target, shown + Math.max(1, Math.ceil(rate * dt))));
    if (shown < target) frame = scheduler.request(tick);
  }
  function run() {
    if (stopped) return;
    if (instant()) {
      cancel();
      show(target);
      return;
    }
    if (shown >= target || frame) return;
    last = scheduler!.now();
    frame = scheduler!.request(tick);
  }

  return {
    setTarget(total: number) {
      if (stopped) return;
      const value = Math.max(0, Math.floor(total));
      target = value;
      if (shown > target) show(target);
      run();
    },
    rebase(total: number) {
      if (stopped) return;
      const value = Math.max(0, Math.floor(total));
      // What was still to type stays to type — and so does anything the new
      // count has that the old one never saw (arguments that were nothing
      // yet a moment ago, then all there at once): that is typed in too.
      const hidden = Math.max(0, target - shown, value - target);
      target = value;
      show(Math.max(0, target - hidden));
      run();
    },
    finish() {
      if (stopped || deadline !== Infinity) return;
      deadline = (scheduler?.now() ?? 0) + finishMs;
      run();
    },
    flush() {
      cancel();
      show(target);
    },
    stop() {
      stopped = true;
      cancel();
    },
    get shown() { return shown; },
    get target() { return target; },
  };
}
