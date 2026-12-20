import { describe, expect, it } from "vitest";
import { collapsedRows, showLineNumbers } from "./codeLayout";

describe("line numbers on a code block", () => {
  const block = { asked: true, rows: 3, startLine: 1, highlighted: false };

  it("are left off a snippet of five lines or fewer", () => {
    for (const rows of [1, 3, 5]) expect(showLineNumbers({ ...block, rows })).toBe(false);
    expect(showLineNumbers({ ...block, rows: 6 })).toBe(true);
  });

  it("are never shown when the caller did not ask", () => {
    expect(showLineNumbers({ ...block, asked: false, rows: 400 })).toBe(false);
  });

  it("stay on a short excerpt that starts further down the file", () => {
    expect(showLineNumbers({ ...block, startLine: 120 })).toBe(true);
  });

  it("stay on a short block with a cited range", () => {
    expect(showLineNumbers({ ...block, highlighted: true })).toBe(true);
  });
});

describe("how much a folded code block shows", () => {
  it("keeps each caller's line count from the old metrics", () => {
    expect(collapsedRows(140)).toBe(7);
    expect(collapsedRows(240)).toBe(12);
    expect(collapsedRows(420)).toBe(22);
    expect(collapsedRows(520)).toBe(27);
  });

  it("never folds to fewer than three lines", () => {
    expect(collapsedRows(20)).toBe(3);
    expect(collapsedRows(0)).toBe(3);
  });
});
