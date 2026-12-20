import { describe, expect, it } from "vitest";
import { followEnd, gapBelow, stillFollowing, type FollowScroller } from "./followEnd";

/** A scroller the way a browser keeps one: scrollTop clamped to what can scroll. */
function scroller(content: number, view = 500) {
  let top = 0;
  const el = {
    content,
    view,
    get scrollHeight() { return Math.max(el.content, el.view); },
    get clientHeight() { return el.view; },
    get scrollTop() { return top; },
    set scrollTop(value: number) { top = Math.max(0, Math.min(value, el.scrollHeight - el.view)); },
  };
  return el as FollowScroller & { content: number; view: number };
}

describe("following the end", () => {
  it("puts the scroller at the bottom and knows it was its own move", () => {
    const el = scroller(2000);
    followEnd(el);
    expect(el.scrollTop).toBe(1500);
    expect(gapBelow(el)).toBe(0);
    expect(stillFollowing(el)).toBe(true);
  });

  it("still knows its own move after the content has grown again — the case that lost following", () => {
    const el = scroller(2000);
    followEnd(el); // after the card's first 38px
    el.content += 110; // its second step lands before the scroll event does
    expect(gapBelow(el)).toBe(110);
    // Reading the gap alone says "the reader left" (110 ≥ 80); the position says otherwise.
    expect(stillFollowing(el)).toBe(true);
    followEnd(el);
    expect(gapBelow(el)).toBe(0);
  });

  it("is still following when the browser has moved the scroller down — scroll anchoring as the column gets shorter", () => {
    const el = scroller(5119, 712);
    followEnd(el);
    expect(el.scrollTop).toBe(4407);
    // A message is sent: the line being sent shows above the composer, the
    // column is 143px shorter, and anchoring moves the scroller down 6px.
    el.view = 569;
    el.scrollTop += 6;
    expect(gapBelow(el)).toBe(137);
    // The old reading — "137px from the bottom, the reader has left" — is what flashed the pill.
    expect(stillFollowing(el)).toBe(true);
    followEnd(el);
    expect(gapBelow(el)).toBe(0);
  });

  it("is not following once anything else has moved the scroller up", () => {
    const el = scroller(2000);
    followEnd(el);
    el.scrollTop -= 120; // a wheel, a key, focus carried up, a jump to a search hit
    expect(stillFollowing(el)).toBe(false);
    el.scrollTop += 120; // and back exactly where following put it
    expect(stillFollowing(el)).toBe(true);
  });

  it("knows nothing of a scroller it never moved", () => {
    expect(stillFollowing(scroller(2000))).toBe(false);
  });

  it("is not its own move once the browser has clamped the scroller to shorter content, which leaves it at the bottom", () => {
    const el = scroller(2000);
    followEnd(el);
    el.content = 1000; // shorter: the browser clamps scrollTop to 500
    el.scrollTop = el.scrollTop; // the clamp, as the browser applies it
    expect(el.scrollTop).toBe(500);
    expect(stillFollowing(el)).toBe(false);
    expect(gapBelow(el)).toBe(0);
  });
});
