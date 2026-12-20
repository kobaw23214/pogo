import { readFileSync } from "node:fs";
import { compile } from "@vue/compiler-dom";
import { parse } from "@vue/compiler-sfc";
import ts from "typescript";
import * as Vue from "vue";
import { createRenderer, defineComponent, h, nextTick, reactive, type App, type Component } from "vue";
import { afterEach, describe, expect, it, vi } from "vitest";
import { i18n, setLocale } from "@/i18n";
import { cardDisclosureKey, createCardDisclosureState } from "@/agent/cardDisclosure";
import { fullContentKey, type FullContent } from "@/agent/fullContent";
import type { TimelineCall } from "@/agent/timeline";
import ToolCall from "./ToolCall.vue";

// Same client-render harness as ToolCall.disclosure.test.ts: the template is
// compiled for a tiny in-memory DOM so disclosure and mounting really happen.
function clientComponent(component: Component, file: string): Component {
  const template = parse(readFileSync(new URL(file, import.meta.url), "utf8")).descriptor.template!.content;
  const renderCode = ts.transpileModule(compile(template, { mode: "function", prefixIdentifiers: true, expressionPlugins: ["typescript"] }).code, { compilerOptions: { target: ts.ScriptTarget.ES2020 } }).outputText;
  const render = new Function("Vue", renderCode)(Vue);
  const original = component as unknown as { setup(props: unknown, context: unknown): Record<string, unknown> };
  return { ...component, ssrRender: undefined, setup: (props: unknown, context: unknown) => ({ ...original.setup(props, context) }), render } as Component;
}
const ClientCall = clientComponent(ToolCall, "./ToolCall.vue");
interface Node { tag: string; text: string; props: Record<string, unknown>; style: Record<string, string>; children: Node[]; parent: Node | null; contains(other: unknown): boolean; focus(): void; }
const node = (tag: string, text = ""): Node => {
  const n: Node = { tag, text, props: {}, style: {}, children: [], parent: null, contains: other => n === other || n.children.some(child => child.contains(other)), focus: vi.fn() };
  return n;
};
const renderer = createRenderer<Node, Node>({
  createElement: tag => node(tag), createText: text => node("text", text), createComment: text => node("comment", text),
  setText: (n, value) => { n.text = value; }, setElementText: (n, value) => { n.text = value; n.children = []; },
  patchProp: (n, key, _old, value) => { n.props[key] = value; }, setScopeId() {},
  insert(n, parent, anchor) {
    if (n.parent) { const i = n.parent.children.indexOf(n); if (i >= 0) n.parent.children.splice(i, 1); }
    n.parent = parent;
    const i = anchor ? parent.children.indexOf(anchor) : -1;
    if (i < 0) parent.children.push(n); else parent.children.splice(i, 0, n);
  },
  remove(n) { if (n.parent) n.parent.children.splice(n.parent.children.indexOf(n), 1); n.parent = null; },
  parentNode: n => n.parent, nextSibling: n => n.parent?.children[n.parent.children.indexOf(n) + 1] ?? null,
});
const flat = (n: Node): Node[] => [n, ...n.children.flatMap(flat)];
const text = (n: Node): string => n.text + n.children.map(text).join("");
const byTestId = (root: Node, id: string) => flat(root).find(n => n.props["data-testid"] === id);
const call = (): TimelineCall => ({ callId: "read-1", name: "read", args: { path: "note.txt" }, running: false, orphaned: false, result: { call_id: "read-1", text: "the opening part" } });
const apps: App[] = [];
afterEach(() => { apps.splice(0).forEach(app => app.unmount()); });
const flush = async () => { for (let i = 0; i < 6; i++) { await Promise.resolve(); await nextTick(); } };

function mount(content: FullContent) {
  setLocale("zh-CN");
  const props = reactive({ call: call(), runActive: false, layered: true, fullDetails: false, reveal: false, defaultExpanded: false });
  const app = renderer.createApp({ render: () => h(ClientCall, props) }).use(i18n);
  app.provide(Vue.ssrContextKey, { modules: new Set() });
  app.provide(cardDisclosureKey, createCardDisclosureState(() => "session-a"));
  app.provide(fullContentKey, content);
  app.component("ToolCallHeader", defineComponent({ props: ["presentation", "expandable", "open", "controls"], emits: ["toggle", "open-file"], setup: (p, { emit }) => () => h("button", { class: "tool-header", "aria-expanded": p.open, onClick: () => emit("toggle") }, p.presentation.name) }));
  app.component("CodeBlock", defineComponent({ props: ["code"], setup: p => () => h("pre", { class: "test-result" }, p.code) }));
  const root = node("root");
  app.mount(root);
  apps.push(app);
  const header = () => flat(root).find(n => String(n.props.class ?? "").includes("tool-header"))!;
  return { root, open: async () => { (header().props.onClick as () => void)(); await flush(); } };
}

describe("a call whose output a lite snapshot shortened", () => {
  it("asks for the whole output only when opened, and draws nothing shortened meanwhile", async () => {
    const state = reactive({ clipped: true });
    let finish!: () => void;
    const complete = vi.fn(() => new Promise<void>(done => { finish = () => { state.clipped = false; done(); }; }));
    const view = mount({ resultClipped: id => id === "read-1" && state.clipped, thinkingClipped: () => false, complete });
    await flush();
    expect(complete).not.toHaveBeenCalled();

    await view.open();
    expect(complete).toHaveBeenCalledWith({ calls: ["read-1"] });
    expect(text(byTestId(view.root, "tool-full-loading")!)).toContain("正在载入完整输出");
    expect(flat(view.root).some(n => String(n.props.class ?? "").includes("test-result"))).toBe(false);

    finish(); await flush();
    expect(byTestId(view.root, "tool-full-loading")).toBeUndefined();
  });

  it("offers a retry when the whole output did not come", async () => {
    const complete = vi.fn().mockRejectedValueOnce(new Error("offline")).mockResolvedValue(undefined);
    const view = mount({ resultClipped: () => true, thinkingClipped: () => false, complete });
    await view.open();
    const loading = byTestId(view.root, "tool-full-loading")!;
    expect(text(loading)).toContain("完整输出没有载入成功");
    const retry = flat(loading).find(n => n.tag === "button")!;
    (retry.props.onClick as () => void)(); await flush();
    expect(complete).toHaveBeenCalledTimes(2);
  });
});
