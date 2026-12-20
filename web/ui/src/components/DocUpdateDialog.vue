<script setup lang="ts">
import { computed, ref, watch } from "vue";
import { useI18n } from "vue-i18n";
import PgButton from "@/components/base/PgButton.vue";
import PgField from "@/components/base/PgField.vue";
import PgSegmented from "@/components/base/PgSegmented.vue";
import ClockField from "@/components/ClockField.vue";
import { api } from "@/api/client";
import type { ScheduleJob } from "@/api/types";
import { browserTimeZone } from "@/agent/scheduleDateTime";
import { defaultDocUpdate, describeDocUpdateTiming, docUpdateBody, docUpdatePath, type DocUpdateChoice, type DocUpdateExpiry, type DocUpdateFrequency } from "@/agent/docUpdate";

/**
 * Keeping a document current (docs/work-report.md, phase seven): which text
 * document of the Agent's workspace, how to update it, how often, and when
 * it stops. It makes an ordinary scheduled task through the same request and
 * checks as any other; the task center lists, pauses and deletes it. What
 * the server refuses is said under the form.
 */
const props = defineProps<{
  modelValue: boolean;
  agentId: string;
  /** The conversation the task is made from: its account and workspace. */
  sessionId: string;
}>();
const emit = defineEmits<{ "update:modelValue": [boolean]; created: [job: ScheduleJob, note: string] }>();
const { t } = useI18n();

const open = computed({ get: () => props.modelValue, set: (v: boolean) => emit("update:modelValue", v) });
const choice = ref<DocUpdateChoice>(defaultDocUpdate(browserTimeZone()));
const busy = ref(false);
const refused = ref("");
const tried = ref(false);

watch(open, (now) => {
  if (!now) return;
  choice.value = defaultDocUpdate(browserTimeZone());
  refused.value = "";
  tried.value = false;
}, { immediate: true });

const frequencies = computed(() => (["daily", "weekdays", "weekly"] as const).map(value => ({ value, label: t(`superAssistant.reportFreq_${value}`) })));
// Monday first, as a week here starts; the control takes words, cron's day numbers as text.
const weekdays = computed(() => [1, 2, 3, 4, 5, 6, 0].map(day => ({ value: String(day), label: t(`scheduleDialog.dow${day}`) })));
const expiries = computed(() => (["30", "90", "never"] as const).map(value => ({ value, label: t(`superAssistant.reportExpiry_${value}`) })));

const path = computed(() => docUpdatePath(choice.value.path));
const pathError = computed(() => (tried.value || choice.value.path.trim()) && !path.value ? t("tasks.docUpdatePathInvalid") : "");
const requestError = computed(() => tried.value && !choice.value.request.trim() ? t("tasks.docUpdateRequestMissing") : "");
const when = computed(() => describeDocUpdateTiming(choice.value, t));
const summary = computed(() => t("tasks.docUpdateSummary", { when: when.value, path: path.value || "…" }));

function set<K extends keyof DocUpdateChoice>(key: K, value: DocUpdateChoice[K]) { choice.value = { ...choice.value, [key]: value }; }

async function save() {
  tried.value = true;
  if (busy.value || !props.agentId || !props.sessionId || !path.value || !choice.value.request.trim()) return;
  refused.value = "";
  busy.value = true;
  try {
    const { job } = await api.scheduleCreateJob(docUpdateBody(choice.value, { agentId: props.agentId, sessionId: props.sessionId }, t));
    emit("created", job, t("tasks.docUpdateDone", { when: when.value, name: path.value.slice(path.value.lastIndexOf("/") + 1) }));
    open.value = false;
  } catch (error) {
    const message = error instanceof Error ? error.message : String(error);
    refused.value = message.startsWith("tasks.") ? t(message) : message;
  } finally {
    busy.value = false;
  }
}
</script>

<template>
  <el-dialog v-model="open" :title="t('tasks.docUpdateTitle')" width="min(560px, calc(100vw - 32px))" append-to-body class="doc-update-dialog">
    <form class="doc-update-form" data-testid="doc-update-dialog" novalidate @submit.prevent="save">
      <PgField :label="t('tasks.docUpdatePath')" :hint="t('tasks.docUpdatePathHint')" :error="pathError">
        <template #default="{ id, describedby, invalid }">
          <el-input :id="id" :model-value="choice.path" :aria-describedby="describedby" :aria-invalid="invalid" :disabled="busy" maxlength="300"
            placeholder="notes/weekly.md" data-testid="doc-update-path" @update:model-value="(v: string) => set('path', v)" />
        </template>
      </PgField>
      <PgField :label="t('tasks.docUpdateRequest')" :hint="t('tasks.docUpdateRequestHint')" :error="requestError">
        <template #default="{ id, describedby, invalid }">
          <el-input :id="id" :model-value="choice.request" type="textarea" :autosize="{ minRows: 3, maxRows: 8 }" maxlength="4000" :disabled="busy"
            :aria-describedby="describedby" :aria-invalid="invalid" data-testid="doc-update-request" @update:model-value="(v: string) => set('request', v)" />
        </template>
      </PgField>
      <PgField :label="t('superAssistant.reportScheduleFrequency')" group>
        <PgSegmented :model-value="choice.frequency" :options="frequencies" :label="t('superAssistant.reportScheduleFrequency')" data-testid="doc-update-frequency"
          @update:model-value="(v: DocUpdateFrequency) => set('frequency', v)" />
      </PgField>
      <PgField v-if="choice.frequency === 'weekly'" :label="t('superAssistant.reportScheduleWeekday')" group>
        <PgSegmented :model-value="String(choice.weekday)" :options="weekdays" :label="t('superAssistant.reportScheduleWeekday')" @update:model-value="(v: string) => set('weekday', Number(v))" />
      </PgField>
      <PgField :label="t('superAssistant.reportScheduleTime')">
        <template #default="{ id, describedby }">
          <ClockField :id="id" :model-value="choice.time" :describedby="describedby" :disabled="busy" :invalid-text="t('scheduleDialog.timeInvalid')" @update:model-value="(v: string) => set('time', v)" />
        </template>
      </PgField>
      <PgField :label="t('superAssistant.reportScheduleExpiry')" group>
        <PgSegmented :model-value="choice.expiry" :options="expiries" :label="t('superAssistant.reportScheduleExpiry')" @update:model-value="(v: DocUpdateExpiry) => set('expiry', v)" />
      </PgField>
      <p class="doc-update-summary" data-testid="doc-update-summary">{{ summary }}</p>
      <p v-if="refused" class="doc-update-refused" role="alert" data-testid="doc-update-refused">{{ refused }}</p>
      <div class="doc-update-actions">
        <PgButton :disabled="busy" @click="open = false">{{ t("common.cancel") }}</PgButton>
        <PgButton type="submit" variant="solid" :loading="busy" data-testid="doc-update-submit">{{ t("tasks.docUpdateSubmit") }}</PgButton>
      </div>
    </form>
  </el-dialog>
</template>

<style scoped>
.doc-update-form { display: flex; flex-direction: column; gap: 16px; }
.doc-update-summary { margin: 0; color: var(--el-text-color-regular); font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); }
.doc-update-refused { margin: 0; color: var(--pg-danger-text); font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); }
.doc-update-actions { display: flex; flex-wrap: wrap; justify-content: flex-end; gap: 8px; }
@media (max-width: 599px) {
  .doc-update-actions :deep(.pg-btn) { min-height: 44px; }
}
</style>
