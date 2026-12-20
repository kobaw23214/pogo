import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { computed, createSSRApp, effectScope, h, reactive, ref, type Ref } from "vue";
import { renderToString } from "vue/server-renderer";
import { emptyLive, type Snapshot } from "@/api/types";
import { approvalUiKey, type ApprovalUiState } from "@/agent/approvalState";
import type { WorkspaceFileScope } from "@/agent/workspaceFileNavigation";
import type { Exchange } from "@/agent/exchanges";
import type { SubagentSession } from "@/agent/timeline";
import { reduceTaskSessionEvent } from "@/agent/taskSessionSnapshot";

const host = vi.hoisted(() => ({ decide: vi.fn(), freeze: vi.fn(), thaw: vi.fn(), cancel: vi.fn(), refresh: vi.fn(),
  provided: new Map<unknown, unknown>(), stream: null as null | { snapshot: Ref<Snapshot | null>; contextSnapshot: Ref<Snapshot | null>; verifiedSession: Ref<string | null>; loading: Ref<boolean>; error: Ref<string>; connection: Ref<string>; canDecide: Ref<boolean>; isolationMissing: Ref<boolean>; refresh: () => Promise<void> } }));
vi.mock("vue", async original => ({ ...await original<typeof import("vue")>(),
  provide: (key: unknown, value: unknown) => host.provided.set(key, value), onBeforeUnmount: () => {}, useSSRContext: () => ({ modules: new Set() }),
}));
vi.mock("vue-i18n", async original => ({ ...await original<typeof import("vue-i18n")>(), useI18n: () => ({ t: (key: string) => key, locale: ref("zh-CN") }) }));
vi.mock("@/api/client", () => ({ api: { decideGate: host.decide, freezeGate: host.freeze, thawGate: host.thaw, cancel: host.cancel } }));
vi.mock("@/agent/useTaskSessionStream", () => ({ useTaskSessionStream: () => host.stream }));
vi.mock("./WorkLog.vue", () => ({ default: { props: ["htmlPreviewScope"], render(this: { htmlPreviewScope?: WorkspaceFileScope | null }) {
  return this.htmlPreviewScope ? h("span", { "data-html-preview-owner": this.htmlPreviewScope.conversationId }) : null;
} } }));
vi.mock("./ApprovalBar.vue", () => ({ default: { render: () => null } }));
vi.mock("./OrderedMessageContent.vue", () => ({ default: { render: () => null } }));
vi.mock("./SubagentSheet.vue", () => ({ default: { render: () => null } }));
import TaskSessionResult from "./TaskSessionResult.vue";

const scopes: ReturnType<typeof effectScope>[] = [];
const props = () => ({ sessionId: "node-one", agentId: "agent-a", workflowId: "flow-one", workflowRunId: "run-one", visible: true });
const flush = async () => { for (let i = 0; i < 12; i++) await Promise.resolve(); };
beforeEach(() => {
  for (const operation of [host.decide, host.freeze, host.thaw, host.cancel, host.refresh]) operation.mockReset().mockResolvedValue({});
  host.provided.clear();
  host.stream = { snapshot: ref({ seq: 1, messages: [], results: {}, live: { ...emptyLive(), active: true, pending_gates: [{ gate_id: "g1", call_id: "c1", tool: "bash", deadline: 10000 }] },
    run: { active: true }, policy: { mode: "standard" }, usage: { input: 0, output: 0 }, context_tokens: 0 }), contextSnapshot: computed(() => host.stream?.snapshot.value || null), verifiedSession: ref("node-one"), loading: ref(false), error: ref(""), connection: ref("live"), canDecide: ref(false), isolationMissing: ref(false), refresh: host.refresh };
});
afterEach(() => { for (const scope of scopes.splice(0)) scope.stop(); });

describe("task session process presentation", () => {
  it("follows a child in the assistant peek only until that dispatch finishes", () => {
    const stream = host.stream!;
    stream.canDecide.value = true;
    stream.snapshot.value = { ...stream.snapshot.value!,
      messages: [{ id: "m", role: "assistant", content: [{ type: "tool_use", name: "subagent", id: "call" }] }],
      live: { ...emptyLive(), active: true, pending_tools: [{ name: "subagent", call_id: "call", started_at: 1,
        frames: [{ type: "session", session: "child.jsonl", agent_id: "retained" }] }] },
    };
    const scope = effectScope(); scopes.push(scope);
    const selected = reactive({ sessionId: "node-one", agentId: "agent-a", visible: true, conversation: true, peek: true });
    const c = scope.run(() => (TaskSessionResult as unknown as { setup: (props: unknown, context: unknown) => {
      openChild: (request: { childSession: string; agentId: string; label: string }) => void;
      childSession: Ref<SubagentSession | null>;
    } }).setup(selected, { emit() {}, expose() {} }))!;
    c.openChild({ childSession: "child", agentId: "retained", label: "work" });
    expect(c.childSession.value).toMatchObject({ running: true, agentId: "retained" });
    for (let i = 2; i <= 450; i++) {
      stream.snapshot.value = reduceTaskSessionEvent(stream.snapshot.value, { type: "tool_partial", seq: i, ts: i, call_id: "call", frame: { type: "thinking", text: String(i) } });
    }
    expect(c.childSession.value?.frames).toMatchObject([{ type: "session" }, { type: "thinking", text: "450" }]);
    stream.snapshot.value = reduceTaskSessionEvent(stream.snapshot.value, { type: "tool_end", seq: 451, ts: 451, call_id: "call", name: "subagent", text: "done" });
    expect(c.childSession.value?.running).toBe(false);
    expect(stream.snapshot.value?.run.active).toBe(true);
    stream.verifiedSession.value = null;
    expect(c.childSession.value).toBeNull();
  });

  it("publishes only the currently verified execution reading and clears it when the selected scope changes", async () => {
    host.stream!.snapshot.value = { ...host.stream!.snapshot.value!, messages: [{ id: 'u', role: 'user', run_id: 'engine-one', content: [{ type: 'text', text: 'input' }] }],
      context_tokens: 12000, run: { active: false, model: 'node-model', context_window: 100000 }, usage: { input: 300000, output: 10000 } };
    const scope = effectScope(); scopes.push(scope);
    const selected = reactive({ ...props(), activeRunId: 'engine-one' }), emit = vi.fn();
    const c = scope.run(() => (TaskSessionResult as unknown as { setup: (props: unknown, context: unknown) => { contextReading: Ref<unknown> } }).setup(selected, { emit, expose() {} }))!;
    expect(c.contextReading.value).toMatchObject({ sessionId: 'node-one', activeRunId: 'engine-one', used: 12000, window: 100000, percent: 12 });
    expect(emit).toHaveBeenLastCalledWith('context', expect.objectContaining({ used: 12000 }), expect.objectContaining({ agentId: 'agent-a', sessionId: 'node-one', activeRunId: 'engine-one', workflowRunId: 'run-one' }));
    selected.sessionId = 'node-two'; await flush();
    expect(c.contextReading.value).toBeNull(); expect(emit).toHaveBeenLastCalledWith('context', null, expect.objectContaining({ sessionId: 'node-two' }));
    host.stream!.verifiedSession.value = 'node-two'; selected.visible = false; await flush();
    expect(c.contextReading.value).toBeNull();
  });

  it("blocks all approval controls until verified live and preserves allow, freeze and thaw when connected", async () => {
    const scope = effectScope(); scopes.push(scope);
    const c = scope.run(() => (TaskSessionResult as unknown as { setup: (props: unknown, context: unknown) => { decide(value: { gateId: string; allow: boolean }): void; gateClock(id: string, frozen: boolean): void } }).setup(reactive(props()), { emit() {}, expose() {} }))!;
    const approval = host.provided.get(approvalUiKey) as ApprovalUiState;
    c.decide({ gateId: "g1", allow: true }); c.gateClock("g1", true); c.gateClock("g1", false); await flush();
    expect(approval.canDecide).toBe(false); expect(approval.activeGateIds.value.size).toBe(0);
    expect(host.decide).not.toHaveBeenCalled(); expect(host.freeze).not.toHaveBeenCalled(); expect(host.thaw).not.toHaveBeenCalled();
    host.stream!.canDecide.value = true;
    expect(approval.canDecide).toBe(true); expect(approval.activeGateIds.value.has("g1")).toBe(true);
    c.decide({ gateId: "g1", allow: true }); await flush(); expect(host.decide).toHaveBeenCalledWith("node-one", "g1", true, { args: undefined, remember: undefined });
    c.gateClock("g1", true); await flush(); expect(host.freeze).toHaveBeenCalledWith("node-one", "g1");
    c.gateClock("g1", false); await flush(); expect(host.thaw).toHaveBeenCalledWith("node-one", "g1");
    host.stream!.canDecide.value = false; c.decide({ gateId: "g1", allow: false }); await flush(); expect(host.decide).toHaveBeenCalledTimes(1);
  });

  it("keeps compact live status and reconnection visible while removing duplicate headings", async () => {
    host.stream!.connection.value = "reconnecting"; host.stream!.error.value = "disconnected";
    const compact = await renderToString(createSSRApp(TaskSessionResult, { ...props(), compact: true }));
    expect(compact).toContain("task-session-connection"); expect(compact).toContain("taskSessionResult.reconnect");
    expect(compact).toContain('data-testid="task-context-ring"');
    expect(compact).not.toContain('class="tr-header"'); expect(compact).not.toContain("taskSessionResult.readOnly");
    const full = await renderToString(createSSRApp(TaskSessionResult, props()));
    expect(full).toContain('class="tr-header"'); expect(full).toContain("taskSessionResult.readOnly");
    const external = await renderToString(createSSRApp(TaskSessionResult, { ...props(), compact: true, hideContextRing: true }));
    expect(external).not.toContain('data-testid="task-context-ring"');
  });

  it("shows a conversation inside the assistant window without its own heading, signing what the assistant delivered", async () => {
    host.stream!.snapshot.value = { ...host.stream!.snapshot.value!, messages: [
      { id: "m1", role: "user", inbox_id: "brief-w3", content: [{ type: "text", text: "重启网站\n\n（助理转来的任务 w3：请在这个会话里完成。）\n\n## 目标\n重启网站容器" }] },
      { id: "m2", role: "user", content: [{ type: "text", text: "我自己说一句" }] },
    ] } as Snapshot;
    const html = await renderToString(createSSRApp(TaskSessionResult, { sessionId: "talk-one", agentId: "agent-a", visible: true, conversation: true, peek: true, hideContextRing: true }));
    expect(html).not.toContain('class="tr-header"');
    expect(html).not.toContain("taskSessionResult.readOnly");
    expect(html).toContain('data-testid="assistant-delegated"');
    expect(html).toContain("重启网站容器");
    expect(html).not.toContain("助理转来的任务");
    expect(html).toContain("我自己说一句");
  });

  it("shows an answer rate in the conversation peek", async () => {
    host.stream!.snapshot.value = { ...host.stream!.snapshot.value!, run: { active: false }, live: emptyLive(), messages: [
      { id: "u", role: "user", content: [{ type: "text", text: "问题" }] },
      { id: "a", role: "assistant", content: [{ type: "text", text: "回复" }],
        call: { ttft_ms: 100, last_content_ms: 2100, usage: { input: 10, output: 80 } } },
    ] };
    const view = { sessionId: "node-one", agentId: "agent-a", visible: true, conversation: true, peek: true };
    expect(await renderToString(createSSRApp(TaskSessionResult, view))).toContain("40 token/s");
    expect(await renderToString(createSSRApp(TaskSessionResult, props()))).not.toContain("token/s");
  });

  it("forwards HTML preview scope only to the verified conversation in the assistant peek", async () => {
    host.stream!.snapshot.value = { ...host.stream!.snapshot.value!, messages: [{ id: "u", role: "user", content: [{ type: "text", text: "Build a page" }] }] };
    const context = {
      sessionId: "talk-one", agentId: "agent-a", visible: true, conversation: true, peek: true, hideContextRing: true,
      htmlPreviewScope: { conversationId: "talk-one", cwd: "/work/talk", workspace: "talk", root: "/work" },
    };
    const render = (overrides: Partial<typeof context> & { room?: boolean } = {}) =>
      renderToString(createSSRApp(TaskSessionResult, { ...context, ...overrides }).component("el-icon", { render: () => null }));
    expect(await render()).not.toContain("data-html-preview-owner");
    host.stream!.verifiedSession.value = "talk-one";
    expect(await render()).toContain('data-html-preview-owner="talk-one"');
    expect(await render({ htmlPreviewScope: { ...context.htmlPreviewScope, conversationId: "talk-two" } })).not.toContain("data-html-preview-owner");
    expect(await render({ room: true })).not.toContain("data-html-preview-owner");
    expect(await render({ peek: false })).not.toContain("data-html-preview-owner");
  });
});

// What the assistant window's peek sent and drew before the session had it
// (AssistantSessionPeek): it stays drawn while the view's stream reconnects,
// as the conversation it was drawn under does.
describe("a peek's own bubbles", () => {
  const bubble = { id: "inbox-1", role: "user" as const, content: [{ type: "text" as const, text: "先用占位图" }], inbox_id: "inbox-1" };
  it("stay drawn while the stream reconnects, and the view says whose conversation it shows", () => {
    const scope = effectScope(); scopes.push(scope);
    const selected = reactive({ sessionId: "node-one", agentId: "agent-a", visible: true, conversation: true, peek: true, pending: [bubble] });
    const c = scope.run(() => (TaskSessionResult as unknown as { setup: (props: unknown, context: unknown) => { exchanges: Ref<Exchange[]>; shownSession: Ref<string | null> } }).setup(selected, { emit() {}, expose() {} }))!;
    const asked = () => c.exchanges.value.map(exchange => exchange.user?.text);
    expect(asked()).toEqual(["先用占位图"]);
    expect(c.shownSession.value).toBe("node-one");
    // Back from another tab, or the connection dropped: not verified again yet.
    host.stream!.verifiedSession.value = null;
    expect(asked()).toEqual(["先用占位图"]);
    expect(c.shownSession.value).toBe("node-one");
    // Nothing on screen: no session shown.
    host.stream!.snapshot.value = null;
    expect(c.shownSession.value).toBeNull();
  });
});
