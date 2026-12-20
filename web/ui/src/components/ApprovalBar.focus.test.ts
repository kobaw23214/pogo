import { readFileSync } from "node:fs";
import { compile } from "@vue/compiler-dom";
import { parse } from "@vue/compiler-sfc";
import * as Vue from "vue";
import { transpileModule, ScriptTarget } from "typescript";
import { createRenderer, defineComponent, h, nextTick, reactive, type App, type Component } from "vue";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { PendingGate } from "@/api/types";
import { i18n, setLocale } from "@/i18n";
import ApprovalBar from "./ApprovalBar.vue";

// Where focus goes when a confirmation is answered (board 45). The bar itself
// never takes focus; it reports that a card was answered from inside it — a
// click on a button, or Tab and Enter — so the page can put focus back where
// typing continues. Mounted on a small host tree: the rule is about which
// element holds focus at the moment of the answer.

function clientComponent(component: Component, file: string): Component {
  const template = parse(readFileSync(new URL(file, import.meta.url), "utf8")).descriptor.template!.content;
  const render = new Function("Vue", transpileModule(compile(template, { mode: "function", expressionPlugins: ["typescript"] }).code, { compilerOptions: { target: ScriptTarget.ES2022 } }).outputText)(Vue);
  render._rc = true;
  const original = component as unknown as { setup(props: unknown, context: unknown): Record<string, unknown> };
  return { ...component, ssrRender: undefined, setup: (props: unknown, context: unknown) => ({ ...original.setup(props, context) }), render } as Component;
}
const ClientBar = clientComponent(ApprovalBar, "./ApprovalBar.vue");

interface HostNode { tag: string; text: string; props: Record<string, unknown>; children: HostNode[]; parent: HostNode | null; contains(other: unknown): boolean; querySelector(): null }
function host(tag: string, text = ""): HostNode {
  const node: HostNode = { tag, text, props: {}, children: [], parent: null, contains: other => node === other || node.children.some(child => child.contains(other)), querySelector: () => null };
  return node;
}
const renderer = createRenderer<HostNode, HostNode>({
  createElement: tag => host(tag), createText: text => host("text", text), createComment: text => host("comment", text),
  setText: (node, value) => { node.text = value; }, setElementText: (node, value) => { node.text = value; node.children = []; },
  patchProp: (node, key, _previous, value) => { node.props[key] = value; }, setScopeId() {},
  insert(node, parent, anchor) {
    if (node.parent) { const index = node.parent.children.indexOf(node); if (index >= 0) node.parent.children.splice(index, 1); }
    node.parent = parent; const index = anchor ? parent.children.indexOf(anchor) : -1;
    if (index < 0) parent.children.push(node); else parent.children.splice(index, 0, node);
  },
  remove(node) { if (node.parent) { const index = node.parent.children.indexOf(node); if (index >= 0) node.parent.children.splice(index, 1); } node.parent = null; },
  parentNode: node => node.parent, nextSibling: node => node.parent?.children[node.parent.children.indexOf(node) + 1] ?? null,
});
const flat = (node: HostNode): HostNode[] => [node, ...node.children.flatMap(flat)];

const gate = (id: string): PendingGate => ({ gate_id: id, call_id: "c-" + id, tool: "bash", args: { command: "make" }, deadline: 0 });
const doc = { activeElement: null as unknown, body: {}, documentElement: {}, addEventListener: vi.fn(), removeEventListener: vi.fn() };
const apps: App[] = [];
beforeEach(() => { setLocale("zh-CN"); doc.activeElement = doc.body; vi.stubGlobal("document", doc); });
afterEach(() => { apps.splice(0).forEach(app => app.unmount()); vi.unstubAllGlobals(); });

function mount(gates: PendingGate[]) {
  const props = reactive({ gates, keyboard: true });
  const closed: boolean[] = [], decided: unknown[] = [];
  // The card stands in as one button: pressing it answers "allow".
  const answers: Array<() => void> = [];
  const app = renderer.createApp({ setup: () => () => props.gates.length ? h(ClientBar, { ...props, onClosed: (focused: boolean) => closed.push(focused), onDecide: (answer: unknown) => decided.push(answer) }) : null }).use(i18n);
  app.component("GateCard", defineComponent({ emits: ["decide"], setup: (_props, { emit, expose }) => {
    answers.push(() => emit("decide", { allow: true }));
    expose({ primaryAction: () => emit("decide", { allow: true }), reject: () => emit("decide", { allow: false }), rewriting: false });
    return () => h("div", { class: "card" }, [h("button", { class: "allow" })]);
  } }));
  // The SFC was compiled for the server by the test runner; its setup asks for this.
  app.provide(Vue.ssrContextKey, { modules: new Set() });
  const root = host("root"); apps.push(app); app.mount(root);
  const button = () => flat(root).find(node => node.tag === "button")!;
  return { root, props, closed, decided, press: () => answers[answers.length - 1]!(), button };
}

describe("where focus goes after a confirmation is answered", () => {
  it("returns to the composer when the answer came from a button on the card, even though the button has given focus up by the time the card goes", async () => {
    const bar = mount([gate("g1")]);
    doc.activeElement = bar.button();
    bar.press();
    expect(bar.decided).toEqual([{ gateId: "g1", allow: true }]);
    // The card disables its buttons while the answer is sent: focus is already on the page body.
    doc.activeElement = doc.body;
    bar.props.gates = []; await nextTick();
    expect(bar.closed).toEqual([true]);
  });

  it("returns to the composer between two cards as well, rather than landing on the next card's buttons", async () => {
    const bar = mount([gate("g1"), gate("g2")]);
    doc.activeElement = bar.button();
    bar.press();
    doc.activeElement = doc.body;
    bar.props.gates = [gate("g2")]; await nextTick();
    expect(bar.closed).toEqual([true]);
    // The second one answered from the composer: nothing to give back.
    bar.press();
    bar.props.gates = []; await nextTick();
    expect(bar.closed).toEqual([true, false]);
  });

  it("leaves focus alone when the answer came from somewhere else — the composer, or nowhere", async () => {
    const composer = host("textarea");
    const bar = mount([gate("g1")]);
    doc.activeElement = composer;
    bar.press();
    bar.props.gates = []; await nextTick();
    expect(bar.closed).toEqual([false]);
  });

  it("says nothing about focus when the pager only moved to another card", async () => {
    const bar = mount([gate("g1"), gate("g2")]);
    bar.props.gates = [gate("g2"), gate("g1")]; await nextTick();
    expect(bar.closed).toEqual([]);
  });
});
