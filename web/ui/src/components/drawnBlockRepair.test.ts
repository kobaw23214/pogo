import * as Vue from "vue";
import { createRenderer, defineComponent, h, nextTick, type App, type Component } from "vue";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { DiagramRepair } from "@/api/types";

// Each drawn block of an answer through the mechanism they share
// (blocks/blockRepair.ts), mounted on a small host tree: the look while a
// model writes it again, the drawing with its note once one has, the failure
// with its way to retry, and nothing asked when the block was mended here or
// its answer is still being written. The runtimes are stand-ins: what is
// drawn is recorded, not painted.
const mock = vi.hoisted(() => ({
  repairDiagram: vi.fn(),
  parseMermaid: vi.fn(),
  renderMermaid: vi.fn(),
  setOption: vi.fn(),
  copied: [] as unknown[],
}));
vi.mock("vue-i18n", () => ({ useI18n: () => ({ t: (key: string) => key, locale: { value: "zh-CN" } }) }));
vi.mock("@/i18n", () => ({ gt: (key: string) => key }));
vi.mock("@/api/client", () => ({ api: { repairDiagram: mock.repairDiagram } }));
vi.mock("@/theme", async () => {
  const { ref } = await import("vue");
  return { themeVersion: ref(0), diagramPaletteVersion: ref(0), isDark: ref(false), cssVar: (_name: string, fallback: string) => fallback };
});
vi.mock("@/components/base/toast", () => ({ toast() {} }));
vi.mock("./blocks/useBlockFullscreen", async () => {
  const { ref } = await import("vue");
  return { useBlockFullscreen: () => ({ fullscreen: ref(false), toggle() {} }) };
});
vi.mock("./echartsRuntime", () => ({
  getECharts: async () => ({ init: () => ({ setOption: mock.setOption, resize() {}, dispose() {} }) }),
  echartsTheme: () => ({}),
}));
vi.mock("./mermaidRuntime", () => ({
  parseMermaid: mock.parseMermaid,
  renderMermaid: mock.renderMermaid,
  resetMermaidTheme() {},
}));
vi.mock("./markdownMath", () => ({
  MAX_MATH_SOURCE_LENGTH: 16 * 1024,
  loadMath: async () => {},
  // As KaTeX does, refuses an unknown command and a dollar sign in a formula.
  renderMath: (source: string) => {
    if (source.includes("\\bad")) throw new Error("KaTeX parse error: Undefined control sequence: \\bad");
    if (source.includes("$")) throw new Error("KaTeX parse error: Can't use function '$' in math mode");
    return `<span class="katex">${source}</span>`;
  },
}));
import BlockRepair from "./blocks/BlockRepair.vue";
import { forgetBlockRepairs } from "./blocks/blockRepair";
import DataTable from "./DataTable.vue";
import EChartsDiagram from "./EChartsDiagram.vue";
import MathBlock from "./MathBlock.vue";
import MermaidDiagram from "./MermaidDiagram.vue";
import { clientComponent } from "./websiteComponentTestHarness";

interface HostNode { tag: string; text: string; props: Record<string, unknown>; children: HostNode[]; parent: HostNode | null; querySelectorAll(): never[] }
function node(tag: string, text = ""): HostNode {
  return { tag, text, props: {}, children: [], parent: null, querySelectorAll: () => [] };
}
const renderer = createRenderer<HostNode, HostNode>({
  createElement: (tag) => node(tag), createText: (value) => node("text", value), createComment: (value) => node("comment", value),
  setText: (n, value) => { n.text = value; }, setElementText: (n, value) => { n.text = value; n.children = []; },
  patchProp: (n, key, _old, value) => { n.props[key] = value; }, setScopeId() {},
  insert(n, parent, anchor) {
    if (n.parent) n.parent.children.splice(n.parent.children.indexOf(n), 1);
    n.parent = parent;
    const index = anchor ? parent.children.indexOf(anchor) : -1;
    if (index < 0) parent.children.push(n);
    else parent.children.splice(index, 0, n);
  },
  remove(n) { if (n.parent) n.parent.children.splice(n.parent.children.indexOf(n), 1); n.parent = null; },
  parentNode: (n) => n.parent, nextSibling: (n) => n.parent?.children[n.parent.children.indexOf(n) + 1] ?? null,
});
const flat = (n: HostNode): HostNode[] => [n, ...n.children.flatMap(flat)];
const text = (n: HostNode): string => (n.tag === "comment" ? "" : n.text) + n.children.map(text).join("");
const find = (root: HostNode, predicate: (n: HostNode) => boolean) => flat(root).find(predicate);
const attr = (name: string, value?: unknown) => (n: HostNode) => (value === undefined ? n.props[name] !== undefined : n.props[name] === value);
async function flush() {
  for (let i = 0; i < 30; i += 1) await Promise.resolve();
  await nextTick();
}
async function click(n: HostNode | undefined) {
  expect(n, "the control to press").toBeTruthy();
  await (n!.props.onClick as () => unknown)();
  await flush();
}

// What the blocks are drawn in: the frame and its parts stand in as plain
// elements that keep what the tests look for.
const Frame = defineComponent({ props: ["label"], setup: (props, { slots }) => () => h("section", { "data-frame": props.label }, [h("header", [slots.status?.(), slots.actions?.()]), slots.default?.()]) });
const Placeholder = defineComponent({ props: ["label"], setup: (props, { slots }) => () => h("section", { "data-placeholder": props.label }, [h("header", [slots.status ? slots.status() : "contentBlock.generating", slots.actions?.()]), slots.default?.()]) });
const Code = defineComponent({ props: ["code", "lang"], setup: (props) => () => h("pre", { "data-lang": props.lang }, props.code) });
const Copy = defineComponent({ props: ["content", "label"], setup: (props) => () => h("button", { "data-copy": true, onClick: () => mock.copied.push((props.content as () => unknown)()) }) });
const IconButton = defineComponent({ props: ["label"], setup: (props, { slots }) => () => h("button", { "aria-label": props.label }, slots.default?.()) });
const Nothing = defineComponent({ setup: () => () => null });

const apps: App[] = [];
function mount(component: Component, file: string, props: Record<string, unknown>) {
  const root = node("root");
  const app = renderer.createApp({ render: () => h(clientComponent(component, file), props) });
  app.provide(Vue.ssrContextKey, { modules: new Set() });
  app.component("BlockFrame", Frame);
  app.component("BlockPlaceholder", Placeholder);
  app.component("CodeBlock", Code);
  app.component("BlockCopy", Copy);
  app.component("PgIconButton", IconButton);
  app.component("BlockGlyph", Nothing);
  app.component("DiagramPaletteMenu", Nothing);
  app.component("PgBreathingDot", Nothing);
  app.component("BlockRepair", clientComponent(BlockRepair, "./blocks/BlockRepair.vue"));
  app.directive("tip", {});
  app.mount(root);
  apps.push(app);
  return root;
}

function answers(...replies: Partial<DiagramRepair>[]) {
  mock.repairDiagram.mockImplementation(async (_sid: string, body: { kind: DiagramRepair["kind"] }) => ({ kind: body.kind, ...(replies.length > 1 ? replies.shift()! : replies[0]!) }));
}
const pending = () => mock.repairDiagram.mockImplementation(() => new Promise(() => {}));

beforeEach(() => {
  forgetBlockRepairs();
  mock.repairDiagram.mockReset();
  mock.setOption.mockReset();
  mock.copied.splice(0);
  // A label with parentheses in square brackets, and a link to "end", do not parse.
  mock.parseMermaid.mockReset().mockImplementation(async (source: string) =>
    /\[[^\]"]*\(/.test(source) || /--> end\b/.test(source) ? "Parse error on line 2: got 'PS'" : null);
  // A diagram that parses and still does not draw says so when drawn.
  mock.renderMermaid.mockReset().mockImplementation(async (source: string) => {
    if (source.includes("undrawable")) throw new Error("Could not find a suitable point for the given distance");
    return `<svg data-drawn="${source.length}"></svg>`;
  });
});
afterEach(() => {
  apps.splice(0).forEach((app) => app.unmount());
});

// The four looks, checked the same way for every block.
function expectWaiting(root: HostNode, hint: string) {
  const waiting = find(root, attr("data-block-repair", "waiting"));
  expect(waiting, "the waiting look").toBeTruthy();
  expect(text(waiting!)).toContain(hint);
  expect(find(root, attr("data-frame"))).toBeUndefined();
}
async function expectSourceToggle(root: HostNode, source: string) {
  const toggle = find(root, attr("data-block-action", "source"))!;
  expect(text(toggle).trim()).toBe("blockRepair.showSource");
  expect(find(root, (n) => n.tag === "pre" && text(n) === source)).toBeUndefined();
  await click(toggle);
  expect(text(find(root, attr("data-block-action", "source"))!).trim()).toBe("blockRepair.hideSource");
  expect(find(root, (n) => n.tag === "pre" && text(n) === source)).toBeTruthy();
}
function expectNote(root: HostNode, note: "blockRepair.fixed" | "blockRepair.redrawn") {
  const frame = find(root, attr("data-frame"));
  expect(frame, "the drawn block").toBeTruthy();
  expect(text(find(frame!, attr("data-block-repair", "note"))!)).toContain(note);
}
async function expectFailure(root: HostNode, reason: string, source: string) {
  const failed = find(root, attr("data-block-repair", "failed"))!;
  expect(failed, "the failed look").toBeTruthy();
  expect(text(failed)).toContain(reason);
  expect(text(failed)).toContain("blockRepair.failed");
  expect(find(failed, (n) => n.tag === "pre" && text(n) === source)).toBeTruthy();
  const calls = mock.repairDiagram.mock.calls.length;
  await click(find(failed, attr("data-block-action", "retry")));
  expect(mock.repairDiagram.mock.calls.length).toBe(calls + 1);
  expect(mock.repairDiagram.mock.calls[mock.repairDiagram.mock.calls.length - 1]![1]).toMatchObject({ retry: true });
}

describe("a chart that is not the JSON option it should be", () => {
  const broken = '{"series": [{"type": "bar", "data": [1, 2]}';
  const props = (settled: boolean) => ({ source: broken, settled, conversation: "s1" });

  it("asks nothing while its answer is being written, and shows the waiting look", async () => {
    const root = mount(EChartsDiagram, "./EChartsDiagram.vue", props(false));
    await flush();
    // Nothing is being drawn again yet: it will be, once the answer is complete.
    expectWaiting(root, "blockRepair.afterAnswer.echarts");
    expect(mock.repairDiagram).not.toHaveBeenCalled();
  });

  it("waits for the model with its source one click away", async () => {
    pending();
    const root = mount(EChartsDiagram, "./EChartsDiagram.vue", props(true));
    await flush();
    expectWaiting(root, "blockRepair.hint.echarts");
    expect(mock.repairDiagram).toHaveBeenCalledExactlyOnceWith("s1", { kind: "echarts", source: broken }, expect.any(AbortSignal));
    await expectSourceToggle(root, broken);
  });

  it("draws what the model wrote, says so, and copies what is drawn", async () => {
    answers({ state: "repaired", text: '{"series":[{"type":"bar","data":[1,2]}]}', attempt: 1, sha256: "a1" });
    const root = mount(EChartsDiagram, "./EChartsDiagram.vue", props(true));
    await flush();
    expectNote(root, "blockRepair.redrawn");
    expect(mock.setOption).toHaveBeenCalledWith({ series: [{ type: "bar", data: [1, 2] }] }, { notMerge: true });
    // Copied as an option is written to be read, not as one line.
    await click(find(root, attr("data-copy")));
    expect(mock.copied).toEqual([JSON.stringify({ series: [{ type: "bar", data: [1, 2] }] }, null, 2)]);
    await expectSourceToggle(root, broken);
  });

  it("copies a chart drawn as written as it was written", async () => {
    const written = '{"series": [{"type": "bar", "data": [1, 2]}]}';
    const root = mount(EChartsDiagram, "./EChartsDiagram.vue", { source: written, settled: true, conversation: "s1" });
    await flush();
    await click(find(root, attr("data-copy")));
    expect(mock.copied).toEqual([written]);
  });

  it("shows why, the source and a way to retry when the model could not mend it", async () => {
    answers({ state: "failed", code: "unparsable", attempt: 2 });
    const root = mount(EChartsDiagram, "./EChartsDiagram.vue", props(true));
    await flush();
    await expectFailure(root, "ECharts: echartsDiagram.notJSON", broken);
  });

  it("mends a common slip itself and asks nothing", async () => {
    const root = mount(EChartsDiagram, "./EChartsDiagram.vue", { source: "option = {series: [{type: 'bar', data: [1, 2,],},]};", settled: true, conversation: "s1" });
    await flush();
    expectNote(root, "blockRepair.fixed");
    expect(mock.setOption).toHaveBeenCalledWith({ series: [{ type: "bar", data: [1, 2] }] }, { notMerge: true });
    expect(mock.repairDiagram).not.toHaveBeenCalled();
    await click(find(root, attr("data-copy")));
    expect(mock.copied).toEqual([JSON.stringify({ series: [{ type: "bar", data: [1, 2] }] }, null, 2)]);
  });

  it("only mends where there is no conversation to ask under", async () => {
    const root = mount(EChartsDiagram, "./EChartsDiagram.vue", { source: broken });
    await flush();
    const failed = find(root, attr("data-block-repair", "failed"))!;
    expect(text(failed)).toContain("ECharts: echartsDiagram.notJSON");
    expect(find(failed, attr("data-block-action", "retry"))).toBeUndefined();
    expect(mock.repairDiagram).not.toHaveBeenCalled();
  });
});

describe("a diagram mermaid does not parse", () => {
  const broken = "flowchart TD\n  A --> end";
  const props = (settled: boolean) => ({ source: broken, settled, conversation: "s1" });

  it("asks nothing while its answer is being written, and shows the waiting look", async () => {
    const root = mount(MermaidDiagram, "./MermaidDiagram.vue", props(false));
    await flush();
    // Nothing is being drawn again yet: it will be, once the answer is complete.
    expectWaiting(root, "blockRepair.afterAnswer.mermaid");
    expect(mock.repairDiagram).not.toHaveBeenCalled();
  });

  it("waits for the model with its source one click away", async () => {
    pending();
    const root = mount(MermaidDiagram, "./MermaidDiagram.vue", props(true));
    await flush();
    expectWaiting(root, "blockRepair.hint.mermaid");
    await expectSourceToggle(root, broken);
  });

  it("draws what the model wrote once it parses, after a second try", async () => {
    answers(
      { state: "repaired", text: "flowchart TD\n  A[处理(x)] --> end", attempt: 1, sha256: "f1" },
      { state: "repaired", text: "flowchart TD\n  A --> B", attempt: 2, sha256: "f2" },
    );
    const root = mount(MermaidDiagram, "./MermaidDiagram.vue", props(true));
    await flush();
    expect(mock.repairDiagram.mock.calls[1]![1]).toEqual({ kind: "mermaid", source: broken, rejected: { attempt: 1, sha256: "f1", error: "Parse error on line 2: got 'PS'" } });
    expectNote(root, "blockRepair.redrawn");
    expect(find(root, (n) => n.props.innerHTML === `<svg data-drawn="${"flowchart TD\n  A --> B".length}"></svg>`)).toBeTruthy();
  });

  it("shows mermaid's reason, the source and a way to retry when the model could not mend it", async () => {
    answers({ state: "failed", code: "invalid", attempt: 2 });
    const root = mount(MermaidDiagram, "./MermaidDiagram.vue", props(true));
    await flush();
    await expectFailure(root, "Mermaid: Parse error on line 2: got 'PS'", broken);
  });

  it("quotes a label itself and asks nothing", async () => {
    const root = mount(MermaidDiagram, "./MermaidDiagram.vue", { source: "flowchart TD\n  A[处理(重试)] --> B", settled: true, conversation: "s1" });
    await flush();
    expectNote(root, "blockRepair.fixed");
    expect(mock.parseMermaid).toHaveBeenLastCalledWith('flowchart TD\n  A["处理(重试)"] --> B');
    expect(mock.repairDiagram).not.toHaveBeenCalled();
  });
});

describe("a formula KaTeX refuses", () => {
  const broken = "\\bad{x}";
  const props = (settled: boolean) => ({ source: broken, settled, conversation: "s1" });

  it("asks nothing while its answer is being written, and shows the waiting look", async () => {
    const root = mount(MathBlock, "./MathBlock.vue", props(false));
    await flush();
    // Nothing is being drawn again yet: it will be, once the answer is complete.
    expectWaiting(root, "blockRepair.afterAnswer.math");
    expect(mock.repairDiagram).not.toHaveBeenCalled();
  });

  it("waits for the model with its source one click away", async () => {
    pending();
    const root = mount(MathBlock, "./MathBlock.vue", props(true));
    await flush();
    await expectSourceToggle(root, broken);
  });

  it("typesets what the model wrote and says so", async () => {
    answers({ state: "repaired", text: "\\sqrt{x}", attempt: 1 });
    const root = mount(MathBlock, "./MathBlock.vue", props(true));
    await flush();
    expectNote(root, "blockRepair.redrawn");
    expect(find(root, (n) => n.props.innerHTML === '<span class="katex">\\sqrt{x}</span>')).toBeTruthy();
  });

  it("shows KaTeX's reason, the source and a way to retry when the model could not mend it", async () => {
    answers({ state: "failed", code: "invalid", attempt: 2 });
    const root = mount(MathBlock, "./MathBlock.vue", props(true));
    await flush();
    await expectFailure(root, "mathBlock.failed", broken);
    expect(text(find(root, attr("data-block-repair", "failed"))!)).toContain("Undefined control sequence");
  });

  it("takes stray delimiters off itself and asks nothing", async () => {
    const root = mount(MathBlock, "./MathBlock.vue", { source: "$$ x^2 $$", settled: true, conversation: "s1" });
    await flush();
    expectNote(root, "blockRepair.fixed");
    expect(find(root, (n) => n.props.innerHTML === '<span class="katex">x^2</span>')).toBeTruthy();
    expect(mock.repairDiagram).not.toHaveBeenCalled();
  });
});

describe("a JSON table that is not JSON", () => {
  const broken = '[{"名称": "A", "值": 1}, {"名称": "B", "值": 2}';

  it("draws what the model wrote, and its own source view shows what was written", async () => {
    answers({ state: "repaired", text: '[{"名称":"A","值":1},{"名称":"B","值":2}]', attempt: 1 });
    const root = mount(DataTable, "./DataTable.vue", { source: broken, format: "json", settled: true, conversation: "s1" });
    await flush();
    expectNote(root, "blockRepair.redrawn");
    expect(find(find(root, attr("data-block-repair", "note"))!, attr("data-block-action", "source"))).toBeUndefined();
    expect(flat(root).filter((n) => n.tag === "td").map(text)).toEqual(["A", "1", "B", "2"]);
  });

  it("mends a common slip itself and asks nothing", async () => {
    const root = mount(DataTable, "./DataTable.vue", { source: "[{name: 'A', value: 1,},]", format: "json", settled: true, conversation: "s1" });
    await flush();
    expectNote(root, "blockRepair.fixed");
    expect(mock.repairDiagram).not.toHaveBeenCalled();
  });

  it("never sends a CSV table", async () => {
    const root = mount(DataTable, "./DataTable.vue", { source: "  ", format: "csv", settled: true, conversation: "s1" });
    await flush();
    expect(find(root, attr("data-block-repair", "failed"))).toBeTruthy();
    expect(mock.repairDiagram).not.toHaveBeenCalled();
  });
});

describe("a diagram that parses and still does not draw", () => {
  const broken = "flowchart TD\n  A --> end";

  it("is a diagram that does not draw: the model is told what drawing it said, and then it can be retried", async () => {
    answers(
      { state: "repaired", text: "flowchart TD\n  A --> B undrawable", attempt: 1, sha256: "u1" },
      { state: "repaired", text: "flowchart TD\n  A --> C undrawable", attempt: 2, sha256: "u2" },
      { state: "failed", code: "invalid", attempt: 2 },
    );
    const root = mount(MermaidDiagram, "./MermaidDiagram.vue", { source: broken, settled: true, conversation: "s1" });
    await flush();
    const asked = mock.repairDiagram.mock.calls.map((call) => call[1]);
    expect(asked).toEqual([
      { kind: "mermaid", source: broken },
      { kind: "mermaid", source: broken, rejected: { attempt: 1, sha256: "u1", error: "Could not find a suitable point for the given distance" } },
      { kind: "mermaid", source: broken, rejected: { attempt: 2, sha256: "u2", error: "Could not find a suitable point for the given distance" } },
    ]);
    await expectFailure(root, "Mermaid: Parse error on line 2: got 'PS'", broken);
  });

  it("goes to the model when it is the source as written that does not draw", async () => {
    answers({ state: "repaired", text: "flowchart TD\n  A --> B", attempt: 1, sha256: "d1" });
    const root = mount(MermaidDiagram, "./MermaidDiagram.vue", { source: "flowchart TD\n  A --> B undrawable", settled: true, conversation: "s1" });
    await flush();
    expect(mock.repairDiagram).toHaveBeenCalledOnce();
    expectNote(root, "blockRepair.redrawn");
  });
});

describe("a block the answer stopped inside", () => {
  const cutChart = '{"series": [{"type": "bar", "data": [1, 2';

  it("is never sent to be written again: it says why it does not draw, and that the answer stopped in it", async () => {
    const root = mount(EChartsDiagram, "./EChartsDiagram.vue", { source: cutChart, settled: true, conversation: "s1", cut: true });
    await flush();
    const failed = find(root, attr("data-block-repair", "failed"))!;
    expect(failed, "the failed look").toBeTruthy();
    expect(text(failed)).toContain("ECharts: echartsDiagram.notJSON");
    expect(text(failed)).toContain("blockRepair.cut");
    expect(text(failed)).not.toContain("blockRepair.failed");
    expect(find(failed, attr("data-block-action", "retry"))).toBeUndefined();
    expect(mock.repairDiagram).not.toHaveBeenCalled();
  });

  it("is still mended here when a safe fix is enough", async () => {
    const root = mount(EChartsDiagram, "./EChartsDiagram.vue", { source: "{series: [{type: 'bar', data: [1, 2,]}]}", settled: true, conversation: "s1", cut: true });
    await flush();
    expectNote(root, "blockRepair.fixed");
    expect(mock.repairDiagram).not.toHaveBeenCalled();
  });

  it("is a diagram, a formula or a table like any other", async () => {
    for (const [component, file, source] of [
      [MermaidDiagram, "./MermaidDiagram.vue", "flowchart TD\n  A --> end"],
      [MathBlock, "./MathBlock.vue", "\\bad{x"],
    ] as const) {
      const root = mount(component, file, { source, settled: true, conversation: "s1", cut: true });
      await flush();
      expect(text(find(root, attr("data-block-repair", "failed"))!)).toContain("blockRepair.cut");
    }
    const table = mount(DataTable, "./DataTable.vue", { source: '[{"a": 1}, {"a":', format: "json", settled: true, conversation: "s1", cut: true });
    await flush();
    expect(text(find(table, attr("data-block-repair", "failed"))!)).toContain("blockRepair.cut");
    expect(mock.repairDiagram).not.toHaveBeenCalled();
  });
});

describe("a block the server will not write again", () => {
  const broken = '{"series": [{"type": "bar", "data": [1, 2]}';

  it("is shown as a block that does not draw, with nothing to retry, when it is not in the conversation", async () => {
    mock.repairDiagram.mockRejectedValue(Object.assign(new Error("the block is not in this conversation"), { status: 422, code: "not_in_conversation" }));
    const root = mount(EChartsDiagram, "./EChartsDiagram.vue", { source: broken, settled: true, conversation: "s1" });
    await flush();
    const failed = find(root, attr("data-block-repair", "failed"))!;
    expect(text(failed)).toContain("ECharts: echartsDiagram.notJSON");
    expect(text(failed)).not.toContain("blockRepair.failed");
    expect(find(failed, attr("data-block-action", "retry"))).toBeUndefined();
    expect(find(failed, (n) => n.tag === "pre" && text(n) === broken)).toBeTruthy();
    expect(mock.repairDiagram).toHaveBeenCalledOnce();
  });
});

describe("a block whose request did not get through", () => {
  const broken = '{"series": [{"type": "bar", "data": [1, 2]}';
  beforeEach(() => {
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
  });
  afterEach(() => {
    vi.useRealTimers();
  });

  it("asks again a little later when the server was busy, and draws what comes", async () => {
    let calls = 0;
    mock.repairDiagram.mockImplementation(async (_sid: string, body: { kind: DiagramRepair["kind"] }) => {
      calls += 1;
      if (calls === 1) throw Object.assign(new Error("busy"), { status: 429, code: "busy" });
      return { kind: body.kind, state: "repaired", text: '{"series":[{"type":"bar","data":[1,2]}]}', attempt: 1, sha256: "b1" };
    });
    const root = mount(EChartsDiagram, "./EChartsDiagram.vue", { source: broken, settled: true, conversation: "s1" });
    await flush();
    expectWaiting(root, "blockRepair.hint.echarts");
    expect(find(root, attr("data-block-repair", "failed"))).toBeUndefined();
    await vi.advanceTimersByTimeAsync(60_000);
    await flush();
    expect(calls).toBe(2);
    expectNote(root, "blockRepair.redrawn");
  });

  it("says it can be retried, not that the fix failed, when the server could not be reached for a while", async () => {
    mock.repairDiagram.mockRejectedValue(new TypeError("Failed to fetch"));
    const root = mount(EChartsDiagram, "./EChartsDiagram.vue", { source: broken, settled: true, conversation: "s1" });
    await flush();
    await vi.advanceTimersByTimeAsync(5 * 60_000);
    await flush();
    const tries = mock.repairDiagram.mock.calls.length;
    expect(tries).toBeGreaterThan(1);
    expect(tries).toBeLessThanOrEqual(5);
    const failed = find(root, attr("data-block-repair", "failed"))!;
    expect(text(failed)).toContain("blockRepair.unavailable");
    expect(text(failed)).not.toContain("blockRepair.failed");
    // Bounded: nothing more is asked on its own.
    await vi.advanceTimersByTimeAsync(30 * 60_000);
    expect(mock.repairDiagram.mock.calls.length).toBe(tries);
    mock.repairDiagram.mockResolvedValue({ kind: "echarts", state: "repaired", text: '{"series":[]}', attempt: 1, sha256: "r1" });
    await click(find(failed, attr("data-block-action", "retry")));
    expect(mock.repairDiagram.mock.calls.length).toBe(tries + 1);
    expectNote(root, "blockRepair.redrawn");
  });

  it("says it can be retried when the server has not answered a little after its own time for a repair", async () => {
    // As fetch does: a request nothing answers waits until it is aborted.
    mock.repairDiagram.mockImplementation((_sid: string, _body: unknown, signal?: AbortSignal) => new Promise((_resolve, reject) => {
      signal?.addEventListener("abort", () => reject(new DOMException("The operation was aborted.", "AbortError")));
    }));
    const root = mount(EChartsDiagram, "./EChartsDiagram.vue", { source: broken, settled: true, conversation: "s1" });
    await flush();
    await vi.advanceTimersByTimeAsync(190_000);
    expectWaiting(root, "blockRepair.hint.echarts");
    await vi.advanceTimersByTimeAsync(15_000);
    await flush();
    const failed = find(root, attr("data-block-repair", "failed"));
    expect(failed, "the failed look").toBeTruthy();
    expect(text(failed!)).toContain("blockRepair.unavailable");
    expect(find(failed!, attr("data-block-action", "retry"))).toBeTruthy();
    expect(mock.repairDiagram).toHaveBeenCalledOnce();
  });
});

describe("a block that leaves the screen while it is asked about", () => {
  function hold() {
    const replies: ((reply: Partial<DiagramRepair>) => void)[] = [];
    mock.repairDiagram.mockImplementation((_sid: string, body: { kind: DiagramRepair["kind"] }) => new Promise((resolve) => replies.push((reply) => resolve({ kind: body.kind, ...reply }))));
    return replies;
  }
  const unmountAll = () => apps.splice(0).forEach((app) => app.unmount());

  it("does not send back an answer that does not parse", async () => {
    const replies = hold();
    mount(MermaidDiagram, "./MermaidDiagram.vue", { source: "flowchart TD\n  A --> end", settled: true, conversation: "s1" });
    await flush();
    expect(mock.repairDiagram).toHaveBeenCalledOnce();
    unmountAll();
    replies.shift()!({ state: "repaired", text: "flowchart TD\n  A[处理(x)] --> end", attempt: 1, sha256: "f1" });
    await flush();
    expect(mock.repairDiagram).toHaveBeenCalledOnce();
  });

  it("is drawn from the answer that came meanwhile when it is shown again", async () => {
    const replies = hold();
    const broken = "flowchart TD\n  A --> end";
    mount(MermaidDiagram, "./MermaidDiagram.vue", { source: broken, settled: true, conversation: "s1" });
    await flush();
    unmountAll();
    replies.shift()!({ state: "repaired", text: "flowchart TD\n  A --> B", attempt: 1, sha256: "f1" });
    await flush();
    const root = mount(MermaidDiagram, "./MermaidDiagram.vue", { source: broken, settled: true, conversation: "s1" });
    await flush();
    expectNote(root, "blockRepair.redrawn");
    expect(mock.repairDiagram).toHaveBeenCalledOnce();
  });
});

describe("what a waiting block says it waits for", () => {
  it("says it will be drawn again once the answer is complete, and then that it is being drawn again", async () => {
    pending();
    const settled = Vue.ref(false);
    const root = node("root");
    const Chart = clientComponent(EChartsDiagram, "./EChartsDiagram.vue");
    const app = renderer.createApp({ render: () => h(Chart, { source: '{"series": [', settled: settled.value, conversation: "s1" }) });
    app.provide(Vue.ssrContextKey, { modules: new Set() });
    app.component("BlockFrame", Frame);
    app.component("BlockPlaceholder", Placeholder);
    app.component("CodeBlock", Code);
    app.component("BlockCopy", Copy);
    app.component("PgIconButton", IconButton);
    app.component("BlockGlyph", Nothing);
    app.component("DiagramPaletteMenu", Nothing);
    app.component("BlockRepair", clientComponent(BlockRepair, "./blocks/BlockRepair.vue"));
    app.directive("tip", {});
    app.mount(root);
    apps.push(app);
    await flush();
    expectWaiting(root, "blockRepair.afterAnswer.echarts");
    expect(text(root)).not.toContain("blockRepair.hint.echarts");
    settled.value = true;
    await flush();
    expectWaiting(root, "blockRepair.hint.echarts");
    expect(mock.repairDiagram).toHaveBeenCalledOnce();
  });
});
