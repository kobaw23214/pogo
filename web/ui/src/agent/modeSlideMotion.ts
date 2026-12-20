import { nextTick } from "vue";
import { MOTION_EASE, MOTION_MID_MS, MOTION_SLOW_MS } from "./motionTokens";
import "./modeSlideMotion.css";

// The slide between assistant mode and session mode (docs/assistant-mode-p0.md).
// The mode switch reads "assistant | sessions", so going to sessions moves the
// conversation left and the next one comes in from the right; going back to
// the assistant moves the other way. The switch starts at once, so the next
// conversation loads while the motion runs.
//
// Where the browser has view transitions, the old conversation is a frozen
// image that moves out while the live new one comes in, both at once, run by
// the compositor (modeSlideMotion.css): no empty beat, and nothing that
// changes under the moving picture. Elsewhere the live element moves out and
// back in (Web Animations), and the content changes only between the two.
// In both, the next conversation shows blank while it loads, and a skeleton
// only if that takes a while (AgentView), so a quick load never flashes.

export type ModeSlideDirection = "to-session" | "to-assistant";

// The slow step in, one step faster out, on the one curve (ui-details 11, 33).
export const MODE_SLIDE_OUT_MS = MOTION_MID_MS;
export const MODE_SLIDE_IN_MS = MOTION_SLOW_MS;
const MODE_SLIDE_EASING = MOTION_EASE;
export const MODE_SLIDE_OFFSET_PX = 24;
/** How long the view transition waits for the switch before capturing the
 * new state: the screen holds the old picture meanwhile. */
export const MODE_SLIDE_SWITCH_WAIT_MS = 250;

export function prefersReducedMotion(): boolean {
  return typeof matchMedia === "function" && matchMedia("(prefers-reduced-motion: reduce)").matches;
}

/** Keyframes for the fallback: out toward the destination, in from the far side. */
export function modeSlideFrames(direction: ModeSlideDirection, phase: "out" | "in"): Keyframe[] {
  const toward = direction === "to-session" ? -1 : 1;
  const offset = (sign: number) => `translate3d(${sign * MODE_SLIDE_OFFSET_PX}px, 0, 0)`;
  return phase === "out"
    ? [{ transform: "translate3d(0, 0, 0)", opacity: 1 }, { transform: offset(toward), opacity: 0 }]
    : [{ transform: offset(-toward), opacity: 0 }, { transform: "translate3d(0, 0, 0)", opacity: 1 }];
}

const delay = (ms: number) => new Promise<void>(resolve => setTimeout(resolve, ms));

/** One rendered frame (at most 50ms): the motion is on screen before the
 * switch's rendering work takes the main thread. */
function afterFirstFrame(): Promise<void> {
  return new Promise(resolve => {
    let done = false;
    const go = () => { if (!done) { done = true; resolve(); } };
    if (typeof requestAnimationFrame === "function") requestAnimationFrame(() => setTimeout(go, 0));
    setTimeout(go, 50);
  });
}

/** An animation's end, or its cancellation after `ms` when the page draws no
 * frames (a background tab). True when it ran to its end. */
async function settled(animation: Animation, ms: number): Promise<boolean> {
  let timer: ReturnType<typeof setTimeout> | undefined;
  const late = new Promise<false>(resolve => { timer = setTimeout(() => resolve(false), ms); });
  try {
    return await Promise.race([animation.finished.then(() => true, () => false), late]);
  } finally {
    clearTimeout(timer);
  }
}

interface ViewTransitionLike { finished: Promise<void>; ready?: Promise<void>; skipTransition(): void }
type TransitionDocument = Document & { startViewTransition?: (update: () => Promise<void>) => ViewTransitionLike };

export interface ModeSlideHooks {
  /** The conversation scroller (the fallback moves it). */
  target: () => HTMLElement | null;
  /** True for the whole slide; names the conversation for the transition. */
  moving: (value: boolean) => void;
  /** From here on the conversation area belongs to the next conversation:
   * blank (then a skeleton) until it has loaded, never the previous one. The
   * old picture is taken by now, so the column that comes with the new mode
   * may start to move in; any earlier, and the column that leaves would show
   * in that picture at its first frame (invisible). */
  swapping: (direction: ModeSlideDirection) => void;
}

export function createModeSlide(hooks: ModeSlideHooks) {
  let serial = 0;
  let running: Animation[] = [];
  let transition: ViewTransitionLike | null = null;
  const stop = () => {
    for (const animation of running.splice(0)) animation.cancel();
    transition?.skipTransition();
    transition = null;
  };

  async function viaTransition(doc: TransitionDocument, direction: ModeSlideDirection, change: () => unknown, mine: number) {
    const root = doc.documentElement;
    root.dataset.modeSlide = direction;
    hooks.moving(true);
    await nextTick(); // the conversation carries its transition name before the old picture is taken
    let switching: Promise<unknown> = Promise.resolve();
    let started = false;
    const current = doc.startViewTransition!(async () => {
      started = true;
      hooks.swapping(direction);
      switching = Promise.resolve().then(change);
      await Promise.race([switching, delay(MODE_SLIDE_SWITCH_WAIT_MS)]);
      await nextTick();
    });
    transition = current;
    // The browser aborts the motion when the window changes size under it (a
    // phone turned, a window dragged): "ready" then rejects. Nothing waits on
    // it here — "finished" still settles and the switch has happened — so
    // the rejection is caught rather than left for the console.
    current.ready?.catch(() => {});
    // The switch must never wait on rendering: a page that draws no frames
    // (a background tab) never takes the old picture. Skipping still runs
    // the update, so the switch happens, only without the motion.
    const unstarted = setTimeout(() => { if (!started) current.skipTransition(); }, 300);
    const overdue = setTimeout(() => current.skipTransition(), 1500);
    try {
      await current.finished;
    } catch {
      // Skipped by a newer slide; the DOM is updated either way.
    } finally {
      clearTimeout(unstarted);
      clearTimeout(overdue);
    }
    if (mine === serial) {
      transition = null;
      delete root.dataset.modeSlide;
      hooks.moving(false);
    }
    await switching;
  }

  async function viaAnimations(element: HTMLElement, direction: ModeSlideDirection, change: () => unknown, mine: number) {
    hooks.moving(true);
    const out = element.animate(modeSlideFrames(direction, "out"), { duration: MODE_SLIDE_OUT_MS, easing: MODE_SLIDE_EASING, fill: "forwards" });
    running.push(out);
    const switching = afterFirstFrame().then(change);
    const outRan = await settled(out, MODE_SLIDE_OUT_MS * 4);
    if (mine === serial) {
      // The content changes only now, while nothing of it shows.
      hooks.swapping(direction);
      await nextTick();
      const next = hooks.target() ?? element;
      const entering = outRan ? next.animate(modeSlideFrames(direction, "in"), { duration: MODE_SLIDE_IN_MS, easing: MODE_SLIDE_EASING, fill: "backwards" }) : null;
      out.cancel();
      if (entering) {
        running.push(entering);
        if (!(await settled(entering, MODE_SLIDE_IN_MS * 4))) entering.cancel();
      }
      if (mine === serial) {
        running = running.filter(animation => animation !== entering && animation !== out);
        hooks.moving(false);
      }
    }
    await switching;
  }

  /** Runs `change` (the actual switch) inside the slide. */
  async function run(direction: ModeSlideDirection, change: () => unknown): Promise<void> {
    const mine = ++serial;
    stop();
    const element = hooks.target();
    if (!element || prefersReducedMotion()) {
      await change();
      return;
    }
    const doc = typeof document !== "undefined" ? (document as TransitionDocument) : null;
    if (doc && typeof doc.startViewTransition === "function") return viaTransition(doc, direction, change, mine);
    if (typeof element.animate === "function") return viaAnimations(element, direction, change, mine);
    await change();
  }

  return {
    run,
    cancel() {
      serial++;
      stop();
      if (typeof document !== "undefined") delete document.documentElement.dataset.modeSlide;
      hooks.moving(false);
    },
  };
}
