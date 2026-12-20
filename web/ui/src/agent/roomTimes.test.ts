import { describe, expect, it } from "vitest";
import { quietRoomTimes, ROOM_TIME_GAP_MS } from "./roomTimes";

const at = (h: number, m: number, s = 0) => new Date(2026, 11, 3, h, m, s).getTime();
const quiet = (times: (number | undefined)[]) => [...quietRoomTimes(times.map((ts, key) => ({ key, ts })))].sort((a, b) => a - b);

describe("the send times a group conversation draws", () => {
  it("draws the first, and keeps the rest of the same minutes quiet", () => {
    expect(quiet([at(14, 9), at(14, 9, 20), at(14, 9, 50), at(14, 11)])).toEqual([1, 2, 3]);
  });

  it("draws one again five minutes after the last one drawn, not after the last message", () => {
    // 14:00 shown; 14:03 and 14:04:59 quiet; 14:05 is five minutes on; 14:08 quiet again.
    expect(quiet([at(14, 0), at(14, 3), at(14, 4, 59), at(14, 5), at(14, 8)])).toEqual([1, 2, 4]);
    expect(ROOM_TIME_GAP_MS).toBe(300_000);
  });

  it("draws the first of a new day whatever the gap", () => {
    const late = new Date(2026, 11, 3, 23, 58).getTime(), early = new Date(2026, 11, 4, 0, 1).getTime();
    expect(quiet([late, early, early + 30_000])).toEqual([2]);
  });

  it("does not count a message that draws no time", () => {
    expect(quiet([undefined, at(9, 0), undefined, at(9, 1)])).toEqual([3]);
    expect(quiet([0, Number.NaN, at(9, 0)])).toEqual([]);
  });

  it("starts over when the clock goes backwards", () => {
    expect(quiet([at(10, 0), at(9, 59), at(10, 0, 30)])).toEqual([2]);
  });
});
