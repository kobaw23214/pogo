import { describe, expect, it } from "vitest";
import { baseName } from "./fmtRel";

describe("baseName", () => {
  it("takes the last path segment", () => {
    expect(baseName("/home/agent")).toBe("agent");
    expect(baseName("/home/agent/")).toBe("agent");
  });

  it("the root itself labels as root, never as an empty string", () => {
    expect(baseName("/")).toBe("/");
    expect(baseName("")).toBe("/");
  });
});
