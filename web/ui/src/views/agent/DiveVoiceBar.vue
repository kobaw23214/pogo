<script setup lang="ts">
import { computed, nextTick, onMounted, ref, watch } from "vue";
import type { DiveLine } from "@/agent/dive/dialogue";
import { formatSentTime } from "@/agent/timeText";
import { modelOutputRateLabel } from "@/agent/callTiming";
import { sessionIntent } from "@/agent/dive/lifecycle";
import { useAgentPageContext } from "@/agent/page/context";
import { PgButton, PgIconButton, vTip } from "@/components/base";
import DiveSpeechControls from "./DiveSpeechControls.vue";
import AnswerText from "@/components/AnswerText.vue";
import ComputerControlBar from "./ComputerControlBar.vue";
import DesktopPreview from "./DesktopPreview.vue";
import { instructionLimit, validInstruction } from "@/agent/page/useComputer";
import { Pause, Play, Microphone, MicrophoneOff, Send, Speaker, SpeakerOff, ChevronDown, Monitor } from "@/components/icons/lineIcons";

const { t, dive, computer, busy, sending, studioAgentId, locale } = useAgentPageContext();
const { phase, target, percent, lines, notice, sessionError, listening, playbackState, voiceEnabled, speakingNow, interrupted } = dive;
const preview = ref(false);
watch(target, () => { preview.value = false; }, { flush: "sync" });
const log = ref<HTMLElement>();
const draft = ref("");
const sendingText = ref(false);
const standby = computed(() => dive.standby?.value === true);
const change = computed(() => dive.windowChange?.value);
const phaseLabel = computed(() => t(standby.value ? "dive.standby" : "dive." + phase.value));
const audioReady = computed(() => listening.value || standby.value || phase.value === "muted");
const canTalk = computed(() => !!computer.state.value && !["unconfirmed", "stopping"].includes(computer.state.value));
const placeholder = computed(() => t(canTalk.value ? "dive.talk" : "dive.text"));
const playbackLabel = computed(() => {
  if (!voiceEnabled.value) return "dive.voiceOff";
  if (speakingNow.value) return listening.value ? "dive.talkingLive" : "dive.talking";
  if (playbackState.value === "loading") return "dive.voiceLoading";
  if (playbackState.value === "unavailable") return "dive.voiceUnavailable";
  if (playbackState.value === "error") return "dive.voiceError";
  return interrupted.value ? "dive.interrupted" : "dive.voice";
});
const ready = computed(() => ((canTalk.value || (!computer.state.value && !busy.value && !sending.value)) && !sendingText.value &&
  (phase.value === "listening" || phase.value === "muted")) || sessionIntent(draft.value, !!computer.state.value) === "exit");
const valid = computed(() => validInstruction(draft.value.trim()) && !draft.value.trimStart().startsWith("/"));
const hint = computed(() => {
  if (standby.value) return notice.value === "dive.pauseFailed" ? notice.value : "";
  if (draft.value.trim() && !valid.value) return "dive.invalid";
  if (notice.value === "dive.interrupted" && playbackLabel.value === notice.value) return "";
  // The control row already shows these states, including a pending pause.
  if (computer.state.value && ["dive.sending", "dive.sent", "computer.paused", "computer.resumed"].includes(notice.value)) return "";
  if (notice.value && notice.value !== "dive.ended") return notice.value;
  return lines.value.length && !computer.state.value && listening.value && !speakingNow.value ? "dive.next" : "";
});
function refreshPage() {
  if (!busy.value && !sending.value && !computer.state.value) window.location.reload();
}
function interruptReply() {
  if (speakingNow.value) dive.silence();
}
async function send() {
  if (!ready.value || !valid.value) return;
  sendingText.value = true;
  const value = draft.value;
  try {
    if (await dive.typeTask(value) && draft.value === value) draft.value = "";
  } finally { sendingText.value = false; }
}
function onKey(event: KeyboardEvent) {
  if (event.isComposing || event.repeat || event.keyCode === 229 || event.key !== "Enter") return;
  event.preventDefault();
  void send();
}
const lastUser = computed(() => [...lines.value].reverse().find(r => r.role === "user"));
const lastReply = computed(() => [...lines.value].reverse().find(r => r.role === "assistant"));
const following = ref(true);
const pageSize = 30;
const visibleCount = ref(pageSize);
const history = computed(() => dive.history?.value ?? []);
const earlier = computed(() => history.value.slice(-visibleCount.value));
const displayed = computed(() => earlier.value.length ? [...earlier.value, ...lines.value] : lines.value);

function messageMeta(row: DiveLine) {
  const language = locale?.value ?? "zh-CN";
  const time = row.ts ? formatSentTime(row.ts, Date.now(), language) : "";
  return [time, modelOutputRateLabel(row.call, language)].filter(Boolean).join(" · ");
}

async function showEarlier() {
  const el = log.value;
  if (!el) return;
  const first = el.querySelector(".message");
  const top = first?.getBoundingClientRect().top;
  following.value = false;
  visibleCount.value += pageSize;
  await nextTick();
  if (first && top !== undefined) el.scrollTop += first.getBoundingClientRect().top - top;
  trackScroll();
}

function trackScroll() {
  const el = log.value;
  if (el) following.value = el.scrollHeight - el.scrollTop - el.clientHeight <= 16;
}
function follow() {
  if (log.value && following.value) log.value.scrollTop = log.value.scrollHeight;
}
onMounted(follow);
// Wrapping can grow an existing reply without adding a new stream event.
// Stay at the bottom across width changes unless the reader scrolled back.
watch(log, (el, _, onCleanup) => {
  if (!el || typeof ResizeObserver === "undefined") return;
  const observer = new ResizeObserver(follow);
  observer.observe(el);
  onCleanup(() => observer.disconnect());
}, { flush: "post" });
watch(displayed, follow, { flush: "post" });
</script>

<template>
  <section v-if="target" class="voice-panel" data-testid="dive-bar" :aria-label="t('dive.mode')">
    <header>
    <div class="top">
      <span class="wave" :class="{ speaking: phase === 'speaking', idle: !listening }" aria-hidden="true"><i /><i /><i /><i /><i /></span>
      <div class="identity">
        <div class="line">
          <strong>{{ t('dive.mode') }}</strong>
          <span v-if="!sessionError" class="phase" role="status" data-testid="dive-phase">
            {{ phaseLabel }}<template v-if="phase === 'loading'"> {{ percent }}%</template>
          </span>
        </div>
        <div class="detail">
          <bdi v-tip="target.name">{{ target.name }}</bdi>
          <bdi v-tip="target.vision_model || target.model">{{ target.vision_model || target.model }}</bdi>
          <span data-testid="computer-active-desktop" v-tip="t('computer.fullDesktopScope', { model: target.vision_model || target.model })">{{ t("computer.fullDesktop") }}</span>
        </div>
      </div>
      <div v-if="audioReady && !standby" class="playback" :class="{ talking: speakingNow }">
        <span role="status" data-testid="dive-playback">{{ t(playbackLabel) }}</span>
        <PgButton v-if="speakingNow || dive.answering?.value" size="sm" data-testid="dive-interrupt" @click="dive.interrupt">
          {{ t("dive.interrupt") }}
        </PgButton>
      </div>
      <div class="tools">
        <PgButton size="sm" data-testid="dive-screen-preview" :aria-pressed="preview" :variant="preview ? 'solid' : 'outline'"
          :title="t(target.previewCapable ? 'desktopPreview.note' : 'desktopPreview.upgrade')" @click="preview = !preview">
          <template #icon><Monitor /></template>{{ t("desktopPreview.title") }}
        </PgButton>
        <template v-if="audioReady">
          <PgButton v-if="standby" size="sm" data-testid="dive-wake" @click="dive.wake">
            <template #icon><Play /></template>{{ t("dive.wake") }}
          </PgButton>
          <PgIconButton v-else :label="t('dive.hold')" data-testid="dive-hold" @click="dive.pauseDialogue">
            <Pause />
          </PgIconButton>
          <PgIconButton v-if="!standby" :label="t('dive.voice')" :tip="t(voiceEnabled ? 'dive.disableVoice' : 'dive.enableVoice')"
            :aria-pressed="voiceEnabled" data-testid="dive-voice" @click="dive.toggleVoice">
            <Speaker v-if="voiceEnabled" /><SpeakerOff v-else />
          </PgIconButton>
          <PgIconButton :label="t(phase === 'muted' ? 'dive.unmute' : 'dive.mute')"
            :aria-pressed="phase === 'muted'" data-testid="dive-mute" @click="dive.mute">
            <MicrophoneOff v-if="phase === 'muted'" /><Microphone v-else />
          </PgIconButton>
        </template>
        <PgButton v-if="sessionError === 'dive.components'" size="sm" data-testid="dive-refresh"
          :disabled="busy || sending || !!computer.state.value" @click="refreshPage">
          {{ t("dive.refresh") }}
        </PgButton>
        <PgButton v-else-if="sessionError && sessionError !== 'dive.insecure'" size="sm" :disabled="busy || sending || !!computer.state.value" @click="dive.start(target)">
          {{ t("dive.retry") }}
        </PgButton>
        <PgButton size="sm" data-testid="dive-exit" @click="dive.exit">{{ t("dive.exit") }}</PgButton>
      </div>
    </div>
    <p v-if="standby" role="status" class="standby-guide" data-testid="dive-standby-guide">
      {{ t(phase === "muted" ? "dive.standbyMuted" : "dive.standbyGuide") }}
    </p>
    <DiveSpeechControls v-else-if="audioReady && dive.speech" live />
    </header>
    <div class="workspace" :class="{ viewing: preview }">
    <DesktopPreview v-if="preview" :device="target.device" :agent="studioAgentId" :capable="target.previewCapable === true" @close="preview = false" />
    <div class="transcript">
    <div ref="log" class="dialogue" role="log" :aria-label="t('dive.dialogue')" tabindex="0"
      data-testid="dive-dialogue" @scroll.passive="trackScroll">
      <PgButton v-if="earlier.length < history.length" variant="text" size="sm" class="earlier"
        data-testid="dive-earlier" @click="showEarlier">{{ t("dive.earlier") }}</PgButton>
      <div v-if="!displayed.length && !sessionError" class="empty">
        <strong>{{ phaseLabel }}</strong>
        <progress v-if="phase === 'loading'" :value="percent" max="100" :aria-label="t('dive.loading')" />
        <p v-if="!standby && (listening || phase === 'muted')">{{ t(phase === 'muted' ? "dive.text" : "dive.hint") }}</p>
      </div>
      <template v-for="(row, index) in displayed" :key="row.id">
      <div class="message" :class="row.role" :data-history="index < earlier.length || undefined">
        <span class="pg-sr-only">{{ t(row.role === "user" ? "dive.you" : "dive.agent") }}</span>
        <div v-if="row.role === 'assistant'" dir="auto" class="bubble" :data-discussion="row.discussion || undefined"
          :class="{ partial: row.partial }" :data-testid="row === lastReply ? 'dive-reply' : undefined">
          <span v-if="row.failed && !row.discussion" class="lane error" data-testid="dive-failure">{{ t("runNotice.failedTitle") }}</span>
          <span v-else-if="row.discussion" class="lane" :class="{ error: row.failed }">{{ t(row.partial ? "dive.answering" : "dive.discussion") }}</span>
          <AnswerText v-if="row.text" :source="row.text" :streaming="row.partial" passive />
        </div>
        <p v-else dir="auto" class="bubble" :class="{ partial: row.partial }"
          :data-testid="row === lastUser ? 'dive-caption' : undefined">{{ row.text }}</p>
        <small v-if="!row.partial && (row.ts || row.call)" class="line-meta">{{ messageMeta(row) }}</small>
      </div>
      <div v-if="index + 1 === earlier.length" class="boundary" data-testid="dive-boundary">
        {{ t("dive.boundary") }}
      </div>
      </template>
    </div>
    <PgIconButton v-if="!following" class="latest" :label="t('dive.latest')" @click="following = true; follow()"><ChevronDown /></PgIconButton>
    </div>
    </div>
    <div class="footer">
      <p v-if="sessionError" class="error" role="alert">{{ t(sessionError) }}</p>
      <p v-else-if="hint" class="meta" role="status" data-testid="dive-hint">{{ t(hint) }}</p>
      <ComputerControlBar v-if="computer.state.value" inline :hold-for-choice="!!change" @edited="dive.recordEdit" @silence="dive.silence" />
      <section v-if="change" class="window-choice" data-testid="dive-window-choice">
        <p role="status">{{ t('diveWindows.' + (change.stage === "paused" && !change.options.length ? "halt" : change.stage)) }}</p>
        <div>
          <template v-if="change.stage === 'paused' || change.stage === 'choose'">
            <PgButton v-for="option in change.options" :key="option" size="sm" :data-testid="'dive-window-' + option"
              :disabled="phase === 'speaking'" @click="dive.confirmWindowChange(option)">
              {{ t('diveWindows.' + option) }}
            </PgButton>
          </template>
          <PgButton size="sm" variant="text" data-testid="dive-window-cancel" @click="dive.cancelWindowChange">
            {{ t('common.cancel') }}
          </PgButton>
        </div>
      </section>
      <div v-if="!sessionError && !standby && (!computer.state.value || canTalk)" class="compose" :class="{ alongside: canTalk }">
        <input v-model="draft" type="text" :maxlength="instructionLimit" autocomplete="off" :aria-label="placeholder"
          :placeholder="placeholder" data-testid="dive-instruction" @input="interruptReply" @keydown.stop="onKey" />
        <PgIconButton :label="t('common.send')" :disabled="!ready || !valid" data-testid="dive-send" @click="send"><Send /></PgIconButton>
      </div>
    </div>
  </section>
</template>

<style scoped>
.voice-panel {
  position: relative;
  container-type: inline-size;
  background: var(--el-bg-color-overlay);
  box-sizing: border-box;
  width: 100%;
  height: 100%;
  min-width: 0;
  min-height: 0;
  display: grid;
  grid-template-rows: auto minmax(0, 1fr) auto;
  grid-template-columns: minmax(0, 1fr);
  color: var(--el-text-color-primary);
  font-size: var(--pg-font-ui);
}
header { max-height: 48dvh; overflow: auto; }
.top { padding: 14px 18px; border-bottom: 1px solid var(--el-border-color-lighter); }
.standby-guide { padding: 10px 18px; color: var(--el-text-color-regular); background: var(--el-fill-color-lighter); }
.tools, .playback { display: flex; align-items: center; gap: 4px; }
.tools .pg-btn { margin-inline-start: 6px; }
.playback {
  color: var(--el-text-color-regular);
  font-size: var(--pg-font-aux);
  max-width: 44%;
  min-height: 1.75rem;
  gap: 10px;
  overflow-wrap: anywhere;
}
.playback.talking { color: var(--pg-accent-text); }
.playback.talking + .tools .pg-iconbtn:first-child { color: var(--pg-accent-text); }
.workspace { display: grid; min-height: 0; grid-template: minmax(0, 1fr) / minmax(0, 1fr); }
.workspace.viewing { grid-template-columns: minmax(0, 3fr) minmax(19rem, 2fr); }
.workspace .desktop-preview { border-inline-end: 1px solid var(--el-border-color-lighter); }
.transcript { position: relative; min-width: 0; min-height: 0; }
.viewing .dialogue { padding: 14px; scrollbar-gutter: auto; }
.viewing .bubble { max-width: 96%; overflow-wrap: anywhere; }
@container (max-width: 48rem) {
  .workspace.viewing { grid-template: minmax(0, 47fr) minmax(0, 53fr) / minmax(0, 1fr); }
  .workspace .desktop-preview { border-inline-end: 0; border-bottom: 1px solid var(--el-border-color-lighter); }
}
.footer { padding: 12px 18px max(12px, env(safe-area-inset-bottom)); overflow: auto; max-height: 42dvh; border-top: 1px solid var(--el-border-color-lighter); }
.compose { display: flex; align-items: center; gap: 8px; }
.window-choice { padding: 10px 12px; margin-block: 8px; border-radius: var(--pg-radius-control); background: var(--el-fill-color); }
.window-choice p { font-size: var(--pg-font-aux); }
.window-choice > div { display: flex; flex-wrap: wrap; gap: 6px; margin-top: 6px; }
.window-choice .pg-btn { margin: 0; white-space: normal; min-height: 28px; height: auto; }
.lane { display: block; color: var(--pg-accent-text); font-size: var(--pg-font-aux); margin-bottom: 3px; }
.compose.alongside { border-top: 1px solid var(--el-border-color-lighter); margin-top: 8px; padding-top: 8px; }
.compose input {
  min-width: 0;
  flex: 1;
  color: var(--el-text-color-primary);
  background: transparent;
  padding: 7px 4px;
  border: 0;
  font: inherit;
}
.compose input:focus-visible { outline: 2px solid var(--pg-accent-text); border-radius: var(--pg-radius-control); }
.compose input::placeholder { color: var(--el-text-color-secondary); }
.compose .pg-iconbtn:not(:disabled) { background: var(--el-text-color-primary); color: var(--el-bg-color); border-radius: 50%; }
.latest { position: absolute; inset-block-end: 12px; left: 50%; transform: translateX(-50%); box-shadow: var(--el-box-shadow); background: var(--el-bg-color-overlay); border-radius: 50%; }
.empty { margin: auto; text-align: center; color: var(--el-text-color-regular); padding: 10px; }
.empty strong { display: block; font-size: 1.25rem; line-height: 1.5; color: var(--el-text-color-primary); }
.empty p, .empty progress { margin-top: 8px; }
.empty progress { width: min(15rem, 70%); }
.meta:not(:last-child), .error:not(:last-child) { margin-bottom: 8px; }
.top, .line, .wave { display: flex; align-items: center; gap: 10px; }
.line { flex-wrap: wrap; row-gap: 2px; }
.identity { min-width: 0; flex: 1; }
.phase, .detail, .meta { color: var(--el-text-color-regular); font-size: var(--pg-font-aux); }
.detail { display: flex; align-items: center; gap: 7px; min-width: 0; margin-top: 3px; }
.detail bdi { white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }
.detail bdi + bdi { padding-inline-start: 7px; border-inline-start: 1px solid var(--el-border-color); }
.detail span { white-space: nowrap; color: var(--pg-warning-text); }
.phase { color: var(--pg-accent-text); }
.wave { background: var(--el-color-primary-light-9); width: 36px; height: 36px; flex: none; border-radius: 50%; gap: 2px; justify-content: center; }
.wave i { width: 2px; height: 6px; border-radius: 2px; background: var(--pg-accent-text); }
.wave i:nth-child(2n) { height: 12px; }
.wave i:nth-child(3) { height: 18px; }
.wave.idle { filter: grayscale(1); opacity: 0.6; }
progress { width: 100%; height: 5px; border: 0; accent-color: var(--pg-accent-text); }
p { margin: 0; overflow-wrap: anywhere; line-height: 1.5; }
.dialogue {
  /* Keep absolute speaker labels inside the scrolling transcript. */
  position: relative;
  box-sizing: border-box;
  display: flex;
  flex-direction: column;
  gap: 14px;
  height: 100%;
  overflow-y: auto;
  overscroll-behavior: contain;
  padding: 20px;
  scrollbar-gutter: stable both-edges;
}
.earlier { align-self: center; flex-shrink: 0; }
.boundary { display: flex; align-items: center; gap: 12px; color: var(--el-text-color-secondary); font-size: var(--pg-font-aux); }
.boundary::before, .boundary::after { content: ""; flex: 1; height: 1px; background: var(--el-border-color-lighter); }
.message { display: flex; flex-direction: column; align-items: flex-start; flex-shrink: 0; min-width: 0; gap: 4px; }
.message.user { align-items: flex-end; }
.line-meta { margin-inline: 5px; color: var(--el-text-color-secondary); font-size: 0.75rem; font-variant-numeric: tabular-nums; }
.bubble {
  box-sizing: border-box;
  max-width: min(88%, 52rem);
  white-space: pre-wrap;
  border-radius: var(--pg-radius-bubble);
  border: 1px solid rgb(128 137 152 / 24%);
  padding: 10px 15px;
  font-size: var(--pg-font-ui);
  line-height: var(--pg-line-ui);
  user-select: text;
}
.user .bubble { background: var(--el-fill-color); color: var(--el-text-color-primary); border-end-end-radius: var(--pg-radius-tag); }
.assistant .bubble { background: var(--el-bg-color); color: var(--el-text-color-primary); border-end-start-radius: var(--pg-radius-tag); }
.assistant .bubble { min-width: 0; white-space: normal; overflow-wrap: anywhere; }
.assistant .answer { margin: 0; font: inherit; }
.assistant .answer :deep(p) { margin-block: 0.45em; }
.assistant .answer :deep(ul), .assistant .answer :deep(ol) { margin-block: 0.5em; padding-inline-start: 1.4em; }
.assistant .answer :deep(> :first-child) { margin-top: 0; }
.assistant .answer :deep(> :last-child) { margin-bottom: 0; }
.bubble.partial::after {
  content: "";
  display: inline-block;
  width: 2px;
  height: 1em;
  vertical-align: text-bottom;
  margin-inline-start: 3px;
  background: currentColor;
  opacity: 0.65;
}
@media (prefers-reduced-motion: no-preference) {
  .bubble.partial::after { animation: var(--pg-breathe); }
}
.error { color: var(--pg-danger-text); }
@media (prefers-reduced-motion: no-preference) {
  .speaking i { animation: var(--pg-breathe); }
}
@container (max-width: 48rem) {
  .top { flex-wrap: wrap; gap: 5px; padding: 10px; }
  .playback { order: 1; flex-basis: 100%; max-width: 100%; justify-content: space-between; }
  .playback .pg-btn { max-width: 58%; white-space: normal; height: auto; min-height: 1.75rem; }
  .tools { gap: 0; margin-inline-start: auto; flex-wrap: wrap; }
  .identity { min-width: 4.5rem; overflow-wrap: anywhere; }
  .detail { flex-wrap: wrap; gap: 4px; }
  .detail bdi { flex: 1; }
  .dialogue { padding: 14px 10px; scrollbar-gutter: auto; }
  .footer { padding: 10px 10px max(10px, env(safe-area-inset-bottom)); max-height: 46dvh; }
  .lane { display: block; color: var(--pg-accent-text); font-size: var(--pg-font-aux); margin-bottom: 3px; }
.compose.alongside { border-top: 1px solid var(--el-border-color-lighter); margin-top: 8px; padding-top: 8px; }
.compose input { font-size: 1rem; }
  .wave { width: 26px; height: 26px; }
}
@container (max-width: 24rem) {
  .top { display: grid; grid-template-columns: minmax(0, 1fr); }
  .wave { display: none; }
  .identity { display: contents; }
  .line { grid-area: 1 / 1; }
  .tools { grid-area: 3 / 1; margin-inline-start: 0; }
  .detail { grid-area: 2 / 1 / 3 / -1; margin: 0; }
  .playback { grid-area: 4 / 1; }
}
</style>
