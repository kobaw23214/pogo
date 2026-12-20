import { describe, expect, it } from "vitest";
import { changedLines, diffDisplay, diffLines, linesOf } from "./lineDiff";

const apply = (a: string[], b: string[]) => {
  const steps = diffLines(a, b)!;
  // Every line of both sides is accounted for once, in order.
  expect(steps.filter(s => s.kind !== "add").map(s => a[s.a])).toEqual(a);
  expect(steps.filter(s => s.kind !== "del").map(s => b[s.b])).toEqual(b);
  return steps;
};

describe("lines compared", () => {
  it("accounts for every line of both sides", () => {
    apply(["a", "b", "c"], ["a", "x", "c", "d"]);
    apply([], ["a"]);
    apply(["a"], []);
    apply(["a", "b", "a", "b"], ["b", "a", "b", "a"]);
    const big = Array.from({ length: 500 }, (_, i) => `line ${i}`);
    apply(big, [...big.slice(0, 200), "new", ...big.slice(201, 400), "more", ...big.slice(400)]);
  });
  it("tells added lines from changed ones, numbered in the new text", () => {
    expect(changedLines("a\nb\nc\n", "a\nb\nc\n")).toEqual({ added: [], modified: [] });
    expect(changedLines("a\nb\nc\n", "a\nb\nnew\nc\n")).toEqual({ added: [3], modified: [] });
    expect(changedLines("a\nb\nc\n", "a\nB\nc\n")).toEqual({ added: [], modified: [2] });
    expect(changedLines("a\nb\nc\n", "a\nc\n")).toEqual({ added: [], modified: [] });
    expect(changedLines("", "x\ny\n")).toEqual({ added: [1, 2], modified: [] });
    // A line changed and one put after it: the first stands where the old one was, the second is new.
    expect(changedLines("a\nb\nc\n", "a\nB\nB2\nc\n")).toEqual({ added: [3], modified: [2] });
    expect(changedLines("a\nb\nb2\nc\n", "a\nB\nc\n")).toEqual({ added: [], modified: [2] });
  });
  it("gives up on texts too different to mark line by line", () => {
    const a = Array.from({ length: 3000 }, (_, i) => `a${i}`).join("\n");
    const b = Array.from({ length: 3000 }, (_, i) => `b${i}`).join("\n");
    expect(changedLines(a, b)).toBeNull();
  });
  it("shows a change with the lines around it", () => {
    const base = linesOf("1\n2\n3\n4\n5\n6\n7\n8\n").join("\n");
    expect(diffDisplay(base, "1\n2\n3\n4\nfive\n6\n7\n8\n", 1)).toEqual([
      { kind: "gap", text: "", skipped: 3 },
      { kind: "ctx", no: 4, text: "4" },
      { kind: "del", no: 5, text: "5" },
      { kind: "add", no: 5, text: "five" },
      { kind: "ctx", no: 6, text: "6" },
      { kind: "gap", text: "", skipped: 2 },
    ]);
  });
});
