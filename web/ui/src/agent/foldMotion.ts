import type { ObjectDirective } from "vue";
import { MOTION_EASE, MOTION_MID_MS, MOTION_SLOW_MS } from "./motionTokens";

// v-fold: v-show for the things that fold, with the fold drawn (board 32).
//
// Folding is the one motion in this interface that changes layout, so it gets
// one implementation: the element's height (and its margins, which would
// otherwise snap at the end) goes to nothing while it fades, 180ms; coming
// back takes 240ms — out is a step quicker than in. One curve, no bounce.
//
// At rest it is exactly v-show: a folded element is display:none, out of the
// layout and out of reach of the keyboard and of assistive technology. That
// matters in a long transcript, where almost everything is folded.
//
// It degrades to plain v-show wherever there is nothing to draw or nobody who
// wants it drawn: no Web Animations (the test renderers, old engines), an
// element that is not on screen, and "reduce motion".

export const FOLD_COLLAPSE_MS = MOTION_MID_MS;
export const FOLD_EXPAND_MS = MOTION_SLOW_MS;
export const FOLD_EASING = MOTION_EASE;

type FoldElement = HTMLElement & { __foldAnimation?: Animation | null; __foldDisplay?: string };

function show(el: FoldElement, visible: boolean): void {
  el.style.display = visible ? (el.__foldDisplay ?? "") : "none";
}

function drawable(el: FoldElement): boolean {
  if (typeof window === "undefined" || typeof el.animate !== "function" || typeof el.getBoundingClientRect !== "function") return false;
  if (window.matchMedia?.("(prefers-reduced-motion: reduce)").matches) return false;
  return el.isConnected !== false;
}

function frames(el: FoldElement, height: number): Keyframe[] {
  const style = window.getComputedStyle(el);
  const open = { height: `${height}px`, marginTop: style.marginTop, marginBottom: style.marginBottom, paddingTop: style.paddingTop, paddingBottom: style.paddingBottom, opacity: 1, overflow: "hidden" };
  const closed = { height: "0px", marginTop: "0px", marginBottom: "0px", paddingTop: "0px", paddingBottom: "0px", opacity: 0, overflow: "hidden" };
  return [closed, open];
}

function fold(el: FoldElement, visible: boolean): void {
  // Where an interrupted fold had got to, so a reversal starts from there.
  const running = el.__foldAnimation;
  const from = running && typeof el.getBoundingClientRect === "function" ? el.getBoundingClientRect().height : undefined;
  running?.cancel();
  el.__foldAnimation = null;
  if (!drawable(el)) { show(el, visible); return; }

  if (visible) {
    show(el, true);
    const height = el.getBoundingClientRect().height;
    if (!height) return;
    const [closed, open] = frames(el, height);
    const start = from !== undefined && from < height ? { ...open, height: `${from}px`, opacity: from / height } : closed;
    const animation = el.animate([start, open], { duration: FOLD_EXPAND_MS, easing: FOLD_EASING });
    el.__foldAnimation = animation;
    animation.onfinish = animation.oncancel = () => { if (el.__foldAnimation === animation) el.__foldAnimation = null; };
    return;
  }

  const height = from ?? el.getBoundingClientRect().height;
  if (!height) { show(el, false); return; }
  const [closed, open] = frames(el, height);
  const animation = el.animate([open, closed], { duration: FOLD_COLLAPSE_MS, easing: FOLD_EASING });
  el.__foldAnimation = animation;
  animation.onfinish = () => { if (el.__foldAnimation === animation) { el.__foldAnimation = null; show(el, false); } };
  animation.oncancel = () => { if (el.__foldAnimation === animation) el.__foldAnimation = null; };
}

export const vFold: ObjectDirective<FoldElement, boolean> = {
  beforeMount(el, { value }) {
    el.__foldDisplay = el.style.display === "none" ? "" : el.style.display;
    show(el, !!value);
  },
  updated(el, { value, oldValue }) {
    if (!value === !oldValue) return;
    fold(el, !!value);
  },
  beforeUnmount(el) {
    el.__foldAnimation?.cancel();
    el.__foldAnimation = null;
  },
  getSSRProps({ value }) {
    return value ? {} : { style: { display: "none" } };
  },
};
