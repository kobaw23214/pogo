import { describe, expect, it } from "vitest";
import { createSSRApp, defineComponent, h } from "vue";
import { renderToString } from "vue/server-renderer";
import { ElButton, ElDialog, ID_INJECTION_KEY, ZINDEX_INJECTION_KEY } from "element-plus";
import { i18n, setLocale } from "@/i18n";
import CommandTokenIcon from "./CommandTokenIcon.vue";
import ContextMeter from "./ContextMeter.vue";
import SlashCommandMenu from "./SlashCommandMenu.vue";

async function render(component: unknown, props: Record<string, unknown>) {
  await setLocale("zh-CN");
  const app = createSSRApp({ render: () => h(component as Parameters<typeof h>[0], props) });
  app.use(i18n);
  app.provide(ID_INJECTION_KEY, { prefix: 1024, current: 0 });
  app.provide(ZINDEX_INJECTION_KEY, { current: 0 });
  app.component("el-dialog", ElDialog);
  app.component("el-button", ElButton);
  app.component("el-popover", defineComponent({ setup(_, { slots }) { return () => h("div", [slots.reference?.(), slots.default?.()]); } }));
  app.component("el-icon", defineComponent({ setup(_, { slots }) { return () => h("i", slots.default?.()); } }));
  return renderToString(app);
}

// Walkthrough 23: tokens are written one way across the panel and its ring
// ("11.0k / 200k"); the ring said "11.0K" and the bill "83.1K" beside it.
describe("one way of writing tokens", () => {
  it("has no second formatter in the ring writing an upper-case K", async () => {
    const { readFileSync } = await import("node:fs");
    const source = readFileSync(new URL("./ContextMeter.vue", import.meta.url), "utf8");
    expect(source).not.toMatch(/\}K`/);
    expect(source).toMatch(/formatTokens\(n\)/);
  });
});

describe("actual context displays", () => {
  it("draws the supplied percentage instead of the previous fixed three-quarter arc", async () => {
    const html = await render(CommandTokenIcon, { kind: "command", contextPercent: 12.5 });
    expect(html).toContain('stroke-dasharray="12.5 100"');
    expect(html).not.toContain("M12 3.5a8.5");
  });
  it.each([null, undefined])("an unknown reading %s renders the neutral ring without a progress segment", async value => {
    const html = await render(CommandTokenIcon, { kind: "command", contextPercent: value });
    expect(html).toContain('opacity=".3"');
    expect(html).not.toContain("stroke-dasharray");
  });
  it("the open slash menu forwards the live reading to its icon", async () => {
    const html = await render(SlashCommandMenu, { id: "commands", selectedId: "compact", contextPercent: 36,
      items: [{ id: "compact", kind: "command", label: "压缩", description: "36,000/100,000 tokens", value: "/compact " }] });
    expect(html).toContain('stroke-dasharray="36 100"');
    expect(html).toContain("36,000/100,000 tokens");
  });
  it("the context meter preserves a 500-token measured input despite a 5,000-token overhead estimate", async () => {
    const html = await render(ContextMeter, { used: 500, window: 100000, overhead: 5000, messages: [], results: {} });
    // The head says the share first, then the numbers behind it (ui-details 26).
    expect(html).toMatch(/data-testid="context-total"[^>]*>500 \/ 100k<\/span>/);
    expect(html).toMatch(/data-testid="context-reading-source"[^>]*>最近一次模型请求的实测输入/);
    expect(html).not.toMatch(/data-testid="context-total"[^>]*>~?5\.0k/);
  });
  it("a reopened session with a zero API count visibly labels its estimate", async () => {
    const html = await render(ContextMeter, { used: 0, window: 100000, overhead: 10000, messages: [], results: {} });
    expect(html).toMatch(/data-testid="context-total"[^>]*>~10\.0k \/ 100k<\/span>/);
    expect(html).toMatch(/data-testid="context-reading-source"[^>]*>约数：当前模型尚无实测/);
  });
  it("empty unknown data does not claim all capacity is free", async () => {
    const html = await render(ContextMeter, { used: 0, window: 100000, overhead: 0, messages: [], results: {} });
    expect(html).toMatch(/class="cb-big"[^>]*>还没有读数<\/span>/);
    expect(html).not.toContain('data-testid="context-total"');
    expect(html).toMatch(/data-testid="context-reading-source"[^>]*>暂无上下文测量/);
    // No reading is not "everything is free": there is no bar and no list to say so.
    expect(html).not.toContain('data-testid="context-bar"');
    expect(html).not.toContain('data-testid="context-rows"');
  });
});
