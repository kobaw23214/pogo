<script setup lang="ts">
import { computed } from "vue";
import type { Language } from "../highlight";
import { diffTokens, type TextRange } from "./diffHighlight";

const props = defineProps<{ text: string; language: Language; range?: TextRange }>();
const tokens = computed(() => diffTokens(props.text, props.language, props.range));
</script>

<template>
  <span class="review-code"><span v-for="(token, i) in tokens" :key="i" :class="[token.kind, { 'changed-text': token.changed }]">{{ token.text }}</span></span>
</template>

<style scoped>
.review-code { tab-size: 4; }
.comment { color: var(--pg-syn-comment); font-style: italic; }
.string { color: var(--pg-syn-string); }
.number { color: var(--pg-syn-number); }
.keyword { color: var(--pg-syn-keyword); }
.type { color: var(--pg-syn-type); }
.func { color: var(--pg-syn-func); }
.changed-text { background-color: var(--review-emphasis); }
@media (forced-colors: active) { .changed-text { text-decoration: underline; } }
</style>
