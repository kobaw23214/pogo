import { describe, expect, it } from "vitest";
import type { UsagePoint } from "@/api/webUnits";
import { gridline, KEEP_MS, mergePoints, nearest, niceStep, peak, rising, scale, segments } from "./usageSeries";

const at = (seconds: number, extra: Partial<UsagePoint> = {}): UsagePoint => ({ at: seconds * 1000, generation: 1, cpu_percent: seconds, memory_bytes: seconds << 20, pids: seconds, ...extra });

describe("usage series", () => {
  it("keeps each reading once, in time order, for an hour", () => {
    const first = mergePoints([], [at(10), at(5), at(15)]);
    expect(first.map(p => p.at)).toEqual([5000, 10000, 15000]);
    // A reading that came again, or one older than the newest, is not added.
    expect(mergePoints(first, [at(15), at(12), at(20)]).map(p => p.at)).toEqual([5000, 10000, 15000, 20000]);
    const later = mergePoints(first, [at(KEEP_MS / 1000 + 9)]);
    expect(later.map(p => p.at)).toEqual([10000, 15000, KEEP_MS + 9000]);
    expect(mergePoints(first, [])).toBe(first);
  });

  it("breaks a line where readings stopped or the service started again", () => {
    const points = [at(0), at(5), at(10), at(40), at(45), at(50, { generation: 2 }), at(55, { generation: 2 })];
    const lines = segments(points, p => p.pids, 5000, 0);
    expect(lines.map(line => line.map(s => s.t / 1000))).toEqual([[0, 5, 10], [40, 45], [50, 55]]);
    // Only what is in the window, and a reading just before it does not break the first line.
    expect(segments(points, p => p.pids, 5000, 41000).map(line => line.map(s => s.t / 1000))).toEqual([[45], [50, 55]]);
    expect(segments([], p => p.pids, 5000, 0)).toEqual([]);
  });

  it("scales to a round top above the peak, and to the limit once the readings come to half of it", () => {
    expect(niceStep(0.7)).toBe(1);
    expect(niceStep(1.3)).toBe(2);
    expect(niceStep(2.2)).toBe(2.5);
    expect(niceStep(37)).toBe(50);
    expect(niceStep(0)).toBe(1);
    // Far from the limit: a round top, and never one under the floor.
    expect(scale(0.01, 1, 0.05)).toEqual({ top: 0.05 });
    expect(scale(180, 512, 16)).toEqual({ top: 250 });
    // A round top over the limit is the limit: a service cannot use more.
    expect(scale(44, 90, 10)).toEqual({ top: 90 });
    // From half the limit the limit is the top, and drawn (ui-details 58).
    expect(scale(256, 512, 16)).toEqual({ top: 512, limit: 512 });
    expect(scale(0.7, 1, 0.05)).toEqual({ top: 1, limit: 1 });
    // A start that used more than the processor for a moment still fits.
    expect(scale(1.2, 1, 0.05)).toEqual({ top: 1.2, limit: 1 });
    expect(scale(30, undefined, 10)).toEqual({ top: 50 });
  });

  it("draws one hairline at the roundest value under half the top", () => {
    expect(gridline(250)).toBe(100);
    expect(gridline(0.5)).toBe(0.25);
    expect(gridline(1)).toBe(0.5);
    expect(gridline(10)).toBe(5);
    expect(gridline(0.05)).toBe(0.025);
    expect(gridline(90)).toBe(25);
    expect(gridline(0)).toBe(0);
  });

  it("tells a measure still going up from one that stays", () => {
    const memory = (p: UsagePoint) => p.memory_bytes / (1 << 20);
    const at5 = (seconds: number, mib: number, generation = 1) => at(seconds, { memory_bytes: mib << 20, generation });
    // Up by more than a fiftieth of the limit over the last five minutes.
    expect(rising([at5(0, 380), at5(200, 400), at5(400, 420)], memory, 512)).toBe(true);
    expect(rising([at5(0, 380), at5(200, 418), at5(400, 420)], memory, 512)).toBe(false);
    // What came before the window, or before it was started again, is not counted.
    expect(rising([at5(0, 100), at5(400, 420)], memory, 512)).toBe(false);
    expect(rising([at5(300, 100, 1), at5(350, 410, 2), at5(400, 420, 2)], memory, 512)).toBe(false);
    expect(rising([at5(0, 400)], memory, 512)).toBe(false);
    expect(rising([], memory, 512)).toBe(false);
  });

  it("finds the nearest reading and the peak in a window", () => {
    const points = [at(0), at(5), at(10)];
    expect(nearest(points, 6000)).toBe(1);
    expect(nearest(points, 8000)).toBe(2);
    expect(nearest(points, -1)).toBe(0);
    expect(nearest(points, 99000)).toBe(2);
    expect(nearest([], 1)).toBe(-1);
    expect(peak(points, p => p.pids, 1000)).toBe(10);
    expect(peak(points, p => p.pids, 0, 6000)).toBe(5);
  });
});
