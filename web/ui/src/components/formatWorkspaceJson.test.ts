import { describe, expect, it } from "vitest";
import { formatWorkspaceJson } from "./formatWorkspaceJson";

describe("formatWorkspaceJson", () => {
  it("indents JSON without rewriting its tokens", () => {
    const source = String.raw`{"10":9007199254740993,"2":1e+400,"10":[-0,"\u0061\"[]{},:",{},[]]}`;
    const formatted = String.raw`{
  "10": 9007199254740993,
  "2": 1e+400,
  "10": [
    -0,
    "\u0061\"[]{},:",
    {},
    []
  ]
}`;
    expect(formatWorkspaceJson(source)).toBe(formatted);
    expect(formatWorkspaceJson(formatted)).toBe(formatted);
  });

  it("preserves the BOM and trailing newline, using LF for indentation", () => {
    expect(formatWorkspaceJson("\uFEFF[\r\ntrue,false\r\n]\r\n")).toBe("\uFEFF[\n  true,\n  false\n]\n");
    expect(formatWorkspaceJson("  null  ")).toBe("null");
  });

  it("rejects invalid JSON", () => {
    expect(() => formatWorkspaceJson('{"x": 1,}')).toThrow(SyntaxError);
  });

  it("bounds indentation growth for deeply nested JSON", () => {
    const depth = 1000;
    const source = "[".repeat(depth) + "0" + "]".repeat(depth);
    expect(() => formatWorkspaceJson(source)).toThrow(RangeError);
  });
});
