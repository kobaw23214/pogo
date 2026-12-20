<script setup lang="ts">
import { computed, inject, onMounted, watch } from "vue";
import { useI18n } from "vue-i18n";
import type { TimelineCall } from "@/agent/timeline";
import { keptList, keptOf } from "@/agent/keptAsks";
import { askLater, askStepOutcome } from "@/agent/webServiceAsks";
import { formatSentTime } from "@/agent/timeText";
import { webServicesPanelKey } from "@/components/web-services/panelKey";

/**
 * What came of a request nobody could be asked about (board 60, 五种状态; 54,
 * 确认之后): a line of the conversation after the step. While it waits it says
 * so, and opens the service's panel; once its owner decided it there or above
 * the composer, it says what became of it: "后来重启了 · 11 月 27 日 09:10".
 */
const props = defineProps<{ call: TimelineCall }>();
const { t } = useI18n();
const panel = inject(webServicesPanelKey, null);

const reply = computed(() => (props.call.result?.details ?? {}) as Record<string, unknown>);
const requestId = computed(() => typeof reply.value.request_id === "string" ? reply.value.request_id : "");
const unitId = computed(() => typeof reply.value.service_id === "string" ? reply.value.service_id : "");
const list = computed(() => panel?.sessionId.value ? keptList(panel.sessionId.value) : undefined);
const kept = computed(() => list.value ? keptOf(list.value, requestId.value) : {});

/** What was asked for, named as its step is: "改配置“请假审批”". */
const what = computed(() => {
  const args = (props.call.args ?? {}) as Record<string, unknown>, action = String(args.action ?? "");
  const verb = t(`webServiceAsk.verb.${["create", "start", "stop", "restart", "activate", "rename", "configure", "secret"].includes(action) ? action : "other"}`);
  const name = typeof reply.value.name === "string" && reply.value.name ? reply.value.name : typeof args.display_name === "string" ? args.display_name : "";
  return name ? t("webServiceAsk.request.what", { verb, name }) : verb;
});
/** While it waits: "没人在场，已存成申请", "第 2 版，已存成申请". */
const waiting = computed(() => askStepOutcome(props.call)?.text ?? t("webServiceAsk.outcome.kept"));
const later = computed(() => {
  const { ask, version } = kept.value;
  const one = ask ? { kind: ask.kind, state: ask.state, reason: ask.reason, decided_at: ask.decided_at }
    : version ? { kind: "activate", state: version.state, decided_at: version.decided_at, service_version: version.service_version, service_version_label: version.service_version_label } : undefined;
  return one ? askLater(one, iso => formatSentTime(Date.parse(iso))) : undefined;
});

onMounted(() => void list.value?.load());
watch(() => (panel?.unitItems.value ?? []).find(item => item.id === unitId.value)?.unit, () => void list.value?.load());

function inPanel() {
  if (!panel) return;
  if (unitId.value) panel.reveal({ kind: "unit", id: unitId.value, tab: "overview" });
  else panel.reveal({ kind: "list" });
}
</script>

<template>
  <div class="ask-line" :class="later ? `is-${later.tone}` : 'is-kept'" data-testid="ask-outcome">
    <p class="ask-line-words">
      <svg class="ask-line-mark" viewBox="0 0 24 24" width="16" height="16" fill="none" stroke="currentColor" stroke-width="1.75" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
        <path v-if="later?.tone === 'good'" d="M5 12.5l4.5 4.5L19 7.5" />
        <rect v-else-if="later" x="7" y="7" width="10" height="10" rx="1.5" />
        <template v-else><path d="M4 13h4l1.5 2.5h5L16 13h4" /><path d="M5.5 6h13l1.5 7v5a1 1 0 0 1-1 1H5a1 1 0 0 1-1-1v-5z" /></template>
      </svg>
      <span class="ask-line-text">{{ what }}<span class="ask-line-sep"> · </span><span class="ask-line-how">{{ later ? later.text : waiting }}</span></span>
      <button v-if="!later && panel" type="button" class="ask-line-link" data-testid="ask-outcome-panel" @click="inPanel">{{ t("webServiceAsk.outcome.look") }}</button>
    </p>
  </div>
</template>

<style scoped>
/* Board 60's line after a request: 32 high, 14/22; only the mark takes a colour. */
.ask-line-words { display: flex; flex-wrap: wrap; align-items: center; gap: 0 8px; min-height: 32px; margin: 0; font-size: var(--pg-font-ui); line-height: var(--pg-line-ui); color: var(--el-text-color-primary); }
.ask-line-mark { flex: none; }
.is-kept .ask-line-mark { color: var(--pg-accent-text); }
.is-good .ask-line-mark { color: var(--pg-success-text); }
.is-plain .ask-line-mark { color: var(--el-text-color-secondary); }
.ask-line-text { min-width: 0; overflow-wrap: anywhere; }
.ask-line-sep, .ask-line-how { color: var(--el-text-color-secondary); }
.ask-line-link { flex: none; min-height: 24px; padding: 0 6px; border: 0; border-radius: var(--pg-radius-tag); background: none; color: var(--pg-accent-text); font: inherit; font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); cursor: pointer; }
.ask-line-link:hover { background: var(--el-fill-color-light); }
.ask-line-link:focus-visible { outline: 2px solid var(--el-color-primary); outline-offset: 1px; }
</style>
