import { afterEach, describe, expect, it } from "vitest";
import { createSSRApp, defineComponent, h } from "vue";
import { renderToString } from "@vue/server-renderer";
import { i18n, setLocale } from "@/i18n";
import CompactionCard from "./CompactionCard.vue";

afterEach(() => setLocale("zh-CN"));

describe("a finished compaction", () => {
  it("is a rule across the conversation, with the summary one click away", async () => {
    setLocale("zh-CN");
    const app = createSSRApp({
      render: () => h(CompactionCard, {
        state: "done",
        startedAt: 0,
        finishedAt: 38_000,
        result: "之前的 28 条消息已压缩成摘要",
        beforeTokens: 8710,
        afterTokens: 1930,
        instructions: "保留图表的需求",
        summary: "## 任务目标\n\n- 保留销售折线图的同比数据和交互。\n- 第二段只用于完整摘要。",
      }),
    }).use(i18n);
    app.component("ElIcon", defineComponent({ setup: (_, { slots }) => () => h("i", slots.default?.()) }));
    const html = await renderToString(app);
    expect(html).toContain('data-testid="compaction-rule"');
    expect(html).not.toContain("compaction-card");
    expect(html).toContain("之前的 28 条消息已压缩成摘要");
    expect(html).toMatch(/<button[^>]*aria-expanded="false"[^>]*>\s*查看摘要\s*<\/button>/);
    // Folded away until asked for: how much room it made, what it was asked to keep, the summary itself.
    expect(html).toMatch(/class="rule-body"[^>]*display:\s*none/);
    expect(html).toContain("上下文少了 78%（8.7K → 1.9K）");
    expect(html).toContain("保留图表的需求");
    expect(html).toContain("第二段只用于完整摘要。");
  });

  it("offers nothing to open when there is nothing behind it", async () => {
    const app = createSSRApp({ render: () => h(CompactionCard, { state: "done", startedAt: 0 }) }).use(i18n);
    const html = await renderToString(app);
    expect(html).toContain("之前的对话已压缩成摘要");
    expect(html).not.toContain("<button");
  });

  it("stays a card while it runs", async () => {
    const app = createSSRApp({ render: () => h(CompactionCard, { state: "running", startedAt: Date.now() }) }).use(i18n);
    app.component("ElIcon", defineComponent({ setup: (_, { slots }) => () => h("i", slots.default?.()) }));
    const html = await renderToString(app);
    expect(html).toContain("compaction-card");
    expect(html).toContain("正在压缩上下文");
    expect(html).not.toContain("compaction-rule");
  });
});

describe("a compaction the threshold started", () => {
  const render = async (props: Record<string, unknown>) => {
    const app = createSSRApp({ render: () => h(CompactionCard, { state: "running", startedAt: Date.now(), ...props }) }).use(i18n);
    app.component("ElIcon", defineComponent({ setup: (_, { slots }) => () => h("i", slots.default?.()) }));
    return renderToString(app);
  };

  it("promises to carry on when a message is waiting on it", async () => {
    const html = await render({ auto: true });
    expect(html).toContain("正在整理前面的对话");
    expect(html).toContain("对话变长了，整理好就接着做");
  });

  it("promises nothing to carry on in the gap after an answer: it says a message can be sent", async () => {
    const html = await render({ auto: true, idle: true });
    expect(html).toContain("正在整理前面的对话");
    expect(html).toContain("对话变长了，趁现在整理一下；可以接着发消息，整理好就开始");
    expect(html).not.toContain("整理好就接着做");
  });

  it("has the line in every language", async () => {
    for (const locale of ["en", "zh-TW", "ja", "ko", "de", "fr", "es"] as const) {
      await setLocale(locale);
      const html = await render({ auto: true, idle: true });
      expect(html, locale).not.toContain("idleHint");
      expect(html, locale).not.toContain("整理好就开始");
    }
  });
});
