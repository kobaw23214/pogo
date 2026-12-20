import { describe, expect, it, vi } from "vitest";
import { computed, createSSRApp, h } from "vue";
import { renderToString } from "vue/server-renderer";
import { emptyLive } from "@/api/types";
import type { Exchange } from "@/agent/exchanges";
import { runActionsKey, type RunActions, usualWaitKey } from "@/agent/runActions";
import { i18n, setLocale } from "@/i18n";
import { SUPPORTED_LOCALES } from "@/i18n/locales";
import { runFallbackKey } from "@/agent/resumeLater";
import LiveWorkHeader from "./LiveWorkHeader.vue";

// The header ticks its clock on window; the server renderer has none.
vi.stubGlobal("window", { setInterval: () => 0, clearInterval() {} });

const exchange = { id: "x1", items: [] } as unknown as Exchange;
const actions = (canAct = true): RunActions => ({
  canAct: computed(() => canAct),
  models: computed(() => [{ id: "demo-model" }, { id: "demo-model-b" }]),
  currentModel: computed(() => "demo-model"),
  stop() {},
  retryWith() {},
});
async function render(waitedMs: number, provided: RunActions | null = actions(), usualMs?: number) {
  setLocale("zh-CN");
  const app = createSSRApp({ render: () => h(LiveWorkHeader, { exchange, live: emptyLive(), waitingForModel: true, waitingSince: Date.now() - waitedMs }) }).use(i18n);
  if (provided) app.provide(runActionsKey, provided);
  if (usualMs !== undefined) app.provide(usualWaitKey, computed(() => usualMs));
  return renderToString(app);
}

describe("the line under a question while the model has not answered", () => {
  it("says it is connecting for the first second, with no time", async () => {
    const html = await render(200);
    expect(html).toContain("正在连接模型");
    expect(html).toContain('data-wait="connecting"');
    expect(html).not.toContain("秒");
  });

  it("then waits for the model and counts whole seconds", async () => {
    const html = await render(3400);
    expect(html).toContain("等待模型响应");
    expect(html).toContain("3 秒");
    expect(html).not.toContain("停止");
  });

  it.each([false, true])("keeps the timer available to readers with a hook for the question's hover fade (waiting: %s)", async waitingForModel => {
    setLocale("zh-CN");
    const startedAt = Date.now() - 65_000;
    const app = createSSRApp({ render: () => h(LiveWorkHeader, {
      exchange: { ...exchange, startedAt }, live: emptyLive(), waitingForModel, waitingSince: startedAt,
    }) }).use(i18n);
    const html = await renderToString(app);
    const timer = html.match(/<span\b([^>]*data-testid="live-work-timer"[^>]*)>([^<]*)<\/span>/);
    expect(timer).not.toBeNull();
    expect(timer![1]).toMatch(/class="[^"]*\blivework-timer\b[^"]*"/);
    expect(timer![1]).not.toMatch(/\b(?:aria-hidden|hidden|inert|style)=/);
    expect(timer![2]).toBe("1 分 5 秒");
    expect(html).toContain('data-testid="live-work"');
  });

  it("keeps waiting quietly through the ordinary wait of a reasoning model", async () => {
    // r56 called this slow, with Stop and another model, and people read it as a timeout.
    const html = await render(12_300);
    expect(html).toContain("等待模型响应");
    expect(html).not.toContain("模型响应比平时慢");
    expect(html).not.toContain("停止");
  });

  it("says the model is slow past a minute, and offers Stop and another model", async () => {
    const html = await render(72_300);
    expect(html).toContain("模型响应比平时慢");
    expect(html).toContain("停止");
    expect(html).toContain("换个模型重试");
  });

  it("waits longer before calling it slow where this conversation's model is usually slower", async () => {
    expect(await render(72_300, actions(), 45_000)).not.toContain("模型响应比平时慢");
    expect(await render(92_300, actions(), 45_000)).toContain("模型响应比平时慢");
  });

  it("offers no ways out to someone who cannot act on the run", async () => {
    expect(await render(72_300, actions(false))).not.toContain("停止");
    expect(await render(72_300, null)).not.toContain("停止");
  });
});

// core-finish 9ea4ad7b: at a provider's limit the conversation goes on with
// the Agent's backup model; the line of that run says why it is that model.
describe("the line of a run that went on with the backup model", () => {
  const withFallback = async (fallback: { model: string; kind: string } | null) => {
    const app = createSSRApp({ render: () => h(LiveWorkHeader, { exchange, live: emptyLive(), waitingForModel: true, waitingSince: Date.now() - 3000 }) }).use(i18n);
    app.provide(runActionsKey, actions());
    app.provide(runFallbackKey, computed(() => fallback));
    return renderToString(app);
  };

  it("says the limit was reached and which model carries on", async () => {
    setLocale("zh-CN");
    expect(await withFallback({ model: "demo-fast", kind: "usage" })).toMatch(/data-testid="live-fallback"[^>]*>额度用完，已换到备用模型 demo-fast 接着做</);
    expect(await withFallback({ model: "demo-fast", kind: "balance" })).toContain("模型服务暂时用不了，已换到备用模型 demo-fast 接着做");
    expect(await withFallback(null)).not.toContain("live-fallback");
  });

  it("says it in every language", async () => {
    for (const locale of SUPPORTED_LOCALES) {
      setLocale(locale);
      const html = await withFallback({ model: "demo-fast", kind: "usage" });
      expect(html, locale).toContain('data-testid="live-fallback"');
      expect(html, locale).not.toContain("runNotice.");
    }
    setLocale("zh-CN");
  });
});
