import { readFileSync } from "node:fs";
import { compile } from "@vue/compiler-dom";
import { parse } from "@vue/compiler-sfc";
import ts from "typescript";
import * as Vue from "vue";
import { createRenderer, defineComponent, h, nextTick, reactive, type App, type Component } from "vue";
import { afterEach, describe, expect, it, vi } from "vitest";
import { i18n, setLocale } from "@/i18n";
import { cardDisclosureKey, createCardDisclosureState } from "@/agent/cardDisclosure";
import type { TimelineCall } from "@/agent/timeline";
import ToolCall from "./ToolCall.vue";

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
const find = (root: Node, predicate: (n: Node) => boolean) => {
  const result = flat(root).find(predicate); if (!result) throw new Error("Expected node missing"); return result;
};
const hasClass = (n: Node, name: string) => String(n.props.class ?? "").split(/\s+/).includes(name);
const apps: App[] = [];
afterEach(() => { apps.splice(0).forEach(app => app.unmount()); });

// Same client-render harness as ToolCall.disclosure.test.ts. The header is a stub
// that shows the open-file target it is handed, and each result view a stub that
// says which one was chosen.
function mount(tool: TimelineCall) {
  setLocale("zh-CN");
  const props = reactive({ call: tool, runActive: false, layered: false, fullDetails: false, reveal: false, defaultExpanded: true });
  const app = renderer.createApp({ render: () => h(ClientCall, props) }).use(i18n);
  app.provide(Vue.ssrContextKey, { modules: new Set() }); app.provide(cardDisclosureKey, createCardDisclosureState(() => "session-a"));
  app.component("ToolCallHeader", defineComponent({ props: ["presentation", "expandable", "open", "controls", "fileTarget"], setup: p => () => h("button", {
    class: "tool-header", "data-path": p.fileTarget?.path ?? "", "data-folder": p.fileTarget?.folder ? "yes" : "no",
  }, p.presentation.meta ?? "") }));
  for (const name of ["SubagentResult", "UserInputResult", "AgentWorkflowResult", "McpResult", "SkillResult", "BashResult", "SkillSavedResult", "ShortcutResult", "ShortcutMutationResult", "ReadResult", "ReadManyResult", "LsResult", "SearchResult", "EditResult", "WriteResult", "AnswerText", "TodoResult", "CodeBlock", "AnsiText", "IncomingArgsView", "GateCard", "LiveFileBody"]) {
    app.component(name, defineComponent({ setup: () => () => h("span", { class: "stub-" + name }) }));
  }
  const root = node("root"); apps.push(app); app.mount(root);
  return root;
}
const read = (path: string, result: NonNullable<TimelineCall["result"]>): TimelineCall => ({ callId: "read-1", name: "read", args: { path }, running: false, orphaned: false, result });

describe("a read that named a directory", () => {
  it("is drawn as a listing, counted in entries, and its link opens the folder", async () => {
    const root = mount(read("expand-mcp/world", { call_id: "read-1", text: "[A directory, not a file]\nScope.java\nWorld.java",
      details: { path: "expand-mcp/world", entries: 2, files: 2, total: 2, directory: true } }));
    await nextTick();
    const header = find(root, n => hasClass(n, "tool-header"));
    expect(header.props["data-folder"]).toBe("yes");
    expect(header.props["data-path"]).toBe("expand-mcp/world");
    expect(text(header)).toBe("2 项");
    expect(flat(root).some(n => hasClass(n, "stub-LsResult"))).toBe(true);
    expect(flat(root).some(n => hasClass(n, "stub-ReadResult"))).toBe(false);
  });

  it("opens the folder from a transcript where the read failed on it", async () => {
    const root = mount(read("expand-mcp/world", { call_id: "read-1", text: "read expand-mcp/world: is a directory", is_error: true }));
    await nextTick();
    expect(find(root, n => hasClass(n, "tool-header")).props["data-folder"]).toBe("yes");
  });

  it("leaves a file's read as it was", async () => {
    const root = mount(read("expand-mcp/world/World.java", { call_id: "read-1", text: "class World {}",
      details: { path: "expand-mcp/world/World.java", total_lines: 1, shown_lines: 1, first_line: 1 } }));
    await nextTick();
    const header = find(root, n => hasClass(n, "tool-header"));
    expect(header.props["data-folder"]).toBe("no");
    expect(flat(root).some(n => hasClass(n, "stub-ReadResult"))).toBe(true);
  });
});
