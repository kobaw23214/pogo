<script setup lang="ts">
import { computed, inject, nextTick, onBeforeUnmount, onMounted, ref, useId, watch } from "vue";
import { copyPlainText } from "@/agent/copyText";
import { failureText } from "@/api/webServiceErrors";
import type { WebServiceLog } from "@/api/webServices";
import { buildOver, saveBlob, type BuildRun, type BuildStep } from "@/api/webUnits";
import { PgButton, PgIconButton, PgMenu, toast } from "@/components/base";
import { Check, ChevronRight, Copy, Download, Fail, More, Warning } from "@/components/icons/lineIcons";
import MissingDeps from "./MissingDeps.vue";
import OutputStep from "./OutputStep.vue";
import StatusDot from "./StatusDot.vue";
import { useBuildSummary } from "./buildSummary";
import LogLines from "./LogLines.vue";
import { highlightLines, plainLog } from "./logHighlight";
import { errorLines } from "./logLines";
import { fixDraft } from "./missingDeps";
import { commandLine } from "./model";
import { askAgentKey, webServicesPanelKey } from "./panelKey";
import { readWhole } from "./useBuildOutput";
import { useServiceWords } from "./useServiceWords";

/**
 * A build's page (ui-details 59): at the top how it went, by whom and when, and
 * what became of the version in use; under that its steps, a line each. The
 * step it stopped at opens by itself: first what can be read of it (what it
 * did not get, the tests that failed), then the last lines it printed, and all
 * of them on request. Any step that printed opens to what it printed.
 */
const props = defineProps<{
  run: BuildRun;
  read: (step: number, cursor: string, signal: AbortSignal) => Promise<WebServiceLog>;
  /** Where the copy and download of all of it go: the second row of the page's head. */
  tools?: string;
  phone?: boolean;
  /** The service, and the version that was built, where there are versions. */
  name?: string;
  version?: number;
  running?: number;
  current?: number;
  idle?: boolean;
  /** Who stored the version it built. */
  by?: string;
  /** Downloads what it did not get, as a list of misses. */
  missingList?: () => Promise<unknown>;
  /** What a version is called (versionLabel.ts), as the page knows its versions. */
  named?: (n: number) => string;
}>();
const emit = defineEmits<{ logs: [] }>();
const { say, stepName, stepTime, when } = useServiceWords();
const panel = inject(webServicesPanelKey, null);
const ask = inject(askAgentKey, null);
const uid = useId();
const now = ref(Date.now());
const clock = setInterval(() => { now.value = Date.now(); }, 1000);
const summary = useBuildSummary(() => ({ run: props.run, now: now.value, version: props.version, running: props.running, current: props.current, idle: props.idle, named: props.named }));
/** What the version that was built is called. */
const versionLabel = computed(() => props.version ? summary.named(props.version) : undefined);
const ended = computed(() => buildOver(props.run));

// ── the three lines at the top ──────────────────────────────────────────────
const state = computed(() => {
  if (!ended.value) return "running";
  if (props.run.state === "succeeded") return "succeeded";
  if (props.run.state === "cancelled") return "cancelled";
  return props.run.rollback ? "rolledBack" : "failed";
});
const headline = computed(() => {
  switch (state.value) {
    case "running": return summary.title.value;
    case "succeeded": return summary.said("succeeded");
    case "cancelled": return summary.said("cancelled");
    case "rolledBack": return summary.restored.value;
    default: return summary.failed.value;
  }
});
const aside = computed(() => state.value === "running" ? say("build.elapsed", { time: summary.elapsed.value }) : state.value === "failed" ? summary.stoppedAt.value : "");
const meta = computed(() => [
  props.by ? say("build.by", { who: props.by }) : "",
  when(props.run.created_at, now.value),
  ended.value && props.run.finished_at ? say("build.took", { time: summary.elapsed.value }) : "",
].filter(Boolean).join(" · "));
const excerpt = computed(() => props.run.excerpt ? errorLines(props.run.excerpt) : []);
const failures = computed(() => props.run.tests?.failures ?? []);
const after = computed(() => {
  if (state.value === "rolledBack") return summary.fate.value;
  if (state.value !== "failed") return "";
  if (summary.standsStill.value) return summary.standsStill.value;
  if (summary.goesOn.value) return summary.goesOn.value;
  return props.run.error && !excerpt.value.length && !failures.value.length ? summary.reason(props.run.error) : "";
});

// ── the steps ───────────────────────────────────────────────────────────────
/** Reading the source and starting print nothing of their own. */
const prints = (step: BuildStep) => (step.kind === "build" || step.kind === "test") && step.state !== "pending" && step.state !== "skipped";
const note = (step: BuildStep) => {
  if (step.kind === "build" && props.run.reused) return say("build.reused");
  if (step.state === "cancelled") return say("build.stepCancelled");
  // What a build that is over never came to was not done, not failed.
  if (step.state === "pending" || step.state === "skipped") return ended.value ? say("build.notDone") : "";
  return stepTime(step, now.value);
};
const rows = computed(() => props.run.steps.map((step, index) => ({
  step, index, name: stepName(step, props.run.steps), note: note(step), prints: prints(step),
  command: step.state === "running" || step.state === "failed" ? commandLine(step.argv) : "",
  // "没做" at its end says it already.
  reads: ended.value && (step.state === "pending" || step.state === "skipped") ? "" : say(`build.stepState.${step.state}`),
})));
const failedIndex = computed(() => props.run.steps.findIndex(step => step.state === "failed"));
const runningIndex = computed(() => ended.value ? -1 : props.run.steps.findIndex(step => step.state === "running"));
const printing = computed(() => rows.value.filter(row => row.prints));
const open = ref(new Set<number>());
/** All of what it printed, in place of its last lines. */
const whole = ref(new Set<number>());
let opened = false;
watch([failedIndex, runningIndex, ended], ([failed, running, over]) => {
  const next = new Set(open.value);
  if (failed >= 0 && prints(props.run.steps[failed])) next.add(failed);
  if (running >= 0 && prints(props.run.steps[running])) next.add(running);
  // One that went through shows what each step printed, as its output always did.
  if (!opened && over && failed < 0) for (const row of printing.value) next.add(row.index);
  opened = true;
  open.value = next;
}, { immediate: true });
function toggle(index: number) {
  const next = new Set(open.value);
  if (!next.delete(index)) next.add(index);
  open.value = next;
}
function showWhole(index: number) {
  whole.value = new Set(whole.value).add(index);
}
/** The lines of an excerpt, coloured as the whole output is. */
const excerptLines = computed(() => highlightLines(excerpt.value.join("\n")));
const failedName = computed(() => summary.failedStep.value ? stepName(summary.failedStep.value, props.run.steps) : "");
function askToFix() {
  ask?.(fixDraft({ name: props.name ?? "", version: versionLabel.value, step: failedName.value }, say));
}

// ── all of it, copied or downloaded ─────────────────────────────────────────
const busy = ref(false);
const abort = new AbortController();
onBeforeUnmount(() => { abort.abort(); clearInterval(clock); });
/** From the first line: what the page shows may have let go of the beginning. As text, without colour codes. */
async function allText(): Promise<string> {
  const parts: string[] = [];
  for (const row of printing.value) parts.push(`# ${row.name}\n${plainLog(await readWhole((cursor, signal) => props.read(row.index, cursor, signal), abort.signal))}`);
  return parts.join("\n");
}
async function copyAll() {
  if (busy.value) return;
  busy.value = true;
  try {
    if (await copyPlainText(await allText())) toast(say("logs.copied"));
    else toast(say("action.copyFailed"), { tone: "error" });
  } catch (cause) { if (!abort.signal.aborted) toast(failureText(cause), { tone: "error" }); }
  finally { busy.value = false; }
}
async function downloadAll() {
  if (busy.value) return;
  busy.value = true;
  try { saveBlob(new Blob([await allText()], { type: "text/plain;charset=utf-8" }), `build-${props.run.build_id}.txt`); }
  catch (cause) { if (!abort.signal.aborted) toast(failureText(cause), { tone: "error" }); }
  finally { busy.value = false; }
}
const toolItems = computed(() => [
  { key: "copy", label: say("build.copyAll"), icon: Copy, disabled: busy.value || !printing.value.length },
  { key: "download", label: say("build.downloadAll"), icon: Download, disabled: busy.value || !printing.value.length },
]);
function onTool(key: string) {
  if (key === "copy") void copyAll();
  else void downloadAll();
}

// Coming in, the step it stopped at has the focus, where nothing else has it.
const list = ref<HTMLElement | null>(null);
onMounted(() => {
  void nextTick(() => {
    if (typeof document === "undefined") return;
    const active = document.activeElement;
    if (active && active !== document.body && active.isConnected && active.getClientRects().length) return;
    list.value?.querySelector<HTMLElement>(`[data-step="${failedIndex.value}"] .toggle`)?.focus();
  });
});
</script>

<template>
  <div class="build-detail" data-testid="web-service-build-log">
    <Teleport v-if="tools" defer :to="tools">
      <PgMenu v-if="phone" :items="toolItems" :label="say('moreNamed', { name: say('build.output') })" placement="bottom-end" @select="onTool">
        <template #trigger="{ props: bind }"><PgIconButton v-bind="bind" :size="28" :label="say('moreNamed', { name: say('build.output') })" :tip="say('more')" data-testid="web-service-build-tools"><More /></PgIconButton></template>
      </PgMenu>
      <template v-else>
        <PgIconButton :size="28" :label="say('build.copyAll')" :disabled="busy || !printing.length" data-testid="web-service-build-copy" @click="copyAll"><Copy /></PgIconButton>
        <PgIconButton :size="28" :label="say('build.downloadAll')" :disabled="busy || !printing.length" data-testid="web-service-build-download" @click="downloadAll"><Download /></PgIconButton>
      </template>
    </Teleport>
    <div class="scroll">
      <header class="summary" :class="`is-${state}`">
        <p class="first">
          <span class="lead" aria-hidden="true">
            <Fail v-if="state === 'failed'" class="bad" />
            <Warning v-else-if="state === 'rolledBack'" class="warn" />
            <Check v-else-if="state === 'succeeded'" class="ok" />
            <StatusDot v-else :tone="state === 'running' ? 'starting' : 'stopped'" />
          </span>
          <strong class="headline">{{ headline }}</strong>
          <span v-if="aside" class="aside">{{ aside }}</span>
        </p>
        <p v-if="meta" class="line">{{ meta }}</p>
        <p v-if="after" class="line after">{{ after }}</p>
        <div v-if="state === 'rolledBack' || run.steps[failedIndex]?.kind === 'start'" class="acts"><PgButton size="sm" @click="emit('logs')">{{ say('build.seeStartLog') }}</PgButton></div>
      </header>

      <ol ref="list" class="steps" :aria-label="say('build.steps')">
        <li v-for="row in rows" :key="row.index" class="step" :class="`is-${row.step.state}`" :data-step="row.index">
          <component :is="row.prints ? 'button' : 'div'" :type="row.prints ? 'button' : undefined" class="line-row" :class="{ toggle: row.prints }" :aria-expanded="row.prints ? open.has(row.index) : undefined" :aria-controls="row.prints && open.has(row.index) ? `${uid}-${row.index}` : undefined" @click="row.prints && toggle(row.index)">
            <span class="chevron" aria-hidden="true"><ChevronRight v-if="row.prints" :class="{ turned: open.has(row.index) }" /></span>
            <span class="mark" aria-hidden="true">
              <Check v-if="row.step.state === 'succeeded'" class="ok" />
              <Fail v-else-if="row.step.state === 'failed'" class="bad" />
              <StatusDot v-else :tone="row.step.state === 'running' ? 'starting' : 'stopped'" />
            </span>
            <span class="name">{{ row.name }}<span v-if="row.reads" class="pg-sr-only">{{ say('separator') }}{{ row.reads }}</span></span>
            <span v-if="row.command" class="command">{{ row.command }}</span>
            <span class="gap" />
            <span class="note">{{ row.note }}</span>
          </component>
          <div v-if="row.prints && open.has(row.index)" :id="`${uid}-${row.index}`" class="body" :class="{ card: row.index === failedIndex }">
            <template v-if="row.index === failedIndex">
              <template v-if="failures.length">
                <p class="tests">{{ say('build.tests', { passed: run.tests?.passed ?? 0, failed: run.tests?.failed ?? 0, skipped: run.tests?.skipped ?? 0 }) }}</p>
                <ul class="failures"><li v-for="(failure, at) in failures.slice(0, 8)" :key="at"><span class="failure-name">{{ [failure.suite, failure.name].filter(Boolean).join(' › ') }}</span><span v-if="failure.message" class="failure-text">{{ failure.message }}</span></li></ul>
              </template>
              <MissingDeps v-if="run.missing?.length" :run="run" :admin="panel?.admin.value" :name="name" :version="versionLabel" :download="missingList" />
              <div class="tail-head" :class="{ spaced: run.missing?.length || failures.length }">
                <span class="tail-title">{{ say(whole.has(row.index) || !excerpt.length ? 'build.stepOutput' : 'build.lastLines') }}</span>
                <button v-if="excerpt.length && !whole.has(row.index)" type="button" class="link" data-testid="web-service-build-whole" @click="showWhole(row.index)">{{ say('build.wholeStep') }}</button>
              </div>
              <div v-if="excerpt.length && !whole.has(row.index)" class="excerpt" role="group" tabindex="0" :aria-label="say('build.lastLines')"><LogLines :lines="excerptLines" nowrap /></div>
              <OutputStep v-else class="output" bare :step="row.step" :steps="run.steps" :index="row.index" :live="!ended && row.step.state === 'running'" :read="read" />
              <div v-if="!run.missing?.length && ask" class="acts"><PgButton size="sm" data-testid="web-service-build-fix" @click="askToFix">{{ say('build.fix') }}</PgButton></div>
            </template>
            <OutputStep v-else class="output" bare :step="row.step" :steps="run.steps" :index="row.index" :live="!ended && row.step.state === 'running'" :read="read" />
          </div>
        </li>
      </ol>
    </div>
  </div>
</template>

<style scoped>
.build-detail { display: flex; flex-direction: column; min-height: 0; font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); }
.scroll { flex: 1 1 auto; min-height: 0; overflow: auto; overscroll-behavior: contain; padding: 14px 16px 16px; }
.summary p { margin: 0; min-width: 0; }
.first { display: flex; align-items: center; gap: 8px; }
.lead { flex: 0 0 16px; display: flex; align-items: center; justify-content: center; width: 16px; height: 16px; }
.lead svg { width: 16px; height: 16px; }
.headline { flex: 1 1 auto; min-width: 0; font-weight: 600; overflow-wrap: anywhere; }
.aside { flex: none; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); font-variant-numeric: tabular-nums; white-space: nowrap; }
.line { margin-top: 2px !important; padding-inline-start: 24px; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); overflow-wrap: anywhere; }
.line.after { color: var(--el-text-color-regular); }
.summary .acts { padding-inline-start: 24px; }
.ok { color: var(--pg-success-text); }
.bad { color: var(--pg-danger-text); }
.warn { color: var(--pg-warning-text); }
.steps { display: flex; flex-direction: column; margin: 14px 0 0; padding: 0; list-style: none; }
.step { display: flex; flex-direction: column; min-width: 0; }
.line-row { display: flex; align-items: center; gap: 6px; width: calc(100% + 4px); min-height: 28px; margin-inline-start: -4px; padding: 0; border: 0; border-radius: var(--pg-radius-tag); background: none; color: inherit; font: inherit; text-align: start; min-width: 0; }
.toggle { cursor: pointer; }
.toggle:hover { background: var(--el-fill-color-lighter); }
.toggle:focus-visible { outline: 2px solid var(--el-color-primary); outline-offset: 0; }
.chevron { flex: 0 0 14px; display: flex; align-items: center; justify-content: center; width: 14px; height: 14px; color: var(--el-text-color-secondary); }
.chevron svg { width: 14px; height: 14px; transition: transform var(--pg-dur-fast) var(--pg-ease); }
.chevron .turned { transform: rotate(90deg); }
.mark { flex: 0 0 16px; display: flex; align-items: center; justify-content: center; width: 16px; height: 16px; margin-inline-start: 2px; }
.mark svg { width: 16px; height: 16px; }
.name { flex: none; color: var(--el-text-color-secondary); }
.is-succeeded .name { color: var(--el-text-color-regular); }
.is-running .name, .is-failed .name { color: var(--el-text-color-primary); font-weight: 500; }
.command { min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; color: var(--el-text-color-secondary); font-family: var(--pg-mono); font-size: var(--pg-font-note); line-height: var(--pg-line-aux); }
.gap { flex: 1 1 auto; }
.note { flex: none; padding-inline-end: 2px; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); font-variant-numeric: tabular-nums; white-space: nowrap; }
.body { display: flex; flex-direction: column; min-width: 0; margin: 2px 0 6px 20px; }
.body.card { padding: 12px; border: 1px solid var(--el-border-color-light); border-radius: var(--pg-radius-card); }
.tail-head { display: flex; align-items: center; gap: 8px; min-height: 24px; }
.tail-head.spaced { margin-top: 12px; }
.tail-title { flex: 1 1 auto; min-width: 0; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); font-weight: 600; }
.link { flex: none; min-height: 24px; margin-inline-end: -6px; padding: 0 6px; border: 0; border-radius: var(--pg-radius-tag); background: none; color: var(--el-text-color-regular); font: inherit; font-size: var(--pg-font-note); line-height: var(--pg-line-note); white-space: nowrap; cursor: pointer; }
.link:hover { background: var(--el-fill-color-light); color: var(--el-text-color-primary); }
.link:focus-visible { outline: 2px solid var(--el-color-primary); outline-offset: 1px; }
.excerpt { margin: 6px 0 0; padding: 10px 12px; overflow: auto; border-radius: var(--pg-radius-control); background: var(--el-fill-color-lighter); color: var(--el-text-color-regular); font: var(--pg-font-note)/var(--pg-line-note) var(--pg-mono); }
.excerpt:focus-visible { outline: 2px solid var(--el-color-primary); outline-offset: -2px; }
.output { padding: 8px 12px; border-radius: var(--pg-radius-control); background: var(--el-fill-color-lighter); max-height: 60vh; overflow: auto; }
.card .output { margin-top: 6px; }
.tests { margin: 0 0 4px; color: var(--el-text-color-regular); }
.failures { display: flex; flex-direction: column; gap: 4px; margin: 0 0 4px; padding: 0; list-style: none; }
.failures li { display: flex; flex-direction: column; min-width: 0; padding: 6px 10px; border-radius: var(--pg-radius-control); background: var(--el-fill-color-lighter); overflow-wrap: anywhere; }
.failure-name { font-family: var(--pg-mono); font-size: var(--pg-font-note); line-height: var(--pg-line-note); }
.failure-text { color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); }
.acts { display: flex; flex-wrap: wrap; align-items: center; gap: 8px; margin-top: 10px; }
/* On a phone what opens a step is thumb-high; the lines of the others keep their height. */
@media (max-width: 599px) {
  .toggle { min-height: 44px; }
  .link { min-height: 44px; }
}
@media (prefers-reduced-motion: reduce) { .chevron svg { transition: none; } }
@media (forced-colors: active) { :deep(.pg-dot) { forced-color-adjust: none; } }
</style>
