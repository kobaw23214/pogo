import { describe, expect, it } from "vitest";
import { popoverTabExit } from "./popoverFocus";

describe("Tab in a popover opened from the keyboard", () => {
  it("leaves forward past the last control, and back before the first", () => {
    expect(popoverTabExit(2, 3, false)).toBe("after");
    expect(popoverTabExit(0, 3, true)).toBe("before");
  });

  it("moves inside between the edges", () => {
    expect(popoverTabExit(0, 3, false)).toBeNull();
    expect(popoverTabExit(1, 3, false)).toBeNull();
    expect(popoverTabExit(2, 3, true)).toBeNull();
  });

  it("from the popover itself goes in to its first control, or out when it has none", () => {
    expect(popoverTabExit(-1, 3, false)).toBeNull();
    expect(popoverTabExit(-1, 0, false)).toBe("after");
    expect(popoverTabExit(-1, 0, true)).toBe("before");
  });

  it("leaves a popover with one control either way", () => {
    expect(popoverTabExit(0, 1, false)).toBe("after");
    expect(popoverTabExit(0, 1, true)).toBe("before");
  });
});
