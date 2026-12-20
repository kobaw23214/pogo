<script setup lang="ts">
import { computed, nextTick, ref, useId, watch } from "vue";
import { useI18n } from "vue-i18n";
import { useWindowSize } from "@vueuse/core";
import { useCardDisclosure } from "@/agent/cardDisclosure";
import { useFullContent } from "@/agent/fullContent";
import { formatDuration } from "@/agent/timeline";
import { thinkingIsARow, thinkingPreviewLines } from "@/agent/textTail";
import type { ToolPresentation } from "@/agent/toolPresentation";
import StreamTailWindow from "./StreamTailWindow.vue";
import ToolCallHeader from "./ToolCallHeader.vue";

/**
 * The model's thinking, as a step of the process (board 15).
 *
 *   while it thinks   up to three of its newest lines, the older ones paler;
 *                     under the run's own status line ("思考中 · 3 秒") when
 *                     the process is folded (`bare`), so it is said once
 *   once it is done   one row, "思考 · 1 秒", closed; under a second it is
 *                     not a row of its own
 *   opened            three lines at 14/24 in the body ink; "展开全文" shows
 *                     the whole text, ten lines and then it scrolls; "收起"
 */
const props = defineProps<{ id: string; text: string; streaming: boolean; durationMs?: number; compact?: boolean; fullDetails?: boolean; reveal?: boolean; revealVersion?: number; bare?: boolean }>();
const { t } = useI18n();
const bodyId = useId();
const expanded = useCardDisclosure(() => props.id && props.id !== "live" ? `${props.id}:thinking` : undefined, false);
const whole = ref(false);
const revealDismissed = ref(false);
watch(() => [props.reveal, props.revealVersion] as const, () => { revealDismissed.value = false; });
const fullOpen = computed(() => !!props.fullDetails || !!props.reveal && !revealDismissed.value || expanded.value && !props.compact);
const showingWhole = computed(() => whole.value || !!props.reveal && !revealDismissed.value);
const scrollOpen = computed(() => fullOpen.value && showingWhole.value);
const mounted = ref(fullOpen.value);
watch(fullOpen, value => { if (value) mounted.value = true; else whole.value = false; }, { flush: "sync" });
// Opening thinking that a lite snapshot shortened brings the rest of it
// (agent/fullContent.ts); the opening part shows meanwhile.
const fullContent = useFullContent();
watch(fullOpen, open => {
  if (open && props.id && props.id !== "live" && fullContent?.thinkingClipped(props.id)) void fullContent.complete({ messages: [props.id] }).catch(() => {});
}, { immediate: true });
// While it thinks, a collapsed block shows up to three newest rows, fewer on
// a short window (agent/textTail.ts); the box grows to them and no further.
const { width: viewportWidth, height: viewportHeight } = useWindowSize();
const previewLines = computed(() => thinkingPreviewLines(viewportHeight.value));
// Settled thinking is one quiet row: the excerpt was there to show live
// progress, and after the turn it only pushes the tools and prose down. No
// "recent excerpt", "full text" or "in progress" labels: the row's name and
// the run's status line already say which it is.
const presentation = computed<ToolPresentation>(() => ({
  glyph: "thinking",
  name: t(props.streaming ? "thinkingBlock.live" : "thinkingBlock.title"),
  meta: (props.durationMs !== undefined && formatDuration(props.durationMs)) || undefined,
  protocolName: t("thinkingBlock.title"),
  state: props.streaming ? "running" : "done",
}));
// Under a second of thought is part of the step it led to, not a row of its
// own — unless the reader asked to see everything, or opened it already.
const hidden = computed(() => !props.streaming && !thinkingIsARow(props.durationMs) && !fullOpen.value && !props.fullDetails);
// Folded and live, the run's status line above already names the thinking.
const headless = computed(() => !!props.bare && props.streaming && !fullOpen.value);
const body = ref<HTMLElement | null>(null);
const overflowing = ref(false);
// Keep the button through a change of view until the new body is measured,
// so "Show less" retains focus when its three-line preview still overflows.
const collapseAvailable = ref(false);
const showCollapse = computed(() => fullOpen.value && !props.compact && (showingWhole.value || collapseAvailable.value || !props.fullDetails));
const collapseLabel = computed(() => t(!showingWhole.value && overflowing.value ? "thinkingBlock.showAll" : showingWhole.value && props.fullDetails ? "thinkingBlock.collapseAll" : "thinkingBlock.collapse"));

function updatePreview() {
  const el = body.value;
  overflowing.value = !!(fullOpen.value && el && el.clientHeight > 0 && el.scrollHeight > el.clientHeight + 1);
  collapseAvailable.value = showingWhole.value || overflowing.value;
  if (fullOpen.value && !showingWhole.value && el) el.scrollTop = props.streaming ? el.scrollHeight : 0;
}
watch([body, fullOpen, showingWhole, () => props.text, () => props.streaming, () => props.compact, () => props.fullDetails, viewportWidth, viewportHeight], updatePreview, { flush: "post" });
watch(body, (el, _previous, onCleanup) => {
  if (!el || typeof ResizeObserver === "undefined") return;
  const observer = new ResizeObserver(updatePreview);
  observer.observe(el);
  onCleanup(() => observer.disconnect());
}, { flush: "post" });

let followTail = true;
let interactionVersion = 0;
let savedScrollTop: number | undefined;
let scrollResetPending = false;
const nearBottom = (el: HTMLElement) => el.scrollHeight - el.scrollTop - el.clientHeight <= 24;

function onScroll() {
  if (!scrollOpen.value || !body.value) return;
  savedScrollTop = body.value.scrollTop;
  followTail = nearBottom(body.value);
  interactionVersion++;
}
function onWheel(event: WheelEvent) {
  if (scrollOpen.value && event.deltaY < 0) { followTail = false; interactionVersion++; }
}
function onKeydown(event: KeyboardEvent) {
  if (scrollOpen.value && ["ArrowUp", "PageUp", "Home"].includes(event.key)) { followTail = false; interactionVersion++; }
}
function toggle() {
  if (props.compact || props.fullDetails) return;
  const next = !fullOpen.value;
  revealDismissed.value = true;
  expanded.value = next;
  if (!next) whole.value = false;
}

function collapse() {
  if (!showingWhole.value && overflowing.value) whole.value = true;
  else if (props.fullDetails) { whole.value = false; revealDismissed.value = true; }
  else toggle();
}
function resetScrollIntent() {
  if (!scrollResetPending) return;
  savedScrollTop = undefined;
  followTail = true;
  interactionVersion++;
  if (body.value) body.value.scrollTop = 0;
  scrollResetPending = false;
}
watch(scrollOpen, async value => {
  if (!value) {
    if (body.value) savedScrollTop = body.value.scrollTop;
    return;
  }
  resetScrollIntent();
  const id = props.id;
  const version = interactionVersion;
  await nextTick();
  if (!scrollOpen.value || props.id !== id || !body.value || version !== interactionVersion) return;
  const el = body.value;
  el.scrollTop = savedScrollTop === undefined ? 0 : followTail ? el.scrollHeight : savedScrollTop;
  followTail = nearBottom(el);
}, { immediate: true });
watch(() => props.id, () => {
  scrollResetPending = true;
  if (scrollOpen.value) resetScrollIntent();
});
watch(() => props.text, async (value, previous) => {
  if (!value.startsWith(previous)) scrollResetPending = true;
  if (!scrollOpen.value || !body.value) return;
  resetScrollIntent();
  const el = body.value;
  const id = props.id;
  const version = interactionVersion;
  const shouldFollow = followTail && nearBottom(el);
  await nextTick();
  if (shouldFollow && scrollOpen.value && props.id === id && body.value === el && version === interactionVersion && followTail) {
    el.scrollTop = el.scrollHeight;
    savedScrollTop = el.scrollTop;
  }
}, { flush: "pre" });
</script>

<template>
  <section v-if="text && !hidden" class="thinking-block" :class="{ compact, headless }">
    <!-- A step like the others in the work (board 02): the same row. -->
    <ToolCallHeader v-if="!headless" layered :presentation="presentation" :expandable="!compact && !fullDetails" :open="fullOpen" :controls="bodyId" @toggle="toggle" />
    <div v-if="mounted" v-show="fullOpen" :id="bodyId" ref="body" class="thinking-full" :class="{ clamped: !showingWhole }" :tabindex="showingWhole ? 0 : undefined" role="region" :aria-label="t('thinkingBlock.full')"
      @scroll.passive="onScroll" @wheel.passive="onWheel" @keydown="onKeydown">{{ text }}</div>
    <!-- Expanded when the whole text is there to read: shown whole, or short enough to fit in three lines. -->
    <button v-if="showCollapse" type="button" class="thinking-collapse" :aria-controls="bodyId" :aria-expanded="showingWhole || !overflowing" @click="collapse">{{ collapseLabel }}</button>
    <StreamTailWindow v-if="!fullOpen && streaming" class="thinking-recent" :text="text" :streaming="streaming" :lines="previewLines" grow />
  </section>
</template>

<style scoped>
/* A row of the work like the others: nothing between it and the next (board 02). */
.thinking-block { margin: 0; min-width: 0; }
.thinking-block.headless { margin-top: 0; }

/* Up to three newest rows, 13/20, each on one line with an ellipsis; the older
   ones paler. Indented to the text of the row or status line above. */
.thinking-recent { margin: 2px 0 0 23px; color: var(--el-text-color-regular); font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); }
/* The window's root is this element (it takes the class), so its height is set here directly. */
.thinking-recent.stw { height: calc(var(--stw-lines, 3) * var(--pg-line-aux)); }
.thinking-recent :deep(.stw-line) { overflow: hidden; line-height: var(--pg-line-aux); text-overflow: ellipsis; white-space: nowrap; }
.thinking-recent :deep(.stw-line:not(:last-child)) { color: var(--el-text-color-placeholder); }

/* Opened: the whole text, 14/24 in the body ink, no wider than the answer;
   ten lines, and then it scrolls. */
.thinking-full {
  max-width: var(--pg-measure);
  max-height: calc(10 * 24px);
  /* Under the row's word: 16 for the icon and 10 to the text (board 15). */
  margin: 8px 0 0 26px;
  overflow: auto;
  overscroll-behavior: contain;
  color: var(--el-text-color-regular);
  font-size: var(--pg-font-ui);
  line-height: 1.5rem;
  white-space: pre-wrap;
  overflow-wrap: anywhere;
  scrollbar-gutter: stable;
}
.thinking-full:focus-visible { outline-offset: 2px; }
.thinking-full.clamped { max-height: calc(3 * 1.5rem); overflow: hidden; }

.thinking-collapse {
  display: inline-flex;
  align-items: center;
  height: 28px;
  margin: 4px 0 0 26px;
  padding: 0;
  border: 0;
  background: transparent;
  color: var(--el-text-color-secondary);
  font: inherit;
  font-size: var(--pg-font-aux);
  line-height: var(--pg-line-aux);
  text-decoration: underline;
  text-underline-offset: 3px;
  cursor: pointer;
}
.thinking-collapse:hover { color: var(--el-text-color-primary); }
</style>
