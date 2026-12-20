import { computed, onScopeDispose, ref, watch } from "vue";
import { api } from "@/api/client";
import type { Snapshot } from "@/api/types";
import { matchesAgentWorkflowExecution, validAgentWorkflowId } from "./agentWorkflowNavigation";
import { normalizeMessages } from "@/api/messageContent";
import { clippedWithout, createFullContentLoader } from "./fullContent";
import { FIRST_BACKOFF_MS, nextBackoff, readSessionStream, watchTabAway } from "./sessionStream";
import { projectTaskSessionSnapshot, reduceTaskSessionEvent } from "./taskSessionSnapshot";

export interface TaskSessionStreamScope {
  agentId: string; sessionId: string; visible: boolean;
  workflowId?: string; workflowRunId?: string; activeRunId?: string;
  /** An ordinary conversation of the Agent, opened from the assistant window
   * (docs/assistant-mode-p0.md): no background task, Agent workflow or
   * sentinel behind it. */
  conversation?: boolean;
}
export type TaskSessionConnection = "idle" | "validating" | "connecting" | "live" | "reconnecting" | "error";
type SessionIdentity = Pick<Awaited<ReturnType<typeof api.sessionIdentity>>, "session_id" | "background_task" | "agent_workflow" | "sentinel">;
export function matchesScope(result: SessionIdentity, selected: TaskSessionStreamScope) {
  if (selected.conversation) {
    return result.session_id === selected.sessionId && !selected.workflowId && !selected.workflowRunId &&
      !result.background_task && !result.agent_workflow && !result.sentinel;
  }
  const background = result.background_task;
  const workflow = !!selected.workflowId && !!selected.workflowRunId && matchesAgentWorkflowExecution(result.agent_workflow, selected.agentId, selected.workflowId, selected.workflowRunId);
  const schedule = !selected.workflowId && !selected.workflowRunId && background?.source === "schedule" && background.agent_id === selected.agentId && !!background.source_id && background.task_id === `schedule:${background.source_id}`;
  return result.session_id === selected.sessionId && (workflow || schedule);
}

/** How often a task or workflow view rechecks, while open, that its session is
 * still the one it was opened for. A conversation's identity never changes. */
const SCOPE_RECHECK_MS = 15_000;
const denied = (issue: unknown) => [401, 403, 404].includes((issue as { status?: number })?.status || 0);

/**
 * Read-only execution subscription. It never starts a run or publishes
 * chat/browser UI intents.
 *
 * It loads the way the session page does (sessionStream.ts): the transcript
 * arrives once, as the stream's first event, and after a break the stream
 * resumes from the last event it saw. Who the session is (an ordinary
 * conversation, a scheduled task, a workflow node) is checked on its own,
 * without the transcript, before every subscription; task and workflow views
 * recheck it while they stay open.
 */
export function useTaskSessionStream(source: () => TaskSessionStreamScope) {
  const raw = ref<Snapshot | null>(null), verifiedSession = ref<string | null>(null);
  const connection = ref<TaskSessionConnection>("idle"), error = ref(""), authEpoch = ref(0), checkingScope = ref(false);
  const projection = computed(() => projectTaskSessionSnapshot(raw.value, source().activeRunId));
  const snapshot = computed(() => projection.value.snapshot), isolationMissing = computed(() => projection.value.isolationMissing);
  // A legacy node may share the preceding nodes' prompt history. Once the
  // latest Run marker proves attribution, estimates need that actual full
  // request history, not the smaller transcript projected for presentation.
  const contextSnapshot = computed(() => projection.value.snapshot && !projection.value.snapshot.task_context_unavailable ? raw.value : null);
  const loading = computed(() => connection.value === "validating" || connection.value === "connecting");
  const canDecide = computed(() => source().visible && !checkingScope.value && connection.value === "live" && verifiedSession.value === source().sessionId && !!snapshot.value);
  const identity = () => { const value = source(); return JSON.stringify([value.agentId, value.sessionId, value.visible, value.workflowId, value.workflowRunId, value.activeRunId, !!value.conversation, authEpoch.value]); };
  let disposed = false, generation = 0, backoff = FIRST_BACKOFF_MS;
  // The session `raw` can resume from: set by a snapshot, cleared when only a
  // new snapshot may rebuild it (another session, a rewind, lost access).
  let resumable: string | null = null;
  // The tab is out of sight (watchTabAway): no connection is held, and the
  // view reconnects, from its last event, when the tab is shown again.
  let away = false, paused = false;
  let controller: AbortController | undefined, retry: ReturnType<typeof setTimeout> | undefined, scopeTimer: ReturnType<typeof setTimeout> | undefined;

  function interrupt() {
    ++generation; controller?.abort(); controller = undefined; clearTimeout(retry); clearTimeout(scopeTimer); checkingScope.value = false; verifiedSession.value = null;
  }
  function forget() { raw.value = null; resumable = null; }
  function close() { interrupt(); forget(); error.value = ""; connection.value = "idle"; paused = false; }
  const current = (mine: number, key: string) => !disposed && mine === generation && key === identity();
  function lose(mine: number, key: string, reason: "unavailable" | "scopeChanged") {
    if (!current(mine, key)) return;
    interrupt(); forget(); error.value = reason; connection.value = "error";
  }
  function fail(mine: number, key: string, terminal = false) {
    if (!current(mine, key) || !source().visible) return;
    if (terminal) { lose(mine, key, "unavailable"); return; }
    interrupt();
    error.value = "disconnected"; connection.value = "reconnecting";
    const delay = backoff; backoff = nextBackoff(backoff);
    retry = setTimeout(() => { void connect(true); }, delay);
  }
  function live(read: AbortController, mine: number, key: string, sid: string) {
    backoff = FIRST_BACKOFF_MS; error.value = ""; verifiedSession.value = sid; connection.value = "live";
    scheduleScopeCheck(read, mine, key);
  }
  function scheduleScopeCheck(read: AbortController, mine: number, key: string) {
    clearTimeout(scopeTimer);
    if (source().conversation) return;
    scopeTimer = setTimeout(async () => {
      if (!current(mine, key) || read.signal.aborted) return;
      checkingScope.value = true;
      try {
        const result = await api.sessionIdentity(source().sessionId, read.signal);
        if (!current(mine, key) || read.signal.aborted) return;
        if (!matchesScope(result, source())) { lose(mine, key, "scopeChanged"); return; }
        checkingScope.value = false; scheduleScopeCheck(read, mine, key);
      } catch (issue) {
        if (current(mine, key) && !read.signal.aborted && (issue as Error)?.name !== "AbortError") fail(mine, key, denied(issue));
      }
    }, SCOPE_RECHECK_MS);
  }
  async function subscribe(read: AbortController, mine: number, key: string, sid: string) {
    const resume = resumable === sid && raw.value ? { from: raw.value.seq, epoch: raw.value.stream_instance } : {};
    let snapshotTaken = resume.from !== undefined, rebuild = false;
    const end = await readSessionStream({
      sessionId: sid, ...resume, view: "lite", signal: read.signal,
      opened() {
        if (!current(mine, key)) { read.abort(); return; }
        // Resuming: what is on screen is this session's, and the server sends
        // what was missed (or a snapshot) next.
        if (snapshotTaken) live(read, mine, key, sid);
      },
      event(event) {
        if (!current(mine, key)) { read.abort(); return; }
        if (event.type === "rewound" || event.type === "compacted") {
          // Only a new snapshot rebuilds the transcript after either.
          resumable = null; rebuild = true; read.abort(); return;
        }
        if (event.type === "snapshot") {
          if (!event.snapshot) return;
          raw.value = reduceTaskSessionEvent(raw.value, event); resumable = sid;
          if (!snapshotTaken || connection.value !== "live") { snapshotTaken = true; live(read, mine, key, sid); }
          return;
        }
        if (snapshotTaken) raw.value = reduceTaskSessionEvent(raw.value, event);
      },
    });
    if (!current(mine, key)) return;
    if (rebuild) { void connect(true); return; }
    if (end.kind === "closed") return;
    fail(mine, key, end.kind === "refused" && [401, 403, 404].includes(end.status));
  }
  async function connect(recovering = false, quiet = false): Promise<void> {
    interrupt();
    paused = false;
    if (disposed || !source().visible) { connection.value = "idle"; return; }
    const selected = { ...source() }, key = identity(), mine = generation;
    if (!validAgentWorkflowId(selected.agentId) || !validAgentWorkflowId(selected.sessionId) ||
      selected.workflowId && !validAgentWorkflowId(selected.workflowId) || selected.workflowRunId && !validAgentWorkflowId(selected.workflowRunId) ||
      selected.activeRunId && !validAgentWorkflowId(selected.activeRunId)) {
      forget(); error.value = "scopeChanged"; connection.value = "error"; return;
    }
    if (away) { paused = true; return; }
    const read = new AbortController(); controller = read;
    if (!quiet) connection.value = recovering ? "reconnecting" : "validating";
    if (!recovering) error.value = "";
    try {
      // Who the session is, checked apart from its transcript before every
      // subscription, outages included.
      const result = await api.sessionIdentity(selected.sessionId, read.signal);
      if (!current(mine, key) || read.signal.aborted) return;
      if (!matchesScope(result, selected)) { lose(mine, key, "scopeChanged"); return; }
    } catch (issue) {
      if (!current(mine, key) || read.signal.aborted || (issue as Error)?.name === "AbortError") return;
      fail(mine, key, denied(issue)); return;
    }
    if (!recovering && !quiet) connection.value = "connecting";
    void subscribe(read, mine, key, selected.sessionId);
  }
  async function refresh() { backoff = FIRST_BACKOFF_MS; await connect(); }
  // Brings back what the lite snapshot shortened, into `raw`, for the session
  // `raw` belongs to (agent/fullContent.ts).
  const fullContent = createFullContentLoader({
    session: () => resumable,
    clipped: () => raw.value?.clipped,
    fetch: (sid, parts) => api.sessionFull(sid, parts),
    apply(sid, response) {
      const value = raw.value;
      if (resumable !== sid || !value) return;
      const whole = new Map(normalizeMessages(response.messages).map((m) => [m.id, m]));
      raw.value = {
        ...value,
        results: { ...value.results, ...response.results },
        messages: whole.size ? value.messages.map((m) => (whole.has(m.id) ? { ...m, content: whole.get(m.id)!.content } : m)) : value.messages,
        clipped: clippedWithout(value.clipped, response) ?? undefined,
      };
    },
  });
  watch(identity, () => { close(); backoff = FIRST_BACKOFF_MS; if (source().visible) void connect(); }, { immediate: true, flush: "sync" });
  const stopWatchingTab = watchTabAway({
    away() {
      away = true;
      if (connection.value !== "live" && connection.value !== "reconnecting" && connection.value !== "validating" && connection.value !== "connecting") return;
      // Let go of the connection, keeping what is on screen; approvals wait
      // until the view is back and current.
      interrupt(); paused = true;
    },
    back() {
      away = false;
      if (paused && !disposed && source().visible) void connect(true, connection.value === "live");
    },
  });
  const authenticationChanged = () => { ++authEpoch.value; };
  if (typeof window !== "undefined") window.addEventListener("pogo:auth-changed", authenticationChanged);
  onScopeDispose(() => { disposed = true; close(); stopWatchingTab(); if (typeof window !== "undefined") window.removeEventListener("pogo:auth-changed", authenticationChanged); });
  return { snapshot, contextSnapshot, verifiedSession, connection, error, loading, canDecide, isolationMissing, refresh, close, fullContent };
}
