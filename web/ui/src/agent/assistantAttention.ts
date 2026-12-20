import { computed, getCurrentScope, onScopeDispose, ref, shallowRef } from "vue";
import { platformApi, type AssistantAttentionItem, type AssistantWorkItem } from "@/api/platform";
import { workflowDecisionIds, workNeedsUser } from "@/agent/assistantMode";

// What waits on the user across their assistants (docs/assistant-mode-p0.md):
// approvals, questions and decisions in the sessions an assistant handed work
// to. Handing work off means the user is elsewhere when one comes up, so every
// management page polls one summary for the tab title and the Agent cards.

/** Poll delays: while the page is visible, and while it is hidden (browsers
 * slow hidden timers to about a minute anyway). */
export const attentionPollMs = { visible: 15000, hidden: 60000 } as const;

export interface AttentionAgent {
  id: string;
  name: string;
  /** Requests waiting, counted as the assistant window counts them. */
  count: number;
  items: AssistantAttentionItem[];
}

const items = shallowRef<AssistantAttentionItem[]>([]);
const loaded = ref(false);
let users = 0;
let timer: ReturnType<typeof setTimeout> | undefined;
let controller: AbortController | undefined;
let sequence = 0;
/** Signed out (401/403): no polling until the sign-in changes. */
let blocked = false;
let listening = false;

const validId = (value: unknown): value is string => typeof value === "string" && /^[A-Za-z0-9_-]{1,160}$/.test(value);

const ids = (value: unknown) => Array.isArray(value) ? value.filter(validId) : [];

function valid(item: AssistantAttentionItem | null | undefined): item is AssistantAttentionItem {
  return !!item && validId(item.agent_id) && validId(item.worker_session_id) && /^w\d{1,6}$/.test(item.work_id ?? "") && attentionCount(item) > 0;
}

/** A new gate on the same work item must refresh the summary too. */
export function attentionKey(item: AssistantAttentionItem): string {
  return `${item.work_id}:${[...ids(item.gate_ids), ...ids(item.question_ids), ...workflowDecisionIds(item.workflow_actions)].sort().join(",")}`;
}

export const attentionCount = (item: AssistantAttentionItem) => item.reason === "approval" || item.reason === "question" || item.reason === "workflow"
  ? ids(item.gate_ids).length + ids(item.question_ids).length + workflowDecisionIds(item.workflow_actions).length : 0;

export function attentionAgents(list: readonly AssistantAttentionItem[]): AttentionAgent[] {
  const agents = new Map<string, AttentionAgent>();
  for (const item of list) {
    const count = attentionCount(item);
    if (!count) continue;
    const agent = agents.get(item.agent_id) ?? { id: item.agent_id, name: item.agent_name || item.agent_id, count: 0, items: [] };
    agent.count += count;
    agent.items.push(item);
    agents.set(item.agent_id, agent);
  }
  return [...agents.values()];
}

const hidden = () => typeof document !== "undefined" && document.hidden;

function schedule() {
  clearTimeout(timer);
  timer = undefined;
  if (!users || blocked) return;
  timer = setTimeout(() => { void poll(); }, hidden() ? attentionPollMs.hidden : attentionPollMs.visible);
}

function poll(): Promise<void> {
  if (!users || blocked) return Promise.resolve();
  const ticket = ++sequence;
  clearTimeout(timer);
  controller?.abort();
  const abort = new AbortController();
  controller = abort;
  return (async () => {
    try {
      const result = await platformApi.assistant.attention(abort.signal);
      if (ticket !== sequence) return;
      items.value = Array.isArray(result?.items) ? result.items.filter(valid) : [];
      loaded.value = true;
    } catch (issue) {
      if (ticket !== sequence || (issue as Error)?.name === "AbortError") return;
      const status = (issue as { status?: number })?.status;
      if (status === 401 || status === 403) blocked = true;
    } finally {
      if (ticket === sequence) schedule();
    }
  })();
}

function listen() {
  if (listening || typeof window === "undefined") return;
  listening = true;
  document.addEventListener("visibilitychange", () => { if (users && !hidden()) void poll(); else schedule(); });
  window.addEventListener("pogo:auth-changed", (event: Event) => {
    blocked = false;
    if ((event as CustomEvent<{ authenticated?: boolean }>).detail?.authenticated === false) {
      items.value = [];
      loaded.value = false;
      schedule();
      return;
    }
    if (users) void poll();
  });
}

/** Fetch now. */
export const refreshAssistantAttention = () => poll();

let nudge: ReturnType<typeof setTimeout> | undefined;
/** An assistant window's own poll saw its Agent's work change: when what waits
 * on the user there differs from the summary, refresh the summary soon, so
 * the title follows a request the user just answered. */
export function noteAssistantStatus(agentId: string, work: readonly AssistantWorkItem[]) {
  if (!users || !loaded.value || blocked) return;
  const waiting = work.filter(workNeedsUser).map(item => {
    const requests = [
      ...workflowDecisionIds(item.workflow_actions),
      ...(item.gates ?? []).map(g => g.gate_id),
      ...(item.questions ?? []).filter(q => !q.async).map(q => q.request_id),
    ];
    return `${item.id}:${requests.sort().join(",")}`;
  }).sort().join("|");
  const known = items.value.filter(item => item.agent_id === agentId).map(attentionKey).sort().join("|");
  if (waiting === known) return;
  clearTimeout(nudge);
  nudge = setTimeout(() => { void poll(); }, 300);
}

/**
 * Subscribes the calling scope to the summary; the poll runs while anything
 * subscribes.
 */
export function useAssistantAttention() {
  users++;
  listen();
  if (users === 1) void poll();
  let left = false;
  const leave = () => {
    if (left) return;
    left = true;
    users = Math.max(0, users - 1);
    if (users) return;
    ++sequence;
    controller?.abort();
    clearTimeout(timer);
    clearTimeout(nudge);
    timer = undefined;
    loaded.value = false;
  };
  if (getCurrentScope()) onScopeDispose(leave);
  const agents = computed(() => attentionAgents(items.value));
  return {
    items: computed(() => items.value),
    agents,
    total: computed(() => agents.value.reduce((sum, agent) => sum + agent.count, 0)),
    loaded: computed(() => loaded.value),
    refresh: refreshAssistantAttention,
    leave,
  };
}

/** Test hook: forget everything. */
export function resetAssistantAttention() {
  ++sequence;
  controller?.abort();
  clearTimeout(timer);
  clearTimeout(nudge);
  timer = undefined;
  items.value = [];
  loaded.value = false;
  users = 0;
  blocked = false;
}
