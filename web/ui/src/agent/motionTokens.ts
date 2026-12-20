// The motion tokens, for the scripts that move things themselves.
//
// The stylesheet has them as custom properties (styles/_tokens.scss): three
// durations and one curve, and what leaves goes one step faster than what
// arrives. An element.animate() call cannot read a custom property as a
// number, so a script that slides or folds something takes the same values
// from here — the fold (foldMotion.ts), the slide between the assistant and a
// conversation (modeSlideMotion.ts), the sidebar (page/useDock.ts). They used
// to be written out again in each of those files; motionTokens.test.ts holds
// this file to the stylesheet, so there is one set of numbers and it cannot
// drift apart.

/** Hover, press, tick, icon swap, menus, tooltips. */
export const MOTION_FAST_MS = 120;
/** Cards, dialogs and toasts arriving; panels and folds leaving. */
export const MOTION_MID_MS = 180;
/** Panels and folds arriving: the things that change layout. */
export const MOTION_SLOW_MS = 240;
/** The one curve: quick off the mark, settled at the end, never a bounce. */
export const MOTION_EASE = "cubic-bezier(0.2, 0, 0.38, 0.9)";

// Two things travel as far as the window is wide, and only scripts move them:
// the browser going immersive and coming back (immersiveMotion.ts, and the
// browser pane that follows it), and the floating conversation folding away
// into its pill (floatingChatMotion.ts). They take longer than a panel and
// settle on a longer tail. Their numbers were written out in each of those
// files; here they have names, and the stylesheet has them too.

/** A surface the size of the window arriving, and leaving. */
export const MOTION_STAGE_IN_MS = 420;
export const MOTION_STAGE_OUT_MS = 340;
/** The floating conversation unfolding from its pill, and folding away. */
export const MOTION_FLOAT_IN_MS = 260;
export const MOTION_FLOAT_OUT_MS = 220;
/** The second curve, for those two: off at once, a long settle. */
export const MOTION_STAGE_EASE = "cubic-bezier(0.22, 1, 0.36, 1)";
