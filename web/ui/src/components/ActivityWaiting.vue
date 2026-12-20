<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from "vue";
import { useI18n } from "vue-i18n";

const props = defineProps<{ active: boolean; reserve?: boolean }>();
// From this many seconds on the wait is named and counted. A first token
// commonly takes around five seconds, so ten left the usual wait unexplained.
const NAMED_AFTER_SECONDS = 3;
const { t } = useI18n();
const elapsed = ref(0);
let timer: ReturnType<typeof setInterval> | undefined;
watch(() => props.active, active => {
  if (timer) clearInterval(timer);
  timer = undefined;
  elapsed.value = 0;
  if (active && typeof window !== "undefined") {
    const started = Date.now();
    timer = setInterval(() => { elapsed.value = Math.max(0, Math.floor((Date.now() - started) / 1000)); }, 250);
  }
}, { immediate: true });
onBeforeUnmount(() => { if (timer) clearInterval(timer); });
const announced = computed(() => props.active && elapsed.value >= NAMED_AFTER_SECONDS ? t("workLog.live.waiting") : "");
</script>

<!-- The wait is shown once, on the run's status line above (LiveWorkHeader,
     board 14); this keeps the room the next row will take, so the page does
     not jump when it arrives, and holds the words for a screen reader that
     reads its way here. -->
<template>
  <div v-if="active || reserve" class="activity-waiting">
    <!-- Read where it stands, not announced: every wait for the model would
         say it again, and a run is said once by the page (ui-details 46). -->
    <span class="waiting-announcement">{{ announced }}</span>
  </div>
</template>

<style scoped>
.activity-waiting { min-height: 28px; display: flex; align-items: center; gap: 8px; font-size: 0.75rem; color: var(--pg-activity-text, var(--el-text-color-regular)); font-variant-numeric: tabular-nums; }
.waiting-announcement { position: absolute; width: 1px; height: 1px; padding: 0; overflow: hidden; clip-path: inset(50%); white-space: nowrap; }
</style>
