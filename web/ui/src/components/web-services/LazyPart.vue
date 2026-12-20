<script setup lang="ts">
import { PgButton } from "@/components/base";
import { Fail } from "@/components/icons/lineIcons";
import { useServiceWords } from "./useServiceWords";

/** Stands in for a part of the panel that is being fetched, or that could not be: the network, or a page from before an upgrade. */
defineProps<{ error?: Error }>();
const { say, t } = useServiceWords();
const reload = () => window.location.reload();
</script>

<template>
  <div class="lazy-part" data-testid="web-service-part">
    <div v-if="error" class="state" role="alert"><Fail class="state-fail" /><strong class="state-title">{{ say('part.failedTitle') }}</strong><p class="state-body">{{ say('part.failedBody') }}</p><PgButton @click="reload">{{ t('runNotice.connection.reload') }}</PgButton></div>
    <p v-else class="none" role="status">{{ say('loading') }}</p>
  </div>
</template>

<style scoped>
.lazy-part { display: flex; flex-direction: column; min-height: 0; font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); }
.none { margin: 0; padding: 16px; color: var(--el-text-color-secondary); }
.state { flex: 1 1 auto; display: flex; flex-direction: column; align-items: center; justify-content: center; min-height: 240px; padding: 24px; text-align: center; }
.state-fail { width: 20px; height: 20px; color: var(--pg-danger-text); }
.state-title { margin-top: 8px; font-size: var(--pg-font-ui); line-height: var(--pg-line-ui); font-weight: 600; }
.state-body { max-width: 252px; margin: 4px 0 16px; color: var(--el-text-color-secondary); overflow-wrap: anywhere; }
</style>
