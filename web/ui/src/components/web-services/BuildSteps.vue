<script setup lang="ts">
import { computed } from "vue";
import type { BuildRun, BuildStep } from "@/api/webUnits";
import { Check, Fail } from "@/components/icons/lineIcons";
import StatusDot from "./StatusDot.vue";
import { commandLine } from "./model";
import { useServiceWords } from "./useServiceWords";

/** What a build does, a line a step (ui-details 52): done ones ticked, the one under way breathing, how long at the right. */
const props = defineProps<{ run: BuildRun; now: number }>();
const { say, stepName, stepTime } = useServiceWords();
const note = (step: BuildStep) => {
  if (step.kind === "build" && props.run.reused) return say("build.reused");
  const time = stepTime(step, props.now);
  return step.state === "skipped" ? say("build.skipped") : step.state === "cancelled" ? say("build.stepCancelled") : step.state === "pending" ? "" : time;
};
const rows = computed(() => props.run.steps.map(step => ({
  step, name: stepName(step, props.run.steps), note: note(step), command: step.state === "running" || step.state === "failed" ? commandLine(step.argv) : "",
  reads: say(`build.stepState.${step.state}`),
})));
</script>

<template>
  <ol class="steps">
    <li v-for="(row, index) in rows" :key="index" class="step" :class="`is-${row.step.state}`">
      <span class="lead" aria-hidden="true">
        <Check v-if="row.step.state === 'succeeded'" class="ok" />
        <Fail v-else-if="row.step.state === 'failed'" class="bad" />
        <StatusDot v-else :tone="row.step.state === 'running' ? 'starting' : 'stopped'" />
      </span>
      <span class="name">{{ row.name }}<span class="pg-sr-only">{{ say('separator') }}{{ row.reads }}</span></span>
      <span v-if="row.command" class="command">{{ row.command }}</span>
      <span class="gap" />
      <span class="note" :aria-hidden="row.step.state === 'cancelled' || row.step.state === 'skipped' || undefined">{{ row.note }}</span>
    </li>
  </ol>
</template>

<style scoped>
.steps { display: flex; flex-direction: column; margin: 0; padding: 0; list-style: none; }
.step { display: flex; align-items: center; gap: 8px; min-height: 28px; font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); min-width: 0; }
.lead { flex: 0 0 16px; width: 16px; height: 16px; display: flex; align-items: center; justify-content: center; }
.lead svg { width: 16px; height: 16px; }
.ok { color: var(--pg-success-text); }
.bad { color: var(--pg-danger-text); }
.name { flex: none; color: var(--el-text-color-secondary); }
.is-succeeded .name { color: var(--el-text-color-regular); }
.is-running .name, .is-failed .name { color: var(--el-text-color-primary); font-weight: 500; }
.command { min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; color: var(--el-text-color-secondary); font-family: var(--pg-mono); font-size: var(--pg-font-note); line-height: var(--pg-line-aux); }
.gap { flex: 1 1 auto; }
.note { flex: none; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); font-variant-numeric: tabular-nums; white-space: nowrap; }
@media (forced-colors: active) { :deep(.pg-dot) { forced-color-adjust: none; } }
</style>
