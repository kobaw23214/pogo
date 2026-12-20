<script setup lang="ts">
import { computed, ref } from "vue";
import { useI18n } from "vue-i18n";
import { parsePatch, type DiffSide } from "@/agent/patch";
import DiffCodeText from "./review/DiffCodeText.vue";
import { fileLanguage, replacement } from "./review/diffHighlight";
import { useDiffFold } from "./review/useDiffFold";
import ReviewAddButton from "./review/ReviewAddButton.vue";
import ReviewThread from "./review/ReviewThread.vue";
import { useLineReview, type ReviewSlot, type ReviewTarget } from "./review/useLineReview";

// Side-by-side rendering of a unified patch. The diff itself is computed in
// Go; this component only re-aligns what diff.Unified already decided — the
// "never re-implement diff in JS" rule from DiffView still holds.
//
// Given a `review` target, a line takes comments as in the one-column view
// (parity list #5): a removed line on the left, an added or unchanged one on
// the right — each line of the file has one place to be commented on.
const props = withDefaults(
  defineProps<{
    patch: string;
    path?: string;
    /** collapseOver is the row count past which the view starts folded. */
    collapseOver?: number;
    review?: ReviewTarget | null;
    /** A line of the file as it is now that a review finding points at (code review). */
    mark?: number | null;
  }>(),
  { collapseOver: 40, review: null, mark: null },
);

const parsed = computed(() => parsePatch(props.patch));

interface FlatRow {
  key: string;
  kind: "hunk" | "line";
  header?: string;
  left?: DiffSide;
  right?: DiffSide;
}

const rows = computed<FlatRow[]>(() => {
  const p = parsed.value;
  if (!p) return [];
  const out: FlatRow[] = [];
  p.hunks.forEach((h, hi) => {
    out.push({ key: `h${hi}`, kind: "hunk", header: h.header });
    h.rows.forEach((r, ri) => out.push({ key: `${hi}:${ri}`, kind: "line", left: r.left, right: r.right }));
  });
  return out;
});

const { t } = useI18n();

const path = computed(() => props.path ?? props.review?.path ?? parsed.value?.path ?? "");
const language = computed(() => fileLanguage(path.value));
const isMarked = (r: FlatRow, cell: "left" | "right") =>
  cell === "right" && props.mark !== null && !!r.right && (r.right.kind === "add" || r.right.kind === "ctx") && r.right.no === props.mark;
const { shown, expanded, collapsible, next, toggle } = useDiffFold(
  rows, () => props.collapseOver, () => path.value, row => isMarked(row, "right"),
);
const ranges = computed(() => shown.value.map(row =>
  row.left?.kind === "del" && row.right?.kind === "add" ? replacement(row.left.text, row.right.text) : null,
));

/** The cell's place for a comment: a removed line on the left, an added or unchanged one on the right. */
function slotOf(r: FlatRow, cell: "left" | "right"): ReviewSlot | null {
  const side = cell === "left" ? r.left : r.right;
  if (r.kind !== "line" || !side || side.no === undefined) return null;
  if (cell === "left" ? side.kind !== "del" : side.kind !== "add" && side.kind !== "ctx") return null;
  return { key: `${cell === "left" ? "L" : "R"}${r.key}`, side: cell === "left" ? "old" : "new", line: side.no, text: side.text };
}
const slots = computed(() => shown.value.flatMap((r) => [slotOf(r, "left"), slotOf(r, "right")].filter((s): s is ReviewSlot => !!s)));
const rowsEl = ref<HTMLElement | null>(null);
const { reviewOn, commentsAt, tabStop, picked, pick, move, open, edit, close, save, remove, threadShown, editorAt } =
  useLineReview(rowsEl, () => props.review, () => slots.value);
const where = (slot: ReviewSlot) => (slot.side === "old" ? t("review.atRemovedLine", { n: slot.line }) : t("review.atLine", { n: slot.line }));
const addLabel = (slot: ReviewSlot) => (slot.side === "old" ? t("review.commentOnRemovedLine", { n: slot.line }) : t("review.commentOnLine", { n: slot.line }));
/** The row's threads, left cell's first. */
const threadsOf = (r: FlatRow) => [slotOf(r, "left"), slotOf(r, "right")].filter((s): s is ReviewSlot => !!s && threadShown(s));
</script>

<template>
  <div class="sbs">
    <div v-if="!parsed" class="bad">{{ t("sideBySideDiff.parseError") }}</div>
    <template v-else>
      <div ref="rowsEl" class="rows">
        <template v-for="(r, index) in shown" :key="r.key">
          <div class="row" :class="r.kind">
            <template v-if="r.kind === 'hunk'">
              <span class="hunk">{{ r.header }}</span>
            </template>
            <template v-else>
              <span v-for="cell in (['left', 'right'] as const)" :key="cell" class="cell" :class="[r[cell]!.kind, { picked: reviewOn && slotOf(r, cell) && picked === slotOf(r, cell)!.key, marked: isMarked(r, cell) }]" @click="reviewOn && slotOf(r, cell) && pick(slotOf(r, cell)!.key)">
                <span class="no">{{ r[cell]!.no ?? "" }}</span>
                <span class="txt"><DiffCodeText :text="r[cell]!.text" :language="language" :range="ranges[index]?.[cell === 'left' ? 'old' : 'next']" /><span v-if="r[cell]!.noNewline" class="eof-note">{{ t("files.noFinalNewline") }}</span></span>
                <ReviewAddButton
                  v-if="reviewOn && slotOf(r, cell)"
                  :slot-key="slotOf(r, cell)!.key"
                  :label="addLabel(slotOf(r, cell)!)"
                  :tab-stop="tabStop === slotOf(r, cell)!.key"
                  @open="open(slotOf(r, cell)!.key)"
                  @move="move($event, slotOf(r, cell)!.key)"
                  @focus="pick(slotOf(r, cell)!.key)"
                />
              </span>
            </template>
          </div>
          <ReviewThread
            v-for="slot in threadsOf(r)"
            :key="slot.key"
            :comments="commentsAt(slot)"
            :editor="editorAt(slot)"
            :where="where(slot)"
            @save="save(slot, $event)"
            @cancel="close"
            @edit="edit(slot.key, $event)"
            @remove="remove(slot.key, $event)"
          />
        </template>
      </div>
      <button v-if="collapsible" class="more" type="button" :aria-expanded="expanded" @click="toggle">
        {{ expanded ? t("common.collapse") : t("sideBySideDiff.moreLines", { n: next }) }}
      </button>
    </template>
  </div>
</template>

<style scoped lang="scss">
.sbs {
  border: 1px solid var(--el-border-color-lighter);
  border-radius: var(--pg-radius-tag);
  overflow: hidden;
}

.rows {
  overflow-x: auto;
}

.row {
  &.line {
    display: grid;
    grid-template-columns: repeat(2, minmax(0, 1fr));
  }
}

/* The line a review finding points at: a bar at its edge, over whatever tint it has. */
.cell.marked { box-shadow: inset 3px 0 0 var(--el-color-warning); }
.cell.marked:not(.add) { background: var(--el-color-warning-light-9); }
@media (forced-colors: active) { .cell.marked { outline: 2px solid Highlight; outline-offset: -2px; } }
.cell {
  position: relative;
  display: flex;
  min-width: 0;
  font: 0.75rem/1.55 var(--pg-mono);
  &:first-child { border-inline-end: 1px solid var(--el-border-color-lighter); }
  /* The "+" over the start of the number column. */
  --review-add-left: 0px;

  &.del {
    --review-emphasis: color-mix(in srgb, var(--el-color-danger) 26%, transparent);
    background: color-mix(in srgb, var(--el-color-danger) 12%, transparent);
    .no { color: var(--pg-danger-text); }
  }

  &.add {
    --review-emphasis: color-mix(in srgb, var(--el-color-success) 26%, transparent);
    background: color-mix(in srgb, var(--el-color-success) 12%, transparent);
    .no { color: var(--pg-success-text); }
  }

  &.ctx .txt {
    color: var(--el-text-color-regular);
  }

  &.empty {
    background: var(--el-fill-color-lighter);
  }

  &:hover > .review-add,
  &.picked > .review-add {
    opacity: 1;
    pointer-events: auto;
  }

  &.picked {
    box-shadow: inset 2px 0 0 var(--el-color-primary);
  }
}

.no {
  flex: 0 0 3em;
  padding: 0 6px;
  text-align: right;
  color: var(--el-text-color-secondary);
  user-select: none;
}

.txt {
  white-space: pre-wrap;
  overflow-wrap: anywhere;
  min-width: 0;
  padding-right: 10px;
}

.eof-note { display: block; color: var(--el-text-color-secondary); font: var(--pg-font-note)/1.5 var(--el-font-family); }

.hunk {
  display: block;
  padding: 2px 10px;
  font: var(--pg-font-note)/1.6 ui-monospace, monospace;
  color: var(--el-text-color-secondary);
  background: var(--el-fill-color-light);
  border-top: 1px solid var(--el-border-color-lighter);

  .row:first-child > & {
    border-top: 0;
  }
}

.review-thread {
  --review-thread-indent: 12px;
}

.bad {
  padding: 8px 10px;
  font-size: 0.75rem;
  color: var(--pg-danger-text);
}

.more {
  width: 100%;
  border: 0;
  border-top: 1px solid var(--el-border-color-lighter);
  background: var(--el-fill-color-lighter);
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-note);
  padding: 4px;
  cursor: pointer;

  &:hover {
    background: var(--el-fill-color);
  }
}
</style>
