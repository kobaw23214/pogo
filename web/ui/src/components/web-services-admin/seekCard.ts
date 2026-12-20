/** What of an element showing a card takes. */
export interface SoughtCard {
  setAttribute(name: string, value: string): void;
  classList: { add(name: string): void; remove(name: string): void };
  scrollIntoView?(options: { block: "start"; behavior: "auto" | "smooth" }): void;
  focus(options: { preventScroll: boolean }): void;
}

/** What is pressed first on a card, which the focus goes to. */
export type FirstOnCard = Pick<SoughtCard, "focus">;

/** How long the ring around a card that a link led to stays (ui-details 64: two seconds). */
export const SOUGHT_RING_MS = 2000;

/**
 * Shows a card of the page that a link elsewhere led to: scrolled to its top, with a ring that goes
 * after a while, so that the eye finds it. The focus goes to what is pressed first there (`first`),
 * so that a screen reader says that and Enter does it; without one, to the card itself, so that a
 * screen reader says its name. Without motion where the reader asked for none. Returns how to take
 * the ring away early.
 */
export function showSoughtCard(card: SoughtCard, still: boolean, later: (done: () => void, ms: number) => unknown = setTimeout, first?: FirstOnCard | null): () => void {
  // Also what the ring's fading hangs on (WebServicesAdminPage); the card is not in the Tab order.
  card.setAttribute("tabindex", "-1");
  card.classList.add("is-sought");
  card.scrollIntoView?.({ block: "start", behavior: still ? "auto" : "smooth" });
  (first ?? card).focus({ preventScroll: true });
  let gone = false;
  const away = () => {
    if (gone) return;
    gone = true;
    card.classList.remove("is-sought");
  };
  later(away, SOUGHT_RING_MS);
  return away;
}

/** What is pressed first on the card of filling in, of what can be pressed now: the list of what
 *  this machine missed, or else filling in for another. */
const FIRST_ON_FILL = ["ws-admin-fill-missing-download", "ws-admin-fill-open"];

/** Goes to the card of filling in on the page it is on, as a link from a build does
 *  (ui-details 64): the card's ring, and the focus on "Download the missing list". */
export function askFill(root?: ParentNode): (() => void) | undefined {
  const within = root ?? (typeof document === "undefined" ? undefined : document);
  const card = within?.querySelector<HTMLElement>('[data-testid="ws-admin-fill"]');
  if (!card) return undefined;
  const still = typeof window.matchMedia === "function" && window.matchMedia("(prefers-reduced-motion: reduce)").matches;
  const first = FIRST_ON_FILL.map((id) => card.querySelector<HTMLElement>(`[data-testid="${id}"]:not(:disabled)`)).find(Boolean);
  return showSoughtCard(card, still, setTimeout, first);
}
