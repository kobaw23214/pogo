import type { Directive } from "vue";
import { rovingIndex, rovingMove, type RovingOrientation } from "@/components/base/roving";

/**
 * A row of controls as one stop (ui-details 45).
 *
 *   <div class="input-bar" role="toolbar" :aria-label="…" v-toolbar>…buttons…</div>
 *   <nav class="rail" role="toolbar" :aria-label="…" v-toolbar="'vertical'">…</nav>
 *   <nav class="rail-nav" :aria-label="…" v-toolbar="'vertical'">…places to go…</nav>
 *
 * Tab enters the row once and leaves it once; the arrows along the row
 * (←→, or ↑↓ for a vertical one) and Home / End move inside it; coming back,
 * focus lands on the control it was on last. The row's own buttons can come
 * and go — a button disabled, a chip added — and the one stop follows.
 *
 * What keeps its own keys is left alone: a text field (the arrows move its
 * caret), and a widget nested in the row that already moves with the arrows
 * (a tab list, a radio group, a menu, a segmented control).
 */

/** The arrows that move along a row of this orientation, Home and End. */
export function toolbarMove(key: string, orientation: RovingOrientation) {
  return rovingMove(key, orientation);
}

const CANDIDATE = "button, a[href], [role=button], [tabindex]";
const COMPOSITE = "[role=toolbar],[role=tablist],[role=radiogroup],[role=menu],[role=menubar],[role=listbox],[role=tree],[role=grid],[role=slider]";
const TEXT_FIELD = "input:not([type=button]):not([type=checkbox]):not([type=radio]):not([type=submit]), textarea, select, [contenteditable=true]";

interface RowState {
  orientation: RovingOrientation;
  current: HTMLElement | null;
  /** The person has been in the row: its stop is where they were, not its first control. */
  chosen: boolean;
  observer: MutationObserver | null;
  onKeydown: (event: KeyboardEvent) => void;
  onFocusin: (event: FocusEvent) => void;
  scheduled: boolean;
}

const rows = new WeakMap<HTMLElement, RowState>();
/** Elements this module set tabindex on: still items while they are -1. */
const managed = new WeakSet<HTMLElement>();

function visible(el: HTMLElement): boolean {
  const box = el.getBoundingClientRect();
  if (box.width < 1 || box.height < 1) return false;
  const style = getComputedStyle(el);
  return style.visibility !== "hidden" && style.display !== "none";
}

function nestedIn(el: HTMLElement, row: HTMLElement): boolean {
  const widget = el.parentElement?.closest(COMPOSITE);
  if (widget && widget !== row && row.contains(widget)) return true;
  // A popover drawn inside the row (not teleported) is a surface of its own.
  const popover = el.closest(".el-popper");
  return !!popover && row.contains(popover);
}

function itemsOf(row: HTMLElement): HTMLElement[] {
  return [...row.querySelectorAll<HTMLElement>(CANDIDATE)].filter((el) => {
    if (el.matches(TEXT_FIELD) || nestedIn(el, row) || el.closest("[inert]")) return false;
    if ((el as HTMLButtonElement).disabled || el.getAttribute("aria-disabled") === "true") return false;
    // A plain [tabindex] element is an item when it is meant to be reached:
    // tabbable now, or made -1 by this module.
    if (!el.matches("button, a[href]") && el.tabIndex < 0 && !managed.has(el)) return false;
    return visible(el);
  });
}

function itemOf(row: HTMLElement, target: EventTarget | null): HTMLElement | null {
  if (!(target instanceof HTMLElement)) return null;
  return itemsOf(row).find((item) => item === target || item.contains(target)) ?? null;
}

/**
 * Exactly one item takes Tab: the one the person was on last, else the one
 * that says where the page is (aria-current, in a row of places to go), else
 * the first — the first as it is now, so a control that was still disabled
 * while the page loaded gets the stop once it can take it.
 */
function sync(row: HTMLElement) {
  const state = rows.get(row);
  if (!state) return;
  const items = itemsOf(row);
  if (!items.length) return;
  const current = state.chosen && state.current && items.includes(state.current)
    ? state.current
    : items.find((item) => item.matches('[aria-current]:not([aria-current="false"])')) ?? items[0];
  state.current = current;
  for (const item of items) {
    managed.add(item);
    const want = item === current ? 0 : -1;
    if (item.tabIndex !== want) item.tabIndex = want;
  }
}

function schedule(row: HTMLElement) {
  const state = rows.get(row);
  if (!state || state.scheduled) return;
  state.scheduled = true;
  queueMicrotask(() => {
    state.scheduled = false;
    sync(row);
  });
}

function orientationOf(value: unknown): RovingOrientation {
  return value === "vertical" ? "vertical" : "horizontal";
}

export const vToolbar: Directive<HTMLElement, RovingOrientation | undefined> = {
  mounted(row, binding) {
    const orientation = orientationOf(binding.value);
    // Only a toolbar has an orientation to state; a navigation's list of
    // places keeps its own role and just moves with the arrows.
    if (orientation === "vertical" && row.getAttribute("role") === "toolbar") row.setAttribute("aria-orientation", "vertical");
    const state: RowState = {
      orientation,
      current: null,
      chosen: false,
      observer: null,
      scheduled: false,
      onFocusin: (event) => {
        const item = itemOf(row, event.target);
        if (!item) return;
        state.current = item;
        state.chosen = true;
        sync(row);
      },
      onKeydown: (event) => {
        if (event.altKey || event.ctrlKey || event.metaKey || event.defaultPrevented) return;
        const target = event.target as HTMLElement | null;
        if (!target || target.matches(TEXT_FIELD) || nestedIn(target, row)) return;
        const move = toolbarMove(event.key, state.orientation);
        if (!move) return;
        const items = itemsOf(row);
        const at = items.findIndex((item) => item === target || item.contains(target));
        if (at < 0) return;
        const next = items[rovingIndex(items.length, at, move)];
        if (!next || next === items[at]) return;
        event.preventDefault();
        state.current = next;
        state.chosen = true;
        sync(row);
        next.focus();
      },
    };
    rows.set(row, state);
    row.addEventListener("focusin", state.onFocusin);
    row.addEventListener("keydown", state.onKeydown);
    if (typeof MutationObserver !== "undefined") {
      state.observer = new MutationObserver(() => schedule(row));
      // tabindex too: Element's dropdown puts its own back on its trigger when
      // it re-renders, and the row's one stop is set again (sync changes
      // nothing the second time, so this settles).
      state.observer.observe(row, { childList: true, subtree: true, attributes: true, attributeFilter: ["disabled", "hidden", "aria-disabled", "inert", "style", "class", "tabindex"] });
    }
    sync(row);
  },
  updated(row) {
    schedule(row);
  },
  beforeUnmount(row) {
    const state = rows.get(row);
    if (!state) return;
    state.observer?.disconnect();
    row.removeEventListener("focusin", state.onFocusin);
    row.removeEventListener("keydown", state.onKeydown);
    rows.delete(row);
  },
};
