<script setup lang="ts">
import { onBeforeUnmount, ref } from "vue";
import { useI18n } from "vue-i18n";
import { computerApi, type ComputerDevice } from "@/api/client";
import { computerLabel, requiresReceiptCheck } from "@/agent/computers";
import { PgButton, toast } from "@/components/base";
import { Refresh } from "@/components/icons/lineIcons";

const props = defineProps<{ device: ComputerDevice }>();
const emit = defineEmits<{ refresh: [] }>();
const { t } = useI18n();
const checking = ref(false);
const controller = new AbortController();
onBeforeUnmount(() => controller.abort());

async function check() {
  if (checking.value) return;
  checking.value = true;
  try {
    const result = await computerApi.reconcile(props.device.id, controller.signal);
    if (controller.signal.aborted) return;
    // Refresh the legacy device state without retrying a previous action.
    toast(t(result.pending_actions === 0 ? "computer.checked" : "computer.unresolved"));
    emit("refresh");
  } catch {
    if (!controller.signal.aborted) toast(t("computer.unresolved"), { tone: "error" });
  } finally {
    checking.value = false;
  }
}
</script>

<template>
  <div v-if="device.state !== 'offline' && requiresReceiptCheck(device)" class="receipts" data-testid="computer-receipts">
    <span role="status">{{ t("computer.pendingActions", { count: device.pending_actions }) }}</span>
    <PgButton size="sm" :loading="checking" :aria-label="t('computer.reconcile') + ' · ' + computerLabel(device)" @click="check">
      <template #icon><Refresh /></template>{{ t("computer.reconcile") }}
    </PgButton>
  </div>
</template>

<style scoped>
.receipts { display: flex; flex-wrap: wrap; flex: 1 0 100%; gap: 8px; align-items: center; padding: 8px 10px; box-sizing: border-box; background: var(--el-color-warning-light-9); border-radius: var(--pg-radius-control); color: var(--el-text-color-primary); font-size: var(--pg-font-aux); line-height: 1.5; }
.receipts span { flex: 1 1 200px; }
</style>
