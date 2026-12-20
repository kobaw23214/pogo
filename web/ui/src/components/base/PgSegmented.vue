<script setup lang="ts" generic="T extends string">
import { ref, type Component } from "vue";
import { rovingIndex, rovingMove } from "./roving";
import { vTip, type TipPlacement } from "./tip";

/**
 * The segmented control (ui-details 36): a few options on one track, exactly
 * one of them chosen. It narrows a list ("All / Published / Draft") or picks
 * a view; switching between the parts of a page is PgTabs instead.
 *
 * The chosen segment is a raised chip on the track — the canvas colour, not
 * the accent: being selected is not being live.
 *
 * To a keyboard it is one stop: Tab reaches the chosen segment, the arrows
 * move the choice (and wrap), Home and End jump. It is a radio group, which is
 * also what a screen reader is told.
 *
 * `iconOnly` draws just the icons at 28 square; each option's label is then
 * its accessible name and its hover tip.
 */
export interface PgSegmentedOption<V extends string = string> {
  value: V;
  label: string;
  icon?: Component;
  disabled?: boolean;
}

const props = withDefaults(
  defineProps<{
    options: readonly PgSegmentedOption<T>[];
    /** What the group chooses — "Filter by status". Read out, not shown. */
    label: string;
    iconOnly?: boolean;
    /** "sm" is the compact one for a panel's head: 24 high, the smallest thing to press (ui-details 45), 12px (ui-details 28). */
    size?: "md" | "sm";
    /** Where the tips of an icon-only control open. */
    tipPlacement?: TipPlacement;
  }>(),
  { iconOnly: false, size: "md", tipPlacement: "top" },
);

const model = defineModel<T>({ required: true });
const root = ref<HTMLElement | null>(null);

const enabled = (index: number) => !props.options[index]?.disabled;

/** The one segment in the tab order: the chosen one, or the first usable. */
function tabStop(): number {
  const chosen = props.options.findIndex((option) => option.value === model.value && !option.disabled);
  return chosen >= 0 ? chosen : props.options.findIndex((option) => !option.disabled);
}

function onKey(event: KeyboardEvent) {
  // A radio group moves on either axis.
  const move = rovingMove(event.key, "horizontal") ?? rovingMove(event.key, "vertical");
  if (!move) return;
  event.preventDefault();
  const buttons = Array.from(root.value?.querySelectorAll<HTMLElement>("[role='radio']") ?? []);
  const current = buttons.indexOf(document.activeElement as HTMLElement);
  const next = rovingIndex(props.options.length, current >= 0 ? current : tabStop(), move, enabled);
  const option = props.options[next];
  if (!option || option.disabled) return;
  model.value = option.value;
  buttons[next]?.focus();
}
</script>

<template>
  <div ref="root" class="pg-seg" :class="{ 'is-icons': iconOnly, 'is-sm': size === 'sm' }" role="radiogroup" :aria-label="label" @keydown="onKey">
    <button
      v-for="(option, index) in options"
      :key="option.value"
      v-tip="iconOnly ? { text: option.label, placement: tipPlacement } : null"
      type="button"
      role="radio"
      class="pg-seg__item"
      :class="{ 'is-on': option.value === model }"
      :aria-checked="option.value === model"
      :aria-label="iconOnly ? option.label : undefined"
      :tabindex="index === tabStop() ? 0 : -1"
      :disabled="option.disabled"
      @click="model = option.value"
    >
      <component :is="option.icon" v-if="option.icon" class="pg-seg__icon" aria-hidden="true" />
      <template v-if="!iconOnly">{{ option.label }}</template>
    </button>
  </div>
</template>

<style scoped>
.pg-seg {
  flex: none;
  display: inline-flex;
  align-items: center;
  padding: 2px;
  border-radius: var(--pg-radius-control);
  background: var(--el-fill-color);
  font-size: var(--pg-font-aux);
  line-height: var(--pg-line-aux);
}

.pg-seg__item {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  gap: 6px;
  /* In rem, like its words; an icon-only segment stays the icon's size. */
  height: 1.75rem;
  padding: 0 12px;
  border: 0;
  border-radius: var(--pg-radius-tag);
  background: transparent;
  color: var(--el-text-color-regular);
  font: inherit;
  white-space: nowrap;
  cursor: pointer;
  transition:
    background-color var(--pg-dur-fast) var(--pg-ease),
    color var(--pg-dur-fast) var(--pg-ease);
}

.pg-seg.is-icons .pg-seg__item {
  width: 28px;
  height: 28px;
  padding: 0;
}

.pg-seg.is-sm {
  font-size: var(--pg-font-note);
  line-height: 1.5rem;
}

/* 24 high, not the board's 22: nothing to press is smaller (ui-details 45). */
.pg-seg.is-sm .pg-seg__item {
  height: 1.5rem;
  padding: 0 8px;
}

.pg-seg.is-sm.is-icons .pg-seg__item {
  width: 24px;
  height: 24px;
  padding: 0;
}

.pg-seg__item:hover {
  color: var(--el-text-color-primary);
  transition-duration: 0s;
}

/* The ring is drawn inside the segment (ui-details 45): a segment sits flush
   in its track, and a ring outside it would be cut off by a container that
   clips, such as a panel's head. */
.pg-seg__item:focus-visible {
  outline-offset: -2px;
}

.pg-seg__item.is-on {
  background: var(--pg-segment-thumb);
  box-shadow: var(--pg-shadow-raised);
  color: var(--el-text-color-primary);
  font-weight: 500;
}

.pg-seg__item:disabled {
  color: var(--el-text-color-disabled);
  cursor: default;
}

.pg-seg__icon {
  flex: none;
  width: 16px;
  height: 16px;
}
</style>
