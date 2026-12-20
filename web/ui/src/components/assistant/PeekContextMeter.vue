<script setup lang="ts">
import { computed, onScopeDispose, ref, watch } from "vue";
import { useI18n } from "vue-i18n";
import { api } from "@/api/client";
import { isDelegatedEmbed } from "@/api/delegated";
import type { Snapshot } from "@/api/types";
import { contextUsageWindow } from "@/agent/contextUsage";
import { toast } from "@/components/base";
import ContextMeter from "../ContextMeter.vue";

const props = defineProps<{
  sessionId: string;
  snapshot?: Snapshot | null;
  verifiedSession?: string | null;
  canCompact?: boolean;
}>();

const { t } = useI18n();
const snapshot = computed(() => props.verifiedSession === props.sessionId ? props.snapshot : null);
const latestCompaction = computed(() => {
  const compactions = snapshot.value?.compactions;
  return compactions?.[compactions.length - 1];
});
const compacting = ref(false);
const compactDisabled = computed(() => isDelegatedEmbed || !props.canCompact || !snapshot.value || snapshot.value.run.active);
let version = 0;
watch(() => props.sessionId, () => { ++version; compacting.value = false; }, { flush: "sync" });
onScopeDispose(() => { ++version; });

async function compact() {
  if (compactDisabled.value || compacting.value || snapshot.value?.compacting || !snapshot.value?.messages.length) return;
  const sid = props.sessionId;
  const requested = version;
  compacting.value = true;
  try {
    // The peek stream reloads the compacted session when it sees `compacted`.
    await api.compact(sid);
  } catch (error) {
    if (requested !== version || props.verifiedSession !== sid) return;
    const status = (error as { status?: number })?.status;
    if (status === 422) toast(t("agentView.compact.infoTitle"));
    else toast(status === 409 ? t("agentView.compact.busy") : t("agentView.compact.failed", { msg: error instanceof Error ? error.message : String(error) }), { tone: "error" });
  } finally {
    if (requested === version) compacting.value = false;
  }
}
</script>

<template>
  <ContextMeter
    v-if="snapshot"
    :key="sessionId"
    :session-id="sessionId"
    :used="snapshot.context_tokens ?? 0"
    :estimated="snapshot.context_estimated"
    :window="contextUsageWindow(snapshot.run)"
    :overhead="snapshot.overhead_tokens ?? 0"
    :overhead-breakdown="snapshot.overhead_breakdown"
    :messages="snapshot.messages"
    :results="snapshot.results"
    :context-messages="snapshot.context_prompt?.messages"
    :latest-compaction="latestCompaction"
    :clear-trigger="snapshot.clear_trigger"
    :usage="snapshot.usage"
    :disabled="compactDisabled"
    :compacting="compacting || !!snapshot.compacting"
    @compact="compact"
  />
</template>
