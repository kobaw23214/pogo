import { describe, expect, it } from "vitest";
import { CODE_EDITOR_MAX_BYTES, CODE_EDITOR_MAX_LINE, editorFit, lineBreakOf, longestLine } from "./fit";

describe("lineBreakOf", () => {
  it.each([
    ["", "\n"],
    ["one line", "\n"],
    ["a\nb\n", "\n"],
    ["a\r\nb\r\n", "\r\n"],
    ["a\rb\r", "\r"],
  ])("%j uses %j", (text, expected) => {
    expect(lineBreakOf(text)).toBe(expected);
  });

  it.each(["a\r\nb\nc", "a\nb\rc", "a\r\nb\rc", "a\n\r\n"])("%j mixes them", text => {
    expect(lineBreakOf(text)).toBeNull();
  });
});

describe("longestLine", () => {
  it("measures between any line breaks", () => {
    expect(longestLine("")).toBe(0);
    expect(longestLine("abc")).toBe(3);
    expect(longestLine("ab\r\nabcd\rabc\nabcde")).toBe(5);
    expect(longestLine("abcdef\r\n")).toBe(6);
  });
});

describe("editorFit", () => {
  it("opens ordinary source in the code editor and keeps its line break", () => {
    expect(editorFit("package main\n")).toEqual({ editor: "code", lineBreak: "\n" });
    expect(editorFit("class A {}\r\n")).toEqual({ editor: "code", lineBreak: "\r\n" });
  });

  it("sends a file above the size limit to the plain text box, judged by its size on disk", () => {
    const at = "x\n".repeat(CODE_EDITOR_MAX_BYTES / 2);
    expect(editorFit(at).editor).toBe("code");
    expect(editorFit(at + "x")).toEqual({ editor: "plain", reason: "large" });
    // Multi-byte text: the bytes count, not the characters.
    expect(editorFit("中".repeat(50_000))).toEqual({ editor: "plain", reason: "large" });
    expect(editorFit("short", CODE_EDITOR_MAX_BYTES + 1)).toEqual({ editor: "plain", reason: "large" });
  });

  it("sends minified code to the plain text box", () => {
    expect(editorFit("a".repeat(CODE_EDITOR_MAX_LINE)).editor).toBe("code");
    expect(editorFit("a".repeat(CODE_EDITOR_MAX_LINE + 1))).toEqual({ editor: "plain", reason: "longLine" });
  });

  it("sends a file with mixed line breaks to the plain text box", () => {
    expect(editorFit("a\r\nb\nc")).toEqual({ editor: "plain", reason: "mixedLineBreaks" });
  });
});
