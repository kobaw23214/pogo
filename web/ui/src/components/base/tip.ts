import type { Directive } from "vue";
import "./tip.css";

/**
 * v-tip — the tooltip, as an attribute.
 *
 *   <button v-tip="t('copy')">…</button>
 *   <button v-tip="{ text: t('stop'), shortcut: 'Esc' }">…</button>
 *   <span v-tip.bottom="fullPath">…</span>
 *
 * It is what title= should have been: it appears after half a second of
 * hovering or at once on keyboard focus, moving to a neighbour within 300ms
 * skips the wait, and it goes on press, on Escape and on scroll. A null,
 * false or empty value means no tip, which is how an open popover keeps its
 * trigger quiet.
 *
 * WHY A DIRECTIVE AND NOT A COMPONENT, AND NOT el-tooltip. There were 442
 * title= attributes to replace. A wrapper component per trigger changes the
 * element tree (and every `>` selector around it) and, with el-tooltip, costs
 * a popper instance each; neither can skip the delay between neighbours,
 * because each instance only knows itself. One directive that registers the
 * element and one bubble shared by the whole page do it with a line per site
 * and a handful of listeners in total.
 *
 * NAMES FOR SCREEN READERS. title= was, by accident, the accessible name of
 * every icon-only button. The directive keeps that on purpose: an element
 * with no text and no aria-label gets the tip as its aria-label. An element
 * that already has a name gets the tip as its description while it shows.
 *
 * The timing rules are createTipScheduler and the geometry is placeTip, both
 * free of the DOM so they can be tested; the rest of this file is wiring.
 */

export type TipPlacement = "top" | "bottom" | "left" | "right";

export interface TipSpec {
  text: string;
  /** A key or chord, shown as a key cap after the text. */
  shortcut?: string;
  placement: TipPlacement;
}

export type TipValue = string | null | undefined | false | { text?: string | null | false; shortcut?: string | null; placement?: TipPlacement };

/** The half second a pointer has to rest before a tip appears. */
export const TIP_OPEN_DELAY = 500;
/** After a tip closes, a neighbour opened within this window opens at once. */
export const TIP_SKIP_WINDOW = 300;

/** normalizeTip turns what a template passed into a spec, or null for "no tip". */
export function normalizeTip(value: TipValue, modifiers: Partial<Record<TipPlacement, boolean>> = {}): TipSpec | null {
  const object = typeof value === "object" && value !== null ? value : null;
  const text = (object ? object.text : value) || "";
  if (typeof text !== "string" || !text.trim()) return null;
  const fromModifier = (["top", "bottom", "left", "right"] as const).find((name) => modifiers[name]);
  const shortcut = object?.shortcut?.trim();
  return { text: text.trim(), placement: object?.placement ?? fromModifier ?? "top", ...(shortcut ? { shortcut } : {}) };
}

// ── Timing ──────────────────────────────────────────────────────────────────

export interface TipClock {
  set(run: () => void, ms: number): unknown;
  clear(handle: unknown): void;
  now(): number;
}

const realClock: TipClock = {
  set: (run, ms) => setTimeout(run, ms),
  clear: (handle) => clearTimeout(handle as ReturnType<typeof setTimeout>),
  now: () => Date.now(),
};

export interface TipScheduler<T> {
  /** The pointer came to rest on a target. */
  hover(target: T): void;
  /** The pointer left it. */
  leave(): void;
  /** Keyboard focus landed on a target: no wait. */
  focus(target: T): void;
  /** Focus moved on. */
  blur(): void;
  /** A press, Escape or a scroll: gone now, and the next hover waits in full. */
  dismiss(): void;
  /** What is showing, if anything. */
  readonly current: T | null;
}

export function createTipScheduler<T>(options: {
  show(target: T): void;
  hide(): void;
  openDelay?: number;
  skipWindow?: number;
  clock?: TipClock;
}): TipScheduler<T> {
  const { show, hide, openDelay = TIP_OPEN_DELAY, skipWindow = TIP_SKIP_WINDOW, clock = realClock } = options;
  let current: T | null = null;
  let pending: unknown;
  let closedAt = Number.NEGATIVE_INFINITY;

  const cancel = () => {
    if (pending !== undefined) clock.clear(pending);
    pending = undefined;
  };
  const open = (target: T) => {
    cancel();
    if (current === target) return;
    current = target;
    show(target);
  };
  const close = (remember: boolean) => {
    cancel();
    if (current === null) return;
    current = null;
    closedAt = remember ? clock.now() : Number.NEGATIVE_INFINITY;
    hide();
  };

  return {
    hover(target) {
      if (current === target) return;
      // Something is showing, or was a moment ago: the reader is scanning a
      // row of buttons, and making them wait again at each one is the thing
      // this rule exists to prevent.
      if (current !== null || clock.now() - closedAt <= skipWindow) return open(target);
      cancel();
      pending = clock.set(() => {
        pending = undefined;
        open(target);
      }, openDelay);
    },
    leave: () => close(true),
    focus: (target) => open(target),
    blur: () => close(true),
    dismiss: () => close(false),
    get current() {
      return current;
    },
  };
}

// ── Geometry ────────────────────────────────────────────────────────────────

export interface TipBox {
  left: number;
  top: number;
  width: number;
  height: number;
}

/**
 * placeTip positions the bubble against its target inside the viewport.
 *
 * It sits `gap` away on the asked side, centred on the target; if that side
 * has no room it flips to the opposite one, and along the other axis it is
 * slid just far enough to keep `margin` from the viewport's edge.
 */
export function placeTip(
  target: TipBox,
  bubble: { width: number; height: number },
  viewport: { width: number; height: number },
  placement: TipPlacement = "top",
  gap = 6,
  margin = 8,
): { left: number; top: number; placement: TipPlacement } {
  const clamp = (value: number, size: number, limit: number) => Math.round(Math.max(margin, Math.min(value, limit - margin - size)));
  const fits: Record<TipPlacement, boolean> = {
    top: target.top - gap - bubble.height >= margin,
    bottom: target.top + target.height + gap + bubble.height <= viewport.height - margin,
    left: target.left - gap - bubble.width >= margin,
    right: target.left + target.width + gap + bubble.width <= viewport.width - margin,
  };
  const opposite: Record<TipPlacement, TipPlacement> = { top: "bottom", bottom: "top", left: "right", right: "left" };
  const side = fits[placement] || !fits[opposite[placement]] ? placement : opposite[placement];
  if (side === "top" || side === "bottom") {
    const top = side === "top" ? target.top - gap - bubble.height : target.top + target.height + gap;
    return { left: clamp(target.left + target.width / 2 - bubble.width / 2, bubble.width, viewport.width), top: Math.round(top), placement: side };
  }
  const left = side === "left" ? target.left - gap - bubble.width : target.left + target.width + gap;
  return { left: Math.round(left), top: clamp(target.top + target.height / 2 - bubble.height / 2, bubble.height, viewport.height), placement: side };
}

// ── The page's one bubble ───────────────────────────────────────────────────

const specs = new WeakMap<Element, TipSpec>();
/** Marks an aria-label this directive wrote, so it never edits an author's. */
const OWN_LABEL = "data-pg-tip-label";
/**
 * The tip's text, mirrored onto the element. Nothing in the app reads it; it
 * is there so that markup rendered to a string, a browser test and a person
 * in devtools can all see what tip an element carries.
 */
export const TIP_ATTRIBUTE = "data-pg-tip";
const BUBBLE_ID = "pg-tip";

let bubble: HTMLElement | null = null;
let described: Element | null = null;
let wired = false;

function ensureBubble(): HTMLElement {
  if (bubble?.isConnected) return bubble;
  bubble = document.createElement("div");
  bubble.id = BUBBLE_ID;
  bubble.className = "pg-tip";
  bubble.setAttribute("role", "tooltip");
  document.body.appendChild(bubble);
  return bubble;
}

function undescribe(): void {
  if (described?.getAttribute("aria-describedby") === BUBBLE_ID) described.removeAttribute("aria-describedby");
  described = null;
}

/**
 * A tip that only repeats the element's own text is for when that text is cut
 * off. If all of it is showing, the tip would say what is already on screen.
 * (An inline element reports no box of its own; it is given the benefit of
 * the doubt and gets its tip.) A tip with a shortcut says something the
 * button does not — its keys (ui-details 24) — so it always shows.
 */
export function redundant(target: Element, spec: TipSpec): boolean {
  if (spec.shortcut || target.textContent?.trim() !== spec.text) return false;
  const boxes = [target, ...Array.from(target.children)];
  if (boxes.every((box) => box.clientWidth === 0)) return false;
  return boxes.every((box) => box.scrollWidth <= box.clientWidth && box.scrollHeight <= box.clientHeight + 1);
}

/**
 * Where the bubble has to be to be seen: inside the open <dialog> its target
 * is in, or the page's body. A dialog opened with showModal() sits in the
 * browser's top layer, above any z-index, so a bubble left in the body opens
 * behind it. Inside the dialog it still measures from the window: it is fixed,
 * and the dialog has no transform once its entrance has run.
 */
export function tipHost(target: Pick<Element, "closest">, page: Element = document.body): Element {
  return target.closest("dialog[open]") ?? page;
}

function paint(target: Element): void {
  const spec = specs.get(target);
  if (!spec || !target.isConnected) return;
  if (redundant(target, spec)) {
    unpaint();
    return;
  }
  const node = ensureBubble();
  const host = tipHost(target);
  if (node.parentElement !== host) host.appendChild(node);
  node.replaceChildren(document.createTextNode(spec.text));
  if (spec.shortcut) {
    const key = document.createElement("kbd");
    key.className = "pg-tip__key";
    key.textContent = spec.shortcut;
    node.appendChild(key);
  }
  // Measure at natural size from the corner, then place.
  node.style.left = "0px";
  node.style.top = "0px";
  const rect = target.getBoundingClientRect();
  const spot = placeTip(
    { left: rect.left, top: rect.top, width: rect.width, height: rect.height },
    { width: node.offsetWidth, height: node.offsetHeight },
    { width: document.documentElement.clientWidth, height: document.documentElement.clientHeight },
    spec.placement,
  );
  node.style.left = `${spot.left}px`;
  node.style.top = `${spot.top}px`;
  node.dataset.placement = spot.placement;
  node.classList.add("is-open");
  // The tip is the name of an icon-only control (see sync). For anything that
  // already says something else, it is the description while it is on screen.
  undescribe();
  const says = target.getAttribute("aria-label") ?? target.textContent?.trim();
  if (says !== spec.text && !target.hasAttribute("aria-describedby")) {
    target.setAttribute("aria-describedby", BUBBLE_ID);
    described = target;
  }
}

function unpaint(): void {
  bubble?.classList.remove("is-open");
  undescribe();
}

const scheduler = createTipScheduler<Element>({ show: paint, hide: unpaint });

function owner(node: EventTarget | null): Element | null {
  for (let element = node instanceof Element ? node : null; element; element = element.parentElement) {
    if (specs.has(element)) return element;
  }
  return null;
}

function keyboardFocused(element: Element): boolean {
  try {
    return element.matches(":focus-visible");
  } catch {
    // A browser without :focus-visible: showing on every focus is the safe side.
    return true;
  }
}

/** One set of listeners for the whole page, installed with the first tip. */
function wire(): void {
  if (wired || typeof document === "undefined") return;
  wired = true;
  let hovered: Element | null = null;
  document.addEventListener(
    "pointerover",
    (event) => {
      // Touch has no hover; a tip there would only appear after the tap it
      // was meant to explain.
      if (event.pointerType === "touch") return;
      const next = owner(event.target);
      if (next === hovered) return;
      hovered = next;
      if (next) scheduler.hover(next);
      else scheduler.leave();
    },
    { capture: true, passive: true },
  );
  document.documentElement.addEventListener("pointerleave", () => {
    hovered = null;
    scheduler.leave();
  });
  document.addEventListener("pointerdown", () => scheduler.dismiss(), { capture: true, passive: true });
  document.addEventListener("focusin", (event) => {
    const target = owner(event.target);
    if (target && event.target instanceof Element && keyboardFocused(event.target)) scheduler.focus(target);
  });
  document.addEventListener("focusout", () => scheduler.blur());
  document.addEventListener("keydown", (event) => {
    if (event.key === "Escape") scheduler.dismiss();
  });
  document.addEventListener("scroll", () => scheduler.dismiss(), { capture: true, passive: true });
  window.addEventListener("resize", () => scheduler.dismiss(), { passive: true });
}

/**
 * The controls a tip may name. Only these: aria-label outranks a <label>, so
 * writing one onto a text field would replace its real name with its hint, and
 * on a plain span it would mean nothing.
 */
const NAMEABLE = "button, a[href], summary, [role='button'], [role='link'], [role='menuitem'], [role='tab'], [role='switch'], [role='radio'], [role='checkbox']";

/** Whether the element already says what it is without the tip. */
function hasOwnName(element: Element): boolean {
  if (element.hasAttribute("aria-labelledby")) return true;
  if (element.hasAttribute("aria-label") && !element.hasAttribute(OWN_LABEL)) return true;
  return !!element.textContent?.trim() || !!element.querySelector("img[alt]:not([alt=''])");
}

function sync(element: Element, spec: TipSpec | null): void {
  const unname = () => {
    if (!element.hasAttribute(OWN_LABEL)) return;
    element.removeAttribute("aria-label");
    element.removeAttribute(OWN_LABEL);
  };
  if (!spec) {
    specs.delete(element);
    element.removeAttribute(TIP_ATTRIBUTE);
    unname();
    if (scheduler.current === element) scheduler.dismiss();
    return;
  }
  // The directive's update hook runs on every render of the component around
  // it. A tip that has not changed, on an element this directive does not
  // name, has nothing to redo — and a long list has hundreds of them.
  const before = specs.get(element);
  if (before && before.text === spec.text && before.shortcut === spec.shortcut && before.placement === spec.placement && !element.hasAttribute(OWN_LABEL)) return;
  specs.set(element, spec);
  element.setAttribute(TIP_ATTRIBUTE, spec.text);
  if (element.matches(NAMEABLE) && !hasOwnName(element)) {
    element.setAttribute("aria-label", spec.text);
    element.setAttribute(OWN_LABEL, "");
  } else {
    // It has grown a name of its own since (its text arrived): ours goes.
    unname();
  }
  if (scheduler.current === element) paint(element);
}

/**
 * A custom renderer (a test harness, mostly) hands a directive its own kind
 * of node. Everything above is for a real element; a node that is not one is
 * only told the tip's text, if it has a way to be told.
 */
const isElement = (host: unknown): host is Element => typeof Element !== "undefined" && host instanceof Element;

function mirror(host: unknown, spec: TipSpec | null): void {
  const node = host as { setAttribute?(name: string, value: string): void; removeAttribute?(name: string): void } | null;
  if (spec) node?.setAttribute?.(TIP_ATTRIBUTE, spec.text);
  else node?.removeAttribute?.(TIP_ATTRIBUTE);
}

export const vTip: Directive<HTMLElement, TipValue, TipPlacement> = {
  mounted(element, binding) {
    const spec = normalizeTip(binding.value, binding.modifiers);
    if (!isElement(element)) return mirror(element, spec);
    wire();
    sync(element, spec);
  },
  updated(element, binding) {
    const spec = normalizeTip(binding.value, binding.modifiers);
    if (!isElement(element)) return mirror(element, spec);
    sync(element, spec);
  },
  beforeUnmount(element) {
    if (isElement(element)) sync(element, null);
  },
  // Server rendering has no pointer, and the name an icon-only control needs
  // is set on mount, where the element's text can be looked at. What a string
  // render can carry is the tip's text itself.
  getSSRProps(binding) {
    const spec = normalizeTip(binding.value, binding.modifiers);
    return spec ? { [TIP_ATTRIBUTE]: spec.text } : {};
  },
};
