import { computed, onScopeDispose, ref, watch, type Ref } from "vue";
import { api } from "@/api/client";
import type { AssistantWorkItem } from "@/api/platform";
import type { PendingGate, PendingUserInput, RuleSpec } from "@/api/types";
import { gt } from "@/i18n";
import type { ApprovalUiState } from "./approvalState";
import type { AssistantStatusSource } from "./assistantStatus";
import { submitQuestionAnswer, type QuestionAnswer } from "./sessionQuestion";

// Worker approvals and questions mirrored into the Router conversation, so the
// user answers them in the one window assistant mode promises. Every answer
// goes to the Worker conversation that asked, through the same session
// controls its own view uses.

export interface WaitingWork {
  item: AssistantWorkItem;
  gates: PendingGate[];
  questions: PendingUserInput[];
}

export interface GateDecision { gateId: string; allow: boolean; args?: unknown; remember?: "tool" | "command" | "rule"; rule?: RuleSpec; reason?: string }
export type { QuestionAnswer } from "./sessionQuestion";

const gateKey = (gateId: string) => `g:${gateId}`;
const questionKey = (requestId: string, revision: number) => `q:${requestId}:${revision}`;

export interface AssistantApprovalsContext {
  currentSession: string | null;
  /** Whether the open conversation is running a model turn. */
  currentBusy?: boolean;
  /** The session whose verified, live preview can handle its own decisions. */
  peekSession?: string | null;
}

export function useAssistantApprovals(status: AssistantStatusSource, context: () => AssistantApprovalsContext) {
  // Answered entries stay hidden until a status without them arrives: a poll
  // that left before the answer must not bring the card back.
  const answered = ref<ReadonlySet<string>>(new Set());
  const gatePending = ref<Record<string, boolean>>({}), gateErrors = ref<Record<string, string>>({});
  const questionPending = ref<Record<string, boolean>>({}), questionErrors = ref<Record<string, string>>({});
  const selectedId = ref("");
  let disposed = false;
  onScopeDispose(() => { disposed = true; });

  const inRouter = computed(() => !!status.router.value && context().currentSession === status.router.value);
  // A Router turn that just ended may have started work: look now instead of
  // at the next idle poll, so a new Worker's first card shows within seconds.
  watch(() => !!context().currentBusy, (busy, was) => {
    if (was && !busy && inRouter.value) void status.refresh();
  });
  const waiting = computed<WaitingWork[]>(() => {
    if (!inRouter.value) return [];
    const out: WaitingWork[] = [];
    const peeked = context().peekSession || "";
    for (const item of status.items.value) {
      if (item.worker_session_id === peeked) continue;
      const gates = (item.gates ?? []).filter(gate => !answered.value.has(gateKey(gate.gate_id)));
      const questions = (item.questions ?? []).filter(question => !answered.value.has(questionKey(question.request_id, question.revision)));
      if (gates.length || questions.length) out.push({ item, gates, questions });
    }
    return out;
  });
  watch(() => status.items.value, items => {
    if (!answered.value.size) return;
    const live = new Set<string>();
    for (const item of items) {
      for (const gate of item.gates ?? []) live.add(gateKey(gate.gate_id));
      for (const question of item.questions ?? []) live.add(questionKey(question.request_id, question.revision));
    }
    const kept = new Set([...answered.value].filter(key => live.has(key)));
    if (kept.size !== answered.value.size) answered.value = kept;
  });
  watch(() => waiting.value.map(entry => entry.item.id), ids => {
    if (!ids.includes(selectedId.value)) selectedId.value = ids[0] ?? "";
  }, { immediate: true });
  const index = computed(() => Math.max(0, waiting.value.findIndex(entry => entry.item.id === selectedId.value)));
  const selected = computed<WaitingWork | null>(() => waiting.value[index.value] ?? null);
  function move(by: number) {
    const list = waiting.value;
    if (list.length) selectedId.value = list[(index.value + by + list.length) % list.length]!.item.id;
  }

  // GateCard reads its live state from this context instead of the Router's own.
  const ui: ApprovalUiState = {
    pending: gatePending,
    errors: gateErrors,
    activeGateIds: computed(() => new Set(selected.value?.gates.map(gate => gate.gate_id) ?? [])),
    serverOffset: computed(() => null),
    canDecide: true,
    sessionId: computed(() => selected.value?.item.worker_session_id ?? null),
  };

  async function settle(
    key: string, done: string, pending: Ref<Record<string, boolean>>, errors: Ref<Record<string, string>>,
    send: () => Promise<unknown>, failure: (message: string) => string,
  ) {
    pending.value = { ...pending.value, [key]: true };
    errors.value = { ...errors.value, [key]: "" };
    try {
      await send();
      if (done) answered.value = new Set([...answered.value, done]);
    } catch (issue) {
      if (!disposed) errors.value = { ...errors.value, [key]: failure((issue as Error)?.message ?? String(issue)) };
    } finally {
      if (!disposed) {
        pending.value = { ...pending.value, [key]: false };
        void status.refresh();
      }
    }
  }
  const gateOwner = (gateId: string) => waiting.value.find(entry => entry.gates.some(gate => gate.gate_id === gateId))?.item;

  function decide(event: GateDecision) {
    const owner = gateOwner(event.gateId);
    if (!owner || gatePending.value[event.gateId]) return Promise.resolve();
    return settle(event.gateId, gateKey(event.gateId), gatePending, gateErrors,
      () => api.decideGate(owner.worker_session_id, event.gateId, event.allow, { args: event.args, remember: event.remember, ...(event.rule ? { rule: event.rule } : {}), ...(event.reason ? { reason: event.reason } : {}) }),
      message => gt("gateCard.decisionFailed", { msg: message }));
  }
  function clock(gateId: string, frozen: boolean) {
    const owner = gateOwner(gateId);
    if (!owner || gatePending.value[gateId]) return Promise.resolve();
    return settle(gateId, "", gatePending, gateErrors,
      () => frozen ? api.freezeGate(owner.worker_session_id, gateId) : api.thawGate(owner.worker_session_id, gateId),
      message => message);
  }
  function answer(event: QuestionAnswer) {
    const owner = waiting.value.find(entry => entry.questions.some(question => question.request_id === event.requestId && question.revision === event.revision))?.item;
    if (!owner || questionPending.value[event.requestId]) return Promise.resolve();
    return settle(event.requestId, questionKey(event.requestId, event.revision), questionPending, questionErrors,
      () => submitQuestionAnswer(owner.worker_session_id, event),
      message => gt("userInput.failed", { msg: message }));
  }

  return { inRouter, waiting, selected, index, move, ui, gatePending, gateErrors, questionPending, questionErrors, decide, clock, answer };
}
