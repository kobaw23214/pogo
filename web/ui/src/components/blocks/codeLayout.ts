/**
 * Two small rules of a code block's layout (ui-details 06), kept out of the
 * component so they can be read and tested by themselves.
 */

/** A snippet this short is read at a glance; numbering its lines is noise. */
export const UNNUMBERED_UP_TO = 5;

/**
 * Whether a code block shows line numbers.
 *
 * Asked for is not enough: five lines or fewer go without. The exceptions are
 * the two cases where the number is information rather than decoration — an
 * excerpt that does not start at line 1 (the number is where it sits in the
 * file), and a block with a highlighted range (the number is what a citation
 * pointed at).
 */
export function showLineNumbers(block: { asked: boolean; rows: number; startLine: number; highlighted: boolean }): boolean {
  if (!block.asked) return false;
  return block.rows > UNNUMBERED_UP_TO || block.startLine !== 1 || block.highlighted;
}

/**
 * How many whole lines a folded block shows.
 *
 * Callers still say how tall a folded block may be in pixels, a number that
 * dates from when code was set 12px on an 18.6px line with 8px of padding.
 * Reading it on that scale keeps every caller showing the same number of
 * lines it always did, now that a line is 20px: 140 is seven lines, 420 is
 * twenty-two. Never fewer than three — a fold that hides almost everything
 * is not a preview.
 */
export function collapsedRows(collapsedHeight: number): number {
  return Math.max(3, Math.round((collapsedHeight - 16) / 18.6));
}
