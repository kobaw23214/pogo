<script setup lang="ts">
import { useI18n } from "vue-i18n";
import { hostPath, webHref, type WebSearchDetails } from "@/agent/webTools";

/**
 * A web search, opened: where the results came from, in the order the search
 * gave them — the title, and the site under it. Titles are the web's words:
 * shown as text, linked only when the address is http or https. The excerpts
 * are in the result the model read; the reader opens the page itself.
 */
defineProps<{ details: WebSearchDetails }>();
const { t } = useI18n();
</script>

<template>
  <ol v-if="details.results.length" class="web-results" :aria-label="t('toolCall.webResults')">
    <li v-for="(hit, index) in details.results" :key="`${index}:${hit.url}`" class="web-result">
      <span class="web-index" aria-hidden="true">{{ index + 1 }}</span>
      <span class="web-text">
        <a v-if="webHref(hit.url)" class="web-title" :href="webHref(hit.url)" target="_blank" rel="noopener noreferrer">{{ hit.title || hostPath(hit.url) }}</a>
        <span v-else class="web-title">{{ hit.title || hit.url }}</span>
        <span class="web-host">{{ hostPath(hit.url) }}</span>
      </span>
    </li>
  </ol>
  <p v-else class="web-empty">{{ t("toolCall.webNoResults") }}</p>
</template>

<style scoped lang="scss">
.web-results { display: grid; gap: 2px; margin: 0; padding: 0; list-style: none; }
.web-result { display: flex; align-items: flex-start; gap: 10px; min-height: 36px; padding: 4px 0; }
.web-index { flex: none; display: grid; place-items: center; width: 20px; height: 20px; margin-top: 1px; border-radius: var(--pg-radius-tag); background: var(--el-fill-color-light); color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: 1; font-variant-numeric: tabular-nums; }
.web-text { display: grid; min-width: 0; }
.web-title { overflow: hidden; color: var(--el-text-color-primary); font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); text-overflow: ellipsis; white-space: nowrap; }
a.web-title { text-decoration: none; }
a.web-title:hover { text-decoration: underline; text-underline-offset: 3px; }
a.web-title:focus-visible { outline: 2px solid var(--el-color-primary); outline-offset: 2px; border-radius: var(--pg-radius-tag); }
.web-host { overflow: hidden; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); text-overflow: ellipsis; white-space: nowrap; }
.web-empty { margin: 0; color: var(--el-text-color-secondary); font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); }
</style>
