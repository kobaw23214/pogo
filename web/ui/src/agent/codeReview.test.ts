import { describe, expect, it } from "vitest";
import type { CodeReview, CodeReviewFinding } from "@/api/types";
import { dismissedFindings, findingMessage, openFindings, reviewActive, samePath } from "./codeReview";

const finding = (extra: Partial<CodeReviewFinding> = {}): CodeReviewFinding =>
  ({ id: "f1", file: "src/calc.py", line: 3, severity: "high", title: " 空列表时除以零 ", evidence: " average([]) 走到 total / 0 ", ...extra });

describe("a review of the changes, on the page", () => {
  it("is active while it waits for the turn's end or runs", () => {
    const review = (state: CodeReview["state"]): CodeReview => ({ id: "cr1", state, requested_at: 1, files: 1 });
    expect(reviewActive(review("queued"))).toBe(true);
    expect(reviewActive(review("running"))).toBe(true);
    for (const state of ["done", "failed", "cancelled"] as const) expect(reviewActive(review(state))).toBe(false);
    expect(reviewActive(null)).toBe(false);
  });

  it("walks the findings not dismissed, in the list's order, and keeps the dismissed apart", () => {
    const review: CodeReview = {
      id: "cr1", state: "done", requested_at: 1, files: 2,
      findings: [finding(), finding({ id: "f2", state: "dismissed" }), finding({ id: "f3", state: "sent" })],
    };
    expect(openFindings(review).map((f) => f.id)).toEqual(["f1", "f3"]);
    expect(dismissedFindings(review).map((f) => f.id)).toEqual(["f2"]);
    expect(openFindings(null)).toEqual([]);
  });

  it("sends a finding back as one message: what is asked, where, how serious, and what it rests on", () => {
    const words = {
      head: (at: string, severity: string, title: string) => `请修这一条评审意见：${at}（${severity}）\n${title}`,
      evidence: (text: string) => `依据：${text}`,
      at: (f: CodeReviewFinding) => `${f.file} 第 ${f.line} 行`,
      severity: () => "严重",
    };
    expect(findingMessage(finding(), words)).toBe("请修这一条评审意见：src/calc.py 第 3 行（严重）\n空列表时除以零\n依据：average([]) 走到 total / 0");
    expect(findingMessage(finding({ evidence: "  " }), words)).toBe("请修这一条评审意见：src/calc.py 第 3 行（严重）\n空列表时除以零");
  });

  it("takes a path with or without ./ for the same file", () => {
    expect(samePath("./src/a.py", "src/a.py")).toBe(true);
    expect(samePath("src/a.py", "src/b.py")).toBe(false);
  });
});
