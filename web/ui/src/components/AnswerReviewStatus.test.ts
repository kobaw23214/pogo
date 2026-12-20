import { describe, expect, it, vi } from "vitest";
import { createSSRApp, h } from "vue";
import { renderToString } from "vue/server-renderer";
import type { AnswerReview } from "@/api/types";
import { i18n, setLocale } from "@/i18n";
import AnswerReviewStatus from "./AnswerReviewStatus.vue";
import { tidy } from "./base/testing";

const stage: AnswerReview = { kind: "citation", state: "running", turn: 2, started_at: 1000 };
const render = (review: AnswerReview, props: Record<string, unknown> = {}) => renderToString(createSSRApp({ render: () => h(AnswerReviewStatus, { review, ...props }) }).use(i18n));

describe("compact answer review status", () => {
  it("renders the breathing dot, elapsed time and accessible status instead of internal instructions", async () => {
    setLocale("zh-CN"); const clock = vi.spyOn(Date, "now").mockReturnValue(9000);
    try {
      const html = await render(stage);
      expect(html).toContain("正在整理引用"); expect(html).toContain("8 秒");
      // "In progress" is the shared breathing dot (board 32), decorative beside the words.
      expect(html).toMatch(/class="[^"]*\bpg-dot\b[^"]*\breview-dot\b[^"]*"|class="[^"]*\breview-dot\b[^"]*\bpg-dot\b[^"]*"/); // Said through the page's announcer when it changes (ui-details 46), not a live region of its own.
      expect(html).not.toContain("aria-live");
      expect(html).not.toContain('role="status"'); expect(html).not.toContain("[pogo]");
    } finally { clock.mockRestore(); }
  });
  it.each(["completed", "fallback", "cancelled"] as const)("stops activity and labels the %s outcome", async state => {
    const html = await render({ ...stage, state, duration_ms: 30000, reason: state === "fallback" ? "timeout" : undefined });
    expect(html).toContain(`data-state="${state}"`); expect(html).not.toContain("pg-dot");
    expect(html).not.toContain("aria-busy"); expect(html).toContain("30 秒");
    expect(html).toContain(state === "completed" ? "引用检查完成" : state === "fallback" ? "引用整理超时，已保留原回答" : "引用整理已停止，已保留原回答");
  });
  it("notes an answer that cites nothing without calling it a review, and offers to add the citations where that can be done", async () => {
    setLocale("zh-CN");
    const note: AnswerReview = { kind: "citation", state: "missing", turn: 2, started_at: 1000, finished_at: 1000 };
    const offered = tidy(await render(note, { actionable: true }));
    expect(offered).toContain('data-state="missing"'); expect(offered).toContain("这次回答读过资料，但没有标出处");
    expect(offered).toMatch(/<button[^>]*data-testid="answer-review-add"[^>]*>补上引用<\/button>/);
    // Nothing ran and nothing is running: no spinner, no clock, no live region.
    expect(offered).not.toContain("pg-dot"); expect(offered).not.toContain("review-elapsed");
    expect(offered).not.toContain('role="status"'); expect(offered).not.toContain("aria-busy"); expect(offered).not.toContain("aria-live");
    // An older answer, or one with a run going, keeps the note and loses the offer.
    const plain = await render(note);
    expect(plain).toContain("这次回答读过资料，但没有标出处"); expect(plain).not.toContain("answer-review-add");
    setLocale("en");
    expect(await render(note, { actionable: true })).toContain("Add citations");
    setLocale("zh-CN");
  });
  it("says in how many places the answer restates what it read, and keeps the older note's words for notes without a count", async () => {
    setLocale("zh-CN");
    const note: AnswerReview = { kind: "citation", state: "missing", turn: 2, started_at: 1000, finished_at: 1000, places: 3 };
    const counted = tidy(await render(note, { actionable: true }));
    expect(counted).toContain("有 3 处说法和读过的资料对得上，但没有标出处");
    expect(counted).not.toContain("这次回答读过资料，但没有标出处");
    expect(counted).toMatch(/<button[^>]*data-testid="answer-review-add"[^>]*>补上引用<\/button>/);
    expect(await render({ ...note, places: undefined })).toContain("这次回答读过资料，但没有标出处");
    setLocale("en");
    expect(await render({ ...note, places: 1 })).toContain("1 statement matches what this answer read, with no source cited");
    expect(await render(note)).toContain("3 statements match what this answer read, with no source cited");
    setLocale("zh-CN");
  });
  it("writes a review's length like every other length, and nothing for one under a second", async () => {
    setLocale("zh-CN");
    expect(await render({ ...stage, state: "completed", duration_ms: 65400 })).toContain("1 分 5 秒");
    expect(await render({ ...stage, state: "completed", duration_ms: 400 })).not.toContain("review-elapsed");
  });
});
