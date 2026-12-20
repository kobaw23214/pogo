<script setup lang="ts">
import { useI18n } from "vue-i18n";
import { receiptCounts, receiptDiff } from "@/agent/displayDiff";
import DiffView from "../DiffView.vue";
import type { EditDetails } from "@/api/types";

// The reason the whole structured-details channel exists: for a coding agent the
// diff is the most important thing on screen, and it deliberately never enters
// the model's context.
const props = defineProps<{ details: EditDetails }>();

const { t } = useI18n();
</script>

<template>
  <div class="edit">
    <DiffView :diff="receiptDiff(details)" :path="details.path" v-bind="receiptCounts(details) ?? { added: 0, removed: 0 }" />
    <div v-if="details.edits > 1" class="meta">{{ t("editResult.edits", { n: details.edits }) }}</div>
  </div>
</template>

<style scoped lang="scss">
.meta {
  margin-top: 4px;
  font-size: var(--pg-font-note);
  color: var(--el-text-color-secondary);
}
</style>
