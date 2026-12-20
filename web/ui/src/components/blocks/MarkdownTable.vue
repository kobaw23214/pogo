<script setup lang="ts">
import { ref, type ComponentPublicInstance } from "vue";
import { useI18n } from "vue-i18n";
import PgIconButton from "@/components/base/PgIconButton.vue";
import BlockCopy from "./BlockCopy.vue";
import BlockFrame from "./BlockFrame.vue";
import BlockGlyph from "./BlockGlyph.vue";
import { tableClipboard } from "./numericColumns";
import { useBlockFullscreen } from "./useBlockFullscreen";

/**
 * A table written in Markdown, in the content-block frame (ui-details 06):
 * "表格 · 4 行" on the left of the header, copy and fullscreen on the right,
 * and the table itself with rules between rows only — a 13/20 header in the
 * heavier weight, 14/22 cells, numbers flush right.
 *
 * The cells are the Markdown renderer's own output, so everything that works
 * in a sentence works in a cell: inline code, links, a citation marker with
 * its hover card. `html` comes from markdown-it with html:false — source
 * markup arrives escaped — which is the same guarantee the prose around the
 * table is rendered under.
 *
 * A table wider than the column scrolls sideways inside the frame; the frame
 * itself never grows past the text.
 */
const props = defineProps<{
  /** The rendered <table>, from MarkdownView's renderer. */
  html: string;
  header: string[];
  rows: string[][];
}>();

const { t } = useI18n();
// The frame is the element that fills the window.
const shell = ref<HTMLElement | null>(null);
function bindFrame(instance: unknown) {
  shell.value = (instance as ComponentPublicInstance | null)?.$el ?? null;
}
const { fullscreen, toggle } = useBlockFullscreen(shell);
</script>

<template>
  <BlockFrame
    :ref="bindFrame"
    class="markdown-table"
    :label="t('contentBlock.table')"
    :meta="t('contentBlock.rows', { n: rows.length }, rows.length)"
    :fullscreen="fullscreen"
    :role="fullscreen ? 'dialog' : undefined"
    :aria-modal="fullscreen ? 'true' : undefined"
  >
    <template #actions>
      <BlockCopy :content="() => tableClipboard(props.header, props.rows)" :label="t('contentBlock.copyTable')" />
      <PgIconButton :label="t(fullscreen ? 'contentBlock.exitFullscreen' : 'contentBlock.fullscreen')" :size="28" data-block-action="fullscreen" @click="toggle">
        <BlockGlyph :name="fullscreen ? 'shrink' : 'expand'" />
      </PgIconButton>
    </template>
    <div class="table-scroll" v-html="html" />
  </BlockFrame>
</template>

<style scoped lang="scss">
.table-scroll {
  min-width: 0;
  max-width: 100%;
  overflow: auto;
  scrollbar-width: thin;
}

.markdown-table.is-fullscreen .table-scroll,
.markdown-table:fullscreen .table-scroll {
  flex: 1 1 auto;
  min-height: 0;
}

/* The table is v-html, so its rules reach it through :deep. They are stated
   in full here rather than inherited from the answer's prose rules: the same
   table is drawn in a file preview, where those do not apply.

   It fills the frame, and a sentence wraps inside its column. What makes a
   wide table scroll instead of squeezing is the floor under every column:
   Chinese text can break after any character, so without one a column
   would narrow to a character or two; nine columns do not fit nine floors
   into the reading column, so they overflow the frame and the frame
   scrolls. A word, a date or a path is only broken when it cannot fit at
   all.

   Each selector starts at the block's own class so that it outranks the
   answer's general table rules whichever stylesheet happens to load last. */
.markdown-table .table-scroll :deep(table) {
  display: table;
  width: 100%;
  max-width: none;
  margin: 0;
  border: 0;
  border-collapse: collapse;
  border-radius: 0;
  overflow: visible;
  font-size: var(--pg-font-ui);
  line-height: var(--pg-line-ui);
}

.markdown-table .table-scroll :deep(th),
.markdown-table .table-scroll :deep(td) {
  min-width: 112px;
  padding: 8px 14px;
  border: 0;
  background: transparent;
  text-align: left;
  vertical-align: top;
  white-space: normal;
  overflow-wrap: break-word;
}

.markdown-table .table-scroll :deep(th) {
  color: var(--el-text-color-regular);
  font-size: var(--pg-font-aux);
  font-weight: 600;
  line-height: var(--pg-line-aux);
  white-space: nowrap;
}

.markdown-table .table-scroll :deep(tbody tr) {
  border-top: 1px solid var(--el-border-color-extra-light);
}

.markdown-table .table-scroll :deep(.num) {
  text-align: right;
  font-variant-numeric: tabular-nums;
  white-space: nowrap;
}

.markdown-table .table-scroll :deep(td > :first-child) {
  margin-top: 0;
}

.markdown-table .table-scroll :deep(td > :last-child) {
  margin-bottom: 0;
}
</style>
