<script setup lang="ts">
import PgBreathingDot from "@/components/base/PgBreathingDot.vue";
import { Check } from "@/components/icons/lineIcons";
import { markOf } from "./todoMarks";
import type { TodoStatus } from "@/api/types";

/**
 * One item's state, as a shape (board 03): a tick in the success ink, the
 * accent dot — breathing while a run is on it — a hollow ring, or the list's
 * mark for a step that is blocked or cancelled.
 *
 * The plan above the composer and an update's list opened in the work log draw
 * their items with this, so the two never disagree about what a state looks like.
 *
 * Decorative beside the item's words unless given a label, which is then its
 * name: the opened list passes the state's word, since the shape alone says
 * nothing to a screen reader.
 */
defineProps<{ status: TodoStatus; live?: boolean; label?: string }>();
</script>

<template>
  <span class="todo-mark" :class="status" :role="label ? 'img' : undefined" :aria-label="label || undefined" :aria-hidden="label ? undefined : 'true'">
    <Check v-if="status === 'completed'" class="tick" />
    <PgBreathingDot v-else-if="status === 'in_progress' && live" />
    <span v-else-if="status === 'in_progress'" class="dot" />
    <span v-else-if="status === 'pending'" class="ring" />
    <template v-else>{{ markOf(status) }}</template>
  </span>
</template>

<style scoped lang="scss">
/* One 16px slot whatever it holds, so the words after it start on one line. */
.todo-mark {
  flex: none;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 16px;
  height: 16px;
  font-family: var(--pg-mono);
  line-height: 1;
  color: var(--el-text-color-secondary);

  &.blocked {
    color: var(--pg-warning-text);
  }
}

.tick {
  width: 16px;
  height: 16px;
  color: var(--pg-success-text);
}

.dot {
  width: 8px;
  height: 8px;
  border-radius: 50%;
  background: var(--el-color-primary);
}

.ring {
  box-sizing: border-box;
  width: 12px;
  height: 12px;
  border: 1.5px solid var(--el-border-color-hover);
  border-radius: 50%;
}
</style>
