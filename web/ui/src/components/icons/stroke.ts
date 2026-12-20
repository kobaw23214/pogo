/**
 * The line every icon of the family is drawn with (docs/design/icons, board 02).
 *
 * 1.5 CSS pixels, whatever size the icon is shown at. The icons are drawn on a
 * 24 grid and shown at 14, 16 and 18 far more than at 24; while the stroke was
 * a number of grid units (1.75) it shrank with the icon — 1.02px at 14, 1.17
 * at 16, 1.31 at 18 — so small icons were thin, two icons of different sizes
 * in one row had two weights, and here and there an icon was drawn heavier by
 * hand to make up for it (2 for a 12px caret, 1.46 on a 20 grid). Now the
 * stroke does not scale: `vector-effect: non-scaling-stroke` on each shape,
 * and a width given in pixels.
 *
 * vector-effect is not inherited, so it goes on every stroked shape, not on
 * the <svg>. A filled mark (the three dots of "more", a caret, Stop) has no
 * stroke and is unaffected: it still scales with its icon, as a shape should.
 */
export const ICON_STROKE = 1.5;

/** What the <svg> of a line icon carries. */
export const LINE_ICON_ATTRS = {
  viewBox: "0 0 24 24",
  fill: "none",
  stroke: "currentColor",
  "stroke-width": ICON_STROKE,
  "stroke-linecap": "round",
  "stroke-linejoin": "round",
} as const;

/** What each stroked shape inside it carries. */
export const LINE_SHAPE_ATTRS = { "vector-effect": "non-scaling-stroke" } as const;

/** The same two, for an icon written as a string of markup (an iconify body). */
export const LINE_SHAPE_MARKUP = `fill="none" stroke="currentColor" stroke-width="${ICON_STROKE}" stroke-linecap="round" stroke-linejoin="round" vector-effect="non-scaling-stroke"`;
