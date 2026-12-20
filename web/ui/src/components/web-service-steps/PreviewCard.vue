<script setup lang="ts">
import { computed, inject, ref } from "vue";
import { useI18n } from "vue-i18n";
import type { PreviewRef } from "@/agent/webServiceSteps";
import { serviceReason } from "@/api/webServiceErrors";
import { PgButton } from "@/components/base";
import { OpenExternal } from "@/components/icons/lineIcons";
import { webServicesPanelKey } from "@/components/web-services/panelKey";
import { PREVIEW_DOT, previewPhase, previewUntil } from "@/components/web-services/previewModel";
import StatusDot from "@/components/web-services/StatusDot.vue";
import { useWorkspacePreview } from "@/components/web-services/workspacePreviews";

/**
 * One preview a turn started, under its answer (ui-details 60, F1): which folder's code, how it is, and
 * when it stops by itself, in the dot's colours of the list (50); "停止" and "打开预览" while it is on.
 * "打开预览" shows it in its tab of the right column (57). What it says is asked of the server and
 * shared with the service bar and the tab: the Agent may have stopped it since, and the owner too.
 */
const props = defineProps<{ preview: PreviewRef; sid: string; name: string }>();
const { t, locale } = useI18n();
const panel = inject(webServicesPanelKey, null);
const state = useWorkspacePreview(() => ({ sid: props.sid, serviceId: props.preview.serviceId, root: props.preview.projectRoot }));
const problem = ref("");
const phase = computed(() => previewPhase(state.preview.value ?? { state: "inactive" }));
const until = computed(() => phase.value === "running" || phase.value === "stale" || phase.value === "building" ? previewUntil(state.preview.value?.expires_at, locale.value) : "");
const line = computed(() => [props.preview.projectRoot, t(`webServiceSteps.previewCard.${phase.value}`), until.value ? t("webServiceSteps.previewCard.until", { time: until.value }) : ""].filter(Boolean).join(" · "));
const reason = computed(() => problem.value || (state.preview.value?.error && (phase.value === "stale" || phase.value === "failed") ? serviceReason(state.preview.value.error) : ""));
const on = computed(() => phase.value === "running" || phase.value === "building" || phase.value === "stale");
const title = computed(() => t("webServiceSteps.previewCard.title", { name: props.name }));
async function stop() {
  problem.value = "";
  try { await state.stop(); } catch { problem.value = state.problem.value; }
}
function open() {
  panel?.openPreview({ sid: props.sid, serviceId: props.preview.serviceId, root: props.preview.projectRoot, name: props.name, label: t("webServicePanel.previewTab.label", { name: props.name }) });
}
</script>

<template>
  <li v-if="!state.gone.value && state.preview.value" class="preview-card" :class="`is-${phase}`" :data-preview="preview.previewId" :aria-label="t('webServiceSteps.previewCard.label', { name, line })" data-testid="preview-card">
    <StatusDot :tone="PREVIEW_DOT[phase]" />
    <span class="words">
      <span class="name">{{ title }}</span>
      <span class="line" role="status">{{ line }}</span>
      <span v-if="reason" class="reason" :class="{ bad: phase === 'failed' || !!problem }">{{ reason }}</span>
    </span>
    <span v-if="on" class="acts">
      <PgButton size="sm" :loading="state.busy.value" data-testid="preview-card-stop" @click="stop">{{ t("webServiceSteps.previewCard.stop") }}</PgButton>
      <PgButton size="sm" variant="solid" data-testid="preview-card-open" :disabled="!state.preview.value?.ready || !panel" @click="open"><template #icon><OpenExternal /></template>{{ t("webServiceSteps.previewCard.open") }}</PgButton>
    </span>
  </li>
</template>

<style scoped>
/* Board 54's card: 56 high, a frame of radius 12; the name 14/22 over the facts in the note size. */
.preview-card { display: flex; flex-wrap: wrap; align-items: center; gap: 8px 10px; min-height: 56px; box-sizing: border-box; padding: 8px 12px 8px 14px; border: 1px solid var(--el-border-color-lighter); border-radius: var(--pg-radius-card); list-style: none; }
.words { display: flex; flex-direction: column; flex: 1 1 10rem; min-width: 0; }
.name { font-size: var(--pg-font-ui); line-height: var(--pg-line-ui); font-weight: 500; color: var(--el-text-color-primary); overflow-wrap: anywhere; }
.line, .reason { font-size: var(--pg-font-note); line-height: var(--pg-line-note); color: var(--el-text-color-secondary); overflow-wrap: anywhere; }
.reason { color: var(--pg-warning-text); }
.reason.bad { color: var(--pg-danger-text); }
.acts { display: flex; flex-wrap: wrap; align-items: center; justify-content: flex-end; gap: 8px; margin-left: auto; }
</style>
