<script setup lang="ts">
import { computed, ref, useId } from "vue";
import { useI18n } from "vue-i18n";
import MarkdownView from "../MarkdownView.vue";

// What a session answered, inside a card of the assistant conversation. The
// answer is the session's own Markdown — a heading, a list, a bold phrase —
// so it is rendered, one step smaller than the reading column (14/22 where an
// answer is 16/28). A card is a summary: it shows the first lines and opens
// to the rest in place. The whole answer, with its tables and diagrams, is in
// the session.
const props = withDefaults(defineProps<{ source: string; lines?: number }>(), { lines: 3 });
const { t } = useI18n();
const open = ref(false);
const bodyId = `art-${useId()}`;
// Whether there is more than the fold shows. Judged from the text, so the
// server render and the first client render agree and nothing has to be
// measured: more source lines than the fold has, or a paragraph long enough
// to wrap past it in the narrowest card.
const long = computed(() => {
  const text = props.source.trim();
  return text.split(/\n+/).filter(line => line.trim()).length > props.lines || text.length > props.lines * 48;
});
</script>

<template>
  <div class="assistant-reply-text" :class="{ folded: long && !open }" :style="{ '--art-lines': String(lines) }">
    <MarkdownView :id="bodyId" class="art-body" :source="source" passive />
    <button v-if="long" type="button" class="art-more pg-tap" :aria-expanded="open" :aria-controls="bodyId" @click="open = !open">
      {{ open ? t("assistantMode.hideBrief") : t("assistantMode.showBrief") }}
    </button>
  </div>
</template>

<style scoped lang="scss">
.assistant-reply-text {
  min-width: 0;
  color: var(--el-text-color-regular);
}
.art-body {
  font-size: var(--pg-font-ui);
  line-height: 1.375rem;
  overflow-wrap: anywhere;

  :deep(p),
  :deep(ul),
  :deep(ol),
  :deep(blockquote) {
    margin: 6px 0;
  }
  :deep(ul),
  :deep(ol) {
    padding-left: 1.4em;
  }
  :deep(li) {
    margin: 2px 0;
  }
  // A heading in a card is a label, not a title: body size, heading weight.
  :deep(h1),
  :deep(h2),
  :deep(h3),
  :deep(h4),
  :deep(h5),
  :deep(h6) {
    margin: 8px 0 2px;
    font-size: var(--pg-font-ui);
    font-weight: 600;
    line-height: 1.375rem;
  }
  // The link to a heading belongs to a page that scrolls to it; a card has none.
  :deep(.heading-anchor) {
    display: none;
  }
  :deep(.markdown-content:first-child > :first-child) {
    margin-top: 0;
  }
  :deep(.markdown-content:last-child > :last-child) {
    margin-bottom: 0;
  }
  :deep(code) {
    font-family: var(--pg-mono);
    font-size: 0.9em;
  }
  :deep(:not(pre) > code) {
    padding: 1px 4px;
    border-radius: 4px;
    background: var(--el-fill-color-light);
  }
  :deep(pre) {
    margin: 6px 0;
    padding: 8px 10px;
    overflow-x: auto;
    border: 1px solid var(--el-border-color-extra-light);
    border-radius: var(--pg-radius-control);
    background: var(--el-fill-color-lighter);
    font: 0.75rem/1.125rem var(--pg-mono);
  }
  :deep(pre code) {
    font-size: inherit;
  }
  :deep(a) {
    color: var(--el-color-primary-dark-2);
    text-underline-offset: 2px;
  }
  :deep(table) {
    font-size: var(--pg-font-aux);
  }
}
// Folded: the first lines, and a soft edge where the rest goes on.
.folded .art-body {
  max-height: calc(var(--art-lines) * 22px);
  overflow: hidden;
  -webkit-mask-image: linear-gradient(to bottom, #000 calc(100% - 22px), transparent);
  mask-image: linear-gradient(to bottom, #000 calc(100% - 22px), transparent);
}
.art-more {
  margin: -1px -4px -3px;
  min-height: 24px;
  padding: 0 4px;
  border: 0;
  background: none;
  color: var(--pg-accent-text);
  font: inherit;
  font-size: var(--pg-font-aux);
  cursor: pointer;

  &:hover {
    text-decoration: underline;
  }
  &:focus-visible {
    outline: 2px solid var(--el-color-primary);
    outline-offset: 2px;
    border-radius: 2px;
  }
}
</style>
