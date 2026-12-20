import { describe, expect, it } from "vitest";
import { AT_BOTTOM_PX, keepAtBottom } from "./stayAtBottom";

describe("keeping a reader at the bottom while an answer grows on its own", () => {
  it("follows a reader who was at the bottom before the growth", () => {
    expect(keepAtBottom(62, 62)).toBe(true);
    expect(keepAtBottom(140, 120)).toBe(true);
  });
  it("uses the page's own threshold", () => {
    expect(AT_BOTTOM_PX).toBe(80);
    expect(keepAtBottom(79 + 100, 100)).toBe(true);
    expect(keepAtBottom(80 + 100, 100)).toBe(false);
  });
  it("leaves a reader who had scrolled up where they are", () => {
    expect(keepAtBottom(600, 100)).toBe(false);
  });
  it("does nothing when nothing grew or nothing is below", () => {
    expect(keepAtBottom(40, 0)).toBe(false);
    expect(keepAtBottom(40, -30)).toBe(false);
    expect(keepAtBottom(0, 30)).toBe(false);
  });
});
