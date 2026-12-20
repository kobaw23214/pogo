<script setup lang="ts">
import { useI18n } from "vue-i18n";
import { Search } from "@/components/icons/lineIcons";
import type { AgentEditor } from "./useAgentEditor";

/**
 * Which MCP connections an Agent may use (ui-details 37). The connections
 * themselves are added on the MCP page; here each one is a switch. A
 * connection that is switched off there, or no longer exists, keeps the
 * Agent's choice and says why it cannot be turned on.
 */
defineProps<{ editor: AgentEditor; loading?: boolean }>();
const { t } = useI18n();
</script>

<template>
  <div class="mcp">
    <p class="mcp-hint">{{ t("agentEditor.mcp.hint") }}</p>
    <p v-if="loading" class="mcp-empty" role="status">{{ t("agentEditor.skills.loading") }}</p>
    <template v-else>
      <label v-if="editor.allMcpRows.length > 6" class="mcp-search">
        <el-icon aria-hidden="true"><Search /></el-icon>
        <input v-model="editor.mcpQuery" type="search" :placeholder="t('agentEditor.mcp.search')" :aria-label="t('agentEditor.mcp.search')" />
      </label>
      <p v-if="!editor.allMcpRows.length" class="mcp-empty">{{ t("agentEditor.mcp.empty") }}</p>
      <p v-else-if="!editor.mcpView.length" class="mcp-empty">{{ t("agentEditor.mcp.noMatch") }}</p>
      <ul v-else class="mcp-list">
        <li v-for="row in editor.mcpView" :key="row.id" class="mcp-row" :class="{ off: row.disabled || row.stale }">
          <el-switch :model-value="row.selected" :disabled="row.locked" :aria-label="row.name" @change="editor.toggleMcp(row.id)" />
          <span class="mcp-text">
            <span class="mcp-name">{{ row.name }}</span>
            <span class="mcp-desc">
              {{ row.stale ? t("agentEditor.mcp.unavailable") : row.disabled ? t("agentEditor.mcp.disabled") : row.meta }}
            </span>
          </span>
        </li>
      </ul>
    </template>
  </div>
</template>

<style scoped>
.mcp-hint { margin: 0 0 8px; color: var(--el-text-color-secondary); font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); }
.mcp-empty { margin: 8px 0 0; color: var(--el-text-color-secondary); font-size: var(--pg-font-aux); }
.mcp-search {
  display: flex;
  align-items: center;
  gap: 6px;
  height: 32px;
  margin-bottom: 4px;
  padding: 0 10px;
  border: 1px solid var(--el-border-color);
  border-radius: var(--pg-radius-control);
  color: var(--el-text-color-secondary);
}
.mcp-search input { flex: 1; min-width: 0; border: 0; outline: 0; background: transparent; color: var(--el-text-color-primary); font: inherit; font-size: var(--pg-font-aux); }
.mcp-search:focus-within { border-color: var(--el-text-color-secondary); }
.mcp-list { margin: 0; padding: 0; list-style: none; }
.mcp-row { display: flex; align-items: center; gap: 12px; min-height: 44px; }
.mcp-row + .mcp-row { border-top: 1px solid var(--el-border-color-lighter); }
.mcp-row .el-switch { flex: none; }
.mcp-row.off .mcp-name { color: var(--el-text-color-secondary); }
.mcp-text { display: flex; flex: 1; align-items: baseline; gap: 8px; min-width: 0; }
.mcp-name { flex: none; max-width: 50%; overflow: hidden; font-size: var(--pg-font-ui); font-weight: 500; text-overflow: ellipsis; white-space: nowrap; }
.mcp-desc { min-width: 0; overflow: hidden; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); text-overflow: ellipsis; white-space: nowrap; }
</style>
