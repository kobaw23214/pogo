import { describe, expect, it } from "vitest";
import { toolbarMove } from "./toolbar";

describe("a row of controls as one stop", () => {
  it("moves along a horizontal row with ← and →, and jumps with Home and End", () => {
    expect(toolbarMove("ArrowRight", "horizontal")).toBe("next");
    expect(toolbarMove("ArrowLeft", "horizontal")).toBe("prev");
    expect(toolbarMove("Home", "horizontal")).toBe("first");
    expect(toolbarMove("End", "horizontal")).toBe("last");
  });

  it("leaves ↑ and ↓ to a horizontal row's buttons (a menu button opens with ↓)", () => {
    expect(toolbarMove("ArrowDown", "horizontal")).toBeNull();
    expect(toolbarMove("ArrowUp", "horizontal")).toBeNull();
  });

  it("moves along a vertical row with ↑ and ↓", () => {
    expect(toolbarMove("ArrowDown", "vertical")).toBe("next");
    expect(toolbarMove("ArrowUp", "vertical")).toBe("prev");
    expect(toolbarMove("ArrowRight", "vertical")).toBeNull();
  });

  it("ignores every other key", () => {
    for (const key of ["Tab", "Enter", " ", "a", "Escape"]) expect(toolbarMove(key, "horizontal")).toBeNull();
  });
});
