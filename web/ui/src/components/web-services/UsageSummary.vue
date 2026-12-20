<script setup lang="ts">
import { computed, useId } from "vue";
import type { UsageHistory, UsagePoint } from "@/api/webUnits";
import { against, usageMeasures } from "./usageMeasures";
import { LIMIT_NEAR, peak, scale, segments } from "./usageSeries";
import { useUsageHistory } from "./useUsageHistory";
import { useServiceWords } from "./useServiceWords";

/**
 * What a service uses, in its overview: one line of CPU, memory and processes,
 * each now against its limit, with the last minutes drawn small under it, and
 * 看曲线 to its 资源 page, where the curves are (the user's word on 11-27).
 * The two places do not show the same thing: no window, table or sentence
 * near a limit here, only the figures, amber near one.
 */
const props = defineProps<{
  /** What is measured; another one starts over. */
  source: string;
  load: (since: number, signal: AbortSignal) => Promise<UsageHistory>;
  /** The processors it may use, when known. */
  cpuLimit?: number;
  /** It was stopped at its memory limit: that figure is red. */
  stoppedAtMemory?: boolean;
}>();
const emit = defineEmits<{ curves: [] }>();
const { say, locale } = useServiceWords();
const uid = useId();
const { points, measured, running, interval, error, loaded } = useUsageHistory(() => props.source, () => props.load);

/** How far back the small lines go: as far as "还在涨" looks. */
const SPAN = 5 * 60_000;
const W = 100, H = 20;
const latest = computed(() => points.value[points.value.length - 1] as UsagePoint | undefined);
const cells = computed(() => {
  const last = latest.value;
  if (!last) return [];
  const to = last.at, from = to - SPAN, intervalMs = interval.value * 1000;
  return usageMeasures(say, locale.value, props.cpuLimit, last).map(measure => {
    const now = measure.value(last), { top } = scale(peak(points.value, measure.value, from), measure.limit, measure.floor);
    const x = (t: number) => ((t - from) / SPAN) * W, y = (v: number) => H - Math.min(1, Math.max(0, v / (top || 1))) * (H - 2) - 1;
    // A gap is a gap; a lone reading a dot (a round cap on a line of no length).
    const line = segments(points.value, measure.value, intervalMs, from).map(part => part.map((sample, i) => `${i ? "L" : "M"}${x(sample.t).toFixed(2)} ${y(sample.v).toFixed(2)}`).join(" ") + (part.length === 1 ? " l0.01 0" : "")).join(" ");
    const stopped = measure.key === "memory" && !!props.stoppedAtMemory && !running.value;
    const near = !stopped && running.value && !!measure.limit && now >= measure.limit * LIMIT_NEAR;
    return { key: measure.key, label: measure.label, value: against(measure.text(now), measure.limit ? measure.text(measure.limit) : ""), line, tone: stopped ? "stopped" : near ? "near" : "" };
  });
});
const clock = computed(() => new Intl.DateTimeFormat(locale.value, { hour: "2-digit", minute: "2-digit", second: "2-digit" }));
/** Under the figures, only what makes them other than now. */
const note = computed(() => {
  if (error.value) return say("monitor.failed", { reason: error.value });
  return !running.value && latest.value ? say("overview.usageStopped", { time: clock.value.format(latest.value.at) }) : "";
});
const empty = computed(() => error.value ? say("monitor.failed", { reason: error.value }) : running.value ? say("monitor.waiting", { n: interval.value }) : say("monitor.notRunning"));
</script>

<template>
  <section class="summary" :aria-labelledby="`${uid}-usage`" data-testid="web-service-usage-summary">
    <div class="head">
      <h4 :id="`${uid}-usage`" class="title">{{ say('overview.usage') }}</h4>
      <button type="button" class="curves pg-tap" data-testid="web-service-usage-curves" @click="emit('curves')">{{ say('overview.seeCurves') }}</button>
    </div>
    <p v-if="!loaded" class="line"><span class="pg-sr-only">{{ say('loading') }}</span></p>
    <p v-else-if="!measured" class="line">{{ say('monitor.unmeasured') }}</p>
    <p v-else-if="!points.length" class="line" :class="{ bad: !!error }" :role="error ? 'alert' : undefined">{{ empty }}</p>
    <template v-else>
      <div class="cells" :class="{ stale: !running || !!error }">
        <div v-for="cell in cells" :key="cell.key" class="cell" :class="cell.tone" :data-testid="`web-service-usage-now-${cell.key}`">
          <span class="label">{{ cell.label }}</span>
          <span class="value">{{ cell.value }}</span>
          <span v-if="cell.tone" class="pg-sr-only">{{ say(cell.tone === 'near' ? 'monitor.near' : 'monitor.stoppedHere') }}</span>
          <svg class="spark" :viewBox="`0 0 ${W} ${H}`" preserveAspectRatio="none" aria-hidden="true" focusable="false"><path class="spark-line" :d="cell.line" vector-effect="non-scaling-stroke" /></svg>
        </div>
      </div>
      <p v-if="note" class="line" :class="{ bad: !!error }" :role="error ? 'alert' : undefined">{{ note }}</p>
    </template>
  </section>
</template>

<style scoped>
.summary { display: flex; flex-direction: column; min-width: 0; }
.head { display: flex; align-items: center; gap: 8px; min-height: 24px; }
.title { flex: 1 1 auto; min-width: 0; margin: 0; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); font-weight: 600; }
.curves { flex: none; min-height: 24px; margin-right: -6px; padding: 0 6px; border: 0; border-radius: var(--pg-radius-tag); background: none; color: var(--pg-accent-text); font: inherit; font-size: var(--pg-font-note); line-height: var(--pg-line-note); white-space: nowrap; cursor: pointer; }
.curves:hover { background: var(--el-fill-color-light); }
.curves:focus-visible { outline: 2px solid var(--el-color-primary); outline-offset: -2px; }
.line { margin: 2px 0 0; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); overflow-wrap: anywhere; }
.line.bad { color: var(--pg-danger-text); }
.cells { display: grid; grid-template-columns: repeat(3, minmax(0, 1fr)); gap: 16px; margin-top: 4px; transition: opacity var(--pg-dur-mid) var(--pg-ease); }
.cells.stale { opacity: 0.6; }
.cells + .line { margin-top: 6px; }
.cell { display: flex; flex-direction: column; min-width: 0; }
.label { color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); }
.value { overflow: hidden; color: var(--el-text-color-primary); font-variant-numeric: tabular-nums; text-overflow: ellipsis; white-space: nowrap; }
.near .value { color: var(--pg-warning-text); }
.stopped .value { color: var(--pg-danger-text); }
.spark { display: block; width: 100%; height: 20px; margin-top: 4px; overflow: visible; }
.spark-line { fill: none; stroke: var(--pg-chart-user, var(--el-color-primary)); stroke-width: 1.5; stroke-linejoin: round; stroke-linecap: round; }
.near .spark-line { stroke: var(--el-color-warning); }
.stopped .spark-line { stroke: var(--el-color-danger); }
@media (forced-colors: active) {
  .spark-line, .near .spark-line, .stopped .spark-line { stroke: CanvasText; }
}
/* A phone (66): three narrower figures, 看曲线 a press of 44 (the touch rule grows it). */
@media (max-width: 599px) {
  .cells { gap: 8px; }
  .curves { min-height: 32px; }
}
</style>
