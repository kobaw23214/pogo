<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, ref, watch, type ComponentPublicInstance } from "vue";
import { useI18n } from "vue-i18n";
import PgBreathingDot from "@/components/base/PgBreathingDot.vue";
import PgIconButton from "@/components/base/PgIconButton.vue";
import { toast } from "@/components/base/toast";
import BlockCopy from "./blocks/BlockCopy.vue";
import BlockFrame from "./blocks/BlockFrame.vue";
import BlockGlyph from "./blocks/BlockGlyph.vue";
import BlockRepair from "./blocks/BlockRepair.vue";
import DiagramPaletteMenu from "./blocks/DiagramPaletteMenu.vue";
import { useBlockRepair, withinRepairCaps, type BlockCheck } from "./blocks/blockRepair";
import { mermaidKind } from "./blocks/diagramKind";
import { mermaidCandidates } from "./blocks/mermaidFixes";
import { useBlockFullscreen } from "./blocks/useBlockFullscreen";
import CodeBlock from "./CodeBlock.vue";
import { parseMermaid, renderMermaid, resetMermaidTheme } from "./mermaidRuntime";
import { diagramPaletteVersion, isDark, themeVersion } from "@/theme";

// Fills darker than this get lightened: a diagram's own `style fill:#1f2937` is
// authored for slide decks, not for a light chat surface. The mix keeps enough
// saturation for the block to still read as a colour, not as a tint.
const DARK_FILL_LUMINANCE = 0.55;
const LIGHTEN_TOWARDS_WHITE = 0.42;
const BORDER_DARKEN = 0.25;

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

// A source mermaid does not draw is mended here when the slip is a common one
// (mermaidFixes), and otherwise written again by a model once its answer is
// complete (blocks/blockRepair.ts). Past the caps it is not even parsed.
//
// Drawn is what passes, not parsed: a diagram mermaid reads and still cannot
// lay out is a diagram that does not draw, and is mended or written again as
// one — the model is told what drawing it said. What the check drew is what
// is shown first.
async function checkSource(text: string): Promise<BlockCheck<string>> {
  if (!withinRepairCaps(text)) return { ok: false, error: t("mermaidDiagram.tooLarge"), final: true };
  let problem: string | null;
  try {
    problem = await parseMermaid(text);
  } catch (cause) {
    // Mermaid itself did not load (a tab left open across a redeploy, which
    // staleChunk.ts heals): nothing to mend in the source.
    return { ok: false, error: cause instanceof Error && cause.message ? cause.message : t("mermaidDiagram.failed"), final: true };
  }
  if (problem === null) {
    try {
      return { ok: true, value: await renderMermaid(text) };
    } catch (cause) {
      problem = cause instanceof Error ? cause.message : String(cause);
    }
  }
  const message = problem || t("mermaidDiagram.failed");
  return { ok: false, error: message, detail: message };
}
const repair = useBlockRepair({
  kind: "mermaid",
  source: () => props.source,
  settled: () => props.settled ?? true,
  conversation: () => props.conversation,
  check: checkSource,
  fixes: mermaidCandidates,
  cut: () => !!props.cut,
});
const svg = ref("");
// A diagram that drew and then does not, drawn again in another skin or
// palette: what mermaid said.
const error = ref("");
const veil = ref(false);
const canvas = ref<HTMLElement | null>(null);
// The frame is what fills the window in fullscreen.
const shell = ref<HTMLElement | null>(null);
function bindFrame(instance: unknown) {
  shell.value = (instance as ComponentPublicInstance | null)?.$el ?? null;
}
const { fullscreen, toggle: toggleFullscreen } = useBlockFullscreen(shell);
const kind = computed(() => mermaidKind(repair.phase === "drawn" ? repair.text : props.source));
let generation = 0;

function readRGB(color: string): [number, number, number] | null {
  const match = color.match(/rgba?\(\s*([\d.]+)[,\s]+([\d.]+)[,\s]+([\d.]+)/i);
  if (!match) return null;
  return [Number(match[1]), Number(match[2]), Number(match[3])];
}

function luminanceOf([red, green, blue]: [number, number, number]): number {
  return (0.2126 * red + 0.7152 * green + 0.0722 * blue) / 255;
}

function lighten(rgb: [number, number, number], amount: number): [number, number, number] {
  return rgb.map((channel) => Math.round(channel + (255 - channel) * amount)) as [number, number, number];
}

function darken(rgb: [number, number, number], amount: number): [number, number, number] {
  return rgb.map((channel) => Math.round(channel * (1 - amount))) as [number, number, number];
}

function toCSS([red, green, blue]: [number, number, number]): string {
  return `rgb(${red}, ${green}, ${blue})`;
}

/**
 * Diagram-authored colours are respected in hue but not in darkness: a dark fill is
 * mixed towards white and its border kept slightly darker, which keeps the shape
 * readable without the heavy blocks the model tends to emit.
 */
function softenPalette() {
  // Lightening is for a light canvas only. On a dark skin the node fill *is* dark
  // — it comes from the skin — so the same pass would bleach every box into a pale
  // tile floating on a dark page, which is the diagram looking broken rather than
  // dense. The text-contrast pass below still runs: it is about the fill that
  // ended up on screen, whichever skin chose it.
  const soften = !isDark.value;
  const nodes = canvas.value?.querySelectorAll<SVGGElement>("svg g.node") ?? [];
  for (const node of nodes) {
    const shapes = node.querySelectorAll<SVGGraphicsElement>("rect, circle, ellipse, polygon, path");
    let background: [number, number, number] | null = null;
    for (const shape of shapes) {
      const fill = readRGB(getComputedStyle(shape).fill);
      if (!fill) continue;
      const softened =
        soften && luminanceOf(fill) < DARK_FILL_LUMINANCE ? lighten(fill, LIGHTEN_TOWARDS_WHITE) : fill;
      if (softened !== fill) {
        shape.style.fill = toCSS(softened);
        shape.style.stroke = toCSS(darken(softened, BORDER_DARKEN));
      }
      background ??= softened;
    }

    // Text colour is decided from the fill that actually ends up on screen, so a
    // mid-tone block gets white text instead of unreadable dark-on-dark.
    const color = background && luminanceOf(background) < 0.58 ? "#ffffff" : "#111827";
    for (const text of node.querySelectorAll<SVGTextElement>("text")) {
      text.style.fill = color;
      for (const span of text.querySelectorAll<SVGTSpanElement>("tspan")) {
        span.style.fill = color;
      }
    }
  }
}

/** Shows source drawn: drawn is what the check drew of it, when that is still the look; else it is drawn here. */
async function render(source: string | null, drawn: string | null = null) {
  const current = ++generation;
  error.value = "";
  if (source === null) {
    // Not drawn yet, or not at all: the repair's looks stand in for it.
    svg.value = "";
    return;
  }

  try {
    const safeSVG = drawn ?? await renderMermaid(source);
    if (current !== generation) return;
    // Swap, never clear: the old diagram stays on screen while its replacement
    // renders, so a skin or palette switch is a cut, not a blink to blank. The
    // veil makes the swap atomic with the soften pass — the new diagram is
    // painted once, already softened, instead of flashing mermaid's raw fills
    // for a frame. (All of this runs in microtasks; nothing paints in between.)
    veil.value = true;
    svg.value = safeSVG;
    await nextTick();
    if (current !== generation) return;
    softenPalette();
    veil.value = false;
  } catch (cause) {
    if (current !== generation) return;
    // A tab left open across a redeploy asks for chunk names that are gone;
    // one reload heals it (see staleChunk.ts) — the fetch error itself is
    // never worth rendering.
    // The stale frame is dropped only here: a source that no longer renders
    // must not keep showing the diagram of the source that did.
    svg.value = "";
    error.value = cause instanceof Error ? cause.message : t("mermaidDiagram.failed");
  }
}

/**
 * Export goes through a serialized copy of the rendered SVG. Labels are SVG text and
 * the markup carries no external references, so a canvas draw is enough — the
 * foreignObject case that breaks canvas export cannot occur here.
 */
async function downloadImage() {
  const source = canvas.value?.querySelector("svg");
  if (!source) return;

  const box = source.getBoundingClientRect();
  const width = Math.max(Math.ceil(box.width || source.viewBox.baseVal.width || 800), 1);
  const height = Math.max(Math.ceil(box.height || source.viewBox.baseVal.height || 600), 1);

  const clone = source.cloneNode(true) as SVGSVGElement;
  clone.setAttribute("xmlns", "http://www.w3.org/2000/svg");
  clone.setAttribute("width", String(width));
  clone.setAttribute("height", String(height));

  const markup = new XMLSerializer().serializeToString(clone);
  const svgURL = URL.createObjectURL(new Blob([markup], { type: "image/svg+xml;charset=utf-8" }));
  try {
    const image = new Image();
    image.decoding = "sync";
    await new Promise<void>((resolve, reject) => {
      image.onload = () => resolve();
      image.onerror = () => reject(new Error("svg load failed"));
      image.src = svgURL;
    });

    // 2x keeps the text crisp when the PNG is pasted into a document.
    const scale = 2;
    const target = document.createElement("canvas");
    target.width = width * scale;
    target.height = height * scale;
    const context = target.getContext("2d");
    if (!context) throw new Error("canvas unavailable");
    // The skin's own canvas goes behind the drawing: a dark skin's light
    // labels on a white sheet would be an unreadable export.
    context.fillStyle = (shell.value && getComputedStyle(shell.value).backgroundColor) || "#ffffff";
    context.fillRect(0, 0, target.width, target.height);
    context.setTransform(scale, 0, 0, scale, 0, 0);
    context.drawImage(image, 0, 0);

    const blob = await new Promise<Blob | null>((resolve) => target.toBlob(resolve, "image/png"));
    if (!blob) throw new Error("encode failed");

    const pngURL = URL.createObjectURL(blob);
    const link = document.createElement("a");
    link.href = pngURL;
    link.download = `mermaid-${new Date().toISOString().replace(/[:.]/g, "-")}.png`;
    link.click();
    window.setTimeout(() => URL.revokeObjectURL(pngURL), 1000);
  } catch {
    toast(t("mermaidDiagram.downloadFailed"), { tone: "error" });
  } finally {
    URL.revokeObjectURL(svgURL);
  }
}

// The skin is a render input, not a style: mermaid writes its colours into the SVG
// it returns, so a diagram on screen has to be produced again to change. Resetting
// the runtime first is what makes the new render read the new tokens. The chosen
// colour palette rides the same path — it is applied at the same initialize, so
// switching it is the same reset-and-render.
watch(
  [() => (repair.phase === "drawn" ? repair.text : null), themeVersion, diagramPaletteVersion],
  ([source], previous) => {
    const restyled = !!previous && (previous[1] !== themeVersion.value || previous[2] !== diagramPaletteVersion.value);
    if (restyled) resetMermaidTheme();
    void render(source as string | null, restyled ? null : repair.result);
  },
  { immediate: true },
);
onBeforeUnmount(() => {
  generation++;
});
</script>

<template>
  <!-- A source that does not draw holds its place while a model writes it
       again, and is otherwise shown as what it is: the reason, and the code.
       No frame around a frame. -->
  <BlockRepair
    v-if="repair.phase === 'waiting' || repair.phase === 'failed' || error"
    v-model:open="repair.sourceOpen"
    class="mermaid-diagram"
    :state="repair.phase === 'waiting' ? 'waiting' : 'failed'"
    :label="t(`contentBlock.diagram.${kind}`)"
    :source="source"
    lang="mermaid"
    :hint="t(repair.waitsForAnswer ? 'blockRepair.afterAnswer.mermaid' : 'blockRepair.hint.mermaid')"
    :reason="`Mermaid: ${error || repair.error}`"
    :retryable="repair.canRetry && !error"
    :unavailable="repair.unavailable"
    :cut="cut && !error"
    @retry="repair.retry()"
  />
  <BlockFrame
    v-else
    :ref="bindFrame"
    class="mermaid-diagram"
    :label="t(`contentBlock.diagram.${kind}`)"
    :fullscreen="fullscreen"
    :role="fullscreen ? 'dialog' : undefined"
    :aria-modal="fullscreen ? 'true' : undefined"
  >
    <template v-if="repair.phase === 'drawn' && repair.how !== 'source'" #status>
      <BlockRepair v-model:open="repair.sourceOpen" :state="repair.how === 'model' ? 'redrawn' : 'fixed'" />
    </template>
    <template #actions>
      <!-- What is drawn, which is what a corrected block's code now is. -->
      <BlockCopy :content="() => repair.text" :label="t('contentBlock.copyDiagramCode')" glyph="code" />
      <PgIconButton :label="t('contentBlock.downloadImage')" :size="28" :disabled="!svg" data-block-action="download" @click="downloadImage">
        <BlockGlyph name="download" />
      </PgIconButton>
      <!-- The menu opens on the page, which a browser does not paint while
           one element is fullscreen; the colours are chosen before going in. -->
      <DiagramPaletteMenu v-if="!fullscreen" />
      <PgIconButton :label="t(fullscreen ? 'contentBlock.exitFullscreen' : 'contentBlock.fullscreen')" :size="28" data-block-action="fullscreen" @click="toggleFullscreen">
        <BlockGlyph :name="fullscreen ? 'shrink' : 'expand'" />
      </PgIconButton>
    </template>
    <!-- The SVG is produced in strict mode and sanitized before insertion. -->
    <div v-if="svg" ref="canvas" class="canvas" :class="{ veiled: veil }" v-html="svg" />
    <!-- Read where it stands, not announced: an answer is not read out as it is drawn (ui-details 46). -->
    <div v-else class="canvas pending">
      <PgBreathingDot /><span>{{ t("contentBlock.rendering") }}</span>
    </div>
    <CodeBlock v-if="repair.sourceOpen" class="original-source" :code="source" lang="mermaid" :collapsed-height="240" />
  </BlockFrame>
</template>

<style scoped lang="scss">
.mermaid-diagram {
  min-width: 0;
}

/* The drawing has the frame's whole body to itself: every control is in the
   header above it (ui-details 06). */
.canvas {
  min-width: 0;
  overflow: auto;
  /* Thirty-two above and below the drawing, twenty-four at the sides (board 06). */
  padding: 32px 24px;

  /* Hidden for the one frame between insertion and the soften pass; the swap
     comment in render() has the why. Space is kept, so the page does not shift. */
  &.veiled {
    visibility: hidden;
  }

  &.pending {
    display: flex;
    align-items: center;
    justify-content: center;
    gap: 8px;
    min-height: 120px;
    color: var(--el-text-color-secondary);
    font-size: var(--pg-font-aux);
    line-height: var(--pg-line-aux);
  }

  :deep(svg) {
    display: block;
    width: auto;
    min-width: 420px;
    max-width: none;
    height: auto;
    margin: 0 auto;
  }

  /* A plain box has a control's corners (ui-details 06). Only the default
     rectangle: the shapes that mean something keep their own. */
  :deep(svg g.node rect.basic) {
    rx: 8px;
    ry: 8px;
  }
}

/* Fullscreen: the drawing is centred in what the header leaves and scaled to
   fit it, instead of scrolling. */
.mermaid-diagram.is-fullscreen .canvas,
.mermaid-diagram:fullscreen .canvas {
  flex: 1 1 auto;
  min-height: 0;
  display: flex;
  align-items: center;
  justify-content: center;

  :deep(svg) {
    min-width: 0;
    max-width: 100%;
    max-height: 100%;
  }
}

/* What was written, under a diagram drawn from a corrected source: part of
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
    padding: 16px;
  }
}
</style>
