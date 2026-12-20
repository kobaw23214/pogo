<script setup lang="ts">
import { vTip } from "@/components/base/tip";
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from "vue";
import { useI18n } from "vue-i18n";
import type { LiveRow } from "@/agent/liveFileArgs";

/**
 * A file being written, drawn as the finished card draws its diff (DiffView):
 * the path and +N −M on top, added lines green, removed ones red — so when
 * the step finishes nothing changes shape. The rows sit in a box that keeps
 * the newest line in view while it is typed, until the reader scrolls up to
 * read; scrolling back down picks it up again.
 *
 * A write that replaces a file (11-28) shows the change being made instead of
 * every line (`rewrite`, while it arrives): how far it has come along the old
 * file (a hairline under the head, and in words), and only the rows that differ.
 */
const props = defineProps<{
  path: string | null;
  added: number;
  removed: number;
  /** Shows −M too (an edit), not only +N. */
  showRemoved?: boolean;
  rows: LiveRow[];
  /** Lines above the first row that are not drawn. */
  earlier: number;
  /** A write replacing a file, while it arrives: lines of it so far, lines the file had, too far from it to compare. */
  rewrite?: { reached: number; base: number; over: boolean };
  /** The rows are a finished diff: read from its top, not followed at its end. */
  top?: boolean;
}>();

const { t } = useI18n();
const progress = computed(() => props.rewrite && props.rewrite.base > 0 ? Math.min(1, props.rewrite.reached / props.rewrite.base) : undefined);
const note = computed(() => !props.rewrite ? "" : props.rewrite.over ? t("incomingArgs.rewriteOver") : t("incomingArgs.rewriting", { reached: props.rewrite.reached, base: props.rewrite.base }));
// Nothing different yet is something to say, not an empty box.
const empty = computed(() => props.rewrite && !props.rewrite.over ? t("incomingArgs.rewriteSame") : "");
const box = ref<HTMLElement | null>(null);
let following = true;
const nearEnd = (el: HTMLElement) => el.scrollHeight - el.scrollTop - el.clientHeight <= 24;
function onScroll() {
  if (box.value) following = nearEnd(box.value);
}
function keepEnd() {
  const el = box.value;
  if (el && following && !props.top) el.scrollTop = el.scrollHeight;
}
watch(() => props.rows, () => void nextTick(keepEnd), { flush: "post" });
// A rewrite once written is a finished diff, read from where it starts — unless the reader has scrolled away.
function toTop() {
  if (box.value) box.value.scrollTop = 0;
}
watch(() => props.top, top => {
  if (!top || !following) return;
  void nextTick(toTop);
}, { flush: "post" });
// Folded work hides the box (display: none), where a scroll position cannot be set, and the browser gives it back
// its old one when it shows again — a finished diff then opened part way down (11-28). Placed again on showing.
let hidden = true;
const sized = typeof ResizeObserver === "undefined" ? null : new ResizeObserver(() => {
  const el = box.value;
  if (!el) return;
  const now = el.clientHeight === 0;
  if (hidden && !now) {
    if (props.top) toTop();
    else keepEnd();
  }
  hidden = now;
});
onMounted(() => {
  keepEnd();
  if (box.value) sized?.observe(box.value);
});
onBeforeUnmount(() => sized?.disconnect());
</script>

<template>
  <div class="diff live-diff" data-testid="live-file-diff">
    <div class="head">
      <span class="path" v-tip="path || ''">{{ path || "…" }}</span>
      <span class="stat">
        <span class="plus">+{{ added }}</span>
        <span v-if="showRemoved" class="minus">-{{ removed }}</span>
      </span>
      <span v-if="progress !== undefined" class="progress" aria-hidden="true"><span class="progress-fill" :style="{ transform: `scaleX(${progress})` }" /></span>
    </div>
    <div v-if="note" class="note" :class="{ warn: rewrite?.over }" data-testid="live-file-note">{{ note }}</div>
    <div ref="box" class="rows" @scroll.passive="onScroll">
      <div v-if="earlier" class="row meta">{{ t("incomingArgs.earlierLines", { n: earlier }, earlier) }}</div>
      <div v-for="(row, i) in rows" :key="row.key ?? i" class="row" :class="row.kind">{{ row.skip === undefined ? row.text : row.text + t("diffView.unchanged", { n: row.skip }, row.skip) }}</div>
      <div v-if="!rows.length && empty" class="row meta" data-testid="live-file-empty">{{ empty }}</div>
    </div>
  </div>
</template>

<style scoped lang="scss">
/* DiffView's own look, line for line, and a box of about sixteen rows. */
.diff {
  border: 1px solid var(--el-border-color-lighter);
  border-radius: var(--pg-radius-tag);
  overflow: hidden;
}

.head {
  position: relative;
  display: flex;
  align-items: center;
  gap: 10px;
  padding: 5px 10px;
  background: var(--el-fill-color-light);
  border-bottom: 1px solid var(--el-border-color-lighter);
  font-size: 0.75rem;
}

/* How far a rewrite has come along the file: a hairline on the head's lower edge. */
.progress {
  position: absolute;
  left: 0;
  right: 0;
  bottom: -1px;
  height: 2px;
  overflow: hidden;
}

.progress-fill {
  display: block;
  height: 100%;
  background: var(--el-color-primary);
  transform-origin: left center;
  transition: transform var(--pg-dur-slow) var(--pg-ease);
}

@media (prefers-reduced-motion: reduce) {
  .progress-fill { transition: none; }
}

.note {
  padding: 4px 10px;
  border-bottom: 1px solid var(--el-border-color-lighter);
  color: var(--el-text-color-secondary);
  font-size: 0.75rem;
  line-height: 1.5;
  font-variant-numeric: tabular-nums;

  &.warn { color: var(--pg-warning-text, var(--el-color-warning)); }
}

.path {
  min-width: 0;
  font-family: ui-monospace, SFMono-Regular, Menlo, monospace;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.stat {
  margin-left: auto;
  display: flex;
  gap: 6px;
  font-variant-numeric: tabular-nums;
}

.plus { color: var(--pg-success-text); }
.minus { color: var(--pg-danger-text); }

.rows {
  max-height: calc(16 * 0.75rem * 1.55);
  overflow: auto;
  overscroll-behavior: contain;
}

.row {
  padding: 0 10px;
  font: 0.75rem/1.55 ui-monospace, SFMono-Regular, Menlo, monospace;
  white-space: pre;

  &.add {
    background: color-mix(in srgb, var(--el-color-success) 12%, transparent);
    color: var(--pg-success-text);
  }

  &.del {
    background: color-mix(in srgb, var(--el-color-danger) 12%, transparent);
    color: var(--pg-danger-text);
  }

  &.meta {
    color: var(--el-text-color-secondary);
    background: var(--el-fill-color-lighter);
  }

  &.ctx { color: var(--el-text-color-regular); }
}
</style>
