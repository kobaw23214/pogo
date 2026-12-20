import { afterEach, describe, expect, it } from "vitest";
import { formatDiveMs, type DiveReport } from "@/agent/diveTiming";
import { gt, setLocale, SUPPORTED_LOCALES } from "@/i18n";
import { renderWithWords, textOf } from "./markupTesting";
import DiveTiming from "./DiveTiming.vue";

const report: DiveReport = {
  totalMs: 8000, modelMs: 6000, firstMs: 3800, afterMs: 1700,
  observeMs: 1200, actMs: 600, otherMs: 200, modelCalls: 2, legacy: false, partial: false,
  steps: [
    { id: "private-step", kind: "observe", label: "读取画面", atMs: 0, totalMs: 1200, modelMs: 0, executionMs: 1200, captureMs: 147, waitMs: 220 },
    { id: "second", kind: "act", label: "键盘操作", atMs: 1200, totalMs: 6100, modelMs: 5500, executionMs: 600,
      model: "visual-model", ttfbMs: 92, firstMs: 3800, afterMs: 1700, thinkingMs: 400, outputMs: 300,
      inputTokens: 912, outputTokens: 22, reasoningTokens: 7, cacheRead: 0, attempt: 2 },
    { id: "third", kind: "decision", label: "模型决策", atMs: 7300, totalMs: 500, modelMs: 500, executionMs: 0, status: "cancelled" },
  ],
};
const render = (patch: Partial<DiveReport> = {}) => renderWithWords(DiveTiming, { report: { ...report, ...patch } });
afterEach(() => setLocale("zh-CN"));

describe("computer timing in the expanded work log", () => {
  it("uses one scale for exclusive phases and nests first-token timing in the model duration", async () => {
    setLocale("zh-CN");
    const html = await render();
    const summary = textOf(html.split("<details")[0]);
    expect(summary).toContain("总耗时 " + formatDiveMs(8000));
    expect(summary).toContain("模型 2 次 " + formatDiveMs(6000) + " 75%");
    expect(summary).toContain("等待首个 token " + formatDiveMs(3800));
    expect(summary).toContain("首个 token 后 " + formatDiveMs(1700));
    expect(summary).toContain("未分段 " + formatDiveMs(500));
    expect(summary).toContain("读屏 " + formatDiveMs(1200) + " 15%");
    expect(summary).toContain("执行动作 " + formatDiveMs(600) + " 7.5%");
    expect(summary).toContain("其他 " + formatDiveMs(200) + " 2.5%");
    expect(html.match(/class="track"/g)).toHaveLength(4);
    expect(html).toContain("width:75%");
  });

  it("collapses the detailed list, preserves measured zeros and never renders internal IDs", async () => {
    const html = await render();
    expect(html).toMatch(/<details[^>]*>\s*<summary/);
    expect(html).not.toMatch(/<details[^>]* open|private-step/);
    const text = textOf(html.split("<details")[1]);
    expect(text).toContain("第 2 次尝试");
    expect(text).toContain("首字节 " + formatDiveMs(92));
    expect(text).toContain("采集 " + formatDiveMs(147));
    expect(text).toContain("缓存读取 0");
    expect(text).toContain("已取消");
    expect(text).toContain("visual-model");
  });

  it("identifies partial or restored data without inventing absent measurements", async () => {
    const html = await render({ legacy: true, partial: true, firstMs: 0, afterMs: 0, steps: [] });
    expect(textOf(html)).toContain("由历史记录还原");
    expect(textOf(html)).toContain("部分记录");
    expect(html).not.toMatch(/<details|首个 token|NaN/);
    expect(await render({ totalMs: 0 })).not.toContain('data-testid="dive-timing"');
  });

  it("distinguishes a second model decision from multiple HTTP attempts", async () => {
    const steps = report.steps.map((step, index) => ({ ...step, httpAttempts: [1, 3, undefined][index] }));
    const html = await render({ steps });
    expect(textOf(html)).toContain("第 2 次尝试");
    expect(textOf(html)).toContain("HTTP 尝试 3 次");
    expect(html.match(/class="http-attempts"/g)).toHaveLength(1);
  });

  it("separates recorded pauses from the work without adding a row to reports that have none", async () => {
    const html = await render({ pauseMs: 1600, totalMs: 9600, steps: [...report.steps, {
      id: "pause", kind: "pause", label: "暂停", atMs: 8000, totalMs: 1600, modelMs: 0, executionMs: 0,
    }] });
    expect(textOf(html.split("<details")[0])).toContain("暂停 " + formatDiveMs(1600) + " 16.7%");
    expect(textOf(html.split("<details")[1])).toContain("暂停");
    expect(html.match(/class="track"/g)).toHaveLength(5);
    expect(await render({ pauseMs: 0 })).not.toContain("暂停");
  });

  it.each(SUPPORTED_LOCALES)("localizes labels and safely escapes a step title in %s", async locale => {
    setLocale(locale);
    const html = await render({ steps: [{ ...report.steps[1], label: "<em>unsafe</em>", status: "rejected", httpAttempts: 2 }] });
    expect(html).not.toMatch(/diveTiming\.|<em>|\{n\}|NaN/);
    expect(html).toContain("&lt;em&gt;");
    expect(html).toContain("HTTP");
    for (const key of ["click", "doubleClick", "rightClick", "drag", "move", "unattributed", "pause"]) {
      expect(gt("diveTiming." + key)).not.toMatch(/^diveTiming\./);
    }
  });
});
