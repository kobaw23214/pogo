import { describe, expect, it } from "vitest";
import { computed, createSSRApp, h, ref } from "vue";
import { renderToString } from "vue/server-renderer";
import { i18n, setLocale } from "@/i18n";
import { vTip } from "@/components/base/tip";
import { codeReviewKey, type CodeReviewContext } from "@/agent/codeReview";
import { reviewActionsKey } from "@/agent/reviewComments";
import type { CodeReview } from "@/api/types";
import CodeReviewSection from "./CodeReviewSection.vue";

async function render(review: CodeReview | null, opts: { hasChanges?: boolean; canSend?: boolean; available?: boolean } = {}) {
  setLocale("zh-CN");
  const ctx: CodeReviewContext = {
    available: computed(() => opts.available ?? true), review: computed(() => review), sessionId: computed(() => "s1"),
    refusal: ref(""), start: async () => true, cancel: async () => {}, setFinding: async () => true,
  };
  const app = createSSRApp({ render: () => h(CodeReviewSection, { hasChanges: opts.hasChanges ?? true, locate: async () => "shown" as const }) }).use(i18n);
  app.directive("tip", vTip);
  app.provide(codeReviewKey, ctx);
  app.provide(reviewActionsKey, { canComment: computed(() => opts.canSend ?? true), submit: async () => true });
  return renderToString(app);
}

describe("the review section of the changes panel", () => {
  it("offers a review where the conversation changed files, and says what it does", async () => {
    const html = await render(null);
    expect(html).toContain("评审这次改动");
    expect(html).toContain("只读的评审者");
    expect(await render(null, { available: false })).not.toContain("评审这次改动");
    // Nothing changed, nothing reviewed before: nothing to offer.
    expect(await render(null, { hasChanges: false })).not.toContain("data-testid=\"code-review\"");
  });

  it("says a review waits for the turn's end, or which files it reads, and can be stopped", async () => {
    const queued = await render({ id: "cr1", state: "queued", requested_at: 1, files: 2 });
    expect(queued).toContain("排在这一轮之后");
    expect(queued).toContain("code-review-stop");
    expect(await render({ id: "cr1", state: "running", requested_at: 1, started_at: 2, files: 2 })).toContain("正在评审 2 个文件");
  });

  it("lists the findings with how serious, where and why, the dismissed apart", async () => {
    const html = await render({
      id: "cr1", state: "done", requested_at: 1, finished_at: Date.now(), files: 1, summary: "一处问题。",
      findings: [
        { id: "f1", file: "calc.py", line: 3, severity: "high", title: "空列表时除以零", evidence: "average([]) 走到 total / 0" },
        { id: "f2", file: "calc.py", line: 1, end_line: 2, severity: "low", title: "标题可以更清楚", state: "sent" },
        { id: "f3", file: "calc.py", severity: "medium", title: "被忽略的", state: "dismissed" },
      ],
    });
    for (const want of ["评审发现 3 条", "一处问题。", "严重", "calc.py 第 3 行", "空列表时除以零", "依据：average([]) 走到 total / 0", "calc.py 第 1–2 行", "已交给对话", "已忽略 1 条", "修这一条", "在改动里看"]) {
      expect(html).toContain(want);
    }
    // Walked through with the arrows; a dismissed one is not in the list.
    expect(html).toContain("code-review-next");
    expect(html).not.toContain("被忽略的");
    // A page that cannot send offers no "修这一条".
    expect(await render({ id: "cr1", state: "done", requested_at: 1, files: 1, findings: [{ id: "f1", file: "a", line: 1, severity: "low", title: "x" }] }, { canSend: false })).not.toContain("修这一条");
  });

  it("says when it found nothing, and why it did not finish", async () => {
    expect(await render({ id: "cr1", state: "done", requested_at: 1, files: 1, findings: [] })).toContain("评审没有发现问题。");
    expect(await render({ id: "cr1", state: "failed", requested_at: 1, files: 1, code: "timeout" })).toContain("评审没有完成：超过了 10 分钟");
  });
});
