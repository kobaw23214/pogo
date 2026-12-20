<script setup lang="ts">
import { computed } from "vue";
import { PgButton } from "@/components/base";
import { useServiceWords } from "./useServiceWords";
import { useWebServicesPanelState } from "./useWebServicesPanel";
import { openInWorkspace, openingOf } from "./workspaceOpening";

/** The Files tab's way into the workspace (ui-details 57); the service's 更多 takes the same one, and what it ran into shows here. */
const props = defineProps<{ unitId: string; testId?: string;
  /** Only the button: the place it is in says what it ran into, on a line of its own (the 文件 page's bar). */
  quiet?: boolean }>();
const panel = useWebServicesPanelState();
const { say } = useServiceWords();
const state = computed(() => openingOf(panel.sessionId.value, props.unitId));
const open = (folder?: string) => void openInWorkspace({ sessionId: () => panel.sessionId.value, can: () => panel.canOpenWorkspace.value, open: panel.openWorkspace, say }, props.unitId, folder);
</script>

<template>
  <div class="workspace-open">
    <PgButton size="sm" :data-testid="testId || 'web-service-workspace-open'" :loading="state.busy" :disabled="!panel.canOpenWorkspace.value" @click="open()">{{ say("workspace.open") }}</PgButton>
    <span v-if="!panel.canOpenWorkspace.value" class="help">{{ say("workspace.needSession") }}</span>
    <template v-if="!quiet">
      <span v-if="state.problem" class="problem" role="alert">{{ state.problem }}</span>
      <PgButton v-for="path in state.choices" :key="path" size="sm" :disabled="state.busy" @click="open(path)">{{ path }}</PgButton>
    </template>
  </div>
</template>

<style scoped>
.workspace-open { display: flex; align-items: center; flex-wrap: wrap; gap: 6px; }
.help, .problem { font-size: var(--pg-font-note); color: var(--el-text-color-secondary); }
.problem { color: var(--pg-danger-text); overflow-wrap: anywhere; }
</style>
