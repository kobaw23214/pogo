import { readFileSync } from "node:fs";
import { compile } from "@vue/compiler-dom";
import { parse } from "@vue/compiler-sfc";
import ts from "typescript";
import * as Vue from "vue";
import { createRenderer, defineComponent, h, nextTick, onMounted, reactive, type App, type Component } from "vue";
import { afterEach, describe, expect, it, vi } from "vitest";
import { i18n, setLocale } from "@/i18n";
import { cardDisclosureKey, createCardDisclosureState } from "@/agent/cardDisclosure";
import type { TimelineCall } from "@/agent/timeline";
import ToolCall from "./ToolCall.vue";
import IncomingArgs from "./tools/IncomingArgs.vue";
import EditResult from "./tools/EditResult.vue";
import DiffView from "./DiffView.vue";

function clientComponent(component: Component, file: string): Component {
  const template = parse(readFileSync(new URL(file, import.meta.url), "utf8")).descriptor.template!.content;
  const renderCode = ts.transpileModule(compile(template, { mode: "function", prefixIdentifiers: true, expressionPlugins: ["typescript"] }).code, { compilerOptions: { target: ts.ScriptTarget.ES2020 } }).outputText;
  const render = new Function("Vue", renderCode)(Vue);
  const original = component as unknown as { setup(props: unknown, context: unknown): Record<string, unknown> };
  return { ...component, ssrRender: undefined, setup: (props: unknown, context: unknown) => ({ ...original.setup(props, context) }), render } as Component;
}
const ClientCall = clientComponent(ToolCall, "./ToolCall.vue");
const ClientIncoming = clientComponent(IncomingArgs, "./tools/IncomingArgs.vue");
const ClientEdit = clientComponent(EditResult, "./tools/EditResult.vue");
const ClientDiff = clientComponent(DiffView, "./DiffView.vue");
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
const shown = (n: Node): boolean => n.style.display !== "none" && (!n.parent || shown(n.parent));
const hasClass = (n: Node, name: string) => String(n.props.class ?? "").split(/\s+/).includes(name);
const call = (extra: Partial<TimelineCall> = {}): TimelineCall => ({ callId: "read-1", name: "read", args: { path: "note.txt" }, running: false, orphaned: false, result: { call_id: "read-1", text: "original result" }, ...extra });
const apps: App[] = [];
afterEach(() => { apps.splice(0).forEach(app => app.unmount()); vi.useRealTimers(); vi.unstubAllGlobals(); });

function mount(extra: Record<string, unknown> = {}, tool = call()) {
  setLocale("zh-CN");
  const props = reactive({ call: tool, runActive: false, layered: true, fullDetails: false, reveal: false, defaultExpanded: false, ...extra });
  const state = createCardDisclosureState(() => "session-a");
  let resultMounts = 0;
  let liveMounts = 0;
  const app = renderer.createApp({ render: () => h(ClientCall, props) }).use(i18n);
  app.provide(Vue.ssrContextKey, { modules: new Set() }); app.provide(cardDisclosureKey, state);
  app.component("ToolCallHeader", defineComponent({ props: ["presentation", "expandable", "open", "controls"], emits: ["toggle", "open-file"], setup: (p, { emit, slots }) => () => h("button", { class: "tool-header", "aria-expanded": p.open, disabled: !p.expandable, onClick: () => emit("toggle") }, [
    p.presentation.name,
    h("span", { class: "test-change" }, p.presentation.change ? `+${p.presentation.change.added}${p.presentation.change.removed ? ` −${p.presentation.change.removed}` : ""}` : ""),
    slots.default?.(),
  ]) }));
  // The live file body's own behaviour is tested on its own (LiveFileBody.test.ts):
  // here, which arguments it is given, that it says the server's counts, and how often it mounts.
  app.component("LiveFileBody", defineComponent({ props: ["name", "incoming", "args", "live", "result"], emits: ["stats", "settled"], setup: (p, { emit }) => {
    onMounted(() => liveMounts++);
    Vue.watchEffect(() => {
      if (p.incoming) emit("stats", { added: p.incoming.preview_added ?? 0, removed: p.incoming.preview_removed ?? 0 });
      emit("settled", !p.incoming);
    });
    return () => h("div", { class: "test-live-file", receipt: p.result }, p.incoming ? `typing ${p.incoming.tail ?? ""}` : "typed from the arguments");
  } }));
  app.component("CodeBlock", defineComponent({ props: ["code"], setup: p => { onMounted(() => resultMounts++); return () => h("pre", { class: "test-result" }, p.code); } }));
  app.component("AnsiText", defineComponent({ props: ["text"], setup: p => () => h("pre", { class: "test-live" }, p.text) }));
  app.component("IncomingArgsView", ClientIncoming);
  app.component("EditResult", ClientEdit);
  app.component("DiffView", ClientDiff);
  app.component("GateCard", defineComponent({ props: ["gate"], setup: p => () => h("div", { class: "test-gate" }, p.gate.gate_id) }));
  for (const name of ["SubagentResult", "UserInputResult", "AgentWorkflowResult", "McpResult", "SkillResult", "BashResult", "SkillSavedResult", "ShortcutResult", "ShortcutMutationResult", "ReadResult", "ReadManyResult", "LsResult", "SearchResult", "WriteResult", "AnswerText", "TodoResult"]) {
    app.component(name, defineComponent({ setup: () => () => h("span", { class: "stub-" + name }) }));
  }
  const root = node("root"); apps.push(app); app.mount(root);
  const toggle = () => (find(root, n => hasClass(n, "tool-header")).props.onClick as () => void)();
  return { root, props, state, toggle, mounts: () => resultMounts, liveMounts: () => liveMounts };
}

describe("a task-list update in the work log", () => {
  const todos = [{ task: "a", status: "completed" as const }, { task: "b", status: "in_progress" as const }];
  const update = (extra: Partial<TimelineCall> = {}) => call({ callId: "todo-1", name: "todo", args: { todos }, result: { call_id: "todo-1", text: "ok", details: { todos } }, ...extra });

  // The work log draws it as a card of its own (not layered), and it opened
  // nothing (user, 2026-12-04: "更新了任务清单" could not be clicked open).
  it("opens and closes like the rows around it, on the list it left", async () => {
    const { root, toggle, state } = mount({ layered: false }, update({ previousTodos: [{ task: "a", status: "in_progress" }, { task: "b", status: "pending" }] }));
    const header = () => find(root, n => hasClass(n, "tool-header"));
    expect(header().props.disabled).toBe(false);
    expect(header().props["aria-expanded"]).toBe(false);
    expect(flat(root).some(n => hasClass(n, "stub-TodoResult"))).toBe(false);
    toggle(); await nextTick();
    expect(header().props["aria-expanded"]).toBe(true);
    const body = find(root, n => hasClass(n, "stub-TodoResult"));
    expect(shown(body)).toBe(true); expect(state.choice("call:todo-1:details")).toBe(true);
    toggle(); await nextTick();
    expect(header().props["aria-expanded"]).toBe(false); expect(shown(body)).toBe(false);
  });

  it("starts closed wherever it is drawn, and opens with the rest in full mode", async () => {
    const { root, props } = mount({ layered: true }, update());
    expect(flat(root).some(n => hasClass(n, "stub-TodoResult"))).toBe(false);
    props.fullDetails = true; await nextTick();
    expect(shown(find(root, n => hasClass(n, "stub-TodoResult")))).toBe(true);
  });

  it("stays a plain row when a clear leaves nothing to show", async () => {
    const cleared = call({ callId: "todo-2", name: "todo", args: { todos: [] }, result: { call_id: "todo-2", text: "ok", details: { todos: null } } });
    const { root, toggle } = mount({ layered: false }, cleared);
    expect(find(root, n => hasClass(n, "tool-header")).props.disabled).toBe(true);
    toggle(); await nextTick();
    expect(flat(root).some(n => hasClass(n, "stub-TodoResult") && shown(n))).toBe(false);
  });
});

describe("layered tool disclosure", () => {
  it("preserves memory note paths and excerpts as plain text in the expanded result", async () => {
    const excerpt = ".pogo/memory/release.md\n发布目录包含 <build> 和 `dist`";
    const { root, toggle } = mount({}, call({
      callId: "memory-1", name: "memory_search", args: { query: "发布目录" },
      result: { call_id: "memory-1", text: excerpt },
    }));
    expect(text(root)).toContain("搜索记忆");
    expect(text(root)).not.toContain(excerpt);
    toggle(); await nextTick();
    expect(text(find(root, n => hasClass(n, "test-result")))).toBe(excerpt);
  });

  it("keeps the legacy result visible unless the containing view opts in", () => {
    const { root, mounts } = mount({ layered: false });
    expect(text(root)).toContain("original result"); expect(mounts()).toBe(1);
    expect(find(root, n => hasClass(n, "tool-header")).props.disabled).toBe(true);
  });

  it("mounts the original result on the first click and retains its node and parent through folds", async () => {
    const { root, toggle, state, mounts } = mount();
    expect(mounts()).toBe(0); expect(text(root)).not.toContain("original result");
    toggle(); await nextTick();
    const result = find(root, n => hasClass(n, "test-result")), parent = result.parent;
    expect(shown(result)).toBe(true); expect(state.choice("call:read-1:details")).toBe(true);
    toggle(); await nextTick(); expect(shown(result)).toBe(false);
    toggle(); await nextTick();
    expect(find(root, n => hasClass(n, "test-result"))).toBe(result); expect(result.parent).toBe(parent); expect(mounts()).toBe(1);
  });

  it("temporarily reveals full mode and explicit locating without erasing a manual close, and adds no card for a pending confirmation", async () => {
    const { root, props, state, toggle } = mount(); state.set("call:read-1:details", false);
    props.fullDetails = true; await nextTick();
    const result = find(root, n => hasClass(n, "test-result")); expect(shown(result)).toBe(true);
    toggle(); expect(state.choice("call:read-1:details")).toBe(false);
    props.fullDetails = false; await nextTick(); expect(shown(result)).toBe(false);
    props.call.gate = { gate_id: "approval", call_id: "read-1", tool: "read", deadline: 60000 };
    // A pending confirmation neither opens the row nor puts a card in it: the
    // card is above the composer, and this step only says that it is waiting.
    await nextTick(); expect(flat(root).some(n => hasClass(n, "test-gate"))).toBe(false);
    delete props.call.gate; await nextTick();
    const restored = find(root, n => hasClass(n, "test-result")); expect(shown(restored)).toBe(false);
    props.reveal = true; await nextTick(); expect(shown(restored)).toBe(true);
    props.reveal = false; await nextTick(); expect(shown(restored)).toBe(false);
    expect(state.choice("call:read-1:details")).toBe(false);
  });

  it("uses a default-open failure only until the user chooses otherwise", async () => {
    const tool = call({ result: { call_id: "read-1", text: "a precise failure", is_error: true } });
    const { root, props, toggle, state } = mount({ defaultExpanded: true }, tool);
    const output = find(root, n => hasClass(n, "error-text")); expect(shown(output)).toBe(true);
    toggle(); await nextTick(); expect(shown(output)).toBe(false);
    expect(shown(find(root, n => hasClass(n, "error-summary")))).toBe(true);
    props.fullDetails = true; await nextTick(); props.fullDetails = false; await nextTick();
    expect(shown(output)).toBe(false); expect(state.choice("call:read-1:details")).toBe(false);
  });

  it.each([
    { name: "browser" as const, args: { action: "navigate", url: "https://example.test" }, details: { action: "navigate", ok: false }, output: "Browser could not open the page" },
    { name: "bash" as const, args: { command: "exit 2" }, details: { command: "exit 2", exit_code: 2 }, output: "Command failed with exit code 2" },
  ])("shows the $name failure summary when only structured details record failure", async fixture => {
    const { root, toggle } = mount({}, call({ name: fixture.name, args: fixture.args,
      result: { call_id: "read-1", text: fixture.output, details: fixture.details } }));
    const summary = find(root, n => hasClass(n, "error-summary"));
    expect(shown(summary)).toBe(true); expect(text(summary)).toBe(fixture.output);
    expect(flat(root).some(n => hasClass(n, "error-text"))).toBe(false);
    toggle(); await nextTick();
    if (fixture.name === "bash") {
      // A command's failure is its output: shown once, by the command's own result, with no second copy over it.
      expect(shown(find(root, n => hasClass(n, "stub-BashResult")))).toBe(true);
      expect(flat(root).some(n => hasClass(n, "error-text"))).toBe(false);
    } else {
      expect(shown(find(root, n => hasClass(n, "error-text")))).toBe(true);
      expect(text(find(root, n => hasClass(n, "error-text")))).toBe(fixture.output);
    }
  });

  it("says why a step failed under its row: the end of a long message, where the reason is", () => {
    const path = "/private/var/folders/workspace/agents/ag_faf118bed22ce5e5e2b068f7018cb429/" + "deep/".repeat(60) + "src";
    const { root } = mount({}, call({ name: "ls", args: { path: "src" }, result: { call_id: "read-1", text: `stat ${path}: no such file or directory`, is_error: true } }));
    const reason = text(find(root, n => hasClass(n, "error-summary")));
    expect(reason.endsWith("src: no such file or directory")).toBe(true);
    expect(reason.startsWith("stat /private/var/folders/")).toBe(true);
    expect(reason.length).toBeLessThanOrEqual(160);
  });

  it("adds nothing under a failed command that printed nothing: its row carries the exit code", () => {
    const { root } = mount({}, call({ name: "bash", args: { command: "false" }, result: { call_id: "read-1", text: "", is_error: true, details: { command: "false", exit_code: 1 } as never } }));
    expect(flat(root).some(n => hasClass(n, "error-summary"))).toBe(false);
    // Any other step that failed without a word still gets the plain line.
    const other = mount({}, call({ result: { call_id: "read-1", text: "", is_error: true } }));
    expect(text(find(other.root, n => hasClass(n, "error-summary")))).not.toBe("");
  });

  it("lets an explicit row close consume a locate request that is still held by its parent", async () => {
    const { root, props, state, toggle } = mount({ reveal: true });
    const result = find(root, n => hasClass(n, "test-result"));
    expect(shown(result)).toBe(true); expect(state.choice("call:read-1:details")).toBeUndefined();
    toggle(); await nextTick(); expect(shown(result)).toBe(false);
    expect(props.reveal).toBe(true); expect(state.choice("call:read-1:details")).toBe(false);
    props.reveal = false; await nextTick(); props.reveal = true; await nextTick();
    expect(shown(result)).toBe(true); expect(state.choice("call:read-1:details")).toBe(false);
  });

  it("keeps a live output tail visible through disclosure and the same details host on completion", async () => {
    const lines = Array.from({ length: 12 }, (_, i) => `line ${i}`).join("\n");
    const { root, props, toggle } = mount({ runActive: true }, call({ running: true, result: undefined, liveOutput: lines }));
    const live = find(root, n => hasClass(n, "test-live"));
    expect(shown(live)).toBe(true); expect(text(live)).toContain("line 11"); expect(text(live)).not.toContain("line 0");
    toggle(); await nextTick(); expect(text(live)).toContain("line 0");
    const details = find(root, n => hasClass(n, "call-details"));
    props.call.running = false; props.call.liveOutput = undefined; props.call.result = { call_id: "read-1", text: "settled output" };
    await nextTick(); expect(find(root, n => hasClass(n, "call-details"))).toBe(details);
    expect(shown(find(root, n => hasClass(n, "test-result")))).toBe(true); expect(text(root)).toContain("settled output");
  });

  it("distinguishes running without output from an empty completed result", async () => {
    const { root, props, toggle } = mount({ runActive: true }, call({ running: true, result: undefined }));
    expect(text(root)).toContain("执行中 · 尚无输出"); expect(text(root)).not.toContain("等待模型");
    props.call.running = false; props.call.result = { call_id: "read-1", text: "" }; await nextTick(); toggle(); await nextTick();
    expect(text(root)).toContain("没有输出"); expect(text(root)).not.toContain("执行中 · 尚无输出");
  });

  it.each([false, true])("preserves selected live text on completion, including cross-block selections (%s)", async crossBlock => {
    const { root, props } = mount({ runActive: true, fullDetails: true }, call({ running: true, result: undefined, liveOutput: "a line being selected" }));
    const live = find(root, n => hasClass(n, "test-live"));
    let selecting = true;
    vi.stubGlobal("window", { getSelection: () => ({ toString: () => selecting ? "being selected" : "", anchorNode: crossBlock ? node("outside-prose") : live, focusNode: live, removeAllRanges: () => { selecting = false; } }) });
    props.call.liveOutput += "\nnew data"; await nextTick();
    expect(text(live)).toBe("a line being selected");
    props.call.running = false; props.call.result = { call_id: "read-1", text: "complete result" }; props.call.liveOutput = undefined; await nextTick();
    expect(find(root, n => hasClass(n, "test-live"))).toBe(live); expect(shown(live)).toBe(true);
    expect(text(root)).toContain("保留当前阅读位置");
    expect(shown(find(root, n => hasClass(n, "test-result")))).toBe(false);
    const action = find(root, n => n.tag === "button" && text(n) === "查看结果"); (action.props.onClick as () => void)(); await nextTick();
    expect(shown(live)).toBe(false); expect(shown(find(root, n => hasClass(n, "test-result")))).toBe(true);
  });

  it("retains the logical call host and preview choice across incoming arguments and tool execution", async () => {
    const { root, props, state } = mount({ incoming: { call_id: "read-1", name: "write", bytes: 5 } }, call({ name: "write", result: undefined }));
    const host = find(root, n => n.props["data-call-id"] === "read-1");
    // A write being generated is the row its started call will be: its verb.
    expect(text(root)).toContain("写入");
    state.set("call:read-1:details", true);
    Object.assign(props, { incoming: undefined }); props.call.running = true; await nextTick();
    expect(find(root, n => n.props["data-call-id"] === "read-1")).toBe(host);
    props.call.running = false; props.call.result = { call_id: "read-1", text: "write receipt" }; await nextTick();
    expect(shown(find(root, n => hasClass(n, "test-result")))).toBe(true); expect(state.choice("call:read-1:details")).toBe(true);
  });

  it("replaces the first sampled edit with the same final receipt above, inside and after reopening the code box", async () => {
    const incoming = { call_id: "read-1", name: "edit", head: "", tail: "", bytes: 0, preview_added: 2, preview_removed: 0 };
    const { root, props, toggle } = mount({ incoming, runActive: true }, call({ name: "edit", result: undefined }));
    await nextTick();
    const count = () => text(find(root, n => hasClass(n, "test-change")));
    expect(count()).toBe("+2");
    const diff = [" 1 common", "+2 x", "+3 y", "   … 8 unchanged line(s)", "-10 old", "-11 old2", "-12 old3",
      ...Array.from({ length: 15 }, (_, n) => "+" + (n + 12) + " new")].join("\n");
    const details = { path: "app.py", edits: 2, added: 17, removed: 3, diff, patch: "" };
    Object.assign(props, { incoming: undefined });
    props.call.result = { call_id: "read-1", text: "done", details };
    await nextTick();
    expect(count()).toBe("+17 −3");
    expect(find(root, n => hasClass(n, "test-live-file")).props.receipt).toEqual({ path: "app.py", diff: details.diff, added: 17, removed: 3 });
    toggle(); await nextTick();
    const expanded = () => find(root, n => hasClass(n, "diff"));
    expect(shown(expanded())).toBe(true);
    expect(text(find(expanded(), n => hasClass(n, "stat")))).toBe("+17-3");
    expect(flat(expanded()).filter(n => hasClass(n, "add"))).toHaveLength(17);
    expect(flat(expanded()).filter(n => hasClass(n, "del"))).toHaveLength(3);
    toggle(); await nextTick();
    expect(count()).toBe("+17 −3");
    expect(shown(expanded())).toBe(false);
    toggle(); await nextTick();
    expect(text(find(expanded(), n => hasClass(n, "stat")))).toBe("+17-3");
  });

  it.each(["edit", "write"] as const)("types a %s's lines in one place from its first argument to its end, until the row is toggled", async name => {
    const incoming = reactive({ call_id: "read-1", name: "", head: "", tail: "", bytes: 0, lines: 0, preview_added: 0, preview_removed: 0 });
    const { root, props, state, toggle, mounts, liveMounts } = mount({ incoming, runActive: true }, call({ name, result: undefined }));
    const host = find(root, n => n.props["data-call-id"] === "read-1");
    state.set("call:read-1:details", false);
    Object.assign(incoming, { name, head: '{"path":"note.txt","content":"', tail: "first code fragment", bytes: 64, lines: 2, preview_added: 2, preview_removed: 1 });
    await nextTick();
    const live = find(root, n => hasClass(n, "test-live-file"));
    expect(shown(live)).toBe(true); expect(text(live)).toContain("first code fragment");
    expect(text(find(root, n => hasClass(n, "test-change")))).toBe("+2 −1");
    expect(text(root)).toContain("尚未写入");

    // Every fragment reaches the lines at once: no second-long sampling for a file.
    Object.assign(incoming, { tail: "next code fragment", bytes: 128, lines: 7, preview_added: 7, preview_removed: 3 });
    await nextTick();
    expect(find(root, n => hasClass(n, "test-live-file"))).toBe(live); expect(text(live)).toContain("next code fragment");
    expect(text(find(root, n => hasClass(n, "test-change")))).toBe("+7 −3");
    expect(state.choice("call:read-1:details")).toBe(false);

    // The call starts: the same lines carry on (not drawn again), the row keeps its count, and nothing says "no output".
    Object.assign(props, { incoming: undefined }); props.call.running = true; await nextTick();
    expect(find(root, n => hasClass(n, "test-live-file"))).toBe(live); expect(liveMounts()).toBe(1);
    expect(text(live)).toBe("typed from the arguments");
    expect(text(find(root, n => hasClass(n, "test-change")))).toBe("+7 −3");
    expect(flat(root).some(n => hasClass(n, "running-empty"))).toBe(false);

    // It ends: the lines stay where they were typed, and the result waits to be asked for.
    props.call.running = false; props.call.result = { call_id: "read-1", text: "final file receipt" }; await nextTick();
    expect(find(root, n => n.props["data-call-id"] === "read-1")).toBe(host);
    expect(find(root, n => hasClass(n, "test-live-file"))).toBe(live); expect(shown(live)).toBe(true);
    expect(mounts()).toBe(0); expect(liveMounts()).toBe(1);
    // Opening the row is the reader's choice: the result, and the typed lines give way.
    toggle(); await nextTick();
    expect(shown(find(root, n => hasClass(n, "test-result")))).toBe(true);
    expect(flat(root).some(n => hasClass(n, "test-live-file"))).toBe(false);
  });

  it("shows only a typing file's lines in folded live work, and its row around the same lines once the work is opened", async () => {
    const incoming = { call_id: "read-1", name: "write", head: '{"path":"note.txt","content":"', tail: "abc", bytes: 40, lines: 1 };
    const { root, props, liveMounts } = mount({ incoming, runActive: true, bare: true }, call({ name: "write", result: undefined }));
    const live = find(root, n => hasClass(n, "test-live-file"));
    expect(flat(root).some(n => hasClass(n, "tool-header"))).toBe(false);
    expect(hasClass(find(root, n => n.props["data-call-id"] === "read-1"), "bare")).toBe(true);
    Object.assign(props, { bare: false }); await nextTick();
    expect(flat(root).some(n => hasClass(n, "tool-header"))).toBe(true);
    expect(find(root, n => hasClass(n, "test-live-file"))).toBe(live); expect(liveMounts()).toBe(1);
    // Not a file: folding leaves it to the status line, as before.
    const other = mount({ incoming: { call_id: "read-1", name: "bash", tail: "ls", bytes: 2 }, bare: true }, call({ name: "bash", result: undefined }));
    expect(flat(other.root).some(n => hasClass(n, "test-live-file"))).toBe(false);
  });

  it("types a write that started with its arguments complete, and keeps a finished one as the usual row", async () => {
    const started = mount({ runActive: true }, call({ name: "write", args: { path: "a.md", content: "x\ny" }, running: true, result: undefined }));
    expect(shown(find(started.root, n => hasClass(n, "test-live-file")))).toBe(true);
    const finished = mount({}, call({ name: "write", args: { path: "a.md", content: "x\ny" }, result: { call_id: "read-1", text: "done" } }));
    expect(flat(finished.root).some(n => hasClass(n, "test-live-file"))).toBe(false);
  });
});
