<script setup lang="ts">
import { nextTick, onBeforeUnmount, ref, watch, type ComponentPublicInstance } from "vue";
import { useI18n } from "vue-i18n";
import type { EChartsType } from "echarts/core";
import PgIconButton from "@/components/base/PgIconButton.vue";
import { toast } from "@/components/base/toast";
import BlockCopy from "./blocks/BlockCopy.vue";
import BlockFrame from "./blocks/BlockFrame.vue";
import BlockGlyph from "./blocks/BlockGlyph.vue";
import BlockRepair from "./blocks/BlockRepair.vue";
import DiagramPaletteMenu from "./blocks/DiagramPaletteMenu.vue";
import { useBlockRepair, withinRepairCaps, type BlockCheck } from "./blocks/blockRepair";
import { tolerantJSON } from "./blocks/tolerantJSON";
import { useBlockFullscreen } from "./blocks/useBlockFullscreen";
import CodeBlock from "./CodeBlock.vue";
import { echartsTheme, getECharts } from "./echartsRuntime";
import { sanitizeEChartsOption } from "./sanitizeEChartsOption";
import { diagramPaletteVersion, themeVersion } from "@/theme";

// A chart from an ```echarts block, in the frame every content block shares
// (ui-details 06): "图表" in the header with copy, download, colours and
// fullscreen beside it, and the plot area below with nothing laid over it.
//
// A block that is not the JSON option it should be is mended here when the
// slip is a common one (tolerantJSON), and otherwise written again by a model
// once its answer is complete (blocks/blockRepair.ts); what is drawn is always
// an option sanitizeEChartsOption has passed.

const props = defineProps<{
  source: string;
  /** The answer is complete: a broken block may be sent to be written again. */
  settled?: boolean;
  /** The conversation the block belongs to; absent where nothing is sent. */
  conversation?: string | null;
  /** The answer stopped inside the block: its fence was never closed. */
  cut?: boolean;
}>();

const { t } = useI18n();

// The same caps as mermaid: past this the option is a data dump, not a chart,
// and rendering it would freeze the tab instead of informing the user.
function checkOption(text: string): BlockCheck<Record<string, unknown>> {
  if (!withinRepairCaps(text)) return { ok: false, error: t("echartsDiagram.tooLarge"), final: true };
  const sanitized = sanitizeEChartsOption(text);
  if (sanitized.ok) return { ok: true, value: sanitized.option };
  switch (sanitized.reason) {
    case "json":
      return { ok: false, error: t("echartsDiagram.notJSON"), detail: `not valid JSON: ${parseError(text)}` };
    case "shape":
      return { ok: false, error: t("echartsDiagram.notObject"), detail: "the JSON is not an object" };
    case "budget":
      // Only an option that is past a budget (sanitizeEChartsOption): one
      // holding null is an option like any other, drawn or mended as one.
      return { ok: false, error: t("echartsDiagram.tooLarge"), detail: "the option is past the page's limits: 20,000 values, 64 levels deep, strings of 20,000 characters", final: true };
  }
}
/** What JSON.parse says of a text, for the model: where the JSON breaks. */
function parseError(text: string): string {
  try {
    JSON.parse(text);
    return "";
  } catch (cause) {
    return cause instanceof Error ? cause.message : String(cause);
  }
}
function mendOption(text: string): string[] {
  const json = tolerantJSON(text, "option");
  return json === null ? [] : [json];
}
const repair = useBlockRepair({
  kind: "echarts",
  source: () => props.source,
  settled: () => props.settled ?? true,
  conversation: () => props.conversation,
  check: checkOption,
  fixes: mendOption,
  cut: () => !!props.cut,
});
/**
 * What copy puts on the clipboard: the option drawn. One written as it is
 * drawn is copied as it was written; one corrected here or written again
 * comes back from JSON in one line, and is copied as an option is written to
 * be read, two spaces a level.
 */
function drawnOption(): string {
  if (repair.how === "source") return repair.text;
  try {
    return JSON.stringify(JSON.parse(repair.text), null, 2);
  } catch {
    return repair.text;
  }
}
const canvas = ref<HTMLElement | null>(null);
// The frame is what fills the window in fullscreen.
const shell = ref<HTMLElement | null>(null);
function bindFrame(instance: unknown) {
  shell.value = (instance as ComponentPublicInstance | null)?.$el ?? null;
}
const { fullscreen, toggle: toggleFullscreen } = useBlockFullscreen(shell);
let chart: EChartsType | null = null;
let generation = 0;
let resizeObserver: ResizeObserver | null = null;

async function render(option: Record<string, unknown> | null) {
  const current = ++generation;
  if (!option) {
    destroyChart();
    return;
  }

  const echarts = await getECharts();
  if (current !== generation) return;
  // A skin or palette change re-inits rather than setOption-merges: the theme
  // is read once at init, so merging into a live chart would keep the old
  // colours for everything the option does not mention.
  destroyChart();
  // The canvas div is v-if'd away while an error is showing, and the watcher
  // runs before the template re-render that brings it back — wait for it, or
  // init would see a null host right after a failed block turns good again.
  await nextTick();
  if (current !== generation) return;
  const host = canvas.value;
  if (!host) return;
  chart = echarts.init(host, echartsTheme(), { renderer: "svg" });
  chart.setOption(option, { notMerge: true });
  chart.resize();
}

function destroyChart() {
  chart?.dispose();
  chart = null;
}

/** getDataURL with the skin's canvas behind the SVG, so the exported PNG does
 * not carry transparent holes through every light surface it is pasted onto. */
function downloadImage() {
  if (!chart) return;
  try {
    const link = document.createElement("a");
    const background = (shell.value && getComputedStyle(shell.value).backgroundColor) || "#ffffff";
    link.href = chart.getDataURL({ pixelRatio: 2, backgroundColor: background });
    link.download = `echarts-${new Date().toISOString().replace(/[:.]/g, "-")}.png`;
    link.click();
  } catch {
    toast(t("echartsDiagram.downloadFailed"), { tone: "error" });
  }
}

// The option drawn, skin and palette are all render inputs, for the same
// reason as the dispose-and-re-init comment in render(): none of them can be
// styled onto a chart that is already on screen.
watch(
  [() => (repair.phase === "drawn" ? repair.result : null), themeVersion, diagramPaletteVersion],
  ([option]) => {
    void render(option as Record<string, unknown> | null);
  },
  { immediate: true },
);
// The conversation column and the dock panes both resize; echarts does not
// follow its container on its own. The plot area comes and goes with an
// error, so the observer follows whichever element is there now.
watch(canvas, element => {
  resizeObserver?.disconnect();
  resizeObserver = null;
  if (!element || typeof ResizeObserver !== "function") return;
  resizeObserver = new ResizeObserver(() => chart?.resize());
  resizeObserver.observe(element);
});
onBeforeUnmount(() => {
  generation++;
  resizeObserver?.disconnect();
  destroyChart();
});
</script>

<template>
  <!-- An option that does not draw holds its place while a model writes it
       again, and is otherwise shown as what it is: the reason, and the
       source. No frame around a frame. -->
  <BlockRepair
    v-if="repair.phase === 'waiting' || repair.phase === 'failed'"
    v-model:open="repair.sourceOpen"
    class="echarts-diagram"
    :state="repair.phase"
    :label="t('contentBlock.chart')"
    :source="source"
    lang="json"
    :hint="t(repair.waitsForAnswer ? 'blockRepair.afterAnswer.echarts' : 'blockRepair.hint.echarts')"
    :reason="`ECharts: ${repair.error}`"
    :retryable="repair.canRetry"
    :unavailable="repair.unavailable"
    :cut="cut"
    @retry="repair.retry()"
  />
  <BlockFrame
    v-else
    :ref="bindFrame"
    class="echarts-diagram"
    :label="t('contentBlock.chart')"
    :fullscreen="fullscreen"
    :role="fullscreen ? 'dialog' : undefined"
    :aria-modal="fullscreen ? 'true' : undefined"
  >
    <template v-if="repair.how !== 'source'" #status>
      <BlockRepair v-model:open="repair.sourceOpen" :state="repair.how === 'model' ? 'redrawn' : 'fixed'" />
    </template>
    <template #actions>
      <!-- What is drawn, which is what a corrected block's code now is. -->
      <BlockCopy :content="drawnOption" :label="t('contentBlock.copyDiagramCode')" glyph="code" />
      <PgIconButton :label="t('contentBlock.downloadImage')" :size="28" data-block-action="download" @click="downloadImage">
        <BlockGlyph name="download" />
      </PgIconButton>
      <!-- Hidden while fullscreen, like the diagram's: a menu that opens on
           the page is not painted then. -->
      <DiagramPaletteMenu v-if="!fullscreen" />
      <PgIconButton :label="t(fullscreen ? 'contentBlock.exitFullscreen' : 'contentBlock.fullscreen')" :size="28" data-block-action="fullscreen" @click="toggleFullscreen">
        <BlockGlyph :name="fullscreen ? 'shrink' : 'expand'" />
      </PgIconButton>
    </template>
    <!-- The option was parsed as JSON and sanitized before reaching setOption. -->
    <div ref="canvas" class="canvas" />
    <CodeBlock v-if="repair.sourceOpen" class="original-source" :code="source" lang="json" :collapsed-height="240" />
  </BlockFrame>
</template>

<style scoped lang="scss">
.echarts-diagram {
  min-width: 0;
}

/* echarts lays out against an explicit height; the width follows the column
   and the ResizeObserver relays it. */
.canvas {
  flex: none;
  height: 340px;
  min-width: 0;
  padding: 16px;
}

.echarts-diagram.is-fullscreen .canvas,
.echarts-diagram:fullscreen .canvas {
  flex: 1 1 auto;
  height: auto;
  min-height: 0;
}

/* What was written, under a chart drawn from a corrected option: part of
   the frame, so the code block drops its own. */
.original-source {
  flex: none;
  border: 0;
  border-top: 1px solid var(--el-border-color-extra-light);
  border-radius: 0;

  :deep(.bar) {
    display: none;
  }
}

@media (max-width: 600px) {
  .canvas {
    height: 280px;
    padding: 12px 8px;
  }
}
</style>
