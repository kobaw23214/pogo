<script setup lang="ts">
import { useI18n } from "vue-i18n";
import PaneHead from "./PaneHead.vue";
import type { WorkflowSettingsStore } from "./useWorkflowSettings";

// The workflow page: how long one execution of an Agent workflow may run,
// with when a change applies and what the clock counts said under the field.
const props = defineProps<{ store: WorkflowSettingsStore }>();
const { t } = useI18n();
const { workflow, workflowMinutes, workflowError, workflowNowText, workflowRangeText } = props.store;
</script>

<template>
  <section class="pane-page">
    <PaneHead :title="t('settingsDialog.workflows')" :desc="t('settingsDialog.descWorkflows')" />
    <div v-if="workflow" class="sect">
      <div class="sect-head">
        <span>{{ t("settingsDialog.workflowTimeLimit") }}</span>
        <span class="hint">{{ workflowNowText }}</span>
      </div>
      <div class="prow-line">
        <label class="fld num">
          <span>{{ t("settingsDialog.workflowTimeLimitField") }}</span>
          <input
            v-model.number="workflowMinutes"
            type="number"
            min="1"
            :max="workflow.max_minutes"
            step="1"
            :aria-label="t('settingsDialog.workflowTimeLimitField')"
            data-testid="workflow-time-limit"
          />
        </label>
      </div>
      <p class="hint">{{ workflowRangeText }}</p>
      <p class="hint">{{ t("settingsDialog.workflowTimeLimitWhen") }}</p>
      <p class="hint">{{ t("settingsDialog.workflowTimeLimitCounting") }}</p>
      <p v-if="workflowError" class="note bad">{{ workflowError }}</p>
    </div>
    <div v-else-if="workflowError" class="sect">
      <div class="sect-head">
        <span>{{ t("settingsDialog.workflows") }}</span>
      </div>
      <p class="note bad">{{ workflowError }}</p>
    </div>
  </section>
</template>
