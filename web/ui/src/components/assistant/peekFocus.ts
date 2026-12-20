// Where the keyboard goes when the session panel beside the assistant
// conversation opens and closes (ui-details 28, 45). The panel takes the place
// of the session list, so the row that opened it is gone when it opens, and
// the panel is gone when it closes: without this, focus falls to the page.
// Opening puts focus on the panel's way back; closing returns it to the row of
// the session that was open.

import { reactive } from "vue";

let returnTo: string | null = null;

/** The session list's filter, by Agent: the column is rebuilt each time the
 * session panel gives it back, and the choice should not reset then. */
export const filterChoice = reactive(new Map<string, "active" | "all">());

/** The panel is closing on this session: its row should take focus back. */
export function rememberPeekClosed(sessionId: string): void {
  returnTo = sessionId;
}

/** The session whose row should take focus, once: null when none is owed. */
export function takePeekReturn(): string | null {
  const id = returnTo;
  returnTo = null;
  return id;
}

/** Whether focus is nowhere in particular: the page itself, or nothing. */
export function focusIsLost(): boolean {
  if (typeof document === "undefined") return false;
  const active = document.activeElement;
  return !active || active === document.body || !active.isConnected;
}

/**
 * Whether the session list is open as a sheet, by Agent. On a narrow window
 * the list is not beside the conversation: a strip opens it over the page
 * (ui-details 13). Kept here so that coming back from a session shows the
 * list again, the way back buttons go.
 */
export const sheetOpenFor = reactive(new Map<string, boolean>());
