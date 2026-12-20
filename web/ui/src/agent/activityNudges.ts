import type { ActivityNudge } from "./activityStream";

// The page has one activity stream (useBoot opens it: a browser allows few
// connections to one address, and streams hold theirs). What else on the page
// wants to hear of a kind of nudge asks here instead of opening another.

type Listener = (nudge: ActivityNudge) => void;
const listeners = new Set<Listener>();

/** Hands a nudge of the page's stream to whoever asked for them. */
export function publishActivityNudge(nudge: ActivityNudge): void {
  for (const listener of [...listeners]) listener(nudge);
}

/** Hears every nudge until the answer is called. */
export function observeActivityNudges(listener: Listener): () => void {
  listeners.add(listener);
  return () => { listeners.delete(listener); };
}
