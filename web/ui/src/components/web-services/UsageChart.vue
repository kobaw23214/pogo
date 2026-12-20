<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, useId } from "vue";
import { gridline, LIMIT_NEAR, type Sample } from "./usageSeries";

/**
 * One measure of a service over time (ui-details 58): its head says the
 * reading against the limit (now, or at the time pointed at), the plot draws
 * it as a thin line over a faint wash. The limit is a dashed line once the
 * readings come to half of it; from four fifths the band under it and the
 * line in it are amber, and so is the head. A service stopped at its limit
 * ends in a red dot. One series, so no legend: the head names it. The time
 * pointed at is the monitor's, shared by all its charts, and only the last
 * chart writes the times under it.
 */
const props = defineProps<{
  label: string;
  /** The reading in the head with its limit ("0.12 / 1 核"), or "–". */
  value: string;
  /** Near the limit, or stopped at it: the head says so, amber or red, and a stopped one says no reading. */
  tone?: "near" | "stopped";
  status?: string;
  lines: Sample[][];
  /** The top of the scale, and the limit's height when it is drawn, in the measure's own unit. */
  top: number;
  limitAt?: number;
  limitLabel?: string;
  /** The band from four fifths of the limit to the limit, and the line in it, amber. */
  near?: boolean;
  /** Where the line stopped at the limit: a red dot. */
  end?: Sample;
  from: number;
  to: number;
  tick: (value: number) => string;
  time: (at: number) => string;
  /** The last chart writes the times under it. */
  axis?: boolean;
  /** The reading pointed at: its time, and this measure's value then. */
  hover: number | null;
  hoverValue?: number;
  summary: string;
}>();
const emit = defineEmits<{ hover: [at: number | null]; key: [event: KeyboardEvent] }>();

const TOP = 14, PLOT = 64, BASE = TOP + PLOT, AXIS = 18;
const height = computed(() => BASE + (props.axis ? AXIS : 4));
const clip = `usage-near-${useId()}`;
const box = ref<HTMLElement | null>(null), width = ref(320);
let observer: ResizeObserver | undefined;
onMounted(() => {
  const found = box.value;
  if (!found) return;
  width.value = Math.max(120, Math.round(found.clientWidth) || 320);
  if (typeof ResizeObserver === "undefined") return;
  observer = new ResizeObserver(entries => { const seen = entries[0]?.contentRect.width; if (seen) width.value = Math.max(120, Math.round(seen)); });
  observer.observe(found);
});
onBeforeUnmount(() => observer?.disconnect());

const x = (at: number) => props.to > props.from ? ((at - props.from) / (props.to - props.from)) * width.value : width.value;
const y = (value: number) => BASE - (Math.min(Math.max(value, 0), props.top) / (props.top || 1)) * PLOT;
const f = (n: number) => n.toFixed(1);
const paths = computed(() => props.lines.map(line => {
  const points = line.map(sample => [x(sample.t), y(sample.v)] as const);
  const d = points.map(([px, py], i) => `${i ? "L" : "M"}${f(px)},${f(py)}`).join("");
  const area = `${d}L${f(points[points.length - 1][0])},${BASE}L${f(points[0][0])},${BASE}Z`;
  return { d, area, dot: points.length === 1 ? points[0] : null };
}));
/** One hairline at a round value, where no limit is drawn: the limit is the line to read against when it is. */
const grid = computed(() => {
  const value = props.limitAt === undefined ? gridline(props.top) : 0;
  return value > 0 && value < props.top ? { y: y(value), label: props.tick(value) } : null;
});
const limitY = computed(() => props.limitAt === undefined ? null : y(props.limitAt));
/** From four fifths of the limit up to it. */
const band = computed(() => props.near && props.limitAt !== undefined ? { top: y(props.limitAt), bottom: y(props.limitAt * LIMIT_NEAR) } : null);
const times = computed(() => {
  if (!props.axis) return [];
  const out = [{ x: 0, anchor: "start", text: props.time(props.from) }, { x: width.value, anchor: "end", text: props.time(props.to) }];
  if (width.value >= 260) out.splice(1, 0, { x: width.value / 2, anchor: "middle", text: props.time((props.from + props.to) / 2) });
  return out;
});
const cross = computed(() => props.hover === null || props.hover < props.from || props.hover > props.to ? null : x(props.hover));
const dot = computed(() => cross.value === null || props.hoverValue === undefined ? null : { x: cross.value, y: y(props.hoverValue) });
const stop = computed(() => props.end && props.end.t >= props.from && props.end.t <= props.to ? { x: x(props.end.t), y: y(props.end.v) } : null);

function point(event: PointerEvent) {
  const rect = (event.currentTarget as Element).getBoundingClientRect();
  if (!rect.width) return;
  emit("hover", props.from + ((event.clientX - rect.left) / rect.width) * (props.to - props.from));
}
</script>

<template>
  <div class="chart" :class="tone">
    <div class="head">
      <span class="label">{{ label }}</span>
      <span v-if="status" class="status">{{ status }}</span>
      <span v-if="tone !== 'stopped'" class="value">{{ value }}</span>
    </div>
    <div ref="box" class="plot" tabindex="0" role="img" :aria-label="summary" @keydown="emit('key', $event)" @blur="emit('hover', null)">
      <svg :width="width" :height="height" :viewBox="`0 0 ${width} ${height}`" aria-hidden="true" focusable="false"
        @pointermove="point" @pointerdown="point" @pointerleave="emit('hover', null)">
        <rect v-if="band" class="band" x="0" :y="band.top" :width="width" :height="Math.max(0, band.bottom - band.top)" />
        <g v-if="grid">
          <line class="grid" x1="0" :x2="width" :y1="grid.y" :y2="grid.y" />
          <text class="tick" x="0" :y="grid.y - 3">{{ grid.label }}</text>
        </g>
        <line class="axis" x1="0" :x2="width" :y1="BASE" :y2="BASE" />
        <g v-if="limitY !== null">
          <line class="limit-line" x1="0" :x2="width" :y1="limitY" :y2="limitY" />
          <text class="tick" x="0" :y="limitY - 3">{{ limitLabel }}</text>
        </g>
        <clipPath v-if="band" :id="clip"><rect x="0" y="0" :width="width" :height="band.bottom" /></clipPath>
        <g v-for="(path, i) in paths" :key="i">
          <path class="area" :d="path.area" />
          <path class="line" :d="path.d" />
          <path v-if="band" class="line near-line" :d="path.d" :clip-path="`url(#${clip})`" />
          <circle v-if="path.dot" class="lone" :cx="path.dot[0]" :cy="path.dot[1]" r="2" />
        </g>
        <circle v-if="stop" class="end" :cx="stop.x" :cy="stop.y" r="4" />
        <text v-for="label in times" :key="label.anchor" class="tick" :x="label.x" :y="height - 4" :text-anchor="label.anchor">{{ label.text }}</text>
        <line v-if="cross !== null" class="cross" :x1="cross" :x2="cross" :y1="TOP - 6" :y2="BASE" />
        <circle v-if="dot" class="dot" :cx="dot.x" :cy="dot.y" r="4" />
        <rect class="hit" x="0" y="0" :width="width" :height="BASE" />
      </svg>
    </div>
  </div>
</template>

<style scoped>
.chart { display: flex; flex-direction: column; gap: 4px; min-width: 0; }
.head { display: flex; align-items: baseline; gap: 8px; font-size: var(--pg-font-note); line-height: var(--pg-line-note); }
.label { flex: 1 1 auto; min-width: 0; color: var(--el-text-color-secondary); }
.status { flex: none; white-space: nowrap; }
.value { flex: none; color: var(--el-text-color-primary); font-variant-numeric: tabular-nums; white-space: nowrap; }
.near .status, .near .value { color: var(--pg-warning-text); }
.stopped .status { color: var(--pg-danger-text); }
.plot { position: relative; min-width: 0; border-radius: var(--pg-radius-tag); outline: none; touch-action: pan-y; }
.plot:focus-visible { outline: 2px solid var(--el-color-primary); outline-offset: 2px; }
svg { display: block; overflow: visible; }
.band { fill: var(--el-color-warning-light-9); }
.grid { stroke: var(--el-border-color-extra-light); stroke-width: 1; shape-rendering: crispEdges; }
.axis { stroke: var(--el-border-color-light); stroke-width: 1; shape-rendering: crispEdges; }
.limit-line { stroke: var(--el-text-color-placeholder); stroke-width: 1; stroke-dasharray: 4 3; shape-rendering: crispEdges; }
.tick { fill: var(--el-text-color-secondary); font-size: var(--pg-font-note); font-variant-numeric: tabular-nums; }
.area { fill: var(--pg-chart-user, var(--el-color-primary)); fill-opacity: 0.1; stroke: none; }
.line { fill: none; stroke: var(--pg-chart-user, var(--el-color-primary)); stroke-width: 2; stroke-linejoin: round; stroke-linecap: round; }
.near-line { stroke: var(--el-color-warning); }
.lone { fill: var(--pg-chart-user, var(--el-color-primary)); }
.end { fill: var(--el-color-danger); stroke: var(--el-bg-color); stroke-width: 2; }
.cross { stroke: var(--el-text-color-secondary); stroke-width: 1; shape-rendering: crispEdges; }
.dot { fill: var(--pg-chart-user, var(--el-color-primary)); stroke: var(--el-bg-color); stroke-width: 2; }
.hit { fill: transparent; cursor: crosshair; }
@media (forced-colors: active) {
  .line, .cross { stroke: CanvasText; }
  .near-line { stroke: Highlight; }
  .area, .band { fill: none; }
  .lone, .dot { fill: CanvasText; }
  .end { fill: Highlight; }
  .grid, .axis, .limit-line { stroke: GrayText; }
  .tick { fill: CanvasText; }
}
</style>
