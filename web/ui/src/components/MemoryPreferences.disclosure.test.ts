import { readFileSync } from "node:fs";
import { compile } from "@vue/compiler-dom";
import { parse } from "@vue/compiler-sfc";
import { transpileModule, ScriptTarget } from "typescript";
import * as Vue from "vue";
import { createRenderer, defineComponent, h, nextTick, reactive, type App, type Component } from "vue";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { api } from "@/api/client";
import { i18n, setLocale } from "@/i18n";
import { formatMoment } from "@/agent/timeText";
import { vTip } from "@/components/base/tip";
import type { ManagedMemoryCatalog, MemoryNote, MemoryOverview } from "@/api/types";
import MemoryPreferences from "./MemoryPreferences.vue";

vi.mock("@/api/client", () => ({ api: {
  memoryOverview: vi.fn(), managedMemoryCatalog: vi.fn(), clearMemory: vi.fn(),
} }));
vi.mock("./MemoryManager.vue", () => ({ default: {} }));
vi.mock("./ConfirmDialog.vue", () => ({ default: {} }));

// As in the other disclosure tests, mount the actual template on a small host
// tree. This project runs vitest without a browser or DOM package.
const template = parse(readFileSync(new URL("./MemoryPreferences.vue", import.meta.url), "utf8")).descriptor.template!.content;
const render = new Function("Vue", transpileModule(compile(template, { mode: "function", prefixIdentifiers: true, expressionPlugins: ["typescript"] }).code, { compilerOptions: { target: ScriptTarget.ES2022 } }).outputText)(Vue);
const original = MemoryPreferences as unknown as { setup(props: unknown, context: unknown): Record<string, unknown> };
const ClientPreferences = { ...MemoryPreferences, ssrRender: undefined, setup: (props: unknown, context: unknown) => ({ ...original.setup(props, context) }), render } as Component;

interface HostNode { tag: string; text: string; props: Record<string, unknown>; style: Record<string, string>; children: HostNode[]; parent: HostNode | null; focus(): void; setAttribute(name: string, value: string): void; removeAttribute(name: string): void }
let focused: HostNode | null = null;
function host(tag: string, text = ""): HostNode {
  const node: HostNode = { tag, text, props: {}, style: {}, children: [], parent: null, focus: () => { focused = node; }, setAttribute: (name, value) => { node.props[name] = value; }, removeAttribute: name => { delete node.props[name]; } };
  return node;
}
const renderer = createRenderer<HostNode, HostNode>({
  createElement: tag => host(tag), createText: text => host("text", text), createComment: text => host("comment", text),
  setText: (node, value) => { node.text = value; }, setElementText: (node, value) => { node.text = value; node.children = []; },
  patchProp: (node, key, _old, value) => { node.props[key] = value; }, setScopeId() {},
  insert(node, parent, anchor) {
    if (node.parent) node.parent.children.splice(node.parent.children.indexOf(node), 1);
    node.parent = parent;
    const index = anchor ? parent.children.indexOf(anchor) : -1;
    if (index < 0) parent.children.push(node); else parent.children.splice(index, 0, node);
  },
  remove(node) { if (node.parent) node.parent.children.splice(node.parent.children.indexOf(node), 1); node.parent = null; },
  parentNode: node => node.parent, nextSibling: node => node.parent?.children[node.parent.children.indexOf(node) + 1] ?? null,
});
const flat = (node: HostNode): HostNode[] => [node, ...node.children.flatMap(flat)];
const text = (node: HostNode): string => node.tag === "comment" ? "" : node.text + node.children.map(text).join("");
const hasClass = (node: HostNode, name: string) => String(node.props.class ?? "").split(/\s+/).includes(name);
function find(root: HostNode, predicate: (node: HostNode) => boolean): HostNode {
  const node = flat(root).find(predicate);
  if (!node) throw new Error("Expected node missing");
  return node;
}
const row = (root: HostNode, name: string) => find(root, node => node.tag === "button" && hasClass(node, "memory-toggle") && text(node).includes(name));
const region = (root: HostNode, toggle: HostNode) => find(root, node => node.props.id === toggle.props["aria-controls"]);
const click = async (node: HostNode) => {
  await (node.props.onClick as (event: unknown) => unknown)({ stopPropagation: vi.fn() });
  await nextTick();
};
const apps: App[] = [];
const ask = vi.fn();

function overview(): MemoryOverview {
  return { paused: false, inspect: false, scopes: [
    { id: "agent:ag_writer", scope: "agent", agent_id: "ag_writer", label: "写作", notes: 2, modified: "2026-11-14T01:00:00Z", prefs: [] },
    { id: "agent:ag_empty", scope: "agent", agent_id: "ag_empty", label: "空白", notes: 0, prefs: [] },
    { id: "agent:ag_23569cd9abc", scope: "agent", agent_id: "ag_23569cd9abc", label: "研究", notes: 1, modified: "2026-11-14T01:00:00Z", prefs: [] },
  ] };
}
const note: MemoryNote = { path: "release.md", type: "project", description: "发布流程", content: "先运行检查。\n再执行构建。\n", modified: "2026-11-14T01:00:00Z", origin: "session", size_bytes: 30 };
const longNote: MemoryNote = { ...note, path: "long.md", description: "", content: Array.from({ length: 12 }, (_, i) => `第 ${i + 1} 行`).join("\n") };
function catalog(): ManagedMemoryCatalog {
  return { auto_generate: false, auto_generate_editable: false, scopes: [
    { id: "agent:ag_writer", scope: "agent", directory: "", writable: true, notes: [{ ...note }, { ...longNote }] },
    { id: "agent:ag_empty", scope: "agent", directory: "", writable: true, notes: [] },
    { id: "agent:ag_23569cd9abc", scope: "agent", label: "研究", directory: "", writable: true, notes: [{ ...note, content: "保留下来的记忆\n" }] },
  ] };
}
async function mount(initialAgentId?: string) {
  const props = reactive({ active: true, initialAgentId });
  const app = renderer.createApp({ render: () => h(ClientPreferences, props) }).use(i18n);
  app.directive("tip", vTip);
  app.provide(Vue.ssrContextKey, { modules: new Set() });
  app.component("ConfirmDialog", defineComponent({ setup: (_props, { expose }) => { expose({ ask }); return () => null; } }));
  app.component("StudioEntrySkeleton", defineComponent({ setup: () => () => h("div", { "data-testid": "note-skeleton", "aria-hidden": "true" }) }));
  app.component("ElSwitch", defineComponent({ setup: () => () => h("span") }));
  app.component("MemoryManager", defineComponent({ setup: () => () => null }));
  const root = host("root"); apps.push(app); app.mount(root);
  await vi.waitFor(() => expect(flat(root).some(node => hasClass(node, "memory-toggle"))).toBe(true));
  return { root, props };
}
beforeEach(() => {
  setLocale("zh-CN"); focused = null;
  vi.mocked(api.memoryOverview).mockReset().mockImplementation(async () => overview());
  vi.mocked(api.managedMemoryCatalog).mockReset().mockImplementation(async () => catalog());
  vi.mocked(api.clearMemory).mockReset().mockResolvedValue({ removed: 2 });
  ask.mockReset().mockResolvedValue(true);
});
afterEach(() => { apps.splice(0).forEach(app => app.unmount()); });

describe("read-only remembered content", () => {
  it("names each live Agent without exposing internal ids", async () => {
    const { root } = await mount();
    const writer = row(root, "写作"), research = row(root, "研究");
    expect(writer.props["aria-label"]).toContain("写作，2 条 · 最近更新");
    expect(text(find(research, node => node.tag === "strong"))).toBe("研究");
    expect(text(research)).not.toContain("ag_23569cd9abc");
    await click(research);
    expect(text(region(root, research))).toContain("保留下来的记忆");
  });

  it("opens and closes one row at a time using native buttons, with controls and focus retained", async () => {
    const { root } = await mount();
    const writer = row(root, "写作"), research = row(root, "研究");
    const details = region(root, writer);
    expect(writer.props.type).toBe("button"); // native Enter / Space activation
    expect(writer.props["aria-expanded"]).toBe(false);
    expect(details.style.display).toBe("none");
    expect(details.props["aria-labelledby"]).toBe(writer.props.id);
    writer.focus(); await click(writer);
    expect(writer.props["aria-expanded"]).toBe(true);
    expect(details.style.display).not.toBe("none");
    expect(text(details)).toContain("release.md");
    expect(row(root, "写作")).toBe(writer);
    expect(focused).toBe(writer);
    await click(writer);
    expect(writer.props["aria-expanded"]).toBe(false);
    expect(details.style.display).toBe("none");
    expect(focused).toBe(writer);
    await click(writer); await click(research);
    expect(writer.props["aria-expanded"]).toBe(false);
    expect(research.props["aria-expanded"]).toBe(true);
    expect(details.style.display).toBe("none");
  });

  it("shows filenames, summaries, times and multiline text with only a long-content disclosure", async () => {
    const { root } = await mount();
    await click(row(root, "写作"));
    const details = region(root, row(root, "写作"));
    expect(text(details)).toContain("release.md发布流程更新于");
    expect(text(details)).toContain(note.content);
    const time = find(details, node => node.tag === "time");
    expect(time.props.datetime).toBe(note.modified);
    expect(time.props["data-pg-tip"]).toBe(formatMoment(Date.parse(note.modified), "zh-CN"));
    const buttons = flat(details).filter(node => node.tag === "button");
    expect(buttons.map(text)).toEqual(["展开"]);
    expect(flat(details).filter(node => ["input", "textarea", "select"].includes(node.tag))).toEqual([]);
    const toggle = buttons[0], body = find(details, node => node.props.id === toggle.props["aria-controls"]);
    expect(hasClass(body, "truncated")).toBe(true);
    await click(toggle);
    expect(text(toggle)).toBe("收起"); expect(toggle.props["aria-expanded"]).toBe(true);
    expect(hasClass(body, "truncated")).toBe(false);
    expect(text(body)).toBe(longNote.content);
    await click(toggle);
    expect(hasClass(body, "truncated")).toBe(true);
  });

  it("draws an outline while the catalog is being read", async () => {
    let finish!: (value: ManagedMemoryCatalog) => void;
    vi.mocked(api.managedMemoryCatalog).mockImplementationOnce(() => new Promise(resolve => { finish = resolve; }));
    const { root } = await mount();
    await click(row(root, "写作"));
    const details = region(root, row(root, "写作"));
    expect(details.props["aria-busy"]).toBe(true);
    expect(find(details, node => node.props["data-testid"] === "note-skeleton").props["aria-hidden"]).toBe("true");
    finish(catalog());
    await vi.waitFor(() => expect(details.props["aria-busy"]).toBe(false));
    expect(text(details)).toContain(note.content);
  });

  it.each([false, true])("shows an empty state when the selected scope has no notes or is absent (%s)", async absent => {
    if (absent) vi.mocked(api.managedMemoryCatalog).mockResolvedValueOnce({ ...catalog(), scopes: [catalog().scopes[0]] });
    const { root } = await mount("ag_empty");
    await click(row(root, "空白"));
    const details = region(root, row(root, "空白"));
    expect(text(details)).toBe("还没有记下的内容");
    expect(text(details)).not.toContain(note.content);
  });

  it("states a read failure and retries it in place", async () => {
    vi.mocked(api.managedMemoryCatalog).mockRejectedValueOnce(new Error("连接断开"));
    const { root } = await mount();
    await click(row(root, "写作"));
    const details = region(root, row(root, "写作"));
    expect(text(find(details, node => node.props.role === "alert"))).toContain("读取记忆失败 · 连接断开");
    await click(find(details, node => node.tag === "button" && text(node) === "重试"));
    expect(api.managedMemoryCatalog).toHaveBeenCalledTimes(2);
    expect(text(details)).toContain(note.content);
  });

  it("keeps Clear separate from opening an Agent and clears its opened contents", async () => {
    const { root } = await mount();
    const toggle = row(root, "研究");
    const container = find(root, node => node.props["data-testid"] === "memory-scope-row" && flat(node).includes(toggle));
    const clear = find(container, node => node.tag === "button" && text(node) === "清空");
    ask.mockResolvedValueOnce(false);
    await click(clear);
    expect(ask).toHaveBeenLastCalledWith(expect.objectContaining({ title: expect.stringContaining("研究") }));
    expect(toggle.props["aria-expanded"]).toBe(false);
    expect(api.managedMemoryCatalog).not.toHaveBeenCalled();
    await click(toggle);
    await click(clear);
    expect(api.clearMemory).toHaveBeenCalledExactlyOnceWith("agent:ag_23569cd9abc");
    expect(toggle.props["aria-expanded"]).toBe(true);
    expect(text(region(root, toggle))).toBe("还没有记下的内容");
  });
});
