<script setup lang="ts">
import PgBreathingDot from "@/components/base/PgBreathingDot.vue";
import { computed, onBeforeUnmount, onMounted, ref, watch } from "vue";
import { useI18n } from "vue-i18n";
import { Warning } from "@/components/icons/lineIcons";
import { compactionReduction, compactionTokens } from "@/agent/compactionPresentation";
import { announce } from "@/agent/announcer";

const props = defineProps<{
  state: "running" | "done" | "info" | "error";
  /** The threshold started it: "正在整理前面的对话", nobody asked for it. */
  auto?: boolean;
  /**
   * It started in the gap after an answer, with no message waiting on it. The
   * card then cannot promise to "carry on": nothing is held up. What is true,
   * and worth knowing, is that a message sent now starts when this is done.
   */
  idle?: boolean;
  startedAt: number;
  finishedAt?: number;
  instructions?: string;
  result?: string;
  message?: string;
  summary?: string;
  beforeTokens?: number;
  afterTokens?: number;
}>();

const { t } = useI18n();
const expanded = ref(false);
const now = ref(Date.now());
let timer: ReturnType<typeof setInterval> | undefined;
const running = computed(() => props.state === "running");
const title = computed(() => t(`agentView.compact.${props.state === "running" ? (props.auto ? "autoRunning" : "running") : props.state === "done" ? "doneTitle" : props.state === "info" ? "infoTitle" : "errorTitle"}`));
const elapsed = computed(() => {
  const end = running.value ? now.value : props.finishedAt ?? props.startedAt;
  const seconds = Math.max(0, Math.floor((end - props.startedAt) / 1000));
  return `${Math.floor(seconds / 60)}:${String(seconds % 60).padStart(2, "0")}`;
});
const reduction = computed(() => compactionReduction(props.beforeTokens ?? 0, props.afterTokens ?? 0));
const hasMetrics = computed(() => reduction.value !== null);
const beforeLabel = computed(() => compactionTokens(props.beforeTokens ?? 0));
const afterLabel = computed(() => compactionTokens(props.afterTokens ?? 0));

function syncTimer() {
  if (timer !== undefined) clearInterval(timer);
  timer = undefined;
  now.value = Date.now();
  if (running.value) timer = setInterval(() => { now.value = Date.now(); }, 1000);
}

// Said once as it happens, an error at once: starting, and how it ended with
// its one line of result. A card found already settled on opening a
// conversation is history, not news.
function say(state: typeof props.state) {
  const detail = state === "done" ? props.result : state === "running" ? "" : props.message;
  announce(detail ? `${title.value}：${detail}` : title.value, { now: state === "error" });
}
watch(() => props.state, state => {
  if (state === "done") expanded.value = false;
  syncTimer();
  say(state);
});
onMounted(() => {
  syncTimer();
  if (running.value) say("running");
});
onBeforeUnmount(() => { if (timer !== undefined) clearInterval(timer); });
</script>

<template>
  <!-- A compaction that is done is a rule across the conversation (ui-details
       26): everything above it reached the model as a summary. The summary,
       how much room it made and what it was asked to keep are one click away. -->
  <div v-if="state === 'done'" class="compaction-rule" role="group" :aria-label="title" data-testid="compaction-rule">
    <div class="rule-row">
      <span class="rule" aria-hidden="true" />
      <span class="rule-text">{{ result || t("contextUsage.compactedPlain") }}</span>
      <button v-if="summary || hasMetrics || instructions" type="button" class="rule-toggle" :aria-expanded="expanded" data-testid="compaction-summary-toggle" @click="expanded = !expanded">
        {{ t(expanded ? "contextUsage.hideSummary" : "contextUsage.viewSummary") }}
      </button>
      <span class="rule" aria-hidden="true" />
    </div>
    <Transition name="compaction-summary">
      <div v-show="expanded" class="rule-body">
        <p v-if="hasMetrics" class="rule-freed">{{ t("contextUsage.freed", { pct: reduction, before: beforeLabel, after: afterLabel }) }}</p>
        <p v-if="instructions" class="rule-focus"><span>{{ t("agentView.compact.focus") }}</span>{{ instructions }}</p>
        <div v-if="summary" class="compaction-summary">{{ summary }}</div>
      </div>
    </Transition>
  </div>
  <section v-else class="compaction-card" :class="state" role="group" :aria-label="title">
    <!-- A named group read where it stands. It was a live region with a clock
         in it, and read the whole card out when it finished; what it has to
         say is said once through the page's announcer instead (ui-details 46). -->
    <div class="compaction-head">
      <span class="compaction-mark" aria-hidden="true">
        <span v-if="running" class="compact-lines"><i /><i /><i /></span>
        <Warning v-else />
      </span>
      <div class="compaction-copy">
        <div class="compaction-title">
          <span>{{ title }}</span><PgBreathingDot v-if="running" :size="6" />
        </div>
        <div v-if="running" class="compaction-hint">{{ t(idle ? "agentView.compact.idleHint" : auto ? "agentView.compact.autoHint" : "agentView.compact.runningHint") }}</div>
        <div v-else-if="message" class="compaction-message">{{ message }}</div>
      </div>
      <span class="compaction-elapsed">{{ elapsed }}</span>
    </div>
    <div v-if="instructions" class="compaction-focus">
      <span>{{ t("agentView.compact.focus") }}</span>{{ instructions }}
    </div>
  </section>
</template>

<style scoped lang="scss">
.compaction-card {
  position: relative;
  margin: 18px 0 10px;
  overflow: hidden;
  border: 1px solid var(--el-border-color-lighter);
  border-radius: var(--pg-radius-card);
  background: var(--el-fill-color-extra-light, var(--el-fill-color-light));
  color: var(--el-text-color-primary);
  animation: compaction-enter var(--pg-dur-slow) var(--pg-ease);
}

.compaction-card.running { border-color: var(--el-color-primary-light-7, var(--el-border-color)); }
.compaction-card.error { border-color: var(--el-color-danger-light-7, var(--el-border-color)); }
.compaction-head { display: flex; align-items: flex-start; gap: 11px; padding: 13px 14px 12px; }
.compaction-mark { display: grid; place-items: center; flex: 0 0 28px; width: 28px; height: 28px; border-radius: var(--pg-radius-control); background: var(--el-color-primary-light-9, var(--el-fill-color)); color: var(--pg-accent-text); }
.compaction-mark > svg { width: 16px; height: 16px; }
.done .compaction-mark { background: var(--el-color-success-light-9, var(--el-fill-color)); color: var(--pg-success-text); }
.error .compaction-mark { background: var(--el-color-danger-light-9, var(--el-fill-color)); color: var(--pg-danger-text); }
.info .compaction-mark { background: var(--el-fill-color); color: var(--el-text-color-secondary); }
.compaction-copy { flex: 1; min-width: 0; }
.compaction-title { display: flex; align-items: center; gap: 7px; min-height: 20px; font-size: 0.8125rem; font-weight: 600; line-height: 1.5; }
.compaction-hint, .compaction-message { margin-top: 2px; color: var(--el-text-color-secondary); font-size: 0.75rem; line-height: 1.55; }
.compaction-message { white-space: pre-wrap; overflow-wrap: anywhere; }
.error .compaction-message { color: var(--pg-danger-text); }
.compaction-elapsed { flex: 0 0 auto; padding-top: 2px; color: var(--el-text-color-placeholder); font-size: var(--pg-font-note); font-variant-numeric: tabular-nums; }
.compact-lines { display: flex; flex-direction: column; align-items: center; gap: 3px; width: 17px; }
/* One thing moves while a conversation is being compacted: the breathing dot
   after the title. The title used to sweep, three dots bounced, these lines
   squeezed and a bar slid along the card's foot — four loops for one fact. */
.compact-lines i { display: block; width: 17px; height: 1.5px; border-radius: 2px; background: currentcolor; }
.compact-lines i:nth-child(2) { width: 12px; }
.compact-lines i:nth-child(3) { width: 15px; }
.compaction-focus { display: flex; gap: 7px; padding: 9px 14px 10px 53px; border-top: 1px solid var(--el-border-color-extra-light, var(--el-border-color-lighter)); color: var(--el-text-color-regular); font-size: 0.75rem; line-height: 1.55; white-space: pre-wrap; overflow-wrap: anywhere; }
.compaction-focus > span { flex: 0 0 auto; color: var(--el-text-color-placeholder); }
/* Done: a rule across the conversation, its words in the middle. */
.compaction-rule { margin: 18px 0 10px; }
.rule-row { display: flex; align-items: center; gap: 12px; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); }
.rule { flex: 1 1 24px; height: 1px; min-width: 24px; background: var(--el-border-color); }
.rule-text { flex: 0 1 auto; min-width: 0; text-align: center; }
.rule-toggle { flex: none; padding: 2px 0; border: 0; background: none; color: var(--el-text-color-primary); font: inherit; text-decoration: underline; text-underline-offset: 3px; cursor: pointer; }
.rule-toggle:hover { text-decoration-thickness: 2px; }
.rule-toggle:focus-visible { outline: 2px solid var(--el-color-primary); outline-offset: 2px; border-radius: 2px; }
.rule-body { margin-top: 10px; }
.rule-freed, .rule-focus { margin: 0 0 6px; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); }
.rule-focus > span { margin-right: 6px; color: var(--el-text-color-placeholder); }
.compaction-summary { max-height: 40vh; margin-top: 6px; padding: 11px 12px; overflow: auto; border-left: 2px solid var(--el-color-primary-light-7, var(--el-border-color)); border-radius: 0 var(--pg-radius-control) var(--pg-radius-control) 0; background: var(--el-bg-color); color: var(--el-text-color-regular); font-size: 0.75rem; line-height: 1.7; white-space: pre-wrap; overflow-wrap: anywhere; }
.compaction-summary-enter-active, .compaction-summary-leave-active { transition: opacity var(--pg-dur-mid) var(--pg-ease), transform var(--pg-dur-mid) var(--pg-ease); transform-origin: top; }
.compaction-summary-enter-from, .compaction-summary-leave-to { opacity: 0; transform: translateY(-4px); }

@keyframes compaction-enter { from { opacity: 0; transform: translateY(6px); } }

@media (max-width: 600px) {
  .compaction-focus, .compaction-summary-wrap { padding-left: 14px; }
}

@media (prefers-reduced-motion: reduce) {
  .compaction-card { animation: none; }
  .compaction-summary-enter-active, .compaction-summary-leave-active { transition: none; }
}
</style>
