<script setup lang="ts">
import { PgBreathingDot } from "@/components/base";
import type { DotTone } from "./model";

/**
 * Whether a service runs (ui-details 56): filled green, amber or red, hollow
 * when it is at rest, and breathing with a ring while it starts. Decorative:
 * the word beside it says the same.
 */
defineProps<{ tone: DotTone }>();
</script>

<template>
  <span class="status-dot" :class="`is-${tone}`" aria-hidden="true"><PgBreathingDot v-if="tone === 'starting'" :size="8" halo /></span>
</template>

<style scoped>
.status-dot { flex: none; display: inline-flex; align-items: center; justify-content: center; width: 8px; height: 8px; border-radius: 50%; box-sizing: border-box; }
.is-running { background: var(--el-color-success); }
.is-attention { background: var(--el-color-warning); }
.is-failed { background: var(--el-color-danger); }
.is-stopped { border: 1.5px solid var(--pg-control-edge); }
@media (forced-colors: active) {
  .is-running, .is-attention, .is-failed, .is-starting :deep(.pg-dot) { forced-color-adjust: none; }
}
</style>
