import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import { effectScope, nextTick } from "vue";
import type { AssistantAttentionItem, AssistantWorkItem } from "@/api/platform";
const host = vi.hoisted(() => ({ attention: vi.fn() }));
vi.mock("@/api/platform", () => ({ platformApi: { assistant: { attention: host.attention } } }));
import {
  attentionAgents, attentionCount, attentionKey, attentionPollMs, noteAssistantStatus,
  resetAssistantAttention, useAssistantAttention,
} from "./assistantAttention";

const page = vi.hoisted(() => ({ hidden: false }));
beforeAll(() => {
  // The module listens on the page; node has no DOM, so a bare event target
  // stands in for both.
  const target = new EventTarget();
  vi.stubGlobal("window", target);
  Object.defineProperty(target, "hidden", { get: () => page.hidden });
  vi.stubGlobal("document", target);
});

const at = (agent: string, work: string, reason: AssistantAttentionItem["reason"], extra: Partial<AssistantAttentionItem> = {}): AssistantAttentionItem =>
  ({ agent_id: agent, agent_name: `名字 ${agent}`, work_id: work, title: `事项 ${work}`, worker_session_id: `s-${work}`, reason, ...extra });
async function flush() { for (let i = 0; i < 12; i++) await Promise.resolve(); await nextTick(); }
const scopes: ReturnType<typeof effectScope>[] = [];
function subscribe() {
  const scope = effectScope(); scopes.push(scope);
  return scope.run(() => useAssistantAttention())!;
}
beforeEach(() => {
  vi.useFakeTimers();
  page.hidden = false;
  resetAssistantAttention();
  host.attention.mockReset().mockResolvedValue({ items: [] });
});
afterEach(() => { for (const scope of scopes.splice(0)) scope.stop(); vi.useRealTimers(); });

describe("what waits on the user", () => {
  it("keys a request by what it waits on and counts it as the window does", () => {
    const gate = at("a1", "w1", "approval", { gate_ids: ["g2", "g1"], question_ids: ["q1"] });
    expect(attentionKey(gate)).toBe("w1:g1,g2,q1");
    expect(attentionKey({ ...gate, gate_ids: ["g3"], question_ids: [] })).toBe("w1:g3");
    const workflow = { kind: "confirm_step" as const, workflow_id: "wf", run_id: "run", step_id: "step", turn_id: "turn", name: "Report" };
    expect(attentionCount(gate)).toBe(3);
    expect(attentionCount(at("a1", "w3", "question"))).toBe(0);
    expect(attentionCount(at("a1", "w2", "blocked", { gate_ids: ["g9"] }))).toBe(0);
    const agents = attentionAgents([gate, at("a2", "w5", "blocked"), at("a1", "w2", "needs_user"), at("a2", "w3", "workflow", { workflow_actions: [workflow] })]);
    expect(agents.map(agent => [agent.id, agent.count, agent.items.length])).toEqual([["a1", 3, 1], ["a2", 1, 1]]);
  });

  it("polls one summary for every subscriber, faster while the page is visible", async () => {
    host.attention.mockResolvedValue({ items: [at("a1", "w1", "approval", { gate_ids: ["g1"] }), { agent_id: "../x", work_id: "w2", reason: "approval" }, at("a1", "nope", "blocked")] });
    const first = subscribe(), second = subscribe();
    await flush();
    expect(host.attention).toHaveBeenCalledTimes(1);
    expect(first.items.value.map(item => item.work_id)).toEqual(["w1"]);
    expect(second.total.value).toBe(1);
    await vi.advanceTimersByTimeAsync(attentionPollMs.visible); await flush();
    expect(host.attention).toHaveBeenCalledTimes(2);
    page.hidden = true;
    await vi.advanceTimersByTimeAsync(attentionPollMs.visible); await flush();
    expect(host.attention).toHaveBeenCalledTimes(3); // the poll already scheduled
    await vi.advanceTimersByTimeAsync(attentionPollMs.visible * 2); await flush();
    expect(host.attention).toHaveBeenCalledTimes(3);
    await vi.advanceTimersByTimeAsync(attentionPollMs.hidden); await flush();
    expect(host.attention).toHaveBeenCalledTimes(4);
    page.hidden = false;
    document.dispatchEvent(new Event("visibilitychange")); await flush();
    expect(host.attention).toHaveBeenCalledTimes(5);
    for (const scope of scopes.splice(0)) scope.stop();
    await vi.advanceTimersByTimeAsync(attentionPollMs.hidden * 3); await flush();
    expect(host.attention).toHaveBeenCalledTimes(5);
  });

  it("stops while signed out and starts again on sign-in", async () => {
    host.attention.mockRejectedValueOnce(Object.assign(new Error("unauthorized"), { status: 401 }));
    subscribe();
    await flush();
    await vi.advanceTimersByTimeAsync(attentionPollMs.visible * 3); await flush();
    expect(host.attention).toHaveBeenCalledTimes(1);
    window.dispatchEvent(new CustomEvent("pogo:auth-changed", { detail: { authenticated: true } })); await flush();
    expect(host.attention).toHaveBeenCalledTimes(2);
    await vi.advanceTimersByTimeAsync(attentionPollMs.visible); await flush();
    expect(host.attention).toHaveBeenCalledTimes(3);
  });

  it("omits an interrupted step that has no outstanding request", async () => {
    host.attention.mockResolvedValue({ items: [at("a1", "w1", "unconfirmed")] });
    const summary = subscribe();
    await flush();
    expect(summary.items.value).toEqual([]);
    expect(summary.total.value).toBe(0);
    // The window's own status says the same thing: no extra summary for it.
    noteAssistantStatus("a1", [{ id: "w1", title: "t", state: "idle", end_reason: "unconfirmed", worker_session_id: "s-w1", pending_gates: 0, created_at: "", updated_at: "" }]);
    await vi.advanceTimersByTimeAsync(1000); await flush();
    expect(host.attention).toHaveBeenCalledTimes(1);
  });

  it("refreshes soon when an assistant window sees its waiting work change", async () => {
    host.attention.mockResolvedValue({ items: [at("a1", "w1", "approval", { gate_ids: ["g1"] })] });
    subscribe();
    await flush();
    const work = (state: AssistantWorkItem["state"]): AssistantWorkItem => ({ id: "w1", title: "t", state, worker_session_id: "s-w1", pending_gates: state === "waiting_human" ? 1 : 0, gates: state === "waiting_human" ? [{ gate_id: "g1", call_id: "c", tool: "bash", deadline: 1 }] : [], created_at: "", updated_at: "" });
    noteAssistantStatus("a1", [work("waiting_human")]);
    await vi.advanceTimersByTimeAsync(1000); await flush();
    expect(host.attention).toHaveBeenCalledTimes(1); // the same: nothing to do
    noteAssistantStatus("a1", [work("running")]); // the user answered it
    await vi.advanceTimersByTimeAsync(400); await flush();
    expect(host.attention).toHaveBeenCalledTimes(2);
  });
});
