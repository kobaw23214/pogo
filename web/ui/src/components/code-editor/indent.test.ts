import { describe, expect, it } from "vitest";
import { indentOf } from "./indent";

describe("indentOf", () => {
  it("follows a file indented with tabs", () => {
    expect(indentOf("func main() {\n\tfmt.Println(1)\n\tif x {\n\t\treturn\n\t}\n}\n", "go")).toBe("\t");
  });

  it("follows four spaces", () => {
    expect(indentOf("class A {\n    void a() {\n        b();\n    }\n}\n", "java")).toBe("    ");
  });

  it("follows two spaces", () => {
    expect(indentOf("def a():\n  if b:\n    return 1\n", "python")).toBe("  ");
  });

  it("is not fooled by doc comments one space in", () => {
    expect(indentOf("/**\n * Doc.\n */\nclass A {\n    int b;\n}\n", "java")).toBe("    ");
  });

  it("uses the language's habit when the file has no indentation yet", () => {
    expect(indentOf("package main\n", "go")).toBe("\t");
    expect(indentOf("", "python")).toBe("    ");
    expect(indentOf("export {}\n", "typescript")).toBe("  ");
    expect(indentOf("plain\n", null)).toBe("    ");
  });

  it("reads CRLF files the same way", () => {
    expect(indentOf("a {\r\n  b\r\n}\r\n", "css")).toBe("  ");
  });
});
