import { readFileSync } from "node:fs";
import { compile } from "@vue/compiler-dom";
import { parse } from "@vue/compiler-sfc";
import * as Vue from "vue";
import { transpileModule, ScriptTarget } from "typescript";
import { createRenderer, defineComponent, h, nextTick, onMounted, reactive, ref, type App, type Component } from "vue";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Exchange } from "@/agent/exchanges";
import type { TimelineCall, TurnItem } from "@/agent/timeline";
import { emptyLive } from "@/api/types";
import { cardDisclosureKey, createCardDisclosureState } from "@/agent/cardDisclosure";
import { worklogExpandAll, worklogRevealId, worklogRevealRow, executionDetailMode } from "@/agent/worklogPrefs";
import { i18n, setLocale } from "@/i18n";
import { vFold } from "@/agent/foldMotion";
import { TIP_ATTRIBUTE, vTip } from "./base/tip";
import WorkLog from "./WorkLog.vue";
import ActivityList from "./ActivityList.vue";
import ActivityRuns from "./ActivityRuns.vue";
import ActivityWaiting from "./ActivityWaiting.vue";

// Use the actual client templates so finishing a run exercises a mounted host,
// rather than comparing two independent SSR snapshots.
function clientComponent(component: Component, file: string): Component {
  const template = parse(readFileSync(new URL(file, import.meta.url), "utf8")).descriptor.template!.content;
  const render = new Function("Vue", transpileModule(compile(template, { mode: "function", expressionPlugins: ["typescript"] }).code, { compilerOptions: { target: ScriptTarget.ES2022 } }).outputText)(Vue);
  render._rc = true;
  const original = component as unknown as { setup(props: unknown, context: unknown): Record<string, unknown> };
  return { ...component, ssrRender: undefined, setup: (props: unknown, context: unknown) => ({ ...original.setup(props, context) }), render } as Component;
}
const ClientWorkLog = clientComponent(WorkLog, "./WorkLog.vue");
const ClientActivity = clientComponent(ActivityList, "./ActivityList.vue");
const ClientRuns = clientComponent(ActivityRuns, "./ActivityRuns.vue");
const ClientWaiting = clientComponent(ActivityWaiting, "./ActivityWaiting.vue");
interface HostNode {
  tag: string; text: string; props: Record<string, unknown>; style: Record<string, string>;
  children: HostNode[]; parent: HostNode | null; contains(other: unknown): boolean; focus(): void;
  /** What a directive writes with setAttribute (v-tip mirrors its text) lands in props, like a patched prop does. */
  setAttribute(name: string, value: string): void; removeAttribute(name: string): void;
}
function host(tag: string, text = ""): HostNode {
  const node: HostNode = { tag, text, props: {}, style: {}, children: [], parent: null,
    contains: other => node === other || node.children.some(child => child.contains(other)), focus: vi.fn(),
    setAttribute(name, value) { node.props[name] = value; }, removeAttribute(name) { delete node.props[name]; } };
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
function find(node: HostNode, predicate: (item: HostNode) => boolean): HostNode { const item = flat(node).find(predicate); if (!item) throw new Error("Rendered node missing"); return item; }
const hasClass = (node: HostNode, name: string) => String(node.props.class ?? "").split(/\s+/).includes(name);
const shown = (node: HostNode): boolean => node.style.display !== "none" && (!node.parent || shown(node.parent));
const click = (node: HostNode) => (node.props.onClick as () => void)();
const call = (id: string, extra: Partial<TimelineCall> = {}): TimelineCall => ({ callId: id, name: "read", args: { path: `${id}.txt` }, result: { call_id: id, text: `result ${id}` }, running: false, orphaned: false, ...extra });
const sample = (finished = true, calls = [call("a"), call("b")]): Exchange => {
  const turn: TurnItem = { kind: "turn", id: "m1", index: 1, thinking: "all model thinking", text: "answer stays readable", streaming: !finished, calls };
  return { id: "u1", notices: [], finished, startedAt: 1000, endedAt: finished ? 2000 : undefined, answer: turn,
    stats: { calls: calls.length, failed: 0, files: 0, tools: { read: calls.length } }, turns: [turn] };
};
const apps: App[] = [];
beforeEach(() => { vi.useFakeTimers(); setLocale("zh-CN"); worklogExpandAll.value = false; executionDetailMode.value = "summary"; worklogRevealId.value = ""; worklogRevealRow.value = ""; vi.stubGlobal("document", { activeElement: null }); });
afterEach(() => { apps.splice(0).forEach(app => app.unmount()); vi.clearAllTimers(); vi.useRealTimers(); vi.unstubAllGlobals(); });
function mount(exchange = sample(), extra: Record<string, unknown> = {}, state = createCardDisclosureState(() => "session-a")) {
  const props = reactive({ exchange, runActive: !exchange.finished, active: !exchange.finished, live: emptyLive(), ...extra });
  const mounts = new Map<string, number>();
  const app = renderer.createApp({ render: () => h(ClientWorkLog, props) }).use(i18n);
  app.provide(Vue.ssrContextKey, { modules: new Set() }); app.provide(cardDisclosureKey, state);
  // The compiled templates resolve v-fold and v-tip by name; the SFCs bind them from setup.
  app.directive("fold", vFold);
  app.directive("tip", vTip);
  app.component("ActivityList", ClientActivity);
  app.component("ActivityRuns", ClientRuns);
  app.component("ActivityWaiting", ClientWaiting);
  app.component("ToolCall", defineComponent({ props: ["call"], setup: props => {
    onMounted(() => mounts.set(props.call.callId, (mounts.get(props.call.callId) ?? 0) + 1));
    return () => h("div", { class: "call", "data-call": props.call.callId, "data-gate": props.call.gate?.gate_id }, `payload:${props.call.callId}`);
  } }));
  app.component("ThinkingBlock", defineComponent({ props: ["id", "text", "compact"], setup: props => () => h("div", { "data-thinking": props.id, "data-compact": props.compact }, props.compact ? "recent thinking" : props.text) }));
  app.component("AnswerText", defineComponent({ props: ["source"], setup: props => () => h("div", { class: "answer" }, props.source) }));
  app.component("SourcesPanel", defineComponent({ props: ["sources"], setup: props => () => h("div", { "data-sources": props.sources.map((source: { label: string }) => source.label).join(" ") }) }));
  app.component("LiveWorkHeader", defineComponent({ props: ["step"], setup: props => () => h("div", { class: "live-work-head", "data-step": props.step }, "live work") }));
  app.component("SteeringMessage", defineComponent({ props: ["message"], setup: props => () => h("div", { "data-steering": props.message.id }, props.message.text) }));
  app.component("AnswerReviewStatus", defineComponent({ props: ["review", "actionable"], emits: ["add"], setup: (props, { emit }) => () => h("button", { class: "review-stub", "data-state": props.review.state, "data-actionable": props.actionable, onClick: () => emit("add") }) }));
  for (const name of ["Chevron", "WorkLogGlyph", "IncomingArgs"]) app.component(name, defineComponent({ setup: () => () => h("span") }));
  const root = host("root"); apps.push(app); app.mount(root);
  const work = () => find(root, node => hasClass(node, "worklog"));
  const toggle = () => click(find(root, node => node.tag === "button" && hasClass(node, "head")));
  return { root, work, props, mounts, state, toggle };
}

describe("mounted work log disclosure continuity", () => {
  it("shows one line while it runs and folds to one line when it has answered, on the same mounted host", async () => {
    const { root, work, props, mounts } = mount(sample(false));
    const originalWork = work(), originalCall = find(root, node => node.props["data-call"] === "a"), originalParent = originalCall.parent;
    // Live: the steps already taken are behind "已完成 2 步"; what is on screen is
    // the status line and the text as it arrives.
    expect(hasClass(work(), "open")).toBe(false); expect(shown(originalCall)).toBe(false);
    expect(flat(find(root, node => hasClass(node, "head"))).filter(node => hasClass(node, "part")).map(text)).toEqual(["已完成 2 步"]);
    expect(find(root, node => hasClass(node, "live-work-head")).props["data-step"]).toBe(3);
    expect(shown(find(root, node => node.text === "answer stays readable"))).toBe(true);
    props.exchange.finished = true; props.exchange.endedAt = 17500; props.exchange.stats.files = 1; props.exchange.turns[0].streaming = false; props.runActive = false; props.active = false;
    await nextTick(); await vi.advanceTimersByTimeAsync(6000);
    // Settled: nothing was remounted, the work is one line and the answer follows it.
    expect(work()).toBe(originalWork); expect(find(root, node => node.props["data-call"] === "a")).toBe(originalCall); expect(originalCall.parent).toBe(originalParent);
    expect(mounts.get("a")).toBe(1); expect(hasClass(work(), "open")).toBe(false); expect(shown(originalCall)).toBe(false);
    expect(flat(root).some(node => hasClass(node, "live-work-head"))).toBe(false);
    expect(flat(find(root, node => hasClass(node, "head"))).filter(node => hasClass(node, "part")).map(text)).toEqual(["已工作 16 秒"]);
    // The rest of what the line used to say is its hover, a fact a line.
    const tip = String(find(root, node => hasClass(node, "dur")).props[TIP_ATTRIBUTE]).split("\n");
    expect(tip.some(line => /^2 步：/.test(line))).toBe(true);
    expect(tip).toContain("改动 1 个文件");
    expect(shown(find(root, node => node.text === "answer stays readable"))).toBe(true);
  });
  it("is its one line from the moment the answer starts to arrive, and has its status line back if the words turn out to come before another step", async () => {
    vi.setSystemTime(13_400);
    const { root, props } = mount(sample(false), { live: { ...emptyLive(), text: "answer stays readable" } });
    const parts = () => flat(find(root, node => hasClass(node, "head"))).filter(node => hasClass(node, "part")).map(text);
    const statusLine = () => flat(root).some(node => hasClass(node, "live-work-head"));
    // Writing: no status line and no second dot; the line already reads as the finished one, counting on.
    expect(statusLine()).toBe(false);
    expect(parts()).toEqual(["已工作 12 秒"]);
    expect(shown(find(root, node => node.text === "answer stays readable"))).toBe(true);
    await vi.advanceTimersByTimeAsync(3000);
    expect(parts()).toEqual(["已工作 15 秒"]);
    // The words were a remark: a step follows them.
    props.live = { ...emptyLive(), text: "answer stays readable", pending_tools: [{ call_id: "c", name: "read", args: { path: "c.txt" } }] } as never;
    await nextTick();
    expect(statusLine()).toBe(true);
    expect(parts()).toEqual(["已完成 2 步"]);
    // And when the run is over the line is the same one, with the run's own time.
    props.live = emptyLive(); props.exchange.finished = true; props.exchange.endedAt = 21_000; props.exchange.turns[0].streaming = false; props.runActive = false; props.active = false;
    await nextTick();
    expect(statusLine()).toBe(false);
    expect(parts()).toEqual(["已工作 20 秒"]);
  });

  it("shows nothing over an answer that needed no work while it is written", async () => {
    const turn: TurnItem = { kind: "turn", id: "m1", index: 1, thinking: "", text: "你好", streaming: true, calls: [] };
    const { root } = mount({ id: "u1", notices: [], finished: false, startedAt: 1000, answer: turn, stats: { calls: 0, failed: 0, files: 0, tools: {} }, turns: [turn] }, { live: { ...emptyLive(), text: "你好" } });
    expect(flat(root).some(node => hasClass(node, "live-work-head"))).toBe(false);
    expect(flat(root).some(node => hasClass(node, "head"))).toBe(false);
    expect(shown(find(root, node => node.text === "你好"))).toBe(true);
  });

  it("leaves the work as the reader left it through completion", async () => {
    const { root, work, props, state, toggle } = mount(sample(false));
    toggle(); await nextTick(); expect(hasClass(work(), "open")).toBe(true); expect(state.choice("work:u1")).toBe(true);
    const row = find(root, node => node.props["data-call"] === "a"); expect(shown(row)).toBe(true);
    state.set("m1:thinking", true);
    props.exchange.finished = true; props.exchange.endedAt = 5000; props.exchange.turns[0].streaming = false; props.runActive = false; props.active = false;
    await nextTick(); await vi.advanceTimersByTimeAsync(6000);
    expect(hasClass(work(), "open")).toBe(true); expect(shown(row)).toBe(true); expect(state.choice("m1:thinking")).toBe(true);
  });
  it("folds history and the run that just ended alike, with no timers", async () => {
    const history = mount(); expect(hasClass(history.work(), "open")).toBe(false);
    const justFinished = mount(sample(), { animateFold: true }); await vi.advanceTimersByTimeAsync(6000);
    expect(hasClass(justFinished.work(), "open")).toBe(false); expect(justFinished.state.choice("work:u1")).toBeUndefined();
  });
  it("keeps successful tool output visible in interrupted history that never produced an answer", () => {
    const exchange = sample(true, [call("a")]); exchange.answer = undefined; exchange.turns[0].text = "";
    const { root, work, state } = mount(exchange);
    expect(hasClass(work(), "open")).toBe(true); expect(shown(find(root, node => node.props["data-call"] === "a"))).toBe(true);
    expect(state.choice("work:u1")).toBeUndefined();
  });
  it("keeps failure and incomplete counts on the summary while their completed cards are folded", () => {
    const { root, work } = mount(sample(true, [call("failed", { result: { call_id: "failed", text: "failed", is_error: true } }), call("orphan", { orphaned: true })]));
    expect(hasClass(work(), "open")).toBe(false);
    expect(text(find(root, node => hasClass(node, "head")))).toContain("1 步失败");
    expect(text(find(root, node => hasClass(node, "head")))).toContain("1 项未完成");
    for (const id of ["failed", "orphan"]) expect(shown(find(root, node => node.props["data-call"] === id))).toBe(false);
  });
  it("is never forced open by a waiting confirmation or background work: those are answered and shown elsewhere", async () => {
    const { root, work, props, state, toggle } = mount(sample(false)); expect(hasClass(work(), "open")).toBe(false);
    props.exchange.turns[0].calls[0].gate = { gate_id: "g1", call_id: "a", tool: "read", deadline: 60000 };
    await nextTick();
    // The card is above the composer and the header says it is waiting; the
    // folded log neither opens nor repeats the step.
    expect(hasClass(work(), "open")).toBe(false); expect(shown(find(root, node => node.props["data-gate"] === "g1"))).toBe(false);
    expect(find(root, node => hasClass(node, "head")).props.disabled).toBeFalsy();
    toggle(); await nextTick(); expect(hasClass(work(), "open")).toBe(true); expect(shown(find(root, node => node.props["data-gate"] === "g1"))).toBe(true);
    toggle(); await nextTick(); expect(hasClass(work(), "open")).toBe(false); expect(state.choice("work:u1")).toBe(false);
    delete props.exchange.turns[0].calls[0].gate;
    props.exchange.turns[0].calls[0].childGates = [{ gate_id: "child-gate", call_id: "child-call", tool: "read", deadline: 60000 }];
    await nextTick(); expect(hasClass(work(), "open")).toBe(false);
    delete props.exchange.turns[0].calls[0].childGates;
    props.exchange.turns[0].calls[0].bgTask = { task_id: "bg1", mode: "read", task: "continue", status: "running", started_at: 1000 };
    await nextTick(); expect(hasClass(work(), "open")).toBe(false);
    props.exchange.finished = true; props.exchange.turns[0].streaming = false; props.runActive = false; props.active = false; props.exchange.turns[0].calls[0].bgTask!.status = "done";
    await nextTick(); expect(hasClass(work(), "open")).toBe(false); expect(state.choice("work:u1")).toBe(false);
  });
  it("keeps what still needs someone on screen inside a settled, folded log", async () => {
    // The run is over but one call is still waiting on a person: it stays visible.
    const waiting = call("late", { gate: { gate_id: "g2", call_id: "late", tool: "read", deadline: 60000 }, result: undefined });
    const { root, work } = mount(sample(true, [call("a"), waiting]));
    expect(hasClass(work(), "open")).toBe(false);
    expect(shown(find(root, node => node.props["data-call"] === "late"))).toBe(true);
    expect(shown(find(root, node => node.props["data-call"] === "a"))).toBe(false);
  });
  it("reveals a containing group for a saved detail without inventing another outer choice", () => {
    const state = createCardDisclosureState(() => "session-a"); state.set("call:a:details", true);
    const { root, work } = mount(sample(), {}, state);
    expect(hasClass(work(), "open")).toBe(true); expect(shown(find(root, node => node.props["data-call"] === "a"))).toBe(true);
    expect(state.choice("work:u1")).toBeUndefined();
  });
  it("keeps group choices while rows grow and the live host becomes history", async () => {
    const { root, work, props, state, toggle } = mount(sample(false));
    toggle(); await nextTick();
    click(find(root, node => hasClass(node, "activity-group-head"))); await nextTick();
    expect(shown(find(root, node => node.props["data-call"] === "a"))).toBe(false);
    props.exchange.turns[0].calls.push(call("c")); await nextTick();
    props.exchange.finished = true; props.exchange.turns[0].streaming = false; props.runActive = false; props.active = false; await nextTick();
    expect(hasClass(work(), "open")).toBe(true); expect(shown(find(root, node => node.props["data-call"] === "a"))).toBe(false);
    expect(state.choice("row:u1:run:call:a")).toBe(false);
  });
  it("hides intermediate narration with the process while keeping the final answer and user steering readable", async () => {
    const exchange = sample(); exchange.turns[0].text = "first narration";
    exchange.turns.push({ kind: "turn", id: "m2", index: 2, thinking: "more thinking", text: "final answer", streaming: false, calls: [] }); exchange.answer = exchange.turns[1];
    exchange.steering = [{ kind: "user", id: "follow", text: "user follow-up", afterTurnId: "m1" }];
    const { root, work, toggle } = mount(exchange); expect(hasClass(work(), "open")).toBe(false);
    expect(shown(find(root, node => node.text === "first narration"))).toBe(false);
    for (const expected of ["final answer", "user follow-up"]) expect(shown(find(root, node => node.text === expected))).toBe(true);
    toggle(); await nextTick(); toggle(); await nextTick();
    expect(hasClass(work(), "open")).toBe(false); expect(shown(find(root, node => node.text === "final answer"))).toBe(true); expect(shown(find(root, node => node.text === "first narration"))).toBe(false);
  });
  it("applies the global fold to intermediate prose while keeping the final answer's sources, the only ones shown", async () => {
    worklogExpandAll.value = true;
    const exchange = sample(); exchange.turns[0].sources = [{ label: "S1" } as NonNullable<TurnItem["sources"]>[number]];
    exchange.turns.push({ kind: "turn", id: "m2", index: 2, thinking: "", text: "final answer", streaming: false, calls: [], sources: [{ label: "S1" }, { label: "S2" }] as TurnItem["sources"] }); exchange.answer = exchange.turns[1];
    const { root, work } = mount(exchange);
    // The narration between steps carries no sources chip, open or folded:
    // only the answer does (ActivityList, ActivityRuns).
    const intermediate = () => flat(root).some(node => node.props["data-sources"] === "S1");
    const finalSources = find(root, node => node.props["data-sources"] === "S1 S2");
    expect(intermediate()).toBe(false); expect(shown(finalSources)).toBe(true);
    worklogExpandAll.value = false; await nextTick();
    expect(hasClass(work(), "open")).toBe(false); expect(intermediate()).toBe(false); expect(shown(finalSources)).toBe(true);
    worklogExpandAll.value = true; await nextTick();
    expect(intermediate()).toBe(false); expect(find(root, node => node.props["data-sources"] === "S1 S2")).toBe(finalSources);
  });
  it("isolates identical exchange and call ids by the displayed session and restores choices on return", async () => {
    const sid = ref("session-a"), state = createCardDisclosureState(() => sid.value);
    const { root, work, toggle } = mount(sample(), {}, state); toggle(); await nextTick(); expect(hasClass(work(), "open")).toBe(true);
    sid.value = "session-b"; await nextTick(); expect(hasClass(work(), "open")).toBe(false);
    toggle(); await nextTick(); toggle(); await nextTick(); expect(state.choice("work:u1")).toBe(false);
    sid.value = "session-a"; await nextTick(); expect(hasClass(work(), "open")).toBe(true);
    expect(shown(find(root, node => node.props["data-call"] === "a"))).toBe(true); // opened, a turn that is over shows every step (board 02)
  });
  it("ignores another pane's scoped reveal and opens its own target after an explicit close", async () => {
    const { root, work, toggle, state } = mount(); toggle(); await nextTick(); toggle(); await nextTick();
    const bodyId = String(work().props["data-reveal-id"]);
    worklogRevealRow.value = "wl-body-other:activity:m1:a"; await nextTick(); expect(hasClass(work(), "open")).toBe(false);
    worklogRevealRow.value = `${bodyId}:activity:m1:a`; await nextTick(); expect(hasClass(work(), "open")).toBe(true); expect(shown(find(root, node => node.props["data-call"] === "a"))).toBe(true);
    expect(state.choice("row:u1:run:call:a")).toBeUndefined(); // reveal is temporary, not a saved manual choice
    toggle(); await nextTick(); expect(hasClass(work(), "open")).toBe(false);
    worklogRevealRow.value = `${bodyId}:a:explore`; await nextTick(); expect(hasClass(work(), "open")).toBe(true); expect(shown(find(root, node => node.props["data-call"] === "a"))).toBe(true);
  });
  it("shows known abnormal reasons but does not invent a cause for unknown history", () => {
    const unknown = mount(sample());
    expect(hasClass(unknown.work(), "open")).toBe(false);
    expect(flat(unknown.root).some(node => hasClass(node, "end-reason"))).toBe(false);
    const known = mount(sample(), { endReason: "transport_error" });
    expect(hasClass(known.work(), "open")).toBe(true);
    expect(text(known.root)).toContain("模型连接断开");
    const unfamiliar = mount(sample(), { endReason: "not-a-recorded-reason" });
    expect(flat(unfamiliar.root).some(node => hasClass(node, "end-reason"))).toBe(false);
    expect(hasClass(unfamiliar.work(), "open")).toBe(false);
  });
  it("keeps a pending question's card on screen without opening the work around it", () => {
    const live = { ...emptyLive(), pending_user_inputs: [{ request_id: "q", call_id: "another-call", questions: [], deadline: 0 }] };
    const other = mount(sample(), { live });
    expect(hasClass(other.work(), "open")).toBe(false);
    const pending = call("ask", { name: "request_user_input_async", result: { call_id: "ask", text: "question sent", details: { status: "pending", async: true, questions: [] } } });
    const current = mount(sample(true, [call("a"), pending]));
    expect(hasClass(current.work(), "open")).toBe(false);
    expect(shown(find(current.root, node => node.props["data-call"] === "ask"))).toBe(true);
    expect(shown(find(current.root, node => node.props["data-call"] === "a"))).toBe(false);
  });
  it("keeps the model calls in the duration's hover, with no wait or step count on the line (2026-11-20)", () => {
    const measured = sample();
    measured.turns[0].call = { ttft_ms: 4800, total_ms: 7000, usage: { input: 12000, output: 40, cache_read: 11000 } };
    const { root } = mount(measured);
    // The line says how long it worked and what it changed, nothing more.
    expect(flat(root).some(node => hasClass(node, "model-wait") || hasClass(node, "steps"))).toBe(false);
    expect(text(find(root, node => hasClass(node, "summary")))).not.toMatch(/等模型|步/);
    const dur = find(root, node => hasClass(node, "dur"));
    const lines = String(dur.props[TIP_ATTRIBUTE]).split("\n");
    expect(lines[0]).toContain("模型调用 1 次，共 7 秒；其中等待首字 4 秒");
    expect(lines[0]).toContain("92% 来自缓存");
    // As before, nothing about the model when its calls were not recorded, or
    // it never kept the reply waiting a second; the steps are still there.
    const unmeasured = String(find(mount(sample()).root, node => hasClass(node, "dur")).props[TIP_ATTRIBUTE] ?? "");
    expect(unmeasured).not.toContain("模型调用");
    expect(unmeasured).toMatch(/步：/);
    const quick = sample();
    quick.turns[0].call = { ttft_ms: 400, total_ms: 900 };
    expect(String(find(mount(quick).root, node => hasClass(node, "dur")).props[TIP_ATTRIBUTE] ?? "")).not.toContain("模型调用");
  });
  it("keeps full mode open without erasing the reader's saved outer choice", async () => {
    const { work, state, toggle } = mount(sample(false));
    toggle(); await nextTick(); toggle(); await nextTick(); expect(state.choice("work:u1")).toBe(false);
    executionDetailMode.value = "full"; await nextTick(); expect(hasClass(work(), "open")).toBe(true);
    toggle(); await nextTick(); expect(hasClass(work(), "open")).toBe(true); expect(state.choice("work:u1")).toBe(false);
    executionDetailMode.value = "summary"; await nextTick(); expect(hasClass(work(), "open")).toBe(false);
  });
  it("gives a run with no work behind it no line at all", () => {
    const greeting = sample(true, []); greeting.turns[0].thinking = "";
    const { root } = mount(greeting);
    expect(flat(root).some(node => hasClass(node, "head"))).toBe(false);
    expect(shown(find(root, node => node.text === "answer stays readable"))).toBe(true);
    // Thinking alone is work worth a line: it can be read by opening it.
    const parts = (exchange: Exchange) => flat(find(mount(exchange).root, node => hasClass(node, "head"))).filter(node => hasClass(node, "part")).map(text);
    expect(parts(sample(true, []))).toEqual(["已工作 1 秒"]);
    // Under a second there is no length to write; the line still says what it opens.
    const quick = sample(true, []); quick.endedAt = 1400;
    expect(parts(quick)).toEqual(["展开工作过程"]);
  });
  it("gives no line to an answer whose only work was a thought of under a second, which is not a row to open", async () => {
    // What a model that thinks for a moment before "你好" leaves behind: the
    // line used to read 已工作 1 秒 and open onto nothing.
    const moment = sample(true, []); moment.turns[0].thinkingMs = 400;
    expect(flat(mount(moment).root).some(node => hasClass(node, "head"))).toBe(false);
    // A second or more is a row, and so a line; so is thinking of unknown length.
    const thought = sample(true, []); thought.turns[0].thinkingMs = 1400;
    expect(flat(mount(thought).root).some(node => hasClass(node, "head"))).toBe(true);
    // With a step beside it there is work to open, whatever the thought took.
    const stepped = sample(true); stepped.turns[0].thinkingMs = 400;
    expect(flat(mount(stepped).root).some(node => hasClass(node, "head"))).toBe(true);
    // Asked to show everything, the thought is drawn, and the line with it.
    executionDetailMode.value = "full"; await nextTick();
    expect(flat(mount(moment).root).some(node => hasClass(node, "head"))).toBe(true);
  });
  it("shows the note that an answer cites nothing under the settled answer, and offers to add them only on the newest one", async () => {
    const noted = (finished: boolean) => { const exchange = sample(finished); exchange.turns[0].answerReview = { kind: "citation", state: "missing", turn: 1, started_at: 1 }; return exchange; };
    const suggested: string[] = [];
    const { root, props } = mount(noted(true), { latest: true, onSuggest: (text: string) => suggested.push(text) });
    const note = find(root, node => hasClass(node, "review-stub"));
    expect(shown(note)).toBe(true); expect(note.props["data-actionable"]).toBe(true);
    // Under the answer, not above it.
    const order = flat(root).filter(node => hasClass(node, "answer") || hasClass(node, "review-stub")).map(node => String(node.props.class));
    expect(order).toEqual(["answer", "review-stub"]);
    // The offer writes a request for the reader to send; it sends nothing itself.
    click(note); expect(suggested).toEqual(["请给上一条回答补上行内引用：只用这次已经读到的资料，在对应的句子后面标出处，正文不要改动。"]);
    // A run in progress, or a later exchange after it: the note stays, the offer goes.
    props.runActive = true; await nextTick(); expect(find(root, node => hasClass(node, "review-stub")).props["data-actionable"]).toBe(false);
    props.runActive = false; (props as { latest?: boolean }).latest = false; await nextTick(); expect(find(root, node => hasClass(node, "review-stub")).props["data-actionable"]).toBe(false);
    // While the run is still going the text may yet change: no note.
    const live = mount(noted(false), { latest: true });
    expect(shown(find(live.root, node => hasClass(node, "review-stub")))).toBe(false);
  });
});
