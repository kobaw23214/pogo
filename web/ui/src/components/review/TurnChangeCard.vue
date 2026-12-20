<script setup lang="ts">
import { computed, ref, useId } from "vue";
import { useI18n } from "vue-i18n";
import PgButton from "../base/PgButton.vue";
import { vTip } from "../base/tip";
import { ChevronDown, Diff } from "@/components/icons/lineIcons";
import ReviewFileLabel from "./ReviewFileLabel.vue";

interface PreviewFile {
  path: string;
  added: number;
  removed: number;
  statusLabel?: string;
  note?: string;
}
const props = defineProps<{
  heading: string; files: PreviewFile[]; open: boolean; loading?: boolean;
  stateLabel?: string; controls?: string; totalsHint?: string; totals?: { added: number; removed: number } | null;
}>();
const emit = defineEmits<{ review: []; select: [path: string] }>();
const { t, locale } = useI18n();
const number = computed(() => new Intl.NumberFormat(locale.value));
const previewLimit = 3;
const allFiles = ref(false);
const preview = computed(() => allFiles.value ? props.files : props.files.slice(0, previewLimit));
const remaining = computed(() => Math.max(0, props.files.length - previewLimit));
const listId = useId();
</script>

<template>
  <section class="change-card" :aria-label="heading">
    <header class="summary">
      <span class="tile" aria-hidden="true">
        <Diff />
      </span>
      <div class="summary-copy">
        <strong>{{ heading }}</strong>
        <div v-if="totals || stateLabel" class="summary-meta">
          <span v-if="totals" v-tip="totalsHint" class="totals"><span class="plus">+{{ number.format(totals.added) }}</span><span class="minus">−{{ number.format(totals.removed) }}</span></span>
          <span v-if="stateLabel" role="status">{{ stateLabel }}</span>
        </div>
      </div>
      <div class="actions">
        <slot name="actions" />
        <PgButton size="sm" data-testid="turn-review-toggle" :aria-expanded="open" :aria-controls="controls" @click="emit('review')">
          {{ t(open ? "turnResults.closeReview" : "turnResults.reviewChanges") }}
        </PgButton>
      </div>
    </header>

    <slot v-if="open" />
    <template v-else-if="files.length">
      <ul :id="listId" class="preview" :class="{ expanded: allFiles }">
        <li v-for="file in preview" :key="file.path">
          <button type="button" class="preview-row" :data-path="file.path" @click="emit('select', file.path)">
            <ReviewFileLabel :path="file.path" hide-icon />
            <span v-if="file.note" class="file-note">{{ file.note }}</span>
            <span v-if="file.added >= 0 && file.removed >= 0" class="line-counts">
              <span class="plus">+{{ number.format(file.added) }}</span>
              <span class="minus">−{{ number.format(file.removed) }}</span>
            </span>
            <span v-else class="file-status">{{ file.statusLabel }}</span>
          </button>
        </li>
      </ul>
      <button v-if="remaining" type="button" class="more-files" :aria-expanded="allFiles" :aria-controls="listId" @click="allFiles = !allFiles">
        {{ allFiles ? t("turnResults.fewerFiles") : t("turnResults.moreFiles", { n: remaining }, remaining) }}
        <ChevronDown />
      </button>
    </template>
    <div v-else-if="loading" class="preview-loading" role="status" :aria-label="t('common.loading')"><i /><i /></div>
  </section>
</template>

<style scoped>
.change-card {
  container-type: inline-size;
  box-sizing: border-box;
  width: 100%;
  max-width: 46rem;
  min-width: 0;
  overflow: hidden;
  border: 1px solid var(--el-border-color-light);
  border-radius: var(--pg-radius-card);
  background: var(--el-bg-color);
  color: var(--el-text-color-primary);
  font-size: var(--pg-font-ui);
}
.summary, .actions, .summary-meta, .line-counts, .totals, .preview-row, .more-files { display: flex; align-items: center; }
.summary { gap: 10px; padding: 11px 12px; background: var(--el-fill-color-extra-light); }
.tile { display: grid; place-items: center; flex: none; width: 36px; height: 36px; border-radius: var(--pg-radius-control); color: var(--el-text-color-regular); background: var(--el-fill-color); }
.tile svg { width: 21px; height: 21px; }
.summary-copy { flex: 1; min-width: 0; overflow-wrap: anywhere; }
.summary-copy strong { font-size: var(--pg-font-ui); font-weight: 600; line-height: var(--pg-line-ui); }
.summary-meta, .file-status { color: var(--el-text-color-secondary); font-size: var(--pg-font-note); }
.summary-meta { flex-wrap: wrap; gap: 2px 8px; line-height: var(--pg-line-note); }
.actions { flex-wrap: wrap; gap: 4px; justify-content: flex-end; }
.preview { margin: 0; padding: 3px 0; list-style: none; border-block-start: 1px solid var(--el-border-color-lighter); }
.preview.expanded { overflow-y: auto; max-height: min(22rem, 50vh); overscroll-behavior: contain; }
.preview-row, .more-files { width: 100%; border: 0; background: transparent; color: inherit; font: inherit; text-align: start; cursor: pointer; }
.preview-row { min-height: 33px; gap: 10px; justify-content: space-between; padding: 5px 12px; }
.preview-row :deep(.review-file-label) { flex: 1; }
.preview-row :deep(.name) { font-weight: 500; }
.line-counts, .totals { flex: none; gap: 5px; white-space: nowrap; font-variant-numeric: tabular-nums; }
.line-counts, .file-status { font-size: var(--pg-font-aux); }
.file-note { color: var(--el-text-color-secondary); font-size: var(--pg-font-note); }
.plus { color: var(--pg-success-text); }
.minus { color: var(--pg-danger-text); }
.more-files { min-height: 34px; padding: 5px 12px; gap: 6px; border-block-start: 1px solid var(--el-border-color-lighter); background: var(--el-fill-color-extra-light); font-size: var(--pg-font-aux); }
.more-files svg { width: 14px; height: 14px; color: var(--el-text-color-secondary); }
.more-files[aria-expanded=true] svg { transform: rotate(180deg); }
.preview-row:hover, .more-files:hover { background: var(--el-fill-color-light); }
.preview-row:focus-visible, .more-files:focus-visible { outline: 2px solid var(--el-color-primary); outline-offset: -2px; }
.preview-loading { padding: 12px; border-block-start: 1px solid var(--el-border-color-lighter); }
.preview-loading i { display: block; width: 46%; height: 7px; border-radius: var(--pg-radius-tag); background: var(--el-fill-color); animation: var(--pg-skeleton); }
.preview-loading i + i { margin-top: 10px; width: 30%; }
@container (max-width: 22rem) {
  .summary { flex-wrap: wrap; }
  .summary-copy { flex-basis: calc(100% - 48px); }
  .actions { margin-inline-start: auto; }
}
@media (pointer: coarse) { .preview-row, .more-files, .actions :deep(button) { min-height: 44px; } }
@media (prefers-reduced-motion: reduce) { .preview-loading i { animation: none; } }
</style>
