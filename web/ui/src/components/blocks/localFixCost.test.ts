import { describe, expect, it, vi } from "vitest";
import { firstAccepted, type BlockCheck } from "./blockRepair";
import { mathCandidates } from "./mathFixes";
import { mermaidCandidates } from "./mermaidFixes";
import { tolerantJSON } from "./tolerantJSON";

// What the local fixes cost on a block written to make them slow, at the
// largest a block may be (64 KiB): they run on the page's own thread, every
// time the block is drawn, for every reader. A pattern that backtracks over a
// long line took seconds here. Each must finish well under a second — the
// bound is generous for a loaded machine; the work itself takes milliseconds.
const CAP = 64 * 1024;
const BOUND_MS = 1_000;

/** head, filler repeated, tail: as close to the cap as filler allows. */
function fill(head: string, filler: string, tail = ""): string {
  const room = CAP - new TextEncoder().encode(head + tail).byteLength;
  return head + filler.repeat(Math.floor(room / new TextEncoder().encode(filler).byteLength)) + tail;
}
function elapsed(work: () => unknown): number {
  const start = performance.now();
  work();
  return performance.now() - start;
}
const json = (text: string) => {
  const fixed = tolerantJSON(text);
  return fixed === null ? [] : [fixed];
};
// A check that refuses everything at once: what is timed is the fixes.
const refuse = (): BlockCheck<never> => ({ ok: false, error: "refused" });

const half = CAP / 2 - 16;
const hostile: Record<"mermaid" | "json" | "math", [string, string][]> = {
  mermaid: [
    ["a node id run into an unclosed full-width bracket", "flowchart TD\n  " + "a".repeat(half) + "【" + "b".repeat(half)],
    ["many node ids before unclosed full-width brackets", fill("flowchart TD\n  ", "a【")],
    ["a run of dashes before a full-width bar", fill("flowchart TD\n  ", "-", "｜c")],
    ["a closing fence with a long run of spaces after it", fill("flowchart TD\n  A --> B\n```", " ", "y")],
    ["an opening fence with a long run of spaces after it", fill("```", " ", "y\nflowchart TD")],
    ["a subgraph title with a long gap in it", fill("flowchart TD\n  subgraph a", " ", "b")],
  ],
  json: [
    ["a long run of backticks", fill("", "`", "y")],
    ["an opening fence with no line break after it", fill("```", "`", "{")],
    ["blank lines after the call that follows an option", fill("option = {};\nmyChart.setOption(option)", "  \n", "y")],
  ],
  math: [
    ["a long gap before the end", fill("x", " ", "y")],
    ["a long gap of line breaks", fill("x", " \n", "y")],
  ],
};

describe("the local fixes, on a block written to make them slow", () => {
  it.each(hostile.mermaid)("mermaid: %s", (_, source) => {
    expect(elapsed(() => mermaidCandidates(source))).toBeLessThan(BOUND_MS);
  });
  it.each(hostile.json)("a chart or a table: %s", (_, source) => {
    expect(elapsed(() => tolerantJSON(source))).toBeLessThan(BOUND_MS);
  });
  it.each(hostile.math)("a formula: %s", (_, source) => {
    expect(elapsed(() => mathCandidates(source))).toBeLessThan(BOUND_MS);
  });
});

describe("the page's path, which tries no local fix on a block past their limits", () => {
  const kinds: [string, (text: string) => string[], [string, string][]][] = [
    ["mermaid", mermaidCandidates, hostile.mermaid],
    ["a chart or a table", json, hostile.json],
    ["a formula", mathCandidates, hostile.math],
  ];
  it.each(kinds)("%s: every hostile block at the cap is decided fast", (_, fixes, blocks) => {
    for (const [, source] of blocks) {
      expect(new TextEncoder().encode(source).byteLength).toBeLessThanOrEqual(CAP);
      expect(elapsed(() => firstAccepted(source, fixes, refuse))).toBeLessThan(BOUND_MS);
    }
  });

  it("goes straight on for a block with a line of more than 2,000 characters, or of more than 16 KiB", () => {
    const fixes = vi.fn((text: string) => [text + " fixed"]);
    const longLine = "flowchart TD\n  " + "a".repeat(2_001);
    const large = "flowchart TD\n" + "  A --> B\n".repeat(1_700);
    for (const source of [longLine, large]) {
      const verdict = firstAccepted(source, fixes, refuse);
      expect(verdict).toMatchObject({ ok: false, error: "refused" });
    }
    expect(fixes).not.toHaveBeenCalled();
    // Within both, the fixes are tried as before.
    firstAccepted("flowchart TD\n  " + "a".repeat(1_990), fixes, refuse);
    expect(fixes).toHaveBeenCalledTimes(1);
  });
});
