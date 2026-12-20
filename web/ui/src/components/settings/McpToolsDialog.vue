<script setup lang="ts">
import { computed, ref, watch } from "vue";
import { useI18n } from "vue-i18n";
import { useMcpToolCatalog } from "./useMcpToolCatalog";
import { PgButton } from "@/components/base";
import { Search } from "@/components/icons/lineIcons";
import ToolRow from "@/components/tools/ToolRow.vue";
import StudioEntrySkeleton from "@/components/studio/StudioEntrySkeleton.vue";

const server = defineModel<string>({ required: true });
const { t } = useI18n();
const { name, group, query, failed, retry, filtered } = useMcpToolCatalog(server);
const list = ref<HTMLElement>();
const pageSize = 30;
const limit = ref(pageSize);
const visible = computed({
  get: () => !!server.value,
  set: (open: boolean) => { if (!open) server.value = ""; },
});

watch([query, server], () => {
  limit.value = pageSize;
  if (list.value) list.value.scrollTop = 0;
});
</script>

<template>
  <el-dialog v-model="visible" append-to-body align-center destroy-on-close class="mcp-tools-dialog"
    width="min(740px, calc(100vw - 24px))" :title="t('mcpTools.title', { name })">
    <div v-if="failed" class="message" role="alert">
      {{ t("mcpTools.failed") }}
      <PgButton size="sm" @click="retry">{{ t("common.retry") }}</PgButton>
    </div>
    <StudioEntrySkeleton v-else-if="!group" area="form" />
    <div v-else class="catalog" data-testid="mcp-tools-catalog">
      <p v-if="group.state !== 'connected' || group.catalog_stale" class="warning" role="status">{{ t("mcpTools.stale") }}</p>
      <template v-if="group.tools.length">
        <div class="filters">
          <el-input v-model="query" :prefix-icon="Search" clearable :placeholder="t('mcpTools.search')" :aria-label="t('mcpTools.search')" />
          <span role="status">{{ t("skillsPanel.toolCount", { n: filtered.length }, filtered.length) }}</span>
        </div>
        <div ref="list" class="tools" tabindex="0">
          <ToolRow v-for="tool in filtered.slice(0, limit)" :key="tool.name" :tool="tool" :q="query" catalog />
          <p v-if="!filtered.length" class="message">{{ t("skillsPanel.noToolMatch") }}</p>
          <PgButton v-else-if="filtered.length > limit" variant="text" @click="limit += pageSize">{{ t("mcpTools.more") }}</PgButton>
        </div>
      </template>
      <p v-else-if="group.state === 'connected' && !group.catalog_stale" class="message">{{ t("skillsPanel.serverNoTools") }}</p>
    </div>
  </el-dialog>
</template>

<style scoped>
.catalog { display: flex; flex-direction: column; gap: 14px; max-height: min(68dvh, 720px); }
.filters { display: flex; align-items: center; gap: 12px; color: var(--el-text-color-secondary); font-size: var(--pg-font-aux); }
.filters span { flex: none; font-variant-numeric: tabular-nums; }
.tools { display: grid; gap: 10px; min-height: 0; overflow-y: auto; overscroll-behavior: contain; padding-inline-end: 4px; }
.message { display: grid; justify-items: center; gap: 12px; padding: 24px 0; margin: 0; color: var(--el-text-color-secondary); }
.warning { margin: 0; color: var(--pg-warning-text); }
:global(.mcp-tools-dialog .el-dialog__title) { overflow-wrap: anywhere; }
</style>
