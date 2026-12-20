<script setup lang="ts">
import { computed, onBeforeUnmount, ref } from "vue";
import { useI18n } from "vue-i18n";
import { Check, Code, Database, DocumentChecked, Play, Refresh, Table, Workflow } from "@/components/icons/lineIcons";

const { t } = useI18n();
const nodes = computed(() => [
  { icon: Table, type: "XLSX", name: t("landingWorkflow.bill"), input: t("landingWorkflow.source"), output: t("landingWorkflow.rows") },
  { icon: Database, type: "MCP", name: t("landingWorkflow.orders"), input: "orders.list", output: t("landingWorkflow.records") },
  { icon: Code, type: "Python", name: t("landingWorkflow.compare"), input: t("landingWorkflow.amounts"), output: t("landingWorkflow.matched") + " · " + t("landingWorkflow.review") },
  { icon: DocumentChecked, type: "XLSX", name: t("landingWorkflow.export"), input: t("landingWorkflow.review"), output: t("landingTour.workflow.file") },
]);
const selected = ref(2);
const inspected = computed(() => nodes.value[selected.value]);
const step = ref(-1);
const complete = computed(() => step.value === nodes.value.length);
const running = computed(() => step.value >= 0 && !complete.value);
let timer: number | undefined;

// This is a local playback. Never read a file or contact an MCP service.
function run() {
  if (running.value) return;
  selected.value = step.value = 0;
  function advance() {
    step.value++;
    if (complete.value) return;
    selected.value = step.value;
    timer = window.setTimeout(advance, 800);
  }
  timer = window.setTimeout(advance, 800);
}
onBeforeUnmount(() => window.clearTimeout(timer));
</script>

<template>
  <div class="landing-workflow">
    <div class="wf-bar">
      <strong><Workflow aria-hidden="true" />{{ t("landingTour.workflow.role") }}</strong>
      <span class="wf-status" role="status">
        <template v-if="running">{{ t("agentWorkflow.status.running") }} {{ step + 1 }} / {{ nodes.length }}</template>
        <template v-else-if="complete">{{ t("agentWorkflow.status.completed") }} · {{ t("landingWorkflow.review") }}</template>
        <template v-else>{{ t("landingWorkflow.hint") }}</template>
      </span>
      <button type="button" class="wf-run" :disabled="running" @click="run">
        <component :is="complete || running ? Refresh : Play" aria-hidden="true" />
        {{ running ? t("agentWorkflow.status.running") : complete ? t("landingWorkflow.again") : t("landingWorkflow.run") }}
      </button>
    </div>
    <div class="wf-stage">
      <div class="wf-graph">
        <button v-for="(node, i) in nodes" :key="i" type="button" class="wf-node"
          :class="{ active: step === i, done: step > i }" :aria-pressed="selected === i" @click="selected = i">
          <span class="wf-type"><component :is="node.icon" aria-hidden="true" />{{ node.type }}
            <Check v-if="step > i" class="wf-check" aria-hidden="true" />
            <span v-else>0{{ i + 1 }}</span>
          </span>
          <strong>{{ node.name }}</strong>
        </button>
        <svg class="wf-merge" viewBox="0 0 100 100" preserveAspectRatio="none" aria-hidden="true">
          <path class="across" d="M0 25 C52 25 48 45 100 45" :class="{ flowing: step === 0, passed: step > 0 }" />
          <path class="across" d="M0 75 C52 75 48 55 100 55" :class="{ flowing: step === 1, passed: step > 1 }" />
          <path class="down" d="M25 0 C25 56 42 42 42 100" :class="{ flowing: step === 0, passed: step > 0 }" />
          <path class="down" d="M75 0 C75 56 58 42 58 100" :class="{ flowing: step === 1, passed: step > 1 }" />
        </svg>
        <svg class="wf-exit" viewBox="0 0 100 100" preserveAspectRatio="none" aria-hidden="true">
          <path class="across" d="M0 50 H100" :class="{ flowing: step === 2, passed: step > 2 }" />
          <path class="down" d="M50 0 V100" :class="{ flowing: step === 2, passed: step > 2 }" />
        </svg>
      </div>
    </div>
    <div class="wf-detail" aria-live="polite">
      <div><small>0{{ selected + 1 }} / {{ inspected.type }}</small><b>{{ inspected.name }}</b></div>
      <div><small>{{ t("studioLandingLabels.input") }}</small>{{ inspected.input }}</div>
      <div><small>{{ t("studioLandingLabels.output") }}</small>{{ inspected.output }}</div>
    </div>
  </div>
</template>

<style scoped>
.landing-workflow {
  container-type: inline-size;
  background: #fff;
  color: #233f47;
  font: 0.875rem / 1.5 var(--sans, sans-serif);
  overflow-wrap: anywhere;
}
.landing-workflow *, .landing-workflow *::after { box-sizing: border-box; }
button { cursor: pointer; font: inherit; color: inherit; }
button:focus-visible { outline: 2px solid #176994; outline-offset: 4px; }
.wf-bar, .wf-bar strong, .wf-run, .wf-type { display: flex; align-items: center; gap: 8px; }
.wf-bar { padding: 14px 24px; gap: 18px; flex-wrap: wrap; }
.wf-bar strong { font-size: 1rem; margin-right: auto; }
.wf-bar svg { width: 18px; height: 18px; flex-shrink: 0; }
.wf-status { color: #5b7374; font-size: 0.8125rem; }
.wf-run {
  background: #204552;
  color: #fff;
  border: none;
  border-radius: var(--pg-radius-control);
  padding: 8px 16px;
  min-height: 36px;
}
.wf-run:hover { background: #196a85; }
.wf-run:disabled { cursor: progress; background: #48696e; }

.wf-stage {
  padding: 21px 6%;
  border-block: 1px solid #dbe4df;
  background: radial-gradient(#cad8d4 .9px, transparent 1px) center / 16px 16px #f4f8f6;
}
.wf-graph {
  display: grid;
  grid-template-columns: 1fr 12% 1fr 12% 1fr;
  grid-template-rows: repeat(2, 1fr);
  min-height: 222px;
  max-width: 920px;
  margin: auto;
  align-items: center;
}
.wf-node {
  --accent: #317653;
  position: relative;
  z-index: 1;
  min-width: 0;
  text-align: left;
  padding: 13px 16px;
  background: #fff;
  border-radius: var(--pg-radius-card);
  border: 1px solid #c5d4d0;
  box-shadow: 0 3px 9px #1e494309;
  transition: border-color .2s, box-shadow .2s;
}
.wf-node:nth-child(1) { grid-area: 1 / 1; }
.wf-node:nth-child(2) { grid-area: 2 / 1; --accent: #27739c; }
.wf-node:nth-child(3) { grid-area: 1 / 3 / span 2; --accent: #6659a6; }
.wf-node:nth-child(4) { grid-area: 1 / 5 / span 2; --accent: #a26b1e; }
.wf-node strong { font-size: 0.9375rem; font-weight: 600; }
.wf-type { font: 0.75rem / 1.2 var(--mono, monospace); color: #5d7274; margin-bottom: 7px; }
.wf-type svg { width: 26px; height: 26px; flex-shrink: 0; color: var(--accent); }
.wf-type svg:first-child {
  padding: 4px;
  border-radius: var(--pg-radius-tag);
  background: color-mix(in srgb, var(--accent) 11%, white);
}
.wf-type span, .wf-type .wf-check { margin-left: auto; }
.wf-type .wf-check { width: 18px; height: 18px; color: #147554; }
.wf-node.done { border-color: #77b099; }
.wf-node:hover { border-color: #34748f; }
.wf-node[aria-pressed=true], .wf-node.active {
  border-color: #2783a3;
  box-shadow: 0 0 0 3px #358eae21, 0 6px 18px #24789816;
}
.wf-node.active { background: #edf8fc; }

.wf-merge, .wf-exit {
  overflow: visible;
  width: 100%;
  height: 100%;
  min-width: 0;
  min-height: 0;
  grid-area: 1 / 2 / span 2;
  stroke: #8ba59f;
  stroke-width: 1.75;
  fill: none;
}
.wf-exit { grid-column: 4; }
.wf-graph path { vector-effect: non-scaling-stroke; }
.down { display: none; }
.passed { stroke: #439574; }
.flowing { stroke: #2078a8; stroke-dasharray: 6 4; }
.wf-node:not(:last-of-type)::after {
  content: "";
  display: block;
  position: absolute;
  right: -5px;
  top: calc(50% - 4px);
  width: 8px;
  height: 8px;
  border: 2px solid #839e98;
  background: white;
  border-radius: 50%;
}
.wf-node.active::after { border-color: #2078a8; }
.wf-node.done::after { border-color: #439574; }
.wf-detail {
  display: grid;
  grid-template-columns: 1fr 1.5fr 1.5fr;
  padding: 18px 0;
  min-height: 88px;
}
.wf-detail div { padding-inline: clamp(12px, 3cqw, 36px); border-left: 1px solid #dbe5e2; }
.wf-detail div:first-child { border: none; }
.wf-detail small { display: block; color: #617476; margin-bottom: 6px; font-size: 0.75rem; }
@media (prefers-reduced-motion: no-preference) {
  .motion-enabled .wf-run:disabled svg { animation: wf-spin .8s linear 4; }
  .motion-enabled .flowing { animation: wf-transfer .4s linear 2; }
}
@keyframes wf-spin { to { transform: rotate(360deg); } }
@keyframes wf-transfer { to { stroke-dashoffset: -20; } }

@container (max-width: 680px) {
  .wf-bar { padding: 12px; gap: 8px; }
  .wf-run { padding-inline: 10px; }
  .wf-status { order: 3; width: 100%; }
  .wf-stage { padding: 16px 12px; }
  .wf-graph {
    grid-template-columns: repeat(2, minmax(0,1fr));
    grid-template-rows: auto 36px auto 28px auto;
  }
  .wf-node { padding: 10px; }
  .wf-node strong { font-size: 0.8125rem; }
  .wf-node:nth-child(1) { margin-right: 5px; align-self: stretch; }
  .wf-node:nth-child(2) { grid-area: 1 / 2; margin-left: 5px; align-self: stretch; }
  .wf-node:nth-child(3) { grid-area: 3 / 1 / auto / span 2; margin-inline: 12%; }
  .wf-node:nth-child(4) { grid-area: 5 / 1 / auto / span 2; margin-inline: 12%; }
  .wf-node:not(:last-of-type)::after { top: auto; bottom: -5px; right: calc(50% - 4px); }
  .wf-merge { grid-area: 2 / 1 / auto / span 2; }
  .wf-exit { grid-area: 4 / 1 / auto / span 2; }
  .down { display: block; }
  .across { display: none; }
  .wf-detail { grid-template-columns: 1fr 1fr; font-size: 0.8125rem; }
  .wf-detail div:first-child { grid-column: 1/-1; display: flex; align-items: baseline; gap: 12px; margin-bottom: 6px; }
}
</style>
