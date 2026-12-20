<script setup lang="ts">
import { computed, ref, watch } from "vue";
import { vTip } from "@/components/base/tip";
import { useI18n } from "vue-i18n";
import { mcpEvents, type EventBinding } from "@/api/mcpEvents";

const props = defineProps<{ agentId: string; workflowId: string; published: boolean; visible: boolean }>();
const { t, te } = useI18n();
const phase = ref<"loading" | "ready" | "failed">("loading");
const globalEnabled = ref(false);
const bindings = ref<EventBinding[]>([]);

// Cancel the polling loop and discard in-flight results when the account's
// selected workflow changes or its sheet is closed.
watch(() => [props.agentId, props.workflowId, props.visible] as const, ([agentId, workflowId, visible], _, cleanup) => {
  let cancelled = false;
  let timer: ReturnType<typeof setTimeout>;
  cleanup(() => { cancelled = true; clearTimeout(timer); });
  phase.value = "loading";
  bindings.value = [];
  if (!visible) return;
  async function refresh() {
    try {
      const [access, list] = await Promise.all([mcpEvents.sources(), mcpEvents.list(agentId, workflowId)]);
      if (cancelled) return;
      globalEnabled.value = access.enabled;
      bindings.value = list.subscriptions.filter(row => row.state !== "archived");
      phase.value = "ready";
    } catch {
      if (!cancelled) phase.value = "failed";
    } finally {
      if (!cancelled) timer = setTimeout(refresh, 5000);
    }
  }
  void refresh();
}, { immediate: true });

const status = computed(() => {
  if (phase.value === "loading") return t("common.loading");
  if (phase.value === "failed") return t("mcpEvents.listenUnavailable");
  if (!globalEnabled.value) return t("mcpEvents.listenOff");
  if (!bindings.value.length) return t(props.published ? "mcpEvents.noBinding" : "mcpEvents.needVersion");
  const counts = new Map<string, number>();
  for (const binding of bindings.value) counts.set(binding.state, (counts.get(binding.state) || 0) + 1);
  return Array.from(counts.keys()).sort().map(state => {
    const key = "mcpEvents.states." + state;
    const label = te(key) ? t(key) : t("mcpEvents.listenUnavailable");
    return bindings.value.length === 1 ? label : label + " × " + counts.get(state);
  }).join(" · ");
});
</script>
<template>
  <span class="af-listener" role="status" data-testid="workflow-listener-status" :aria-label="t('mcpEvents.listenStatus')" v-tip="status">
    {{ status }}
  </span>
</template>
<style scoped>
.af-listener {
  flex: none; min-width: 0; max-width: min(55%, 23rem); overflow: hidden;
  color: var(--el-text-color-secondary); font-size: var(--pg-font-note); text-overflow: ellipsis; white-space: nowrap;
}
</style>
