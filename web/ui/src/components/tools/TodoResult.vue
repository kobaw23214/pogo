<script setup lang="ts">
import { computed } from "vue";
import { useI18n } from "vue-i18n";
import TodoMark from "./TodoMark.vue";
import { todoChanges } from "@/agent/todoChanges";
import type { TodoDetails, TodoItem, TodoStatus } from "@/api/types";

/**
 * A task-list update opened from its row in the work log (board 03): the list
 * as this write left it, and beside each item the write changed, the change —
 * "进行中 → 受阻", "新增". Items the write dropped follow, struck through.
 *
 * It is the record of one write, not the plan: the plan is the bar above the
 * composer. So nothing here moves (no breathing dot), and an older update keeps
 * saying what it said then. What changed is at full strength and the rest
 * steps back, because "what did this update do" is why the row was opened.
 * A task's first list has nothing to compare with and is just the list.
 */
const props = defineProps<{ details: TodoDetails; previous?: TodoItem[] }>();

const { t } = useI18n();

const todos = computed(() => props.details.todos ?? []);
const diff = computed(() => todoChanges(props.previous, todos.value));
const rows = computed(() => todos.value.map((item, index) => {
  const change = diff.value?.items[index] ?? null;
  return { item, added: change?.kind === "added", from: change?.kind === "status" ? change.from : undefined };
}));
const word = (status: TodoStatus) => t(`taskTodo.status.${status}`);
</script>

<template>
  <ol class="todo-snapshot" :class="{ compared: !!diff }" data-testid="todo-snapshot">
    <li v-for="(row, i) in rows" :key="i" :class="[row.item.status, { changed: row.added || !!row.from }]">
      <TodoMark :status="row.item.status" :label="word(row.item.status)" />
      <span class="task">{{ row.item.task }}</span>
      <span v-if="row.added" class="change">{{ t("todoResult.added") }}</span>
      <span v-else-if="row.from" class="change">
        <span>{{ word(row.from) }}</span><span class="arrow" aria-hidden="true">→</span><span class="to" :class="row.item.status">{{ word(row.item.status) }}</span>
      </span>
    </li>
    <li v-for="(item, i) in diff?.removed ?? []" :key="`removed-${i}`" class="removed changed">
      <TodoMark status="cancelled" />
      <span class="task">{{ item.task }}</span>
      <span class="change">{{ t("todoResult.removed") }}</span>
    </li>
  </ol>
</template>

<style scoped lang="scss">
/* Under its row, where every opened step's body starts (ToolCall, 26 in):
   rows 28 high, the mark in a 16px slot like the row's own icon. */
.todo-snapshot {
  list-style: none;
  margin: 0;
  padding: 0;
  font-size: var(--pg-font-aux);
  line-height: var(--pg-line-aux);
}

li {
  display: flex;
  align-items: flex-start;
  gap: 10px;
  padding: 4px 0;
  color: var(--el-text-color-regular);

  > :deep(.todo-mark) {
    margin-top: 2px;
  }
}

.task {
  flex: 1 1 auto;
  min-width: 0;
  overflow-wrap: anywhere;
}

/* Compared with the list before it, what this write left alone steps back. */
.compared li:not(.changed) {
  color: var(--el-text-color-secondary);
}

.compared li.changed {
  color: var(--el-text-color-primary);
}

/* "进行中 → 受阻": where it was, quietly, and where it went in its state's ink. */
.change {
  flex: none;
  display: inline-flex;
  align-items: baseline;
  gap: 4px;
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-aux);
  font-variant-numeric: tabular-nums;
  color: var(--el-text-color-secondary);
  white-space: nowrap;
}

.to {
  font-weight: 500;
  color: var(--el-text-color-regular);

  &.completed {
    color: var(--pg-success-text);
  }

  &.in_progress {
    color: var(--pg-accent-text);
  }

  &.blocked {
    color: var(--pg-warning-text);
  }
}

li.cancelled .task,
li.removed .task {
  text-decoration: line-through;
  text-decoration-color: var(--el-border-color);
}

.compared li.removed {
  color: var(--el-text-color-secondary);
}
</style>
