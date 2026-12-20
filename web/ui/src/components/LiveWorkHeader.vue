<script setup lang="ts">
import { computed, inject, nextTick, onBeforeUnmount, ref, watch } from "vue";
import { ROOM_GATE_POLICY } from "@/agent/roomGate";
import { useI18n } from "vue-i18n";
import RollingLine from "./RollingLine.vue";
import PgBreathingDot from "./base/PgBreathingDot.vue";
import PgMenu from "./base/PgMenu.vue";
import type { PgMenuItem } from "./base/menu";
import { runActionsKey, usualWaitKey, waitStage } from "@/agent/runActions";
import { fallbackNoteKey, runFallbackKey } from "@/agent/resumeLater";
import { formatDuration } from "@/agent/timeline";
import { liveActivity } from "@/agent/liveActivity";
import { showsAtOnce, statusLineKind } from "@/agent/statusLine";
import { useToolIdentityCatalog } from "@/agent/toolIdentity";
import type { Exchange } from "@/agent/exchanges";
import type { Live } from "@/api/types";

/**
 * What the run is doing now (board 02): one line, always on screen while it
 * runs, whether or not the steps behind it are folded.
 *
 *   ● 读取文件 report.md                         第 4 步 · 12 秒
 *
 * The dot is the line's only accent. The step's name rolls when it changes;
 * the clock's digits replace in place, because a number that animates every
 * second is a number that flickers. It is not a control — the steps already
 * taken unfold from the line above it (WorkLog) — and it is silent to screen
 * readers, who get the milestones from the announcer instead of a line that
 * changes many times a minute.
 */
const props = defineProps<{
  exchange: Exchange;
  live: Live;
  /** Client-side run start, for exchanges whose user message carries no ts. */
  runStartedAt?: number;
  /**
   * Estimated server−browser clock difference, sampled from the event
   * stream's server-side stamps (see useAgentStream). The clock below runs on
   * estimated server time: the run's start is a server stamp too, and only
   * one shared clock makes the difference of the two immune to a skewed
   * server. Absent means browser time — the pre-estimate behaviour.
   */
  serverOffset?: number | null;
  /** Which step is in flight: the calls already settled, plus one. */
  step?: number;
  /**
   * Nothing is on screen for this run because the model has not answered yet
   * (board 14). The line then says what the wait is and counts the wait
   * itself: "正在连接模型" for the first second, "等待模型响应 3 秒", and
   * past a minute, or twice this conversation's usual wait where that is
   * longer, "模型响应比平时慢 1 分 4 秒" with Stop and another model.
   */
  waitingForModel?: boolean;
  /** When that wait began (browser time), if the caller knows; otherwise when this line first saw it. */
  waitingSince?: number;
}>();

const { t } = useI18n();

const now = ref(Date.now());
const timer = window.setInterval(() => (now.value = Date.now()), 1000);
onBeforeUnmount(() => window.clearInterval(timer));

const start = computed(() => props.exchange.startedAt ?? props.runStartedAt);
const elapsed = computed(() => {
  if (!start.value) return undefined;
  const ms = now.value + (props.serverOffset ?? 0) - start.value;
  return (ms >= 0 && formatDuration(ms)) || undefined;
});

const roomGate = inject(ROOM_GATE_POLICY, null);
const catalog = useToolIdentityCatalog();
const activity = computed(() => liveActivity(props.live, roomGate?.value.waitingFor ?? "", catalog.value));
// A step number only while a step is actually in flight; thinking and
// answering are not steps.
const stepping = computed(() => props.live.pending_tools.length > 0 || props.live.pending_gates.length > 0);
// Held up by the person — a confirmation, or a question the run cannot go on
// without: the dot stops breathing, because nothing is being worked on.
const waiting = computed(() => props.live.pending_gates.length > 0 || props.live.pending_user_inputs.some(request => !request.async));
// The wait for the model, counted from when it began: the run's own clock
// would say "40 秒" for a wait that started a second ago after a long tool.
const waitStarted = ref<number | null>(null);
watch(() => !!props.waitingForModel, waiting => { waitStarted.value = waiting ? props.waitingSince ?? Date.now() : null; }, { immediate: true });
const usualWaitMs = inject(usualWaitKey, null);
const stage = computed(() => waitStarted.value === null ? null : waitStage(now.value - waitStarted.value, usualWaitMs?.value ?? 0));
const line = computed(() => stage.value ? t(`workLog.live.${stage.value}`) : activity.value);
const meta = computed(() => {
  if (stage.value) return stage.value === "connecting" ? "" : formatDuration(now.value - waitStarted.value!) || "";
  return [stepping.value && props.step ? t("workLog.stepNumber", { n: props.step }) : "", elapsed.value ?? ""].filter(Boolean).join(" · ");
});
// The line changes at most every 800ms, so a burst of quick steps does not
// flicker. That pacing must never leave something untrue on screen: a wait
// that is over ("等待模型响应" with thinking already arriving under it), or a
// step still named while the run is in fact waiting for the person. Those two
// changes show at once; a step following a step is still paced.
const lineKind = computed(() => statusLineKind(!!stage.value, waiting.value));
const immediate = ref(false);
watch(lineKind, (now, before) => { immediate.value = showsAtOnce(before, now); }, { flush: "sync" });
watch(line, () => { void nextTick(() => { immediate.value = false; }); }, { flush: "post" });
const actions = inject(runActionsKey, null);
// The run goes on with the Agent's backup model after a provider's limit
// (web/resume_later.go): said under the line while that run lasts.
const fallback = inject(runFallbackKey, null);
const fallbackNote = computed(() => fallback?.value ? t(fallbackNoteKey(fallback.value.kind), { model: fallback.value.model }) : "");
const otherModels = computed<PgMenuItem[]>(() => (actions?.models.value ?? []).filter(model => model.id !== actions?.currentModel.value).map(model => ({ key: model.id, label: model.id })));
</script>

<template>
  <div class="livework-wrap" data-testid="live-work" :data-wait="stage || undefined">
    <div class="livework" :class="{ waiting }">
      <PgBreathingDot class="pulse" halo />
      <RollingLine class="act" :text="line" :immediate="immediate" />
      <span v-if="meta" class="meta livework-timer" data-testid="live-work-timer">{{ meta }}</span>
    </div>
    <p v-if="fallbackNote" class="livework-note" data-testid="live-fallback">{{ fallbackNote }}</p>
    <!-- A wait slower than usual (past a minute, agent/runActions.ts) gets two ways out. -->
    <div v-if="stage === 'slow' && actions?.canAct.value" class="slow-actions">
      <button type="button" class="link" @click="actions.stop()">{{ t("runNotice.stop") }}</button>
      <PgMenu v-if="otherModels.length" :items="otherModels" :label="t('runNotice.retryWithModel')" @select="(id: string) => actions!.retryWith(id)">
        <template #trigger="{ props: trigger }">
          <button v-bind="trigger" type="button" class="link">{{ t("runNotice.retryWithModel") }}</button>
        </template>
      </PgMenu>
    </div>
  </div>
</template>

<style scoped lang="scss">
/* Under the line, while the run goes on with the backup model: why it is that model. */
.livework-note { margin: 2px 0 0 23px; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); }
/* 36 high, 14/22, no fill and no frame: a status, not a banner. */
.livework {
  display: flex;
  align-items: center;
  gap: 12px;
  min-height: 36px;
  min-width: 0;
  color: var(--el-text-color-primary);
  font-size: 0.875rem;
  line-height: 1.375rem;
}

/* The one "in progress" in the product (board 32): the shared breathing dot,
   with the soft ring it wears where it leads a status line. Waiting on the
   person it is still — nothing is being worked on. */
.pulse {
  margin-left: 3px;
}

.livework.waiting .pulse {
  animation: none;
}

.act {
  flex: 1 1 auto;
  min-width: 0;
  font-weight: 500;
}

.slow-actions {
  display: flex;
  gap: 16px;
  margin-top: 4px;
  padding-left: 23px;
}

.link {
  height: 28px;
  padding: 0;
  border: 0;
  background: transparent;
  color: var(--el-text-color-regular);
  font: inherit;
  font-size: var(--pg-font-aux);
  line-height: var(--pg-line-aux);
  text-decoration: underline;
  text-underline-offset: 3px;
  cursor: pointer;

  &:hover {
    color: var(--el-text-color-primary);
  }
}

.meta {
  flex: 0 0 auto;
  font-size: 0.75rem;
  line-height: 1.125rem;
  color: var(--el-text-color-secondary);
  font-variant-numeric: tabular-nums;
  white-space: nowrap;
}
.livework-timer {
  transition: opacity var(--pg-transition);
}
@media (prefers-reduced-motion: reduce) {
  .livework-timer {
    transition: none;
  }
}
</style>
