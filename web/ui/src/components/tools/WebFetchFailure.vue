<script setup lang="ts">
import { ref, useId } from "vue";
import { useI18n } from "vue-i18n";
import BlockGlyph from "../blocks/BlockGlyph.vue";

/**
 * A page that could not be read, for a reason that comes up all the time
 * (walkthrough 43): the reason in the reader's words, and the tool's own text
 * — English, naming the tool — behind "技术详情". The model got that text as
 * it is; only the drawing differs.
 */
defineProps<{ reason: string; text: string }>();
const { t } = useI18n();
const open = ref(false);
const id = `web-fetch-failure-${useId()}`;
</script>

<template>
  <div class="web-fetch-failure" data-testid="web-fetch-failure">
    <p class="reason">{{ reason }}</p>
    <button type="button" class="details-toggle" :aria-expanded="open" :aria-controls="id" @click="open = !open">
      {{ t("runNotice.details") }}<BlockGlyph :name="open ? 'chevron-up' : 'chevron-down'" />
    </button>
    <pre v-if="open" :id="id" class="raw" tabindex="0">{{ text }}</pre>
  </div>
</template>

<style scoped>
.reason { margin: 0; padding: 10px 12px; border-radius: var(--pg-radius-control); background: var(--el-fill-color-lighter); color: var(--el-text-color-regular); font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); overflow-wrap: anywhere; }
.details-toggle { display: inline-flex; align-items: center; gap: 4px; min-height: 28px; margin-top: 4px; padding: 0 2px; border: 0; border-radius: var(--pg-radius-tag); background: transparent; color: var(--el-text-color-secondary); font: inherit; font-size: var(--pg-font-note); cursor: pointer; }
.details-toggle:hover { color: var(--el-text-color-primary); }
.details-toggle:focus-visible, .raw:focus-visible { outline: 2px solid var(--el-color-primary); outline-offset: 2px; }
.details-toggle .block-glyph { font-size: 0.75rem; }
.raw { margin: 4px 0 0; padding: 8px 10px; max-height: 200px; overflow: auto; border-radius: var(--pg-radius-control); background: var(--el-fill-color-lighter); color: var(--el-text-color-regular); font: var(--pg-font-note) / var(--pg-line-note) var(--pg-mono); white-space: pre-wrap; overflow-wrap: anywhere; }
@media (max-width: 599px) { .details-toggle { min-height: 44px; } }
</style>
