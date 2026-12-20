import { describe, expect, it } from "vitest";
import { railCurrentEntry, railTickCap, railTicks } from "./railTicks";

describe("the current rail entry", () => {
  it("marks the last entry at the end even if the previous question is still at the top", () => {
    expect(railCurrentEntry(4, 2, true)).toBe(3);
    expect(railTicks(200, 40, railCurrentEntry(200, 198, true)).current).toBe(39);
  });

  it("keeps the viewport rule everywhere else, including above the first entry", () => {
    expect(railCurrentEntry(4, 2, false)).toBe(2);
    expect(railCurrentEntry(4, -1, false)).toBe(-1);
  });

  it("marks the only entry at the end", () => {
    expect(railCurrentEntry(1, -1, true)).toBe(0);
    expect(railCurrentEntry(1, 0, false)).toBe(0);
  });

  it.each([true, false])("marks nothing without entries (at end: %s)", (atEnd) => {
    expect(railCurrentEntry(0, -1, atEnd)).toBe(-1);
  });
});

describe("the turn rail's ticks", () => {
  it("draws one line per turn while they fit", () => {
    expect(railTicks(6, 40, 2)).toEqual({ count: 6, current: 2 });
    expect(railTicks(40, 40, 39)).toEqual({ count: 40, current: 39 });
  });

  it("draws one line per run of turns once they do not, and marks the run of the current turn", () => {
    expect(railTicks(200, 40, 0)).toEqual({ count: 40, current: 0 });
    expect(railTicks(200, 40, 4)).toEqual({ count: 40, current: 0 });
    expect(railTicks(200, 40, 5)).toEqual({ count: 40, current: 1 });
    expect(railTicks(200, 40, 100)).toEqual({ count: 40, current: 20 });
    expect(railTicks(200, 40, 199)).toEqual({ count: 40, current: 39 });
    // Never past the last line, whatever the rounding.
    for (let active = 0; active < 41; active += 1) expect(railTicks(41, 40, active).current).toBeLessThanOrEqual(39);
    expect(railTicks(41, 40, 40).current).toBe(39);
  });

  it("marks nothing before any turn is current, and draws nothing for nothing", () => {
    expect(railTicks(12, 40, -1)).toEqual({ count: 12, current: -1 });
    expect(railTicks(0, 40, -1)).toEqual({ count: 0, current: -1 });
    expect(railTicks(5, 0, 2)).toEqual({ count: 0, current: -1 });
  });

  it("fits between eight and forty lines to the rail's height", () => {
    expect(railTickCap(900)).toBe(40);
    expect(railTickCap(448)).toBe(40);
    expect(railTickCap(300)).toBe(25);
    expect(railTickCap(100)).toBe(8);
    expect(railTickCap(0)).toBe(8);
  });
});
