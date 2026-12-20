import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { effectScope, nextTick, ref } from "vue";
import type { AssistantWorkItem } from "@/api/platform";
import type { PendingGate, PendingUserInput } from "@/api/types";
const host = vi.hoisted(() => ({ decideGate: vi.fn(), freezeGate: vi.fn(), thawGate: vi.fn(), answerUserInput: vi.fn(), skipUserInput: vi.fn() }));
vi.mock("@/api/client", () => ({ api: host }));
vi.mock("@/i18n", () => ({ gt: (key: string, params?: Record<string, unknown>) => params ? `${key} ${JSON.stringify(params)}` : key }));
import { useAssistantApprovals } from "./assistantApprovals";
import type { AssistantStatusSource } from "./assistantStatus";

const gate = (id: string): PendingGate => ({ gate_id: id, call_id: `call-${id}`, tool: "bash", args: { command: "echo hi" }, deadline: Date.now() + 60000 });
const question = (id: string, revision = 1): PendingUserInput => ({ request_id: id, call_id: `call-${id}`, revision, deadline: Date.now() + 60000, questions: [
  { id: "format", header: "格式", question: "用哪种格式？", multi_select: false, options: [{ label: "Markdown", description: "" }, { label: "纯文本", description: "" }] },
] });
const item = (id: string, extra: Partial<AssistantWorkItem> = {}): AssistantWorkItem =>
  ({ id, title: `title ${id}`, state: "waiting_human", worker_session_id: `worker-${id}`, pending_gates: 1, created_at: "", updated_at: "", ...extra });
function deferred<T>() { let resolve!: (value: T) => void, reject!: (reason: unknown) => void; const promise = new Promise<T>((r, j) => { resolve = r; reject = j; }); return { promise, resolve, reject }; }
async function flush() { for (let i = 0; i < 8; i++) await Promise.resolve(); await nextTick(); }
const scopes: ReturnType<typeof effectScope>[] = [];
function mount(initial: AssistantWorkItem[], session = "router-1") {
  const items = ref<AssistantWorkItem[]>(initial), busy = ref(false);
  const status: AssistantStatusSource = {
    router: ref("router-1"), items, history: items, historyPending: ref(false), loading: ref(false), failed: ref(false),
    refresh: vi.fn(async () => {}), setRouter: vi.fn(), wantArchive: vi.fn(), fetchArchived: vi.fn(async () => {}), approvalMode: ref(""),
  };
  const current = ref<string | null>(session), peek = ref<string | null>(null);
  const scope = effectScope(); scopes.push(scope);
  const approvals = scope.run(() => useAssistantApprovals(status, () => ({ currentSession: current.value, currentBusy: busy.value, peekSession: peek.value })))!;
  return { status, current, busy, approvals, items, peek };
}
beforeEach(() => { for (const fn of Object.values(host)) fn.mockReset().mockResolvedValue({ ok: true }); });
afterEach(() => { for (const scope of scopes.splice(0)) scope.stop(); });

describe("Worker approvals in the assistant conversation", () => {
  it("shows them only in the Router conversation, one waiting work item at a time", async () => {
    const { approvals, current } = mount([item("w1", { gates: [gate("g1")] }), item("w2", { questions: [question("q1")] }), item("w3", { state: "running", pending_gates: 0 })], "elsewhere");
    expect(approvals.waiting.value).toEqual([]);
    expect(approvals.selected.value).toBeNull();
    current.value = "router-1";
    await flush();
    expect(approvals.waiting.value.map(entry => entry.item.id)).toEqual(["w1", "w2"]);
    expect(approvals.selected.value?.item.id).toBe("w1");
    expect([...approvals.ui.activeGateIds.value]).toEqual(["g1"]);
    expect(approvals.ui.sessionId.value).toBe("worker-w1");
    approvals.move(1);
    expect(approvals.selected.value?.item.id).toBe("w2");
    expect(approvals.selected.value?.questions.map(q => q.request_id)).toEqual(["q1"]);
    expect([...approvals.ui.activeGateIds.value]).toEqual([]);
    approvals.move(1);
    expect(approvals.selected.value?.item.id).toBe("w1");
  });

  it("moves both kinds of decision to the verified preview, and restores them when it closes", async () => {
    const { approvals, peek } = mount([item("w1", { gates: [gate("g1")] }), item("w2", { gates: [gate("g2")], questions: [question("q2")] })]);
    expect(approvals.waiting.value.map(entry => entry.item.id)).toEqual(["w1", "w2"]);
    peek.value = "worker-w1"; await flush();
    // w1's card is in the view at the right; the next one waiting is on show here.
    expect(approvals.waiting.value.map(entry => entry.item.id)).toEqual(["w2"]);
    expect(approvals.selected.value?.item.id).toBe("w2");
    peek.value = "worker-w2"; await flush();
    expect(approvals.waiting.value.map(entry => [entry.item.id, entry.gates.length, entry.questions.length])).toEqual([["w1", 1, 0]]);
    await approvals.answer({ requestId: "q2", revision: 1 });
    expect(host.skipUserInput).not.toHaveBeenCalled();
    peek.value = null; await flush();
    expect(approvals.waiting.value.map(entry => [entry.item.id, entry.gates.length])).toEqual([["w1", 1], ["w2", 1]]);
  });

  it("looks again as soon as a Router turn ends, and only in the Router conversation", async () => {
    const { approvals, status, busy, current } = mount([]);
    expect(approvals.inRouter.value).toBe(true);
    busy.value = true; await flush();
    expect(status.refresh).not.toHaveBeenCalled();
    busy.value = false; await flush();
    expect(status.refresh).toHaveBeenCalledOnce();
    current.value = "elsewhere"; busy.value = true; await flush(); busy.value = false; await flush();
    expect(approvals.inRouter.value).toBe(false);
    expect(status.refresh).toHaveBeenCalledOnce();
  });

  it("decides on the Worker that asked and keeps the card hidden until status drops it", async () => {
    const { approvals, status, items } = mount([item("w1", { gates: [gate("g1")] }), item("w2", { gates: [gate("g2")] })]);
    const sent = deferred<{ ok: true }>();
    host.decideGate.mockReturnValueOnce(sent.promise);
    const deciding = approvals.decide({ gateId: "g2", allow: true, remember: "command" });
    expect(approvals.gatePending.value.g2).toBe(true);
    await approvals.decide({ gateId: "g2", allow: true }); // a second click while the first is in flight
    expect(host.decideGate).toHaveBeenCalledExactlyOnceWith("worker-w2", "g2", true, { args: undefined, remember: "command" });
    sent.resolve({ ok: true });
    await deciding;
    expect(approvals.gatePending.value.g2).toBe(false);
    expect(status.refresh).toHaveBeenCalledOnce();
    expect(approvals.waiting.value.map(entry => entry.item.id)).toEqual(["w1"]);
    items.value = [...items.value]; // a poll that left before the answer still lists the gate
    await flush();
    expect(approvals.waiting.value.map(entry => entry.item.id)).toEqual(["w1"]);
    items.value = [item("w1", { gates: [gate("g1")] }), item("w2", { state: "running", pending_gates: 0 })];
    await flush();
    expect(approvals.waiting.value.map(entry => entry.item.id)).toEqual(["w1"]);
  });

  it("keeps a failed decision on screen with its error and lets the user retry", async () => {
    const { approvals } = mount([item("w1", { gates: [gate("g1")] })]);
    host.decideGate.mockRejectedValueOnce(new Error("gate g1 is not pending"));
    await approvals.decide({ gateId: "g1", allow: false });
    expect(approvals.gateErrors.value.g1).toBe('gateCard.decisionFailed {"msg":"gate g1 is not pending"}');
    expect(approvals.waiting.value).toHaveLength(1);
    await approvals.decide({ gateId: "g1", allow: false });
    expect(host.decideGate).toHaveBeenCalledTimes(2);
    expect(approvals.gateErrors.value.g1).toBe("");
    expect(approvals.waiting.value).toEqual([]);
  });

  it("ignores gates that no longer wait and routes the countdown pause to the Worker", async () => {
    const { approvals } = mount([item("w1", { gates: [gate("g1")] })]);
    await approvals.decide({ gateId: "g-gone", allow: true });
    await approvals.clock("g-gone", true);
    expect(host.decideGate).not.toHaveBeenCalled();
    expect(host.freezeGate).not.toHaveBeenCalled();
    await approvals.clock("g1", true);
    await approvals.clock("g1", false);
    expect(host.freezeGate).toHaveBeenCalledExactlyOnceWith("worker-w1", "g1");
    expect(host.thawGate).toHaveBeenCalledExactlyOnceWith("worker-w1", "g1");
    expect(approvals.waiting.value).toHaveLength(1); // pausing is not an answer
  });

  it("answers or skips a question on the asking Worker at the current revision only", async () => {
    const { approvals } = mount([item("w1", { questions: [question("q1", 2)] }), item("w2", { questions: [question("q2")] })]);
    await approvals.answer({ requestId: "q1", revision: 1, answers: { format: ["Markdown"] } });
    expect(host.answerUserInput).not.toHaveBeenCalled();
    await approvals.answer({ requestId: "q1", revision: 2, answers: { format: ["Markdown"] } });
    expect(host.answerUserInput).toHaveBeenCalledExactlyOnceWith("worker-w1", "q1", 2, { format: ["Markdown"] });
    await approvals.answer({ requestId: "q2", revision: 1 });
    expect(host.skipUserInput).toHaveBeenCalledExactlyOnceWith("worker-w2", "q2", 1);
    expect(approvals.waiting.value).toEqual([]);
    host.answerUserInput.mockRejectedValueOnce(new Error("expired"));
    const retry = mount([item("w3", { questions: [question("q3")] })]).approvals;
    await retry.answer({ requestId: "q3", revision: 1, answers: { format: ["纯文本"] } });
    expect(retry.questionErrors.value.q3).toBe('userInput.failed {"msg":"expired"}');
    expect(retry.waiting.value).toHaveLength(1);
  });
});
