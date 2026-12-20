<script setup lang="ts">
/**
 * The spinner. It belongs inside a button that is saving or uploading — a
 * wait that ends in a moment (ui-details 31). Work that goes on, an Agent
 * running, is the breathing dot instead, so this is not exported for general
 * use: PgButton draws it when it is `loading`.
 *
 * Decorative: the button's own label ("Saving…") says what is happening.
 */
withDefaults(defineProps<{ size?: number }>(), { size: 14 });
</script>

<template>
  <svg class="pg-spinner" :width="size" :height="size" viewBox="0 0 24 24" aria-hidden="true">
    <circle class="pg-spinner__track" cx="12" cy="12" r="9" />
    <path class="pg-spinner__arc" d="M12 3a9 9 0 0 1 9 9" />
  </svg>
</template>

<style scoped>
.pg-spinner {
  flex: none;
  fill: none;
  stroke: currentColor;
  stroke-width: 2.5;
  stroke-linecap: round;
  animation: var(--pg-spin);
}

.pg-spinner__track {
  opacity: 0.25;
}
</style>
