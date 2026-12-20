<script setup lang="ts">
import { vTip } from "@/components/base/tip";
import { computed, ref, useId, watch, type ComponentPublicInstance } from "vue";
import { useI18n } from "vue-i18n";
import PgIconButton from "@/components/base/PgIconButton.vue";
import { toast } from "@/components/base/toast";
import BlockCopy from "./blocks/BlockCopy.vue";
import BlockFrame from "./blocks/BlockFrame.vue";
import BlockGlyph from "./blocks/BlockGlyph.vue";
import BlockRepair from "./blocks/BlockRepair.vue";
import { useBlockRepair, type BlockCheck } from "./blocks/blockRepair";
import { numericColumns, tableClipboard } from "./blocks/numericColumns";
import { tolerantJSON } from "./blocks/tolerantJSON";
import { useBlockFullscreen } from "./blocks/useBlockFullscreen";
import CodeBlock from "./CodeBlock.vue";
import { parseDataTable, serializeCSV, type DataTableData, type DataTableFormat } from "./dataTable";

/**
 * A table of data — a ```csv or ```json-table block — in the content-block
 * frame (ui-details 06): "表格 · 120 行" on the left of the header, the
 * actions on the right as 28px icons, and the table set like every other one:
 * a 13/20 header, 14/22 cells, rules between rows, numbers flush right.
 *
 * Unlike a table written in Markdown this one can be long, so it sorts, and
 * once it has more rows than a page it also searches and pages. A short one
 * shows neither: ten rows do not need a search box.
 *
 * A JSON table that is not JSON is mended here when the slip is a common one
 * (tolerantJSON), and otherwise written again by a model once its answer is
 * complete (blocks/blockRepair.ts), like a chart. A CSV table is read
 * leniently already, and what it can still fail on — no rows, too many — no
 * one can mend.
 */
const props = defineProps<{
  source: string;
  format: DataTableFormat;
  /** The answer is complete: a broken table may be sent to be written again. */
  settled?: boolean;
  /** The conversation the table belongs to; absent where nothing is sent. */
  conversation?: string | null;
  /** The answer stopped inside the block: its fence was never closed. */
  cut?: boolean;
}>();
const { t, locale } = useI18n();

/** Below this many rows the search box and the pager stay away. */
const PAGE = 10;

const query = ref("");
const page = ref(1);
const pageSize = ref(PAGE);
const sort = ref<{ id: string; direction: "asc" | "desc" } | null>(null);
const showSource = ref(false);
const shell = ref<HTMLElement | null>(null);
function bindFrame(instance: unknown) {
  shell.value = (instance as ComponentPublicInstance | null)?.$el ?? null;
}
const { fullscreen, toggle: toggleFullscreen } = useBlockFullscreen(shell);
const descriptionId = `data-table-${useId()}-description`;

function checkTable(text: string): BlockCheck<DataTableData> {
  const parsed = parseDataTable(text, props.format);
  if (parsed.ok) return { ok: true, value: parsed.table };
  const detail = parsed.reason === "invalid" ? "not a JSON array of row objects, nor an object with a columns list and a rows list" : undefined;
  return { ok: false, error: t(`dataTable.${parsed.reason}`), detail, final: parsed.reason !== "invalid" };
}
const repair = useBlockRepair({
  kind: "table",
  source: () => props.source,
  settled: () => props.settled ?? true,
  conversation: () => props.conversation,
  check: checkTable,
  fixes: (text) => {
    // Read as rows: a cell that is code is the table's data, never dropped.
    const json = props.format === "json" ? tolerantJSON(text, "rows") : null;
    return json === null ? [] : [json];
  },
  repairable: () => props.format === "json",
  cut: () => !!props.cut,
});
const table = computed(() => (repair.phase === "drawn" ? repair.result : null));
const collator = computed(() => new Intl.Collator(locale.value, { numeric: true, sensitivity: "base" }));
const numeric = computed(() => table.value ? numericColumns(table.value.rows, table.value.columns.length) : []);
const paged = computed(() => (table.value?.rows.length ?? 0) > PAGE);

const filteredRows = computed(() => {
  const rows = table.value?.rows ?? [];
  const needle = query.value.trim().toLocaleLowerCase();
  if (!needle) return rows;
  return rows.filter(row => row.some(value => value.toLocaleLowerCase().includes(needle)));
});
const sortedRows = computed(() => {
  const rows = filteredRows.value;
  const current = sort.value;
  const currentTable = table.value;
  if (!current || !currentTable) return rows;
  const columnIndex = currentTable.columns.findIndex(column => column.id === current.id);
  if (columnIndex < 0) return rows;
  const direction = current.direction === "asc" ? 1 : -1;
  return rows
    .map((row, index) => ({ row, index }))
    .sort((a, b) => collator.value.compare(a.row[columnIndex], b.row[columnIndex]) * direction || a.index - b.index)
    .map(item => item.row);
});
const totalPages = computed(() => Math.max(1, Math.ceil(sortedRows.value.length / pageSize.value)));
const visibleRows = computed(() => sortedRows.value.slice((page.value - 1) * pageSize.value, page.value * pageSize.value));
const rangeStart = computed(() => sortedRows.value.length ? (page.value - 1) * pageSize.value + 1 : 0);
const rangeEnd = computed(() => Math.min(page.value * pageSize.value, sortedRows.value.length));

watch(query, () => { page.value = 1; });
watch(pageSize, () => { page.value = 1; });
watch(totalPages, value => { if (page.value > value) page.value = value; });
watch(() => props.source, () => {
  query.value = "";
  sort.value = null;
  page.value = 1;
  showSource.value = false;
});

function toggleSort(id: string) {
  if (sort.value?.id !== id) sort.value = { id, direction: "asc" };
  else if (sort.value.direction === "asc") sort.value = { id, direction: "desc" };
  else sort.value = null;
  page.value = 1;
}
function ariaSort(id: string): "none" | "ascending" | "descending" {
  if (sort.value?.id !== id) return "none";
  return sort.value.direction === "asc" ? "ascending" : "descending";
}
function sortLabel(column: { id: string; label: string }): string {
  const state = sort.value?.id === column.id ? sort.value.direction : "none";
  return t(`dataTable.sort.${state}`, { column: column.label });
}
/** What copy puts on the clipboard: the rows as they are sorted and filtered now. */
function clipboard() {
  const current = table.value;
  if (!current) return { text: props.source };
  return tableClipboard(current.columns.map(column => column.label), sortedRows.value);
}
function downloadCSV() {
  const current = table.value;
  if (!current) return;
  try {
    const blob = new Blob(["﻿", serializeCSV(current, sortedRows.value)], { type: "text/csv;charset=utf-8" });
    const url = URL.createObjectURL(blob);
    const link = document.createElement("a");
    link.href = url;
    link.download = `table-${new Date().toISOString().replace(/[:.]/g, "-")}.csv`;
    link.click();
    setTimeout(() => URL.revokeObjectURL(url), 1000);
  } catch {
    toast(t("dataTable.downloadFailed"), { tone: "error" });
  }
}
</script>

<template>
  <BlockFrame
    v-if="table"
    :ref="bindFrame"
    class="data-table"
    :label="t('contentBlock.table')"
    :meta="t('contentBlock.rows', { n: table.rows.length }, table.rows.length)"
    :fullscreen="fullscreen"
    :role="fullscreen ? 'dialog' : undefined"
    :aria-modal="fullscreen ? 'true' : undefined"
    :aria-label="fullscreen ? t('dataTable.fullscreenTitle') : undefined"
  >
    <!-- The header's own source view shows what was written. -->
    <template v-if="repair.how !== 'source'" #status>
      <BlockRepair :state="repair.how === 'model' ? 'redrawn' : 'fixed'" :toggle="false" />
    </template>
    <template #actions>
      <PgIconButton :label="t(showSource ? 'dataTable.showTable' : 'dataTable.showSource')" :size="28" :active="showSource" :aria-pressed="showSource" data-block-action="source" @click="showSource = !showSource">
        <BlockGlyph :name="showSource ? 'table' : 'code'" />
      </PgIconButton>
      <BlockCopy :content="clipboard" :label="t('contentBlock.copyTable')" />
      <PgIconButton :label="t('dataTable.download')" :size="28" data-block-action="download" @click="downloadCSV">
        <BlockGlyph name="download" />
      </PgIconButton>
      <PgIconButton :label="t(fullscreen ? 'contentBlock.exitFullscreen' : 'contentBlock.fullscreen')" :size="28" data-block-action="fullscreen" @click="toggleFullscreen">
        <BlockGlyph :name="fullscreen ? 'shrink' : 'expand'" />
      </PgIconButton>
    </template>

    <!-- The source view is the block's own content, so the code block inside
         it drops its frame and header rather than drawing a box in a box. -->
    <CodeBlock v-if="showSource" class="table-source" :code="source" :lang="format === 'csv' ? 'csv' : 'json'" :collapsed-height="360" />
    <template v-else>
      <div v-if="paged" class="table-tools">
        <label class="table-search">
          <BlockGlyph name="search" />
          <input v-model="query" type="search" :placeholder="t('dataTable.search')" :aria-label="t('dataTable.search')" />
        </label>
        <label class="page-size">{{ t('dataTable.pageSize') }}
          <select v-model.number="pageSize">
            <option :value="10">10</option><option :value="25">25</option><option :value="50">50</option><option :value="100">100</option>
          </select>
        </label>
      </div>

      <p :id="descriptionId" class="sr-only">{{ t('dataTable.keyboardHelp') }}</p>
      <div class="table-scroll" tabindex="0" role="region" :aria-label="t('dataTable.title')" :aria-describedby="descriptionId">
        <table>
          <caption class="sr-only">{{ t('dataTable.caption', { rows: table.rows.length, columns: table.columns.length }) }}</caption>
          <thead>
            <tr>
              <th v-for="(column, columnIndex) in table.columns" :key="column.id" scope="col" :class="{ num: numeric[columnIndex] }" :aria-sort="ariaSort(column.id)">
                <button type="button" class="sort-button" :aria-label="sortLabel(column)" @click="toggleSort(column.id)">
                  <span>{{ column.label }}</span>
                  <BlockGlyph v-if="sort?.id === column.id" class="sort-indicator" :name="sort.direction === 'asc' ? 'chevron-up' : 'chevron-down'" />
                </button>
              </th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="(row, rowIndex) in visibleRows" :key="rangeStart + rowIndex">
              <td v-for="(value, columnIndex) in row" :key="table.columns[columnIndex].id" v-tip="value.length > 80 ? value : undefined" :class="{ num: numeric[columnIndex] }"><span>{{ value || '—' }}</span></td>
            </tr>
            <tr v-if="!visibleRows.length">
              <td class="empty-result" :colspan="table.columns.length">{{ t('dataTable.noResults') }}</td>
            </tr>
          </tbody>
        </table>
      </div>
      <footer v-if="paged" class="table-footer">
        <span aria-live="polite" aria-atomic="true">{{ t('dataTable.range', { start: rangeStart, end: rangeEnd, total: sortedRows.length }) }}</span>
        <div class="pagination">
          <PgIconButton :label="t('dataTable.previous')" :size="28" :disabled="page <= 1" @click="page--"><BlockGlyph class="flip" name="chevron-right" /></PgIconButton>
          <span>{{ t('dataTable.page', { page, pages: totalPages }) }}</span>
          <PgIconButton :label="t('dataTable.next')" :size="28" :disabled="page >= totalPages" @click="page++"><BlockGlyph name="chevron-right" /></PgIconButton>
        </div>
      </footer>
    </template>
  </BlockFrame>

  <!-- Not a table after all: it holds its place while a model writes it
       again, and otherwise says why and shows what was written. -->
  <BlockRepair
    v-else
    v-model:open="repair.sourceOpen"
    class="data-table-fallback"
    :state="repair.phase === 'waiting' ? 'waiting' : 'failed'"
    :label="t('contentBlock.table')"
    :source="source"
    :lang="format === 'csv' ? 'csv' : 'json'"
    :hint="t(repair.waitsForAnswer ? 'blockRepair.afterAnswer.table' : 'blockRepair.hint.table')"
    :reason="repair.error"
    :retryable="repair.canRetry"
    :unavailable="repair.unavailable"
    :cut="cut"
    @retry="repair.retry()"
  />
</template>

<style scoped lang="scss">
.sr-only {
  position: absolute;
  width: 1px;
  height: 1px;
  padding: 0;
  margin: -1px;
  overflow: hidden;
  clip: rect(0, 0, 0, 0);
  white-space: nowrap;
  border: 0;
}

.table-source {
  border: 0;
  border-radius: 0;

  :deep(.bar) {
    display: none;
  }
}

.table-tools,
.table-footer,
.pagination {
  display: flex;
  align-items: center;
}

.table-tools {
  flex: none;
  justify-content: space-between;
  flex-wrap: wrap;
  gap: 8px 12px;
  padding: 8px 14px;
  border-bottom: 1px solid var(--el-border-color-extra-light);
}

.table-search {
  display: flex;
  align-items: center;
  flex: 1 1 220px;
  max-width: 360px;
  height: 32px;
  gap: 8px;
  padding: 0 10px;
  border: 1px solid var(--el-border-color);
  border-radius: var(--pg-radius-control);
  color: var(--el-text-color-secondary);
  font-size: 1rem;

  &:focus-within {
    border-color: var(--el-color-primary);
    box-shadow: var(--pg-ring);
  }

  input {
    width: 100%;
    min-width: 0;
    border: 0;
    outline: 0;
    background: transparent;
    color: var(--el-text-color-primary);
    font: inherit;
    font-size: var(--pg-font-aux);
    line-height: var(--pg-line-aux);
  }
}

.page-size {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);

  select {
    height: 28px;
    padding: 0 6px;
    border: 1px solid var(--el-border-color);
    border-radius: var(--pg-radius-control);
    background: var(--el-bg-color);
    color: var(--el-text-color-primary);
    font: inherit;
  }
}

.table-scroll {
  min-width: 0;
  max-width: 100%;
  max-height: 520px;
  overflow: auto;
  scrollbar-width: thin;

  /* The frame clips, so the ring is drawn inside it. */
  &:focus-visible {
    outline-offset: -2px;
  }
}

.data-table.is-fullscreen .table-scroll,
.data-table:fullscreen .table-scroll {
  flex: 1 1 auto;
  max-height: none;
}

table {
  width: 100%;
  border-collapse: separate;
  border-spacing: 0;
  font-size: var(--pg-font-ui);
  line-height: var(--pg-line-ui);
}

thead {
  position: sticky;
  top: 0;
  z-index: 1;
}

th,
td {
  min-width: 96px;
  text-align: left;
  vertical-align: top;
}

/* Sticky cells need a surface of their own, or the rows show through. */
thead th {
  padding: 0;
  background: var(--pg-block-bg);
  color: var(--el-text-color-regular);
  font-size: var(--pg-font-aux);
  font-weight: 600;
  line-height: var(--pg-line-aux);
  white-space: nowrap;
}

.sort-button {
  display: flex;
  align-items: center;
  gap: 6px;
  width: 100%;
  padding: 8px 14px;
  border: 0;
  background: transparent;
  color: inherit;
  font: inherit;
  text-align: inherit;
  cursor: pointer;
  transition: color var(--pg-transition);

  &:hover {
    color: var(--el-text-color-primary);
  }

  &:focus-visible {
    outline-offset: -2px;
  }
}

.sort-indicator {
  color: var(--el-text-color-secondary);
  font-size: 0.875rem;
}

td {
  max-width: 320px;
  padding: 8px 14px;
  border-top: 1px solid var(--el-border-color-extra-light);

  > span {
    display: -webkit-box;
    overflow: hidden;
    -webkit-box-orient: vertical;
    -webkit-line-clamp: 3;
    overflow-wrap: anywhere;
    white-space: pre-wrap;
  }
}

tbody tr:hover > td {
  background: var(--el-fill-color-extra-light);
}

.num {
  text-align: right;
  font-variant-numeric: tabular-nums;

  .sort-button {
    justify-content: flex-end;
  }

  > span {
    white-space: nowrap;
  }
}

.empty-result {
  padding: 32px 16px;
  color: var(--el-text-color-secondary);
  text-align: center;
}

.table-footer {
  flex: none;
  justify-content: space-between;
  flex-wrap: wrap;
  gap: 8px;
  min-height: 40px;
  padding: 4px 8px 4px 14px;
  border-top: 1px solid var(--el-border-color-extra-light);
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
  font-variant-numeric: tabular-nums;
}

.pagination {
  gap: 4px;
}

.flip {
  transform: rotate(180deg);
}

.data-table-fallback {
  min-width: 0;
}

@media (max-width: 600px) {
  .table-search {
    max-width: none;
  }

  td {
    max-width: 220px;
  }
}
</style>
