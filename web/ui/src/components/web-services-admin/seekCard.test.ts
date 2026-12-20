import { afterEach, describe, expect, it, vi } from "vitest";
import { askFill, showSoughtCard, SOUGHT_RING_MS, type SoughtCard } from "./seekCard";

/** A card that writes down what is done to it. */
function aCard() {
  const done: string[] = [];
  const card: SoughtCard = {
    setAttribute: (name, value) => done.push(`${name}=${value}`),
    classList: { add: (name) => done.push(`+${name}`), remove: (name) => done.push(`-${name}`) },
    scrollIntoView: (options) => done.push(`scroll ${options.block} ${options.behavior}`),
    focus: (options) => done.push(`focus${options.preventScroll ? " in place" : ""}`),
  };
  return { card, done };
}

/** The card of filling in on a page, with its buttons by test id, some of them disabled. */
function aPage(buttons: { id: string; disabled?: boolean }[]) {
  const { card, done } = aCard();
  const element = {
    ...card,
    querySelector: (selector: string) => {
      const enabledOnly = selector.includes(":not(:disabled)");
      const button = buttons.find((one) => selector.includes(`"${one.id}"`) && !(enabledOnly && one.disabled));
      return button ? { focus: () => done.push(`focus ${button.id}`) } : null;
    },
  };
  const root = { querySelector: (selector: string) => (selector === '[data-testid="ws-admin-fill"]' ? element : null) } as unknown as ParentNode;
  return { root, done };
}

describe("a card that a link led to", () => {
  afterEach(() => {
    vi.unstubAllGlobals();
    vi.useRealTimers();
  });

  it("is scrolled to and has the focus, with a ring that goes after two seconds", () => {
    const { card, done } = aCard();
    let later: (() => void) | undefined, after = 0;
    showSoughtCard(card, false, (away, ms) => { later = away; after = ms; });
    expect(done).toEqual(["tabindex=-1", "+is-sought", "scroll start smooth", "focus in place"]);
    expect(after).toBe(SOUGHT_RING_MS);
    expect(SOUGHT_RING_MS).toBe(2000);
    later!();
    expect(done[done.length - 1]).toBe("-is-sought");
  });

  it("gives the focus to what is pressed first there, not to the card", () => {
    const { card, done } = aCard();
    showSoughtCard(card, false, () => {}, { focus: () => done.push("focus the button") });
    expect(done).toEqual(["tabindex=-1", "+is-sought", "scroll start smooth", "focus the button"]);
  });

  it("does not move for a reader who asked for no motion, and loses its ring once", () => {
    const { card, done } = aCard();
    const away = showSoughtCard(card, true, () => {});
    expect(done).toContain("scroll start auto");
    away(); away();
    expect(done.filter((step) => step === "-is-sought")).toHaveLength(1);
  });

  it("from a build, rings the card of filling in and puts the focus on downloading the missing list (ui-details 64)", () => {
    vi.useFakeTimers();
    vi.stubGlobal("window", { matchMedia: () => ({ matches: false }) });
    const { root, done } = aPage([{ id: "ws-admin-fill-open" }, { id: "ws-admin-fill-missing-download" }]);
    askFill(root);
    expect(done).toEqual(["tabindex=-1", "+is-sought", "scroll start smooth", "focus ws-admin-fill-missing-download"]);
    vi.advanceTimersByTime(1999);
    expect(done).not.toContain("-is-sought");
    vi.advanceTimersByTime(1);
    expect(done[done.length - 1]).toBe("-is-sought");
  });

  it("puts the focus on filling in when there is no list to download, and on the card when nothing can be pressed", () => {
    vi.useFakeTimers();
    vi.stubGlobal("window", { matchMedia: () => ({ matches: true }) });
    const nothingMissed = aPage([{ id: "ws-admin-fill-open" }]);
    askFill(nothingMissed.root);
    expect(nothingMissed.done).toEqual(["tabindex=-1", "+is-sought", "scroll start auto", "focus ws-admin-fill-open"]);
    const frozen = aPage([{ id: "ws-admin-fill-missing-download", disabled: true }, { id: "ws-admin-fill-open", disabled: true }]);
    askFill(frozen.root);
    expect(frozen.done).toContain("focus in place");
  });

  it("does nothing on a page without the card", () => {
    expect(askFill({ querySelector: () => null } as unknown as ParentNode)).toBeUndefined();
  });
});
