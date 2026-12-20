<script setup lang="ts">
import DiveTiming from "./DiveTiming.vue";
import { diveReportKey } from "@/agent/diveTiming";
import { computed, defineAsyncComponent, inject, nextTick, onBeforeUnmount, onMounted, ref, watch } from "vue";
import { useI18n } from "vue-i18n";
import { activityItemNeedsAttention, activityRunDisclosureKey, buildActivityRuns, isOpenQuestion, type ActivityCallItem, type ActivityRun, type ActivityRunItem, activityFileTyping } from "@/agent/activityRuns";
import { historicalFailureGroups, summarizeActivityCalls, type HistoricalFailureGroup } from "@/agent/runSummary";
import { useActivityExecution } from "@/agent/activityExecutionContext";
import { useCardDisclosureState } from "@/agent/cardDisclosure";
import { activityContainsSelection, canAutoFoldActivity, useActivityReading } from "@/agent/activityReading";
import { executionDetailMode, worklogRevealRow, trackWorklog } from "@/agent/worklogPrefs";
import { answerReviewNoticeText } from "@/agent/answerReview";
import { citedPlaces } from "@/agent/citeSummary";
import { shortcutCallTool } from "@/agent/shortcutToolNames";
import { formatDuration, matchSkillRead, type TimelineCall, type TurnItem } from "@/agent/timeline";
import { presentToolCall, toolCallState, toolControlOutcome } from "@/agent/toolPresentation";
import { runUnconfirmedKey, unattendedRefusals } from "@/agent/unattended";
import { useToolIdentityCatalog } from "@/agent/toolIdentity";
import { incomingPath, incomingWorkItemArgs } from "@/agent/argsPreview";
import type { Exchange } from "@/agent/exchanges";
import type { OpenFileTarget, OpenSheetRequest } from "./dockSheets";
import ThinkingBlock from "./ThinkingBlock.vue";
import ToolCall from "./ToolCall.vue";
import AnswerText from "./AnswerText.vue";
import AnswerReviewStatus from "./AnswerReviewStatus.vue";
import SourcesPanel from "./SourcesPanel.vue";
import SteeringMessage from "./SteeringMessage.vue";
import BlockGlyph from "./blocks/BlockGlyph.vue";
import ActivityWaiting from "./ActivityWaiting.vue";
import { planLine } from "@/agent/planDecision";
import { draftAnswerIds } from "@/agent/draftAnswers";
import { goalNoteMissing, goalRounds, isGoalNote } from "@/agent/goal";
import { vFold } from "@/agent/foldMotion";
import { counted, webServiceWorking } from "@/agent/webServiceSteps";
import { Target } from "@/components/icons/lineIcons";

// The line a proposal ended in (board 54): fetched with the first one.
const SwapOutcome = defineAsyncComponent(() => import("./web-service-steps/SwapOutcome.vue"));
const AskOutcome = defineAsyncComponent(() => import("./web-service-steps/AskOutcome.vue"));

const props = defineProps<{
  exchange: Exchange; runActive: boolean; workFolded?: boolean;
  skills?: { name: string; path: string }[]; cwd?: string;
  serverOffset?: number | null; revealId?: string; waitingForModel?: boolean;
  /** Folded while the run is live: the header names the current step (board 02). */
  currentOnly?: boolean;
  /** The conversation's newest exchange: the only one a follow-up can refer to as "the last answer". */
  latest?: boolean;
}>();
const emit = defineEmits<{
  suggest: [string]; decide: [{ gateId: string; allow: boolean; args?: unknown; remember?: "tool" | "command" }];
  freeze: [string]; thaw: [string]; "open-sheet": [OpenSheetRequest]; "open-file": [OpenFileTarget];
}>();
const { t } = useI18n();
const disclosure = useCardDisclosureState(), reading = useActivityReading(), catalog = useToolIdentityCatalog();
const rootElement = ref<HTMLElement | null>(null);
// A run nobody was in: how many of its steps were refused for want of someone
// to confirm them, said above its answer (core-finish 5eb8698e) — from the
// steps themselves, which a reload keeps, and from the run's own count while
// this is its newest exchange.
const runUnconfirmed = inject(runUnconfirmedKey, null);
const unconfirmed = computed(() => Math.max(unattendedRefusals(props.exchange.turns), props.latest ? runUnconfirmed?.value ?? 0 : 0));
const full = computed(() => executionDetailMode.value === "full");
const execution = useActivityExecution();
const retryGroups = ref<ReadonlyMap<string, HistoricalFailureGroup>>(new Map());
const retryExpanded = ref<ReadonlySet<string>>(new Set());
const scope = computed(() => (disclosure?.scopeId?.() ?? "") + ":" + props.exchange.id);
const reserved = ref<ReadonlySet<string>>(new Set());
const automatic = ref<ReadonlyMap<string, boolean>>(new Map());
const localChoices = ref<ReadonlyMap<string, boolean>>(new Map());
const temporary = ref<ReadonlySet<string>>(new Set());
const revealVersions = ref<ReadonlyMap<string, number>>(new Map());
const clocks = ref<ReadonlyMap<string, { start: number; end?: number }>>(new Map());
// Groups fold by themselves only in a run this page watched: that keeps a
// growing list short. A turn that was already over when it came on screen, or
// whose folded line the reader opened afterwards, shows every step as a row
// (board 02) and is left that way.
const watchedLive = ref(!props.exchange.finished);
const unfoldedByReader = ref(false);
const now = ref(Date.now());
const elements = new Map<string, HTMLElement>();
let ticker: ReturnType<typeof setInterval> | undefined;
watch(scope, () => {
  automatic.value = new Map(); localChoices.value = new Map();
  temporary.value = new Set(); clocks.value = new Map(); elements.clear();
  revealVersions.value = new Map();
  retryGroups.value = new Map(); retryExpanded.value = new Set();
  reserved.value = new Set(); unfoldedByReader.value = false; watchedLive.value = !props.exchange.finished;
}, { flush: "sync" });
watch(() => props.exchange.finished, finished => { if (!finished) watchedLive.value = true; }, { flush: "sync" });
watch(() => props.exchange.turns.flatMap(turn => turn.incoming ?? []), incoming => {
  const next = new Set(reserved.value);
  for (const item of incoming) if (!item.name) next.add(item.call_id);
  if (next.size !== reserved.value.size) reserved.value = next;
}, { immediate: true, flush: "sync" });
const nodes = computed(() => {
  void scope.value;
  return buildActivityRuns(props.exchange, { reservedCallIds: reserved.value });
});
const dive = inject(diveReportKey, undefined);
const runs = computed(() => nodes.value.filter((node): node is ActivityRun => node.kind === "run"));
const summaries = computed(() => new Map(runs.value.map(run => [run.id, summarizeActivityCalls(run.calls)])));
const summary = (run: ActivityRun) => summaries.value.get(run.id)!;
const retryByCall = computed(() => {
  const out = new Map<string, HistoricalFailureGroup>();
  for (const run of runs.value) for (const candidate of historicalFailureGroups(run, execution?.value.callOrigins)) {
    const saved = retryGroups.value.get(candidate.id);
    if (!saved || saved.calls.length !== candidate.calls.length ||
      saved.calls.some((call, index) => call.callId !== candidate.calls[index]?.callId)) continue;
    for (const call of candidate.calls) out.set(call.callId, candidate);
  }
  return out;
});
const runKey = (run: ActivityRun) => activityRunDisclosureKey(props.exchange.id, run.id);
const choice = (run: ActivityRun) => disclosure?.available() ? disclosure.choice(runKey(run)) : localChoices.value.get(run.id);
const itemKeys = (run: ActivityRun) => run.items.map(item => item.kind === "call" ? item.id + ":details" : item.id);
const hasOpenDescendant = (run: ActivityRun) => disclosure?.hasOpen(itemKeys(run)) ?? false;
const hasGate = (run: ActivityRun) => run.calls.some(call => !!call.gate || !!call.childGates?.length);
const activeItem = (item: ActivityRunItem) => item.kind === "thinking" ? item.turn.streaming :
  !!item.incoming || !!item.call && (toolCallState(item.call) === "running" || !!item.call.gate || !!item.call.childGates?.length);
const grouped = (run: ActivityRun) => run.items.filter(item => item.kind === "call").length > 1;
const openRun = (run: ActivityRun) => full.value || hasGate(run) || temporary.value.has(run.id) ||
  (choice(run) ?? (hasOpenDescendant(run) || automatic.value.get(run.id) !== false));
// What stays on screen inside a folded log. Settled, it is whatever still needs
// someone: a call that is running or waiting after the run ended. Folded while
// the run is live, the header already names the current step (LiveWorkHeader),
// so a running or waiting tool row would say it twice; what stays then is what
// a one-line header cannot carry — thinking as it arrives, and a card that is
// its own surface (a subagent at work). An open question is not one of those:
// it is asked above the composer, and the header says the run is waiting for
// the answer.
const attention = (item: ActivityRunItem, independent = false) => {
  if (!props.currentOnly) return activityItemNeedsAttention(item, props.exchange.finished);
  // Thinking shows under the status line while it arrives; once the turn has gone on to words or a step it is a row of the work like any other (board 15).
  if (item.kind === "thinking") return item.turn.streaming && !item.turn.text && !item.turn.calls.length && !item.turn.incoming?.length;
  if (isOpenQuestion(item)) return false;
  // A file typing in is not something the status line can say: its lines stay, bare, under it.
  if (activityFileTyping(item)) return true;
  // So is how a build goes: its steps stay, bare, under the line.
  if (item.kind === "call" && webServiceWorking(item.call)) return true;
  return independent && activityItemNeedsAttention(item, props.exchange.finished);
};
const visibleRun = (run: ActivityRun) => full.value || !props.workFolded || run.items.some(item => attention(item));
const itemRetry = (item: ActivityRunItem) => item.kind === "call" && item.call ? retryByCall.value.get(item.call.callId) : undefined;
const retryIsOpen = (item: ActivityRunItem) => {
  const group = itemRetry(item);
  return !!group && (retryExpanded.value.has(group.id) || group.calls.some(call => temporary.value.has("call:" + call.callId)));
};
const retryFirst = (item: ActivityRunItem) => item.kind === "call" && itemRetry(item)?.calls[0]?.callId === item.call?.callId;
const visibleItem = (run: ActivityRun, item: ActivityRunItem) => full.value || attention(item) ||
  (!props.workFolded && (!grouped(run) || openRun(run)) && (!itemRetry(item) || retryFirst(item) || retryIsOpen(item)));
function toggleRetry(item: ActivityRunItem) {
  const group = itemRetry(item);
  if (!group || full.value) return;
  const next = new Set(retryExpanded.value);
  if (retryIsOpen(item)) {
    next.delete(group.id);
    temporary.value = new Set([...temporary.value].filter(id => !group.calls.some(call => id === "call:" + call.callId)));
  } else { next.add(group.id); reading?.pause(); }
  retryExpanded.value = next;
}
// The conclusion never enters the fold. Settled, that is the exchange's answer.
// While the run is live it is the newest text with nothing after it: an answer
// that has finished arriving must not blink out in the moment before the run
// is reported over, while narration that went on to call a tool is process.
const lastTurnId = computed(() => props.exchange.turns[props.exchange.turns.length - 1]?.id);
// A review that ran shows with the answer it belongs to, and while it runs. The
// note that an answer cites nothing shows only under the settled answer itself:
// an earlier draft that the run went on from is not what the reader was given.
const visibleReview = (turn: TurnItem) => turn.answerReview?.state === "missing"
  ? props.exchange.finished && props.exchange.answer?.id === turn.id
  : visibleProse(turn) || turn.answerReview?.state === "running";
const drafts = computed(() => draftAnswerIds(props.exchange));
// A goal's rounds (parity 8): the round each continuation note starts, and the
// round each answer before one ended — drawn as rounds, not as nudges.
const goalRoundsOf = computed(() => goalRounds(props.exchange.notices));
const draftLabel = (turnId: string) => {
  const round = goalRoundsOf.value.ended.get(turnId);
  return round ? t("goal.roundAnswer", { n: round }) : t("activityRun.draftAnswer");
};
const conclusion = (turn: TurnItem) => props.exchange.answer?.id === turn.id && (props.exchange.finished ||
  turn.id === lastTurnId.value && !turn.calls.length && !turn.incoming?.length);
const visibleProse = (turn: TurnItem) => full.value || !props.workFolded || turn.streaming || conclusion(turn);
function persistentReceipt(item: ActivityCallItem): boolean {
  const call = item.call;
  if (!call?.result || call.result.is_error) return false;
  const name = shortcutCallTool(call.name, call.args);
  return ["skill_save", "shortcut_create", "shortcut_update", "shortcut_folder_create", "shortcut_folder_rename",
    "shortcut_move", "shortcut_delete", "shortcut_merge", "agent_workflow_enable"].includes(name) ||
    name === "background_task" && !!call.args && typeof call.args === "object" && "action" in call.args && call.args.action === "create";
}
/** A question the person has answered: one line, "你的选择", that stays in the conversation (board 16).
 * A plan they decided on — or put aside — is the same kind of line. */
function answeredQuestion(item: ActivityCallItem): boolean {
  const call = item.call;
  if (call?.name === "submit_plan") return !!planLine(call);
  if (!call?.result || call.result.is_error || (call.name !== "request_user_input" && call.name !== "request_user_input_async")) return false;
  const details = call.result.details as { answers?: Record<string, unknown[]> } | undefined;
  return !!details?.answers && Object.values(details.answers).some(values => Array.isArray(values) && values.length > 0);
}
/** A receipt or an answered question: it stays in the conversation when the
 * work folds, so it is drawn on the conversation's edge, not inside the work. */
const pinned = (node: { item: ActivityCallItem; independent?: boolean }) => !!node.independent && (persistentReceipt(node.item) || answeredQuestion(node.item));
// What is drawn one step in, under the line the work folds into (user,
// 2026-11-29: the rows under 已工作 read as its siblings). It is everything the
// fold takes away. The conclusion, what came of a proposal, a pinned receipt,
// a goal's round and the person's own words stay on the outer edge: they are
// what a folded log still shows, and they do not move when it opens. Folded
// while live, a run's content is bare and hangs under the status line by its
// own offset, so the run itself stays out.
const inWork = (node: (typeof nodes.value)[number]) => node.kind === "run" ? !props.currentOnly
  : node.kind === "prose" || node.kind === "review" ? !conclusion(node.turn)
  : node.kind === "card" ? !pinned(node)
  : node.kind === "notice" && !isGoalNote(node.notice.text);
function itemCall(item: ActivityCallItem): TimelineCall {
  if (item.call) return item.call;
  const incoming = item.incoming!;
  return { callId: incoming.call_id, name: incoming.name, args: incomingWorkItemArgs(incoming) ?? incoming.head ?? incoming.tail ?? "", running: false, orphaned: false };
}
function summaryText(run: ActivityRun): string {
  const facts = summary(run);
  const clauses = facts.clauses.slice(0, 3).map(clause => clause.kind.startsWith("service") ? counted(`summary.${clause.kind}`, clause.count) : t("activityRun.summary." + clause.kind, { n: clause.count, object: clause.object ?? "" }));
  const skills = new Set(run.calls.filter(call => !!call.result && toolCallState(call) === "done" && !toolControlOutcome(call))
    .map(call => matchSkillRead(call.name, call.args, props.skills ?? [], props.cwd ?? "")).filter((name): name is string => !!name));
  clauses.unshift(...[...skills].map(name => t("activityRun.loadedSkill", { name })));
  if (!openRun(run)) {
    const current = run.items.find(activeItem);
    if (current?.kind === "call") {
      if (current.incoming) {
        const name = current.incoming.name;
        const label = name === "write" ? "toolDisclosure.generatingWrite" : name === "edit" ? "toolDisclosure.generatingEdit" : "toolDisclosure.generatingArguments";
        clauses.unshift([t(label), incomingPath(current.incoming) || t("toolDisclosure.objectPending"), t("toolDisclosure.notExecuted")].join(" · "));
      } else {
        const p = presentToolCall(itemCall(current), catalog.value);
        // A step that is running reads as the running line does: "正在读取 report.md".
        clauses.unshift(p.state === "running" && p.doing ? [p.doing, p.target].filter(Boolean).join(" ")
          : [p.statusLabel || t("activityRun.running"), p.name, p.target].filter(Boolean).join(" · "));
      }
    } else if (current) clauses.unshift(t("thinkingBlock.title"));
  }
  return clauses.join(" · ") || t("activityRun.calls", { n: facts.total });
}
function lastFailure(run: ActivityRun): string | undefined {
  return [...run.calls].reverse().find(call => toolCallState(call) === "error" && !call.inputInvalid && !toolControlOutcome(call))?.callId;
}
function reveal(run: ActivityRun | undefined, itemId?: string) {
  temporary.value = new Set([...temporary.value, ...(run ? [run.id] : []), ...(itemId ? [itemId] : [])]);
  if (itemId) revealVersions.value = new Map(revealVersions.value).set(itemId, (revealVersions.value.get(itemId) ?? 0) + 1);
}
function toggle(run: ActivityRun) {
  if (full.value || hasGate(run) || activityContainsSelection(elements.get(run.id) ?? null)) return;
  const next = !openRun(run);
  temporary.value = new Set([...temporary.value].filter(id => id !== run.id && !run.items.some(item => item.id === id)));
  if (disclosure?.available()) disclosure.set(runKey(run), next);
  else localChoices.value = new Map(localChoices.value).set(run.id, next);
  if (next) { reading?.pause(); trackWorklog("worklog.rowOpen"); }
}
function protectReading(event: Event) {
  if (typeof Element === "undefined" || !(event.target instanceof Element)) return;
  if (event.type === "focusin" || event.target.closest("button[aria-expanded='false'], .body, .thinking-full, pre")) reading?.pause();
}
function protectSelection() {
  if (activityContainsSelection(rootElement.value)) reading?.pause();
}
onMounted(() => { if (typeof document !== "undefined") document.addEventListener?.("selectionchange", protectSelection); });
onBeforeUnmount(() => { if (typeof document !== "undefined") document.removeEventListener?.("selectionchange", protectSelection); });
function captureElement(id: string, element: unknown) {
  if (element) elements.set(id, element as HTMLElement);
  else elements.delete(id);
}
function maybeFold() {
  const next = new Map(automatic.value);
  const nextRetries = new Map(retryGroups.value);
  let changed = false;
  for (const run of runs.value) {
    const element = elements.get(run.id);
    const focused = typeof document !== "undefined" && !!document.activeElement && !!element?.contains?.(document.activeElement);
    const safe = canAutoFoldActivity({ closed: run.closed, following: reading?.following.value === true,
      active: run.items.some(activeItem), full: full.value, userChoice: choice(run),
      openDescendant: hasOpenDescendant(run) || temporary.value.has(run.id),
      focused, selected: activityContainsSelection(element ?? null) ||
        !!element?.querySelector?.("[data-reading-output='true']") });
    if (safe) {
      if (watchedLive.value && !unfoldedByReader.value && next.get(run.id) !== false) { next.set(run.id, false); changed = true; }
      for (const group of historicalFailureGroups(run, execution?.value.callOrigins)) {
        if (!nextRetries.has(group.id)) nextRetries.set(group.id, group);
      }
    }
  }
  if (changed) automatic.value = next;
  if (nextRetries.size !== retryGroups.value.size) retryGroups.value = nextRetries;
}
watch(runs, value => {
  const defaults = new Map(automatic.value), times = new Map(clocks.value);
  const observed = Date.now();
  for (const run of value) {
    if (!defaults.has(run.id)) defaults.set(run.id, true);
    const clock = times.get(run.id);
    if (!clock && !props.exchange.finished && (!run.closed || run.items.some(activeItem))) times.set(run.id, { start: observed });
    else if (clock && clock.end === undefined && run.closed && !run.items.some(activeItem)) times.set(run.id, { ...clock, end: observed });
  }
  automatic.value = defaults; clocks.value = times;
}, { immediate: true, flush: "sync" });
// Opening the line a finished turn folded into: the groups that folded
// themselves while the run was going are open again, and nothing folds them
// until the log is folded — the reader closes what they do not want, and that
// choice is kept. A log that was left open through the end of its run is not
// touched: nothing jumps when a turn ends.
watch(() => props.workFolded, (folded, was) => {
  if (folded) { unfoldedByReader.value = false; return; }
  if (!was || !props.exchange.finished) return;
  unfoldedByReader.value = true;
  automatic.value = new Map(runs.value.map(run => [run.id, true]));
}, { flush: "sync" });
watch([runs, full, () => reading?.following.value, () => disclosure?.version.value, () => execution?.value], () => { void nextTick(maybeFold); }, { flush: "post" });
watch(() => !props.exchange.finished, active => {
  if (ticker) clearInterval(ticker);
  ticker = undefined;
  if (active && typeof window !== "undefined") ticker = setInterval(() => { now.value = Date.now(); maybeFold(); }, 1000);
}, { immediate: true });
onBeforeUnmount(() => { if (ticker) clearInterval(ticker); });
function observedDuration(run: ActivityRun): string | undefined {
  const clock = clocks.value.get(run.id);
  const d = clock ? formatDuration(Math.max(0, (clock.end ?? now.value) - clock.start)) : "";
  return d ? t("activityRun.observed", { d }) : undefined;
}
function revealRow(value: string) {
  const prefix = props.revealId ? props.revealId + ":" : "";
  if (value.startsWith("wl-body-") && (!prefix || !value.startsWith(prefix))) return;
  const id = prefix && value.startsWith(prefix) ? value.slice(prefix.length) : value;
  for (const node of nodes.value) {
    if (node.kind === "run") {
      if (node.id === id) { reveal(node); return; }
      const item = node.items.find(item => item.id === id || item.kind === "call" &&
        [itemCall(item).callId, itemCall(item).callId + ":explore", "activity:" + item.turn.id + ":" + itemCall(item).callId].includes(id));
      if (item) { reveal(node, item.id); return; }
    } else if (node.kind === "card" && [node.id, itemCall(node.item).callId].includes(id)) { reveal(undefined, node.item.id); return; }
  }
}
watch(worklogRevealRow, revealRow);
</script>

<template>
  <div ref="rootElement" class="activity-runs" :class="{ guided: full || !workFolded, 'current-only': currentOnly }" @click.capture="protectReading" @focusin="protectReading" @wheel.capture.passive="protectReading" @pointerup="protectSelection">
    <template v-for="node in nodes" :key="node.id">
      <DiveTiming v-if="dive && (full || !workFolded) && node.kind === 'prose' && node.turn.id === exchange.answer?.id" :report="dive" />
      <SteeringMessage v-if="node.kind === 'steering'" :message="node.message" @open-file="emit('open-file', $event)" />
      <!-- Where a goal's next round begins (parity 8): kept in view when the work folds, for the rounds are its outline. -->
      <div v-else-if="node.kind === 'notice' && isGoalNote(node.notice.text)" class="goal-round" data-testid="goal-round" :data-round="goalRoundsOf.starts.get(node.notice.id)" :data-mid="node.notice.id">
        <Target class="goal-round-mark" />
        <span class="goal-round-text">
          <span class="goal-round-line">{{ t("goal.roundLine", { n: goalRoundsOf.starts.get(node.notice.id) ?? 2 }) }}</span>
          <span v-if="goalNoteMissing(node.notice.text)" class="goal-round-missing">{{ t("goal.missing", { text: goalNoteMissing(node.notice.text) }) }}</span>
        </span>
      </div>
      <div v-else-if="node.kind === 'notice'" v-fold="full || !workFolded" class="activity-notice" :class="{ 'in-work': inWork(node) }" :data-mid="node.notice.id">{{ answerReviewNoticeText(node.notice.text) }}</div>
      <div v-else-if="node.kind === 'review'" v-show="visibleReview(node.turn)" class="activity-review" :class="{ 'in-work': inWork(node) }" :data-mid="node.turn.id">
        <AnswerReviewStatus :review="node.turn.answerReview!" :server-offset="serverOffset" :actionable="latest && !runActive" :cited="citedPlaces(node.turn.text, node.turn.sources)"
          @add="emit('suggest', t('answerReview.addPrompt'))" />
      </div>
      <div v-else-if="node.kind === 'prose'" v-fold="visibleProse(node.turn)" class="activity-prose" :class="{ draft: drafts.has(node.turn.id), final: exchange.answer?.id === node.turn.id, 'in-work': inWork(node) }" :data-mid="node.turn.id" :data-prose-mid="node.turn.id">
        <div v-if="full" class="turn-index">{{ t('turnCard.turnIndex', { n: node.turn.index }) }}</div>
        <!-- The run went on from this answer (a completion check, an
             unfinished list): it is part of the work, not what was given. -->
        <div v-if="drafts.has(node.turn.id)" class="draft-label" data-testid="draft-answer">{{ draftLabel(node.turn.id) }}</div>
        <!-- Above the answer of a run nobody was in: it may read as if all was done. -->
        <p v-if="exchange.finished && exchange.answer?.id === node.turn.id && unconfirmed" class="unconfirmed-steps" data-testid="unconfirmed-steps">
          <BlockGlyph class="unconfirmed-mark" name="warning" />{{ t("activityRun.unconfirmedSteps", { n: unconfirmed }, unconfirmed) }}
        </p>
        <AnswerText :source="node.turn.text" :streaming="node.turn.streaming" :sources="node.turn.sources" />
        <!-- Under the answer only: the narration between steps ("先读新增的几段会话") is
             work, and a "来源 4" under each line of it read as four answers. -->
        <SourcesPanel v-if="node.turn.sources?.length && exchange.answer?.id === node.turn.id" :sources="node.turn.sources" :text="node.turn.text" />
      </div>
      <!-- What came of a proposal: a line of the conversation, folded work or not (board 54). -->
      <div v-else-if="node.kind === 'swap'" class="activity-swap" :data-rid="node.id" :data-mid="node.turn.id"><SwapOutcome :call="node.call" /></div>
      <!-- What came of a request kept for its owner: a line of the conversation too (board 60). -->
      <div v-else-if="node.kind === 'ask'" class="activity-swap" :data-rid="node.id" :data-mid="node.turn.id"><AskOutcome :call="node.call" /></div>
      <div v-else-if="node.kind === 'card'" v-fold="full || !workFolded || (node.independent && (persistentReceipt(node.item) || answeredQuestion(node.item))) || attention(node.item, node.independent === true)"
        class="activity-card" :class="{ 'in-work': inWork(node) }" :data-rid="node.id" :data-cite-labels="node.item.call?.result?.source?.label" @pogo-reveal-tool="reveal(undefined, node.item.id)">
        <ToolCall :call="itemCall(node.item)" :incoming="node.item.incoming" :run-active="runActive" :layered="node.independent !== true" :headerless="answeredQuestion(node.item)"
          :full-details="full" :reveal="temporary.has(node.item.id)" :skills="skills" :cwd="cwd" :server-offset="serverOffset"
          @suggest="emit('suggest', $event)" @decide="emit('decide', $event)" @freeze="emit('freeze', $event)"
          @thaw="emit('thaw', $event)" @open-sheet="emit('open-sheet', $event)" @open-file="emit('open-file', $event)" />
      </div>
      <div v-else-if="node.kind === 'run'" v-fold="visibleRun(node)" :ref="el => captureElement(node.id, el)"
        class="activity-run" :class="{ grouped: grouped(node), open: openRun(node), live: !node.closed, 'in-work': inWork(node) }"
        :data-rid="node.id" :data-cite-labels="node.citeLabels.join(' ') || undefined">
        <!-- Folded while live the status line names the step: a group's own line
             would say it again, on the outer edge where it read as a second
             "已完成". What the group still shows then hangs bare under the status line. -->
        <button v-if="grouped(node)" v-show="!currentOnly" type="button" class="activity-group-head" :aria-expanded="openRun(node)"
          :aria-controls="(revealId || exchange.id) + ':' + node.id + ':items'" :disabled="full || hasGate(node)" @click="toggle(node)">
          <BlockGlyph class="fold-chev" :class="{ open: openRun(node) }" name="chevron-right" />
          <span v-if="!node.closed" class="live-dot" aria-hidden="true" />
          <span class="run-summary">{{ summaryText(node) }}</span>
          <span v-if="summary(node).failuresObserved" class="run-state failure">{{ t('activityRun.failed', { n: summary(node).failuresObserved }) }}</span>
          <span v-for="code in summary(node).environmentErrors" :key="code" class="run-state">{{ t('activityRun.environment.' + code) }}</span>
          <span v-if="summary(node).gated" class="run-state">{{ t('activityGroup.gate', { n: summary(node).gated }) }}</span>
          <span v-if="summary(node).denied" class="run-state">{{ t('activityRun.denied', { n: summary(node).denied }) }}</span>
          <span v-if="summary(node).planRefused" class="run-state">{{ t('activityRun.planRefused', { n: summary(node).planRefused }) }}</span>
          <span v-if="summary(node).timedOut" class="run-state">{{ t('activityRun.timedOut', { n: summary(node).timedOut }) }}</span>
          <span v-if="summary(node).controlled" class="run-state">{{ t('activityRun.controlled', { n: summary(node).controlled }) }}</span>
          <span v-if="observedDuration(node)" class="run-time">{{ observedDuration(node) }}</span>
        </button>
        <div :id="(revealId || exchange.id) + ':' + node.id + ':items'" class="run-items">
          <div v-for="item in node.items" :key="item.id" v-show="visibleItem(node, item)" class="activity-item" :data-rid="item.id" :data-mid="item.turn.id"
            :data-cite-labels="item.kind === 'call' ? item.call?.result?.source?.label : undefined" @pogo-reveal-tool="reveal(node, item.id)">
            <div v-if="full && !item.turn.text && node.items.find(value => value.turn.id === item.turn.id)?.id === item.id" class="turn-index">{{ t('turnCard.turnIndex', { n: item.turn.index }) }}</div>
            <ThinkingBlock v-if="item.kind === 'thinking'" :id="item.turn.id" :text="item.turn.thinking"
              :streaming="item.turn.streaming && !item.turn.text && !item.turn.calls.length && !item.turn.incoming?.length"
              :duration-ms="item.turn.thinkingMs" :full-details="full" :reveal="temporary.has(item.id)" :reveal-version="revealVersions.get(item.id)" :bare="currentOnly" />
            <template v-else>
            <button v-if="itemRetry(item) && retryFirst(item)" v-show="!full" type="button" class="retry-head"
              :aria-expanded="retryIsOpen(item)" @click="toggleRetry(item)">
              <BlockGlyph class="fold-chev" :class="{ open: retryIsOpen(item) }" name="chevron-right" />
              <span>{{ presentToolCall(itemCall(item), catalog).name }} · {{ presentToolCall(itemCall(item), catalog).target }}</span>
              <span class="failure">{{ t('activityRun.failed', { n: itemRetry(item)!.calls.length }) }}</span>
            </button>
            <ToolCall v-show="full || !itemRetry(item) || retryIsOpen(item)" :call="itemCall(item)" :incoming="item.incoming" :run-active="runActive" layered :bare="currentOnly"
              :full-details="full || retryIsOpen(item)" :reveal="temporary.has(item.id)" :default-expanded="openRun(node) && lastFailure(node) === item.call?.callId"
              :skills="skills" :cwd="cwd" :server-offset="serverOffset"
              @suggest="emit('suggest', $event)" @decide="emit('decide', $event)" @freeze="emit('freeze', $event)"
              @thaw="emit('thaw', $event)" @open-sheet="emit('open-sheet', $event)" @open-file="emit('open-file', $event)" />
            </template>
          </div>
        </div>
      </div>
    </template>
    <DiveTiming v-if="dive && (full || !workFolded) && !exchange.answer" :report="dive" />
    <ActivityWaiting :key="scope" :active="!!waitingForModel" :reserve="!exchange.finished" />
  </div>
</template>

<style scoped lang="scss">
.activity-runs { --wl-indent: 24px; --wl-guide: 6px; min-width: 0; color: var(--pg-activity-text, var(--el-text-color-regular)); }
/* The work hangs one step in from the line it folds into (user, 2026-11-29:
   the rows under 已工作 read as its siblings). A step is a chevron and the gap
   after it, 14 + 10, so what is inside starts under the first letter of the
   line above — under 已工作 for the work, under a group's summary for its
   steps — and a hairline under that line's chevron joins it, the same at both
   levels. The step is padding, not margin: the hairline holds still while
   words that turn out to be narration slide in, and a row's tint, 8 past its
   icon, stays clear of the hairline. */
.activity-prose, .activity-card, .activity-run, .activity-review { transition: padding-left var(--pg-dur-mid) var(--pg-ease); }
.in-work { position: relative; padding-left: var(--wl-indent); }
.in-work::before { content: ""; position: absolute; top: calc(-1 * var(--wl-above, 0px)); bottom: calc(-1 * var(--wl-below, 0px)); left: var(--wl-guide); border-left: 1px solid var(--el-border-color-lighter); opacity: 0; pointer-events: none; transition: opacity var(--pg-dur-fast) var(--pg-ease); }
/* Only while the work is open: folded, what stays of it keeps its step and no line. */
.guided > .in-work::before { opacity: 1; }
/* The hairline runs across the room between two parts of the work, so it does not break. */
.activity-prose.in-work, .activity-card.in-work { --wl-above: 8px; --wl-below: 8px; }
.activity-card.in-work:has(> .call.one-row) { --wl-above: 0px; --wl-below: 0px; }
.activity-notice.in-work { --wl-above: 6px; --wl-below: 6px; }
@media (prefers-reduced-motion: reduce) {
  .activity-prose, .activity-card, .activity-run, .activity-review, .in-work::before { transition: none; }
}
.activity-prose, .activity-card { margin: 8px 0; min-width: 0; }
.activity-swap { min-width: 0; }
/* The steps are rows one under the other with nothing between them (board 02):
   a group of them, and a card that is itself one row — a task-list update —
   take no room of their own. Words between steps and cards that are more
   than a row keep their eight. */
.activity-run { min-width: 0; margin: 0; }
.activity-card:has(> .call.one-row) { margin: 0; }
/* A group's steps: the same step and the same hairline, under the group's chevron. */
.activity-run.grouped > .run-items { border-left: 1px solid var(--el-border-color-lighter); margin-left: var(--wl-guide); padding-left: calc(var(--wl-indent) - var(--wl-guide) - 1px); }
/* Folded while live, a run's steps are bare lines under the status line, indented to its words by themselves (boards 14, 15). */
.current-only .activity-run.grouped > .run-items { border-left: 0; margin-left: 0; padding-left: 0; }
/* A group of steps is a row like the steps under it (board 02): 32 high, 13/20. */
.activity-group-head { box-sizing: border-box; display: flex; flex-wrap: wrap; align-items: flex-start; gap: 4px 10px; min-height: 32px; width: calc(100% + 16px); margin: 0 -8px; padding: 6px 8px; border: 0; border-radius: var(--pg-radius-control); background: transparent; text-align: left; color: inherit; font: inherit; font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); cursor: pointer; }
.activity-group-head:disabled { cursor: default; }
.activity-group-head:hover:not(:disabled) { background: var(--el-fill-color-lighter); }
/* The thin chevron the line above the work uses, turning a quarter when open. */
.fold-chev { flex: 0 0 auto; margin-top: 3px; color: var(--pg-activity-muted, var(--el-text-color-secondary)); font-size: 0.875rem; transition: transform var(--pg-dur-mid) var(--pg-ease); }
.fold-chev.open { transform: rotate(90deg); }
@media (prefers-reduced-motion: reduce) { .fold-chev { transition: none; } }
.activity-group-head:focus-visible { outline: 2px solid var(--pg-activity-live, var(--el-color-primary)); outline-offset: 2px; }
.activity-group-head > :first-child { flex: 0 0 auto; }
/* The summary takes the room and wraps inside it, so the chevron and the time stay on its first line however narrow the column. */
.run-summary { flex: 1 1 0; min-width: 0; overflow-wrap: anywhere; }
.run-state, .run-time { font-size: var(--pg-font-note); font-variant-numeric: tabular-nums; }
.run-state, .run-time { margin-top: 1px; line-height: var(--pg-line-note); }
.run-time { margin-left: auto; color: var(--el-text-color-secondary); }
.failure::before { content: "×"; color: var(--pg-activity-error, var(--el-color-danger)); margin-right: 4px; font-weight: 600; }
.live-dot { width: 6px; height: 6px; border-radius: 50%; background: var(--pg-activity-live, var(--el-color-primary)); flex: 0 0 auto; }
.activity-item, .run-items { min-width: 0; }
.turn-index, .activity-notice { color: var(--pg-activity-text, var(--el-text-color-regular)); font-size: 0.75rem; margin: 6px 0; overflow-wrap: anywhere; }
.activity-notice { white-space: pre-wrap; }
.retry-head { display: flex; flex-wrap: wrap; align-items: center; gap: 7px; min-height: 28px; padding: 3px 0; background: transparent; border: 0; color: inherit; font: inherit; font-size: 0.75rem; text-align: left; cursor: pointer; }
.retry-head:focus-visible { outline: 2px solid var(--pg-activity-live, var(--el-color-primary)); outline-offset: 2px; border-radius: 3px; }

/* An answer the run went on from: marked, and a step quieter than the one given. */
/* Where a goal's next round begins: a rule across the work with the round's
   number and what the judge said is still missing. */
.goal-round { display: flex; align-items: flex-start; gap: 8px; margin: 12px 0; padding: 8px 0; border-top: 1px dashed var(--el-border-color); color: var(--el-text-color-regular); font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); }
.goal-round-mark { flex: none; width: 1rem; height: 1rem; margin-top: 0.15em; color: var(--pg-accent-text); }
.goal-round-text { display: flex; flex-direction: column; min-width: 0; }
.goal-round-line { color: var(--el-text-color-primary); font-weight: 600; }
.goal-round-missing { color: var(--el-text-color-secondary); overflow-wrap: anywhere; }
.draft-label { margin: 0 0 4px; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); }
/* "有 N 步因为没有人确认被拒绝": a fact about the answer under it, in the warning colour. */
.unconfirmed-steps { display: flex; align-items: flex-start; gap: 6px; margin: 0 0 6px; color: var(--pg-warning-text); font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); }
.unconfirmed-mark { flex: none; margin-top: 0.15em; }
.activity-prose.draft { color: var(--el-text-color-regular); }
/* The answer itself starts twelve under the line its work folded into (board 04). */
.activity-prose.final { margin-top: 12px; }
/* A phone (ui-details 13): the answer four under the 44px line, and rows a finger can hit. */
@media (max-width: 600px) {
  .activity-prose.final { margin-top: 4px; }
  .activity-prose.final :deep(.answer) { margin-top: 0; }
  .activity-group-head { min-height: 44px; padding-top: 12px; padding-bottom: 12px; }
  /* A narrower step at phone width, and inside it a row's tint reaches 4 past
     its icon instead of 8, so it and the focus ring still stop short of the hairline. */
  .activity-runs { --wl-indent: 18px; }
  .in-work .activity-group-head, .activity-runs .in-work :deep(.tool-call-header.layered) { width: calc(100% + 12px); margin-left: -4px; padding-left: 4px; }
}
</style>
