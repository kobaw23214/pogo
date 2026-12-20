// Less motion, for the scripts that move things themselves.
//
// The stylesheet has one rule for it (styles/_motion.scss): under
// prefers-reduced-motion every slide, rise, scale and loop goes and only a
// short fade stays. That rule cannot reach what a script does. A scroll a
// script asks to be "smooth" animates whatever `scroll-behavior` says, and an
// element.animate() call is not a CSS animation the rule's
// `animation-duration` would shorten. Those ask here.

/** Whether the reader has asked the system for less motion. */
export function prefersReducedMotion(): boolean {
  // Asked of globalThis, and called on it: a page's window is the same object, and matchMedia called detached throws.
  return typeof globalThis.matchMedia === "function" && globalThis.matchMedia("(prefers-reduced-motion: reduce)").matches;
}

/** How a scripted scroll should travel: smoothly, or at once when less motion was asked for. */
export function scrollMotion(): ScrollBehavior {
  return prefersReducedMotion() ? "auto" : "smooth";
}
