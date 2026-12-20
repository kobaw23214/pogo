<script setup lang="ts">
import { computed, inject } from "vue";
import { useI18n } from "vue-i18n";
import type { AssistantWorkflowAction } from "@/api/platform";
import { agentWorkflowNavigationKey, validAgentWorkflowId } from "@/agent/agentWorkflowNavigation";
import { PgButton } from "@/components/base";

const props = defineProps<{ agentId: string; actions: AssistantWorkflowAction[] }>();
const { t } = useI18n();
const navigation = inject(agentWorkflowNavigationKey, undefined);
const available = computed(() => navigation?.agentId() === props.agentId ? props.actions.filter(action =>
  validAgentWorkflowId(action.workflow_id) && validAgentWorkflowId(action.run_id) &&
  (action.kind === "review_trial" || action.kind === "confirm_step" && validAgentWorkflowId(action.step_id))) : []);

function open(action: AssistantWorkflowAction) {
  if (!available.value.includes(action)) return;
  navigation?.open({ workflowId: action.workflow_id, runId: action.run_id,
    ...(action.kind === "review_trial" ? { reviewTrial: true } : { stepId: action.step_id }) });
}
</script>

<template>
  <div v-if="available.length" class="workflow-actions">
    <div v-for="action in available" :key="`${action.workflow_id}:${action.run_id}:${action.step_id ?? action.kind}`" class="workflow-action">
      <div class="action-origin">
        <span>{{ action.name }}</span>
        <small v-if="action.kind === 'review_trial'">{{ t("assistantMode.trialDraft") }}</small>
        <small v-else>{{ t("agentWorkflow.confirmation") }} · {{ action.step_id }}</small>
      </div>
      <PgButton size="sm" :aria-label="[action.kind === 'review_trial' ? t('assistantMode.reviewTrial') : t('assistantMode.reviewStep'), action.name, action.step_id].filter(Boolean).join(' · ')" @click="open(action)">{{ action.kind === "review_trial" ? t("assistantMode.reviewTrial") : t("assistantMode.reviewStep") }}</PgButton>
    </div>
  </div>
</template>

<style scoped>
.workflow-actions { display: grid; gap: 6px; }
.workflow-action { display: flex; flex-wrap: wrap; align-items: center; gap: 6px 12px; padding-block: 7px; border-block-start: 1px solid var(--el-border-color-lighter); }
.action-origin { display: grid; gap: 2px; min-width: 0; flex: 1 1 10em; font-size: var(--pg-font-aux); overflow-wrap: anywhere; }
.action-origin small { color: var(--el-text-color-secondary); font-size: var(--pg-font-note); }
</style>
