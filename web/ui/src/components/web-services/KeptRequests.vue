<script setup lang="ts">
import { computed, inject, onBeforeUnmount, onMounted, watch } from "vue";
import { keptList, stillWaiting } from "@/agent/keptAsks";
import KeptCard from "./KeptCard.vue";
import { webServicesPanelKey } from "./panelKey";

/**
 * What the Agent of this conversation asked for, or proposed, while nobody
 * could be asked, back above the composer once its owner is (board 54, 60
 * （二）H): the newest that still waits, without a countdown, "那时你不在"
 * on it. Deciding it here is deciding it in the panel; decided there, it goes
 * from here. What waits besides is a line that opens the panel.
 */
const props = defineProps<{ sessionId: string }>();
const panel = inject(webServicesPanelKey, null);
const list = computed(() => keptList(props.sessionId));
const waiting = computed(() => stillWaiting(list.value));
const first = computed(() => waiting.value[0]);
const agentName = computed(() => panel?.agentName.value ?? "");

// Only where this page's Agent has standing services, or may have: elsewhere nothing was kept to ask for.
const served = computed(() => panel?.unitSupport.value === "on");
const reload = (force = false) => { if (served.value) void list.value.load(force); };
onMounted(() => reload(true));
watch([() => props.sessionId, served], () => reload(true));
// Decided in the panel, or a new one kept: the services the panel follows say so.
watch(() => (panel?.unitItems.value ?? []).map(item => `${item.id}:${(item.unit as { pending_requests?: number } | undefined)?.pending_requests ?? 0}`).join(","), () => reload(true));
function onVisible() { if (document.visibilityState === "visible") reload(); }
onMounted(() => document.addEventListener("visibilitychange", onVisible));
onBeforeUnmount(() => document.removeEventListener("visibilitychange", onVisible));

function look() {
  const one = first.value;
  if (!panel || !one) return;
  const unit = "ask" in one ? one.ask.service_id : one.version.service_id;
  if (unit) panel.reveal({ kind: "unit", id: unit, tab: "overview" });
  else panel.reveal({ kind: "list" });
}
</script>

<template>
  <div v-if="served && first" class="kept-requests" data-testid="kept-requests">
    <KeptCard v-if="'ask' in first" :key="first.ask.id" :ask="first.ask" :agent-name="agentName" place="composer" :look="panel ? look : undefined" @decided="reload(true)" />
    <KeptCard v-else :key="first.version.id" :version="first.version" :agent-name="agentName" place="composer" :look="panel ? look : undefined" @decided="reload(true)" />
  </div>
</template>

<style scoped>
.kept-requests { display: flex; flex-direction: column; gap: 8px; margin-bottom: 10px; }
</style>
