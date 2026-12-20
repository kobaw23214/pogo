<script setup lang="ts">
import { computed, onMounted, ref, watch } from "vue";
import { useI18n } from "vue-i18n";
import { platformApi } from "@/api/platform";
import { getLocale } from "@/i18n";
import { agentDeleteRows } from "@/agent/agentDeleteRows";
import type { AgentDeletePreview } from "@/agent/platformTypes";

/**
 * What deleting an Agent deletes, in its delete dialog: every account's
 * conversations, workflows, schedules, sentinels, standing Web services,
 * the rooms it is in and its folders, counted by the server before anything
 * is touched (GET /api/manage/agents/{id}/delete-preview). Only the rows
 * that have something are shown; other accounts' things are counted, not
 * named.
 *
 *   我的会话            3
 *   别的账号的会话      1   来自 1 个账号
 *   工作流              1   连同运行记录和产物
 *   常驻 Web 服务       2   站点甲、别的账号的 1 个，连同数据
 *   群聊                解散 1 个 · 移出 1 个
 *   Agent 文件夹        12 KB，5 个文件
 */
const props = defineProps<{ agentId: string }>();
const emit = defineEmits<{
  /** ready: counted (or the count failed, which does not stop a delete);
   *  blocked: a Web service is in the middle of something, or unreachable:
   *  their store cannot be read, either of which the server would refuse;
   *  services: it has some. */
  state: [state: { ready: boolean; blocked: boolean; unreachable: boolean; services: boolean }];
}>();
const { t } = useI18n();

const preview = ref<AgentDeletePreview | null>(null);
const failure = ref("");
const loading = ref(true);
let request = 0;

async function load() {
  const mine = ++request;
  preview.value = null;
  failure.value = "";
  loading.value = true;
  emit("state", { ready: false, blocked: false, unreachable: false, services: false });
  try {
    const out = await platformApi.deletePreview(props.agentId);
    if (mine !== request) return;
    preview.value = out;
    emit("state", { ready: true, blocked: out.blocked === "web_service_busy", unreachable: out.blocked === "web_service_unreachable", services: out.web_services.length + out.web_services_others > 0 });
  } catch (e) {
    if (mine !== request) return;
    failure.value = (e as Error).message;
    emit("state", { ready: true, blocked: false, unreachable: false, services: false });
  } finally {
    if (mine === request) loading.value = false;
  }
}
onMounted(load);
watch(() => props.agentId, load);

const rows = computed(() => preview.value ? agentDeleteRows(preview.value, t, getLocale()) : []);
</script>

<template>
  <div class="delete-summary" :aria-busy="loading">
    <p v-if="loading" class="summary-state" role="status">{{ t("agentDelete.counting") }}</p>
    <p v-else-if="failure" class="summary-state" role="status">{{ t("agentDelete.countFailed", { reason: failure }) }}</p>
    <template v-else-if="preview">
      <p v-if="!rows.length" class="summary-state">{{ t("agentDelete.nothing") }}</p>
      <dl v-else class="summary-list" :aria-label="t('agentDelete.listLabel')" data-testid="agent-delete-summary">
        <div v-for="row in rows" :key="row.key" class="summary-row" :data-row="row.key">
          <dt>{{ row.label }}</dt>
          <dd>
            <span class="summary-value">{{ row.value }}</span>
            <span v-if="row.note" class="summary-note">{{ row.note }}</span>
          </dd>
        </div>
      </dl>
    </template>
  </div>
</template>

<style scoped>
.delete-summary { margin: 14px 0 0; }
.summary-state {
  margin: 0;
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-aux);
  line-height: var(--pg-line-aux);
}
.summary-list {
  margin: 0;
  padding: 4px 0;
  border-top: 1px solid var(--el-border-color-lighter);
  border-bottom: 1px solid var(--el-border-color-lighter);
}
.summary-row {
  display: grid;
  grid-template-columns: minmax(0, 9.5em) minmax(0, 1fr);
  gap: 12px;
  padding: 6px 0;
  font-size: var(--pg-font-aux);
  line-height: var(--pg-line-aux);
}
.summary-row dt { color: var(--el-text-color-secondary); }
.summary-row dd { display: flex; flex-wrap: wrap; align-items: baseline; gap: 2px 8px; min-width: 0; margin: 0; }
.summary-value { color: var(--el-text-color-primary); font-weight: 600; font-variant-numeric: tabular-nums; }
.summary-note { min-width: 0; color: var(--el-text-color-secondary); overflow-wrap: anywhere; }
@media (max-width: 480px) {
  .summary-row { grid-template-columns: minmax(0, 1fr) auto; }
  .summary-row dd { justify-content: flex-end; text-align: right; }
  .summary-note { flex-basis: 100%; }
}
</style>
