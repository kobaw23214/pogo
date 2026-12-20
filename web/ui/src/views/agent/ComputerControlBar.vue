<script setup lang="ts">
import { computed, nextTick, ref, watch } from "vue";
import { useAgentPageContext } from "@/agent/page/context";
import { instructionLimit, validInstruction } from "@/agent/page/useComputer";
import { computerLabel } from "@/agent/computers";
import { PgBreathingDot, PgButton, PgIconButton, vTip } from "@/components/base";
import { Check, ChevronDown, ChevronUp, Close, Edit, Monitor, Pause, Play, Stop } from "@/components/icons/lineIcons";

const props = defineProps<{ inline?: boolean; holdForChoice?: boolean }>();
const emit = defineEmits<{ edited: [text: string]; silence: [] }>();
const { t, computer } = useAgentPageContext();
const { choice, state, progress, awaiting, canPause, canEdit, paused } = computer;
const bottom = ref(false);
const editing = ref(false);
const draft = ref("");
const input = ref<HTMLInputElement>();
const length = computed(() => [...draft.value].length);
const canApply = computed(() => !props.holdForChoice && paused.value && canEdit.value && validInstruction(draft.value));
const status = computed(() => {
  if (awaiting.value === "pause") return "pausing";
  if (awaiting.value === "resume") return "resuming";
  return state.value;
});
const pausedOrWaiting = computed(() => status.value === "pausing" || status.value === "paused");
const changed = ref(false);
const continueOnApply = ref(false);
const realtime = computed(() => progress.value?.realtime);
const receiver = computed(() => realtime.value?.vision_model || choice.value?.vision_model || choice.value?.model);
const meanDecisionMs = computed(() => {
  const { decisions, decision_ms } = realtime.value ?? {};
  if (decisions && decisions > 0 && decision_ms !== undefined && decision_ms >= 0) return Math.round(decision_ms / decisions);
});
const lastAction = computed(() => progress.value?.last_action);
const uncertain = computed(() => lastAction.value === "unknown" || lastAction.value === "dispatched");
// Never infer completion from the number of actions or the last receipt
// alone. The host explicitly confirms the end of a sequence and read-only mode.
const execution = computed(() => {
  const live = realtime.value;
  const ms = live?.execution_ms;
  if (status.value !== "active" || !choice.value?.realtime || progress.value?.reason || lastAction.value !== "verified" ||
      live?.reporting !== true || typeof ms !== "number" || !Number.isSafeInteger(ms) || ms <= 0) return;
  if (live.phase === "observe") return { ms, label: "computer.checkingView" };
  if (live.phase === "decide" || live.phase === "review") return { ms, label: "computer.preparingReply" };
});

watch(state, now => {
  if (now === "pausing" || now === "paused") return;
  changed.value = false;
  cancelEdit();
});
watch(() => props.holdForChoice, held => {
  if (!held) return;
  continueOnApply.value = false;
  editing.value = false;
  draft.value = "";
});

function cancelEdit() {
  if (awaiting.value === "steer") return;
  draft.value = "";
  editing.value = false;
}

async function beginEdit() {
  if (editing.value || !canEdit.value) return;
  emit("silence");
  continueOnApply.value = !!choice.value?.realtime && canPause.value;
  editing.value = true;
  if (canPause.value && !await computer.pause()) {
    cancelEdit();
    return;
  }
  await nextTick();
  input.value?.focus();
}

async function apply() {
  if (!canApply.value || !editing.value) return;
  emit("silence");
  const text = draft.value;
  if (await computer.steer(text)) {
    emit("edited", text);
    changed.value = true;
    cancelEdit();
    if (!props.holdForChoice && continueOnApply.value && paused.value && !uncertain.value) await computer.resume();
  }
}

function onKey(event: KeyboardEvent) {
  if (event.isComposing || event.keyCode === 229 || event.repeat) return;
  if (event.key === "Escape") cancelEdit();
  if (event.key === "Enter") {
    event.preventDefault();
    void apply();
  }
}
</script>

<template>
  <Teleport to="body" :disabled="inline">
    <section v-if="choice && status" class="control-bar" :class="{ inline, bottom, waiting: pausedOrWaiting }"
      data-testid="computer-bar" :aria-label="t('computer.toolbar')">
      <div class="toolbar-row">
        <div class="device">
          <span v-if="!inline" class="device-icon"><Monitor aria-hidden="true" /></span>
          <div class="identity">
            <bdi v-if="!inline" v-tip="computerLabel(choice)">{{ computerLabel(choice) }}</bdi>
            <div class="status" role="status">
              <PgBreathingDot v-if="status !== 'paused' && status !== 'unconfirmed'" :size="6"
                :tone="status === 'active' ? 'accent' : 'muted'" />
              <span v-if="!inline && progress?.realtime" data-testid="computer-frames">{{ t("computer.frameVersion", { n: progress.realtime.latest }) }}</span>
              <span v-if="execution" data-testid="computer-reporting">{{ t(execution.label) }}</span>
              <span v-else :class="{ warn: status === 'unconfirmed' }">{{ t('computer.' + status) }}</span>
              <span v-if="inline && progress?.realtime" data-testid="computer-frames">{{ t("computer.frameVersion", { n: progress.realtime.latest }) }}</span>
            </div>
          </div>
          <PgIconButton v-if="!inline && status !== 'unconfirmed'" :size="28" :label="t(bottom ? 'computer.toTop' : 'computer.toBottom')"
            @click="bottom = !bottom">
            <ChevronUp v-if="bottom" /><ChevronDown v-else />
          </PgIconButton>
        </div>
        <div class="controls" :class="{ 'edit-active': inline && editing }">
          <template v-if="!holdForChoice && progress?.revision && status !== 'stopping' && status !== 'unconfirmed' && !(inline && editing)">
            <PgButton v-if="status === 'paused' || status === 'resuming'" :disabled="!paused || editing || uncertain"
              :loading="status === 'resuming'" data-testid="computer-resume" @click="emit('silence'); computer.resume()">
              <template #icon><Play /></template>{{ t("computer.resume") }}
            </PgButton>
            <PgButton v-else :disabled="!canPause" :loading="status === 'pausing'" data-testid="computer-pause" @click="emit('silence'); computer.pause()">
              <template #icon><Pause /></template>{{ t("computer.pause") }}
            </PgButton>
            <PgButton :disabled="editing || !canEdit || uncertain" :aria-expanded="editing"
              data-testid="computer-edit" @click="beginEdit">
              <template #icon><Edit /></template>{{ t("computer.edit") }}
            </PgButton>
          </template>
          <PgButton danger :loading="status === 'stopping'" data-testid="computer-stop" @click="emit('silence'); computer.stop()">
            <template #icon><Stop /></template>{{ t("computer.stop") }}
          </PgButton>
          <PgIconButton v-if="status === 'unconfirmed'" :label="t('common.close')" @click="computer.dismissUnconfirmed"><Close /></PgIconButton>
        </div>
      </div>
      <div :class="inline ? 'inline-stop' : 'detail'" data-testid="computer-emergency-stop" v-tip="t('computer.stopGuide')">
        <p>{{ t("computer.emergencyStop") }}</p>
      </div>
      <div v-if="choice.realtime && !(inline && editing)" class="vision-summary" data-testid="computer-vision-summary">
        <bdi v-if="!inline" v-tip="receiver">{{ receiver }}</bdi>
        <span v-if="execution" class="execution" data-testid="computer-execution-ms">{{ t("computer.executionMs", { ms: execution.ms }) }}</span>
        <span v-if="!inline && (realtime?.full_desktop || choice.full_desktop)" data-testid="computer-active-desktop" class="warn"
          v-tip="t('computer.fullDesktopScope', { model: receiver })">{{ t("computer.fullDesktop") }}</span>
        <span v-else-if="realtime?.desktop_overview || choice.desktop_overview" data-testid="computer-active-overview" class="warn"
          v-tip="t('computer.desktopOverviewScope', { model: receiver })">{{ t("computer.desktopOverview") }}</span>
        <span v-if="realtime?.samples">{{ t("computer.samples", { n: realtime.samples }) }}</span>
        <span v-if="meanDecisionMs !== undefined">{{ t("computer.averageMs", { ms: meanDecisionMs }) }}</span>
      </div>
      <div v-if="choice.apps" class="app-scope" data-testid="computer-apps" role="status">
        <span>{{ t("computer.crossApp") }}</span>
        <bdi v-for="name in choice.apps" :key="name" :aria-current="progress?.realtime?.active_app === name || undefined">
          {{ name }}<span v-if="progress?.realtime?.active_app === name"> · {{ t("computer.foreground") }}</span>
        </bdi>
      </div>
      <div v-if="pausedOrWaiting" class="detail">
        <p v-if="lastAction && (!inline || !editing || uncertain) && !(progress?.reason && lastAction === 'verified')" :class="{ warn: uncertain }" role="status">
          {{ t(uncertain ? "computer.uncertain" : lastAction === "verified" ? "computer.verified" : "computer.skipped") }}
        </p>
        <div v-if="editing && !uncertain" class="editor">
          <input ref="input" v-model="draft" type="text" autocomplete="off" spellcheck="false" data-testid="computer-instruction"
            :aria-label="t('computer.instruction')" :placeholder="t('computer.instruction')"
            :aria-invalid="!!draft && !validInstruction(draft)" :readonly="awaiting === 'steer'" @keydown.stop="onKey" />
          <div class="editor-actions">
            <span :class="{ warn: length > instructionLimit }">{{ length }} / {{ instructionLimit }}</span>
            <PgButton variant="text" :disabled="awaiting === 'steer'" @click="cancelEdit">{{ t("common.cancel") }}</PgButton>
            <PgButton variant="solid" :loading="awaiting === 'steer'" :disabled="!canApply"
              data-testid="computer-apply" @click="apply">
              <template #icon><Check /></template>{{ t(continueOnApply ? "computer.applyResume" : "computer.apply") }}
            </PgButton>
          </div>
        </div>
        <p v-else-if="changed && !uncertain" class="changed" role="status">{{ t("computer.changed") }}</p>
        <p v-else-if="status === 'pausing'">{{ t("computer.draining") }}</p>
      </div>
    </section>
  </Teleport>
</template>

<style scoped>
.control-bar {
  position: fixed;
  inset-block-start: max(60px, env(safe-area-inset-top));
  left: 50%;
  transform: translateX(-50%);
  z-index: calc(var(--pg-z-popup) - 1);
  box-sizing: border-box;
  width: min(37rem, calc(100vw - 24px));
  max-height: calc(100dvh - 84px);
  overflow-y: auto;
  overscroll-behavior: contain;
  border: 1px solid var(--el-border-color);
  border-radius: var(--pg-radius-bubble);
  background: var(--el-bg-color-overlay);
  color: var(--el-text-color-primary);
  box-shadow: var(--el-box-shadow);
  padding: 10px 12px;
  font-size: var(--pg-font-ui);
  line-height: 1.5;
}
.control-bar.inline {
  position: static;
  transform: none;
  z-index: auto;
  width: auto;
  max-height: none;
  border: none;
  padding: 0;
  background: none;
  box-shadow: none;
  border-radius: 0;
  overflow: visible;
}
.inline .status { font-size: var(--pg-font-ui); }
.inline .status [data-testid="computer-frames"] { color: var(--el-text-color-secondary); font-size: var(--pg-font-aux); }
.inline .device { flex-basis: auto; }
.inline .controls.edit-active { width: auto; }
.inline .toolbar-row { margin-bottom: 4px; }
.inline .vision-summary { display: inline-flex; margin-inline-start: 6px; }
.inline .vision-summary:empty { display: none; }
.inline-stop, .inline-stop p {
  display: inline;
  color: var(--el-text-color-regular);
  font-size: var(--pg-font-aux);
}
.inline-stop p { margin: 0; }
.control-bar.bottom { inset-block: auto max(14px, env(safe-area-inset-bottom)); }
.toolbar-row, .controls, .device, .status, .editor-actions { display: flex; align-items: center; flex-wrap: wrap; gap: 8px; }
.toolbar-row { justify-content: space-between; gap: 10px 16px; }
.device { min-width: 0; flex: 1 1 12rem; flex-wrap: nowrap; gap: 10px; }
.device-icon {
  display: grid;
  flex: none;
  place-items: center;
  width: 36px;
  height: 36px;
  border-radius: var(--pg-radius-control);
  background: var(--el-color-primary-light-9);
  color: var(--pg-accent-text);
}
.device-icon svg { width: 20px; height: 20px; }
.waiting .device-icon { background: var(--el-color-warning-light-9); color: var(--pg-warning-text); }
.identity { flex: 1; min-width: 0; }
.identity bdi { display: block; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; font-weight: 600; }
.status, .detail { color: var(--el-text-color-regular); font-size: var(--pg-font-aux); }
.status { gap: 5px; }
.controls { margin-inline-start: auto; }
.app-scope, .vision-summary { display: flex; flex-wrap: wrap; gap: 4px 8px; align-items: center; margin-top: 8px; font-size: var(--pg-font-aux); color: var(--el-text-color-regular); }
.vision-summary { font-variant-numeric: tabular-nums; }
.vision-summary .execution { color: var(--pg-accent-text); font-weight: 600; overflow-wrap: anywhere; }
.vision-summary bdi { color: var(--pg-accent-text); max-width: 100%; overflow: hidden; white-space: nowrap; text-overflow: ellipsis; }
.vision-summary span { padding-inline: 6px; border-inline-start: 1px solid var(--el-border-color); }
.app-scope bdi { overflow-wrap: anywhere; padding: 2px 6px; border-radius: var(--pg-radius-control); background: var(--el-fill-color-light); }
.app-scope bdi[aria-current] { color: var(--pg-accent-text); background: var(--el-color-primary-light-9); font-weight: 600; }
.detail:not(:empty) { border-top: 1px solid var(--el-border-color-lighter); margin-top: 10px; padding-top: 10px; }
.detail p { margin: 0; overflow-wrap: anywhere; }
.detail p + p { margin-top: 4px; }
.changed { color: var(--pg-success-text); }
.warn { color: var(--pg-danger-text); }
.editor { display: grid; gap: 8px; }
p + .editor { margin-top: 8px; }
input {
  box-sizing: border-box;
  width: 100%;
  min-width: 0;
  padding: 8px 10px;
  border-radius: var(--pg-radius-control);
  border: 1px solid var(--el-border-color);
  color: var(--el-text-color-primary);
  background: var(--el-bg-color);
  font: inherit;
  font-size: var(--pg-font-ui);
}
input:focus { outline: 2px solid var(--el-color-primary); outline-offset: -1px; }
input[aria-invalid="true"] { border-color: var(--el-color-danger); }
.editor-actions { justify-content: flex-end; gap: 8px 14px; }
.editor-actions span { margin-inline-end: auto; font-variant-numeric: tabular-nums; }
@media(max-width: 560px) {
  .controls { width: 100%; }
  .controls :deep(.pg-btn) { flex: 1 0 auto; height: 40px; }
  input { font-size: 1rem; }
}
</style>
