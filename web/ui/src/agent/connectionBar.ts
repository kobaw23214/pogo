/**
 * When the connection bar shows, and what it says (board 17), as plain rules
 * a clock drives, so they can be tested without a page.
 *
 *   reconnecting   the stream dropped more than GRACE_MS ago
 *   long           … and has been down for LONG_MS
 *   refused        the server turned the reconnects away for good
 *   back           connected again after the bar was shown, for BACK_MS
 *   none           otherwise: connected, a blip, a deliberate session switch,
 *                  no conversation open, or nothing connected yet at all
 */
export type ConnectionBarState = "none" | "reconnecting" | "long" | "refused" | "back";

export const GRACE_MS = 1500;
export const LONG_MS = 30_000;
export const BACK_MS = 2000;

export interface ConnectionInput {
  connected: boolean;
  /** The stream is moving to another session: a gap on purpose. */
  switching: boolean;
  /** A conversation is open, so the stream is meant to be connected. */
  attached: boolean;
  /** The server refused the reconnects. */
  gaveUp: boolean;
}

export function createConnectionBar(connectedAtStart: boolean) {
  let everConnected = connectedAtStart;
  let downSince: number | null = null;
  let backUntil = 0;
  const showing = (now: number) => downSince !== null && now - downSince >= GRACE_MS;

  return {
    /** The inputs changed at `now`. */
    update(input: ConnectionInput, now: number) {
      if (!input.attached) {
        downSince = null;
        backUntil = 0;
        return;
      }
      if (input.connected) {
        if (showing(now)) backUntil = now + BACK_MS;
        everConnected = true;
        downSince = null;
        return;
      }
      if (input.switching || !everConnected) return;
      downSince ??= now;
    },
    /** What the bar shows at `now`. */
    state(input: ConnectionInput, now: number): ConnectionBarState {
      if (!input.attached) return "none";
      if (input.connected) return now < backUntil ? "back" : "none";
      if (input.gaveUp) return "refused";
      if (!showing(now)) return "none";
      return now - downSince! >= LONG_MS ? "long" : "reconnecting";
    },
    /** Whether the clock has to keep ticking for the state to move on. */
    ticking(input: ConnectionInput, now: number): boolean {
      return input.attached && (input.connected ? now < backUntil : downSince !== null);
    },
  };
}
