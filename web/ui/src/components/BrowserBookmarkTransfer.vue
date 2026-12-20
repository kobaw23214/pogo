<script setup lang="ts">
import { vTip } from "@/components/base/tip";
import { Download, Upload } from "@/components/icons/lineIcons";
import { useI18n } from "vue-i18n";
defineProps<{ canExport: boolean; compact?: boolean }>();
const emit = defineEmits<{ import: []; export: [] }>();
const { t } = useI18n();
</script>

<template>
  <div class="bookmark-transfer" :class="{ compact }" role="group" :aria-label="t('nativeBrowser.bookmarkTransfer')">
    <button type="button" v-tip="t('nativeBrowser.bookmarkImport')" :aria-label="t('nativeBrowser.bookmarkImport')" @click="emit('import')">
      <Upload width="16" height="16" /><span v-if="!compact">{{ t('nativeBrowser.bookmarkImport') }}</span>
    </button>
    <button type="button" :disabled="!canExport" v-tip="t('nativeBrowser.bookmarkExport')" :aria-label="t('nativeBrowser.bookmarkExport')" @click="emit('export')">
      <Download width="16" height="16" /><span v-if="!compact">{{ t('nativeBrowser.bookmarkExport') }}</span>
    </button>
  </div>
</template>

<style scoped>
.bookmark-transfer { display:inline-flex; justify-content:center; align-items:center; gap:8px; flex-shrink:0; }
button { display:inline-flex; align-items:center; justify-content:center; gap:5px; padding:6px 10px; border:0; border-radius:var(--pg-radius-tag); background:transparent; color:var(--el-text-color-secondary); font:inherit; font-size:0.75rem; cursor:pointer; }
button:hover:not(:disabled) { color:var(--pg-accent-text); background:var(--el-fill-color-light); }
button:disabled { opacity:.45; cursor:default; }
button:focus-visible { outline:2px solid var(--el-color-primary); outline-offset:2px; }
.compact { gap:2px; }.compact button { width:28px; height:28px; padding:5px; }
</style>
