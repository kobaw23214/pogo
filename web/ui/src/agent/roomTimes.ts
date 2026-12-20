/**
 * Which send times a group conversation draws.
 *
 * Every message of a group conversation carried its send time above it, so a
 * minute of back-and-forth showed the same "今天 14:09" three times on one
 * screen. As in a chat, a run of messages now carries one time: a message
 * shows its own when it is the first on the page, when five minutes have
 * passed since the last time shown, or when the day has changed. The others
 * keep theirs for a pointer resting on the bubble, and for a screen reader.
 *
 * An ordinary conversation is not touched: there each request is minutes of
 * work apart from the next, and its time is how one finds it again.
 */
export const ROOM_TIME_GAP_MS = 5 * 60_000;

const day = (ts: number) => { const d = new Date(ts); return d.getFullYear() * 10_000 + d.getMonth() * 100 + d.getDate(); };

/**
 * The keys of the messages whose time is kept quiet. `stamps` are the
 * messages that would draw a time, in the order they are on the page; one
 * without a time draws none and does not count.
 */
export function quietRoomTimes<K>(stamps: readonly { key: K; ts?: number }[], gap = ROOM_TIME_GAP_MS): Set<K> {
  const quiet = new Set<K>();
  let shown: number | undefined;
  for (const { key, ts } of stamps) {
    if (ts === undefined || !Number.isFinite(ts) || ts <= 0) continue;
    // A clock that went backwards (a message merged in from another machine) starts a new run.
    if (shown !== undefined && ts >= shown && ts - shown < gap && day(ts) === day(shown)) quiet.add(key);
    else shown = ts;
  }
  return quiet;
}
