<script setup lang="ts">
import { useI18n } from "vue-i18n";

/**
 * Where the lines the viewer has not seen begin (ui-details 29): a thin rule
 * with "New messages" centred on it, in the room's small print. The page
 * places it once, above the first line newer than what the viewer had read
 * when the room opened, and keeps it there while the room stays open.
 */
const { t } = useI18n();
</script>

<template>
  <div class="room-new-divider" role="separator" :aria-label="t('rooms.newBelow')" data-testid="room-new-divider">
    <span class="rnd-text">{{ t("rooms.newBelow") }}</span>
  </div>
</template>

<style scoped>
.room-new-divider { display: flex; align-items: center; gap: 12px; margin: 16px 0; color: var(--pg-accent-text); font-size: var(--pg-font-note); line-height: 1.125rem; }
.room-new-divider::before,
.room-new-divider::after { content: ""; flex: 1; height: 1px; background: color-mix(in srgb, var(--el-color-primary) 35%, transparent); }
.rnd-text { flex: none; font-weight: 500; }
</style>
