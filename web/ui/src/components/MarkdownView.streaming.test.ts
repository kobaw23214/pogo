import { describe, expect, it, vi } from "vitest";
import { createSSRApp, defineComponent, h, ref, type Component } from "vue";
import { renderToString } from "vue/server-renderer";
vi.mock("vue-i18n", () => ({ useI18n: () => ({ t: (key: string) => key }) }));
vi.mock("@/i18n", () => ({ gt: (key: string) => key }));
vi.mock("@/agent/useCitePopover", () => ({ useCitePopover: () => ({ bindRoot() {}, card: ref(null), cardId: "test-citation", dismissCard() {}, cancelHide() {}, scheduleHide() {}, onCardBlur() {}, onLocate() {}, canLocate: false, canOpenFile: false, onOpenFile() {}, positionCard() {} }) }));
vi.mock("@/agent/useInlineCiteFavicons", () => ({ useInlineCiteFavicons() {} }));
vi.mock("./CodeBlock.vue", () => ({ default: defineComponent({ props: ["code", "lang"], setup: props => () => h("pre", { "data-language": props.lang }, props.code) }) }));
vi.mock("./MermaidDiagram.vue", () => ({ default: defineComponent({ setup: () => () => h("div", { "data-diagram": "mermaid" }) }) }));
vi.mock("./EChartsDiagram.vue", () => ({ default: defineComponent({ setup: () => () => h("div", { "data-diagram": "echarts" }) }) }));
import MarkdownView from "./MarkdownView.vue";

const render = (props: Record<string, unknown>) => renderToString(createSSRApp({ render: () => h(MarkdownView as Component, props) }));

describe("an answer while it is being written", () => {
  it("ends its text with a dot, and fades in what just arrived", async () => {
    const html = await render({ source: "这个工作区结构清晰", streaming: true });
    expect(html).toContain('<span class="pg-stream-dot" aria-hidden="true"></span>');
    expect(html).toMatch(/<span class="pg-fresh" style="animation-delay:-\d+ms">这个工作区结构清晰<\/span><span class="pg-stream-dot"/);
  });

  it("has no dot and no fade once it is complete", async () => {
    const html = await render({ source: "这个工作区结构清晰", streaming: false });
    expect(html).not.toContain("pg-stream-dot");
    expect(html).not.toContain("pg-fresh");
  });

  it("does not fade in a long answer it was opened in the middle of", async () => {
    const html = await render({ source: "长".repeat(300), streaming: true });
    expect(html).not.toContain("pg-fresh");
    expect(html).toContain("pg-stream-dot");
  });

  it("puts the dot after the last word of a list", async () => {
    const html = await render({ source: "要点：\n\n- 第一\n- 第二", streaming: true });
    expect(html).toMatch(/第二<\/span><span class="pg-stream-dot"[^>]*><\/span><\/li>/);
  });

  it("holds an unfinished chart's place with a placeholder in the frame it will have", async () => {
    const html = await render({ source: "看图：\n\n```mermaid\nflowchart TD\n  A --> B", streaming: true });
    expect(html).toContain("pg-block");
    expect(html).toContain("contentBlock.diagram.flowchart");
    expect(html).toContain("contentBlock.generating");
    expect(html).toContain('aria-busy="true"');
    expect(html).not.toContain("flowchart TD");
    expect(html).not.toContain('data-diagram="mermaid"');
    // The text before it has no dot: the block says it is being written.
    expect(html).not.toContain("pg-stream-dot");
  });

  it("draws a chart in place once text follows it", async () => {
    const html = await render({ source: "```mermaid\nflowchart TD\n  A --> B\n```\n\n接着说", streaming: true });
    expect(html).toContain('data-diagram="mermaid"');
    expect(html).not.toContain("contentBlock.generating");
  });

  it("gives every kind of unfinished block its name", async () => {
    const cases: [string, string][] = [
      ["```echarts\n{\"series\": [", "contentBlock.chart"],
      ["```math\nE = mc", "contentBlock.formula"],
      ["```csv\na,b\n1,", "contentBlock.table"],
      ["| 名称 | 值 |\n| --- | --- |\n| 数据库 | ex", "contentBlock.table"],
      ["```html-preview\n<div>", "contentBlock.page"],
    ];
    for (const [source, label] of cases) {
      const html = await render({ source, streaming: true });
      expect(html, source).toContain(label);
      expect(html, source).toContain("contentBlock.generating");
    }
  });

  it("waits for a fence's name before showing anything for it", async () => {
    for (const source of ["看图：\n\n```mer", "看图：\n\n```"]) {
      const html = await render({ source, streaming: true });
      expect(html, source).not.toContain("data-language");
      expect(html, source).not.toContain("contentBlock.generating");
    }
    const named = await render({ source: "看图：\n\n```mermaid\n", streaming: true });
    expect(named).toContain("contentBlock.generating");
  });

  it("streams a code block's text in its own frame", async () => {
    const html = await render({ source: "```python\ndef summarize(items):\n    return", streaming: true });
    expect(html).toContain('data-language="python"');
    expect(html).toContain("def summarize(items):");
    expect(html).not.toContain("contentBlock.generating");
  });
});
