<script setup lang="ts">
import PgBreathingDot from "@/components/base/PgBreathingDot.vue";

/**
 * The sidebar's "this conversation is working" marker: the breathing dot, the
 * one way the app draws "in progress" (ui-details 32). It used to be a sonar
 * ring of its own; the row keeps the 12px slot that ring filled, so nothing
 * beside it moves.
 *
 * It is the accent on purpose: an idle row never carries one, so colour is
 * never the only thing setting a working row apart — the motion says it too.
 */
</script>

<template>
  <span class="sess-pulse" aria-hidden="true"><PgBreathingDot /></span>
</template>

<style scoped>
.sess-pulse {
  flex: 0 0 auto;
  display: inline-grid;
  place-items: center;
  width: 12px;
  height: 12px;
}
</style>
