import { describe, expect, it } from "vitest";
import { errorLines, logLines } from "./logLines";

describe("a build's excerpt", () => {
  it("keeps empty lines and no line after the last", () => {
    expect(logLines("a\n\nb\n")).toEqual(["a", "", "b"]);
    expect(logLines("")).toEqual([]);
  });
  it("gives the lines that say what went wrong, from the first that does", () => {
    expect(errorLines("[INFO] Scanning\nA.java:42: 错误: 找不到符号\n  String x;\n")).toEqual(["A.java:42: 错误: 找不到符号", "  String x;"]);
    // What only says that something went wrong comes before what it was.
    expect(errorLines("[INFO] BUILD FAILURE\n[INFO] ----\n[ERROR] Plugin x could not be resolved\n[ERROR] -> [Help 1]")).toEqual(["[ERROR] Plugin x could not be resolved", "[ERROR] -> [Help 1]"]);
    expect(errorLines("# example.test/orders\n./main.go:15:9: undefined: summ\npogo: step 1 ended with exit code 1")[0]).toBe("./main.go:15:9: undefined: summ");
    expect(errorLines("Traceback (most recent call last):\n  File \"app.py\", line 1\nModuleNotFoundError: No module named 'flask'")).toEqual(["ModuleNotFoundError: No module named 'flask'"]);
    expect(errorLines("starting\n[INFO] BUILD FAILURE\ndone")).toEqual(["[INFO] BUILD FAILURE", "done"]);
    expect(errorLines(Array.from({ length: 20 }, (_, i) => `line ${i}`).join("\n"), 3)).toEqual(["line 17", "line 18", "line 19"]);
  });
  it("takes out the colour codes a tool printed, as the whole output does", () => {
    expect(errorLines("[\u001b[1;34mINFO\u001b[m] x\n[\u001b[1;31mERROR\u001b[m] \u001b[1mboom\u001b[m\r\n")).toEqual(["[ERROR] boom"]);
  });
});
