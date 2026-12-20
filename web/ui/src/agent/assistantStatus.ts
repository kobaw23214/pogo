import { computed, onScopeDispose, ref, shallowRef, watch, type Ref } from "vue";
import { platformApi, type AssistantArchiveInfo, type AssistantWorkItem } from "@/api/platform";
import type { PolicyMode } from "@/api/types";
import { noteAssistantStatus } from "@/agent/assistantAttention";

// Assistant mode state (docs/assistant-mode-p0.md), polled once per Agent and
// shared by every view of it: the entry chip and the Worker approvals shown in
// the Router conversation read the same request.
//
// The poll carries the work in flight and the recent finished items; older
// finished ones are archived on the server. A view showing an earlier stretch
// of the assistant conversation asks for the archived items of that stretch
// (wantArchive), fetched once and kept: an archived item no longer changes.

export interface AssistantStatusContext {
  agentId: string;
  enabled: boolean;
}

export interface AssistantStatusSource {
  router: Readonly<Ref<string>>;
  items: Readonly<Ref<AssistantWorkItem[]>>;
  /** The polled items followed by the archived ones fetched so far. */
  history: Readonly<Ref<AssistantWorkItem[]>>;
  /** Archived items of a stretch a view asked for are still on the way. */
  historyPending: Readonly<Ref<boolean>>;
  loading: Readonly<Ref<boolean>>;
  failed: Readonly<Ref<boolean>>;
  /** Fetch now, superseding a poll in flight. */
  refresh: () => Promise<void>;
  /** Record a Router the client just created, ahead of the next poll. */
  setRouter: (sessionId: string) => void;
  /** This view shows the assistant conversation from `since` (unix ms) on;
   * undefined when it shows none. */
  wantArchive: (since: number | undefined) => void;
  /** Fetch archived items by id (an item named somewhere not yet fetched). */
  fetchArchived: (ids: string[]) => Promise<void>;
  /** The approval mode a new conversation of the Agent starts from ("" until
   * the first status arrives). */
  approvalMode: Readonly<Ref<PolicyMode | "">>;
}

/** Poll delays: while a Worker runs or waits, while a panel is open, otherwise.
 * The assistant conversation's stream pushes every change of the work
 * (assistant_work, noteAssistantWorkChanged), so the poll only backs it up:
 * a view without that stream, a missed event, a reconnect. */
export const assistantPollMs = { busy: 8000, open: 15000, idle: 30000 } as const;
/** Pushes that arrive together are read as one. */
export const assistantPushMs = 120;

export const validAssistantId = (value: unknown): value is string => typeof value === "string" && /^[A-Za-z0-9_-]{1,160}$/.test(value);

/** After a failed archive read, how long before the next poll tries again. */
export const assistantArchiveRetryMs = 30000;
/** Pages of one archive read at most (each up to the server's limit). */
const archivePages = 10;

interface Channel {
  agentId: string;
  router: Ref<string>;
  items: Ref<AssistantWorkItem[]>;
  loading: Ref<boolean>;
  failed: Ref<boolean>;
  /** Subscriber id -> whether it wants the faster idle poll (an open panel). */
  subscribers: Map<number, () => boolean>;
  timer?: ReturnType<typeof setTimeout>;
  controller?: AbortController;
  sequence: number;
  archive: AssistantArchiveInfo;
  /** Archived items fetched or seen leaving the poll, by id. */
  archived: Ref<Map<string, AssistantWorkItem>>;
  /** Subscriber id -> from when it shows the assistant conversation. */
  wants: Map<number, number>;
  /** What the archive reads so far cover: items touched since `since`, as
   * of the archive's `through`. */
  covered?: { since: number; through: number };
  archiveFetch?: { since: number; through: number; controller: AbortController };
  archiveRetryAt: number;
  archivePending: Ref<boolean>;
  approvalMode: Ref<PolicyMode | "">;
  pushTimer?: ReturnType<typeof setTimeout>;
}

const channels = new Map<string, Channel>();
let subscriberSerial = 0;
let listening = false;

const pageVisible = () => typeof document === "undefined" || !document.hidden;
const busy = (channel: Channel) => channel.items.value.some(item => item.state === "running" || item.state === "waiting_human");

function schedule(channel: Channel) {
  clearTimeout(channel.timer);
  channel.timer = undefined;
  if (!channel.subscribers.size || !pageVisible()) return;
  const open = [...channel.subscribers.values()].some(wants => wants());
  const delay = busy(channel) ? assistantPollMs.busy : open ? assistantPollMs.open : assistantPollMs.idle;
  channel.timer = setTimeout(() => { void load(channel); }, delay);
}

function load(channel: Channel): Promise<void> {
  if (!channel.subscribers.size || !pageVisible()) return Promise.resolve();
  const ticket = ++channel.sequence;
  clearTimeout(channel.timer);
  channel.controller?.abort();
  const abort = new AbortController();
  channel.controller = abort;
  channel.loading.value = true;
  return (async () => {
    try {
      const result = await platformApi.assistant.status(channel.agentId, abort.signal);
      if (ticket !== channel.sequence) return;
      if (!result || !Array.isArray(result.work_items)) throw new Error("Invalid assistant status");
      channel.router.value = validAssistantId(result.router_session_id) ? result.router_session_id : "";
      channel.approvalMode.value = validPolicyMode(result.approval_mode) ? result.approval_mode : "";
      const next = result.work_items.filter(item => validAssistantId(item?.worker_session_id));
      keepArchived(channel, next);
      channel.items.value = next;
      channel.archive = validArchive(result.archive);
      channel.failed.value = false;
      syncArchive(channel);
      noteAssistantStatus(channel.agentId, next);
    } catch (issue) {
      if (ticket === channel.sequence && (issue as Error)?.name !== "AbortError") channel.failed.value = true;
    } finally {
      if (ticket === channel.sequence) {
        channel.loading.value = false;
        schedule(channel);
      }
    }
  })();
}

const validPolicyMode = (value: unknown): value is PolicyMode => value === "strict" || value === "standard" || value === "auto";

/** A Router or worker stream signaled a change to the Agent's work. */
export function noteAssistantWorkChanged(agentId: string) {
  const channel = channels.get(agentId);
  if (!channel || !channel.subscribers.size) return;
  clearTimeout(channel.pushTimer);
  channel.pushTimer = setTimeout(() => { channel.pushTimer = undefined; void load(channel); }, assistantPushMs);
}

function stop(channel: Channel) {
  ++channel.sequence;
  channel.controller?.abort();
  clearTimeout(channel.timer);
  clearTimeout(channel.pushTimer);
  channel.pushTimer = undefined;
  channel.timer = undefined;
  channel.loading.value = false;
}

const validArchive = (value: unknown): AssistantArchiveInfo => {
  const info = value as Partial<AssistantArchiveInfo> | undefined;
  const count = Number.isFinite(info?.count) && info!.count! > 0 ? Math.floor(info!.count!) : 0;
  const through = Number.isFinite(info?.through) && info!.through! > 0 ? info!.through! : 0;
  return { count, through };
};
const finished = (item: AssistantWorkItem) => item.state === "done" || item.state === "dropped";
// The archive preserves what happened. Only a fresh status response can
// have controls that still accept an answer or a workflow action.
const archivedItem = (item: AssistantWorkItem): AssistantWorkItem => ({
  ...item, pending_gates: 0, gates: undefined, questions: undefined, workflow_actions: undefined,
});
const touched = (item: AssistantWorkItem) => { const at = Date.parse(item.updated_at); return Number.isFinite(at) ? at : 0; };

/** A finished item that leaves the poll was archived: keep it. An archived
 * item back in the poll (a follow-up reopened it) is the poll's again. */
function keepArchived(channel: Channel, next: AssistantWorkItem[]) {
  const live = new Set(next.map(item => item.id));
  const archived = new Map(channel.archived.value);
  let changed = false;
  for (const item of channel.items.value) {
    if (!live.has(item.id) && finished(item)) { archived.set(item.id, archivedItem(item)); changed = true; }
  }
  for (const id of live) if (archived.delete(id)) changed = true;
  if (changed) channel.archived.value = archived;
}

function mergeArchived(channel: Channel, rows: AssistantWorkItem[]) {
  const live = new Set(channel.items.value.map(item => item.id));
  const archived = new Map(channel.archived.value);
  for (const item of rows) {
    if (validAssistantId(item?.worker_session_id) && /^w\d{1,6}$/.test(item.id) && !live.has(item.id)) archived.set(item.id, archivedItem(item));
  }
  channel.archived.value = archived;
}

/** Reads the archived items the subscribers' stretches need, once: again
 * only for an earlier stretch or once more items were archived. */
function syncArchive(channel: Channel) {
  const wanted = Math.min(...channel.wants.values());
  const info = channel.archive;
  const needed = Number.isFinite(wanted) && info.count > 0 && !!info.through && wanted <= info.through;
  const covered = channel.covered;
  const fresh = !covered || wanted < covered.since || info.through! > covered.through;
  const inFlight = channel.archiveFetch;
  if (inFlight && (!needed || inFlight.since > wanted || inFlight.through < info.through!)) {
    inFlight.controller.abort();
    channel.archiveFetch = undefined;
  }
  channel.archivePending.value = needed && fresh;
  if (!needed || !fresh || channel.archiveFetch || Date.now() < channel.archiveRetryAt) return;
  const job = { since: wanted, through: info.through!, controller: new AbortController() };
  channel.archiveFetch = job;
  void (async () => {
    try {
      let until: number | undefined;
      for (let page = 0; page < archivePages; page++) {
        const result = await platformApi.assistant.archive(channel.agentId, { since: job.since, until }, job.controller.signal);
        if (channel.archiveFetch !== job) return;
        const rows = Array.isArray(result?.work_items) ? result.work_items : [];
        mergeArchived(channel, rows);
        const oldest = Math.min(...rows.map(touched).filter(at => at > 0));
        if (!result?.more || !Number.isFinite(oldest)) break;
        until = oldest;
      }
      channel.covered = { since: job.since, through: job.through };
      channel.archiveRetryAt = 0;
    } catch (issue) {
      if (channel.archiveFetch === job && (issue as Error)?.name !== "AbortError") channel.archiveRetryAt = Date.now() + assistantArchiveRetryMs;
    } finally {
      if (channel.archiveFetch === job) {
        channel.archiveFetch = undefined;
        syncArchive(channel);
      }
    }
  })();
}

function listen() {
  if (listening || typeof document === "undefined") return;
  listening = true;
  document.addEventListener("visibilitychange", () => {
    for (const channel of channels.values()) {
      stop(channel);
      if (pageVisible()) void load(channel);
    }
  });
}

/**
 * Subscribes the calling scope to its Agent's assistant status. The poll runs
 * while at least one subscriber is mounted and stops with the last one.
 */
export function useAssistantStatus(context: () => AssistantStatusContext, open: () => boolean = () => false): AssistantStatusSource {
  const id = ++subscriberSerial;
  const channel = shallowRef<Channel | null>(null);
  let since: number | undefined;
  function leave() {
    const current = channel.value;
    if (!current) return;
    current.subscribers.delete(id);
    current.wants.delete(id);
    channel.value = null;
    if (current.subscribers.size) { syncArchive(current); return; }
    stop(current);
    current.archiveFetch?.controller.abort();
    current.archiveFetch = undefined;
    channels.delete(current.agentId);
  }
  watch(() => {
    const { agentId, enabled } = context();
    return enabled && validAssistantId(agentId) ? agentId : "";
  }, agentId => {
    leave();
    if (!agentId) return;
    let current = channels.get(agentId);
    const fresh = !current;
    if (!current) {
      current = {
        agentId, router: ref(""), items: ref([]), loading: ref(false), failed: ref(false), subscribers: new Map(), sequence: 0,
        archive: { count: 0 }, archived: shallowRef(new Map()), wants: new Map(), archiveRetryAt: 0, archivePending: ref(false),
        approvalMode: ref(""),
      };
      channels.set(agentId, current);
    }
    current.subscribers.set(id, open);
    if (since !== undefined) current.wants.set(id, since);
    channel.value = current;
    listen();
    if (fresh) void load(current);
    else if (since !== undefined) syncArchive(current);
  }, { immediate: true });
  onScopeDispose(leave);
  const items = computed(() => channel.value?.items.value ?? []);
  return {
    router: computed(() => channel.value?.router.value ?? ""),
    items,
    history: computed(() => {
      const archived = channel.value?.archived.value;
      if (!archived?.size) return items.value;
      const live = new Set(items.value.map(item => item.id));
      return [...items.value, ...[...archived.values()].filter(item => !live.has(item.id))];
    }),
    historyPending: computed(() => channel.value?.archivePending.value ?? false),
    approvalMode: computed(() => channel.value?.approvalMode.value ?? ""),
    loading: computed(() => channel.value?.loading.value ?? false),
    failed: computed(() => channel.value?.failed.value ?? false),
    refresh: () => channel.value ? load(channel.value) : Promise.resolve(),
    setRouter: sessionId => {
      if (channel.value && validAssistantId(sessionId)) channel.value.router.value = sessionId;
    },
    wantArchive: (from) => {
      since = Number.isFinite(from) && from! > 0 ? from : undefined;
      const current = channel.value;
      if (!current) return;
      if (since === undefined) current.wants.delete(id);
      else current.wants.set(id, since);
      syncArchive(current);
    },
    fetchArchived: async (ids) => {
      const current = channel.value;
      const wanted = [...new Set(ids)].filter(value => /^w\d{1,6}$/.test(value)).slice(0, 100);
      if (!current || !wanted.length || !current.archive.count) return;
      try {
        const result = await platformApi.assistant.archive(current.agentId, { ids: wanted });
        if (channel.value === current && Array.isArray(result?.work_items)) mergeArchived(current, result.work_items);
      } catch { /* the item stays unknown */ }
    },
  };
}
