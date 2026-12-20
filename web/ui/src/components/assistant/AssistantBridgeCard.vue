<script setup lang="ts">
import { computed } from "vue";
import { useI18n } from "vue-i18n";
import { waitingCount, workNeedsUser } from "@/agent/assistantMode";
import { useAssistantStatus } from "@/agent/assistantStatus";
import { Sparkles } from "@/components/icons/lineIcons";

// Session mode's reminder that the assistant still has work in hand. It shows
// only while something is unfinished; the top bar switch is always there.
const props = defineProps<{ agentId: string; enabled: boolean }>();
const emit = defineEmits<{ switch: [] }>();
const { t } = useI18n();
const status = useAssistantStatus(() => props);
const open = computed(() => new Set(status.items.value.filter(item => item.state === "running" || item.state === "queued" || workNeedsUser(item)).map(item => item.worker_session_id || item.id)).size);
const waiting = computed(() => waitingCount(status.items.value));
</script>

<template>
  <button v-if="open || waiting" type="button" class="assistant-bridge" data-testid="assistant-bridge" @click="emit('switch')">
    <span class="ab-line"><span class="ab-icon" aria-hidden="true"><Sparkles width="16" height="16" /></span>{{ t("assistantMode.bridgeWorking", { n: open || waiting }) }}</span>
    <span v-if="waiting" class="ab-waiting"><span class="ab-dot" aria-hidden="true" />{{ t("assistantMode.pending", { count: waiting }) }}</span>
    <span class="ab-switch">{{ t("assistantMode.bridgeSwitch") }}</span>
  </button>
</template>

<style scoped>
.assistant-bridge{display:flex;flex-direction:column;gap:4px;margin:8px 10px;padding:10px 12px;border:1px solid var(--el-border-color-lighter);border-radius:var(--pg-radius-card);background:var(--el-bg-color);color:var(--el-text-color-primary);font:inherit;font-size:0.75rem;text-align:left;cursor:pointer}
.assistant-bridge:hover{border-color:var(--el-border-color)}
.ab-line{display:flex;align-items:center;gap:7px;font-size:var(--pg-font-aux);font-weight:600}
.ab-icon{display:inline-flex;color:var(--pg-accent-text)}
.ab-waiting{display:flex;align-items:center;gap:6px;color:var(--pg-warning-text)}
.ab-dot{width:6px;height:6px;border-radius:50%;background:var(--el-color-warning)}
.ab-switch{color:var(--el-text-color-secondary)}
.assistant-bridge:focus-visible{outline:2px solid var(--el-color-primary);outline-offset:2px}
</style>
