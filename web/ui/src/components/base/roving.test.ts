import { describe, expect, it } from "vitest";
import { rovingIndex, rovingMove, typeaheadIndex } from "./roving";

describe("which key moves", () => {
  it("uses up and down in a vertical list, left and right in a horizontal one", () => {
    expect(rovingMove("ArrowDown", "vertical")).toBe("next");
    expect(rovingMove("ArrowUp", "vertical")).toBe("prev");
    expect(rovingMove("ArrowRight", "vertical")).toBeNull();
    expect(rovingMove("ArrowRight", "horizontal")).toBe("next");
    expect(rovingMove("ArrowLeft", "horizontal")).toBe("prev");
    expect(rovingMove("ArrowDown", "horizontal")).toBeNull();
  });

  it("jumps with Home and End either way, and ignores everything else", () => {
    for (const orientation of ["vertical", "horizontal"] as const) {
      expect(rovingMove("Home", orientation)).toBe("first");
      expect(rovingMove("End", orientation)).toBe("last");
      expect(rovingMove("Enter", orientation)).toBeNull();
      expect(rovingMove("a", orientation)).toBeNull();
    }
  });
});

describe("where a move lands", () => {
  it("steps one at a time and wraps at both ends", () => {
    expect(rovingIndex(3, 0, "next")).toBe(1);
    expect(rovingIndex(3, 2, "next")).toBe(0);
    expect(rovingIndex(3, 0, "prev")).toBe(2);
    expect(rovingIndex(3, 1, "prev")).toBe(0);
  });

  it("jumps to the first and the last", () => {
    expect(rovingIndex(4, 2, "first")).toBe(0);
    expect(rovingIndex(4, 1, "last")).toBe(3);
  });

  it("steps over disabled items, including at the ends", () => {
    const enabled = (index: number) => index !== 1 && index !== 3;
    expect(rovingIndex(4, 0, "next", enabled)).toBe(2);
    expect(rovingIndex(4, 2, "next", enabled)).toBe(0);
    expect(rovingIndex(4, 0, "prev", enabled)).toBe(2);
    expect(rovingIndex(4, 0, "last", enabled)).toBe(2);
    expect(rovingIndex(4, 2, "first", (index) => index !== 0)).toBe(1);
  });

  it("starts from nothing: next from -1 is the first enabled item", () => {
    expect(rovingIndex(3, -1, "next")).toBe(0);
    expect(rovingIndex(3, -1, "next", (index) => index > 0)).toBe(1);
  });

  it("stays put when nothing is enabled or there is nothing at all", () => {
    expect(rovingIndex(3, 1, "next", () => false)).toBe(1);
    expect(rovingIndex(0, -1, "first")).toBe(-1);
  });
});

describe("type-ahead", () => {
  const labels = ["置顶", "重命名", "Rename", "导出为 Markdown", "删除"];

  it("finds the next item starting with what was typed, wrapping round", () => {
    expect(typeaheadIndex(labels, 0, "重")).toBe(1);
    expect(typeaheadIndex(labels, 1, "r")).toBe(2);
    expect(typeaheadIndex(labels, 4, "置")).toBe(0);
  });

  it("moves on from the current match to the next one with the same start", () => {
    expect(typeaheadIndex(["Alpha", "Apple", "Beta"], 0, "a")).toBe(1);
    expect(typeaheadIndex(["Alpha", "Apple", "Beta"], 1, "a")).toBe(0);
  });

  it("skips disabled items and reports no match as -1", () => {
    expect(typeaheadIndex(labels, 0, "删", (index) => index !== 4)).toBe(-1);
    expect(typeaheadIndex(labels, 0, "x")).toBe(-1);
    expect(typeaheadIndex(labels, 0, "  ")).toBe(-1);
  });
});
