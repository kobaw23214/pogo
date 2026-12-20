import { beforeEach, describe, expect, it } from "vitest";
import { gt, setLocale } from "@/i18n";
import { PREVIEW_DOT, previewPath, previewPhase, previewUntil } from "./previewModel";

beforeEach(async () => { await setLocale("zh-CN"); });

describe("a preview, as a card and the service's page say it", () => {
  it("runs, is being built, did not start, or its newest change did not while the one before runs", () => {
    expect(previewPhase({ state: "ready", ready: true })).toBe("running");
    expect(previewPhase({ state: "queued" })).toBe("building");
    expect(previewPhase({ state: "building", ready: true })).toBe("building");
    expect(previewPhase({ state: "failed" })).toBe("failed");
    expect(previewPhase({ state: "failed", ready: true })).toBe("stale");
    expect(previewPhase({ state: "inactive" })).toBe("stopped");
    expect(PREVIEW_DOT).toEqual({ running: "running", building: "starting", stale: "attention", failed: "failed", stopped: "stopped" });
  });

  it("is viewed at this page's own address, and nothing else is taken for one", () => {
    expect(previewPath("wp_0123456789abcdef0123456789abcdef")).toBe("/_pogo/workspace/wp_0123456789abcdef0123456789abcdef/");
    for (const id of [undefined, "", "wu_1", "wp_0123", "wp_0123456789ABCDEF0123456789ABCDEF", "wp_0123456789abcdef0123456789abcdef/../x", "https://x.test/"]) {
      expect(previewPath(id)).toBe("");
    }
  });

  it("stops at a clock time unless it is used", () => {
    const at = new Date(2026, 10, 27, 18, 5).toISOString();
    expect(previewUntil(at, "zh-CN")).toBe("18:05");
    expect(previewUntil("", "zh-CN")).toBe("");
    expect(previewUntil(undefined, "en")).toBe("");
    expect(gt("webServicePanel.agentPreview.until", { time: "18:05" })).toBe("18:05 自动停止");
    expect(gt("webServiceSteps.previewCard.until", { time: "18:05" })).toBe("18:05 自动停止");
  });

  it("says whose preview runs in every language, and keeps the title apart from the phase", async () => {
    for (const locale of ["zh-CN", "en", "ja", "ko", "zh-TW", "de", "fr", "es"]) {
      await setLocale(locale);
      for (const key of ["of.running", "of.building", "of.stale", "of.failed", "of.stopped", "mine.running", "mine.building", "mine.stale", "mine.failed", "mine.stopped", "inSession", "otherSession", "thisSession", "open", "stop", "region"]) {
        expect(gt(`webServicePanel.agentPreview.${key}`), `${locale} ${key}`).not.toBe(`webServicePanel.agentPreview.${key}`);
      }
      for (const key of ["title", "running", "building", "stale", "failed", "stopped", "open", "stop", "label"]) {
        expect(gt(`webServiceSteps.previewCard.${key}`, { name: "n", line: "l" }), `${locale} ${key}`).not.toBe(`webServiceSteps.previewCard.${key}`);
      }
    }
    await setLocale("zh-CN");
    expect(gt("webServicePanel.agentPreview.of.running", { who: "代码讲解" })).toBe("代码讲解的预览在运行");
    expect(gt("webServicePanel.agentPreview.mine.building")).toBe("你的预览正在更新");
    expect(gt("webServiceSteps.previewCard.title", { name: "订单接口" })).toBe("订单接口 · 预览");
  });
});
