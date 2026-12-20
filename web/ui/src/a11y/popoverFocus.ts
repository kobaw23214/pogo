import { nextTick, onBeforeUnmount, watch, type Ref } from "vue";

/**
 * A popover opened from the keyboard (ui-details 45).
 *
 *   const expanded = ref(false);
 *   usePopoverFocus(expanded, ".background-access-popover");
 *   <el-popover v-model:visible="expanded" popper-class="background-access-popover">…
 *
 * Element Plus opens a popover on Enter or Space but leaves focus on the
 * button, and the popover is drawn at the end of the page, so Tab never
 * reaches it; Esc inside it does nothing; closed while focus is in it, focus
 * falls to the page body. With this:
 *  - opened from the keyboard, focus goes to the popover's first control (or
 *    the popover itself, so what it says is read);
 *  - Esc inside it closes it, and so does Esc on the button that opened it
 *    (where focus is when it was opened with the pointer);
 *  - Tab past its last control closes it and goes on from the button, and
 *    Shift+Tab before its first goes back to the button;
 *  - however it closes, focus that was inside it goes back to the button.
 * Opened with the mouse, focus stays where it was, as before.
 */

/** Where Tab leaves an open popover: at = the control focus is on (-1: the popover itself). */
export function popoverTabExit(at: number, count: number, backwards: boolean): "before" | "after" | null {
  if (backwards) return at <= 0 ? "before" : null;
  if (at < 0) return count ? null : "after";
  return at >= count - 1 ? "after" : null;
}

const TABBABLE = [
  "a[href]",
  "button:not([disabled])",
  "input:not([disabled]):not([type=hidden])",
  "select:not([disabled])",
  "textarea:not([disabled])",
  "[contenteditable=true]",
  '[tabindex]:not([tabindex="-1"])',
].join(",");

function shown(el: Element): boolean {
  const box = el.getBoundingClientRect();
  if (box.width < 1 || box.height < 1) return false;
  const style = getComputedStyle(el);
  return style.visibility !== "hidden" && style.display !== "none" && !el.closest("[inert]");
}

function tabbablesIn(root: ParentNode): HTMLElement[] {
  return [...root.querySelectorAll<HTMLElement>(TABBABLE)].filter(shown);
}

/** The next control after `from` in the page's Tab order, outside any popover. */
function focusAfter(from: HTMLElement) {
  const all = tabbablesIn(document).filter((el) => el === from || !el.closest(".el-popper"));
  const next = all[all.indexOf(from) + 1];
  (next ?? from).focus({ preventScroll: false });
}

// Whether the last thing the person did was a key (Enter, Space) or the pointer.
let keyboard = false;
let tracking = false;
function track() {
  if (tracking || typeof document === "undefined") return;
  tracking = true;
  document.addEventListener("keydown", (event) => { if (event.key === "Enter" || event.key === " ") keyboard = true; }, true);
  document.addEventListener("pointerdown", () => { keyboard = false; }, true);
}

export function usePopoverFocus(open: Ref<boolean>, popperSelector: string): void {
  if (typeof document === "undefined") return;
  track();
  let opener: HTMLElement | null = null;
  let leaving: "before" | "after" | null = null;
  const popper = () => [...document.querySelectorAll<HTMLElement>(popperSelector)].find(shown) ?? null;

  function onKeydown(event: KeyboardEvent) {
    const box = popper();
    if (!box || !(event.target instanceof Node)) return;
    const inside = box.contains(event.target);
    // Opened with the pointer, focus is still on the button that opened it (or
    // nowhere, where a browser does not focus a clicked button). Esc closes
    // the popover from there too, as it closes every menu: the skin menu used
    // to stay open until something else was clicked.
    const atOpener = event.target === document.body || !!opener?.contains(event.target);
    if (event.key === "Escape" && (inside || atOpener)) {
      event.preventDefault();
      event.stopPropagation();
      leaving = "before";
      open.value = false;
      return;
    }
    if (!inside) return;
    if (event.key !== "Tab" || event.altKey || event.ctrlKey || event.metaKey) return;
    const items = tabbablesIn(box);
    const exit = popoverTabExit(items.indexOf(event.target as HTMLElement), items.length, event.shiftKey);
    if (!exit) return;
    event.preventDefault();
    leaving = exit;
    open.value = false;
  }

  function enter(tries = 0) {
    const box = popper();
    if (!box) {
      // Drawn after a delay (show-after) or on the next frame.
      if (tries < 30 && open.value) requestAnimationFrame(() => enter(tries + 1));
      return;
    }
    const first = tabbablesIn(box)[0];
    if (first) { first.focus({ preventScroll: true }); return; }
    if (!box.hasAttribute("tabindex")) box.setAttribute("tabindex", "-1");
    box.focus({ preventScroll: true });
  }

  watch(open, (isOpen) => {
    if (isOpen) {
      const active = document.activeElement;
      opener = active instanceof HTMLElement && active !== document.body ? active : null;
      leaving = null;
      document.addEventListener("keydown", onKeydown, true);
      if (keyboard && opener) void nextTick(() => enter());
      return;
    }
    document.removeEventListener("keydown", onKeydown, true);
    const from = opener, how = leaving, active = document.activeElement;
    opener = null;
    leaving = null;
    if (!from?.isConnected) return;
    const inside = !!active && active !== document.body && !!popper()?.contains(active);
    // Focus inside engages Element Plus's own trap, which hands focus back to
    // the button when it lets go: going on past the button waits for that.
    if (how === "after") void nextTick(() => requestAnimationFrame(() => focusAfter(from)));
    else if (how === "before" || inside || (keyboard && (!active || active === document.body))) from.focus({ preventScroll: true });
  });

  onBeforeUnmount(() => document.removeEventListener("keydown", onKeydown, true));
}
