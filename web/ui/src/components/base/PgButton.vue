<script setup lang="ts">
import PgSpinner from "./PgSpinner.vue";

/**
 * The button, in its three levels (ui-details 11, 36):
 *
 *   solid    the dark one. At most one per page, at the right of the header.
 *   outline  the ordinary one, and the default.
 *   text     for the third thing, which does not need a box.
 *
 * `danger` paints an outline or text button red. There is no solid red on
 * purpose: a destructive action is confirmed, not advertised, and a solid red
 * button shouts before anything has gone wrong.
 *
 * `loading` swaps in a spinner and stops the click, but keeps the button
 * focusable — a disabled attribute would drop keyboard focus to the page
 * while the save it started is still running. The caller changes the label
 * ("Saving…"); the width is the caller's too.
 *
 * Hover lights at once and fades out over 120ms, so sweeping the pointer
 * along a row leaves no trail; a press sinks the button to 97%.
 *
 * A native <button> underneath: its attributes, aria-* included, land on it.
 */
const props = withDefaults(
  defineProps<{
    variant?: "solid" | "outline" | "text";
    /** 32 high, or 28 for a row inside a card or an error bar. */
    size?: "md" | "sm";
    danger?: boolean;
    loading?: boolean;
    disabled?: boolean;
    type?: "button" | "submit" | "reset";
    /** Fill the row — the stacked buttons of a narrow dialog. */
    block?: boolean;
  }>(),
  { variant: "outline", size: "md", danger: false, loading: false, disabled: false, type: "button", block: false },
);

function swallowWhileLoading(event: MouseEvent) {
  if (!props.loading) return;
  event.preventDefault();
  event.stopImmediatePropagation();
}
</script>

<template>
  <button
    :type="type"
    class="pg-btn"
    :class="[`pg-btn--${variant}`, `pg-btn--${size}`, { 'is-danger': danger, 'is-loading': loading, 'is-block': block }]"
    :disabled="disabled"
    :aria-disabled="loading ? 'true' : undefined"
    :aria-busy="loading ? 'true' : undefined"
    @click.capture="swallowWhileLoading"
  >
    <PgSpinner v-if="loading" />
    <span v-else-if="$slots.icon" class="pg-btn__icon" aria-hidden="true"><slot name="icon" /></span>
    <slot />
  </button>
</template>

<style scoped>
.pg-btn {
  flex: none;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  gap: 6px;
  /* In rem, like the text in it: at a larger text size the button grows
     around its words instead of clipping them (ui-details 46). */
  height: 2rem;
  padding: 0 12px;
  border: 1px solid transparent;
  border-radius: var(--pg-radius-control);
  background: transparent;
  color: var(--el-text-color-primary);
  font: inherit;
  font-size: var(--pg-font-ui);
  font-weight: 400;
  line-height: var(--pg-line-ui);
  white-space: nowrap;
  cursor: pointer;
  user-select: none;
  transition:
    background-color var(--pg-dur-fast) var(--pg-ease),
    border-color var(--pg-dur-fast) var(--pg-ease),
    color var(--pg-dur-fast) var(--pg-ease),
    transform var(--pg-dur-fast) var(--pg-ease);
}

/* Lit at once, dimmed over the fast duration. */
.pg-btn:hover {
  transition-duration: 0s;
}

.pg-btn:active:not(:disabled, .is-loading) {
  transform: scale(0.97);
}

.pg-btn--sm {
  height: 1.75rem;
  padding: 0 10px;
  font-size: var(--pg-font-aux);
  line-height: var(--pg-line-aux);
}

.pg-btn.is-block {
  display: flex;
  width: 100%;
}

.pg-btn__icon {
  display: inline-flex;
  font-size: 1rem;
}

/* A raw <svg> in the icon slot is sized like an icon font glyph would be. */
.pg-btn__icon :slotted(svg) {
  width: 1em;
  height: 1em;
}

/* ── solid ── */
/* The boards give a solid button 14 from its edge to its words and a text
   button 4. Every variant carries a 1px border so they stand the same height
   side by side, and that pixel is part of the distance: 13 and 3 here. */
.pg-btn--solid {
  padding: 0 13px;
  border-color: var(--pg-solid);
  background: var(--pg-solid);
  color: var(--pg-on-solid);
  font-weight: 500;
}

.pg-btn--solid:hover {
  border-color: var(--pg-solid-hover);
  background: var(--pg-solid-hover);
}

.pg-btn--solid.pg-btn--sm {
  padding: 0 11px;
}

/* ── outline ── */
.pg-btn--outline {
  border-color: var(--el-border-color);
  background: var(--el-bg-color);
}

.pg-btn--outline:hover {
  border-color: var(--el-border-color-hover);
  background: var(--el-fill-color-lighter);
}

.pg-btn--outline.is-danger {
  border-color: var(--el-color-danger-light-7);
  color: var(--pg-danger-text);
  font-weight: 500;
}

.pg-btn--outline.is-danger:hover {
  border-color: var(--el-color-danger-light-5);
  background: var(--el-color-danger-light-9);
}

/* ── text ── */
.pg-btn--text {
  padding: 0 3px;
  color: var(--el-text-color-regular);
}

.pg-btn--text:hover {
  color: var(--el-text-color-primary);
}

.pg-btn--text.is-danger {
  color: var(--pg-danger-text);
}

/* ── off ── */
.pg-btn:disabled {
  cursor: default;
}

.pg-btn--solid:disabled {
  border-color: var(--el-fill-color-dark);
  background: var(--el-fill-color-dark);
  color: var(--el-bg-color);
}

.pg-btn--outline:disabled {
  border-color: var(--el-border-color-lighter);
  background: var(--el-bg-color);
  color: var(--el-text-color-disabled);
}

.pg-btn--text:disabled {
  color: var(--el-text-color-disabled);
}

.pg-btn.is-loading {
  cursor: progress;
}
</style>
