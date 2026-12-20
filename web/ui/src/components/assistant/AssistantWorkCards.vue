<script setup lang="ts">
import { computed, onBeforeUnmount, watch } from "vue";
import { useI18n } from "vue-i18n";
import { Icon } from "@iconify/vue/offline";
import type { AssistantWorkItem, AssistantWorkReport } from "@/api/platform";
import type { SessionInfo } from "@/api/types";
import type { Exchange } from "@/agent/exchanges";
import type { WorkspaceFileScope } from "@/agent/workspaceFileNavigation";
import { blockingDecisionCount, sessionDisplayTitle, workIdOfCall, workNeedsUser, workStoppedUnconfirmed } from "@/agent/assistantMode";
import { useAssistantStatus } from "@/agent/assistantStatus";
import { formatDuration } from "@/agent/timeText";
import { resolveToolIdentity, useToolIdentityCatalog } from "@/agent/toolIdentity";
import { PgBreathingDot, PgButton } from "@/components/base";
import { vTip } from "@/components/base/tip";
import { fileIcon } from "@/components/fileIcons";
import AssistantWorkflowActions from "./AssistantWorkflowActions.vue";
import AssistantReport from "./AssistantReport.vue";
import { dropCards, nextCardStart, reportOfCard, showCards, workflowActionsOfCard } from "./workCards";
import { useNow } from "./useNow";
import { Check, Forward } from "@/components/icons/lineIcons";

// What the assistant handed to sessions in one exchange, shown in the
// conversation itself (ui-details 28): one card per handing-over, and the
// whole course of that piece of work shows on it. Running: a breathing dot,
// how long, what was asked. Waiting on the user: a tag, and what it waits for
// (the confirmation itself is above the input). Done: a tick, how long it
// took, what the session answered and the files it made. So there is no
// separate reply card and no completion notice for it; AssistantReplies only
// shows the replies whose card is not on screen.
const props = defineProps<{ exchange: Exchange; agentId: string; enabled: boolean; sessions?: SessionInfo[]; previewScope?: (sessionId: string) => WorkspaceFileScope | null }>();
const emit = defineEmits<{ open: [id: string] }>();
const { t } = useI18n();
const status = useAssistantStatus(() => props);

type Tone = "running" | "waiting" | "queued" | "done" | "dropped" | "idle" | "blocked" | "stopped";
interface Row { id: string; forwarded: boolean; queued: boolean; item: AssistantWorkItem | null; args: Record<string, unknown>; start: number }

const str = (value: unknown) => typeof value === "string" ? value.trim() : "";
const time = (iso: string | undefined) => { const at = iso ? Date.parse(iso) : NaN; return Number.isFinite(at) ? at : null; };

// Items of an earlier stretch of the conversation may be archived: the
// status fetches them for the stretch shown, and a row waits for them
// rather than guess a state.
const known = computed(() => new Map(status.history.value.map(entry => [entry.id, entry])));
const rows = computed<Row[]>(() => {
  const seen = new Map<string, Row>();
  for (const turn of props.exchange.turns) {
    for (const call of turn.calls) {
      const id = workIdOfCall(call);
      if (!id || seen.has(id)) continue;
      const args = (call.args ?? {}) as Record<string, unknown>;
      const item = known.value.get(id) ?? null;
      const forwarded = args.action === "send";
      // When the work was handed over: the item's own beginning, or — for a
      // follow-up — when the turn that forwarded it settled.
      const start = (forwarded ? null : time(item?.created_at)) ?? turn.ts ?? props.exchange.startedAt ?? 0;
      seen.set(id, { id, forwarded, args, item, start, queued: /^Queued work item/.test(call.result?.text ?? "") });
    }
  }
  return [...seen.values()];
});

// The cards of this exchange, listed for the replies and for each other.
watch(() => [props.agentId, props.exchange.id, rows.value.map(row => `${row.id}@${row.start}`).join()] as const, ([agentId, owner], previous) => {
  if (previous && (previous[0] !== agentId || previous[1] !== owner)) dropCards(previous[0], previous[1]);
  showCards(agentId, owner, rows.value.map(row => ({ workId: row.id, start: row.start })));
}, { immediate: true });
onBeforeUnmount(() => dropCards(props.agentId, props.exchange.id));

function sessionName(row: Row): string {
  const listed = row.item ? sessionDisplayTitle(props.sessions?.find(session => session.id === row.item!.worker_session_id)?.title ?? "") : "";
  return listed || (row.item?.adopted ? "" : row.item?.title) || str(row.args.session_title).replace(/^「(.*)」$/, "$1") || row.item?.title || str(row.args.title) || t("assistantMode.untitled");
}
/** Whether the work went to one of the user's earlier sessions (start only). */
function adopted(row: Row): boolean {
  return !row.forwarded && (row.item?.adopted ?? str(row.args.session_id) !== "");
}
/** No item yet while archived ones are on the way: say nothing of its state. */
const resolving = (row: Row) => !row.item && status.historyPending.value;
/** Where this card's stretch ends: the next handing-over of the same work. */
const until = (row: Row) => nextCardStart(props.agentId, row.id, row.start);
/** The session's answer to this handing-over, once it has one. */
const reply = (row: Row): AssistantWorkReport | null => reportOfCard(row.item, row.start, until(row));
const workflowActions = (row: Row) => workflowActionsOfCard(row.item, row.start, until(row));

function reportTone(report: AssistantWorkReport | null): Tone {
  if (!report) return "idle";
  return report.status === "blocked" ? "blocked" : "done";
}

function tone(row: Row): Tone {
  const item = row.item;
  if (resolving(row)) return "idle";
  if (!item) return row.queued ? "queued" : "running";
  if (until(row) !== null) return reportTone(reply(row));
  if (workNeedsUser({ ...item, workflow_actions: [] })) return "waiting";
  if (workStoppedUnconfirmed(item)) return "stopped";
  if (item.state === "running" || item.state === "queued" || item.state === "dropped") return item.state;
  const report = reply(row);
  if (report) return reportTone(report);
  return item.state === "done" ? "done" : "idle";
}
const partial = (row: Row) => reply(row)?.status === "partial";

const anyRunning = computed(() => rows.value.some(row => tone(row) === "running"));
const now = useNow(() => anyRunning.value);

function verb(row: Row): string {
  if (tone(row) === "done") return t(partial(row) ? "assistantMode.partialBy" : "assistantMode.doneBy");
  return t(row.forwarded ? "assistantMode.forwardedTo" : "assistantMode.handedTo");
}
/** The words of the state, without the time beside them. */
function stateLabel(row: Row): string {
  const item = row.item;
  switch (tone(row)) {
    case "running": return t("assistantMode.state_running");
    case "queued": return t("assistantMode.state_queued");
    case "dropped": return t("assistantMode.state_dropped");
    case "waiting": return t("assistantMode.state_waiting_human");
    case "stopped": return t("runNotice.reason.unconfirmed");
    case "blocked": return t("assistantMode.report_blocked");
    case "idle": return item ? t("assistantMode.state_idle") : "";
    default: return "";
  }
}
/** How long it has run, or how long it took. Nothing under a second. */
function elapsed(row: Row): string {
  if (!row.start) return "";
  if (tone(row) === "running") return row.item ? formatDuration(now.value - row.start) : "";
  const at = time(reply(row)?.at);
  return tone(row) === "done" && at !== null ? formatDuration(at - row.start) : "";
}
function kind(row: Row): string {
  const k = str(row.args.kind);
  return row.forwarded && ["addition", "revision", "retraction", "question"].includes(k) ? t(`assistantMode.followup_${k}`) : "";
}
/** What was asked: the goal, or the follow-up as it was forwarded. */
function asked(row: Row): string {
  return row.forwarded ? str(row.args.message) : row.item?.brief?.objective || str(row.args.objective);
}
/** What the session waits on the user for; the confirmation itself is above the input. */
function waitingFor(row: Row): string {
  const item = row.item;
  if (!item || until(row) !== null) return "";
  const gates = item.gates ?? [], questions = (item.questions ?? []).filter(question => !question.async);
  const count = blockingDecisionCount({ ...item, workflow_actions: [] });
  if (count > 1) return t("assistantMode.waitMany", { n: count });
  const tool = gates[0]?.tool;
  if (tool === "bash") return t("assistantMode.waitCommand");
  if (tool === "write" || tool === "edit") return t("assistantMode.waitFile");
  if (gates.length) return t("assistantMode.waitTool");
  if (questions.length) return questions[0]?.questions?.[0]?.question || t("assistantMode.waitQuestion");
  return "";
}
const toolCatalog = useToolIdentityCatalog();
/** The step a running session is on, as its own work log names it:
 *  "正在读取 src/app.py" (ui-details 28). Empty while it thinks. */
function doing(row: Row): string {
  const call = row.item?.doing?.[0];
  if (!call) return "";
  const id = resolveToolIdentity(call.name, call.args, undefined, toolCatalog.value);
  return [id.doing || id.verb || id.name, id.target].filter(Boolean).join(" ");
}
/** The line under the head, when it is plain words. */
function line(row: Row): string {
  switch (tone(row)) {
    case "waiting": return waitingFor(row) || asked(row);
    case "running": return row.item?.background_jobs ? t("assistantMode.backgroundJob") : doing(row) || asked(row);
    case "done":
    case "blocked": return reply(row) ? "" : asked(row);
    default: return asked(row);
  }
}
function answer(row: Row): AssistantWorkReport | null {
  const state = tone(row);
  return state === "done" || state === "blocked" ? reply(row) : null;
}
function nextSteps(row: Row): string[] {
  if (until(row) !== null || tone(row) !== "done") return [];
  const report = reply(row);
  return report?.next_steps ?? report?.open_questions ?? [];
}
const fileName = (path: string) => path.split("/").pop() || path;
</script>

<template>
  <div v-if="rows.length" class="assistant-work-cards" data-testid="assistant-work-cards">
    <article v-for="row in rows" :key="row.id" class="awc" :class="`tone-${tone(row)}`" :data-work-id="row.id" :aria-label="`${verb(row)} ${sessionName(row)}`">
      <div class="awc-head">
        <span class="awc-icon" aria-hidden="true">
          <Check v-if="tone(row) === 'done'" width="16" height="16" />
          <Forward v-else width="16" height="16" />
        </span>
        <span class="awc-verb">{{ verb(row) }}</span>
        <span class="awc-session" v-tip="sessionName(row)">{{ sessionName(row) }}</span>
        <span v-if="adopted(row)" class="awc-tag">{{ t("assistantMode.earlierSession") }}</span>
        <span v-if="kind(row)" class="awc-tag">{{ kind(row) }}</span>
        <span v-if="!row.forwarded && row.item?.references" class="awc-tag" data-testid="assistant-work-refs">{{ t("assistantMode.carriedRefs", { n: row.item.references }) }}</span>
        <span v-if="!resolving(row)" class="awc-state">
          <PgBreathingDot v-if="tone(row) === 'running'" :size="8" />
          <span v-if="stateLabel(row)" class="awc-state-text" :class="{ 'awc-badge': tone(row) === 'waiting' }" role="status">{{ stateLabel(row) }}</span>
          <span v-if="elapsed(row) && tone(row) === 'running'" class="awc-time" aria-hidden="true">· {{ elapsed(row) }}</span>
          <span v-else-if="elapsed(row)" class="awc-time">{{ t("assistantMode.tookTime", { time: elapsed(row) }) }}</span>
        </span>
        <PgButton class="awc-open" size="sm" :aria-label="t('assistantMode.openNamed', { name: sessionName(row) })" @click="emit('open', row.id)">{{ t("assistantMode.open") }}</PgButton>
      </div>
      <p v-if="line(row)" class="awc-line">{{ line(row) }}</p>
      <AssistantReport v-if="answer(row) && row.item" v-slot="{ files }" class="awc-answer"
        :report="answer(row)!" :agent-id="agentId" :worker-session="row.item.worker_session_id" :sessions="sessions" :preview-scope="enabled ? previewScope : undefined">
        <div v-if="tone(row) === 'done' && files.length" class="awc-files">
          <span v-for="file in files.slice(0, 4)" :key="file" class="awc-file" v-tip="file">
            <Icon class="awc-file-icon" :icon="fileIcon(fileName(file))" aria-hidden="true" /><span class="awc-file-name">{{ fileName(file) }}</span>
          </span>
          <span v-if="files.length > 4" class="awc-file awc-file-more">{{ t("assistantMode.moreFiles", { n: files.length - 4 }) }}</span>
        </div>
      </AssistantReport>
      <div v-if="nextSteps(row).length" class="awc-next">
        <span class="awc-next-label">{{ t("assistantMode.optionalNext") }}</span>
        <ul><li v-for="step in nextSteps(row)" :key="step">{{ step }}</li></ul>
      </div>
      <AssistantWorkflowActions v-if="workflowActions(row).length" class="awc-workflows" :agent-id="agentId" :actions="workflowActions(row)" />
    </article>
  </div>
</template>

<style scoped>
.assistant-work-cards { display: flex; flex-direction: column; gap: 8px; margin: 10px 0 2px; }
.awc { display: flex; flex-direction: column; gap: 6px; min-width: 0; padding: 12px 14px; border: 1px solid var(--el-border-color-light); border-radius: var(--pg-radius-card); background: var(--el-bg-color); color: var(--el-text-color-primary); }
/* One row: what happened, to which session, its state, and always "Open" at
   the right. In a narrow column the state and the button drop to a second row. */
.awc-head { display: flex; align-items: center; flex-wrap: wrap; gap: 4px 8px; min-height: 28px; }
.awc-icon { flex: none; display: inline-flex; color: var(--el-text-color-secondary); }
.tone-done .awc-icon { color: var(--pg-success-text); }
.awc-verb { flex: none; font-size: var(--pg-font-note); line-height: 1.125rem; color: var(--el-text-color-secondary); white-space: nowrap; }
.awc-session { flex: 1 1 96px; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; font-size: var(--pg-font-ui); font-weight: 600; line-height: 1.375rem; }
.awc-tag { flex: none; padding: 0 7px; border: 1px solid var(--el-border-color-lighter); border-radius: var(--pg-radius-full); color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: 1.125rem; white-space: nowrap; }
.awc-state { flex: none; display: inline-flex; align-items: center; gap: 6px; margin-left: auto; font-size: var(--pg-font-note); line-height: 1.125rem; color: var(--el-text-color-secondary); white-space: nowrap; }
.tone-running .awc-state { color: var(--pg-accent-text); }
/* Waiting on you is the accent, as on a row of the sidebar: amber is for what
   went wrong, and nothing has. */
.awc-badge { padding: 1px 6px; border-radius: var(--pg-radius-tag); background: var(--el-color-primary-light-9); color: var(--pg-accent-text); font-size: var(--pg-font-note); font-weight: 500; line-height: 1.125rem; }
.awc-open { flex: none; }
/* Under the head, set in from the icon so the words line up with the verb. */
.awc-line, .awc-answer, .awc-next, .awc-workflows { margin: 0 0 0 24px; }
.awc-line { display: -webkit-box; -webkit-box-orient: vertical; -webkit-line-clamp: 2; overflow: hidden; font-size: var(--pg-font-aux); line-height: 1.25rem; color: var(--el-text-color-regular); overflow-wrap: anywhere; }
.tone-dropped .awc-line, .tone-idle .awc-line { color: var(--el-text-color-secondary); }
/* The result sits 8 under the head, and what it produced 8 under that. */
.awc-answer { margin-top: 2px; color: var(--el-text-color-regular); }
.awc-files { display: flex; flex-wrap: wrap; gap: 8px; margin-top: 2px; }
.awc-file { display: inline-flex; align-items: center; gap: 6px; max-width: 100%; height: 28px; box-sizing: border-box; padding: 0 8px; border: 1px solid var(--el-border-color-lighter); border-radius: var(--pg-radius-control); background: var(--el-fill-color-lighter); font-size: var(--pg-font-aux); line-height: 1.25rem; }
.awc-file-icon { flex: none; font-size: 0.9375rem; }
.awc-file-name { min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.awc-next { padding-top: 4px; font-size: var(--pg-font-aux); color: var(--el-text-color-regular); overflow-wrap: anywhere; }
.awc-next-label { font-size: var(--pg-font-note); color: var(--el-text-color-secondary); }
.awc-next ul { margin: 3px 0; padding-inline-start: 16px; }
.awc-next li:only-child { list-style: none; margin-inline-start: -16px; }
.awc-file-more { color: var(--el-text-color-secondary); }
@media (max-width: 480px) {
  .awc { padding: 10px 12px; }
  .awc-line, .awc-answer, .awc-next, .awc-workflows { margin-left: 0; }
}
</style>
