<script setup lang="ts" generic="T extends string">
import { ref } from "vue";
import { rovingIndex, rovingMove } from "./base/roving";

/**
 * The small pills at the top of a side panel (ui-details 25, 36): "文件 / 改动",
 * "任务 5 / 运行记录". The current one sits on a fill; the others are words.
 * Underlined tabs (PgTabs) are for the parts of a page; a panel's top bar is
 * too narrow for them.
 *
 * One stop to a keyboard: Tab reaches the current pill, the arrows move and
 * show at once, Home and End jump.
 */
export interface PanelPill<V extends string = string> {
  value: V;
  label: string;
  count?: number | string;
}

const props = defineProps<{
  pills: readonly PanelPill<T>[];
  /** What the pills switch. Read out, not shown. */
  label: string;
  /** Prefix for the pill and panel ids: `${id}-tab-${value}`, `${id}-panel-${value}`. */
  id: string;
}>();
const model = defineModel<T>({ required: true });
const root = ref<HTMLElement | null>(null);

function onKey(event: KeyboardEvent) {
  const move = rovingMove(event.key, "horizontal");
  if (!move) return;
  event.preventDefault();
  const buttons = Array.from(root.value?.querySelectorAll<HTMLElement>("[role='tab']") ?? []);
  const current = Math.max(0, props.pills.findIndex((pill) => pill.value === model.value));
  const next = rovingIndex(props.pills.length, current, move, () => true);
  const pill = props.pills[next];
  if (!pill) return;
  model.value = pill.value;
  buttons[next]?.focus();
}
</script>

<template>
  <div ref="root" class="pills" role="tablist" :aria-label="label" @keydown="onKey">
    <button
      v-for="pill in pills"
      :id="`${id}-tab-${pill.value}`"
      :key="pill.value"
      type="button"
      role="tab"
      class="pill"
      :class="{ 'is-on': pill.value === model }"
      :aria-selected="pill.value === model"
      :aria-controls="`${id}-panel-${pill.value}`"
      :tabindex="pill.value === model ? 0 : -1"
      :data-testid="`${id}-tab-${pill.value}`"
      @click="model = pill.value"
    >
      <span>{{ pill.label }}</span>
      <span v-if="pill.count !== undefined && pill.count !== ''" class="pill-count">{{ pill.count }}</span>
    </button>
  </div>
</template>

<style scoped>
.pills {
  display: flex;
  align-items: center;
  gap: 4px;
  min-width: 0;
}
.pill {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  height: 28px;
  padding: 0 10px;
  border: 0;
  border-radius: var(--pg-radius-control);
  background: transparent;
  color: var(--el-text-color-regular);
  font: inherit;
  font-size: var(--pg-font-aux);
  line-height: var(--pg-line-aux);
  white-space: nowrap;
  cursor: pointer;
  transition: background-color var(--pg-dur-fast) var(--pg-ease), color var(--pg-dur-fast) var(--pg-ease);
}
.pill:hover {
  background: var(--pg-chrome-hover);
  color: var(--el-text-color-primary);
  transition-duration: 0s;
}
.pill.is-on {
  background: var(--el-fill-color-light);
  color: var(--el-text-color-primary);
  font-weight: 500;
}
.pill:focus-visible {
  outline-offset: -2px;
}
.pill-count {
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-note);
  font-weight: 400;
  line-height: var(--pg-line-note);
  font-variant-numeric: tabular-nums;
}
</style>
