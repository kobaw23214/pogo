<script setup lang="ts">
import { useActivityAttention } from "@/agent/activityAttention";
import { workflowDecisionIds } from "@/agent/assistantMode";
import { useAssistantAttention } from "@/agent/assistantAttention";
const attention = useAssistantAttention();

useActivityAttention(() => {
  const list = attention.items.value;
  return {
    sessionId: "assistant",
    enabled: list.length > 0,
    approvalIds: list.flatMap(item => item.gate_ids ?? []),
    answerIds: list.flatMap(item => item.question_ids ?? []),
    otherIds: list.flatMap(item => workflowDecisionIds(item.workflow_actions)),
    // The tab's title names the page for one conversation's request and the app for several (ui-details 42).
    conversations: new Set(list.map(item => item.worker_session_id)).size,
  };
});

</script>

<template>
  <span hidden data-testid="assistant-attention" />
</template>
