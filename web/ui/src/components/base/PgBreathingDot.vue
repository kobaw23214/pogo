<script setup lang="ts">
/**
 * "In progress", the one way the app draws it (ui-details 32): a dot that
 * breathes once every 1.6 seconds, between 40% and full opacity and 82% and
 * full size. It replaces the sonar ring, the pulsing dot, the three bouncing
 * dots, the spinner outside buttons and the text sheen — five drawings of the
 * same fact, which is why none of them read as a signal.
 *
 * It is the only thing in the interface allowed to loop, and the accent is
 * its colour by default because live state is what the accent is for. With
 * reduced motion it is a still, solid dot.
 *
 * Decorative unless given a label: beside the words "Running" it would only
 * be read out as noise. A dot that stands alone — a sidebar row's status —
 * passes `label` and is announced as an image with that name.
 */
withDefaults(
  defineProps<{
    /** Diameter in px. 8 beside text, 6 in a dense list. */
    size?: number;
    /** A soft ring around it, for the one place that leads a status line. */
    halo?: boolean;
    /** accent for live work, muted for something waiting on someone else. */
    tone?: "accent" | "muted" | "warning";
    /** The accessible name when the dot stands alone. */
    label?: string;
  }>(),
  { size: 8, halo: false, tone: "accent", label: undefined },
);
</script>

<template>
  <span
    class="pg-dot"
    :class="[`is-${tone}`, { 'has-halo': halo }]"
    :style="{ width: `${size}px`, height: `${size}px` }"
    :role="label ? 'img' : undefined"
    :aria-label="label || undefined"
    :aria-hidden="label ? undefined : 'true'"
  />
</template>

<style scoped>
.pg-dot {
  flex: none;
  display: inline-block;
  border-radius: 50%;
  background: var(--pg-dot-color);
  animation: var(--pg-breathe);
}

.pg-dot.is-accent {
  --pg-dot-color: var(--el-color-primary);
}

.pg-dot.is-muted {
  --pg-dot-color: var(--el-text-color-placeholder);
}

.pg-dot.is-warning {
  --pg-dot-color: var(--el-color-warning);
}

.pg-dot.has-halo {
  box-shadow: 0 0 0 4px color-mix(in srgb, var(--pg-dot-color) 16%, transparent);
}
</style>
