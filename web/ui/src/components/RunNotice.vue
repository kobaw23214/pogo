<script setup lang="ts">
import { computed, inject, nextTick, onBeforeUnmount, ref, useId, watch } from "vue";
import { useI18n } from "vue-i18n";
import PgBreathingDot from "./base/PgBreathingDot.vue";
import PgButton from "./base/PgButton.vue";
import PgMenu from "./base/PgMenu.vue";
import type { PgMenuItem } from "./base/menu";
import BlockGlyph from "./blocks/BlockGlyph.vue";
import { runFailureSentence, sameDay } from "@/agent/runFailureSentence";
import { retrySentence } from "@/agent/retryText";
import { formatClock, formatDuration, formatMoment } from "@/agent/timeText";
import { reachesSettings, type RunOutcome } from "@/agent/runOutcome";
import { runActionsKey } from "@/agent/runActions";
import { resumeLineKey } from "@/agent/resumeLater";
import { Stop } from "@/components/icons/lineIcons";

/**
 * How the turn's run went, said at the end of the turn it happened in
 * (board 17) rather than in a banner at the top of the page:
 *
 *   retrying  ● 模型服务繁忙，正在重试          第 2 次，共 7 次 · 4 秒后
 *               立即重试  停止
 *   failed    ⚠ 这一轮没有完成
 *             模型服务繁忙，重试 3 次后仍未成功。你的消息和已经保存的结果都在。
 *             [重试] [换个模型重试] [去看模型设置]                技术详情 ⌄
 *             (the last only for whoever may change the model settings, and
 *             only when the model service could not be reached or refused
 *             the key — board 65)
 *   stopped   ■ 已停止，停在第 4 步                        [继续]   (board 14)
 *
 * Only the icon and the title of a failure are in the danger colour; the
 * provider's own words are behind "Technical details".
 */
const props = defineProps<{
  outcome: RunOutcome;
  /** Models the conversation can switch to, for "Retry with another model". */
  models?: { id: string }[];
  currentModel?: string;
  /** Whether this reader can send here (not a viewer, not mid-switch). */
  canAct?: boolean;
  /** The step a stopped run was on, when it had got as far as taking steps. */
  step?: number;
  /** The conversation's "到点继续" after a provider's limit (web/resume_later.go). */
  resume?: { at: number; kind: string } | null;
  /** Why "到点继续" could not start when it was due, in the server's words. */
  resumeFailed?: string | null;
  /** This reader may change the model settings (an administrator). */
  modelSettings?: boolean;
}>();
const emit = defineEmits<{ stop: []; retry: []; retryWith: [model: string]; retryNow: []; cancelResume: []; openModelSettings: [] }>();
const { t } = useI18n();
const detailsId = `run-notice-${useId()}`;
const detailsOpen = ref(false);

// The wait counts down from when this retry arrived here.
const now = ref(Date.now());
const arrived = ref(Date.now());
// "立即重试" was pressed during this wait: it is not offered again until the next one.
const pressed = ref(false);
let ticker: ReturnType<typeof setInterval> | undefined;
watch(() => props.outcome.kind === "retrying" ? props.outcome.retry : null, retry => {
  clearInterval(ticker);
  ticker = undefined;
  pressed.value = false;
  if (!retry) return;
  arrived.value = now.value = Date.now();
  ticker = setInterval(() => { now.value = Date.now(); }, 1000);
}, { immediate: true });
onBeforeUnmount(() => clearInterval(ticker));

const retrying = computed(() => props.outcome.kind === "retrying" ? props.outcome.retry : null);
const retryLine = computed(() => retrying.value ? t(`agentView.notice.retry.${retrySentence(retrying.value.kind, retrying.value.status)}`, { status: retrying.value.status }) : "");
const remaining = computed(() => retrying.value ? Math.max(0, retrying.value.delayMs - (now.value - arrived.value)) : 0);
// The wait was ended early, as someone asked (the frame's skipped_by): the
// countdown gives way to saying so, until the request it let go comes back.
const skipped = computed(() => retrying.value?.skippedBy === "user");
const retryMeta = computed(() => {
  const retry = retrying.value;
  if (!retry) return "";
  const attempt = retry.attempt > 0 ? (retry.max > 0 ? t("runNotice.attempts", { attempt: retry.attempt, max: retry.max }) : t("runNotice.attemptOnly", { attempt: retry.attempt })) : "";
  const delay = formatDuration(remaining.value);
  return [attempt, skipped.value ? t("runNotice.retriedNow") : delay ? t("runNotice.wait", { delay }) : ""].filter(Boolean).join(" · ");
});
// Offered while there is a wait left to end: a retry that goes at once has none.
const canRetryNow = computed(() => !!props.canAct && !!retrying.value && !skipped.value && !pressed.value && remaining.value > 0);
const stopLink = ref<HTMLButtonElement | null>(null);

// A keyboard reader's place survives the line changing under it: retrying
// gives way to the card or to "已停止", or the line goes once the request is
// answered. Focus that was in it moves to the new state's first button, or to
// the composer when there is no line any more — not to the top of the page.
// Only keyboard focus: a tap must not open a phone's keyboard.
const root = ref<HTMLElement | null>(null);
const actions = inject(runActionsKey, null);
const keyboardFocusHere = () => typeof document !== "undefined" && !!root.value && root.value.contains(document.activeElement) && !!document.activeElement?.matches(":focus-visible");
let heldFocus = false;
watch(() => props.outcome.kind, () => { heldFocus = keyboardFocusHere(); }, { flush: "pre" });
watch(() => props.outcome.kind, () => {
  if (heldFocus && !root.value?.contains(document.activeElement)) root.value?.querySelector<HTMLElement>("button")?.focus();
  heldFocus = false;
}, { flush: "post" });
onBeforeUnmount(() => { if (keyboardFocusHere()) actions?.focusComposer?.(); });
function retryNow(event: MouseEvent) {
  const hadFocus = typeof document !== "undefined" && event.currentTarget === document.activeElement;
  pressed.value = true;
  emit("retryNow");
  // The button goes; a keyboard reader's place moves to the line's other action, not to the page.
  if (hadFocus) void nextTick(() => stopLink.value?.focus());
}

const failure = computed(() => props.outcome.kind === "failed" ? props.outcome : null);
// An ordinary "Retry" submits a bare "continue" without a fresh computer
// selection. Keep the user in the composer to specify the remaining task.
const computerFailure = computed(() => failure.value?.reason.key.startsWith("computer"));
const modelIncompatible = computed(() => failure.value?.reason.key.startsWith("computerModel"));

const sentence = computed(() => {
  const reason = failure.value?.reason;
  if (!reason) return "";
  return runFailureSentence(t, reason);
});
// Stopped by the person, or by the server stopping under the run (a release):
// the second must not read as the first.
const stoppedLine = computed(() => {
  const restart = props.outcome.kind === "stopped" && props.outcome.byRestart;
  if (props.step) return t(restart ? "runNotice.restartedAt" : "runNotice.stoppedAt", { n: props.step });
  return t(restart ? "runNotice.restarted" : "runNotice.stopped");
});
const otherModels = computed<PgMenuItem[]>(() => (props.models ?? []).filter(model => model.id !== props.currentModel).map(model => ({ key: model.id, label: model.id })));
// A real model that could not be reached, or that turned the key away, is the
// model settings' business: an administrator gets the way there (board 65).
const settingsHelp = computed(() => !!props.modelSettings && !!failure.value && reachesSettings(failure.value.reason));

// A provider's limit, and the conversation goes on by itself at the time it
// lifts (core-finish 9ea4ad7b): said on the card, with "取消".
const resumeTime = computed(() => props.resume ? (sameDay(props.resume.at) ? formatClock(props.resume.at) : formatMoment(props.resume.at)) : "");
const resumeLine = computed(() => props.resume ? t(resumeLineKey(props.resume.kind), { time: resumeTime.value }) : "");
// The card's technical details carry the server's words when it could not go on.
const detailText = computed(() => modelIncompatible.value ? "" : [failure.value?.detail, props.resumeFailed].filter(Boolean).join("\n\n"));
// A step that was waiting for a confirmation when the run stopped is gone on
// from, not tried again: "继续", as in the assistant window and on the card a
// restart leaves (the same action).
const retryLabel = computed(() => t(failure.value?.reason.key === "unconfirmed" ? "runNotice.continue" : "runNotice.retry"));
// "取消" goes once the plan has; a keyboard reader's place moves to the card's first button.
let cancelledHere = false;
function cancelResume(event: MouseEvent) {
  cancelledHere = typeof document !== "undefined" && event.currentTarget === document.activeElement;
  emit("cancelResume");
}
watch(() => props.resume, (plan) => {
  if (plan || !cancelledHere) return;
  cancelledHere = false;
  void nextTick(() => root.value?.querySelector<HTMLElement>('[data-testid="run-retry-button"]')?.focus());
});
</script>

<template>
  <div v-if="retrying" ref="root" class="run-notice retrying" data-testid="run-retry" :data-retry-kind="retrying.kind || undefined">
    <div class="line">
      <PgBreathingDot :size="8" halo />
      <span class="what">{{ retryLine }}</span>
      <span class="meta">{{ retryMeta }}</span>
    </div>
    <div v-if="canAct" class="actions">
      <button v-if="canRetryNow" type="button" class="link" data-testid="run-retry-now" @click="retryNow">{{ t("runNotice.retryNow") }}</button>
      <button ref="stopLink" type="button" class="link" @click="emit('stop')">{{ t("runNotice.stop") }}</button>
    </div>
  </div>

  <section v-else-if="failure" ref="root" class="run-notice failed" data-testid="run-failed" :data-reason="failure.reason.key">
    <header class="failed-head">
      <BlockGlyph class="warn" name="warning" />
      <strong>{{ t("runNotice.failedTitle") }}</strong>
    </header>
    <p class="failed-body">{{ sentence }}{{ t("runNotice.safe") }}</p>
    <p v-if="resumeLine" class="resume-line" data-testid="run-resume">
      <BlockGlyph class="resume-mark" name="clock" />
      <span class="resume-text">{{ resumeLine }}</span>
      <button v-if="canAct" type="button" class="link" :aria-label="t('runNotice.cancelResumeLabel', { time: resumeTime })" data-testid="run-resume-cancel" @click="cancelResume">{{ t("runNotice.cancelResume") }}</button>
    </p>
    <p v-else-if="resumeFailed" class="resume-line resume-failed" data-testid="run-resume-failed">
      <BlockGlyph class="resume-mark" name="clock" />
      <span class="resume-text">{{ t("runNotice.resumeFailed") }}</span>
    </p>
    <div class="failed-actions">
      <template v-if="computerFailure">
        <PgButton v-if="!modelIncompatible && canAct && actions?.focusComposer" variant="solid" data-testid="run-revise-computer" @click="actions.focusComposer()">{{ t("runNotice.reviseComputer") }}</PgButton>
      </template>
      <template v-else-if="canAct">
        <PgButton variant="solid" data-testid="run-retry-button" @click="emit('retry')">{{ retryLabel }}</PgButton>
        <PgMenu v-if="otherModels.length" :items="otherModels" :label="t('runNotice.retryWithModel')" @select="(id: string) => emit('retryWith', id)">
          <template #trigger="{ props: trigger }">
            <PgButton v-bind="trigger">{{ t("runNotice.retryWithModel") }}</PgButton>
          </template>
        </PgMenu>
      </template>
      <PgButton v-if="settingsHelp" data-testid="run-model-settings" @click="emit('openModelSettings')">{{ t("runNotice.openModelSettings") }}</PgButton>
      <span class="spacer" />
      <button v-if="detailText" type="button" class="link details-toggle" :aria-expanded="detailsOpen" :aria-controls="detailsId" @click="detailsOpen = !detailsOpen">
        {{ t("runNotice.details") }}<BlockGlyph :name="detailsOpen ? 'chevron-up' : 'chevron-down'" />
      </button>
    </div>
    <pre v-if="detailsOpen && detailText" :id="detailsId" class="details">{{ detailText }}</pre>
  </section>

  <!-- Stopped by someone (board 14), or by a restart of the server: what was written stays above; this line says where it stopped, and going on is one button at its end. -->
  <div v-else-if="outcome.kind === 'stopped'" ref="root" class="run-notice stopped" data-testid="run-stopped">
    <Stop class="stop-mark" />
    <span class="stopped-text">{{ stoppedLine }}</span>
    <span class="spacer" />
    <PgButton v-if="canAct" data-testid="run-continue" @click="emit('retry')">{{ t("runNotice.continue") }}</PgButton>
  </div>
</template>

<style scoped lang="scss">
.run-notice { margin: 12px 0; min-width: 0; }

/* Retrying: the status line's own shape, then its one action. */
.retrying .line { display: flex; align-items: center; gap: 12px; min-height: 36px; }
.retrying :deep(.pg-dot) { margin-left: 3px; }
.what { flex: 1 1 auto; min-width: 0; font-size: var(--pg-font-ui); font-weight: 500; line-height: var(--pg-line-ui); }
.meta { flex: none; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); font-variant-numeric: tabular-nums; white-space: nowrap; }
.retrying .actions { display: flex; gap: 16px; margin-top: 4px; padding-left: 23px; }

.link { display: inline-flex; align-items: center; gap: 4px; height: 28px; padding: 0; border: 0; background: transparent; color: var(--el-text-color-regular); font: inherit; font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); text-decoration: underline; text-underline-offset: 3px; cursor: pointer; }
.link:hover { color: var(--el-text-color-primary); }

/* Failed: a card; only its icon and title are in the danger colour. */
.failed { max-width: var(--pg-measure); padding: 14px 16px; border: 1px solid var(--el-color-danger-light-7); border-radius: var(--pg-radius-card); background: var(--el-bg-color); }
.failed-head { display: flex; align-items: center; gap: 10px; }
.failed-head strong { font-size: var(--pg-font-ui); font-weight: 600; line-height: var(--pg-line-ui); }
.warn { flex: none; font-size: 1.125rem; color: var(--pg-danger-text); }
/* Under the title's words: 18 for the mark and 10 to the text. */
.failed-body { margin: 6px 0 0 28px; color: var(--el-text-color-regular); font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); overflow-wrap: anywhere; }
.failed-actions { display: flex; flex-wrap: wrap; align-items: center; gap: 8px; margin: 12px 0 0 28px; }
/* "额度用完，15:45 自动继续 · 取消": a fact about what happens next, in the body's ink. */
.resume-line { display: flex; flex-wrap: wrap; align-items: center; gap: 4px 8px; margin: 8px 0 0 28px; color: var(--el-text-color-primary); font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); }
.resume-mark { flex: none; color: var(--el-text-color-secondary); }
.resume-text { min-width: 0; }
.resume-failed { color: var(--pg-danger-text); }
.resume-failed .resume-mark { color: inherit; }
.spacer { flex: 1 1 auto; }
.details-toggle { height: 32px; color: var(--el-text-color-secondary); text-decoration: none; }
.details-toggle .block-glyph { font-size: 0.75rem; }
.details { margin: 10px 0 0 28px; padding: 8px 10px; max-height: 200px; overflow: auto; border-radius: var(--pg-radius-control); background: var(--el-fill-color-lighter); color: var(--el-text-color-regular); font: var(--pg-font-note) / var(--pg-line-note) var(--pg-mono); white-space: pre-wrap; overflow-wrap: anywhere; }

/* Stopped: one quiet line. */
/* Stopped: one line, 13/20 in the secondary ink — the stop mark, where it stopped, and "继续" at the far end. */
.stopped { display: flex; align-items: center; gap: 10px; min-height: 32px; color: var(--el-text-color-secondary); font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); }
.stop-mark { flex: none; width: 14px; height: 14px; }
.stopped-text { min-width: 0; }

@media (max-width: 600px) {
  .failed-body, .failed-actions, .details, .resume-line { margin-left: 0; }
  .resume-line .link { min-height: 44px; }
}
</style>
