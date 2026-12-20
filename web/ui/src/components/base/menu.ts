import { shallowRef, watch, type Component, type Ref, type ShallowRef } from "vue";

/**
 * What a menu is made of, and the decisions about it that need no DOM: which
 * row takes focus when it opens, where it goes on screen, and which element
 * it is drawn in.
 */

export interface PgMenuItem {
  /** What `select` reports. Unique within the menu. */
  key: string;
  label: string;
  /** Drawn at 16px in the row's text colour unless the icon sets its own. */
  icon?: Component;
  /** A note at the row's right edge ("Context 200K"): the row is 40 high. */
  hint?: string;
  /** A sentence under the label: the row is 56 high. */
  description?: string;
  /**
   * Present on the rows of a choice. true draws the tick; false keeps the
   * tick's place empty so the labels of a set line up.
   */
  checked?: boolean;
  /** A destructive action: red text. Put a separator before it. */
  danger?: boolean;
  disabled?: boolean;
}

export interface PgMenuSeparator {
  separator: true;
}

/** A small label over a group of rows. */
export interface PgMenuHeading {
  heading: string;
}

export type PgMenuEntry = PgMenuItem | PgMenuSeparator | PgMenuHeading;

export const isMenuItem = (entry: PgMenuEntry): entry is PgMenuItem => "key" in entry;

/** The rows a keyboard can land on, in order. */
export function menuItems(entries: readonly PgMenuEntry[]): PgMenuItem[] {
  return entries.filter(isMenuItem);
}

/**
 * The row focus starts on (ui-details 22: "focus is on the current item when
 * it opens"): the ticked one if there is one, otherwise the first that is not
 * disabled — or the last, when the menu was opened with the up arrow. -1 when
 * every row is disabled.
 *
 * "The current item" is a choice's: a menu whose rows are the choice opens on
 * what is chosen. A menu that begins with things to do is a list of actions,
 * whatever it carries further down, and opens at its top. The phone's 添加
 * menu holds the model and when-to-ask lists under its actions; opening on
 * the ticked model scrolled 选择文件, what the menu is for, out of sight.
 */
export function openingIndex(items: readonly PgMenuItem[], from: "first" | "last" = "first"): number {
  const usable = (item: PgMenuItem) => !item.disabled;
  const choice = items.length > 0 && items[0].checked !== undefined;
  const ticked = choice ? items.findIndex((item) => item.checked === true && usable(item)) : -1;
  if (ticked >= 0) return ticked;
  if (from === "last") {
    for (let index = items.length - 1; index >= 0; index--) if (usable(items[index])) return index;
    return -1;
  }
  return items.findIndex(usable);
}

/** A row of a choice is a radio (or a checkbox, in a multiple choice); any other row is an action. */
export function menuItemRole(item: PgMenuItem, selection: "single" | "multiple"): "menuitem" | "menuitemradio" | "menuitemcheckbox" {
  if (item.checked === undefined) return "menuitem";
  return selection === "multiple" ? "menuitemcheckbox" : "menuitemradio";
}

/**
 * Whether the trigger has left the place the menu was put against. The menu
 * is fixed to the window, so a scroll that carries its trigger away closes
 * it; a scroll that leaves the trigger where it was keeps it open: another
 * part of the page scrolling (the conversation following an answer), or a
 * scroll the browser reports a frame after the menu opened for a jump made
 * before it (a list cut short by a view switch, its scroll pulled back to 0).
 */
export function triggerMoved(placed: { left: number; top: number }, now: { left: number; top: number }, slack = 1): boolean {
  return Math.abs(now.left - placed.left) > slack || Math.abs(now.top - placed.top) > slack;
}

/**
 * Where an open menu is drawn: inside the open <dialog> its trigger is in, or
 * the page's body. A dialog opened with showModal() sits in the browser's top
 * layer, above any z-index, and makes the rest of the page inert: a menu left
 * in the body opened behind it, and could be neither seen nor clicked (the
 * new Agent dialog's 更多, 12-04). Inside the dialog it still measures and
 * places itself against the window: it is fixed, and the dialog has no
 * transform once its entrance has run.
 */
export function menuHost(trigger: Pick<Element, "closest"> | null | undefined): Element | "body" {
  return trigger?.closest("dialog[open]") ?? "body";
}

/**
 * The element a menu is drawn in (menuHost), decided the moment it opens —
 * from its trigger or from the parent's v-model, and before it renders, so
 * its first frame is already where it can be seen — and kept until it opens
 * again, so a menu fading out is not carried off.
 */
export function useMenuHost(open: Ref<boolean>, trigger: () => Pick<Element, "closest"> | null | undefined): Readonly<ShallowRef<Element | "body">> {
  // Shallow: a DOM element wrapped in a reactive proxy is no place to insert nodes into.
  const host = shallowRef<Element | "body">("body");
  watch(open, (now) => {
    if (now) host.value = menuHost(trigger());
  }, { flush: "sync" });
  return host;
}

export type MenuPlacement = "bottom-start" | "bottom-end" | "top-start" | "top-end";

export interface MenuBox {
  left: number;
  top: number;
  width: number;
  height: number;
}

/**
 * placeMenu puts the menu against its trigger: below it (or above), aligned to
 * its start or end edge, `gap` away. If the asked side has no room and the
 * other has, it flips; sideways it is slid to stay `margin` inside the
 * viewport. `origin` is the corner it grows from — the one touching the
 * trigger — for the opening scale.
 *
 * When neither side has room for it, it goes where there is more and is no
 * taller than that room (`maxHeight`; its rows scroll inside). It used to
 * keep its height and hang out of the window: the phone's 添加 menu, opened
 * from the middle of an empty conversation, had its top 16px above the screen.
 */
export function placeMenu(
  anchor: MenuBox,
  menu: { width: number; height: number },
  viewport: { width: number; height: number },
  placement: MenuPlacement = "bottom-start",
  gap = 4,
  margin = 8,
): { left: number; top: number; placement: MenuPlacement; origin: string; maxHeight?: number } {
  const [side, align] = placement.split("-") as ["bottom" | "top", "start" | "end"];
  const below = anchor.top + anchor.height + gap;
  const roomBelow = viewport.height - margin - below;
  const roomAbove = anchor.top - gap - margin;
  const fitsBelow = menu.height <= roomBelow;
  const fitsAbove = menu.height <= roomAbove;
  const cramped = !fitsBelow && !fitsAbove;
  const goesBelow = cramped
    ? (side === "bottom" ? roomBelow >= roomAbove : roomBelow > roomAbove)
    : side === "bottom" ? fitsBelow : !fitsAbove;
  const room = Math.max(0, Math.floor(goesBelow ? roomBelow : roomAbove));
  const height = cramped ? Math.min(menu.height, room) : menu.height;
  const wanted = align === "start" ? anchor.left : anchor.left + anchor.width - menu.width;
  const left = Math.round(Math.max(margin, Math.min(wanted, viewport.width - margin - menu.width)));
  return {
    left,
    top: Math.round(goesBelow ? below : anchor.top - gap - height),
    placement: `${goesBelow ? "bottom" : "top"}-${align}`,
    origin: `${goesBelow ? "top" : "bottom"} ${align === "start" ? "left" : "right"}`,
    ...(cramped ? { maxHeight: room } : {}),
  };
}
