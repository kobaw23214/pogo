<script setup lang="ts">
import { computed, ref, watch } from "vue";
import type { UsageHistory, UsagePoint } from "@/api/webUnits";
import UsageChart from "./UsageChart.vue";
import { Table, Warning } from "@/components/icons/lineIcons";
import { against, usageMeasures, type Measure, type MeasureKey } from "./usageMeasures";
import { LIMIT_NEAR, nearest, peak, RANGES, rising, scale, segments, type Range } from "./usageSeries";
import { useUsageHistory } from "./useUsageHistory";
import { useServiceWords } from "./useServiceWords";

/**
 * What a service uses, the top of its 资源 page (ui-details 58; the user's
 * word on 11-27 put it there, not in the overview): CPU, memory and processes
 * over the last minutes as three small charts on one time axis, read together
 * (pointing at one shows that reading in all three heads), and how far each
 * is from its limit. The readings are the ones the main process takes at
 * every health round (about every five seconds), asked for again from the
 * last one while this is shown. An empty, waiting or failed state is one line
 * of words, never an empty axis.
 */
type Key = MeasureKey;
const props = defineProps<{
  /** What is measured; another one starts over. */
  source: string;
  load: (since: number, signal: AbortSignal) => Promise<UsageHistory>;
  /** The block's heading ("用量"). */
  title: string;
  /** The processors it may use, when known: CPU is drawn in processors. */
  cpuLimit?: number;
  /** It was stopped at its memory limit: the memory curve ends at the limit, in a red dot. */
  stoppedAtMemory?: boolean;
  /** Its limits are this person's to raise: a sentence near a limit offers it. */
  raisable?: boolean;
}>();
const emit = defineEmits<{ raise: [measure: Key] }>();
const { say, locale } = useServiceWords();

const RANGE_KEY = "pogo.webServices.usageRange";
const stored = (() => { try { return Number(localStorage.getItem(RANGE_KEY)); } catch { return 0; } })();
const range = ref<Range>((RANGES as readonly number[]).includes(stored) ? stored as Range : 15);
function setRange(value: Range) {
  range.value = value;
  try { localStorage.setItem(RANGE_KEY, String(value)); } catch { /* a remembered choice is a convenience */ }
}

const { points, measured, running, interval, error, loaded } = useUsageHistory(() => props.source, () => props.load);
watch(() => props.source, () => { hover.value = null; announced.value = ""; });

// ── what is drawn ───────────────────────────────────────────────────────────
const latest = computed(() => points.value[points.value.length - 1] as UsagePoint | undefined);
const to = computed(() => latest.value?.at ?? 0);
/** The chosen window, or less while there are fewer readings (a service just started): what there is spread
 * over the width, never less than two minutes of it, instead of a squeezed line at the right edge. */
const MIN_SPAN = 2 * 60_000;
const from = computed(() => Math.min(to.value - MIN_SPAN, Math.max(to.value - range.value * 60_000, points.value[0]?.at ?? 0)));
const shown = computed(() => points.value.filter(point => point.at >= from.value));
const hover = ref<number | null>(null);
const hovered = computed(() => hover.value === null ? undefined : shown.value[nearest(shown.value, hover.value)]);
const clock = (seconds: boolean) => new Intl.DateTimeFormat(locale.value, { hour: "2-digit", minute: "2-digit", ...(seconds ? { second: "2-digit" } : {}) });
const axisTime = (at: number) => clock(false).format(at), exactTime = (at: number) => clock(true).format(at);
const rangeWord = (value: Range) => value === 60 ? say("monitor.hour") : say("monitor.minutes", { n: value });

const measures = computed<Measure[]>(() => usageMeasures(say, locale.value, props.cpuLimit, latest.value));
/** Running at four fifths of a limit or more, now. */
const near = computed(() => new Set(running.value && latest.value ? measures.value.filter(measure => measure.limit && measure.value(latest.value!) >= measure.limit * LIMIT_NEAR).map(measure => measure.key) : []));
const stoppedHere = computed(() => !!props.stoppedAtMemory && !running.value && !!latest.value);
const charts = computed(() => {
  const reading = hovered.value ?? latest.value, intervalMs = interval.value * 1000;
  return measures.value.map((measure, index) => {
    const high = peak(points.value, measure.value, from.value);
    const { top, limit } = scale(high, measure.limit, measure.floor);
    const limitText = measure.limit ? measure.text(measure.limit) : "";
    const lines = segments(points.value, measure.value, intervalMs, from.value);
    const stopped = measure.key === "memory" && stoppedHere.value;
    const last = lines[lines.length - 1]?.[lines[lines.length - 1].length - 1];
    return {
      key: measure.key, label: measure.label, top, limitAt: limit, limitLabel: limit ? say("monitor.limit", { limit: limitText }) : undefined,
      value: reading ? against(measure.text(measure.value(reading)), limitText) : "–",
      tone: stopped ? "stopped" as const : near.value.has(measure.key) && !hovered.value ? "near" as const : undefined,
      status: stopped ? say("monitor.stoppedHere") : near.value.has(measure.key) && !hovered.value ? say("monitor.near") : "",
      near: (stopped || near.value.has(measure.key)) && limit !== undefined, end: stopped ? last : undefined,
      lines, axis: index === measures.value.length - 1,
      hoverValue: hovered.value ? measure.value(hovered.value) : undefined,
      tick: measure.text,
      summary: say("monitor.summary", { name: measure.label, range: rangeWord(range.value), now: latest.value ? measure.text(measure.value(latest.value)) : "–", peak: measure.text(high), limit: limitText ? say("monitor.summaryLimit", { limit: say("monitor.limit", { limit: limitText }) }) : "" }),
    };
  });
});
const caption = computed(() => hovered.value ? say("monitor.at", { time: exactTime(hovered.value.at) }) : say("monitor.recentEvery", { range: rangeWord(range.value), seconds: interval.value }));
const note = computed(() => {
  if (error.value) return say("monitor.failed", { reason: error.value });
  if (running.value || !latest.value) return "";
  return stoppedHere.value ? say("monitor.stoppedAtMemory", { time: axisTime(latest.value.at) }) : say("monitor.stopped", { time: exactTime(latest.value.at) });
});
/** A sentence for each measure near its limit: what happens at the limit, and the way to raise it. */
const warnings = computed(() => measures.value.filter(measure => near.value.has(measure.key)).map(measure => ({
  key: measure.key,
  text: measure.key === "memory" ? say(rising(points.value, measure.value, measure.limit!) ? "monitor.nearMemoryRising" : "monitor.nearMemory") : say(measure.key === "cpu" ? "monitor.nearCpu" : "monitor.nearPids"),
  action: say(measure.key === "memory" ? "overview.moreMemory" : measure.key === "cpu" ? "monitor.moreCpu" : "monitor.morePids"),
})));

// ── pointing and the keyboard ───────────────────────────────────────────────
const announced = ref("");
function point(at: number | null) {
  const list = shown.value;
  hover.value = at === null || !list.length ? null : list[nearest(list, at)].at;
}
function readout(found: UsagePoint) {
  return say("monitor.readout", { time: exactTime(found.at), values: measures.value.map(measure => `${measure.label} ${measure.text(measure.value(found))}`).join(say("monitor.separator")) });
}
function step(event: KeyboardEvent) {
  const list = shown.value;
  if (!list.length) return;
  let index = hover.value === null ? list.length - 1 : nearest(list, hover.value);
  switch (event.key) {
    case "ArrowLeft": index = hover.value === null ? index : Math.max(0, index - 1); break;
    case "ArrowRight": index = Math.min(list.length - 1, index + 1); break;
    case "Home": index = 0; break;
    case "End": index = list.length - 1; break;
    case "Escape": if (hover.value === null) return; hover.value = null; announced.value = ""; event.preventDefault(); return;
    default: return;
  }
  event.preventDefault();
  hover.value = list[index].at;
  announced.value = readout(list[index]);
}

// ── the same readings as a table ────────────────────────────────────────────
const tableOpen = ref(false);
const TABLE_ROWS = 60;
const rows = computed(() => shown.value.slice(-TABLE_ROWS).reverse().map(found => ({
  at: found.at, time: exactTime(found.at), values: measures.value.map(measure => measure.text(measure.value(found))),
})));
const tableWord = computed(() => say(tableOpen.value ? "monitor.hideTable" : "monitor.table"));
</script>

<template>
  <section class="monitor" data-testid="web-service-usage">
    <div class="head">
      <h4 class="title">{{ title }}</h4>
      <div v-if="shown.length" class="tools">
        <div class="ranges" role="group" :aria-label="say('monitor.range')">
          <button v-for="value in RANGES" :key="value" type="button" class="range" :aria-pressed="range === value" @click="setRange(value)">{{ rangeWord(value) }}</button>
        </div>
        <button type="button" class="table-toggle" :aria-expanded="tableOpen" :aria-label="tableWord" data-testid="web-service-usage-table-toggle" @click="tableOpen = !tableOpen"><Table class="table-icon" /><span class="table-word" aria-hidden="true">{{ tableWord }}</span></button>
      </div>
    </div>
    <p v-if="!loaded" class="line"><span class="pg-sr-only">{{ say('loading') }}</span></p>
    <p v-else-if="!measured" class="line">{{ say('monitor.unmeasured') }}</p>
    <p v-else-if="!points.length" class="line" :class="{ bad: !!error }" :role="error ? 'alert' : undefined">{{ error ? say('monitor.failed', { reason: error }) : running ? say('monitor.waiting', { n: interval }) : say('monitor.notRunning') }}</p>
    <template v-else>
      <p class="line caption" :class="{ pointed: !!hovered }">{{ caption }}</p>
      <div class="charts" :class="{ stale: !!error }">
        <UsageChart v-for="chart in charts" :key="chart.key" :data-testid="`web-service-usage-${chart.key}`"
          :label="chart.label" :value="chart.value" :tone="chart.tone" :status="chart.status" :lines="chart.lines" :top="chart.top" :limit-at="chart.limitAt" :limit-label="chart.limitLabel"
          :near="chart.near" :end="chart.end" :from="from" :to="to" :tick="chart.tick" :time="axisTime" :axis="chart.axis" :hover="hovered ? hovered.at : null" :hover-value="chart.hoverValue" :summary="chart.summary"
          @hover="point" @key="step" />
      </div>
      <p v-if="note" class="line" :class="{ bad: !!error }" :role="error ? 'alert' : undefined">{{ note }}</p>
      <div v-for="warning in warnings" :key="warning.key" class="warning" role="status" :data-testid="`web-service-usage-near-${warning.key}`">
        <Warning class="warning-icon" />
        <span class="warning-text">{{ warning.text }}</span>
        <button v-if="raisable" type="button" class="warning-act" @click="emit('raise', warning.key)">{{ warning.action }}</button>
      </div>
      <div v-if="tableOpen" class="table-box">
        <table class="table" data-testid="web-service-usage-table">
          <thead><tr><th scope="col">{{ say('monitor.time') }}</th><th v-for="measure in measures" :key="measure.key" scope="col">{{ measure.label }}</th></tr></thead>
          <tbody><tr v-for="row in rows" :key="row.at"><th scope="row">{{ row.time }}</th><td v-for="(value, i) in row.values" :key="i">{{ value }}</td></tr></tbody>
        </table>
        <p class="line">{{ say('monitor.tableNote', { rows: rows.length, seconds: interval }, rows.length) }}</p>
      </div>
    </template>
    <p class="pg-sr-only" aria-live="polite">{{ announced }}</p>
  </section>
</template>

<style scoped>
.monitor { display: flex; flex-direction: column; min-width: 0; }
/* The heading and, at its right, the window and the table (ui-details 58): 24 high, as every heading of the overview. */
.head { display: flex; flex-wrap: wrap; align-items: center; gap: 4px 8px; min-height: 24px; }
.title { flex: 1 1 auto; min-width: 0; margin: 0; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); font-weight: 600; }
/* A narrow panel (240 at least) puts the table under the window, and the window under the heading. */
.tools { flex: 0 1 auto; min-width: 0; display: flex; flex-wrap: wrap; justify-content: flex-end; align-items: center; gap: 4px; }
.ranges { display: inline-flex; padding: 2px; border-radius: var(--pg-radius-control); background: var(--el-fill-color); }
.range { height: 28px; padding: 0 12px; border: 0; border-radius: var(--pg-radius-tag); background: transparent; color: var(--el-text-color-regular); font: inherit; font-size: var(--pg-font-aux); line-height: 1.75rem; white-space: nowrap; cursor: pointer; }
.range:hover { color: var(--el-text-color-primary); }
.range[aria-pressed="true"] { background: var(--pg-segment-thumb, var(--el-bg-color)); box-shadow: var(--pg-shadow-raised); color: var(--el-text-color-primary); font-weight: 500; }
.range:focus-visible, .table-toggle:focus-visible, .warning-act:focus-visible { outline: 2px solid var(--el-color-primary); outline-offset: -2px; }
.table-toggle { display: inline-flex; align-items: center; gap: 4px; height: 28px; padding: 0 8px; border: 0; border-radius: var(--pg-radius-tag); background: var(--el-fill-color-light); color: var(--el-text-color-regular); font: inherit; font-size: var(--pg-font-note); line-height: var(--pg-line-note); white-space: nowrap; cursor: pointer; }
.table-toggle:hover, .table-toggle[aria-expanded="true"] { background: var(--el-fill-color); color: var(--el-text-color-primary); }
.table-icon { flex: none; width: 14px; height: 14px; }
.line { margin: 2px 0 0; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); font-variant-numeric: tabular-nums; overflow-wrap: anywhere; }
.line.bad { color: var(--pg-danger-text); }
.caption.pointed { color: var(--el-text-color-primary); }
.charts { display: flex; flex-direction: column; gap: 12px; margin-top: 8px; transition: opacity var(--pg-dur-mid) var(--pg-ease); }
.charts + .line { margin-top: 8px; }
.charts.stale { opacity: 0.6; }
/* Near a limit: what happens there, amber (ui-details 58). */
.warning { display: flex; align-items: flex-start; gap: 8px; margin-top: 8px; padding: 8px 10px; border-radius: var(--pg-radius-control); background: var(--el-color-warning-light-9); color: var(--pg-warning-text); font-size: var(--pg-font-note); line-height: var(--pg-line-note); }
.warning-icon { flex: none; width: 16px; height: 16px; margin-top: 1px; }
.warning-text { flex: 1 1 auto; min-width: 0; overflow-wrap: anywhere; }
.warning-act { flex: none; height: 24px; margin: -3px -4px -3px 0; padding: 0 6px; border: 0; border-radius: var(--pg-radius-tag); background: transparent; color: inherit; font: inherit; white-space: nowrap; cursor: pointer; }
.warning-act:hover { background: var(--el-color-warning-light-8); }
.table-box { margin-top: 8px; overflow-x: auto; }
.table { width: 100%; border-collapse: collapse; font-size: var(--pg-font-note); line-height: var(--pg-line-note); font-variant-numeric: tabular-nums; }
.table th, .table td { padding: 4px 8px 4px 0; text-align: left; border-bottom: 1px solid var(--el-border-color-extra-light); white-space: nowrap; }
.table thead th { color: var(--el-text-color-secondary); font-weight: 600; }
.table tbody th { color: var(--el-text-color-primary); font-weight: 400; }
.table-box .line { margin-top: 6px; }
/* A phone (ui-details 58, 66): the heading on its own line, the window under it 36 high, the table an icon of 44. */
@media (max-width: 599px) {
  .tools { flex: 1 0 100%; }
  .range { height: 36px; line-height: 2.25rem; }
  .table-toggle { justify-content: center; width: 44px; height: 44px; margin-left: auto; padding: 0; background: transparent; border-radius: var(--pg-radius-control); }
  .table-icon { width: 20px; height: 20px; }
  .table-word { display: none; }
  .warning-act { height: 32px; margin: -7px -4px -7px 0; }
}
</style>
