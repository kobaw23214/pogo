<script setup lang="ts">
import { computed, watch } from "vue";
import type { WebServiceLog } from "@/api/webServices";
import type { BuildStep } from "@/api/webUnits";
import LogLines from "./LogLines.vue";
import { useLog } from "./logHighlight";
import { useOutput } from "./useBuildOutput";
import { useServiceWords } from "./useServiceWords";

/** One step's output, read as it grows. The runner keeps its head and its tail and says what it left out between them. */
/** `bare`: inside a step that was opened on a build's page, whose line already names it. */
const props = defineProps<{ step: BuildStep; steps: readonly BuildStep[]; index: number; live: boolean; read: (step: number, cursor: string, signal: AbortSignal) => Promise<WebServiceLog>; bare?: boolean }>();
const emit = defineEmits<{ text: [value: string] }>();
const { say, stepName, stepTime } = useServiceWords();
const { text, loading, error, cut, ended } = useOutput(() => ({ key: `${props.index}`, read: (cursor, signal) => props.read(props.index, cursor, signal), live: props.live, paused: false }));
watch(text, value => emit("text", value), { immediate: true });
const heading = computed(() => [stepName(props.step, props.steps), stepTime(props.step, Date.now()), props.step.state === "failed" ? say("build.didNotPass") : ""].filter(Boolean).join(" · "));
/** The last 4000 lines, coloured as a console colours them (logHighlight.ts); a page that adds lines reads only those. */
const log = useLog(() => text.value);
const lines = computed(() => log.value.lines(log.value.count - 4000));
</script>

<template>
  <section class="output-step">
    <h4 v-if="!bare" :class="{ bad: step.state === 'failed' }"><span>{{ heading }}</span></h4>
    <p v-if="cut" class="cut">{{ say('build.cut') }}</p>
    <p v-if="error" class="error" role="alert">{{ error }}</p>
    <p v-else-if="loading && !text" class="cut">{{ say('loading') }}</p>
    <p v-else-if="bare && ended && !text" class="cut">{{ say('build.noStepOutput') }}</p>
    <LogLines :lines="lines" :masked="say('logs.masked')" />
  </section>
</template>

<style scoped>
.output-step { color: var(--el-text-color-regular); font: var(--pg-font-note)/1.25rem var(--pg-mono); }
h4 { display: flex; align-items: center; gap: 8px; margin: 6px 0 2px; color: var(--el-text-color-secondary); font-family: var(--el-font-family, inherit); font-size: var(--pg-font-note); line-height: var(--pg-line-note); font-weight: 600; }
h4 span { white-space: nowrap; }
h4::after { content: ""; flex: 1 1 auto; height: 1px; background: var(--el-border-color-extra-light); }
h4.bad { color: var(--pg-danger-text); }
.cut { margin: 4px 0; padding: 2px 8px; border-radius: var(--pg-radius-tag); background: var(--el-fill-color-lighter); color: var(--el-text-color-secondary); font-family: var(--el-font-family, inherit); text-align: center; }
p.error { margin: 4px 0; color: var(--pg-danger-text); font-family: var(--el-font-family, inherit); }
</style>
