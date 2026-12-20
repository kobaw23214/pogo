import { describe, expect, it } from "vitest";
import { newFileLines, parseDisplayDiff, parseUnifiedPatch, receiptCounts, receiptDiff } from "./displayDiff";

describe("the display form of a diff, taken apart", () => {
  it("gives each line its sign, its number and its text", () => {
    // The last line is old line 11; with one line removed and two added before it, new line 12.
    expect(parseDisplayDiff(" 9 before\n-10 old\n+10 new\n+11 \n 11 after\n")).toEqual([
      { kind: "ctx", no: 9, text: "before" },
      { kind: "del", no: 10, text: "old" },
      { kind: "add", no: 10, text: "new" },
      { kind: "add", no: 11, text: "" },
      { kind: "ctx", no: 12, text: "after" },
    ]);
  });

  it("numbers an unchanged line by the new file, so the column reads straight down", () => {
    // The form numbers context by the old file: two lines added after line 4 leave "5" twice.
    expect(parseDisplayDiff(" 4 d\n+5 new\n+6 newer\n 5 e\n 6 f").map((l) => l.no)).toEqual([4, 5, 6, 7, 8]);
    expect(parseDisplayDiff(" 1 a\n-2 gone\n-3 gone too\n 4 d").map((l) => `${l.kind}${l.no}`)).toEqual(["ctx1", "del2", "del3", "ctx2"]);
  });

  it("keeps the text's own leading spaces and signs", () => {
    expect(parseDisplayDiff("+1   - indented item")).toEqual([{ kind: "add", no: 1, text: "  - indented item" }]);
    expect(parseDisplayDiff("+  7 +x")).toEqual([{ kind: "add", no: 7, text: "+x" }]);
  });

  it("reads a folded run as a gap of that many lines", () => {
    expect(parseDisplayDiff("   … 42 unchanged line(s)")).toEqual([{ kind: "gap", text: "", skipped: 42 }]);
  });

  it("keeps a line of neither shape, and gives nothing for nothing", () => {
    expect(parseDisplayDiff("what is this")).toEqual([{ kind: "ctx", text: "what is this" }]);
    expect(parseDisplayDiff("")).toEqual([]);
  });
});

describe("a unified patch, taken apart", () => {
  const patch = ["--- a/README.md", "+++ b/README.md", "@@ -1,3 +1,4 @@", " # Title", "-old line", "+new line", "+another", " tail", "@@ -20,2 +21,2 @@", " keep", "-gone", "+here", "\\ No newline at end of file"].join("\n");

  it("numbers lines from the hunk headers: new numbers, and old ones for what was removed", () => {
    expect(parseUnifiedPatch(patch)).toEqual([
      { kind: "ctx", no: 1, text: "# Title" },
      { kind: "del", no: 2, text: "old line" },
      { kind: "add", no: 2, text: "new line" },
      { kind: "add", no: 3, text: "another" },
      { kind: "ctx", no: 4, text: "tail" },
      { kind: "gap", text: "", skipped: 16 },
      { kind: "ctx", no: 21, text: "keep" },
      { kind: "del", no: 21, text: "gone" },
      { kind: "add", no: 22, text: "here", noNewline: true },
    ]);
  });

  it("shows the unchanged prefix only when both hunk offsets establish it", () => {
    expect(parseUnifiedPatch("@@ -254 +254 @@\n-old\n+new")[0]).toEqual({ kind: "gap", text: "", skipped: 253 });
  });

  it("works on a body whose file header was already dropped", () => {
    expect(parseUnifiedPatch("@@ -0,0 +1,2 @@\n+a\n+b\n")).toEqual([{ kind: "add", no: 1, text: "a" }, { kind: "add", no: 2, text: "b" }]);
  });
});

describe("a new file", () => {
  it("is its own lines, all added and numbered", () => {
    expect(newFileLines("# 工作区评估记录\n\n- 目录结构清晰\n")).toEqual([
      { kind: "add", no: 1, text: "# 工作区评估记录" },
      { kind: "add", no: 2, text: "" },
      { kind: "add", no: 3, text: "- 目录结构清晰" },
    ]);
    expect(newFileLines("")).toEqual([]);
  });

  it("stops at a limit and says how much is left", () => {
    const lines = newFileLines(Array.from({ length: 12 }, (_, i) => `l${i}`).join("\n"), 10);
    expect(lines).toHaveLength(11);
    expect(lines[10]).toEqual({ kind: "gap", text: "", skipped: 2, omitted: true });
  });
});

describe("recorded edit and write totals", () => {
  it("uses authoritative counters, even one-sided or zero, and reconstructs older diff-only results", () => {
    expect(receiptCounts({ added: 17, removed: 3, diff: "+1 partial" })).toEqual({ added: 17, removed: 3 });
    expect(receiptCounts({ removed: 3 })).toEqual({ added: 0, removed: 3 });
    expect(receiptCounts({ added: 0, removed: 0 })).toEqual({ added: 0, removed: 0 });
    expect(receiptCounts({ diff: " 1 same\n+2 \n+3 new\n … 10 unchanged line(s)\n-12 old" })).toEqual({ added: 2, removed: 1 });
    expect(receiptCounts({})).toBeUndefined();
  });

  it("excludes file headers and context in a saved unified patch", () => {
    const patch = "--- a/a\n+++ b/a\n@@ -1,2 +1,3 @@\n keep\n-old\n+\n+new\n";
    for (const details of [{ diff: patch }, { patch }]) {
      expect(receiptCounts(details)).toEqual({ added: 2, removed: 1 });
      expect(receiptDiff(details)).toBe(" 1 keep\n-2 old\n+2 \n+3 new");
    }
  });
});
