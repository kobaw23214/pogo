import { afterAll, afterEach, beforeAll, describe, expect, it, vi } from "vitest";
import { defineComponent, h, onMounted, onUnmounted, ref, type App } from "vue";
vi.mock("vue-i18n", () => ({ useI18n: () => ({ t: (key: string) => key }) }));
vi.mock("@/i18n", () => ({ gt: (key: string) => key }));
vi.mock("@/agent/useCitePopover", () => ({ useCitePopover: () => ({ bindRoot() {}, card: ref(null), cardId: "test-citation", dismissCard() {}, cancelHide() {}, scheduleHide() {}, onCardBlur() {}, onLocate() {}, canLocate: false, canOpenFile: false, onOpenFile() {}, positionCard() {} }) }));
vi.mock("@/agent/useInlineCiteFavicons", () => ({ useInlineCiteFavicons() {} }));
import MarkdownView from "./MarkdownView.vue";
import { blockRepairScopeKey } from "./blocks/blockRepair";
import { loadMath } from "./markdownMath";
import { flush, mountComponent } from "./websiteComponentTestHarness";

// A drawn block keeps its component across a render that changes what comes
// before it: a chart initialised once is not torn down and drawn again. The
// segments are named by where they start in the text, not by how many came
// before them — a displayed formula KaTeX refuses is lifted out of the prose
// only once KaTeX is in, and that adds segments ahead of the blocks after it.
const mounted: string[] = [];
const unmounted: string[] = [];
const Marker = (kind: string) => defineComponent({
  props: ["source", "settled", "conversation", "cut"],
  setup(props) {
    onMounted(() => mounted.push(`${kind}:${props.source}`));
    onUnmounted(() => unmounted.push(`${kind}:${props.source}`));
    return () => h("div", { "data-block": kind }, props.source);
  },
});
const Nothing = defineComponent({ setup: () => () => null });

const apps: App[] = [];
// The root is bound by a function ref, which reads HTMLElement: there is no
// DOM here.
beforeAll(() => {
  vi.stubGlobal("HTMLElement", class {});
});
afterEach(() => {
  apps.splice(0).forEach((app) => app.unmount());
});
afterAll(() => {
  vi.unstubAllGlobals();
});

describe("the segments of an answer", () => {
  it("keep the blocks after a formula mounted when the formula is lifted out of the prose", async () => {
    const source = "推导如下：\n\n$$\n\\frac{a}{b\n$$\n\n```echarts\n{\"series\": []}\n```\n\n所以成立。";
    const { app } = mountComponent(MarkdownView, "./MarkdownView.vue", { source }, (app) => {
      app.provide(blockRepairScopeKey, { sessionId: () => "s1" });
      app.component("EChartsDiagram", Marker("echarts"));
      app.component("MathBlock", Marker("math"));
      for (const name of ["MermaidDiagram", "DataTable", "MarkdownTable", "BlockPlaceholder", "CodeBlock", "CiteCard", "HTMLArtifact", "WebServiceArtifact", "ElImageViewer"]) app.component(name, Nothing);
    });
    apps.push(app);
    await flush();
    expect(mounted).toEqual(['echarts:{"series": []}']);
    // KaTeX arrives: the formula it refuses becomes a block of its own.
    await loadMath();
    await flush();
    expect(mounted).toEqual(['echarts:{"series": []}', "math:\\frac{a}{b"]);
    expect(unmounted).toEqual([]);
  });
});
