<script setup lang="ts">
import { computed } from "vue";
import type { WebUnit } from "@/api/webUnits";
import { PgButton } from "@/components/base";
import { Warning } from "@/components/icons/lineIcons";
import { useServiceWords } from "./useServiceWords";

/** A service was kept, and something about it is not quite as it was: said once, so that nobody is surprised at the next restart. */
const props = defineProps<{ kept: { unit: WebUnit; warnings: { text: string; about: string }[] } | null }>();
const emit = defineEmits<{ close: [] }>();
const { say } = useServiceWords();
const open = computed({ get: () => !!props.kept, set: value => { if (!value) emit("close"); } });
</script>

<template>
  <el-dialog v-model="open" :title="say('keep.done', { name: kept?.unit.name ?? '' })" width="min(420px, calc(100vw - 32px))" append-to-body class="pg-sheet" modal-class="pg-sheet-modal" :show-close="false" data-testid="web-service-kept">
    <ul class="warnings">
      <li v-for="(warning, index) in kept?.warnings ?? []" :key="index"><Warning class="mark" /><span>{{ warning.text }}<span v-if="warning.about" class="about">{{ warning.about }}</span></span></li>
    </ul>
    <template #footer><PgButton variant="solid" @click="emit('close')">{{ say('gotIt') }}</PgButton></template>
  </el-dialog>
</template>

<style scoped>
.warnings { display: flex; flex-direction: column; gap: 8px; margin: 0; padding: 0; list-style: none; font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); }
.warnings li { display: flex; align-items: flex-start; gap: 8px; min-width: 0; overflow-wrap: anywhere; }
.mark { flex: none; width: 16px; height: 16px; margin-top: 2px; color: var(--pg-warning-text); }
.about { display: block; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); }
</style>
