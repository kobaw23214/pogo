/**
 * Following the end of a conversation, and telling its own scrolls apart from
 * the reader's (walkthrough 29, 2026-11-15).
 *
 * The page follows the end by setting the scroller's scrollTop to the bottom.
 * The browser reports that move a frame later, as a scroll event like any
 * other, and the page used to read every scroll event the same way: "how far
 * from the bottom is the reader now?" Content that grows in two steps (a card
 * 38px tall, then 110px more a moment later) was followed after the first
 * step; by the time that scroll's event arrived the second step had landed,
 * the page was 110px from the bottom, and it concluded the reader had left.
 * Nobody had touched the scroll bar. A card rising above the composer, the
 * last lines of a long conversation taking their real height — nothing was
 * followed after that.
 *
 * The browser moves the scroller by itself too. Every message sent shows the
 * line being sent above the composer for a moment (143px), the column gets
 * that much shorter, and scroll anchoring moves the scroller down a few
 * pixels to keep what is on screen in place. Its scroll event can arrive
 * before the page has followed the shorter column, 137px from the bottom: the
 * pill back to the end flashed on every message, and when the page turned
 * following back on as the message landed, another such step a moment later
 * left it off for good — the card asking for a confirmation rose 380px below
 * the fold (the full e2e of bc9690bd, and one run in six in a probe).
 *
 * So every scroll that follows the end goes through followEnd, which notes
 * where it put the scroller, and a scroll event that finds the scroller there
 * or further down is not the reader leaving (stillFollowing): a reader leaves
 * the end upwards. If the end has moved on since, the page follows it again.
 * Anything that moved the scroller up — a wheel, a drag, a key, focus carried
 * up the page, a jump to a search hit, the browser clamping it to shorter
 * content — leaves it above, and the page's usual rule decides.
 *
 * Vue-free and unit tested.
 */

/** What a scroller has to say about itself; an HTMLElement is one. */
export interface FollowScroller {
  scrollTop: number;
  readonly scrollHeight: number;
  readonly clientHeight: number;
}

const followed = new WeakMap<FollowScroller, number>();

/** Scroll to the end, and remember that this is where following put it. */
export function followEnd(scroller: FollowScroller): void {
  scroller.scrollTop = scroller.scrollHeight;
  // Where the browser actually put it: the bottom, clamped.
  followed.set(scroller, scroller.scrollTop);
}

/**
 * Whether nothing has moved the scroller up from where following last put
 * it, so the scroll event now is following's own, or the browser's own step
 * down as the column changed under it.
 */
export function stillFollowing(scroller: FollowScroller): boolean {
  const at = followed.get(scroller);
  return at !== undefined && scroller.scrollTop > at - 1;
}

/** How far the end is below what can be seen. */
export function gapBelow(scroller: FollowScroller): number {
  return scroller.scrollHeight - scroller.scrollTop - scroller.clientHeight;
}
