import { beforeAll, describe, expect, it, vi } from "vitest";
import { createSSRApp, defineComponent, h, ref, type Component } from "vue";
import { renderToString } from "vue/server-renderer";
vi.mock("vue-i18n", () => ({ useI18n: () => ({ t: (key: string) => key }) }));
vi.mock("@/i18n", () => ({ gt: (key: string) => key }));
vi.mock("@/agent/useCitePopover", () => ({ useCitePopover: () => ({ bindRoot() {}, card: ref(null), cardId: "test-citation", dismissCard() {}, cancelHide() {}, scheduleHide() {}, onCardBlur() {}, onLocate() {}, canLocate: false, canOpenFile: false, onOpenFile() {}, positionCard() {} }) }));
vi.mock("@/agent/useInlineCiteFavicons", () => ({ useInlineCiteFavicons() {} }));
vi.mock("./CodeBlock.vue", () => ({ default: defineComponent({ props: ["code", "lang"], setup: (props) => () => h("pre", { "data-language": props.lang }, props.code) }) }));
// Each drawn block as a marker of what MarkdownView gave it.
const blocks = vi.hoisted(() => ({
  marker: (kind: string) => async () => {
    const { defineComponent, h } = await import("vue");
    // __esModule: two of them come through defineAsyncComponent, which takes
    // a module's default export only when the module says it is one.
    return {
      __esModule: true,
      default: defineComponent({
        props: ["source", "settled", "conversation", "format", "cut"],
        setup: (props) => () => h("div", { "data-block": kind, "data-settled": String(props.settled), "data-conversation": String(props.conversation), "data-cut": String(!!props.cut) }, props.source),
      }),
    };
  },
}));
vi.mock("./MermaidDiagram.vue", blocks.marker("mermaid"));
vi.mock("./EChartsDiagram.vue", blocks.marker("echarts"));
vi.mock("./MathBlock.vue", blocks.marker("math"));
vi.mock("./DataTable.vue", blocks.marker("table"));
import MarkdownView from "./MarkdownView.vue";
import PlanCard from "./PlanCard.vue";
import { blockRepairScopeKey } from "./blocks/blockRepair";
import { loadMath } from "./markdownMath";

async function render(props: Record<string, unknown>, sessionId?: string, component: Component = MarkdownView as Component) {
  const app = createSSRApp({ render: () => h(component, props) });
  if (sessionId) app.provide(blockRepairScopeKey, { sessionId: () => sessionId });
  return renderToString(app);
}

beforeAll(async () => {
  await loadMath();
});

describe("which blocks of an answer may be written again", () => {
  it("gives every drawn block of a conversation's answer its conversation, and says when the answer is complete", async () => {
    const source = "```echarts\n{}\n```\n\n```mermaid\nflowchart TD\n```\n\n```math\nx\n```\n\n```json-table\n[]\n```\n\n接着说";
    const done = await render({ source }, "s1");
    for (const kind of ["echarts", "mermaid", "math", "table"]) {
      expect(done, kind).toMatch(new RegExp(`data-block="${kind}" data-settled="true" data-conversation="s1"`));
    }
    const streaming = await render({ source, streaming: true }, "s1");
    expect(streaming).toMatch(/data-block="echarts" data-settled="false" data-conversation="s1"/);
  });

  it("gives none anywhere else: no conversation on the page, or a saved material", async () => {
    const source = "```echarts\n{}\n```\n\n接着说";
    expect(await render({ source })).toMatch(/data-block="echarts" data-settled="true" data-conversation="null"/);
    // A saved material draws no chart at all.
    expect(await render({ source, passive: true }, "s1")).not.toContain("data-block=");
  });

  it("lifts a displayed formula KaTeX refuses out of the prose of a conversation's answer, to be mended as a block", async () => {
    const source = "推导如下：\n\n$$\n\\frac{a}{b\n$$\n\n所以成立。";
    const html = await render({ source }, "s1");
    expect(html).toMatch(/<div data-block="math" data-settled="true" data-conversation="s1"[^>]*>\\frac\{a\}\{b<\/div>/);
    expect(html).not.toContain("math-block-error");
    expect(html).toContain("推导如下");
    expect(html).toContain("所以成立");
  });

  it("leaves a formula KaTeX typesets in the prose, and a refused one there too where nothing can be asked", async () => {
    const good = await render({ source: "$$\nx^2\n$$" }, "s1");
    expect(good).toContain('class="math-block"');
    expect(good).not.toContain("data-block=");
    const elsewhere = await render({ source: "$$\n\\frac{a}{b\n$$" });
    expect(elsewhere).toContain("math-block-error");
    expect(elsewhere).not.toContain("data-block=");
  });
});

// markdown-it carries a fence that is never closed on to the end of the text:
// an answer stopped inside a block, or one that ran out of room in it, ends
// in a block that is only part of what it was going to be. A model would
// complete it, and the page would call that "written again". Such a block is
// told apart by its closing line, read the way markdown-it reads one.
describe("a block the answer stopped inside", () => {
  const cut = (html: string) => [...html.matchAll(/data-block="(\w+)"[^>]*data-cut="(\w+)"/g)].map((m) => `${m[1]}:${m[2]}`);

  it("is told from one that was closed", async () => {
    const html = await render({ source: "```echarts\n{}\n```\n\n说明\n\n```mermaid\nflowchart TD\n  A --> B" }, "s1");
    expect(cut(html)).toEqual(["echarts:false", "mermaid:true"]);
  });

  it("counts every closing line markdown-it accepts as closed", async () => {
    const closed = [
      ["a longer fence", "```echarts\n{}\n`````"],
      ["a tilde fence", "~~~echarts\n{}\n~~~"],
      ["spaces and a tab after the closing fence", "```echarts\n{}\n```  \t\n\n接着说"],
      ["line ends written CRLF", "```echarts\r\n{}\r\n```\r\n\r\n接着说"],
      ["a closing fence indented by three spaces", "```echarts\n{}\n   ```"],
      ["a block at the very end, closed", "说明\n\n```echarts\n{}\n```"],
      ["a block at the very end, closed, with a line break after it", "说明\n\n```echarts\n{}\n```\n"],
    ];
    for (const [what, source] of closed) {
      expect(cut(await render({ source }, "s1")), what).toEqual(["echarts:false"]);
    }
  });

  it("counts a line markdown-it does not close on as no closing at all", async () => {
    const open = [
      ["no closing line", "```echarts\n{\"a\": 1"],
      ["no closing line, a line break at the end", "```echarts\n{\"a\": 1\n"],
      ["a shorter closing fence", "````echarts\n{}\n```"],
      ["the other kind of fence", "```echarts\n{}\n~~~"],
      ["a closing fence indented by four spaces", "```echarts\n{}\n    ```"],
      ["words after the closing fence", "```echarts\n{}\n``` 完"],
    ];
    for (const [what, source] of open) {
      expect(cut(await render({ source }, "s1")), what).toEqual(["echarts:true"]);
    }
  });
});

// The server writes a block again only when it is one of the conversation's
// own (web/diagram_repair.go). What the page draws from text the server does
// not keep has no conversation to ask under: the part of an answer a person
// stopped, which only this page holds, and a plan waiting for a decision,
// which the person may have edited.
describe("text the server does not keep", () => {
  it("gives no conversation to the blocks of an answer the page alone holds", async () => {
    const html = await render({ source: "```echarts\n{}\n```", unsaved: true }, "s1");
    expect(html).toMatch(/data-block="echarts" data-settled="true" data-conversation="null"/);
  });

  it("gives no conversation to the blocks of a plan waiting for a decision", async () => {
    const request = {
      request_id: "r1", call_id: "c1", revision: 1, deadline: 0,
      questions: [{ id: "plan_decision", header: "计划", question: "同意吗？", multi_select: false, options: [{ label: "a", description: "" }, { label: "b", description: "" }] }],
      plan: { title: "图", plan: "## 步骤\n\n```echarts\n{}\n```" },
    };
    const html = await render({ request }, "s1", PlanCard as Component);
    expect(html).toMatch(/data-block="echarts"[^>]*data-conversation="null"/);
  });
});
