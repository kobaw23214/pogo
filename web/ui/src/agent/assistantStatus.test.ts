import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { effectScope, nextTick, reactive, ref } from "vue";
import type { AssistantStatus, AssistantWorkItem } from "@/api/platform";
const host = vi.hoisted(() => ({ status: vi.fn(), ensure: vi.fn(), archive: vi.fn() }));
vi.mock("@/api/platform", () => ({ platformApi: { assistant: { status: host.status, ensure: host.ensure, archive: host.archive } } }));
import { assistantArchiveRetryMs, assistantPollMs, assistantPushMs, noteAssistantWorkChanged, useAssistantStatus, type AssistantStatusContext } from "./assistantStatus";
import { useAgentStream } from "./useAgentStream";

const item = (id: string, state: AssistantWorkItem["state"] = "idle", extra: Partial<AssistantWorkItem> = {}): AssistantWorkItem =>
  ({ id, title: `title ${id}`, state, worker_session_id: `worker-${id}`, pending_gates: 0, created_at: "", updated_at: "", ...extra });
const reply = (items: AssistantWorkItem[], router = "router-1"): AssistantStatus => ({ router_session_id: router, work_items: items });
function deferred<T>() { let resolve!: (value: T) => void; const promise = new Promise<T>(r => { resolve = r; }); return { promise, resolve }; }
async function flush() { for (let i = 0; i < 12; i++) await Promise.resolve(); await nextTick(); }
const scopes: ReturnType<typeof effectScope>[] = [];
function subscribe(context: AssistantStatusContext, open: () => boolean = () => false) {
  const scope = effectScope(); scopes.push(scope);
  return { scope, state: scope.run(() => useAssistantStatus(() => context, open))! };
}
beforeEach(() => {
  vi.useFakeTimers();
  host.status.mockReset().mockResolvedValue(reply([item("w1")]));
  host.archive.mockReset().mockResolvedValue({ work_items: [], more: false });
});
afterEach(() => { for (const scope of scopes.splice(0)) scope.stop(); vi.useRealTimers(); });

describe("shared assistant status", () => {
  it("polls once per Agent for every subscriber and stops with the last one", async () => {
    const context = reactive({ agentId: "agent-shared", enabled: true });
    const first = subscribe(context), second = subscribe(context);
    await flush();
    expect(host.status).toHaveBeenCalledExactlyOnceWith("agent-shared", expect.any(AbortSignal));
    expect(first.state.items.value.map(i => i.id)).toEqual(["w1"]);
    expect(second.state.router.value).toBe("router-1");
    await vi.advanceTimersByTimeAsync(assistantPollMs.idle); await flush();
    expect(host.status).toHaveBeenCalledTimes(2);
    first.scope.stop();
    await vi.advanceTimersByTimeAsync(assistantPollMs.idle); await flush();
    expect(host.status).toHaveBeenCalledTimes(3);
    second.scope.stop();
    await vi.advanceTimersByTimeAsync(assistantPollMs.idle * 3); await flush();
    expect(host.status).toHaveBeenCalledTimes(3);
  });

  it("polls faster while a worker runs or waits and while a panel is open", async () => {
    host.status.mockResolvedValue(reply([item("w1", "waiting_human", { pending_gates: 1 })]));
    const open = ref(false);
    subscribe({ agentId: "agent-cadence", enabled: true }, () => open.value);
    await flush();
    await vi.advanceTimersByTimeAsync(assistantPollMs.busy); await flush();
    expect(host.status).toHaveBeenCalledTimes(2);
    host.status.mockResolvedValue(reply([item("w1", "done")]));
    await vi.advanceTimersByTimeAsync(assistantPollMs.busy); await flush();
    expect(host.status).toHaveBeenCalledTimes(3);
    open.value = true; // read at scheduling time: the next delay after this poll
    await vi.advanceTimersByTimeAsync(assistantPollMs.idle); await flush();
    expect(host.status).toHaveBeenCalledTimes(4);
    await vi.advanceTimersByTimeAsync(assistantPollMs.open); await flush();
    expect(host.status).toHaveBeenCalledTimes(5);
  });

  it("moves with the Agent, drops a stale reply and filters rows it cannot open", async () => {
    const late = deferred<AssistantStatus>();
    host.status.mockReturnValueOnce(late.promise).mockResolvedValueOnce(reply([item("b1"), item("bad", "idle", { worker_session_id: "../escape" })], "router-b"));
    const context = reactive({ agentId: "agent-first", enabled: true });
    const { state } = subscribe(context);
    await flush();
    context.agentId = "agent-second";
    await flush();
    expect(host.status.mock.calls.map(call => call[0])).toEqual(["agent-first", "agent-second"]);
    expect((host.status.mock.calls[0]![1] as AbortSignal).aborted).toBe(true);
    late.resolve(reply([item("a1")], "router-a"));
    await flush();
    expect(state.items.value.map(i => i.id)).toEqual(["b1"]);
    expect(state.router.value).toBe("router-b");
  });

  it("never polls for a disabled view or an invalid Agent id", async () => {
    const context = reactive({ agentId: "agent-off", enabled: false });
    const { state } = subscribe(context);
    subscribe({ agentId: "../agent", enabled: true });
    await flush(); await vi.advanceTimersByTimeAsync(assistantPollMs.idle * 2);
    expect(host.status).not.toHaveBeenCalled();
    expect(state.items.value).toEqual([]);
    await state.refresh();
    expect(host.status).not.toHaveBeenCalled();
    context.enabled = true;
    await flush();
    expect(host.status).toHaveBeenCalledOnce();
  });

  it("refresh supersedes a poll in flight, and setRouter records a valid Router only", async () => {
    const slow = deferred<AssistantStatus>();
    host.status.mockReturnValueOnce(slow.promise);
    const { state } = subscribe({ agentId: "agent-refresh", enabled: true });
    await flush();
    host.status.mockResolvedValueOnce(reply([item("w2", "running")], "router-2"));
    await state.refresh();
    expect((host.status.mock.calls[0]![1] as AbortSignal).aborted).toBe(true);
    slow.resolve(reply([item("old")]));
    await flush();
    expect(state.items.value.map(i => i.id)).toEqual(["w2"]);
    state.setRouter("router-new");
    expect(state.router.value).toBe("router-new");
    state.setRouter("not a valid id");
    expect(state.router.value).toBe("router-new");
  });

  it("keeps finished items that leave the poll and fetches the archived stretch a view shows", async () => {
    const at = (iso: string) => Date.parse(iso);
    const w1 = item("w1", "done", { updated_at: "2026-11-01T10:00:00Z",
      workflow_actions: [{ kind: "confirm_step", name: "flow", workflow_id: "flow", run_id: "trial", step_id: "review", turn_id: "turn" }] });
    host.status.mockResolvedValue(reply([item("w2", "running"), w1]));
    const view = subscribe({ agentId: "agent-archive", enabled: true });
    const cards = subscribe({ agentId: "agent-archive", enabled: true });
    await flush();
    // The server archived w1: the poll no longer carries it, the view keeps it.
    host.status.mockResolvedValue({ ...reply([item("w2", "running")]), archive: { count: 4, through: at("2026-11-01T10:00:00Z") } });
    await view.state.refresh(); await flush();
    expect(view.state.items.value.map(i => i.id)).toEqual(["w2"]);
    expect(cards.state.history.value.map(i => i.id)).toEqual(["w2", "w1"]);
    expect(cards.state.history.value.find(i => i.id === "w1")?.workflow_actions).toBeUndefined();
    expect(host.archive).not.toHaveBeenCalled(); // no view shows an earlier stretch yet

    // A stretch from Oct 30 on needs what was archived since then, read once
    // in pages; a later stretch needs nothing more.
    const page = deferred<{ work_items: AssistantWorkItem[]; more: boolean }>();
    host.archive.mockReturnValueOnce(page.promise).mockResolvedValueOnce({ work_items: [item("w0", "dropped", { updated_at: "2026-10-30T09:00:00Z" })], more: false });
    view.state.wantArchive(at("2026-10-30T00:00:00Z"));
    expect(cards.state.historyPending.value).toBe(true);
    page.resolve({ work_items: [w1, item("w3", "done", { updated_at: "2026-10-31T08:00:00Z" }), item("bad", "done", { worker_session_id: "../x" })], more: true });
    await flush();
    expect(host.archive).toHaveBeenNthCalledWith(1, "agent-archive", { since: at("2026-10-30T00:00:00Z"), until: undefined }, expect.any(AbortSignal));
    expect(host.archive).toHaveBeenNthCalledWith(2, "agent-archive", { since: at("2026-10-30T00:00:00Z"), until: at("2026-10-31T08:00:00Z") }, expect.any(AbortSignal));
    expect(cards.state.history.value.map(i => i.id).sort()).toEqual(["w0", "w1", "w2", "w3"]);
    expect(cards.state.historyPending.value).toBe(false);
    view.state.wantArchive(at("2026-10-31T00:00:00Z"));
    await view.state.refresh(); await flush();
    expect(host.archive).toHaveBeenCalledTimes(2);

    // An earlier stretch, or more archived since, reads again.
    view.state.wantArchive(at("2026-10-01T00:00:00Z")); await flush();
    expect(host.archive).toHaveBeenCalledTimes(3);
    host.status.mockResolvedValue({ ...reply([item("w2", "running")]), archive: { count: 5, through: at("2026-11-02T10:00:00Z") } });
    await view.state.refresh(); await flush();
    expect(host.archive).toHaveBeenCalledTimes(4);

    // A follow-up reopened w1: it is the poll's again.
    host.status.mockResolvedValue({ ...reply([item("w1", "running"), item("w2", "running")]), archive: { count: 4, through: at("2026-11-02T10:00:00Z") } });
    await view.state.refresh(); await flush();
    expect(cards.state.history.value.filter(i => i.id === "w1").map(i => i.state)).toEqual(["running"]);

    // An item named elsewhere is fetched by id.
    host.archive.mockResolvedValueOnce({ work_items: [item("w9", "done")], more: false });
    await cards.state.fetchArchived(["w9", "w9", "nope"]);
    expect(host.archive).toHaveBeenLastCalledWith("agent-archive", { ids: ["w9"] });
    expect(cards.state.history.value.some(i => i.id === "w9")).toBe(true);
  });

  it("waits before reading the archive again after a failure", async () => {
    host.status.mockResolvedValue({ ...reply([item("w2", "running")]), archive: { count: 1, through: 2000 } });
    const { state } = subscribe({ agentId: "agent-archive-fail", enabled: true });
    await flush();
    host.archive.mockRejectedValueOnce(new Error("offline"));
    state.wantArchive(1000); await flush();
    expect(host.archive).toHaveBeenCalledTimes(1);
    await state.refresh(); await flush();
    expect(host.archive).toHaveBeenCalledTimes(1);
    expect(state.historyPending.value).toBe(true);
    await vi.advanceTimersByTimeAsync(assistantArchiveRetryMs); await state.refresh(); await flush();
    expect(host.archive).toHaveBeenCalledTimes(2);
    expect(state.historyPending.value).toBe(false);
  });

  it("keeps the last good rows and reports a failed poll", async () => {
    const { state } = subscribe({ agentId: "agent-failure", enabled: true });
    await flush();
    host.status.mockRejectedValueOnce(new Error("offline"));
    await state.refresh();
    expect(state.failed.value).toBe(true);
    expect(state.items.value.map(i => i.id)).toEqual(["w1"]);
    await state.refresh();
    expect(state.failed.value).toBe(false);
  });
});

describe("pushed changes and the remembered approval mode", () => {
  it("clears a resolved workflow confirmation from the standalone worker's live stream", async () => {
    const agentId = "agent-worker-tab";
    const action = { kind: "confirm_step", workflow_id: "draft", run_id: "trial", turn_id: "turn", name: "Review", step_id: "review" } as const;
    host.status.mockResolvedValueOnce(reply([item("w1", "waiting_human", { workflow_actions: [action] })]));
    const { scope, state } = subscribe({ agentId, enabled: true });
    const stream = scope.run(() => useAgentStream({ attachments: false }))!;
    await flush();
    expect(state.items.value[0]?.workflow_actions).toEqual([action]);
    host.status.mockResolvedValue(reply([item("w1", "done")]));
    const push = { seq: 3, ts: 3, type: "assistant_work", assistant_agent_id: agentId } as const;
    try {
      stream.apply(push, { sessionId: "worker-w1", replay: true });
      await vi.advanceTimersByTimeAsync(assistantPushMs);
      expect(host.status).toHaveBeenCalledTimes(1);
      stream.apply(push, { sessionId: "worker-w1", replay: false });
      await vi.advanceTimersByTimeAsync(assistantPushMs); await flush();
      expect(host.status).toHaveBeenCalledTimes(2);
      expect(state.items.value[0]?.state).toBe("done");
      expect(state.items.value[0]?.workflow_actions).toBeUndefined();
    } finally { stream.disconnect(); }
  });

  it("reads the status as soon as the assistant's stream says the work changed, once for a burst", async () => {
    subscribe({ agentId: "agent-push", enabled: true });
    await flush();
    expect(host.status).toHaveBeenCalledTimes(1);
    noteAssistantWorkChanged("agent-push");
    noteAssistantWorkChanged("agent-push");
    noteAssistantWorkChanged("agent-push");
    await vi.advanceTimersByTimeAsync(assistantPushMs); await flush();
    expect(host.status).toHaveBeenCalledTimes(2);
    // Another Agent's push, or one for an Agent nobody watches, reads nothing.
    noteAssistantWorkChanged("agent-elsewhere");
    await vi.advanceTimersByTimeAsync(assistantPushMs); await flush();
    expect(host.status).toHaveBeenCalledTimes(2);
    // The poll stays as a backstop.
    await vi.advanceTimersByTimeAsync(assistantPollMs.idle); await flush();
    expect(host.status).toHaveBeenCalledTimes(3);
  });

  it("names the mode a new conversation starts from, and nothing it does not know", async () => {
    host.status.mockResolvedValueOnce({ ...reply([item("w1")]), approval_mode: "auto" });
    const { state } = subscribe({ agentId: "agent-mode", enabled: true });
    expect(state.approvalMode.value).toBe("");
    await flush();
    expect(state.approvalMode.value).toBe("auto");
    host.status.mockResolvedValueOnce({ ...reply([item("w1")]), approval_mode: "reckless" });
    noteAssistantWorkChanged("agent-mode");
    await vi.advanceTimersByTimeAsync(assistantPushMs); await flush();
    expect(state.approvalMode.value).toBe("");
  });
});
