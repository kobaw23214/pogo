<script setup lang="ts">
import { computed, useId } from "vue";
import { useI18n } from "vue-i18n";
import { formatDiveMs, viewCounters, type DiveReport } from "@/agent/diveTiming";
import { ChevronRight, Clock } from "@/components/icons/lineIcons";

const props = defineProps<{ report: DiveReport }>();
const { t, locale } = useI18n();
const titleId = useId();
const detailId = useId();
const percent = computed(() => new Intl.NumberFormat(locale.value, { style: "percent", maximumFractionDigits: 1 }));
const number = computed(() => new Intl.NumberFormat(locale.value));
const measured = (ms?: number): ms is number => typeof ms === "number" && Number.isFinite(ms) && ms >= 0;
const positive = (ms?: number) => measured(ms) && ms > 0 ? ms : 0;

// Only the top-level durations are mutually exclusive. The model's
// first-token split lives inside that bar, never alongside it in the sum.
const groups = computed(() => {
  const r = props.report;
  return [
    { key: "model", ms: r.modelMs },
    { key: "observe", ms: r.observeMs },
    { key: "act", ms: r.actMs },
    { key: "pause", ms: r.pauseMs ?? 0 },
    { key: "other", ms: r.otherMs },
  ].filter(row => positive(row.ms)).map(row => {
    const fraction = positive(r.totalMs) ? Math.min(row.ms / r.totalMs, 1) : 0;
    return { ...row, width: fraction * 100 + "%", share: fraction < .001 ? "<" + percent.value.format(.001) : percent.value.format(fraction) };
  });
});
const split = computed(() => {
  const r = props.report;
  const first = positive(r.firstMs), after = positive(r.afterMs);
  if (!positive(r.modelMs) || !(first + after)) return [];
  return [
    { key: "first", ms: first },
    { key: "after", ms: after },
    { key: "unsplit", ms: r.modelMs - first - after },
  ].filter(part => part.ms > 0);
});

type Step = DiveReport["steps"][number];
const phases = ["modelMs", "ttfbMs", "firstMs", "afterMs", "thinkingMs", "outputMs", "executionMs", "captureMs", "waitMs"] as const;
const counts = ["inputTokens", "cacheRead", "outputTokens", "reasoningTokens"] as const;
function timings(step: Step) {
  return phases.flatMap(key => {
    const ms = step[key];
    if (!measured(ms) || (!ms && (key === "modelMs" || key === "executionMs"))) return [];
    return [{ key, value: formatDiveMs(ms) }];
  });
}
function tokens(step: Step) {
  return counts.flatMap(key => {
    const count = step[key];
    return measured(count) ? [{ key, value: number.value.format(count) }] : [];
  });
}
</script>

<template>
  <section v-if="positive(report.totalMs) && groups.length" class="dive-timing" :aria-labelledby="titleId" data-testid="dive-timing">
    <div class="timing-body">
      <header>
        <Clock class="clock" width="15" height="15" aria-hidden="true" />
        <strong :id="titleId">{{ t("diveTiming.title") }}</strong>
        <span v-if="report.legacy" class="note">{{ t("diveTiming.legacy") }}</span>
        <span v-if="report.partial" class="note">{{ t("diveTiming.partial") }}</span>
        <div class="total">
          <span>{{ t(report.partial ? "diveTiming.recorded" : "diveTiming.total") }}</span>
          <strong>{{ formatDiveMs(report.totalMs) }}</strong>
        </div>
      </header>
      <dl class="chart">
        <template v-for="row in groups" :key="row.key">
          <dt>
            {{ t("diveTiming." + row.key) }}
            <span v-if="row.key === 'model' && report.modelCalls > 0" class="calls">{{ t("diveTiming.calls", { n: report.modelCalls }, report.modelCalls) }}</span>
          </dt>
          <dd class="track" aria-hidden="true">
            <span class="bar" :class="row.key" :style="{ width: row.width }">
              <template v-if="row.key === 'model'">
                <i v-for="part in split" :key="part.key" :class="part.key" :style="{ flexGrow: part.ms }" />
              </template>
            </span>
          </dd>
          <dd class="duration">{{ formatDiveMs(row.ms) }}</dd>
          <dd class="share">{{ row.share }}</dd>
          <dd v-if="row.key === 'model' && split.length" class="legend">
            <span v-for="part in split" :key="part.key">
              <i :class="part.key" aria-hidden="true" />{{ t("diveTiming." + part.key) }}
              <b>{{ formatDiveMs(part.ms) }}</b>
            </span>
          </dd>
        </template>
      </dl>
      <div v-if="report.views" class="stats view-counts" data-testid="dive-view-counts">
        <template v-for="key in viewCounters" :key="key">
          <span v-if="report.views[key]">{{ t("diveTiming." + key) }} <b>{{ number.format(report.views[key]!) }}</b></span>
        </template>
      </div>
      <details v-if="report.steps.length">
        <summary :id="detailId" data-testid="dive-timing-details">
          <ChevronRight class="chevron" width="14" height="14" aria-hidden="true" />
          {{ t("diveTiming.details") }}<span>{{ report.steps.length }}</span>
        </summary>
        <ol tabindex="0" :aria-labelledby="detailId">
          <li v-for="(step, index) in report.steps" :key="step.id">
            <div class="step-head">
              <span class="order">{{ index + 1 }}</span>
              <bdi class="label">{{ step.label }}</bdi>
              <span v-if="step.status" class="status" :class="step.status">{{ t("diveTiming." + step.status) }}</span>
              <span v-if="step.attempt && step.attempt > 1" class="attempt">{{ t("diveTiming.attempt", { n: step.attempt }) }}</span>
              <strong v-if="measured(step.totalMs)">{{ formatDiveMs(step.totalMs) }}</strong>
            </div>
            <div class="step-body">
              <div class="stats">
                <span v-if="measured(step.atMs)">{{ t("diveTiming.start") }} <b>+{{ formatDiveMs(step.atMs) }}</b></span>
                <span v-if="step.httpAttempts && step.httpAttempts > 1 && Number.isSafeInteger(step.httpAttempts)" class="http-attempts">{{ t("diveTiming.retries", { n: step.httpAttempts }) }}</span>
                <span v-for="metric in timings(step)" :key="metric.key">
                  {{ t("diveTiming." + metric.key) }} <b>{{ metric.value }}</b>
                </span>
              </div>
              <div v-if="step.model || counts.some(key => measured(step[key]))" class="stats usage">
                <bdi v-if="step.model">{{ step.model }}</bdi>
                <span v-for="metric in tokens(step)" :key="metric.key">
                  {{ t("diveTiming." + metric.key) }} <b>{{ metric.value }}</b>
                </span>
              </div>
            </div>
          </li>
        </ol>
      </details>
    </div>
  </section>
</template>

<style scoped>
.dive-timing {
  min-width: 0;
  container-type: inline-size;
  color: var(--pg-activity-text, var(--el-text-color-regular));
  font-size: var(--pg-font-aux);
  line-height: var(--pg-line-aux);
  font-variant-numeric: tabular-nums;
  --muted: var(--pg-activity-muted, var(--el-text-color-secondary));
  --rule: var(--el-border-color-lighter);
}
.timing-body { margin: 10px 0 4px 24px; padding: 12px 0 0; border-top: 1px solid var(--rule); }
header, .total, .step-head, summary, .stats, .legend, .legend span { display: flex; align-items: center; gap: 6px; flex-wrap: wrap; min-width: 0; }
header { row-gap: 4px; }
.clock { color: var(--muted); }
strong { color: var(--el-text-color-primary); font-weight: 600; }
.note, .calls, .total, .legend, .share, .attempt, .stats, .status { color: var(--muted); font-size: var(--pg-font-note); }
.note { padding: 0 5px; border-radius: var(--pg-radius-tag); background: var(--el-fill-color-light); }
.total { margin-inline-start: auto; }
.total strong { font-size: var(--pg-font-body); letter-spacing: -.02em; }
.view-counts { padding: 4px 0 8px; column-gap: 16px; }
.chart {
  display: grid;
  grid-template-columns: fit-content(32%) minmax(2rem, 1fr) max-content max-content;
  gap: 6px 14px;
  align-items: center;
  margin: 12px 0 8px;
}
dt { overflow-wrap: anywhere; }
dd { margin: 0; }
.calls { display: inline-block; margin-inline-start: 3px; }
.share, .duration { text-align: end; white-space: nowrap; }
.share { min-width: 3.7em; }
.duration { font-weight: 500; }
.track, .bar { display: flex; height: 8px; border-radius: var(--pg-radius-full); overflow: hidden; }
.track { background: var(--el-fill-color); }
.bar { min-width: 1px; }
.model, .first { background: var(--el-color-primary); }
.after { background: color-mix(in srgb, var(--el-color-primary) 52%, var(--el-bg-color)); }
.unsplit { background: var(--el-text-color-placeholder); }
.observe { background: var(--pg-activity-link, var(--pg-link-color)); }
.act { background: var(--el-color-success); }
.pause { background: var(--el-color-warning); }
.other { background: var(--muted); }
.legend { grid-column: 2 / -1; gap: 2px 14px; margin-block: -3px 2px; }
.legend span { gap: 5px; }
.legend i { width: 7px; height: 7px; border-radius: 50%; }
b { font-weight: 500; color: var(--pg-activity-text, var(--el-text-color-regular)); }
summary { width: fit-content; max-width: 100%; min-height: 32px; cursor: pointer; color: var(--muted); list-style: none; }
summary::-webkit-details-marker { display: none; }
summary:hover { color: var(--el-text-color-primary); }
summary span { font-size: var(--pg-font-note); }
summary:focus-visible, ol:focus-visible { outline: 2px solid var(--el-color-primary); outline-offset: 2px; border-radius: var(--pg-radius-tag); }
.chevron { transition: transform var(--pg-dur-mid) var(--pg-ease); }
details[open] .chevron { transform: rotate(90deg); }
ol { list-style: none; margin: 2px 0 0; padding: 0 8px 0 0; max-height: min(25rem, 54dvh); overflow-y: auto; overscroll-behavior: contain; }
li { padding-block: 9px; border-top: 1px solid var(--rule); }
.order { color: var(--muted); font-size: var(--pg-font-note); min-width: 2ch; }
.label { font-weight: 500; overflow-wrap: anywhere; }
.step-head strong { margin-inline-start: auto; font-weight: 500; }
.failed, .rejected { color: var(--pg-danger-text); }
.step-body { margin-inline-start: calc(2ch + 6px); }
.stats { gap: 2px 14px; line-height: var(--pg-line-note); margin-top: 4px; overflow-wrap: anywhere; }
.stats b { white-space: nowrap; }
.http-attempts { color: var(--pg-warning-text); }
.usage bdi { color: var(--pg-accent-text); }
@container (max-width: 30rem) {
  .timing-body { margin-inline-start: 0; }
  .chart { column-gap: 8px; }
  .legend { grid-column: 1 / -1; }
  .step-body { margin-inline-start: 0; }
  summary { min-height: 44px; }
}
@container (max-width: 20rem) {
  .chart { grid-template-columns: minmax(0, 1fr) max-content max-content; row-gap: 4px; }
  .track { grid-column: 1 / -1; margin-bottom: 4px; }
  .duration { grid-column: 2; }
  .chart { grid-auto-flow: dense; }
}
@media (prefers-reduced-motion: reduce) { .chevron { transition: none; } }
</style>
