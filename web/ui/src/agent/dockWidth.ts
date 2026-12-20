// The right panel's width (ui-details 25). It is kept as a share of the room
// right of the sidebar rather than as pixels, so collapsing the sidebar or
// resizing the window keeps the split; it is remembered per Agent, because a
// workspace of spreadsheets and one of notes want different panels; and the
// conversation beside it is never squeezed under 480 — when it would be, the
// panel lies over the conversation instead of beside it.

/** The panel is never narrower than this, and never more than half the room. */
export const DOCK_MIN = 240;
export const DOCK_MAX_SHARE = 0.5;
const DOCK_MIN_SHARE = 0.15;
/** An even split until the user drags. */
export const DOCK_DEFAULT_SHARE = 0.5;
/** Beside the panel, the conversation keeps at least this. */
export const CHAT_MIN = 480;
/** One arrow press on the edge moves it this far. */
export const DOCK_KEY_STEP = 24;
/** At and under this window width the panel covers the screen (its own rule in DockArea). */
export const PHONE_MAX = 720;
export const DOCK_RAIL_WIDTH = 48;
/** An overlay no longer competes with the conversation for layout width.
 * Leave the workflow canvas room for a node and the tools beside it. */
const WORKFLOW_SHEET_MIN = 420;


const SHARED_KEY = "pogo:files-ratio";
/** Where an Agent's split is kept; without an Agent, the one every page shared before. */
export const dockShareKey = (agentId?: string | null) => (agentId ? `${SHARED_KEY}:${agentId}` : SHARED_KEY);

export const clampShare = (share: number) => Math.min(DOCK_MAX_SHARE, Math.max(DOCK_MIN_SHARE, share));

/**
 * The share to start from: this Agent's own, else the one remembered before
 * splits were kept per Agent, else the default.
 */
export function readDockShare(store: Pick<Storage, "getItem"> | undefined, agentId?: string | null): number {
  const read = (key: string) => {
    try { return Number(store?.getItem(key)); } catch { return NaN; }
  };
  const own = agentId ? read(dockShareKey(agentId)) : NaN;
  const shared = read(SHARED_KEY);
  return clampShare(own > 0 ? own : shared > 0 ? shared : DOCK_DEFAULT_SHARE);
}

/** The panel's pixels for a share of the room. */
export function dockPixels(share: number, room: number): number {
  return Math.round(Math.min(room * DOCK_MAX_SHARE, Math.max(DOCK_MIN, share * room)));
}

/** The share a width in pixels is, for a drag or a key press that set pixels. */
export function shareOf(pixels: number, room: number): number {
  return room > 0 ? clampShare(pixels / room) : DOCK_DEFAULT_SHARE;
}

/**
 * Whether the panel lies over the conversation: beside it, the conversation
 * would have less than 480. A phone-width window is not this case — there the
 * panel takes the whole screen.
 */
export function dockOverlays(room: number, pixels: number, windowWidth: number): boolean {
  return windowWidth > PHONE_MAX && room > 0 && room - pixels < CHAT_MIN;
}

export function dockResizeBounds(room: number, workflowOverlay = false) {
  const max = Math.max(0, Math.round(workflowOverlay ? room : room * DOCK_MAX_SHARE));
  return { min: Math.min(max, workflowOverlay ? WORKFLOW_SHEET_MIN + DOCK_RAIL_WIDTH : DOCK_MIN), max };
}

export function clampDockWidth(pixels: number, bounds: { min: number; max: number }) {
  return Math.round(Math.min(bounds.max, Math.max(bounds.min, pixels)));
}

/** What a key does to the width, in pixels; null for a key that is not the edge's. */
export function dockKeyMove(key: string, pixels: number, room: number, workflowOverlay = false): number | "reset" | null {
  const { min, max } = dockResizeBounds(room, workflowOverlay);
  switch (key) {
    // The panel is on the right: its edge moves left to widen it.
    case "ArrowLeft": return Math.min(max, pixels + DOCK_KEY_STEP);
    case "ArrowRight": return Math.max(min, pixels - DOCK_KEY_STEP);
    case "Home": return max;
    case "End": return min;
    case "Enter": return "reset";
    default: return null;
  }
}
