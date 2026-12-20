<script setup lang="ts">
import { vTip } from "@/components/base/tip";
import { diveReport, diveReportKey, diveRows } from "@/agent/diveTiming";
import { computed, provide, defineAsyncComponent, onBeforeUnmount, onMounted, ref, useId, watch } from "vue";
import { useI18n } from "vue-i18n";
import ActivityList from "./ActivityList.vue";
import TurnResults from "./TurnResults.vue";
import TurnChangeReview from "./TurnChangeReview.vue";
import { cardPreviews, cardServices } from "@/agent/webServiceSteps";
import { reportArtifacts } from "@/agent/reportArtifacts";
import { roomReadOnly } from "@/agent/roomAccess";
import LiveWorkHeader from "./LiveWorkHeader.vue";
import { activityDisclosureKeys } from "@/agent/activityProjection";
import { activityRunsDisclosureKeys } from "@/agent/activityRuns";
import { useActivityReading } from "@/agent/activityReading";
import { summarizeActivityCalls } from "@/agent/runSummary";
import { summarizeModelCalls } from "@/agent/callTiming";
import { useCardDisclosureState } from "@/agent/cardDisclosure";
import { toolCallState, presentToolCall } from "@/agent/toolPresentation";
import { formatDuration } from "@/agent/timeline";
import { thinkingIsARow } from "@/agent/textTail";
import { trackWorklog, worklogExpandAll, worklogRevealId, worklogRevealRow, executionDetailMode } from "@/agent/worklogPrefs";
import type { Exchange } from "@/agent/exchanges";
import type { Live } from "@/api/types";
import type { WorkspaceFileScope } from "@/agent/workspaceFileNavigation";
import type { OpenFileTarget, OpenSheetRequest } from "./dockSheets";
import { ChevronRight } from "@/components/icons/lineIcons";

// The cards of services under an answer (board 54): fetched with the first one.
const ServiceCards = defineAsyncComponent(() => import("./web-service-steps/ServiceCards.vue"));
const PreviewCards = defineAsyncComponent(() => import("./web-service-steps/PreviewCards.vue"));
const HTMLArtifact = defineAsyncComponent(() => import("./HTMLArtifact.vue"));

const props = defineProps<{
  exchange: Exchange;
  reviewSession?: string | null;
  reviewReadOnly?: boolean;
  htmlPreviewScope?: WorkspaceFileScope | null;
  assistantReportScope?: WorkspaceFileScope | null;
  runActive: boolean;
  live?: Live;
  active?: boolean;
  runStartedAt?: number;
  serverOffset?: number | null;
  /** Kept for existing callers; the work log folds the same way everywhere now. */
  animateFold?: boolean;
  /** The conversation's newest exchange (see ActivityRuns). */
  latest?: boolean;
  skills?: { name: string; path: string }[];
  cwd?: string;
  waitingForModel?: boolean;
  endReason?: string;
  /**
   * A request is being made again (board 17): the line at the end of the turn
   * says so — which attempt, how long — and is the one status line; this
   * log's own would say "等待模型响应" over it, with a second dot.
   */
  retrying?: boolean;
}>();
const emit = defineEmits<{
  suggest: [string];
  decide: [{ gateId: string; allow: boolean; args?: unknown; remember?: "tool" | "command" }];
  freeze: [string]; thaw: [string]; "open-sheet": [OpenSheetRequest]; "open-file": [OpenFileTarget];
}>();
const { t, te } = useI18n();
const disclosure = useCardDisclosureState();
const reading = useActivityReading();
const fullDetails = computed(() => executionDetailMode.value === "full");
const temporarilyRevealed = ref(false);
const abnormal = computed(() => !!props.endReason && te("activityRun.end." + props.endReason));
const bodyId = `wl-body-${useId()}`;
const head = ref<HTMLButtonElement | null>(null);
const body = ref<HTMLElement | null>(null);
// Folded unless the reader asked for everything open (board 02). While the
// run is live that leaves one line saying what it is doing now, with the steps
// behind it one click away; once it has answered, the work is one line above
// the answer. It used to stay fully open after the run it had been watched
// through, which put the answer a dozen rows below the fold of the work.
//
// A run with no answer to show is the exception: then the work is all there
// is, so it opens.
const defaultOpen = computed(() => worklogExpandAll.value || (props.exchange.finished && !props.exchange.answer));
const localChoice = ref<boolean>();
const workKey = () => `work:${props.exchange.id}`;
const choice = () => disclosure?.available() ? disclosure.choice(workKey()) : localChoice.value;
const calls = computed(() => props.exchange.turns.flatMap(turn => turn.calls));
// The services this turn proposed a version of or opened: a card each under the answer (board 54).
const serviceCards = computed(() => props.exchange.finished ? cardServices(calls.value) : []);
const previewCards = computed(() => props.exchange.finished ? cardPreviews(calls.value) : []);
const reports = computed(() => props.assistantReportScope && props.exchange.finished
  ? reportArtifacts(calls.value, props.exchange.answer?.text ?? "", props.assistantReportScope) : []);
// Not the stream's `live` prop: whether this exchange's run is still going.
const unfinished = computed(() => !props.exchange.finished);
const hasOpenDescendant = computed(() => disclosure?.hasOpen([...activityDisclosureKeys(props.exchange), ...activityRunsDisclosureKeys(props.exchange)]) ?? false);
const open = computed({
  // A waiting confirmation or question no longer forces the log open: both are
  // answered above the composer, and what still needs someone stays visible
  // inside a folded log (ActivityRuns).
  get: () => fullDetails.value || temporarilyRevealed.value ||
    (choice() ?? (defaultOpen.value || abnormal.value || hasOpenDescendant.value)),
  set(value: boolean) {
    if (disclosure?.available()) disclosure.set(workKey(), value);
    else localChoice.value = value;
  },
});
const dive = computed(() => diveReport(props.exchange));
provide(diveReportKey, dive);
provide(diveRows, computed(() => new Map(dive.value?.steps.map(s => [s.id, s]))));
const duration = computed(() => {
  if (dive.value) return formatDuration(dive.value.totalMs) || undefined;
  const { startedAt, endedAt } = props.exchange;
  if (answering.value) {
    const start = startedAt ?? props.runStartedAt;
    const ms = start === undefined ? -1 : clock.value + (props.serverOffset ?? 0) - start;
    return (ms >= 0 && formatDuration(ms)) || undefined;
  }
  return (startedAt !== undefined && endedAt !== undefined && endedAt >= startedAt && formatDuration(endedAt - startedAt)) || undefined;
});
// What the calls were, for the line's hover: "6 步：读取文件 (2), 写入文件 …".
const breakdown = computed(() => {
  const names = new Map<string, number>();
  for (const call of calls.value) {
    const name = presentToolCall(call).name;
    names.set(name, (names.get(name) ?? 0) + 1);
  }
  const top = [...names].sort((a, b) => b[1] - a[1]).slice(0, 3).map(([name, n]) => n > 1 ? `${name} (${n})` : name);
  return calls.value.length ? t("workLog.callsBreakdown", { n: calls.value.length, list: top.join(", ") + (names.size > 3 ? " …" : "") }) : "";
});
// Steps are the calls the Agent made. While it runs, the ones that have
// settled are behind it; the one in flight is the header's.
const doneSteps = computed(() => calls.value.filter(call => !!call.result && !call.running && !call.gate).length);
// The answer has started to arrive: the newest thing the run is doing is
// writing text, with nothing called after it and nobody being waited for.
// From here the work is its one line and the dot after the last word says
// that writing goes on (boards 02 and 14); the status line and its dot step
// aside, so there is one "still going" on screen, not two. Text that turns
// out to be a remark before another step brings the status line back.
const answering = computed(() => {
  const live = props.live;
  return unfinished.value && !!props.active && !!live && (live.text ?? "") !== "" && !live.pending_tools.length && !live.incoming?.length &&
    !live.pending_gates.length && !live.pending_user_inputs.some(request => !request.async);
});
// The line reads as the finished one from the moment the answer starts.
const settled = computed(() => !unfinished.value || answering.value);
// Until the run reports its end, "已工作" counts on the server's clock, as the status line did.
const clock = ref(Date.now());
let clockTimer: ReturnType<typeof setInterval> | undefined;
// Only a mounted log keeps time: a render on the server must not leave a timer behind.
const onPage = ref(false);
onMounted(() => { onPage.value = true; });
watch([answering, onPage], ([on, there]) => {
  clearInterval(clockTimer);
  clockTimer = undefined;
  if (!on || !there) return;
  clock.value = Date.now();
  clockTimer = setInterval(() => { clock.value = Date.now(); }, 1000);
}, { immediate: true });
onBeforeUnmount(() => clearInterval(clockTimer));
// The one line the work folds to says how long it worked — 已工作 16 秒 —
// and nothing more; while the run is still going it is 已完成 3 步 instead.
// With no duration it still names what it opens. The rest is its hover, one
// fact a line (details): the model calls, the steps and what they were, the
// files changed (user, 2026-11-20: the line had grown to
// 已工作 · 等模型 · 步数 · 改动文件).
const stepsDone = computed(() => !settled.value && doneSteps.value ? t("workLog.stepsDone", { n: doneSteps.value }, doneSteps.value) : "");
const bare = computed(() => settled.value && !duration.value);
// Whether there is any work behind the line at all: a greeting answered in one
// breath has none, and gets no line. Thinking counts when it is drawn as a
// row; a thought of under a second is not (ThinkingBlock), and a line that
// opened onto it alone opened onto nothing.
const thoughtShown = (turn: Exchange["turns"][number]) => !!turn.thinking?.trim() && (fullDetails.value || turn.streaming || thinkingIsARow(turn.thinkingMs));
const hasWork = computed(() => !!dive.value || calls.value.length > 0 || props.exchange.notices.length > 0 || props.exchange.turns.some(turn =>
  thoughtShown(turn) || !!turn.incoming?.length || !!turn.answerReview || !!turn.text.trim() && turn.id !== props.exchange.answer?.id));
const showSummary = computed(() => hasWork.value && (settled.value || doneSteps.value > 0));
// How much of the reply was silent waiting on the model, from the per-call
// records. Shown from one second up; a reply that never waited that long has
// nothing worth a header slot.
const modelCalls = computed(() => summarizeModelCalls(props.exchange.turns));
const modelWait = computed(() => {
  const wait = dive.value?.firstMs ?? modelCalls.value?.waitMs ?? 0;
  return wait >= 1000 ? formatDuration(wait) : undefined;
});
const modelWaitTitle = computed(() => {
  const m = modelCalls.value;
  if (!m || !modelWait.value) return undefined;
  const values = { n: dive.value?.modelCalls ?? m.calls, total: formatDuration(dive.value?.modelMs ?? m.totalMs), wait: modelWait.value, share: m.cachePercent ?? 0 };
  return m.cachePercent === undefined ? t("workLog.modelWaitTitle", values) : t("workLog.modelWaitTitleCached", values);
});

const changedFiles = computed(() => props.exchange.stats.files && !props.exchange.user?.turnChangePartial ? props.exchange.stats.files : 0);
const details = computed(() => {
  if (!settled.value) return undefined;
  const lines = [modelWaitTitle.value, breakdown.value, changedFiles.value ? t("workLog.files", { n: changedFiles.value }, changedFiles.value) : ""].filter(Boolean);
  return lines.length ? lines.join("\n") : undefined;
});

const facts = computed(() => summarizeActivityCalls(calls.value));
const failedCount = computed(() => facts.value.failuresObserved);
const incompleteCount = computed(() => calls.value.filter(call => toolCallState(call) === "orphaned").length);
function close() {
  if (fullDetails.value) return;
  if (body.value?.contains(document.activeElement)) head.value?.focus();
  open.value = false;
}
function toggle() {
  if (fullDetails.value) return;
  const wasOpen = open.value;
  temporarilyRevealed.value = false;
  if (wasOpen) close();
  else { open.value = true; trackWorklog("worklog.manualOpen"); }
}
watch(worklogExpandAll, value => { open.value = value; });
function revealWork() { temporarilyRevealed.value = true; reading?.pause(); }
watch(() => disclosure?.scopeId?.(), () => { temporarilyRevealed.value = false; });
watch(worklogRevealId, id => {
  if (id && (id === bodyId || id === props.exchange.id)) revealWork();
});
watch(worklogRevealRow, id => {
  if (!id) return;
  if (id.startsWith(bodyId + ":")) { revealWork(); return; }
  const belongs = props.exchange.turns.some(turn => id === `${turn.id}:thinking` || turn.calls.some(call =>
    id === call.callId || id === `${call.callId}:explore` || id === `activity:${turn.id}:${call.callId}`));
  if (belongs) revealWork();
});
onMounted(() => trackWorklog("worklog.shown"));
</script>

<template>
  <div class="worklog" :class="{ open, active: active || !exchange.finished, retrying }" :data-xid="exchange.id" :data-reveal-id="bodyId" @pogo-reveal-tool="revealWork">
    <!-- The one line the work folds to, and the control that unfolds it. -->
    <button v-if="showSummary" ref="head" type="button" class="head" :aria-expanded="open" :aria-controls="bodyId" :disabled="fullDetails" @click="toggle">
      <!-- A thin chevron, as on the board: this line is text, not a row of tools. -->
      <ChevronRight class="chev" :class="{ open }" width="14" height="14" />
      <span class="summary">
        <span v-if="abnormal" class="part end-reason">{{ t('activityRun.end.' + endReason) }}</span>
        <span v-if="stepsDone" class="part">{{ stepsDone }}</span>
        <template v-if="settled">
          <span v-if="duration" class="part dur" v-tip="details">{{ t("workLog.workedFor", { d: duration }) }}</span>
          <span v-if="dive" class="part dive-link" data-testid="dive-timing-label">{{ t("diveTiming.timing") }}</span>
          <span v-if="bare" class="part" v-tip="details">{{ t(open ? "workLog.collapse" : "workLog.expand") }}</span>
        </template>
      </span>
      <span v-if="failedCount" class="badge bad">{{ t("workLog.failed", { n: failedCount }) }}</span>
      <template v-if="settled">
        <span v-if="facts.notExecuted" class="badge execution-status">{{ t("activityRun.notExecuted", { n: facts.notExecuted }) }}</span>
        <span v-if="facts.denied" class="badge execution-status">{{ t("activityRun.denied", { n: facts.denied }) }}</span>
        <span v-if="facts.planRefused" class="badge execution-status">{{ t("activityRun.planRefused", { n: facts.planRefused }) }}</span>
        <span v-if="facts.timedOut" class="badge execution-status">{{ t("activityRun.timedOut", { n: facts.timedOut }) }}</span>
        <span v-if="incompleteCount" class="badge incomplete">{{ t("activityGroup.incomplete", { n: incompleteCount }) }}</span>
      </template>
    </button>
    <!-- What it is doing now: on screen while it works, folded or not — until the answer starts to arrive. -->
    <LiveWorkHeader v-if="active && live && !answering && !retrying" :exchange="exchange" :live="live" :run-started-at="runStartedAt" :server-offset="serverOffset" :step="doneSteps + 1" :waiting-for-model="waitingForModel" />
    <!-- The same ActivityList stays mounted while live data settles. It folds
         completed process rows while retaining the conclusion and live work. -->
    <div ref="body" :id="bodyId" class="activity-content">
      <ActivityList :exchange="exchange" :run-active="runActive" :work-folded="!open" :current-only="!open && unfinished" :latest="latest" :reveal-id="bodyId" :skills="skills" :cwd="cwd" :server-offset="serverOffset" :waiting-for-model="waitingForModel" plain-turns layered
        @suggest="emit('suggest', $event)" @decide="emit('decide', $event)" @freeze="emit('freeze', $event)" @thaw="emit('thaw', $event)" @open-sheet="emit('open-sheet', $event)" @open-file="emit('open-file', $event)" />
      <template v-if="exchange.finished">
        <HTMLArtifact v-for="report in reports" :key="report.path" class="report-card" :source="report.source" :scope="assistantReportScope ?? null" />
        <ServiceCards v-if="serviceCards.length" :ids="serviceCards" />
        <PreviewCards v-if="previewCards.length" :previews="previewCards" />
        <TurnResults :exchange="exchange" :recorded="!!reviewSession && (exchange.user?.turnChangeCount !== undefined || !!exchange.user?.turnChangePartial)"
          :html-preview-scope="htmlPreviewScope" @open-file="emit('open-file', $event)" />
        <TurnChangeReview v-if="reviewSession && exchange.user && (exchange.user.turnChangeCount || exchange.user.turnChangePartial)" :session-id="reviewSession" :message-id="exchange.user.id"
          :count="exchange.user.turnChangeCount ?? 0" :partial="exchange.user.turnChangePartial" :writable="!roomReadOnly && !reviewReadOnly && !runActive" :undone="exchange.user.undone" :restorable="exchange.user.restorable" />
      </template>
    </div>
  </div>
</template>

<style scoped lang="scss">
.worklog { margin: 10px 0 12px; min-width: 0; }
.report-card { margin-top: 12px; }
/* While a request is made again the turn's own line says so (RunNotice): it sits where this log's status line would, with no room held open above it. */
.worklog.retrying { margin-bottom: 0; }
.worklog.retrying :deep(.activity-waiting) { display: none; }
/* Board 02: one quiet line — 13/20, secondary ink, no frame — 28 high. Four
   above it: the status line of a run starts sixteen under the question and
   this line twenty (boards 14 and 04), which puts their words at one height. */
.head { display: inline-flex; align-items: center; flex-wrap: wrap; gap: 4px 6px; max-width: 100%; min-height: 28px; margin: 4px -6px 0; padding: 4px 6px; border: 0; border-radius: var(--pg-radius-tag); background: transparent; color: var(--el-text-color-secondary); font: inherit; font-size: 0.8125rem; line-height: 1.25rem; text-align: left; cursor: pointer; transition: color var(--pg-dur-fast) var(--pg-ease), background var(--pg-dur-fast) var(--pg-ease); }
/* Under a finger the line is 44 high (ui-details 13), sixteen under the
   question. In a narrow column its words wrap beside the chevron instead of
   dropping under it: the chevron stays with the first line. */
@media (max-width: 600px) {
  .head { align-items: flex-start; min-height: 44px; margin-top: 0; padding: 12px 6px; }
  .head .chev { margin-top: 3px; }
  .head .summary { flex: 1 1 0; }
}
.head:hover:not(:disabled) { color: var(--el-text-color-regular); background: var(--el-fill-color-lighter); }
.head:focus-visible { outline: 2px solid var(--el-color-primary); outline-offset: 2px; }
.head:disabled { cursor: default; }
/* Ten from the chevron to the words, as on a group of steps: the work under
   this line is one step in (ActivityRuns), 14 + 10, so its rows start under
   the first letter of 已工作, and a hairline under this chevron joins them. */
.chev { flex: 0 0 auto; margin-right: 4px; transition: transform var(--pg-dur-mid) var(--pg-ease); }
.chev.open { transform: rotate(90deg); }
@media (prefers-reduced-motion: reduce) { .chev { transition: none; } }
.summary { min-width: 0; overflow-wrap: anywhere; font-variant-numeric: tabular-nums; }
/* The parts are separate so each can carry its own tooltip; the dot between
   them is drawn, not typed. */
.part + .part::before { content: "·"; margin: 0 6px; color: var(--el-text-color-placeholder); }
.end-reason { color: var(--el-text-color-regular); }
.badge { padding: 1px 6px; border-radius: 4px; font-size: 0.75rem; line-height: 1.125rem; white-space: nowrap; }
.bad { color: var(--pg-danger-text); background: var(--el-color-danger-light-9); }
.incomplete { color: var(--el-color-warning-dark-2); background: var(--el-color-warning-light-9); }
.execution-status { color: var(--pg-activity-text, var(--el-text-color-regular)); background: var(--el-fill-color-light); }
.dive-link { color: var(--pg-activity-link, var(--el-color-primary)); }
.activity-content { min-width: 0; }
</style>
