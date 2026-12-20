import { describe, expect, it } from "vitest";
import { unmodeled } from "./carry";

describe("the fields a form does not model", () => {
  it("are everything outside the form's own list", () => {
    expect(unmodeled({ a: 1, b: "two", c: { deep: true } }, ["a"])).toEqual({ b: "two", c: { deep: true } });
  });

  it("keep falsy values, which are still values someone wrote", () => {
    expect(unmodeled({ a: 1, off: false, zero: 0, empty: "", none: null }, ["a"])).toEqual({ off: false, zero: 0, empty: "", none: null });
  });

  it("leave out what is undefined, which JSON would drop anyway", () => {
    expect(unmodeled({ a: 1, b: undefined }, [])).toEqual({ a: 1 });
  });

  it("are nothing for something that is not an object", () => {
    for (const value of [null, undefined, "text", 3, [1, 2]]) expect(unmodeled(value, [])).toEqual({});
  });
});
