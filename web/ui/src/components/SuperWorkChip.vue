<script setup lang="ts">
import { vTip } from "@/components/base/tip";
import { computed, onBeforeUnmount, onMounted, ref, watch } from "vue";
import { useI18n } from "vue-i18n";
import { navigateStudio } from "@/api/platform";
import { superAssistantApi, superItemState, superWorkPath, type SuperWorkItem } from "@/api/superAssistant";

/**
 * What the account's own assistant handed to the user's Agents, beside its
 * name on its page: a chip saying what waits on the user or runs, opening
 * the list of items, each leading to the conversation it runs in — where a
 * tool approval or a question of that conversation is answered. Polls while
 * an item is open, slowly otherwise.
 */
const props = defineProps<{
  /** The assistant's own turn is running: work is handed over inside a turn. */
  busy?: boolean;
}>();
const { t } = useI18n();
const items = ref<SuperWorkItem[]>([]);
const open = ref(false);
let timer: ReturnType<typeof setTimeout> | undefined;
let controller: AbortController | undefined;
let closed = false;

const openItems = computed(() => items.value.filter((item) => item.state === "open"));
const waiting = computed(() => openItems.value.filter((item) => item.live === "waiting").length);
const running = computed(() => openItems.value.filter((item) => item.live === "running").length);
const label = computed(() => waiting.value
  ? t("superAssistant.chipWaiting", { n: waiting.value })
  : running.value ? t("superAssistant.chipRunning", { n: running.value }) : t("superAssistant.chip", { n: items.value.length }));

/** An open item that is not running but whose last run ended blocked or on
 *  a question says so; otherwise its state. */
function stateKey(item: SuperWorkItem): string {
  const state = superItemState(item);
  const report = item.last_report?.status;
  if (state === "open" && (report === "blocked" || report === "needs_user")) return `superAssistant.report_${report}`;
  return `superAssistant.state_${state}`;
}

async function refresh() {
  controller?.abort();
  controller = new AbortController();
  try {
    const status = await superAssistantApi.status(controller.signal);
    if (!closed) items.value = status.items ?? [];
  } catch {
    // The last list stays until the next poll.
  }
  if (closed) return;
  clearTimeout(timer);
  timer = setTimeout(refresh, openItems.value.length || props.busy ? 4000 : 15000);
}
// "已经交给…" is said at the end of a turn, and the person looks up for where
// it went: with nothing open the list was read every fifteen seconds, so the
// chip could be that late. A turn starting or ending reads it at once.
watch(() => props.busy, () => { void refresh(); });

onMounted(() => { void refresh(); });
onBeforeUnmount(() => {
  closed = true;
  clearTimeout(timer);
  controller?.abort();
});

function go(item: SuperWorkItem) {
  open.value = false;
  void navigateStudio(superWorkPath(item.agent_id, item.worker_session_id));
}
</script>

<template>
  <el-popover v-if="items.length" v-model:visible="open" trigger="click" placement="bottom-start" :width="360" popper-class="super-work-popper">
    <template #reference>
      <button type="button" class="sw-chip" :class="{ waiting: waiting > 0, running: !waiting && running > 0 }" data-testid="super-work-chip">
        <span class="sw-dot" aria-hidden="true" />{{ label }}
      </button>
    </template>
    <div class="sw-list" data-testid="super-work-list">
      <div class="sw-title">{{ t("superAssistant.listTitle") }}</div>
      <button v-for="item in items.slice(0, 12)" :key="item.id" type="button" class="sw-row" v-tip="t('superAssistant.open')" @click="go(item)">
        <span class="sw-agent">{{ item.agent_name }}</span>
        <span class="sw-name">{{ item.title }}</span>
        <span class="sw-state" :class="superItemState(item)">{{ t(stateKey(item)) }}</span>
      </button>
    </div>
  </el-popover>
</template>

<style scoped>
.sw-chip {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  height: 24px;
  padding: 0 10px;
  border: 1px solid var(--el-border-color);
  border-radius: var(--pg-radius-card);
  background: var(--el-bg-color);
  color: var(--el-text-color-regular);
  font-size: 0.75rem;
  cursor: pointer;
  white-space: nowrap;
}
.sw-chip:hover { border-color: var(--el-color-primary-light-5); }
.sw-dot {
  width: 6px;
  height: 6px;
  border-radius: 50%;
  background: var(--el-text-color-placeholder);
}
.sw-chip.running .sw-dot { background: var(--el-color-primary); }
.sw-chip.waiting { border-color: var(--el-color-warning-light-5); }
.sw-chip.waiting .sw-dot { background: var(--el-color-warning); }
.sw-list { display: flex; flex-direction: column; gap: 2px; }
.sw-title {
  font-size: 0.75rem;
  color: var(--el-text-color-secondary);
  padding: 0 6px 6px;
}
.sw-row {
  display: grid;
  grid-template-columns: auto 1fr auto;
  align-items: center;
  gap: 8px;
  padding: 6px;
  border: 0;
  border-radius: var(--pg-radius-tag);
  background: transparent;
  color: var(--el-text-color-primary);
  font-size: 0.8125rem;
  text-align: left;
  cursor: pointer;
}
.sw-row:hover { background: var(--el-fill-color-light); }
.sw-agent {
  max-width: 96px;
  padding: 0 6px;
  border-radius: 4px;
  background: var(--el-fill-color);
  color: var(--el-text-color-regular);
  font-size: 0.75rem;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.sw-name { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.sw-state { font-size: 0.75rem; color: var(--el-text-color-secondary); white-space: nowrap; }
.sw-state.running { color: var(--pg-accent-text); }
.sw-state.waiting { color: var(--pg-warning-text); }
.sw-state.done { color: var(--pg-success-text); }
</style>
