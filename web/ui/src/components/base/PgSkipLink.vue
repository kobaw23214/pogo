<script setup lang="ts">
/**
 * The first stop of a page (ui-details 45): "Skip to the composer". Hidden
 * until it has focus, then at the top left; Enter puts focus on the target —
 * the first of the selectors that matches, so a target that is not there yet
 * (a page still loading) is found when the link is used, not when it is
 * drawn, and a page without its usual target still has somewhere to go.
 */
const props = defineProps<{
  /** What it says: where it goes. */
  label: string;
  /** Selectors for the element to focus, tried in order. */
  target: string | readonly string[];
}>();

function go(event: MouseEvent) {
  const selectors = typeof props.target === "string" ? [props.target] : props.target;
  const el = selectors.map((selector) => document.querySelector<HTMLElement>(selector)).find((found) => !!found);
  if (!el) return;
  event.preventDefault();
  if (el.tabIndex < 0 && !el.matches("input, textarea, select, button, a[href], [contenteditable=true]")) el.setAttribute("tabindex", "-1");
  el.focus();
}
</script>

<template>
  <a class="pg-skip" href="#" @click="go">{{ label }}</a>
</template>
