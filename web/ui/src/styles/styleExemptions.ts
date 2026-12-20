/**
 * The files the token rules (styleRules.ts) do not hold yet, each with the
 * reason — so the list reads as work to do, not as a place to hide. Paths are
 * relative to src/. Removing an entry is how a file is declared clean; the
 * guard then keeps it that way.
 */
export const STYLE_EXEMPT: Readonly<Record<string, string>> = {
  // The landing page and the login card are a design of their own — their own
  // palette, serif display type, and drawings of the product at a fraction of
  // its size, where 8px is the drawing's scale and not a label. ui-details 43
  // redoes the login form's fields and leaves the rest alone.
  "components/studio/studioLanding.css": "the landing page: its own design, with miniature drawings of the UI",
  "components/studio/studioOpening.css": "the landing page's opening animation",
  "components/studio/studioStory.css": "the landing page's scenes",
  "components/studio/studioLogin.css": "the login card (ui-details 43)",

  // The number inside the ring is SVG text, sized in the ring's 36-unit
  // viewBox, not in CSS pixels. ui-details 26 moves it out of the ring.
  "components/TaskContextRing.vue": "SVG text in viewBox units (ui-details 26)",
};
