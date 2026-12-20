<script setup lang="ts">
import { computed, ref } from "vue";
import { useI18n } from "vue-i18n";
import type { DiffLine } from "@/agent/displayDiff";
import DiffCodeText from "./review/DiffCodeText.vue";
import { changedRanges, fileLanguage } from "./review/diffHighlight";
import { useDiffFold } from "./review/useDiffFold";
import ReviewAddButton from "./review/ReviewAddButton.vue";
import ReviewThread from "./review/ReviewThread.vue";
import { useLineReview, type ReviewSlot, type ReviewTarget } from "./review/useLineReview";
import { WrapLines } from "@/components/icons/lineIcons";

/**
 * A change as lines (ui-details 25): number, sign, text, on the same tints
 * and in the same type as the confirmation card's diff, so a change reads the
 * same before it is allowed and after it was made. Long ones start folded.
 * The rows scroll sideways inside their own frame and can be reached by
 * keyboard to do so.
 *
 * Given a `review` target, a line takes comments (parity list #5): a "+"
 * against its number opens a box under it, and what is written waits there
 * until the panel sends the comments together.
 */
const props = withDefaults(defineProps<{ lines: DiffLine[]; label: string; path?: string; collapseOver?: number; review?: ReviewTarget | null; mark?: number | null }>(), { collapseOver: 40, review: null, mark: null });
const { t } = useI18n();

const path = computed(() => props.path ?? props.review?.path ?? "");
const language = computed(() => fileLanguage(path.value));
const isMarked = (line: DiffLine) => props.mark !== null && line.kind !== "del" && line.kind !== "gap" && line.no === props.mark;
const { shown, expanded, collapsible, next, toggle } = useDiffFold(
  computed(() => props.lines), () => props.collapseOver, () => path.value, isMarked,
);
const ranges = computed(() => changedRanges(shown.value));
const wrap = ref(false);
const hasLongLines = computed(() => shown.value.some(line => line.text.length > 100));

/** A line's place for a comment: the file as it is now for an added or unchanged line, as it was for a removed one. */
function slotOf(line: DiffLine, index: number): ReviewSlot | null {
  if (line.kind === "gap" || line.no === undefined) return null;
  return { key: `l${index}`, side: line.kind === "del" ? "old" : "new", line: line.no, text: line.text };
}
const slots = computed(() => shown.value.flatMap((line, index) => slotOf(line, index) ?? []));
const rows = ref<HTMLElement | null>(null);
const { reviewOn, commentsAt, tabStop, picked, pick, move, open, edit, close, save, remove, threadShown, editorAt } =
  useLineReview(rows, () => props.review, () => slots.value);
const where = (slot: ReviewSlot) => (slot.side === "old" ? t("review.atRemovedLine", { n: slot.line }) : t("review.atLine", { n: slot.line }));
const addLabel = (slot: ReviewSlot) => (slot.side === "old" ? t("review.commentOnRemovedLine", { n: slot.line }) : t("review.commentOnLine", { n: slot.line }));
</script>

<template>
  <div class="change-diff" data-testid="change-diff">
    <div v-if="hasLongLines" class="diff-options">
      <button type="button" :aria-pressed="wrap" @click="wrap = !wrap">
        <WrapLines width="16" height="16" />
        {{ t("files.wrapLines") }}
      </button>
    </div>
    <div ref="rows" class="rows" :class="{ wrapped: wrap }" tabindex="0" role="group" :aria-label="label">
      <template v-for="(line, index) in shown" :key="index">
        <div class="line" :class="[line.kind, { picked: reviewOn && picked === `l${index}`, marked: isMarked(line) }]" @click="reviewOn && slotOf(line, index) && pick(`l${index}`)">
          <span class="no">{{ line.kind === "gap" ? "" : line.no ?? "" }}</span>
          <span class="sign" aria-hidden="true">{{ line.kind === "add" ? "+" : line.kind === "del" ? "−" : "" }}</span>
          <span v-if="line.kind === 'gap'" class="text">{{ line.skipped ? t(line.omitted ? "files.omittedLines" : "files.unchangedLines", { n: line.skipped }, line.skipped) : "⋯" }}</span>
          <DiffCodeText v-else class="text" :text="line.text" :language="language" :range="ranges.get(index)" />
          <ReviewAddButton
            v-if="reviewOn && slotOf(line, index)"
            :slot-key="`l${index}`"
            :label="addLabel(slotOf(line, index)!)"
            :tab-stop="tabStop === `l${index}`"
            @open="open(`l${index}`)"
            @move="move($event, `l${index}`)"
            @focus="pick(`l${index}`)"
          />
        </div>
        <div v-if="line.noNewline" class="eof-note">{{ t("files.noFinalNewline") }}</div>
        <ReviewThread
          v-if="slotOf(line, index) && threadShown(slotOf(line, index)!)"
          :comments="commentsAt(slotOf(line, index)!)"
          :editor="editorAt(slotOf(line, index)!)"
          :where="where(slotOf(line, index)!)"
          @save="save(slotOf(line, index)!, $event)"
          @cancel="close"
          @edit="edit(`l${index}`, $event)"
          @remove="remove(`l${index}`, $event)"
        />
      </template>
    </div>
    <button v-if="collapsible" type="button" class="more" :aria-expanded="expanded" @click="toggle">
      {{ expanded ? t("files.showFewerLines") : t("files.showMoreLines", { n: next }, next) }}
    </button>
  </div>
</template>

<style scoped>
.change-diff { min-width: 0; }
.rows {
  overflow-x: auto;
  overscroll-behavior-x: contain;
  font: 0.8125rem/1.375rem var(--pg-mono);
}
.diff-options { display: flex; justify-content: flex-end; padding-inline: 6px; border-bottom: 1px solid var(--el-border-color-lighter); }
.diff-options button {
  display: inline-flex; align-items: center; gap: 5px; min-height: 28px; padding-inline: 6px;
  border: 0; border-radius: var(--pg-radius-tag); background: transparent;
  color: var(--el-text-color-secondary); font: inherit; font-size: var(--pg-font-note); cursor: pointer;
}
.diff-options button:hover, .diff-options button[aria-pressed=true] { background: var(--el-fill-color); color: var(--el-text-color-primary); }
.diff-options button:focus-visible { outline: 2px solid var(--el-color-primary); outline-offset: -2px; }
.wrapped .line { min-width: 0; }
.wrapped .text { min-width: 0; white-space: pre-wrap; overflow-wrap: anywhere; }
.rows:focus-visible {
  outline: 2px solid var(--el-color-primary);
  outline-offset: -2px;
}
.line {
  position: relative;
  display: flex;
  min-width: max-content;
  min-height: 22px;
}
.line.add { --review-emphasis: color-mix(in srgb, var(--el-color-success) 26%, transparent); background: var(--el-color-success-light-9); }
/* The line a review finding points at: a bar at its edge, over whatever tint it has. */
.line.marked { box-shadow: inset 3px 0 0 var(--el-color-warning); }
.line.marked:not(.add) { background: var(--el-color-warning-light-9); }
@media (forced-colors: active) { .line.marked { outline: 2px solid Highlight; outline-offset: -2px; } }
.line.del { --review-emphasis: color-mix(in srgb, var(--el-color-danger) 24%, transparent); background: var(--el-color-danger-light-9); }
.no {
  flex: 0 0 40px;
  padding-right: 10px;
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-note);
  text-align: right;
  user-select: none;
}
.sign {
  flex: 0 0 16px;
  color: var(--el-text-color-secondary);
  user-select: none;
}
.add .sign { color: var(--pg-success-text); }
.del .sign { color: var(--pg-danger-text); }
.text {
  padding-right: 12px;
  white-space: pre;
}
.line.gap { background: var(--el-fill-color-light); border-block: 1px solid var(--el-border-color-lighter); }
.eof-note { padding-inline-start: 56px; color: var(--el-text-color-secondary); font: var(--pg-font-note)/1.5 var(--el-font-family); }
.gap .text {
  color: var(--el-text-color-secondary);
  font-family: var(--el-font-family);
  font-size: var(--pg-font-note);
}
/* The "+" for a comment covers the sign, against the number: 24 from the
   number's padding to the sign's end. It shows on the line pointed at, the
   line tapped or moved to, and on focus. */
.line { --review-add-left: 32px; }
.line:hover > .review-add,
.line.picked > .review-add {
  opacity: 1;
  pointer-events: auto;
}
.line.picked { box-shadow: inset 2px 0 0 var(--el-color-primary); }
.more {
  display: block;
  width: 100%;
  padding: 6px 12px;
  border: 0;
  border-top: 1px solid var(--el-border-color-lighter);
  background: none;
  color: var(--el-text-color-secondary);
  font: inherit;
  font-size: var(--pg-font-note);
  text-align: left;
  cursor: pointer;
}
.more:hover { color: var(--el-text-color-primary); }
.more:focus-visible {
  outline: 2px solid var(--el-color-primary);
  outline-offset: -2px;
}
</style>
