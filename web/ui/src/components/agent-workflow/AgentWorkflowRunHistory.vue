<script setup lang="ts">
import { useI18n } from "vue-i18n";
import type { AgentWorkflowRun } from "@/api/agentWorkflows";
import { Clock, Close } from "@/components/icons/lineIcons";
import { PgIconButton } from "@/components/base";
import AgentWorkflowRunBadge from "./AgentWorkflowRunBadge.vue";

defineProps<{ runs: AgentWorkflowRun[]; selected: AgentWorkflowRun | null; busy: boolean }>();
const emit = defineEmits<{ close: []; run: [string] }>();
const { t, locale } = useI18n();
function time(value?: number) {
  return value ? new Intl.DateTimeFormat(locale.value, { dateStyle: "medium", timeStyle: "short" }).format(value) : "";
}
</script>

<template>
  <section class="run-history" :aria-label="t('agentWorkflow.history')" data-testid="workflow-run-history">
    <header>
      <Clock aria-hidden="true" />
      <h3>{{ t('agentWorkflow.history') }}</h3>
      <PgIconButton :size="28" :label="t('agentWorkflow.historyClose')" @click="emit('close')"><Close /></PgIconButton>
    </header>
    <div v-if="!runs.length" class="history-empty">{{ t('agentWorkflow.noRuns') }}</div>
    <div v-else class="history-body">
      <ol>
        <li v-for="record in runs" :key="record.id">
          <button type="button" class="history-entry" :aria-current="record.id === selected?.id ? 'true' : undefined" :disabled="busy" :data-run-id="record.id" @click="emit('run', record.id)">
            <span class="record-label">{{ t(record.node_test ? 'agentWorkflow.nodeTestLabel' : record.trial ? 'agentWorkflow.testLabel' : 'agentWorkflow.formalRun') }}</span>
            <AgentWorkflowRunBadge :status="record.cancel_requested && ['queued', 'running', 'waiting_confirmation'].includes(record.status) ? 'cancelling' : record.status" />
            <time>{{ time(record.created_at) || record.id }}</time>
          </button>
        </li>
      </ol>
      <div v-if="selected" class="record-detail">
        <span>{{ t('agentWorkflow.runId') }}</span><code>{{ selected.id }}</code>
        <p v-if="selected.node_test">{{ t('agentWorkflow.nodeTestTarget', { name: selected.definition.steps.find(step => step.id === selected?.node_test?.step_id)?.title || selected.node_test.step_id }) }}</p>
        <p v-if="selected.retry_of">{{ t('agentWorkflow.retryOf') }} <button type="button" :disabled="busy" @click="emit('run', selected.retry_of)">{{ selected.retry_of.slice(-8) }}</button></p>
        <details v-if="selected.inputs && Object.keys(selected.inputs).length">
          <summary>{{ t('agentWorkflow.inputsSnapshot') }}</summary>
          <dl><template v-for="(value, key) in selected.inputs" :key="key"><dt>{{ key }}</dt><dd>{{ value }}</dd></template></dl>
        </details>
      </div>
    </div>
  </section>
</template>

<style scoped>
.run-history {
  display: flex; flex-direction: column; overflow: hidden; max-height: 100%;
  background: var(--el-bg-color-overlay); border: 1px solid var(--el-border-color-light);
  border-radius: var(--pg-radius-card); box-shadow: var(--el-box-shadow-light);
}
header { display: flex; align-items: center; gap: 8px; padding: 10px 12px; border-bottom: 1px solid var(--el-border-color-lighter); }
header > svg { width: 16px; height: 16px; color: var(--el-text-color-secondary); }
h3 { flex: 1; margin: 0; font-size: var(--pg-font-ui); }
.history-body { overflow: auto; overscroll-behavior: contain; scrollbar-width: thin; }
ol { margin: 0; padding: 4px; list-style: none; }
.history-entry {
  background: transparent; border: 0; border-radius: var(--pg-radius-control);
  color: var(--el-text-color-primary); cursor: pointer; display: grid;
  grid-template-columns: minmax(0, 1fr) auto; align-items: center; gap: 5px 10px;
  width: 100%; padding: 9px 10px; text-align: start; font: inherit;
}
.history-entry:hover, .history-entry[aria-current="true"] { background: var(--el-fill-color-light); }
.history-entry:focus-visible, summary:focus-visible { outline: 2px solid var(--el-color-primary); outline-offset: -2px; }
.record-label { font-weight: 550; }
.history-entry time { grid-column: 1 / -1; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); overflow-wrap: anywhere; }
.history-empty { padding: 26px 14px; text-align: center; color: var(--el-text-color-secondary); }
.record-detail { display: grid; gap: 5px; border-top: 1px solid var(--el-border-color-lighter); padding: 12px 14px; font-size: var(--pg-font-note); overflow-wrap: anywhere; }
.record-detail > span, dt { color: var(--el-text-color-secondary); }
.record-detail p, dl, dd { margin: 0; }
.record-detail button { cursor: pointer; color: var(--pg-accent-text); font: inherit; background: none; border: 0; padding: 0; }
.record-detail summary { cursor: pointer; padding-block: 5px; }
.record-detail dl { display: grid; grid-template-columns: minmax(0, 1fr) minmax(0, 2fr); gap: 4px 8px; }
</style>
