<script setup lang="ts">
import { onBeforeUnmount, onDeactivated, onMounted, ref, watch } from "vue";
import { useAgentPageContext } from "@/agent/page/context";
import { previewRates, previewSizes, streamPreview, type PreviewOptions } from "@/agent/dive/preview";
import { PgButton, PgIconButton, vTip } from "@/components/base";
import { Close, FitScreen, FullScreen, Loading } from "@/components/icons/lineIcons";

// Mounted only by a click in the picker or the active Dive panel.
const props = defineProps<{ device: string; agent: string; capable: boolean }>();
const emit = defineEmits<{ close: [] }>();
const { t } = useAgentPageContext();
const root = ref<HTMLElement>();
const canvas = ref<HTMLCanvasElement>();
const quality = ref<PreviewOptions["quality"]>(2);
const fps = ref<PreviewOptions["fps"]>(5);
const dimensions = ref("");
const actual = ref<number>();
const error = ref("");
const full = ref(false);
const expanded = ref(false);
const original = ref(false);
let stop: (() => void) | undefined;
let rates: ReturnType<typeof setInterval> | undefined;
let restart: ReturnType<typeof setTimeout> | undefined;
let closed = false;

function clear() {
  clearTimeout(restart);
  clearInterval(rates);
  stop?.();
  stop = undefined;
  dimensions.value = "";
  actual.value = undefined;
}
function fail(key: string) {
  clear();
  error.value = key;
}
function connect() {
  if (closed || document.hidden) return close();
  clear();
  if (!props.capable) return fail("desktopPreview.upgrade");
  if (!props.agent || !props.device || !canvas.value) return fail("desktopPreview.unavailable");
  error.value = "";
  let count = 0, since = 0;
  const options = { agent: props.agent, quality: quality.value, fps: fps.value };
  stop = streamPreview(props.device, options, canvas.value, (w, h) => {
    if (!dimensions.value) {
      since = performance.now();
      rates = setInterval(() => {
        const now = performance.now();
        actual.value = Math.round(count * 10000 / Math.max(1, now - since)) / 10;
        count = 0;
        since = now;
      }, 1000);
    } else count++;
    dimensions.value = w + " × " + h;
  }, fail);
}
watch([quality, fps], () => {
  // End the old request before opening another. Coalesce rapid selection
  // changes, but never let a failed or retired preview resume itself.
  if (closed || error.value) return;
  clear();
  restart = setTimeout(connect, 250);
});

function fullscreenChanged() {
  full.value = !!root.value && document.fullscreenElement === root.value;
  if (full.value) expanded.value = false;
}
function exitFull() {
  expanded.value = false;
  if (root.value && document.fullscreenElement === root.value) void document.exitFullscreen().catch(() => {});
}
async function fullscreen() {
  if (closed || !root.value) return;
  if (expanded.value || document.fullscreenElement === root.value) return exitFull();
  try {
    await root.value.requestFullscreen();
    if (closed) exitFull();
    else fullscreenChanged();
  } catch {
    // Embedded browsers without native fullscreen can still fill this panel.
    if (!closed) expanded.value = true;
  }
}
function escape(event: KeyboardEvent) {
  if (event.key === "Escape" && (expanded.value || full.value)) {
    event.stopPropagation();
    exitFull();
  }
}
function close() {
  if (closed) return;
  closed = true;
  clear();
  exitFull();
  emit("close");
}
function visibility() { if (document.hidden) close(); }
function offline() { fail("desktopPreview.disconnected"); }
watch([() => props.device, () => props.agent, () => props.capable], close, { flush: "sync" });
onMounted(() => {
  document.addEventListener("fullscreenchange", fullscreenChanged);
  document.addEventListener("visibilitychange", visibility);
  document.addEventListener("keydown", escape, true);
  window.addEventListener("pagehide", close);
  window.addEventListener("offline", offline);
  window.addEventListener("pogo:auth-changed", close);
  window.addEventListener("pogo:auth-expired", close);
  connect();
});
onDeactivated(close);
onBeforeUnmount(() => {
  closed = true;
  clear();
  exitFull();
  document.removeEventListener("fullscreenchange", fullscreenChanged);
  document.removeEventListener("visibilitychange", visibility);
  document.removeEventListener("keydown", escape, true);
  window.removeEventListener("pagehide", close);
  window.removeEventListener("offline", offline);
  window.removeEventListener("pogo:auth-changed", close);
  window.removeEventListener("pogo:auth-expired", close);
});
</script>

<template>
  <section ref="root" class="desktop-preview" :class="{ expanded }" data-testid="desktop-preview" :aria-label="t('desktopPreview.title')">
    <div class="toolbar">
      <div class="metrics" dir="ltr" data-testid="preview-stats">
        <template v-if="dimensions">
          <i aria-hidden="true" />{{ dimensions }}<span v-if="actual !== undefined">{{ actual }} fps</span>
        </template>
        <template v-else>{{ t("desktopPreview.title") }}</template>
      </div>
      <div class="settings">
        <select v-model.number="quality" :disabled="!!error" :aria-label="t('desktopPreview.quality')" data-testid="preview-quality">
          <option v-for="(edge, key) in previewSizes" :key="key" :value="key">{{ t('desktopPreview.q' + key) }} · {{ edge }}</option>
        </select>
        <select v-model.number="fps" :disabled="!!error" :aria-label="t('desktopPreview.fps')" data-testid="preview-fps">
          <option v-for="rate in previewRates" :key="rate" :value="rate">{{ rate }} fps</option>
        </select>
      </div>
      <div class="actions">
        <button type="button" class="zoom" :disabled="!dimensions" :aria-pressed="original" :aria-label="t(original ? 'desktopPreview.fit' : 'desktopPreview.original')"
          v-tip="t(original ? 'desktopPreview.fit' : 'desktopPreview.original')" @click="original = !original">1:1</button>
        <PgIconButton :size="28" :label="t(full || expanded ? 'desktopPreview.exit' : 'desktopPreview.full')" data-testid="preview-fullscreen" @click="fullscreen">
          <FitScreen v-if="full || expanded" /><FullScreen v-else />
        </PgIconButton>
        <PgIconButton :size="28" :label="t('desktopPreview.close')" data-testid="preview-close" @click="close"><Close /></PgIconButton>
      </div>
    </div>
    <div class="stage" :class="{ original }" @dblclick="fullscreen">
      <canvas v-show="dimensions" ref="canvas" width="0" height="0" role="img" :aria-label="t('desktopPreview.title')" />
      <div v-if="error" class="message" role="alert" @dblclick.stop>
        <span>{{ t(error) }}</span>
        <PgButton v-if="error !== 'desktopPreview.upgrade' && error !== 'desktopPreview.denied'" size="sm" @click="connect">{{ t('dive.retry') }}</PgButton>
      </div>
      <div v-else-if="!dimensions" class="message" role="status"><Loading class="connecting" />{{ t('desktopPreview.connecting') }}</div>
    </div>
  </section>
</template>

<style scoped>
.desktop-preview {
  display: grid;
  grid-template-rows: auto minmax(0, 1fr);
  grid-template-columns: minmax(0, 1fr);
  container-type: inline-size;
  color: var(--el-text-color-primary);
  background: var(--el-bg-color-overlay);
  font-size: var(--pg-font-aux);
  min-height: 0;
  min-width: 0;
  overflow: hidden;
}
.desktop-preview.expanded { position: absolute; inset: 0; z-index: 3; }
.desktop-preview:fullscreen { width: 100%; height: 100%; border: none; }
.toolbar, .metrics, .settings, .actions { display: flex; align-items: center; gap: 6px; }
.toolbar { padding: 7px 10px; flex-wrap: wrap; border-bottom: 1px solid var(--el-border-color-lighter); }
.metrics { margin-inline-end: auto; font-variant-numeric: tabular-nums; white-space: nowrap; }
.metrics span { color: var(--el-text-color-regular); }
.metrics i { background: var(--el-color-success); border-radius: 50%; width: 7px; height: 7px; }
.settings select, .zoom {
  font: inherit;
  color: inherit;
  background: var(--el-bg-color);
  border-radius: var(--pg-radius-control);
  border: 1px solid var(--el-border-color);
  cursor: pointer;
  height: 28px;
}
.settings select { max-width: min(9rem, 52cqw); padding-inline: 4px; }
.settings select:disabled, .zoom:disabled { opacity: .5; cursor: default; }
.actions { gap: 3px; }
.zoom { padding: 0 6px; background: transparent; border-color: transparent; }
.zoom:hover:not(:disabled), .zoom[aria-pressed=true] { background: var(--el-fill-color); color: var(--pg-accent-text); }
.stage { display: grid; grid-template: minmax(0, 1fr) / minmax(0, 1fr); background: #121315; overflow: auto; overscroll-behavior: contain; }
.stage canvas { display: block; object-fit: contain; width: 100%; height: 100%; }
.stage.original canvas { width: auto; height: auto; max-width: none; margin: auto; }
.message { align-self: center; justify-self: center; display: flex; align-items: center; gap: 8px; color: #e3e5e9; padding: 8px 14px; line-height: 1.5; }
.message svg { width: 18px; height: 18px; }
@media (prefers-reduced-motion: no-preference) {
  .connecting { animation: var(--pg-spin); }
}
@container (max-width: 31rem) {
  .toolbar { padding: 4px 7px; gap: 3px; }
  .settings { order: 2; flex-basis: 100%; }
  .settings select { flex: 1; max-width: none; min-width: 0; }
  .settings select:first-child { flex: 1.5; }
}
</style>
