<script setup lang="ts">
import { vTip } from "@/components/base/tip";
import { Plus } from "@/components/icons/lineIcons";

/**
 * The "+" beside a line of a difference that opens a comment on it (parity
 * list #5). It sits over the line's sign, against the number, and shows while
 * the line is pointed at, picked or focused — one at a time, so its 24 square
 * never crowds a neighbour's. One button of a difference is in the tab order;
 * the arrows move between the lines (the difference's useLineReview).
 */
defineProps<{ slotKey: string; label: string; tabStop: boolean }>();
const emit = defineEmits<{ open: []; move: [KeyboardEvent]; focus: [] }>();
</script>

<template>
  <button
    type="button"
    class="review-add"
    :data-review-slot="slotKey"
    :tabindex="tabStop ? 0 : -1"
    :aria-label="label"
    v-tip="label"
    @click.stop="emit('open')"
    @keydown="emit('move', $event)"
    @focus="emit('focus')"
  >
    <Plus width="14" height="14" />
  </button>
</template>

<style scoped>
.review-add {
  position: absolute;
  top: 50%;
  left: var(--review-add-left, 0);
  z-index: 1;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 24px;
  height: 24px;
  padding: 0;
  border: 0;
  border-radius: var(--pg-radius-tag);
  background: var(--pg-solid);
  color: var(--pg-on-solid);
  cursor: pointer;
  opacity: 0;
  pointer-events: none;
  transform: translateY(-50%);
  transition: opacity var(--pg-dur-fast) var(--pg-ease);
}
.review-add:hover { background: var(--pg-solid-hover); }
.review-add:focus-visible {
  outline: 2px solid var(--el-color-primary);
  outline-offset: 1px;
  opacity: 1;
  pointer-events: auto;
}
@media (prefers-reduced-motion: reduce) {
  .review-add { transition: none; }
}
</style>
