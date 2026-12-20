<script setup lang="ts">
import { computed } from "vue";
import { hostPath, pageText, webHref, type WebFetchDetails } from "@/agent/webTools";

/**
 * A fetched page, opened: its title and where it ended up (after any
 * redirect), then the text the model read — without the markers that tell
 * the model it is outside content. The page's words are text, never markup.
 */
const props = defineProps<{ text: string; details: WebFetchDetails }>();
const address = computed(() => props.details.final_url || props.details.url);
const body = computed(() => pageText(props.text));
</script>

<template>
  <div class="web-fetch">
    <div class="web-fetch-head">
      <span v-if="details.title" class="web-fetch-title">{{ details.title }}</span>
      <a v-if="webHref(address)" class="web-fetch-address" :href="webHref(address)" target="_blank" rel="noopener noreferrer">{{ hostPath(address) }}</a>
      <span v-else class="web-fetch-address">{{ address }}</span>
    </div>
    <div v-if="body" class="web-fetch-text" tabindex="0">{{ body }}</div>
  </div>
</template>

<style scoped lang="scss">
.web-fetch { display: grid; gap: 6px; min-width: 0; }
.web-fetch-head { display: flex; flex-wrap: wrap; align-items: baseline; gap: 4px 10px; min-width: 0; }
.web-fetch-title { color: var(--el-text-color-primary); font-size: var(--pg-font-aux); font-weight: 500; line-height: var(--pg-line-aux); overflow-wrap: anywhere; }
.web-fetch-address { color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); overflow-wrap: anywhere; text-decoration: none; }
a.web-fetch-address:hover { text-decoration: underline; text-underline-offset: 3px; }
a.web-fetch-address:focus-visible, .web-fetch-text:focus-visible { outline: 2px solid var(--el-color-primary); outline-offset: 2px; }
.web-fetch-text { max-height: 320px; overflow: auto; padding: 10px 12px; border-radius: var(--pg-radius-control); background: var(--el-fill-color-lighter); color: var(--el-text-color-regular); font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); white-space: pre-wrap; overflow-wrap: anywhere; }
</style>
