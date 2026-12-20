import { describe, expect, it } from "vitest";
import { CHAT_MIN, DOCK_DEFAULT_SHARE, DOCK_KEY_STEP, DOCK_MIN, DOCK_RAIL_WIDTH, clampShare, clampDockWidth, dockResizeBounds, dockKeyMove, dockOverlays, dockPixels, dockShareKey, readDockShare, shareOf } from "./dockWidth";

const store = (values: Record<string, string>) => ({ getItem: (key: string) => values[key] ?? null });

describe("the right panel's width", () => {
  it("is a share of the room, never under 240 and never over half", () => {
    expect(dockPixels(0.5, 1200)).toBe(600);
    expect(dockPixels(0.3, 1200)).toBe(360);
    expect(dockPixels(0.15, 1000)).toBe(DOCK_MIN);
    expect(dockPixels(0.5, 400)).toBe(200); // half the room wins over the minimum
    expect(clampShare(0.9)).toBe(0.5);
    expect(clampShare(0.01)).toBe(0.15);
    expect(shareOf(360, 1200)).toBeCloseTo(0.3);
    expect(shareOf(360, 0)).toBe(DOCK_DEFAULT_SHARE);
  });

  it("is remembered per Agent, starting from what was remembered before that", () => {
    expect(dockShareKey("ag_1")).toBe("pogo:files-ratio:ag_1");
    expect(dockShareKey()).toBe("pogo:files-ratio");
    expect(readDockShare(store({ "pogo:files-ratio:ag_1": "0.3", "pogo:files-ratio": "0.45" }), "ag_1")).toBe(0.3);
    expect(readDockShare(store({ "pogo:files-ratio": "0.45" }), "ag_2")).toBe(0.45);
    expect(readDockShare(store({}), "ag_2")).toBe(DOCK_DEFAULT_SHARE);
    expect(readDockShare(store({ "pogo:files-ratio:ag_1": "junk" }), "ag_1")).toBe(DOCK_DEFAULT_SHARE);
    expect(readDockShare(undefined, "ag_1")).toBe(DOCK_DEFAULT_SHARE);
    expect(readDockShare({ getItem: () => { throw new Error("blocked"); } }, "ag_1")).toBe(DOCK_DEFAULT_SHARE);
  });

  it("lies over the conversation when beside it the conversation would have less than 480", () => {
    expect(dockOverlays(1200, 600, 1440)).toBe(false);
    expect(dockOverlays(900, 450, 1100)).toBe(true);
    expect(dockOverlays(900, 900 - CHAT_MIN, 1100)).toBe(false);
    // A phone-width window is the full-screen rule's business.
    expect(dockOverlays(640, 320, 700)).toBe(false);
    expect(dockOverlays(0, 0, 1440)).toBe(false);
  });

  it("uses a readable workflow overlay after reserving the rail, and clamps it to the room", () => {
    const room = 550;
    const split = dockPixels(DOCK_DEFAULT_SHARE, room);
    expect(dockOverlays(room, split, 810)).toBe(true);
    const bounds = dockResizeBounds(room, true);
    const overlay = clampDockWidth(split, bounds);
    expect(overlay - DOCK_RAIL_WIDTH).toBe(420);
    expect(clampDockWidth(520, bounds)).toBe(520);
    expect(clampDockWidth(1000, bounds)).toBe(room);
    expect(dockKeyMove("ArrowLeft", overlay, room, true)).toBe(overlay + DOCK_KEY_STEP);
    expect(dockKeyMove("ArrowRight", overlay, room, true)).toBe(overlay);
    expect(dockKeyMove("Home", overlay, room, true)).toBe(room);
    expect(dockKeyMove("End", room, room, true)).toBe(overlay);
    expect(clampDockWidth(520, dockResizeBounds(350, true))).toBe(350);
    expect(dockResizeBounds(room).max).toBe(split);
    expect(dockOverlays(room, split, 390)).toBe(false);
  });

  it("moves by keys: ← widens, → narrows, Home and End go to the ends, Enter to the default", () => {
    expect(dockKeyMove("ArrowLeft", 400, 1200)).toBe(400 + DOCK_KEY_STEP);
    expect(dockKeyMove("ArrowRight", 400, 1200)).toBe(400 - DOCK_KEY_STEP);
    expect(dockKeyMove("ArrowLeft", 595, 1200)).toBe(600);
    expect(dockKeyMove("ArrowRight", 250, 1200)).toBe(DOCK_MIN);
    expect(dockKeyMove("Home", 400, 1200)).toBe(600);
    expect(dockKeyMove("End", 400, 1200)).toBe(DOCK_MIN);
    expect(dockKeyMove("Enter", 400, 1200)).toBe("reset");
    expect(dockKeyMove("a", 400, 1200)).toBeNull();
  });
});
