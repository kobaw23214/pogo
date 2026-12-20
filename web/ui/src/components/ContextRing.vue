<script setup lang="ts">
import { computed } from "vue";
import { ringDash } from "@/agent/contextWords";

/**
 * The ring of the context entry (ui-details 26): 14 across, a track and an arc
 * as far round as the context is full. It is decoration beside a number that
 * says the same, so it is hidden from assistive technology; its colour is the
 * text colour of whatever it sits in.
 */
const props = withDefaults(defineProps<{ percent: number | null; size?: number }>(), { size: 14 });
const R = 5.5;
const C = 2 * Math.PI * R;
const dash = computed(() => ringDash(props.percent, C));
</script>

<template>
  <svg class="context-ring" :width="size" :height="size" viewBox="0 0 14 14" fill="none" aria-hidden="true">
    <circle class="track" cx="7" cy="7" :r="R" stroke-width="1.75" />
    <circle class="arc" cx="7" cy="7" :r="R" stroke-width="1.75" stroke-linecap="round" :stroke-dasharray="dash" transform="rotate(-90 7 7)" />
  </svg>
</template>

<style scoped>
.context-ring { flex: none; }
.track {
  stroke: currentColor;
  opacity: 0.22;
}
.arc {
  stroke: currentColor;
  transition: stroke-dasharray var(--pg-dur-slow) var(--pg-ease);
}
@media (prefers-reduced-motion: reduce) {
  .arc { transition: none; }
}
</style>
