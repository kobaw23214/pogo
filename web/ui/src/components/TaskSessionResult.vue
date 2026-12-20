<script setup lang="ts">
import { computed, onBeforeUnmount, provide, ref, watch } from "vue";
import { useI18n } from "vue-i18n";
import { ChevronLeft, Refresh } from "@/components/icons/lineIcons";
import { api } from "@/api/client";
import { buildTimeline, isTaskNotice, subagentSessions } from "@/agent/timeline";
import { buildExchanges, type Exchange } from "@/agent/exchanges";
import { modelOutputRateLabel } from "@/agent/callTiming";
import { approvalUiKey } from "@/agent/approvalState";
import { ROOM_GATE_POLICY } from "@/agent/roomGate";
import { provideCardDisclosure } from "@/agent/cardDisclosure";
import { provideToolIdentityCatalog } from "@/agent/toolIdentity";
import { provideActivityReading } from "@/agent/activityReading";
import { provideActivityExecution } from "@/agent/activityExecutionContext";
import { provideFullContent } from "@/agent/fullContent";
import { workspaceFileNavigationKey, type WorkspaceFileScope } from "@/agent/workspaceFileNavigation";
import WorkLog from "./WorkLog.vue";
import ApprovalBar from "./ApprovalBar.vue";
import OrderedMessageContent from "./OrderedMessageContent.vue";
import MessageSentTime from "./MessageSentTime.vue";
import SubagentSheet from "./SubagentSheet.vue";
import type { OpenSheetRequest } from "./dockSheets";
import { useTaskSessionStream } from "@/agent/useTaskSessionStream";
import { createTaskContextUsageReader, type TaskContextReading, type TaskContextScope } from "@/agent/taskContextUsage";
import TaskContextRing from './TaskContextRing.vue';
import StudioEntrySkeleton from './studio/StudioEntrySkeleton.vue';
import AssistantDelegatedMessage from './assistant/AssistantDelegatedMessage.vue';
import { delegatedView } from "@/agent/assistantDelegated";
import { decidesForRun, placeRoomLines, waitingLine } from "@/agent/rooms";
import type { Message, RoomLogEntry, RoomRole, RuleSpec } from "@/api/types";
import { bubblesNotYetShown } from "@/agent/conversationInbox";
import RoomLogLine from "./rooms/RoomLogLine.vue";
import MemberAvatar from "./MemberAvatar.vue";
import MentionText from "./MentionText.vue";

// conversation + peek: an ordinary session of the Agent shown inside the
// assistant window (AssistantSessionPeek), which brings its own header.
// room/me: a group conversation seen from the assistant window, drawn the way
// the session page draws one: the viewer's requests on the right, others' on
// the left with their faces, and the room's chat lines between them.
// pending: what the peek sent and drew before the session had it, shown after
// the conversation until the session's own copy is there (AssistantSessionPeek),
// also while the stream reconnects, as the conversation it is drawn under is.
const props = defineProps<{ sessionId: string; agentId: string; visible: boolean; title?: string; workflowId?: string; workflowRunId?: string; activeRunId?: string; compact?: boolean; hideContextRing?: boolean; conversation?: boolean; peek?: boolean; room?: boolean; roomRole?: RoomRole; me?: string; agentName?: string; htmlPreviewScope?: WorkspaceFileScope | null; pending?: Message[] }>();
const emit = defineEmits<{ close: []; context: [TaskContextReading | null, TaskContextScope] }>();
const { t, locale } = useI18n();
const { snapshot, contextSnapshot, verifiedSession, loading, error: streamError, connection, canDecide: live, isolationMissing, refresh, fullContent } = useTaskSessionStream(() => props);
const roomCanDecide = computed(() => !props.room || decidesForRun(props.roomRole ?? "viewer", snapshot.value?.run.driver, props.me ?? ""));
const canDecide = computed(() => live.value && roomCanDecide.value);
const waitingFor = computed(() => roomCanDecide.value ? "" : waitingLine(snapshot.value?.run.driver, t));
provide(ROOM_GATE_POLICY, computed(() => ({ waitingFor: waitingFor.value, noRemember: !!props.room })));
// This view's own shortened parts come back through its own stream state.
provideFullContent(fullContent);
const readContext = createTaskContextUsageReader();
const contextScope = (): TaskContextScope => ({ agentId: props.agentId, sessionId: props.sessionId, ...(props.activeRunId ? { activeRunId: props.activeRunId } : {}), ...(props.workflowRunId ? { workflowRunId: props.workflowRunId } : {}) });
const contextReading = computed(() => props.visible && verifiedSession.value === props.sessionId && !isolationMissing.value && (!props.workflowRunId || !!props.activeRunId) ? readContext(props.sessionId, contextSnapshot.value, props.activeRunId, connection.value !== 'live') : null);
watch([contextReading, () => JSON.stringify(contextScope())], () => emit('context', contextReading.value, contextScope()), { immediate: true, flush: 'sync' });
onBeforeUnmount(() => emit('context', null, { ...contextScope(), unmounted: true }));
const error = computed(() => streamError.value ? t(`taskSessionResult.${streamError.value}`) : "");
const actionError = ref(""), stopping = ref(false);
const child = ref<OpenSheetRequest | null>(null);
const approvalPending = ref<Record<string, boolean>>({}), approvalErrors = ref<Record<string, string>>({});
let disposed = false, epoch = 0;
const context = () => JSON.stringify([props.agentId, props.sessionId, props.visible, props.workflowId, props.workflowRunId, props.activeRunId]);
provideCardDisclosure(() => verifiedSession.value ? `task-result:${props.agentId}:${verifiedSession.value}` : undefined);
provideToolIdentityCatalog(() => verifiedSession.value || undefined);
// This retained result view has its own reader and execution scope.
provideActivityReading({ following: computed(() => false), pause: () => {} });
provideActivityExecution(ref({ callOrigins: new Map(), endReasons: new Map() }));
// Never borrow the normal conversation's file opener for a task workspace.
provide(workspaceFileNavigationKey, { scope: () => null, open: () => {} });
const verifiedHTMLPreviewScope = computed(() => {
  const scope = props.htmlPreviewScope;
  if (!props.conversation || !props.peek || !props.visible || props.room || isolationMissing.value ||
      verifiedSession.value !== props.sessionId || scope?.conversationId !== props.sessionId) return null;
  return scope;
});
const gates = computed(() => snapshot.value?.live.pending_gates ?? []);
const active = computed(() => !!snapshot.value?.run.active);
const approving = computed(() => Object.values(approvalPending.value).some(Boolean));
provide(approvalUiKey, {
  pending: approvalPending, errors: approvalErrors, get canDecide() { return canDecide.value; },
  activeGateIds: computed(() => new Set(canDecide.value ? gates.value.map(gate => gate.gate_id) : [])),
  sessionId: verifiedSession, serverOffset: computed(() => null),
});
const timeline = computed(() => {
  const value = snapshot.value;
  if (!value) return [];
  // The snapshot on screen is this session's: the stream clears it the moment
  // the session changes (useTaskSessionStream).
  const waiting = props.pending?.length ? bubblesNotYetShown(props.pending, value.messages) : [];
  return buildTimeline(waiting.length ? [...value.messages, ...waiting] : value.messages, value.results, value.live, Object.fromEntries((value.bg_tasks ?? []).map(task => [task.task_id, task])), value.answer_review);
});
const exchanges = computed(() => buildExchanges(timeline.value, active.value));
const childSession = computed(() => child.value && subagentSessions(timeline.value)[child.value.childSession]);
// The session whose conversation is on screen, also while the stream
// reconnects, when no session is verified.
const shownSession = computed(() => snapshot.value ? props.sessionId : null);
const latestTurn = computed(() => exchanges.value[exchanges.value.length - 1]?.user?.runId);
function answerRate(exchange: Exchange): string {
  return props.conversation && props.peek && exchange.finished ? modelOutputRateLabel(exchange.answer?.call, locale.value) : "";
}
// The room's own lines (chat, joins, other Agents' answers), refreshed while
// the room is on screen: chat moves without the Agent's session moving.
const roomLog = ref<RoomLogEntry[]>([]);
let roomLogTimer: ReturnType<typeof setInterval> | undefined;
async function loadRoomLog() {
  if (!props.room || !props.visible) return;
  const sid = props.sessionId;
  try {
    const entries = await api.roomLog(sid);
    if (sid === props.sessionId) roomLog.value = entries;
  } catch { /* the exchanges still show */ }
}
watch(() => [props.room, props.visible, props.sessionId] as const, ([room, visible]) => {
  clearInterval(roomLogTimer);
  roomLog.value = [];
  if (!room || !visible) return;
  void loadRoomLog();
  roomLogTimer = setInterval(loadRoomLog, 8000);
}, { immediate: true });
watch(() => exchanges.value.length, () => { void loadRoomLog(); });
onBeforeUnmount(() => clearInterval(roomLogTimer));
const roomLines = computed(() => props.room && roomLog.value.length
  ? placeRoomLines(exchanges.value.map((ex) => ex.startedAt), roomLog.value, props.agentId) : null);
// This page's Agent, so a request's @mention of it is drawn as the pill the
// composer drew (the room's other names are not known here).
const roomMentions = computed(() => props.room ? { agents: props.agentName ? [props.agentName] : [], members: [] as string[] } : null);
function fromOther(user: { author?: { name: string } | null }): boolean {
  return !!user.author && !!props.me && user.author.name !== props.me;
}
const current = (key: string, mine: number) => !disposed && props.visible && context() === key && epoch === mine;
function approvalContext(gateId: string) {
  if (!canDecide.value || !verifiedSession.value || approvalPending.value[gateId] || !gates.value.some(gate => gate.gate_id === gateId)) return null;
  return { sid: verifiedSession.value, key: context(), epoch };
}
async function gateAction(gateId: string, action: (sid: string) => Promise<unknown>) {
  const origin = approvalContext(gateId); if (!origin) return;
  approvalPending.value = { ...approvalPending.value, [gateId]: true };
  approvalErrors.value = { ...approvalErrors.value, [gateId]: "" }; actionError.value = "";
  try { await action(origin.sid); if (current(origin.key, origin.epoch)) await refresh(); }
  catch { if (current(origin.key, origin.epoch)) { actionError.value = t("taskSessionResult.actionFailed"); approvalErrors.value = { ...approvalErrors.value, [gateId]: actionError.value }; } }
  finally { if (current(origin.key, origin.epoch)) approvalPending.value = { ...approvalPending.value, [gateId]: false }; }
}
function decide(event: { gateId: string; allow: boolean; args?: unknown; remember?: "tool" | "command" | "rule"; rule?: RuleSpec; reason?: string }) {
  void gateAction(event.gateId, sid => api.decideGate(sid, event.gateId, event.allow, { args: event.args, remember: event.remember, ...(event.rule ? { rule: event.rule } : {}), ...(event.reason ? { reason: event.reason } : {}) }));
}
function gateClock(gateId: string, frozen: boolean) { void gateAction(gateId, sid => frozen ? api.freezeGate(sid, gateId) : api.thawGate(sid, gateId)); }
async function stop() {
  if (props.workflowId || props.workflowRunId) return;
  if (!canDecide.value || !verifiedSession.value || !active.value || stopping.value) return;
  const key = context(), mine = epoch, sid = verifiedSession.value;
  stopping.value = true; actionError.value = "";
  try { await api.cancel(sid); if (current(key, mine)) await refresh(); }
  catch { if (current(key, mine)) actionError.value = t("taskSessionResult.actionFailed"); }
  finally { if (current(key, mine)) stopping.value = false; }
}
function openChild(value: OpenSheetRequest) { if (live.value && verifiedSession.value && value.childSession) child.value = value; }
watch(() => [props.agentId, props.sessionId, props.visible, props.workflowId, props.workflowRunId, props.activeRunId, verifiedSession.value], () => {
  ++epoch; actionError.value = ""; stopping.value = false; child.value = null;
  approvalPending.value = {}; approvalErrors.value = {};
}, { immediate: true, flush: "sync" });
onBeforeUnmount(() => { disposed = true; ++epoch; });

// In the assistant window (peek) the conversation opens on its latest words
// and stays with them while more come, as the session page does. Opened from
// the list it used to show the first message, with the answer the person came
// for a screen or more below, and a running session's new steps arrived out
// of sight. Scrolling up lets go; coming back to the bottom takes hold again.
const body = ref<HTMLElement | null>(null);
const NEAR_BOTTOM_PX = 48;
let following = true, followFrame = 0;
let grown: MutationObserver | undefined, resized: ResizeObserver | undefined;
function toLatest() {
  if (followFrame || typeof requestAnimationFrame === "undefined") return;
  followFrame = requestAnimationFrame(() => {
    followFrame = 0;
    const el = body.value;
    if (el && following) el.scrollTop = el.scrollHeight;
  });
}
function onBodyScroll() {
  const el = body.value;
  if (el) following = el.scrollHeight - el.scrollTop - el.clientHeight <= NEAR_BOTTOM_PX;
}
function unfollow(el?: HTMLElement | null) {
  grown?.disconnect(); resized?.disconnect(); grown = resized = undefined;
  el?.removeEventListener("scroll", onBodyScroll);
  if (followFrame && typeof cancelAnimationFrame !== "undefined") cancelAnimationFrame(followFrame);
  followFrame = 0;
}
watch(body, (el, old) => {
  unfollow(old);
  if (!el || !props.peek) return;
  following = true;
  el.addEventListener("scroll", onBodyScroll, { passive: true });
  if (typeof MutationObserver !== "undefined") {
    grown = new MutationObserver(toLatest);
    grown.observe(el, { childList: true, subtree: true, characterData: true });
  }
  // The box itself changes height when the input under it grows.
  if (typeof ResizeObserver !== "undefined") { resized = new ResizeObserver(toLatest); resized.observe(el); }
  toLatest();
}, { flush: "post" });
onBeforeUnmount(() => unfollow(body.value));
// Back to the latest, following it again: what sending from the peek does,
// wherever the reader had scrolled, as the session page does on a send.
function followLatest() {
  following = true;
  toLatest();
}
defineExpose({ snapshot, verifiedSession, shownSession, latestTurn, connection, canDecide, isolationMissing, refresh, contextReading, active, stopping, stop, followLatest });
</script>

<template>
  <section class="task-session-result" :class="{ compact }" data-testid="task-session-result" :data-session-id="verifiedSession || undefined">
    <header v-if="!compact && !peek" class="tr-header">
      <button type="button" class="tr-back" @click="emit('close')"><el-icon><ChevronLeft /></el-icon>{{ t('taskSessionResult.back') }}</button>
      <div class="tr-title"><small v-if="snapshot">{{ t(active ? 'taskSessionResult.active' : 'taskSessionResult.done') }}</small><small v-else class="tr-status-placeholder" aria-hidden="true"><StudioEntrySkeleton v-if="loading" area="agent" /></small><h2>{{ title || t('taskSessionResult.title') }}</h2></div>
      <button v-if="active && verifiedSession && !workflowId && !workflowRunId" type="button" class="tr-stop" :disabled="stopping" @click="stop">{{ t(stopping ? 'taskSessionResult.stopping' : 'taskSessionResult.stop') }}</button>
      <TaskContextRing v-if="!hideContextRing" :reading="contextReading" />
      <button type="button" class="tr-refresh" :disabled="loading" :aria-label="t('taskSessionResult.refresh')" @click="refresh"><el-icon><Refresh /></el-icon></button>
    </header>
    <p v-if="!compact && !peek" class="tr-note">{{ t('taskSessionResult.readOnly') }}</p>
    <div class="tr-connection" :class="{ 'is-offline': connection === 'reconnecting' || connection === 'error', 'is-pending': loading && !snapshot }" role="status" data-testid="task-session-connection" :data-connection="connection"><span>{{ t(`taskSessionResult.connection.${connection}`) }}</span><button v-if="compact && (connection === 'reconnecting' || connection === 'error')" type="button" class="tr-reconnect" :disabled="loading" @click="refresh">{{ t('taskSessionResult.reconnect') }}</button><TaskContextRing v-if="compact && !hideContextRing" class="tr-context" :reading="contextReading" /></div>
    <p v-if="error || actionError" class="tr-error" role="alert">{{ error || actionError }}</p>
    <p v-if="isolationMissing" class="tr-note" data-testid="task-session-isolation-missing">{{ t('taskSessionResult.isolationMissing') }}</p>
    <div v-if="child && verifiedSession" class="tr-child">
      <button type="button" class="tr-back" @click="child = null">{{ t('taskSessionResult.closeChild') }}</button>
      <SubagentSheet :key="`${verifiedSession}:${child.childSession}`" :child-session="child.childSession" :parent-session="verifiedSession"
        :agent-id="child.agentId ?? childSession?.agentId" :live="!!childSession?.running" :frames="childSession?.frames" />
    </div>
    <div v-else ref="body" class="tr-body conv-inner" data-testid="task-session-body">
      <div v-if="loading && !snapshot" role="status" :aria-label="t('taskSessionResult.loading')" aria-busy="true"><StudioEntrySkeleton area="conversation" style="padding: 8px 0" /></div>
      <p v-else-if="snapshot && !exchanges.length" class="tr-empty">{{ t('taskSessionResult.empty') }}</p>
      <template v-if="roomLines"><RoomLogLine v-for="line in roomLines.lead" :key="line.id" :entry="line" :me="me ?? ''" :can-recall="false" /></template>
      <section v-for="(exchange, exIndex) in exchanges" :key="`${verifiedSession}:${exchange.id}`" class="tr-exchange" :class="{ 'tr-room': room }">
        <MessageSentTime v-if="conversation && !compact && exchange.user && !exchange.user.retry && !isTaskNotice(exchange.user) && !delegatedView(exchange.user)" :ts="exchange.user.ts" />
        <details v-if="compact && exchange.user" class="tr-input"><summary>{{ t('taskSessionResult.executionInput') }}</summary><div class="tr-user"><OrderedMessageContent v-if="exchange.user.orderedContent" :blocks="exchange.user.orderedContent" /><template v-else>{{ exchange.user.text }}</template></div></details>
        <AssistantDelegatedMessage v-else-if="exchange.user && delegatedView(exchange.user)" class="tr-delegated" :message="delegatedView(exchange.user)!.message" :references="delegatedView(exchange.user)!.references" :notes="delegatedView(exchange.user)!.notes" />
        <div v-else-if="exchange.user && room" class="tr-user-row" :class="{ other: fromOther(exchange.user) }" data-testid="peek-room-request">
          <span v-if="fromOther(exchange.user)" class="tr-face" aria-hidden="true"><MemberAvatar :name="exchange.user.author!.name" /></span>
          <div class="tr-user"><div v-if="exchange.user.author" class="tr-author">{{ fromOther(exchange.user) ? exchange.user.author.name : t('rooms.you') }}</div><OrderedMessageContent v-if="exchange.user.orderedContent" :blocks="exchange.user.orderedContent" :mentions="roomMentions" /><MentionText v-else :text="exchange.user.text" :agents="roomMentions!.agents" :members="roomMentions!.members" /></div>
        </div>
        <div v-else-if="exchange.user" class="tr-user"><OrderedMessageContent v-if="exchange.user.orderedContent" :blocks="exchange.user.orderedContent" /><template v-else>{{ exchange.user.text }}</template></div>
        <WorkLog :exchange="exchange" :run-active="active" :active="active && !exchange.finished" :live="active && !exchange.finished ? snapshot?.live : undefined" :skills="[]" :html-preview-scope="verifiedHTMLPreviewScope"
          @decide="decide" @freeze="gateClock($event, true)" @thaw="gateClock($event, false)" @open-sheet="openChild" />
        <p v-if="answerRate(exchange)" class="tr-answer-rate">{{ answerRate(exchange) }}</p>
        <template v-if="roomLines"><RoomLogLine v-for="line in roomLines.after[exIndex] ?? []" :key="line.id" :entry="line" :me="me ?? ''" :can-recall="false" /></template>
      </section>
    </div>
    <div v-if="gates.length || approving" class="tr-approvals">
      <p v-if="approving" role="status">{{ t('taskSessionResult.approvalBusy') }}</p>
      <ApprovalBar :gates="gates" :waiting-for="waitingFor" :no-remember="room" @decide="decide" @freeze="gateClock($event, true)" @thaw="gateClock($event, false)" />
    </div>
  </section>
</template>

<style scoped>
.tr-status-placeholder{display:flex;align-items:center;min-height:17px}
/* A room in the assistant window: requests IM-style, the viewer's on the right
   in the usual tile, others' on the left with their face in a bordered bubble. */
.tr-user-row{display:flex;align-items:flex-start;justify-content:flex-end;gap:8px}
.tr-user-row .tr-user{max-width:85%}
.tr-user-row.other{justify-content:flex-start}
.tr-user-row.other .tr-user{background:var(--el-bg-color);border:1px solid var(--el-border-color-lighter)}
.tr-face{flex:none;width:28px;height:28px;border-radius:50%;display:inline-flex;align-items:center;justify-content:center;overflow:hidden;background:var(--el-fill-color);color:var(--el-text-color-regular);font-size:0.75rem;font-weight:600}
.tr-author{font-size:var(--pg-font-note);font-weight:600;line-height:1.5;color:var(--el-text-color-secondary)}
.tr-answer-rate{margin:0 0 8px;color:var(--el-text-color-secondary);font-size:var(--pg-font-note);font-variant-numeric:tabular-nums}
.tr-exchange.tr-room+.tr-exchange.tr-room{border-top:0;margin-top:14px;padding-top:0}
.tr-delegated{margin:0 0 10px auto}
.tr-connection.is-pending{visibility:hidden}
.tr-input{margin:0 0 7px;font-size:var(--pg-font-note);color:var(--el-text-color-secondary)}.tr-input>summary{cursor:pointer;padding:3px 0}.tr-input .tr-user{margin-top:6px;font-size:var(--pg-font-note)}
.tr-context{margin-left:auto}.task-session-result.compact .tr-connection:has(.tr-context){min-height:34px}
.tr-connection{display:flex;align-items:center;gap:8px;flex:none;margin:0 0 8px;font-size:var(--pg-font-note);line-height:1.5;color:var(--el-text-color-secondary)}.tr-connection.is-offline{color:var(--pg-warning-text)}.tr-reconnect{font:inherit;color:var(--pg-accent-text);background:none;border:1px solid var(--el-border-color);border-radius:var(--pg-radius-tag);padding:2px 6px;cursor:pointer}.task-session-result.compact .tr-connection{margin:0 0 5px}.task-session-result.compact .tr-body{padding:2px 0 12px}.task-session-result.compact .tr-exchange+.tr-exchange{margin-top:12px;padding-top:12px}
.task-session-result{display:flex;flex-direction:column;flex:1;min-height:0;height:100%;min-width:0}.tr-header{display:flex;align-items:center;gap:12px;padding:20px 0 10px;flex:none;flex-wrap:wrap}.tr-title{flex:1;min-width:100px}.tr-title small{font-size:var(--pg-font-note);color:var(--el-text-color-secondary)}.tr-title h2{margin:4px 0;font-size:1.125rem;line-height:1.5;overflow-wrap:anywhere}.tr-back,.tr-stop,.tr-refresh{display:inline-flex;align-items:center;gap:5px;border:1px solid var(--el-border-color);background:var(--el-bg-color);color:var(--el-text-color-regular);border-radius:var(--pg-radius-control);padding:7px 9px;font:inherit;font-size:0.75rem;cursor:pointer}.tr-refresh{padding:7px}.tr-stop{color:var(--pg-danger-text)}button:disabled{opacity:.5;cursor:default}.tr-note,.tr-empty{font-size:0.75rem;line-height:1.7;color:var(--el-text-color-secondary)}.tr-note{margin:0 0 10px}.tr-error{margin:0 0 10px;font-size:0.75rem;line-height:1.7;color:var(--pg-danger-text)}.tr-body{flex:1;min-height:0;overflow:auto;overscroll-behavior:contain;padding:8px 0 24px}.tr-exchange+.tr-exchange{border-top:1px solid var(--el-border-color-lighter);margin-top:20px;padding-top:18px}.tr-user{font-size:0.8125rem;line-height:1.8;white-space:pre-wrap;overflow-wrap:anywhere;background:var(--el-fill-color-lighter);padding:10px 12px;border-radius:var(--pg-radius-control)}.tr-approvals{flex:none;padding:8px 0;border-top:1px solid var(--el-border-color-lighter)}.tr-approvals>p{font-size:0.75rem;color:var(--el-text-color-secondary);margin:4px 0 8px}.tr-child{flex:1;min-height:0;display:flex;flex-direction:column;gap:8px}.tr-child>.tr-back{align-self:flex-start}.tr-child>:last-child{flex:1;min-height:0}
</style>
