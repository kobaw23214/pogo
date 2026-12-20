import { describe, expect, it } from "vitest";
import { cinemaPlanes, sceneProgress } from "../../components/studio/landingMotionConfig";

describe("native scroll progress", () => {
  it("clamps both ends and normalizes independently of the page offset", () => {
    expect(sceneProgress(200, 500, 1200)).toBe(0);
    expect(sceneProgress(500, 500, 1200)).toBe(0);
    expect(sceneProgress(1700, 500, 1200)).toBe(1);
    expect(sceneProgress(4000, 500, 1200)).toBe(1);
    expect(sceneProgress(2750, 2000, 1500)).toBe(.5);
    expect(sceneProgress(750, 0, 1500)).toBe(.5);
  });

  it("holds the initial frame before a valid scroll range is available", () => {
    for (const distance of [0, -1, Number.NaN, Infinity]) expect(sceneProgress(100, 0, distance)).toBe(0);
    expect(sceneProgress(Number.NaN, 0, 100)).toBe(0);
    expect(sceneProgress(100, Infinity, 500)).toBe(0);
  });
});

describe("the paper atlas", () => {
  it("keeps every layer distinct and the six original prints together", () => {
    expect(new Set(cinemaPlanes.map(layer => layer.id)).size).toBe(cinemaPlanes.length);
    expect(new Set(cinemaPlanes.map(layer => layer.z)).size).toBe(cinemaPlanes.length);
    expect(cinemaPlanes.filter(layer => layer.kind === "image").map(layer => layer.id).sort())
      .toEqual(["iris", "leaf", "mountain", "neuron", "shell", "wave"]);
  });

  it("keeps the resting composition inside the artboard", () => {
    for (const plane of cinemaPlanes) {
      expect(plane.x).toBeGreaterThanOrEqual(0);
      expect(plane.x + plane.w).toBeLessThanOrEqual(100);
      expect(plane.y).toBeGreaterThanOrEqual(0);
      expect(plane.y).toBeLessThan(100);
    }
  });
});
