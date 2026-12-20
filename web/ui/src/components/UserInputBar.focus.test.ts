import { readFileSync } from "node:fs";
import { compile } from "@vue/compiler-dom";
import { parse } from "@vue/compiler-sfc";
import * as Vue from "vue";
import { transpileModule, ScriptTarget } from "typescript";
import { createRenderer, h, nextTick, reactive, ref, type App, type Component } from "vue";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { PendingUserInput } from "@/api/types";
const announced = vi.hoisted(() => [] as { text: string; now: boolean }[]);
vi.mock("@/a11y/announce", () => ({ announce: (text: string, options: { now?: boolean } = {}) => { announced.push({ text, now: !!options.now }); return true; } }));
import { i18n, setLocale } from "@/i18n";
import UserInputBar from "./UserInputBar.vue";
import ElicitationCard from "./ElicitationCard.vue";


// Where focus is while a question waits (board 45). The same rule as the
// confirmation card: the card does not take focus when it comes up, it is one
// call away (the composer's Shift+Tab), and once the reader is inside it,
// stepping to the next question keeps them inside. Mounted on a small host
// tree, because the rule is about which element holds focus.

function clientComponent(component: Component, file: string): Component {
  const template = parse(readFileSync(new URL(file, import.meta.url), "utf8")).descriptor.template!.content;
  const render = new Function("Vue", transpileModule(compile(template, { mode: "function", expressionPlugins: ["typescript"] }).code, { compilerOptions: { target: ScriptTarget.ES2022 } }).outputText)(Vue);
  render._rc = true;
  const original = component as unknown as { setup(props: unknown, context: unknown): Record<string, unknown> };
  return { ...component, ssrRender: undefined, setup: (props: unknown, context: unknown) => ({ ...original.setup(props, context) }), render } as Component;
}
const ClientBar = clientComponent(UserInputBar, "./UserInputBar.vue");
const ClientElicitation = clientComponent(ElicitationCard, "./ElicitationCard.vue");

interface HostNode { tag: string; text: string; value: string; props: Record<string, unknown>; children: HostNode[]; parent: HostNode | null; contains(other: unknown): boolean; focus(): void; querySelectorAll(tag: string): HostNode[] }
const focused: HostNode[] = [];
function host(tag: string, text = ""): HostNode {
  const node: HostNode = { tag, text, value: "", props: {}, children: [], parent: null, contains: other => node === other || node.children.some(child => child.contains(other)), focus: () => { focused.push(node); }, querySelectorAll: name => flat(node).filter(item => item.tag === name) };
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
const text = (node: HostNode): string => node.text + node.children.map(text).join("");

const questions: PendingUserInput["questions"] = [
  { id: "scope", header: "范围", question: "这次评估希望覆盖哪些部分？", multi_select: true, options: [{ label: "代码结构", description: "目录、模块划分" }, { label: "测试", description: "覆盖情况" }] },
  { id: "depth", header: "深度", question: "要看多细？", multi_select: false, options: [{ label: "概览", description: "十分钟读完" }, { label: "逐个文件", description: "更慢" }] },
];
const request: PendingUserInput = { request_id: "q1", call_id: "c1", revision: 1, deadline: 0, questions };
const doc = { activeElement: null as unknown, body: {}, getElementById: () => null };
const apps: App[] = [];
beforeEach(() => { setLocale("zh-CN"); focused.length = 0; doc.activeElement = doc.body; announced.length = 0; vi.stubGlobal("document", doc); });
afterEach(() => { apps.splice(0).forEach(app => app.unmount()); vi.unstubAllGlobals(); });

function mount(requests: PendingUserInput[] = [request]) {
  const props = reactive({ requests, pending: {} as Record<string, boolean>, errors: {} as Record<string, string> });
  const bar = ref<{ focus(): boolean } | null>(null);
  const onAnswer = vi.fn(), onSkip = vi.fn();
  const app = renderer.createApp({ setup: () => () => h(ClientBar, { ...props, ref: bar, onAnswer, onSkip }) }).use(i18n);
  app.component("ElicitationCard", ClientElicitation);
  app.component("BlockGlyph", { render: () => null });
  // The template compiled here resolves components by name; the card's button
  // is the base PgButton, a plain button with its slot on this host tree.
  app.component("PgButton", { inheritAttrs: false, setup: (_props: unknown, { attrs, slots }: { attrs: Record<string, unknown>; slots: { default?: () => unknown } }) => () => h("button", attrs, slots.default?.() as never) });
  // The SFC was compiled for the server by the test runner; its setup asks for this.
  app.provide(Vue.ssrContextKey, { modules: new Set() });
  const root = host("root"); apps.push(app); app.mount(root);
  const heading = () => flat(root).find(node => node.tag === "h3")!;
  const next = () => flat(root).find(node => node.tag === "button" && text(node).includes("继续"))!;
  const option = (label: string) => flat(root).find(node => node.tag === "input" && flat(node.parent!).some(part => text(part).includes(label)))!;
  const click = (id: string) => (flat(root).find(node => node.props["data-testid"] === id)!.props.onClick as () => void)();
  return { root, props, bar, heading, next, option, onAnswer, onSkip, click };
}

describe("DSH saves are explicit and have no composer draft or voice announcements", () => {
  const dsh: PendingUserInput = {
    ...request, questions: [], source: { kind: "dsh", mode: "form", server: "demo", message: "review" },
    fields: [{ name: "apiKey", kind: "text", title: "Key", format: "password", required: true }],
  };

  it("submits an empty answer only on explicit confirmation", async () => {
    const view = mount([{ ...dsh, fields: undefined }]);
    await nextTick();
    expect(announced).toEqual([]);
    expect(view.onAnswer).not.toHaveBeenCalled();
    view.click("dsh-save");
    expect(view.onAnswer).toHaveBeenCalledWith({ requestId: "q1", revision: 1, answers: {} });
  });

  it("validates, sends only the user's entry and clears it immediately", async () => {
    const view = mount([dsh]);
    const input = view.root.querySelectorAll("input")[0]!;
    view.click("dsh-save");
    await nextTick();
    expect(view.onAnswer).not.toHaveBeenCalled();
    input.value = "only-this-time";
    expect(JSON.stringify(view.props)).not.toContain(input.value);
    view.click("dsh-save");
    expect(view.onAnswer).toHaveBeenCalledWith({ requestId: "q1", revision: 1, answers: { apiKey: ["only-this-time"] } });
    expect(input.value).toBe("");
    expect(announced).toEqual([]);
  });

  it.each(["cancel", "decline"])("clears the secret on %s and sends no answers", action => {
    const view = mount([dsh]);
    const input = view.root.querySelectorAll("input")[0]!;
    input.value = "temporary";
    view.click(`dsh-${action}`);
    expect(input.value).toBe("");
    expect(view.onAnswer).not.toHaveBeenCalled();
    expect(view.onSkip).toHaveBeenCalledWith({ requestId: "q1", revision: 1, ...(action === "decline" ? { decline: true } : {}) });
  });

  it("discards a partially entered secret when the revision changes", async () => {
    const view = mount([dsh]);
    const input = view.root.querySelectorAll("input")[0]!;
    input.value = "temporary";
    view.props.requests = [{ ...dsh, revision: 2 }];
    await nextTick();
    expect(input.value).toBe("");
    expect(view.root.querySelectorAll("input")[0]?.value).toBe("");
    expect(view.onAnswer).not.toHaveBeenCalled();
  });
});

describe("where focus is while a question waits", () => {
  it("stays where it was when the question comes up, and the question is said once instead", async () => {
    mount();
    await nextTick(); await nextTick();
    expect(focused).toEqual([]);
    // Said at once, with how many choices and the keys that reach them (ui-details 46).
    expect(announced).toEqual([{ text: "等你回答：这次评估希望覆盖哪些部分？ 有 2 个选项。在输入框里按 Shift+Tab 到问题上，再按数字键选。", now: true }]);
  });

  it("goes to the question in one call, which is what the composer's Shift+Tab makes", async () => {
    const bar = mount();
    await nextTick();
    expect(bar.bar.value!.focus()).toBe(true);
    await nextTick();
    expect(focused).toEqual([bar.heading()]);
    expect(text(bar.heading())).toBe("这次评估希望覆盖哪些部分？");
  });

  it("follows a reader who is inside the card to the next question, and leaves one who is not", async () => {
    const inside = mount();
    await nextTick();
    // Chosen with the keyboard from inside the card, then on to the next question.
    (inside.option("代码结构").props.onChange as () => void)();
    doc.activeElement = inside.next();
    (inside.next().props.onClick as () => void)();
    await nextTick(); await nextTick();
    expect(text(inside.heading())).toBe("要看多细？");
    expect(focused).toEqual([inside.heading()]);

    focused.length = 0;
    const outside = mount();
    await nextTick();
    (outside.option("代码结构").props.onChange as () => void)();
    // A click in a browser that does not focus buttons: focus is still in the composer.
    doc.activeElement = host("textarea");
    (outside.next().props.onClick as () => void)();
    await nextTick(); await nextTick();
    expect(text(outside.heading())).toBe("要看多细？");
    expect(focused).toEqual([]);
  });

  it("has nothing to focus once the question is gone", async () => {
    const bar = mount();
    await nextTick();
    bar.props.requests = [];
    await nextTick();
    expect(bar.bar.value?.focus() ?? false).toBe(false);
  });
});
