import * as Vue from "vue";
import { createRenderer, defineComponent, h, nextTick, type App, type Component } from "vue";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { DiagramRepair } from "@/api/types";

// The local fixes as a block uses them, mounted on a small host tree as in
// drawnBlockRepair.test.ts: what a chart, a diagram or a table draws when a
// safe fix is enough, and when it is not — and, either way, that no fix
// changes what was written. The runtimes are stand-ins: what is drawn is
// recorded, not painted; tolerantJSON is the real one, watched.
const mock = vi.hoisted(() => ({
  repairDiagram: vi.fn(),
  parseMermaid: vi.fn(),
  renderMermaid: vi.fn(),
  setOption: vi.fn(),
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
vi.mock("./blocks/tolerantJSON", async (importOriginal) => {
  const actual = await importOriginal<typeof import("./blocks/tolerantJSON")>();
  return { tolerantJSON: vi.fn(actual.tolerantJSON) };
});
import BlockRepair from "./blocks/BlockRepair.vue";
import { forgetBlockRepairs } from "./blocks/blockRepair";
import { tolerantJSON } from "./blocks/tolerantJSON";
import DataTable from "./DataTable.vue";
import EChartsDiagram from "./EChartsDiagram.vue";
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

// What the blocks are drawn in: the frame and its parts stand in as plain
// elements that keep what the tests look for.
const Frame = defineComponent({ props: ["label"], setup: (props, { slots }) => () => h("section", { "data-frame": props.label }, [h("header", [slots.status?.(), slots.actions?.()]), slots.default?.()]) });
const Placeholder = defineComponent({ props: ["label"], setup: (props, { slots }) => () => h("section", { "data-placeholder": props.label }, [h("header", [slots.status ? slots.status() : "contentBlock.generating", slots.actions?.()]), slots.default?.()]) });
const Code = defineComponent({ props: ["code", "lang"], setup: (props) => () => h("pre", { "data-lang": props.lang }, props.code) });
const Copy = defineComponent({ props: ["content", "label"], setup: () => () => h("button", { "data-copy": true }) });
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
const pending = () => mock.repairDiagram.mockImplementation(() => new Promise<DiagramRepair>(() => {}));

beforeEach(() => {
  forgetBlockRepairs();
  mock.repairDiagram.mockReset();
  mock.setOption.mockReset();
  mock.parseMermaid.mockReset().mockResolvedValue(null);
  mock.renderMermaid.mockReset().mockImplementation(async (source: string) => `<svg data-drawn="${source.length}"></svg>`);
  vi.mocked(tolerantJSON).mockClear();
});
afterEach(() => {
  apps.splice(0).forEach((app) => app.unmount());
});

const drawn = (root: HostNode) => find(root, attr("data-frame"));
const note = (root: HostNode) => find(root, attr("data-block-repair", "note"));
const waiting = (root: HostNode) => find(root, attr("data-block-repair", "waiting"));
const failed = (root: HostNode) => find(root, attr("data-block-repair", "failed"));

describe("a chart whose option holds null", () => {
  it("is drawn as written: null is a value of JSON, not a sign of a block too large", async () => {
    const source = '{"yAxis": {"type": "value", "min": null}, "series": [{"type": "line", "data": [1, null, 3]}]}';
    const root = mount(EChartsDiagram, "./EChartsDiagram.vue", { source, settled: true, conversation: "s1" });
    await flush();
    expect(drawn(root), "the drawn chart").toBeTruthy();
    expect(note(root), "drawn as written: no note").toBeUndefined();
    expect(mock.setOption).toHaveBeenCalledWith({ yAxis: { type: "value", min: null }, series: [{ type: "line", data: [1, null, 3] }] }, { notMerge: true });
    expect(mock.repairDiagram).not.toHaveBeenCalled();
  });

  it("is mended here when NaN stood where JSON writes null, and asks nothing", async () => {
    const root = mount(EChartsDiagram, "./EChartsDiagram.vue", { source: "{series: [{type: 'line', data: [1, NaN, 3]}]}", settled: true, conversation: "s1" });
    await flush();
    expect(text(note(root)!)).toContain("blockRepair.fixed");
    expect(mock.setOption).toHaveBeenCalledWith({ series: [{ type: "line", data: [1, null, 3] }] }, { notMerge: true });
    expect(mock.repairDiagram).not.toHaveBeenCalled();
  });

  it("says a chart is too large only when it is, and then asks no model", async () => {
    const source = JSON.stringify({ series: [{ type: "line", data: new Array(25_000).fill(null) }] });
    const root = mount(EChartsDiagram, "./EChartsDiagram.vue", { source, settled: true, conversation: "s1" });
    await flush();
    expect(text(failed(root)!)).toContain("ECharts: echartsDiagram.tooLarge");
    expect(mock.repairDiagram).not.toHaveBeenCalled();
  });
});

describe("code that is a value, not a look", () => {
  it("leaves a table whose cells are dates made with new to a model, rather than drop the column", async () => {
    pending();
    const source = "[{date: new Date(2024, 0, 1), v: 1}, {date: new Date(2024, 0, 2), v: 2}]";
    const root = mount(DataTable, "./DataTable.vue", { source, format: "json", settled: true, conversation: "s1" });
    await flush();
    expect(waiting(root), "waiting for a model").toBeTruthy();
    expect(drawn(root)).toBeUndefined();
    expect(mock.repairDiagram).toHaveBeenCalledExactlyOnceWith("s1", { kind: "table", source }, expect.any(AbortSignal));
  });

  it("leaves a chart whose axis range is a date made with new to a model", async () => {
    pending();
    const source = "{xAxis: {type: 'time', min: new Date(2024, 0, 1)}, yAxis: {}, series: [{type: 'line', data: [['2024-01-02', 5]]}]}";
    const root = mount(EChartsDiagram, "./EChartsDiagram.vue", { source, settled: true, conversation: "s1" });
    await flush();
    expect(waiting(root), "waiting for a model").toBeTruthy();
    expect(mock.setOption).not.toHaveBeenCalled();
    expect(mock.repairDiagram).toHaveBeenCalledOnce();
  });

  it("still mends a chart whose colour is a gradient, by drawing it without one", async () => {
    const source = "{series: [{type: 'bar', data: [1, 2], itemStyle: {color: new echarts.graphic.LinearGradient(0, 0, 0, 1, []), borderRadius: 4}}]}";
    const root = mount(EChartsDiagram, "./EChartsDiagram.vue", { source, settled: true, conversation: "s1" });
    await flush();
    expect(text(note(root)!)).toContain("blockRepair.fixed");
    expect(mock.setOption).toHaveBeenCalledWith({ series: [{ type: "bar", data: [1, 2], itemStyle: { borderRadius: 4 } }] }, { notMerge: true });
    expect(mock.repairDiagram).not.toHaveBeenCalled();
  });
});

describe("a diagram a fix makes parse", () => {
  // Mermaid's gantt reads a task whose separators are full-width commas, and
  // only fails when it draws it: what it says then.
  const GANTT_DRAW_ERROR = "Cannot read properties of undefined (reading 'endTime')";
  function ganttRuntime() {
    // A task line needs an ASCII colon to parse; full-width commas in it parse, and do not draw.
    mock.parseMermaid.mockImplementation(async (source: string) =>
      source.split("\n").some((line) => /^\s+任务/.test(line) && !line.includes(":")) ? "Parse error on line 4" : null);
    mock.renderMermaid.mockImplementation(async (source: string) => {
      if (source.includes("，")) throw new Error(GANTT_DRAW_ERROR);
      return `<svg data-drawn="${source.length}"></svg>`;
    });
  }

  it("draws a gantt task whose separators were all full-width, its commas mended with its colon", async () => {
    ganttRuntime();
    const source = "gantt\n  dateFormat YYYY-MM-DD\n  section S\n  任务A ：a1，2024-01-01，3d";
    const root = mount(MermaidDiagram, "./MermaidDiagram.vue", { source, settled: true, conversation: "s1" });
    await flush();
    expect(text(note(root)!)).toContain("blockRepair.fixed");
    expect(mock.renderMermaid).toHaveBeenLastCalledWith("gantt\n  dateFormat YYYY-MM-DD\n  section S\n  任务A: a1, 2024-01-01, 3d");
    expect(mock.repairDiagram).not.toHaveBeenCalled();
  });

  it("never draws a fix that parses and does not draw: the block goes on to a model", async () => {
    pending();
    // The label is quoted by a fix, and what that makes parses; drawing it fails.
    mock.parseMermaid.mockImplementation(async (source: string) => (/\[[^\]"]*\(/.test(source) ? "Parse error on line 2: got 'PS'" : null));
    mock.renderMermaid.mockImplementation(async (source: string) => {
      if (source.includes('"处理(重试)"')) throw new Error("Could not find a suitable point for the given distance");
      return `<svg data-drawn="${source.length}"></svg>`;
    });
    const source = "flowchart TD\n  A[处理(重试)] --> B";
    const root = mount(MermaidDiagram, "./MermaidDiagram.vue", { source, settled: true, conversation: "s1" });
    await flush();
    expect(mock.renderMermaid).toHaveBeenCalledWith('flowchart TD\n  A["处理(重试)"] --> B');
    expect(waiting(root), "waiting for a model").toBeTruthy();
    expect(drawn(root)).toBeUndefined();
    expect(mock.repairDiagram).toHaveBeenCalledExactlyOnceWith("s1", { kind: "mermaid", source }, expect.any(AbortSignal));
  });
});

describe("a JSON table past the local fixes' limits", () => {
  // DataTable reads a table of up to 256 KiB; the local fixes stop at 16 KiB
  // (blockRepair.ts, mendable), as for every block, and the same gate keeps
  // tolerantJSON off the table: it is not read here at all.
  // Rows a model wrote with a comma after the last: a slip tolerantJSON mends.
  const rows = (count: number) => `[\n${Array.from({ length: count }, (_, i) => `  {"名称": "项目${i}", "值": ${i}},`).join("\n")}\n]`;

  it("is never given to tolerantJSON past them, at any size the page reads", async () => {
    for (const count of [700, 2_400, 5_500]) {
      const source = rows(count);
      expect(new TextEncoder().encode(source).byteLength).toBeGreaterThan(16 * 1024);
      expect(new TextEncoder().encode(source).byteLength).toBeLessThanOrEqual(256 * 1024);
      const root = mount(DataTable, "./DataTable.vue", { source, format: "json", settled: true });
      await flush();
      expect(failed(root), `${count} rows: does not draw`).toBeTruthy();
    }
    expect(tolerantJSON).not.toHaveBeenCalled();
  });

  it("is given to it within them, and mended", async () => {
    // A page of rows or fewer: no search box, which this host tree does not take.
    const source = rows(8);
    const root = mount(DataTable, "./DataTable.vue", { source, format: "json", settled: true });
    await flush();
    expect(tolerantJSON).toHaveBeenCalledOnce();
    expect(text(note(root)!)).toContain("blockRepair.fixed");
  });
});
