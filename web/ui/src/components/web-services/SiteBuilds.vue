<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from "vue";
import { webSitesApi, buildOver, type BuildRun } from "@/api/webUnits";
import { PgButton } from "@/components/base";
import BuildBlock from "./BuildBlock.vue";
import BuildSteps from "./BuildSteps.vue";
import { Fail } from "@/components/icons/lineIcons";
import { serviceEnded, type ServiceItem } from "./model";
import { useServiceWords } from "./useServiceWords";
import type { useSiteBuilds } from "./useSiteBuilds";
import { useWebServicesPanelState } from "./useWebServicesPanel";

/** What was built for a conversation's own service: the newest with its steps, the ones before it a line each. */
const props = defineProps<{ item: ServiceItem; builds: ReturnType<typeof useSiteBuilds> }>();
const panel = useWebServicesPanelState();
const { say, when, seconds } = useServiceWords();
const now = ref(Date.now());
const clock = setInterval(() => { now.value = Date.now(); }, 1000);
onBeforeUnmount(() => clearInterval(clock));
const runs = computed(() => props.builds.runs.value);
const newest = computed<BuildRun | undefined>(() => runs.value[0]);
const earlier = computed(() => runs.value.slice(1));
const ended = computed(() => serviceEnded(props.item.state));
const took = (run: BuildRun) => seconds(Math.max(0, (Date.parse(run.finished_at || run.updated_at) - Date.parse(run.created_at)) / 1000));
const word = (run: BuildRun) => say(!buildOver(run) ? "build.state.running" : run.rollback ? "build.state.rolledBack" : `build.state.${run.state === "succeeded" ? "succeeded" : run.state === "cancelled" ? "cancelled" : "failed"}`);
const output = (run: BuildRun) => panel.go({ kind: "site", id: props.item.id, tab: "builds", output: run.build_id });
async function cancel() { return webSitesApi.cancelBuild(panel.sessionId.value!, props.item.id, newest.value!.build_id); }
watch(() => props.item.build?.build_id, () => void props.builds.load());
</script>

<template>
  <div class="builds" data-testid="web-service-builds">
    <div v-if="!builds.loaded.value && builds.error.value" class="state" role="alert"><Fail class="state-fail" /><p class="state-body">{{ builds.error.value }}</p><PgButton @click="builds.load">{{ say('retry') }}</PgButton></div>
    <p v-else-if="!builds.loaded.value" class="none" role="status">{{ say('loading') }}</p>
    <p v-else-if="!newest" class="none">{{ say('build.none') }}</p>
    <template v-else>
      <BuildBlock :name="item.name" v-if="newest.state !== 'succeeded'" :run="newest" :now="now" :idle="ended" :cancel="panel.sessionId.value ? cancel : undefined" output @output="output(newest)" @logs="panel.go({ kind: 'site', id: item.id, tab: 'logs' })" @changed="run => panel.acceptBuild(item.serviceId, run)" />
      <section v-else class="done">
        <div class="done-top"><h4>{{ word(newest) }}</h4><span class="aside">{{ [took(newest), when(newest.created_at, now)].filter(Boolean).join(' · ') }}</span></div>
        <BuildSteps :run="newest" :now="now" />
        <p v-if="newest.tests" class="tests">{{ say('build.tests', { passed: newest.tests.passed, failed: newest.tests.failed, skipped: newest.tests.skipped }) }}</p>
        <button type="button" class="link" data-testid="web-service-build-output" @click="output(newest)">{{ say('build.seeOutput') }}</button>
      </section>
      <section v-if="earlier.length" class="earlier">
        <h4>{{ say('build.earlier') }}</h4>
        <button v-for="run in earlier" :key="run.build_id" type="button" class="row" @click="output(run)"><span class="word" :class="{ bad: run.state !== 'succeeded' && run.state !== 'cancelled' }">{{ word(run) }}</span><span class="aside">{{ [took(run), when(run.created_at, now)].filter(Boolean).join(' · ') }}</span></button>
      </section>
    </template>
  </div>
</template>

<style scoped>
.builds { overflow: auto; overscroll-behavior: contain; font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); }
.none { margin: 0; padding: 16px; color: var(--el-text-color-secondary); }
.done { display: flex; flex-direction: column; padding: 12px 12px 10px 16px; border-bottom: 1px solid var(--el-border-color-extra-light); }
.done-top { display: flex; align-items: center; gap: 8px; min-height: 24px; }
.done-top h4 { flex: 1 1 auto; margin: 0; font-size: inherit; line-height: inherit; font-weight: 600; }
.aside { flex: none; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); font-variant-numeric: tabular-nums; }
.tests { margin: 2px 0 0; color: var(--el-text-color-regular); }
.link { align-self: flex-start; min-height: 24px; margin: 2px 0 0 -6px; padding: 0 6px; border: 0; border-radius: var(--pg-radius-tag); background: none; color: var(--pg-accent-text); font: inherit; font-size: var(--pg-font-note); line-height: var(--pg-line-note); cursor: pointer; }
.link:hover { background: var(--el-fill-color-light); }
.link:focus-visible { outline: 2px solid var(--el-color-primary); outline-offset: 1px; }
.earlier h4 { display: flex; align-items: center; height: 32px; margin: 0; padding: 6px 16px 0; box-sizing: border-box; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); font-weight: 600; }
.row { display: flex; align-items: center; gap: 8px; width: 100%; min-height: 36px; padding: 0 12px 0 16px; border: 0; background: none; color: var(--el-text-color-primary); font: inherit; text-align: left; cursor: pointer; }
.row:hover { background: var(--el-fill-color-light); }
.row:focus-visible { outline: 2px solid var(--el-color-primary); outline-offset: -2px; }
.word { flex: 1 1 auto; min-width: 0; }
.bad { color: var(--pg-danger-text); }
.state { display: flex; flex-direction: column; align-items: center; justify-content: center; min-height: 200px; padding: 24px; text-align: center; }
.state-fail { width: 20px; height: 20px; color: var(--pg-danger-text); }
.state-body { max-width: 280px; margin: 8px 0 16px; color: var(--el-text-color-secondary); overflow-wrap: anywhere; }
</style>
