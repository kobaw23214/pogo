import { readFileSync } from "node:fs";
import { compile } from "@vue/compiler-dom";
import { parse } from "@vue/compiler-sfc";
import ts from "typescript";
import * as Vue from "vue";
import { createRenderer, defineComponent, h, nextTick, reactive, type App, type Component } from "vue";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { RevealScheduler } from "@/agent/streamReveal";
import { activityFileTyping, activityItemNeedsAttention } from "@/agent/activityRuns";
import { typingFileCalls } from "@/agent/liveFileArgs";
import type { TurnItem } from "@/agent/timeline";
import LiveFileBody from "./LiveFileBody.vue";

// The component's own template, compiled for a client render into plain nodes
// (the same harness as ToolCall.disclosure.test.ts), with the diff it draws
// stubbed to its rows' text.
function clientComponent(component: Component, file: string): Component {
  const template = parse(readFileSync(new URL(file, import.meta.url), "utf8")).descriptor.template!.content;
  const renderCode = ts.transpileModule(compile(template, { mode: "function", prefixIdentifiers: true, expressionPlugins: ["typescript"] }).code, { compilerOptions: { target: ts.ScriptTarget.ES2020 } }).outputText;
  const render = new Function("Vue", renderCode)(Vue);
  const original = component as unknown as { setup(props: unknown, context: unknown): Record<string, unknown> };
  return { ...component, ssrRender: undefined, setup: (props: unknown, context: unknown) => ({ ...original.setup(props, context) }), render } as Component;
}
const ClientBody = clientComponent(LiveFileBody, "./LiveFileBody.vue");
interface Node { tag: string; text: string; props: Record<string, unknown>; children: Node[]; parent: Node | null; }
const node = (tag: string, text = ""): Node => ({ tag, text, props: {}, children: [], parent: null });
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

function frames() {
  let now = 0;
  let id = 0;
  const queue = new Map<number, () => void>();
  const scheduler: RevealScheduler = { now: () => now, request: cb => { queue.set(++id, cb); return id; }, cancel: handle => { queue.delete(handle); } };
  return {
    scheduler,
    run(ms: number, step = 16) {
      for (let t = 0; t < ms; t += step) {
        now += step;
        const due = [...queue.values()];
        queue.clear();
        due.forEach(cb => cb());
      }
    },
  };
}

const apps: App[] = [];
afterEach(() => { apps.splice(0).forEach(app => app.unmount()); vi.unstubAllGlobals(); });

function mount(initial: Record<string, unknown>) {
  const clock = frames();
  const props = reactive({ scheduler: clock.scheduler, live: true, ...initial }) as Record<string, unknown>;
  const stats: { added: number; removed: number }[] = [];
  const settled: boolean[] = [];
  const app = renderer.createApp({ render: () => h(ClientBody, { ...props, onStats: (value: { added: number; removed: number }) => stats.push(value), onSettled: (value: boolean) => settled.push(value) }) });
  app.provide(Vue.ssrContextKey, { modules: new Set() });
  app.component("LiveFileDiff", defineComponent({ props: ["path", "added", "removed", "showRemoved", "rows", "earlier"], setup: p => () => h("div", { class: "diff" }, p.rows.map((row: { kind: string; text: string }) => h("div", { class: `row ${row.kind}` }, row.text + "\n"))) }));
  const root = node("root");
  apps.push(app);
  app.mount(root);
  /** What the rows say, as text: each row without its "+N " prefix. */
  const lines = () => flat(root).filter(n => String(n.props.class ?? "").startsWith("row ")).map(n => text(n).replace(/\n$/, "").replace(/^[+-]\s*\d*\s?/, ""));
  return { root, props, clock, stats, settled, lines };
}

const fileText = Array.from({ length: 40 }, (_, i) => `line ${i + 1} of the notes`).join("\n");
const raw = (content: string) => JSON.stringify({ path: "notes/a.md", content }).slice(0, -2);

describe("a file typing in while it is written", () => {
  it("types the arguments in frame by frame, never a block at once", async () => {
    const incoming = reactive({ call_id: "c", name: "write", head: "", tail: "", bytes: 0, lines: 0 });
    const { props, clock, lines } = mount({ name: "write", incoming });
    expect(lines()).toEqual([]);
    const text = raw(fileText);
    Object.assign(incoming, { head: text.slice(0, 4096), tail: text, bytes: text.length, lines: 39 });
    await nextTick();
    // Arrived, not yet drawn: nothing until a frame types some of it.
    expect(lines().join("\n").length).toBeLessThan(20);
    clock.run(48);
    await nextTick();
    const early = lines().join("\n").length;
    expect(early).toBeGreaterThan(0);
    expect(early).toBeLessThan(fileText.length);
    clock.run(2500);
    await nextTick();
    expect(lines().join("\n")).toBe(fileText);
    expect(props.name).toBe("write");
  });

  it("carries on across the call's start — nothing redrawn, nothing lost — and is done within 600 ms of it", async () => {
    const text = raw(fileText);
    const incoming = { call_id: "c", name: "write", head: text.slice(0, 4096), tail: text, bytes: text.length, lines: 39 };
    const { props, clock, lines, settled } = mount({ name: "write", incoming });
    clock.run(80);
    await nextTick();
    const before = lines().join("\n");
    expect(before.length).toBeGreaterThan(0);
    expect(before.length).toBeLessThan(fileText.length);
    Object.assign(props, { incoming: undefined, args: { path: "notes/a.md", content: fileText } });
    await nextTick();
    expect(lines().join("\n").startsWith(before)).toBe(true);
    expect(lines().join("\n").length).toBeGreaterThanOrEqual(before.length);
    clock.run(608);
    await nextTick();
    expect(lines().join("\n")).toBe(fileText);
    expect(settled[settled.length - 1]).toBe(true);
  });

  it("unfolds arguments that came all at once in under 600 ms, rather than showing them as one block", async () => {
    const { clock, lines } = mount({ name: "write", args: { path: "a.md", content: fileText } });
    expect(lines().join("\n").length).toBeLessThan(fileText.length);
    clock.run(160);
    await nextTick();
    const mid = lines().join("\n").length;
    expect(mid).toBeGreaterThan(0);
    expect(mid).toBeLessThan(fileText.length);
    clock.run(448);
    await nextTick();
    expect(lines().join("\n")).toBe(fileText);
  });

  it("shows everything at once when less motion is asked for, or the step was already done", async () => {
    vi.stubGlobal("matchMedia", (query: string) => ({ matches: query.includes("reduce"), media: query }));
    const calm = mount({ name: "write", args: { path: "a.md", content: fileText } });
    expect(calm.lines().join("\n")).toBe(fileText);
    vi.unstubAllGlobals();
    const old = mount({ name: "write", args: { path: "a.md", content: fileText }, live: false });
    expect(old.lines().join("\n")).toBe(fileText);
  });

  it("types an edit's new text after its old lines, and says the server's +N −M through the start", async () => {
    const incoming = reactive({ call_id: "c", name: "edit", head: "", tail: '{"path":"a.go","edits":[{"oldText":"old one\\nold two","newText":"new', bytes: 0, preview_added: 1, preview_removed: 2 });
    incoming.bytes = incoming.tail.length;
    const { props, clock, lines, stats } = mount({ name: "edit", incoming });
    clock.run(400);
    await nextTick();
    expect(lines()).toEqual(["old one", "old two", "new"]);
    expect(stats[stats.length - 1]).toEqual({ added: 1, removed: 2 });
    Object.assign(props, { incoming: undefined, args: { path: "a.go", edits: [{ oldText: "old one\nold two", newText: "new text" }] } });
    await nextTick();
    clock.run(608);
    await nextTick();
    expect(lines()).toEqual(["old one", "old two", "new text"]);
    expect(stats[stats.length - 1]).toEqual({ added: 1, removed: 2 });
  });

  it("keeps a finished write in folded work's view while its lines are still typing", async () => {
    const done = { callId: "w1", name: "write", args: { path: "a.md", content: fileText }, running: false, orphaned: false, result: { call_id: "w1", text: "ok" } };
    const item = { kind: "call", id: "call:w1", turn: {} as TurnItem, call: done } as Parameters<typeof activityItemNeedsAttention>[0];
    expect(activityItemNeedsAttention(item, false)).toBe(false);
    const { clock } = mount({ name: "write", args: done.args, callId: "w1" });
    expect(typingFileCalls.has("w1")).toBe(true);
    expect(activityItemNeedsAttention(item, false)).toBe(true);
    clock.run(608);
    await nextTick();
    expect(typingFileCalls.has("w1")).toBe(false);
    expect(activityItemNeedsAttention(item, false)).toBe(false);
  });

  it("counts a write as typing while its arguments arrive, while it runs, and until its lines catch up", () => {
    const turn = {} as TurnItem;
    expect(activityFileTyping({ kind: "call", id: "call:a", turn, incoming: { call_id: "a", name: "write", bytes: 3 } } as Parameters<typeof activityFileTyping>[0])).toBe(true);
    expect(activityFileTyping({ kind: "call", id: "call:a", turn, incoming: { call_id: "a", name: "bash", bytes: 3 } } as Parameters<typeof activityFileTyping>[0])).toBe(false);
    const running = { callId: "b", name: "edit", args: {}, running: true, orphaned: false };
    expect(activityFileTyping({ kind: "call", id: "call:b", turn, call: running } as Parameters<typeof activityFileTyping>[0])).toBe(true);
    const gated = { ...running, gate: { gate_id: "g", call_id: "b", tool: "edit", deadline: 1 } };
    expect(activityFileTyping({ kind: "call", id: "call:b", turn, call: gated } as Parameters<typeof activityFileTyping>[0])).toBe(false);
    const done = { callId: "c", name: "write", args: {}, running: false, orphaned: false, result: { call_id: "c", text: "ok" } };
    expect(activityFileTyping({ kind: "call", id: "call:c", turn, call: done } as Parameters<typeof activityFileTyping>[0])).toBe(false);
    typingFileCalls.add("c");
    expect(activityFileTyping({ kind: "call", id: "call:c", turn, call: done } as Parameters<typeof activityFileTyping>[0])).toBe(true);
    typingFileCalls.delete("c");
  });

  it("types another call's arguments from the start when its host is kept (the same id in another conversation)", async () => {
    const { props, clock, lines } = mount({ name: "write", args: { path: "a.md", content: fileText } });
    clock.run(700);
    await nextTick();
    expect(lines().join("\n")).toBe(fileText);
    const text = raw("fresh one\nfresh two");
    Object.assign(props, { args: undefined, incoming: { call_id: "c", name: "write", head: text, tail: text, bytes: text.length, lines: 1 } });
    await nextTick();
    expect(lines().join("\n").length).toBeLessThan(5);
    clock.run(600);
    await nextTick();
    expect(lines()).toEqual(["fresh one", "fresh two"]);
  });
});

// The 11-28 conversation: a write replacing a 397-line app.py to change three
// places scrolled every line past as new, for half a minute, three times over.
describe("a write that replaces a file", () => {
  function mountRewrite(initial: Record<string, unknown>) {
    const clock = frames();
    const props = reactive({ scheduler: clock.scheduler, live: true, ...initial }) as Record<string, unknown>;
    const stats: { added: number; removed: number }[] = [];
    const settled: boolean[] = [];
    let seen: { rows: { kind: string; text: string }[]; rewrite?: unknown; showRemoved?: boolean } = { rows: [] };
    const app = renderer.createApp({ render: () => h(ClientBody, { ...props, onStats: (value: { added: number; removed: number }) => stats.push(value), onSettled: (value: boolean) => settled.push(value) }) });
    app.provide(Vue.ssrContextKey, { modules: new Set() });
    app.component("LiveFileDiff", defineComponent({
      props: ["path", "added", "removed", "showRemoved", "rows", "earlier", "rewrite"],
      setup: p => () => { seen = { rows: p.rows, rewrite: p.rewrite, showRemoved: p.showRemoved }; return h("div", { class: "diff" }); },
    }));
    const root = node("root");
    apps.push(app);
    app.mount(root);
    return { props, clock, stats, settled, seen: () => seen };
  }
  const old = Array.from({ length: 100 }, (_, i) => `line ${i + 1}`);
  const typed = [...old.slice(0, 49), "    def log_message(self, fmt, *a):", ...old.slice(50, 70)].join("\n") + "\n";
  const change = "  48 line 48\n  49 line 49\n- 50 line 50\n+ 50     def log_message(self, fmt, *a):\n  51 line 51\n  52 line 52";

  it("shows the change made so far and how far along the file, not the lines typed out", async () => {
    const text = JSON.stringify({ path: "ioc-site/app.py", content: typed }).slice(0, -2);
    const incoming = reactive({ call_id: "w", name: "write", head: text.slice(0, 4096), tail: text, bytes: text.length, lines: 70, preview_added: 1, preview_removed: 1, write_preview: { base: 100, reached: 69, diff: change } });
    const { clock, stats, seen } = mountRewrite({ name: "write", incoming });
    clock.run(2500);
    await nextTick();
    expect(seen().rows.map(row => row.kind)).toEqual(["ctx", "ctx", "del", "add", "ctx", "ctx"]);
    expect(seen().rows.some(row => row.text.includes("line 70"))).toBe(false);
    // The page's own count of lines is ahead of the server's.
    expect(seen().rewrite).toEqual({ reached: 70, base: 100, over: false });
    expect(seen().showRemoved).toBe(true);
    expect(stats[stats.length - 1]).toEqual({ added: 1, removed: 1 });
  });

  it("draws no rows while nothing differs yet, and counts nothing — not every line as added", async () => {
    const text = JSON.stringify({ path: "ioc-site/app.py", content: old.slice(0, 30).join("\n") + "\n" }).slice(0, -2);
    const incoming = reactive({ call_id: "w", name: "write", head: text, tail: text, bytes: text.length, lines: 30, preview_added: 0, preview_removed: 0, write_preview: { base: 100, reached: 30 } });
    const { clock, stats, seen } = mountRewrite({ name: "write", incoming });
    clock.run(2500);
    await nextTick();
    expect(seen().rows).toEqual([]);
    expect(seen().rewrite).toEqual({ reached: 30, base: 100, over: false });
    expect(stats[stats.length - 1]).toEqual({ added: 0, removed: 0 });
  });

  it("keeps the change through the call's start, then ends on the call's own diff", async () => {
    const text = JSON.stringify({ path: "ioc-site/app.py", content: typed }).slice(0, -2);
    const incoming = { call_id: "w", name: "write", head: text.slice(0, 4096), tail: text, bytes: text.length, lines: 70, preview_added: 1, preview_removed: 1, write_preview: { base: 100, reached: 70, diff: change } };
    const { props, stats, settled, seen } = mountRewrite({ name: "write", incoming });
    await nextTick();
    Object.assign(props, { incoming: undefined, args: { path: "ioc-site/app.py", content: typed } });
    await nextTick();
    // Started, not answered: the same rows, no longer "arriving".
    expect(seen().rows.map(row => row.kind)).toEqual(["ctx", "ctx", "del", "add", "ctx", "ctx"]);
    expect(seen().rewrite).toBeUndefined();
    expect(settled[settled.length - 1]).toBe(true);
    Object.assign(props, { result: { created: false, diff: "- 50 line 50\n+ 50     def log_message(self, fmt, *a):\n- 101 tail", added: 1, removed: 2 } });
    await nextTick();
    expect(seen().rows.map(row => row.kind)).toEqual(["del", "add", "del"]);
    expect(stats[stats.length - 1]).toEqual({ added: 1, removed: 2 });
  });

  it("says when the new text is too far from the file to compare as it comes", async () => {
    const incoming = reactive({ call_id: "w", name: "write", head: '{"path":"a.py","content":"', tail: "x", bytes: 30, lines: 300, write_preview: { base: 100, reached: 300, over: true } });
    const { seen } = mountRewrite({ name: "write", incoming });
    await nextTick();
    expect(seen().rewrite).toEqual({ reached: 300, base: 100, over: true });
  });

  it("is not used for a new file, which still types in", async () => {
    const text = raw(fileText);
    const incoming = reactive({ call_id: "c", name: "write", head: text.slice(0, 4096), tail: text, bytes: text.length, lines: 39 });
    const { clock, seen } = mountRewrite({ name: "write", incoming });
    clock.run(2500);
    await nextTick();
    expect(seen().rewrite).toBeUndefined();
    expect(seen().rows.length).toBe(40);
    // Each typed row is its line: the window can slide without redrawing every row.
    expect((seen().rows as { key?: unknown }[]).map(row => row.key).slice(0, 3)).toEqual([1, 2, 3]);
  });
});

describe("settling an edit", () => {
  it("uses the receipt's final additions for a new file, including blank lines", async () => {
    const incoming = { call_id: "w", name: "write", head: "", tail: "", bytes: 0, preview_added: 1, preview_removed: 0 };
    const { props, stats } = mount({ name: "write", incoming });
    Object.assign(props, { incoming: undefined, args: { path: "a", content: "a\n\nb\n" }, result: { created: true, added: 3 } });
    await nextTick();
    expect(stats[stats.length - 1]).toEqual({ added: 3, removed: 0 });
  });

  it("uses the actual multi-block file lines and totals even before typing finishes", async () => {
    const incoming = { call_id: "c", name: "edit", head: "", tail: "", bytes: 0, preview_added: 2, preview_removed: 0 };
    const { root, props, stats, settled, clock } = mount({ name: "edit", incoming });
    const diff = ["  1 import os", "  2 import sys", "+ 3 ", "+ 4 import json", "   … 10 unchanged line(s)",
      " 13 def main():", "-14 old1", "-15 old2", "-16 old3", ...Array.from({ length: 15 }, (_, i) => "+" + (i + 16) + " line" + i)].join("\n");
    const args = { path: "app.py", edits: [{ oldText: "import os\nimport sys", newText: "import os\nimport sys\n\nimport json" },
      { oldText: "def main():\nold1\nold2\nold3", newText: "def main():\n" + fileText }] };
    Object.assign(props, { incoming: undefined, args, result: { path: args.path, diff, added: 17, removed: 3 } });
    await nextTick();
    const rows = (kind: string) => flat(root).filter(n => n.props.class === "row " + kind);
    expect(rows("add")).toHaveLength(17);
    expect(rows("del")).toHaveLength(3);
    expect(rows("ctx")).toHaveLength(3);
    expect(rows("meta")).toHaveLength(1);
    expect(stats[stats.length - 1]).toEqual({ added: 17, removed: 3 });
    expect(settled[settled.length - 1]).toBe(true);
    clock.run(1500); await nextTick();
    expect(rows("add")).toHaveLength(17);
    expect(stats[stats.length - 1]).toEqual({ added: 17, removed: 3 });
  });

  it("drops stale snippet rows on no-op edits and when a result omitted a large body", async () => {
    const { props, lines, stats } = mount({ name: "edit", live: false, args: { path: "a", oldText: "old", newText: "new" } });
    expect(lines()).toEqual(["old", "new"]);
    props.result = { diff: "", added: 0, removed: 0 };
    await nextTick();
    expect(lines()).toEqual([]);
    expect(stats[stats.length - 1]).toEqual({ added: 0, removed: 0 });
    props.result = { diff: "", added: 5000, removed: 300 };
    await nextTick();
    expect(lines()).toEqual([]);
    expect(stats[stats.length - 1]).toEqual({ added: 5000, removed: 300 });
  });
});
