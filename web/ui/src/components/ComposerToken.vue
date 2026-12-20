<script setup lang="ts">
import { mcpInvocationText, type MCPReference } from "@/agent/mcpInvocation";
import { vTip } from "@/components/base/tip";
import { computed, ref } from "vue";
import { useI18n } from "vue-i18n";
import CommandTokenIcon from "./CommandTokenIcon.vue";
import "./commandToken.css";
import { Close } from "@/components/icons/lineIcons";

const props = defineProps<{
  kind: "skill" | "mcp" | "command" | "report";
  name: string;
  method?: MCPReference;
  label: string;
  typeLabel: string;
  description?: string;
  contextPercent?: number | null;
  disabled?: boolean;
}>();
const emit = defineEmits<{ change: []; remove: [] }>();
const { t } = useI18n();
const primary = ref<HTMLButtonElement>();
const invocation = computed(() => {
  if (props.method) return mcpInvocationText(props.method.server, props.method.name, props.method.plugin_id);
  if (props.kind === "skill") return `/skill:${props.name}`;
  return props.kind === "mcp" ? `/mcp:${props.name}` : `/${props.name}`;
});
const title = computed(() => [invocation.value, props.description].filter(Boolean).join("\n"));

function onKeydown(event: KeyboardEvent) {
  if (event.isComposing || event.keyCode === 229 || event.ctrlKey || event.metaKey || event.altKey) return;
  if (event.key !== "Backspace" && event.key !== "Delete") return;
  // The parent first moves focus here from the start of the task. Holding that
  // same key must never turn that focus change into a destructive action.
  event.preventDefault();
  event.stopPropagation();
  if (!event.repeat && !props.disabled) emit("remove");
}

defineExpose({ focus: () => primary.value?.focus() });
</script>

<template>
  <span class="composer-token command-token-surface command-token-editable" :class="[kind, { disabled }]" :data-kind="kind" :data-name="name" data-testid="composer-token" @keydown="onKeydown">
    <button ref="primary" type="button" class="token-primary command-token-primary" data-testid="composer-token-change" :disabled="disabled" v-tip="title" :aria-label="t('agentView.commands.changeToken', { label })" @click="emit('change')">
      <span class="command-token-copy">
        <CommandTokenIcon :kind="kind" :context-percent="contextPercent" />
        <span class="command-token-type">{{ typeLabel }}</span>
        <span class="command-token-name">{{ label }}</span>
      </span>
    </button>
    <button type="button" class="token-remove command-token-remove" data-testid="composer-token-remove" :disabled="disabled" v-tip="t('agentView.commands.removeToken', { label })" :aria-label="t('agentView.commands.removeToken', { label })" @click="emit('remove')">
      <Close />
    </button>
  </span>
</template>

<style scoped>
.composer-token { vertical-align: middle; }
</style>
