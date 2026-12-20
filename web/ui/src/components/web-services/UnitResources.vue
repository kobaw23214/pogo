<script setup lang="ts">
import { computed, onBeforeUnmount, ref, shallowRef, useId, watch } from "vue";
import { failureText, memorySize, serviceReason } from "@/api/webServiceErrors";
import { webUnitsApi, type UnitConfig } from "@/api/webUnits";
import { PgButton } from "@/components/base";
import { Fail } from "@/components/icons/lineIcons";
import { RESOURCE_FIELDS, RESOURCE_WORDS, resourceChoices, resourceDefault, type ResourceField } from "./configModel";
import LimitsTable, { type LimitRow } from "./LimitsTable.vue";
import { serviceEnded, serviceRuns, type ServiceItem } from "./model";
import { takeRaise } from "./resourceAsk";
import UsageMonitor from "./UsageMonitor.vue";
import { useServiceWords } from "./useServiceWords";
import { useWebServicesPanelState } from "./useWebServicesPanel";

/**
 * A standing service's 资源 tab, between 文件 and 配置 (the user's word on
 * 11-27): what it uses, as curves, and what it may use, read as a table and
 * changed after 修改. Saving a change restarts it where it runs, this one only.
 */
const props = defineProps<{ item: ServiceItem }>();
const panel = useWebServicesPanelState();
const { say, locale } = useServiceWords();
const uid = useId();
const config = shallowRef<UnitConfig | null>(null), error = ref(""), notice = ref("");
let ticket = 0, controller: AbortController | undefined;
async function load() {
  const mine = ++ticket, abort = new AbortController();
  controller?.abort(); controller = abort;
  try { const answer = await webUnitsApi.config(props.item.id, abort.signal); if (mine === ticket) { config.value = answer; error.value = ""; } }
  catch (cause) { if (mine === ticket && !abort.signal.aborted) error.value = failureText(cause); }
}
watch(() => [props.item.id, props.item.version, props.item.generation, props.item.state, props.item.unit?.updated_at ?? ""].join("\n"), (now, before) => {
  if (before !== undefined && now.split("\n")[0] !== before.split("\n")[0]) { config.value = null; notice.value = ""; }
  void load();
}, { immediate: true });
onBeforeUnmount(() => { ticket++; controller?.abort(); });

const runs = computed(() => serviceRuns(props.item));
/** Something else is being done to it (a start, a swap): saving waits. */
const busy = computed(() => !!panel.unitBusy.value[props.item.id] || !!props.item.activation);
const numbers = computed(() => new Intl.NumberFormat(locale.value, { maximumFractionDigits: 2 }));
function amount(field: string, value: number): string {
  if (field === "cpus") return say("overview.cores", { n: numbers.value.format(value) }, value === 1 ? 1 : 2);
  if (field === "memory_mib") return memorySize(value);
  if (field === "start_timeout_seconds") return say("config.seconds", { n: value }, value);
  return String(value);
}
const rows = computed<LimitRow[]>(() => {
  const found = config.value;
  if (!found) return [];
  return RESOURCE_FIELDS.map(field => {
    const own = found.resources.own[field] || 0, standard = resourceDefault(found, field), limit = found.resources.limits[field];
    return { key: field, label: say(`config.${RESOURCE_WORDS[field]}`), value: own, standard, limit, choices: resourceChoices(field, limit, own, standard).filter(value => value !== standard) };
  });
});
/** What its own settings file asked for and could not have, where nobody set another: said under the table. */
const ignored = computed(() => (config.value?.resources.ignored ?? []).filter(entry => (RESOURCE_FIELDS as readonly string[]).includes(entry.field) && !config.value?.resources.own[entry.field as ResourceField]).map(entry => {
  const field = entry.field as ResourceField;
  return { field, text: say("config.ignored", { name: say(`config.${RESOURCE_WORDS[field]}`), wanted: amount(field, entry.requested), limit: amount(field, entry.limit) }) };
}));

// ── its usage, against the processors it runs with ──────────────────────────
const usage = (since: number, signal: AbortSignal) => webUnitsApi.usageHistory(props.item.id, since, signal);
const cpuLimit = computed(() => config.value?.resources.running?.cpus || config.value?.resources.effective?.cpus || undefined);
/** It was stopped at its memory limit: the memory curve ends there, in a red dot. */
const stoppedAtMemory = computed(() => serviceEnded(props.item.state) && props.item.error?.code === "SERVICE_OUT_OF_MEMORY");
const limits = ref<InstanceType<typeof LimitsTable> | null>(null);
const FIELD_OF = { cpu: "cpus", memory: "memory_mib", pids: "pids" } as const;
/** 调高… under a curve, or from the overview: the limits open with focus on that one. */
function raise(measure: keyof typeof FIELD_OF) { void limits.value?.edit(FIELD_OF[measure]); }
watch([config, limits], ([found, table]) => {
  if (!found || !table) return;
  const field = takeRaise(props.item.key);
  if (field) void table.edit(field);
}, { flush: "post" });

// ── saving ──────────────────────────────────────────────────────────────────
let restarted = false;
async function save(changes: Record<string, number>): Promise<string> {
  notice.value = "";
  // 0 is the default again: the unit's own value is taken away.
  const resources: Record<string, number | null> = {};
  for (const [field, value] of Object.entries(changes)) resources[field] = value === 0 ? null : value;
  try {
    const update = await webUnitsApi.setConfig(props.item.id, { resources });
    config.value = update; restarted = update.restarted;
    // Saved, but not started again: said under the table, where it stays.
    if (update.restart_error) notice.value = say("config.savedNotRestarted", { reason: serviceReason(update.restart_error) });
    return "";
  } catch (cause) { return failureText(cause); }
  finally { panel.loadSoon(); }
}
const saved = () => notice.value ? "" : say(restarted ? "config.savedRestarting" : "config.saved");
</script>

<template>
  <div class="resources" data-testid="web-service-unit-resources">
    <div v-if="!config" class="state" :role="error ? 'alert' : 'status'">
      <template v-if="error"><Fail class="state-fail" /><p class="state-body">{{ error }}</p><PgButton @click="load">{{ say('retry') }}</PgButton></template>
      <span v-else class="pg-sr-only">{{ say('loading') }}</span>
    </div>
    <div v-else class="scroll" tabindex="-1">
      <UsageMonitor v-if="item.serviceId" class="block" :source="item.key" :load="usage" :title="say('overview.usage')" :cpu-limit="cpuLimit" :stopped-at-memory="stoppedAtMemory" :raisable="!item.shared" @raise="raise" />
      <section v-else class="block">
        <h4 class="title">{{ say('overview.usage') }}</h4>
        <p class="note">{{ say('monitor.notRunning') }}</p>
      </section>
      <LimitsTable ref="limits" class="block" :rows="rows" :amount="amount" :editable="!item.shared" :restarts="runs" :busy="busy" :save="save" :saved="saved" :uid="uid" />
      <p v-for="entry in ignored" :key="entry.field" class="note warn">{{ entry.text }}</p>
      <p v-if="notice" class="note bad" role="alert">{{ notice }}</p>
    </div>
  </div>
</template>

<style scoped>
.resources { display: flex; flex-direction: column; min-height: 0; font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); }
.scroll { flex: 1 1 auto; min-height: 0; overflow: auto; overscroll-behavior: contain; padding: 16px; outline: none; }
.block { display: flex; flex-direction: column; min-width: 0; }
.block + .block { margin-top: 24px; }
.title { display: flex; align-items: center; min-height: 24px; margin: 0; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); font-weight: 600; }
.note { margin: 8px 0 0; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); overflow-wrap: anywhere; }
.title + .note { margin-top: 2px; }
.note.bad { color: var(--pg-danger-text); }
.note.warn { color: var(--pg-warning-text); }
.state { flex: 1 1 auto; display: flex; flex-direction: column; align-items: center; justify-content: center; min-height: 200px; padding: 24px; text-align: center; }
.state-fail { width: 20px; height: 20px; color: var(--pg-danger-text); }
.state-body { max-width: 280px; margin: 8px 0 16px; color: var(--el-text-color-secondary); overflow-wrap: anywhere; }
</style>
