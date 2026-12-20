/**
 * Arrow-key movement through a set of items, DOM-free.
 *
 * A menu, a segmented control and a tab list are the same thing to a
 * keyboard: one stop in the tab order, and the arrows move inside it. The
 * rule that makes them feel the same — skip what is disabled, wrap at the
 * ends, Home and End jump — lives here once, as plain functions, so it can be
 * tested without mounting anything.
 */

export type RovingMove = "next" | "prev" | "first" | "last";

/** How the items are laid out, which decides the arrows that move through them. */
export type RovingOrientation = "horizontal" | "vertical";

/** The move a key asks for, or null when the key is not a movement key. */
export function rovingMove(key: string, orientation: RovingOrientation): RovingMove | null {
  if (key === "Home") return "first";
  if (key === "End") return "last";
  if (orientation === "vertical") {
    if (key === "ArrowDown") return "next";
    if (key === "ArrowUp") return "prev";
    return null;
  }
  if (key === "ArrowRight") return "next";
  if (key === "ArrowLeft") return "prev";
  return null;
}

/**
 * The index a move lands on.
 *
 * Disabled items are stepped over, the ends wrap, and when nothing at all is
 * enabled the current index is returned unchanged — there is nowhere to go,
 * and -1 would send the caller's focus() to nothing.
 */
export function rovingIndex(count: number, current: number, move: RovingMove, enabled: (index: number) => boolean = () => true): number {
  if (count <= 0) return current;
  const step = move === "prev" || move === "last" ? -1 : 1;
  // "first" scans forward from before the start, "last" backward from past the
  // end; "next" and "prev" scan from where focus is.
  let index = move === "first" ? -1 : move === "last" ? count : current;
  for (let tried = 0; tried < count; tried++) {
    index = (index + step + count) % count;
    if (enabled(index)) return index;
  }
  return current;
}

/**
 * Type-ahead: the next enabled item, after the current one, whose label starts
 * with what was typed. Case and leading spaces are ignored. Returns -1 when
 * nothing matches, so the caller can leave focus where it is.
 */
export function typeaheadIndex(
  labels: readonly string[],
  current: number,
  typed: string,
  enabled: (index: number) => boolean = () => true,
): number {
  const needle = typed.trim().toLocaleLowerCase();
  if (!needle) return -1;
  const count = labels.length;
  for (let offset = 1; offset <= count; offset++) {
    const index = (current + offset + count) % count;
    if (enabled(index) && labels[index].trim().toLocaleLowerCase().startsWith(needle)) return index;
  }
  return -1;
}
