/**
 * The page's areas, and F6 between them (ui-details 45).
 *
 * A page marks its areas — the sidebar, the conversation, the composer, the
 * side panel — with data-region="name". F6 moves focus to the next area and
 * Shift+F6 to the one before, landing where focus last was in that area, or
 * on what the area names as its way in — an element marked data-region-entry,
 * or a selector given as the area's own data-region-entry — or on its first
 * control. Areas may nest (the composer inside the conversation's main): the
 * area focus is in is the innermost one. Inside an area Tab and the arrows do what they always did; F6 is
 * how to cross a long one without walking it.
 *
 * An open modal dialog holds focus: F6 does nothing there.
 *
 * Coming back from a layer. A dialog, menu or popover gives focus back to the
 * control that opened it — unless that control is gone by then: a row's "更多"
 * shown only while the row has focus, a row that was just deleted. Focus would
 * fall to the page body and the next Tab would start from the top. When a key
 * closes a layer and focus is left nowhere, it is put on what was last focused
 * outside the layer and is still there — the row, when its button is gone —
 * or else on that area's way in.
 */

export const REGION_ATTR = "data-region";
export const REGION_ENTRY_ATTR = "data-region-entry";

/** The area F6 goes to, given how many there are and which one focus is in (-1: none). */
export function nextRegionIndex(count: number, current: number, backwards: boolean): number {
  if (count <= 0) return -1;
  if (current < 0) return backwards ? count - 1 : 0;
  return (current + (backwards ? -1 : 1) + count) % count;
}

/** Whether a key press is F6 or Shift+F6 and nothing else. */
export function isRegionKey(event: Pick<KeyboardEvent, "key" | "altKey" | "ctrlKey" | "metaKey">): boolean {
  return event.key === "F6" && !event.altKey && !event.ctrlKey && !event.metaKey;
}

// ── In the page ───────────────────────────────────────────────────────────────

const TABBABLE = [
  "a[href]",
  "button:not([disabled])",
  "input:not([disabled]):not([type=hidden])",
  "select:not([disabled])",
  "textarea:not([disabled])",
  "[contenteditable=true]",
  '[tabindex]:not([tabindex="-1"])',
].join(",");

function visible(el: Element): boolean {
  const box = el.getBoundingClientRect();
  if (box.width < 1 || box.height < 1) return false;
  const style = getComputedStyle(el);
  return style.visibility !== "hidden" && style.display !== "none" && !el.closest("[inert],[aria-hidden=true]");
}

function focusable(el: Element | null | undefined): el is HTMLElement {
  return !!el && el instanceof HTMLElement && el.isConnected && visible(el) && (el.matches(TABBABLE) || el.tabIndex >= 0 || el.hasAttribute(REGION_ATTR));
}

/** How many of an area's last focused controls are kept. */
export const REMEMBERED = 4;

/** Puts what was just focused first in an area's short memory, once. */
export function remember<T>(list: readonly T[], item: T, max = REMEMBERED): T[] {
  return [item, ...list.filter((other) => other !== item)].slice(0, max);
}

/**
 * Where focus last was in each area, most recent first, to come back to. A
 * few rather than one: the last may be gone (a button shown on hover or
 * focus), and the one before it is the next best place.
 */
const lastFocus = new WeakMap<Element, HTMLElement[]>();

function regionsOf(doc: Document): HTMLElement[] {
  return [...doc.querySelectorAll<HTMLElement>(`[${REGION_ATTR}]`)].filter(visible);
}

/** A modal dialog is open and focus is in it: it keeps the keys. */
function inModal(el: Element | null): boolean {
  return !!el?.closest('[aria-modal="true"], dialog[open], .el-overlay');
}

function entryOf(region: HTMLElement): Element | null {
  const named = region.getAttribute(REGION_ENTRY_ATTR);
  if (named) {
    try {
      const found = [...region.querySelectorAll(named)].find(focusable);
      if (found) return found;
    } catch {
      // not a selector: fall through to a marked element
    }
  }
  return region.querySelector(`[${REGION_ENTRY_ATTR}]:not([${REGION_ATTR}])`);
}

/**
 * Puts focus on the first control inside a container that can take it; false
 * when there is none (yet). For a surface that opens beside what opened it —
 * a side panel — rather than over the page.
 */
export function focusInto(container: HTMLElement): boolean {
  const target = [...container.querySelectorAll<HTMLElement>(TABBABLE)].find(focusable);
  if (!target) return false;
  target.focus({ preventScroll: true });
  return true;
}

const NATIVELY_FOCUSABLE = "input, textarea, select, button, a[href], [contenteditable=true]";

/**
 * Marks a heading or an area focusWhenReady put focus on. Focus is there
 * after a step that took its place away — signing in, a page drawn without a
 * reload — for the reader to hear where they are and for the next Tab to start
 * from; it is not a thing to press, so styles/_a11y.scss draws no ring on it
 * (walk of 2026-11-15, item 1: an orange box on "My Agents" every morning).
 * The mark goes when focus leaves, so a key that brings focus back to it —
 * the skip link, F6 — draws the ring as it always did.
 */
export const PLACED_ATTR = "data-focus-placed";

/** focusWhenReady calls still waiting for their place to be drawn. */
let waitingForPlace = 0;

/**
 * Whether a step has said where focus goes next and is waiting for that place
 * to be drawn (focusWhenReady). A surface that hands focus back as it closes
 * leaves it to that step: on a phone, a copy made from the drawer goes on in
 * its box, not on the button that opened the drawer (the 11-16 recheck, N7).
 */
export function focusOnItsWay(): boolean {
  return waitingForPlace > 0;
}

/**
 * Focus for a page that is still being drawn. A step that moves to another
 * page without reloading it (creating an Agent and entering its chat,
 * signing in) takes away the control that had focus, and focus would be left
 * on the page. The first of the selectors that matches something on show
 * takes it as soon as one does, unless focus has gone somewhere else in the
 * meantime. A heading or an area is made focusable for it, as the skip link
 * does. Gives up after `ms`.
 */
export function focusWhenReady(selectors: string | readonly string[], ms = 6000, page?: Document): void {
  // Only in a page: without one (a test rendering on the server) there is nothing to focus.
  const doc = page ?? (typeof document === "undefined" ? undefined : document);
  if (!doc) return;
  const list = typeof selectors === "string" ? [selectors] : selectors;
  const from = doc.activeElement;
  const end = Date.now() + ms;
  waitingForPlace++;
  let waiting = true;
  const settle = () => {
    if (waiting) waitingForPlace--;
    waiting = false;
  };
  const tick = () => {
    const target = list.flatMap((selector) => [...doc.querySelectorAll<HTMLElement>(selector)]).find(visible);
    if (!target) {
      if (Date.now() < end) setTimeout(tick, 100);
      else settle();
      return;
    }
    settle();
    const active = doc.activeElement;
    if (active && active !== doc.body && active !== from && active.isConnected) return; // the person is somewhere already
    const placed = target.tabIndex < 0 && !target.matches(NATIVELY_FOCUSABLE);
    if (placed) {
      target.setAttribute("tabindex", "-1");
      target.setAttribute(PLACED_ATTR, "");
      target.addEventListener("blur", () => target.removeAttribute(PLACED_ATTR), { once: true });
    }
    target.focus({ preventScroll: true });
    // It did not take focus: nothing to leave, so no mark either.
    if (placed && doc.activeElement !== target) target.removeAttribute(PLACED_ATTR);
  };
  setTimeout(tick, 0);
}

function enter(region: HTMLElement) {
  const remembered = (lastFocus.get(region) ?? []).find((el) => focusable(el) && region.contains(el));
  const entry = entryOf(region);
  const target =
    remembered ??
    (focusable(entry) ? entry : null) ??
    [...region.querySelectorAll<HTMLElement>(TABBABLE)].find(focusable) ??
    null;
  if (target) {
    target.focus();
    return;
  }
  // Nothing to press in it (a conversation still empty): the area itself,
  // which says what it is.
  if (!region.hasAttribute("tabindex")) region.setAttribute("tabindex", "-1");
  region.focus();
}

/** Dialogs, menus and popovers: surfaces drawn over the page that take focus. */
const LAYER = '[role=dialog], dialog[open], .el-overlay, .el-message-box, [role=menu], [role=listbox], .el-popper';
const MODAL = '[aria-modal="true"], dialog[open], .el-overlay';
const RETURN_CHECKS_MS = [150, 450, 900];

/** What was last focused outside any layer, and the area it was in. */
let outside: { el: HTMLElement; region: HTMLElement | null } | null = null;

function giveBack(doc: Document, back: { el: HTMLElement; region: HTMLElement | null }) {
  const active = doc.activeElement;
  if (active && active !== doc.body) return; // focus is somewhere: nothing to mend
  if ([...doc.querySelectorAll(MODAL)].some(visible)) return; // a dialog is still up
  if (focusable(back.el)) { back.el.focus({ preventScroll: true }); return; }
  if (back.region?.isConnected && visible(back.region)) enter(back.region);
}

let installed = false;

/** Listens for F6 and remembers focus per area. Once per page. */
export function installRegionKeys(doc: Document = document): void {
  if (installed) return;
  installed = true;
  doc.addEventListener("focusin", (event) => {
    const target = event.target;
    if (!(target instanceof HTMLElement)) return;
    // Remembered for the innermost area only: F6 into the conversation
    // must not land back in the composer nested in it.
    const region = target.closest(`[${REGION_ATTR}]`);
    if (region && target !== region) lastFocus.set(region, remember(lastFocus.get(region) ?? [], target));
    if (!target.closest(LAYER)) outside = { el: target, region: region instanceof HTMLElement ? region : null };
  });
  // A key that may close a layer, pressed inside one: afterwards, if focus is
  // left nowhere, give it back (see the top of this file). Checked a few times
  // because a dialog lets go of focus only when its leaving transition ends.
  doc.addEventListener("keydown", (event) => {
    if (event.key !== "Escape" && event.key !== "Enter" && event.key !== " ") return;
    if (!doc.activeElement?.closest(LAYER)) return;
    const back = outside;
    if (!back) return;
    for (const ms of RETURN_CHECKS_MS) globalThis.setTimeout(() => giveBack(doc, back), ms);
  }, true);
  doc.addEventListener("keydown", (event) => {
    if (!isRegionKey(event) || inModal(doc.activeElement)) return;
    const regions = regionsOf(doc);
    if (!regions.length) return;
    const inside = doc.activeElement?.closest(`[${REGION_ATTR}]`);
    const current = inside ? regions.indexOf(inside as HTMLElement) : -1;
    const next = regions[nextRegionIndex(regions.length, current, event.shiftKey)];
    if (!next) return;
    event.preventDefault();
    enter(next);
  });
}
