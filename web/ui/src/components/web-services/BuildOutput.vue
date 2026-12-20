<script setup lang="ts">
import { computed, onBeforeUnmount, ref } from "vue";
import { copyPlainText } from "@/agent/copyText";
import { failureText } from "@/api/webServiceErrors";
import type { WebServiceLog } from "@/api/webServices";
import { buildOver, saveBlob, type BuildRun } from "@/api/webUnits";
import { Copy, Download } from "@/components/icons/lineIcons";
import { PgIconButton, toast } from "@/components/base";
import OutputStep from "./OutputStep.vue";
import { plainLog } from "./logHighlight";
import { readWhole } from "./useBuildOutput";
import { useServiceWords } from "./useServiceWords";

/** What a build printed, a section a step (ui-details 52); the step it stopped at has its name in red. */
const props = defineProps<{ run: BuildRun; read: (step: number, cursor: string, signal: AbortSignal) => Promise<WebServiceLog>; tools?: string }>();
const { say, stepName } = useServiceWords();
/** Reading the source and starting print nothing of their own. */
const printing = computed(() => props.run.steps.map((step, index) => ({ step, index })).filter(({ step }) => (step.kind === "build" || step.kind === "test") && step.state !== "pending" && step.state !== "skipped"));
const texts = ref<Record<number, string>>({});
/** As text, without the colour codes a program printed. */
const whole = () => printing.value.map(({ step, index }) => `# ${stepName(step, props.run.steps)}\n${plainLog(texts.value[index] ?? "")}`).join("\n");
async function copy() {
  if (await copyPlainText(whole())) toast(say("logs.copied"));
  else toast(say("action.copyFailed"), { tone: "error" });
}
/** The whole of it, from the first line: the page may have let go of the beginning. */
const saving = ref(false);
const abort = new AbortController();
onBeforeUnmount(() => abort.abort());
async function download() {
  if (saving.value) return;
  saving.value = true;
  try {
    const parts: string[] = [];
    for (const { step, index } of printing.value) parts.push(`# ${stepName(step, props.run.steps)}\n${plainLog(await readWhole((cursor, signal) => props.read(index, cursor, signal), abort.signal))}`);
    saveBlob(new Blob([parts.join("\n")], { type: "text/plain;charset=utf-8" }), `build-${props.run.build_id}.txt`);
  } catch (cause) { if (!abort.signal.aborted) toast(failureText(cause), { tone: "error" }); }
  finally { saving.value = false; }
}
</script>

<template>
  <div class="build-output" data-testid="web-service-build-log">
    <Teleport v-if="tools" defer :to="tools">
      <PgIconButton :size="28" :label="say('build.copyOutput')" @click="copy"><Copy /></PgIconButton>
      <PgIconButton :size="28" :label="say('build.downloadOutput')" :disabled="saving || !printing.length" @click="download"><Download /></PgIconButton>
    </Teleport>
    <div class="scroll" tabindex="0" role="group" :aria-label="say('build.output')">
      <p v-if="run.reused" class="note">{{ say('build.reusedOutput') }}</p>
      <p v-else-if="!printing.length" class="note">{{ say('build.noOutput') }}</p>
      <OutputStep v-for="{ step, index } in printing" :key="index" :step="step" :steps="run.steps" :index="index" :live="!buildOver(run) && step.state === 'running'" :read="read" @text="value => texts[index] = value" />
    </div>
    <footer class="foot">{{ say('build.outputLimit') }}</footer>
  </div>
</template>

<style scoped>
.build-output { display: flex; flex-direction: column; min-height: 0; }
.scroll { flex: 1 1 auto; min-height: 0; overflow: auto; overscroll-behavior: contain; padding: 6px 12px 10px; }
.scroll:focus-visible { outline: 2px solid var(--el-color-primary); outline-offset: -2px; }
.note { margin: 8px 0; color: var(--el-text-color-secondary); font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); }
.foot { flex: none; display: flex; align-items: center; height: 36px; padding: 0 12px; box-sizing: border-box; border-top: 1px solid var(--el-border-color-extra-light); color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); }
</style>
