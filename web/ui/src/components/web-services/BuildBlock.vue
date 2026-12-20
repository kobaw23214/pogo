<script setup lang="ts">
import { computed, inject } from "vue";
import { useI18n } from "vue-i18n";
import { failureText } from "@/api/webServiceErrors";
import type { BuildRun } from "@/api/webUnits";
import { PgButton, toast } from "@/components/base";
import { ChatSquare, Fail, Warning } from "@/components/icons/lineIcons";
import BuildSteps from "./BuildSteps.vue";
import { useBuildSummary } from "./buildSummary";
import LogLines from "./LogLines.vue";
import { highlightLines } from "./logHighlight";
import { errorLines } from "./logLines";
import { canSwitch, fixDraft, switchDraft } from "./missingDeps";
import { askAgentKey } from "./panelKey";
import { useServiceWords } from "./useServiceWords";

/**
 * The build at the top of a service's versions (ui-details 52): what it is
 * doing while it runs; when it did not pass, the lines that say why, and that
 * the version in use runs on; when the new version did not start, what it was
 * gone back to and how long nothing answered. One that missed dependencies
 * names the first of them, and its page (59) has the rest.
 *
 * `version` is the one it is for, where there are versions; `running` the one
 * that went on running.
 */
const props = defineProps<{
  run: BuildRun;
  now: number;
  version?: number;
  running?: number;
  /** The service's current version, running or not. */
  current?: number;
  /** Nothing of the service runs: there is no earlier version to say goes on. */
  idle?: boolean;
  note?: string;
  /** How to stop it, where that can be asked for. */
  cancel?: () => Promise<BuildRun>;
  /** The page can show what it printed. */
  output?: boolean;
  /** The service's name, for what the Agent is asked. */
  name?: string;
  /** What a version is called (versionLabel.ts), as the page knows its versions. */
  named?: (n: number) => string;
}>();
const emit = defineEmits<{ output: []; logs: []; changed: [run: BuildRun] }>();
const { t } = useI18n();
const { say, stepName } = useServiceWords();
/** Puts what the Agent is to be asked into the conversation's input box, where there is one. */
const ask = inject(askAgentKey, null);
const summary = useBuildSummary(() => ({ run: props.run, now: props.now, version: props.version, running: props.running, current: props.current, idle: props.idle, named: props.named }));
const { ended, over, rollback, failedStep, goesOn, standsStill, restored, fate, elapsed, title, reason, stoppedAt } = summary;
const excerpt = computed(() => props.run.excerpt ? errorLines(props.run.excerpt) : []);
const tests = computed(() => props.run.tests);
const failures = computed(() => tests.value?.failures ?? []);
const missing = computed(() => props.run.missing ?? []);
/** How it ended, and how many dependencies it did not get where it missed some. */
const failed = computed(() => missing.value.length ? say("build.missing.titled", { title: summary.failed.value, n: missing.value.length }, missing.value.length) : summary.failed.value);
const kindName = (kind: string) => (["maven", "go", "pypi", "npm"].includes(kind) ? t(`webServiceSettings.repos.name.${kind}`) : kind);
const about = computed(() => ({ name: props.name ?? "", version: props.version ? summary.named(props.version) : undefined }));
function askToSwitch() { ask?.(switchDraft(missing.value, about.value, say)); }
function askToFix() { ask?.(fixDraft({ ...about.value, step: failedStep.value ? stepName(failedStep.value, props.run.steps) : "" }, say)); }
/** The lines of an excerpt, coloured as the whole output is. */
const excerptLines = computed(() => highlightLines(excerpt.value.join("\n")));
const cancellable = computed(() => !!props.cancel && !ended.value && props.run.state !== "activating");
async function stop() {
  if (!props.cancel) return;
  try { emit("changed", await props.cancel()); }
  catch (cause) { toast(failureText(cause), { tone: "error" }); }
}
</script>

<template>
  <section class="build" data-testid="web-service-build" :aria-label="title">
    <!-- 正在做 -->
    <template v-if="!over">
      <div class="top"><h4>{{ title }}</h4><span class="aside">{{ say('build.elapsed', { time: elapsed }) }}</span><PgButton v-if="cancellable" variant="text" size="sm" class="small" data-testid="web-service-build-cancel" @click="stop">{{ say('build.cancel') }}</PgButton></div>
      <p v-if="note" class="sub small-line">{{ note }}</p>
      <BuildSteps :run="run" :now="now" class="list" />
      <button v-if="output" type="button" class="link" data-testid="web-service-build-output" @click="emit('output')">{{ say('build.seeOutput') }}</button>
    </template>

    <!-- 没启动起来，已退回 -->
    <template v-else-if="rollback">
      <div class="top"><Warning class="mark warn" /><h4>{{ restored }}</h4></div>
      <p class="sub">{{ fate }}</p>
      <div class="acts"><PgButton size="sm" @click="emit('logs')">{{ say('build.seeStartLog') }}</PgButton></div>
    </template>

    <!-- 没过 -->
    <template v-else-if="run.state !== 'cancelled'">
      <div class="top"><Fail class="mark bad" /><h4>{{ failed }}</h4><span v-if="stoppedAt" class="aside">{{ stoppedAt }}</span></div>
      <p v-if="goesOn" class="sub small-line">{{ goesOn }}</p>
      <p v-if="standsStill" class="sub">{{ standsStill }}</p>
      <p v-else-if="run.error && !excerpt.length && !failures.length && !missing.length" class="sub">{{ reason(run.error) }}</p>
      <template v-if="missing.length">
        <ul class="misses" data-testid="web-service-build-missing">
          <li v-for="(item, index) in missing.slice(0, 2)" :key="index" class="miss"><span class="kind">{{ kindName(item.kind) }}</span><span class="miss-name">{{ item.name }}</span><span v-if="item.version" class="miss-version">{{ item.version }}</span></li>
        </ul>
        <div class="acts">
          <PgButton v-if="output" variant="solid" size="sm" data-testid="web-service-build-output" @click="emit('output')">{{ say('build.missing.seeWhich') }}</PgButton>
          <PgButton v-if="ask && canSwitch(missing)" size="sm" data-testid="web-service-build-missing-ask" @click="askToSwitch"><template #icon><ChatSquare /></template>{{ say('build.missing.next.switchAsk') }}</PgButton>
        </div>
      </template>
      <template v-else>
        <template v-if="failures.length">
          <p class="sub">{{ say('build.tests', { passed: tests?.passed ?? 0, failed: tests?.failed ?? 0, skipped: tests?.skipped ?? 0 }) }}</p>
          <ul class="failures"><li v-for="(failure, index) in failures.slice(0, 8)" :key="index"><span class="failure-name">{{ [failure.suite, failure.name].filter(Boolean).join(' › ') }}</span><span v-if="failure.message" class="failure-text">{{ failure.message }}</span></li></ul>
        </template>
        <div v-if="excerpt.length" class="excerpt" role="group" tabindex="0" :aria-label="say('build.lastLines')"><LogLines :lines="excerptLines" nowrap /></div>
        <div class="acts">
          <PgButton v-if="ask && failedStep && failedStep.kind !== 'start'" variant="solid" size="sm" data-testid="web-service-build-fix" @click="askToFix">{{ say('build.fix') }}</PgButton>
          <PgButton v-if="output" size="sm" data-testid="web-service-build-output" @click="emit('output')">{{ say('build.fullOutput') }}</PgButton>
          <PgButton v-if="failedStep?.kind === 'start'" size="sm" @click="emit('logs')">{{ say('build.seeStartLog') }}</PgButton>
        </div>
      </template>
    </template>

    <p v-else class="sub flat">{{ summary.said('cancelled') }}</p>
  </section>
</template>

<style scoped>
.build { display: flex; flex-direction: column; min-width: 0; padding: 12px 12px 10px 16px; border-bottom: 1px solid var(--el-border-color-extra-light); font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); }
.top { display: flex; align-items: center; gap: 8px; min-height: 24px; min-width: 0; }
.top h4 { flex: 1 1 auto; min-width: 0; margin: 0; font-size: inherit; line-height: inherit; font-weight: 600; overflow-wrap: anywhere; }
.aside { flex: none; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); font-variant-numeric: tabular-nums; white-space: nowrap; }
.small { height: 24px; padding: 0 6px; font-size: var(--pg-font-note); line-height: var(--pg-line-note); }
.mark { flex: none; width: 16px; height: 16px; }
.bad { color: var(--pg-danger-text); }
.warn { color: var(--pg-warning-text); }
.sub { margin: 2px 0 0; color: var(--el-text-color-regular); overflow-wrap: anywhere; }
.small-line { color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); }
.flat { margin: 0; color: var(--el-text-color-secondary); }
.list { margin-top: 6px; }
.link { align-self: flex-start; min-height: 24px; margin: 2px 0 0 -6px; padding: 0 6px; border: 0; border-radius: var(--pg-radius-tag); background: none; color: var(--pg-accent-text); font: inherit; font-size: var(--pg-font-note); line-height: var(--pg-line-note); cursor: pointer; }
.link:hover { background: var(--el-fill-color-light); }
.link:focus-visible { outline: 2px solid var(--el-color-primary); outline-offset: 1px; }
.excerpt { margin: 8px 0 0; padding: 10px 12px; overflow: auto; border-radius: var(--pg-radius-control); background: var(--el-fill-color-lighter); color: var(--el-text-color-regular); font: var(--pg-font-note)/var(--pg-line-note) var(--pg-mono); }
.excerpt:focus-visible { outline: 2px solid var(--el-color-primary); outline-offset: -2px; }
.failures { display: flex; flex-direction: column; gap: 4px; margin: 6px 0 0; padding: 0; list-style: none; }
.failures li { display: flex; flex-direction: column; min-width: 0; padding: 6px 10px; border-radius: var(--pg-radius-control); background: var(--el-fill-color-lighter); overflow-wrap: anywhere; }
.failure-name { font-family: var(--pg-mono); font-size: var(--pg-font-note); line-height: var(--pg-line-note); }
.failure-text { color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); }
.misses { display: flex; flex-direction: column; margin: 8px 0 0; padding: 0; list-style: none; }
.miss { display: flex; align-items: center; gap: 8px; min-height: 28px; min-width: 0; }
.kind { flex: none; display: inline-flex; align-items: center; height: 20px; padding: 0 6px; box-sizing: border-box; border: 1px solid var(--el-border-color); border-radius: var(--pg-radius-tag); color: var(--el-text-color-regular); font-size: var(--pg-font-note); line-height: var(--pg-line-note); white-space: nowrap; }
.miss-name { flex: 1 1 auto; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; font-family: var(--pg-mono); font-size: var(--pg-font-note); line-height: var(--pg-line-note); }
.miss-version { flex: none; color: var(--el-text-color-secondary); font-family: var(--pg-mono); font-size: var(--pg-font-note); line-height: var(--pg-line-note); }
.acts { display: flex; flex-wrap: wrap; align-items: center; gap: 8px; margin-top: 10px; }
.acts:empty { display: none; }
</style>
