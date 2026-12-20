// The turn rail's ticks (ui-details 31): a short stack of lines at the right
// edge of a conversation, one per place to jump to, the current one longer.
//
// A stack has room for only so many lines — eight pixels each. A conversation
// with more turns than that draws one line per run of turns instead, so the
// stack stays the same height and still shows where in the whole conversation
// the reader is: with 200 turns and room for 40, each line stands for five,
// and the long line is the run that holds the current turn. The list the
// stack opens into always has every turn.

export interface RailTicks {
  /** How many lines to draw. */
  count: number;
  /** Which of them is the current one; -1 when no turn is current yet. */
  current: number;
}

/** At the end, even a short last answer is current before its question reaches the viewport's top. */
export function railCurrentEntry(entries: number, inView: number, atEnd: boolean): number {
  if (entries <= 0) return -1;
  return atEnd ? entries - 1 : inView;
}

/** The lines for `entries` places when at most `cap` fit, with the `active` entry's line marked. */
export function railTicks(entries: number, cap: number, active: number): RailTicks {
  if (entries <= 0 || cap <= 0) return { count: 0, current: -1 };
  const count = Math.min(entries, Math.floor(cap));
  if (active < 0) return { count, current: -1 };
  const at = Math.min(active, entries - 1);
  return { count, current: count === entries ? at : Math.min(count - 1, Math.floor((at * count) / entries)) };
}

/** How many lines fit a rail this tall: 2px a line, 8px between, a margin above and below; between 8 and 40. */
export function railTickCap(heightPx: number): number {
  return Math.max(8, Math.min(40, Math.floor((heightPx - 48) / 10)));
}
