import type { Exchange } from "./exchanges";

// A question that has only just been sent from this page (board 32: it rises
// from the box it was typed in). The page draws the bubble before the server
// has the message, and the server's copy takes its place (Message.local):
// the two are one element, keyed by the bubble, with one entrance.

/** How long after it was sent a question still counts as sent just now. */
export const SENT_JUST_NOW_MS = 2000;

/**
 * Which element a turn is drawn in. A question sent from this page keeps the
 * bubble's key (an inbox or client id, unique on its own) when the server's
 * copy takes over, and also when its conversation gets its id: a first
 * message is drawn on the new-conversation page, which shows no conversation
 * yet, and the id comes with the conversation's first snapshot. Every other
 * turn is its exchange in the conversation shown (ids like u1 repeat from one
 * conversation to the next).
 */
export function turnKey(ex: Pick<Exchange, "id" | "user">, sessionId: string | null): string {
  const local = ex.user?.local;
  return local ? `sent:${local.key}` : `${sessionId ?? "unbound"}:${ex.id}`;
}

/**
 * Whether the turn's question rises in. One sent from this page does for the
 * moment after it was sent, timed on this page's clock: from the bubble, while
 * its run has not started (an idle conversation's last exchange reads finished
 * until then), and on through the server's copy whatever that copy's own
 * clock says, so the class is never taken off and put back while the element
 * lives, which would play it again. Any other question rises only as the newest
 * turn, running, sent just now: a conversation opened mid-run, or a turn drawn
 * again as it scrolls into reach, was not sent now and does not move.
 */
export function justSent(ex: Pick<Exchange, "finished" | "user">, index: number, latest: number, now: number): boolean {
  const local = ex.user?.local;
  if (local) return Math.abs(now - local.sentAt) < SENT_JUST_NOW_MS;
  return index === latest && !ex.finished && ex.user?.ts !== undefined && Math.abs(now - ex.user.ts) < SENT_JUST_NOW_MS;
}
